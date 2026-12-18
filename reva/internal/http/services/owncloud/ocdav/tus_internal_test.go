// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocdav

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc"

	"github.com/opencloud-eu/opencloud/reva/internal/http/services/owncloud/ocdav/config"
	"github.com/opencloud-eu/opencloud/reva/internal/http/services/owncloud/ocdav/net"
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
