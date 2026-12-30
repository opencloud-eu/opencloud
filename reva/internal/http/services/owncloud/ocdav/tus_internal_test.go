// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocdav

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	link "github.com/cs3org/go-cs3apis/cs3/sharing/link/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	typesv1beta1 "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc"

	"github.com/opencloud-eu/opencloud/reva/internal/http/services/owncloud/ocdav/config"
	"github.com/opencloud-eu/opencloud/reva/internal/http/services/owncloud/ocdav/net"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
)

type gatewayStub struct {
	client gateway.GatewayAPIClient
}

func (g gatewayStub) Next(opts ...pool.Option) (gateway.GatewayAPIClient, error) {
	return g.client, nil
}

var _ = Describe("handleTusPost", func() {
	var s *svc

	BeforeEach(func() {
		c := &config.Config{}
		c.Init() // applies the default invalid_chars, which include the backslash
		s = &svc{nameValidators: ValidatorsFromConfig(c)}
	})

	// Regression test for https://github.com/opencloud-eu/opencloud/issues/2803:
	// a TUS create whose Upload-Metadata filename fails name validation returns
	// 400 Bad Request with the validation error in the body, like the other write
	// handlers (PUT, MOVE, COPY, MKCOL), instead of a bare 412 with no body. Name
	// validation runs before the gateway is contacted, so the branch is exercised
	// without a backend.
	It("rejects an invalid name with 400 and the reason in the body", func() {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.Header.Set(net.HeaderTusResumable, "1.0.0")
		r.Header.Set(net.HeaderUploadLength, "8")
		rec := httptest.NewRecorder()

		meta := map[string]string{"filename": `IM\000024`}
		s.handleTusPost(context.Background(), rec, r, meta, &provider.Reference{}, zerolog.Nop())

		res := rec.Result()
		defer res.Body.Close()
		Expect(res.StatusCode).To(Equal(http.StatusBadRequest))

		body, err := io.ReadAll(res.Body)
		Expect(err).ToNot(HaveOccurred())
		Expect(string(body)).To(ContainSubstring("must not contain"))
	})

	DescribeTable("rejects a negative Upload-Length before contacting the gateway", func(length string) {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.Header.Set(net.HeaderTusResumable, "1.0.0")
		r.Header.Set(net.HeaderUploadLength, length)
		rec := httptest.NewRecorder()

		s.handleTusPost(context.Background(), rec, r, map[string]string{"filename": "file.txt"}, &provider.Reference{}, zerolog.Nop())
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	}, Entry("the deferred PUT sentinel", "-1"), Entry("another negative length", "-2"))

	Describe("an empty upload", func() {
		var (
			client  *mocks.GatewayAPIClient
			touched *provider.TouchFileRequest
		)

		BeforeEach(func() {
			touched = nil
			client = &mocks.GatewayAPIClient{}
			client.On("Stat", mock.Anything, mock.Anything).Return(&provider.StatResponse{
				Status: status.NewNotFound(context.Background(), "not found"),
			}, nil)
			client.On("TouchFile", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
				touched = args.Get(1).(*provider.TouchFileRequest)
			}).Return(&provider.TouchFileResponse{
				Status: status.NewOK(context.Background()),
			}, nil)
			s.gatewaySelector = gatewayStub{client: client}
		})

		post := func(mtime string) *httptest.ResponseRecorder {
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r.Header.Set(net.HeaderTusResumable, "1.0.0")
			r.Header.Set(net.HeaderUploadLength, "0")
			rec := httptest.NewRecorder()

			meta := map[string]string{"filename": "empty.txt", "mtime": mtime}
			s.handleTusPost(context.Background(), rec, r, meta, &provider.Reference{Path: "/empty.txt"}, zerolog.Nop())
			return rec
		}

		It("creates the file with the mtime from Upload-Metadata", func() {
			Expect(post("1565237893").Code).To(Equal(http.StatusCreated))
			Expect(touched).ToNot(BeNil())
			Expect(utils.ReadPlainFromOpaque(touched.GetOpaque(), net.HeaderOCMtime)).To(Equal("1565237893"))
		})

		It("ignores an mtime of null", func() {
			Expect(post("null").Code).To(Equal(http.StatusCreated))
			Expect(touched).ToNot(BeNil())
			Expect(utils.ReadPlainFromOpaque(touched.GetOpaque(), net.HeaderOCMtime)).To(BeEmpty())
		})
	})

	Describe("If-None-Match: *", func() {
		var (
			client    *mocks.GatewayAPIClient
			initiated *provider.InitiateFileUploadRequest
		)

		BeforeEach(func() {
			initiated = nil
			client = &mocks.GatewayAPIClient{}
			s.gatewaySelector = gatewayStub{client: client}
		})

		statReturns := func(res *provider.StatResponse) {
			client.On("Stat", mock.Anything, mock.Anything).Return(res, nil)
		}
		// like the storage provider: only an upload with IfNotExist is refused for an existing file
		initiateReturns := func(exists bool) {
			client.On("InitiateFileUpload", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
				initiated = args.Get(1).(*provider.InitiateFileUploadRequest)
			}).Return(func(_ context.Context, req *provider.InitiateFileUploadRequest, _ ...grpc.CallOption) *gateway.InitiateFileUploadResponse {
				if exists && req.GetIfNotExist() {
					return &gateway.InitiateFileUploadResponse{Status: status.NewAlreadyExists(context.Background(), nil, "already exists")}
				}
				return &gateway.InitiateFileUploadResponse{
					Status:    status.NewOK(context.Background()),
					Protocols: []*gateway.FileUploadProtocol{{Protocol: "tus", UploadEndpoint: "http://data/upload"}},
				}
			}, nil)
		}

		postIfMatch := func(ifMatch, length string) *httptest.ResponseRecorder {
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r.Header.Set(net.HeaderTusResumable, "1.0.0")
			r.Header.Set(net.HeaderUploadLength, length)
			r.Header.Set(net.HeaderIfNoneMatch, "*")
			if ifMatch != "" {
				r.Header.Set(net.HeaderIfMatch, ifMatch)
			}
			rec := httptest.NewRecorder()

			meta := map[string]string{"filename": "existing.txt"}
			s.handleTusPost(context.Background(), rec, r, meta, &provider.Reference{Path: "/existing.txt"}, zerolog.Nop())
			return rec
		}
		post := func(length string) *httptest.ResponseRecorder { return postIfMatch("", length) }

		existing := &provider.StatResponse{
			Status: status.NewOK(context.Background()),
			Info:   &provider.ResourceInfo{Type: provider.ResourceType_RESOURCE_TYPE_FILE, Etag: `"etag"`},
		}
		missing := &provider.StatResponse{Status: status.NewNotFound(context.Background(), "not found")}

		It("refuses to overwrite an existing file", func() {
			statReturns(existing)
			initiateReturns(true)

			Expect(post("4").Code).To(Equal(http.StatusPreconditionFailed))
		})

		It("refuses to empty an existing file", func() {
			statReturns(existing)
			initiateReturns(true)
			client.On("TouchFile", mock.Anything, mock.Anything).Return(&provider.TouchFileResponse{
				Status: status.NewAlreadyExists(context.Background(), nil, "already exists"),
			}, nil)

			Expect(post("0").Code).To(Equal(http.StatusPreconditionFailed))
		})

		It("refuses a file that was created after the stat", func() {
			statReturns(missing)
			initiateReturns(true)

			Expect(post("4").Code).To(Equal(http.StatusPreconditionFailed))
			Expect(initiated.GetIfNotExist()).To(BeTrue())
		})

		It("creates a missing file", func() {
			statReturns(missing)
			initiateReturns(false)

			Expect(post("4").Code).To(Equal(http.StatusCreated))
			Expect(initiated.GetIfNotExist()).To(BeTrue())
		})

		// If-Match needs the file to exist, If-None-Match: * needs it not to
		DescribeTable("refuses the combination with If-Match",
			func(exists bool, ifMatch, length string) {
				if exists {
					statReturns(existing)
				} else {
					statReturns(missing)
				}
				initiateReturns(exists)
				touched := status.NewOK(context.Background())
				if exists {
					touched = status.NewAlreadyExists(context.Background(), nil, "already exists")
				}
				client.On("TouchFile", mock.Anything, mock.Anything).Return(&provider.TouchFileResponse{Status: touched}, nil)

				Expect(postIfMatch(ifMatch, length).Code).To(Equal(http.StatusPreconditionFailed))
				if !exists {
					client.AssertNotCalled(GinkgoT(), "TouchFile", mock.Anything, mock.Anything)
					client.AssertNotCalled(GinkgoT(), "InitiateFileUpload", mock.Anything, mock.Anything)
				}
			},
			Entry("missing file", false, `"etag"`, "4"),
			Entry("missing file, empty upload", false, `"etag"`, "0"),
			Entry("missing file, If-Match: *", false, "*", "4"),
			Entry("existing file with the matching etag", true, `"etag"`, "4"),
			Entry("existing file with the matching etag, empty upload", true, `"etag"`, "0"),
			Entry("existing file, If-Match: *", true, "*", "4"),
		)
	})

	Describe("creation-with-upload", func() {
		var client *mocks.GatewayAPIClient

		BeforeEach(func() {
			client = &mocks.GatewayAPIClient{}
			s.gatewaySelector = gatewayStub{client: client}
			// the dataprovider finishes the upload and returns its metadata
			data := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n, _ := io.Copy(io.Discard, r.Body)
				w.Header().Set(net.HeaderUploadOffset, strconv.FormatInt(n, 10))
				w.Header().Set(net.HeaderOCFileID, "provider$space!node")
				w.Header().Set(net.HeaderOCETag, `"etag"`)
				w.Header().Set(net.HeaderETag, `"etag"`)
				w.Header().Set(net.HeaderLastModified, "Thu, 08 Aug 2019 04:18:13 +0000")
				w.Header().Set(net.HeaderOCPermissions, "RDNVW")
				w.WriteHeader(http.StatusNoContent)
			}))
			DeferCleanup(data.Close)
			s.client = data.Client()
			client.On("InitiateFileUpload", mock.Anything, mock.Anything).Return(&gateway.InitiateFileUploadResponse{
				Status:    status.NewOK(context.Background()),
				Protocols: []*gateway.FileUploadProtocol{{Protocol: "tus", UploadEndpoint: data.URL}},
			}, nil)
			client.On("Stat", mock.Anything, mock.Anything).Return(&provider.StatResponse{
				Status: status.NewNotFound(context.Background(), "not found"),
			}, nil)
		})

		post := func(ctx context.Context, ref *provider.Reference) *httptest.ResponseRecorder {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("data"))
			r.Header.Set(net.HeaderTusResumable, "1.0.0")
			r.Header.Set(net.HeaderUploadLength, "4")
			r.Header.Set(net.HeaderContentType, "application/offset+octet-stream")
			r.Header.Set(net.HeaderContentLength, "4")
			rec := httptest.NewRecorder()

			s.handleTusPost(ctx, rec, r, map[string]string{"filename": "new.txt"}, ref, zerolog.Nop())
			return rec
		}

		// A stat after the upload could miss the new file when another storage
		// provider instance serves it, so the metadata comes from the dataprovider.
		It("returns the metadata from the dataprovider without a stat after the upload", func() {
			rec := post(context.Background(), &provider.Reference{Path: "/new.txt"})

			Expect(rec.Code).To(Equal(http.StatusCreated))
			Expect(rec.Header().Get(net.HeaderOCFileID)).To(Equal("provider$space!node"))
			Expect(rec.Header().Get(net.HeaderOCETag)).To(Equal(`"etag"`))
			Expect(rec.Header().Get(net.HeaderETag)).To(Equal(`"etag"`))
			Expect(rec.Header().Get(net.HeaderLastModified)).To(Equal("Thu, 08 Aug 2019 04:18:13 +0000"))
			Expect(rec.Header().Get(net.HeaderOCPermissions)).To(Equal("RDNVW"))
			// only the stat before the upload
			client.AssertNumberOfCalls(GinkgoT(), "Stat", 1)
		})

		// The dataprovider reads the permissions as the link owner, the uploader
		// only has the permissions of the link.
		It("derives the permissions of a public link upload from the link", func() {
			// a public link request runs as the link owner
			owner := &userpb.UserId{Idp: "https://idp.example", OpaqueId: "owner"}
			ctx := ctxpkg.ContextSetUser(context.Background(), &userpb.User{Id: owner})
			// the stat of the link root, as returned by the public storage provider
			ctx = ContextWithTokenStatInfo(ctx, &provider.ResourceInfo{
				Type:  provider.ResourceType_RESOURCE_TYPE_CONTAINER,
				Owner: owner,
				PermissionSet: &provider.ResourcePermissions{
					Stat: true, GetPath: true, CreateContainer: true, InitiateFileUpload: true,
				},
				Opaque: utils.AppendJSONToOpaque(nil, "link-share", &link.PublicShare{Token: "token"}),
			})

			rec := post(ctx, &provider.Reference{Path: "/public/token/new.txt"})

			Expect(rec.Code).To(Equal(http.StatusCreated))
			Expect(rec.Header().Get(net.HeaderOCETag)).To(Equal(`"etag"`))
			// an uploader may not do anything with the file, not what the owner may do ("RDNVW")
			Expect(rec.Header().Values(net.HeaderOCPermissions)).To(Equal([]string{""}))
			client.AssertNumberOfCalls(GinkgoT(), "Stat", 1)
		})
	})

	Describe("creation-with-upload of an empty file over an existing one", func() {
		var client *mocks.GatewayAPIClient

		BeforeEach(func() {
			client = &mocks.GatewayAPIClient{}
			s.gatewaySelector = gatewayStub{client: client}
			// the storage provider finishes an empty upload when it is initiated
			client.On("TouchFile", mock.Anything, mock.Anything).Return(&provider.TouchFileResponse{
				Status: status.NewAlreadyExists(context.Background(), nil, "already exists"),
			}, nil)
			client.On("InitiateFileUpload", mock.Anything, mock.Anything).Return(&gateway.InitiateFileUploadResponse{
				Status:    status.NewOK(context.Background()),
				Protocols: []*gateway.FileUploadProtocol{{Protocol: "tus", UploadEndpoint: "http://data/upload"}},
			}, nil)
		})

		existing := &provider.StatResponse{
			Status: status.NewOK(context.Background()),
			Info: &provider.ResourceInfo{
				Type:          provider.ResourceType_RESOURCE_TYPE_FILE,
				Id:            &provider.ResourceId{StorageId: "provider", SpaceId: "space", OpaqueId: "node"},
				Etag:          `"etag"`,
				Mtime:         &typesv1beta1.Timestamp{Seconds: 1565237893},
				PermissionSet: &provider.ResourcePermissions{Stat: true, InitiateFileUpload: true},
			},
		}

		post := func() *httptest.ResponseRecorder {
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r.Header.Set(net.HeaderTusResumable, "1.0.0")
			r.Header.Set(net.HeaderUploadLength, "0")
			r.Header.Set(net.HeaderContentType, "application/offset+octet-stream")
			rec := httptest.NewRecorder()

			s.handleTusPost(context.Background(), rec, r, map[string]string{"filename": "existing.txt"}, &provider.Reference{Path: "/existing.txt"}, zerolog.Nop())
			return rec
		}

		// there is no dataprovider response to take the metadata from
		It("returns the metadata from a stat after the upload", func() {
			client.On("Stat", mock.Anything, mock.Anything).Return(existing, nil)

			rec := post()

			Expect(rec.Code).To(Equal(http.StatusCreated))
			Expect(rec.Header().Get(net.HeaderOCFileID)).To(Equal("provider$space!node"))
			Expect(rec.Header().Get(net.HeaderOCETag)).To(Equal(`"etag"`))
			Expect(rec.Header().Get(net.HeaderETag)).To(Equal(`"etag"`))
			Expect(rec.Header().Get(net.HeaderLastModified)).To(Equal("Thu, 08 Aug 2019 04:18:13 +0000"))
			Expect(rec.Header().Get(net.HeaderOCPermissions)).ToNot(BeEmpty())
			client.AssertNumberOfCalls(GinkgoT(), "Stat", 2)
		})

		It("reports success without metadata when the stat after the upload fails", func() {
			client.On("Stat", mock.Anything, mock.Anything).Return(existing, nil).Once()
			client.On("Stat", mock.Anything, mock.Anything).Return(&provider.StatResponse{
				Status: status.NewNotFound(context.Background(), "not found"),
			}, nil).Once()

			rec := post()

			Expect(rec.Code).To(Equal(http.StatusCreated))
			Expect(rec.Header().Get(net.HeaderOCETag)).To(BeEmpty())
		})
	})

	Describe("If-Match", func() {
		var (
			client    *mocks.GatewayAPIClient
			initiated *provider.InitiateFileUploadRequest
		)

		BeforeEach(func() {
			initiated = nil
			client = &mocks.GatewayAPIClient{}
			s.gatewaySelector = gatewayStub{client: client}
			client.On("TouchFile", mock.Anything, mock.Anything).Return(&provider.TouchFileResponse{
				Status: status.NewOK(context.Background()),
			}, nil)
			client.On("InitiateFileUpload", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
				initiated = args.Get(1).(*provider.InitiateFileUploadRequest)
			}).Return(&gateway.InitiateFileUploadResponse{
				Status:    status.NewOK(context.Background()),
				Protocols: []*gateway.FileUploadProtocol{{Protocol: "tus", UploadEndpoint: "http://data/upload"}},
			}, nil)
		})

		post := func(ifMatch, length string) *httptest.ResponseRecorder {
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r.Header.Set(net.HeaderTusResumable, "1.0.0")
			r.Header.Set(net.HeaderUploadLength, length)
			r.Header.Set(net.HeaderIfMatch, ifMatch)
			rec := httptest.NewRecorder()

			meta := map[string]string{"filename": "c.txt"}
			s.handleTusPost(context.Background(), rec, r, meta, &provider.Reference{Path: "/c.txt"}, zerolog.Nop())
			return rec
		}

		existing := func() {
			client.On("Stat", mock.Anything, mock.Anything).Return(&provider.StatResponse{
				Status: status.NewOK(context.Background()),
				Info:   &provider.ResourceInfo{Type: provider.ResourceType_RESOURCE_TYPE_FILE, Etag: `"etag"`},
			}, nil)
		}
		missing := func() {
			client.On("Stat", mock.Anything, mock.Anything).Return(&provider.StatResponse{
				Status: status.NewNotFound(context.Background(), "not found"),
			}, nil)
		}

		It("refuses to create a missing file", func() {
			missing()
			Expect(post(`"abc"`, "1").Code).To(Equal(http.StatusPreconditionFailed))
			client.AssertNotCalled(GinkgoT(), "InitiateFileUpload", mock.Anything, mock.Anything)
		})

		It("refuses to create a missing empty file", func() {
			missing()
			Expect(post(`"abc"`, "0").Code).To(Equal(http.StatusPreconditionFailed))
			client.AssertNotCalled(GinkgoT(), "TouchFile", mock.Anything, mock.Anything)
		})

		It("refuses * for a missing file", func() {
			missing()
			Expect(post("*", "1").Code).To(Equal(http.StatusPreconditionFailed))
		})

		It("accepts * for an existing file", func() {
			existing()
			Expect(post("*", "1").Code).To(Equal(http.StatusCreated))
			Expect(initiated.GetIfMatch()).To(Equal("*"))
		})

		It("passes a matching etag on to the storage, which checks it again when the upload is finished", func() {
			existing()
			Expect(post(`"etag"`, "1").Code).To(Equal(http.StatusCreated))
			Expect(initiated.GetIfMatch()).To(Equal(`"etag"`))
		})

		It("refuses another etag", func() {
			existing()
			Expect(post(`"abc"`, "1").Code).To(Equal(http.StatusPreconditionFailed))
		})
	})
})
