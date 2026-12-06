package workflow

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"

	gatewayv1beta1 "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userv1beta1 "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	providerv1beta1 "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	types "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/go-chi/chi/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	revactx "github.com/opencloud-eu/reva/v3/pkg/ctx"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/status"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/reva/v3/pkg/storagespace"
	"github.com/opencloud-eu/reva/v3/pkg/utils"
	cs3mocks "github.com/opencloud-eu/reva/v3/tests/cs3mocks/mocks"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc"
	grpcmetadata "google.golang.org/grpc/metadata"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/webdav/pkg/constants"
	"github.com/opencloud-eu/opencloud/services/webdav/pkg/dav/requests"
	"github.com/opencloud-eu/opencloud/services/webdav/pkg/generator"
	"github.com/opencloud-eu/opencloud/services/webdav/pkg/thumbnail"
	"github.com/opencloud-eu/opencloud/services/webdav/pkg/thumbnail/cache"
)

// testJPEG returns a valid JPEG of the given dimensions.
func testJPEG(w, h int) []byte {
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	_ = jpeg.Encode(&buf, img, nil)
	return buf.Bytes()
}

// spaceRef builds a space-ID based reference (ResourceId + relative path), the
// shape ParseThumbnailRequest produces for dav/spaces/{id}/... requests.
func spaceRef(spaceID, relPath string) *providerv1beta1.Reference {
	rid, _ := storagespace.ParseID(spaceID)
	return &providerv1beta1.Reference{
		ResourceId: &rid,
		Path:       utils.MakeRelativePath(relPath),
	}
}

var _ = Describe("matchOperation", func() {
	w := &ThumbnailWorkflow{}

	It("stretches for the resize processor and allows upscaling", func() {
		op, noUpscale := w.matchOperation(&requests.ThumbnailRequest{Processor: "resize"}, "image/jpeg")
		Expect(op).To(Equal(generator.OpStretch))
		Expect(noUpscale).To(BeFalse())
	})

	It("fills for the fill processor and allows upscaling", func() {
		op, noUpscale := w.matchOperation(&requests.ThumbnailRequest{Processor: "fill"}, "image/jpeg")
		Expect(op).To(Equal(generator.OpFill))
		Expect(noUpscale).To(BeFalse())
	})

	It("treats the thumbnail processor as fill (square tiles) and allows upscaling", func() {
		op, noUpscale := w.matchOperation(&requests.ThumbnailRequest{Processor: "thumbnail"}, "image/jpeg")
		Expect(op).To(Equal(generator.OpFill))
		Expect(noUpscale).To(BeFalse())
	})

	It("fits in for the fit processor and suppresses upscaling", func() {
		op, noUpscale := w.matchOperation(&requests.ThumbnailRequest{Processor: "fit"}, "image/jpeg")
		Expect(op).To(Equal(generator.OpFitIn))
		Expect(noUpscale).To(BeTrue())
	})

	It("fits in for the fit-in processor and suppresses upscaling", func() {
		op, noUpscale := w.matchOperation(&requests.ThumbnailRequest{Processor: "fit-in"}, "image/jpeg")
		Expect(op).To(Equal(generator.OpFitIn))
		Expect(noUpscale).To(BeTrue())
	})

	It("defaults to fill for non-gif sources without a processor and allows upscaling", func() {
		op, noUpscale := w.matchOperation(&requests.ThumbnailRequest{Width: 64, Height: 64}, "image/jpeg")
		Expect(op).To(Equal(generator.OpFill))
		Expect(noUpscale).To(BeFalse())
	})

	It("stretches gifs by default (resize for gifs) and allows upscaling", func() {
		op, noUpscale := w.matchOperation(&requests.ThumbnailRequest{Width: 64, Height: 64}, "image/gif")
		Expect(op).To(Equal(generator.OpStretch))
		Expect(noUpscale).To(BeFalse())
	})

	It("fits in when an axis is unconstrained, there is nothing to crop to", func() {
		op, noUpscale := w.matchOperation(&requests.ThumbnailRequest{Width: 0, Height: 512}, "image/jpeg")
		Expect(op).To(Equal(generator.OpFitIn))
		Expect(noUpscale).To(BeTrue())
	})
})

func newTestRequest(path string, token string, filePath string) *http.Request {
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set(revactx.TokenHeader, token)

	ctx := req.Context()
	ctx = context.WithValue(ctx, constants.ContextKeyPath, filePath)
	ctx = context.WithValue(ctx, constants.ContextKeyID, "storageid$spaceid!opaqueid")
	req = req.WithContext(ctx)

	return req
}

func newPublicLinkRequest(url string, token string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, url, nil)

	ctx := req.Context()
	filePath := strings.TrimPrefix(url, "/dav/public-files/"+token+"/")
	if idx := strings.Index(filePath, "?"); idx >= 0 {
		filePath = filePath[:idx]
	}
	ctx = context.WithValue(ctx, constants.ContextKeyPath, filePath)

	rctx := chi.NewRouteContext()
	rctx.URLParams.Keys = append(rctx.URLParams.Keys, "token")
	rctx.URLParams.Values = append(rctx.URLParams.Values, token)
	ctx = context.WithValue(ctx, chi.RouteCtxKey, rctx)

	req = req.WithContext(ctx)

	return req
}

// setupPreprocessTest wires the gateway mock for a file with the given mime
// type and returns a workflow, generator server and a capture of what the
// generator received.
func setupPreprocessTest(
	t GinkgoTInterface,
	gatewayClient *cs3mocks.GatewayAPIClient,
	logger log.Logger,
	testCache cache.ThumbnailCache,
	mimeType string,
	filePath string,
	downloadBody []byte,
) (*ThumbnailWorkflow, *capturedUpload) {
	wf, err := NewWorkflow(
		WithGeneratorURL("http://generator-test"),
		WithCache(testCache),
		WithHTTPClient(&http.Client{}),
		WithWebdavNamespace("/users/{{.Id.OpaqueId}}"),
		WithSourceTypes(thumbnail.NewSourceTypes(nil)),
		WithFormats(generator.NewFormats(nil)),
		WithTypeMapping(thumbnail.NewTypeMapping(nil)),
		WithLogger(logger),
		WithStater(NewGatewayStater(pool.GetSelector[gatewayv1beta1.GatewayAPIClient](
			"GatewaySelector", "test.gateway",
			func(cc grpc.ClientConnInterface) gatewayv1beta1.GatewayAPIClient { return gatewayClient })),
		),
		WithFileDownloader(NewGatewayFileDownloader(pool.GetSelector[gatewayv1beta1.GatewayAPIClient](
			"GatewaySelector", "test.gateway",
			func(cc grpc.ClientConnInterface) gatewayv1beta1.GatewayAPIClient { return gatewayClient }), &http.Client{})),
		WithSpaceLookup(NewGatewaySpaceLookup(pool.GetSelector[gatewayv1beta1.GatewayAPIClient](
			"GatewaySelector", "test.gateway",
			func(cc grpc.ClientConnInterface) gatewayv1beta1.GatewayAPIClient { return gatewayClient }))),
	)
	Expect(err).ToNot(HaveOccurred())

	gatewayClient.On("ListStorageSpaces", mock.Anything, mock.Anything).Return(&providerv1beta1.ListStorageSpacesResponse{
		Status: status.NewOK(context.Background()),
		StorageSpaces: []*providerv1beta1.StorageSpace{
			{
				Id:        &providerv1beta1.StorageSpaceId{OpaqueId: "storageid$spaceid"},
				SpaceType: "project",
				Root:      &providerv1beta1.ResourceId{StorageId: "storageid", SpaceId: "spaceid", OpaqueId: "opaqueid"},
			},
		},
	}, nil)

	gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
		return strings.Contains(req.Ref.Path, filePath)
	})).Return(&providerv1beta1.StatResponse{
		Status: status.NewOK(context.Background()),
		Info: &providerv1beta1.ResourceInfo{
			Type:          providerv1beta1.ResourceType_RESOURCE_TYPE_FILE,
			PermissionSet: &providerv1beta1.ResourcePermissions{InitiateFileDownload: true},
			MimeType:      mimeType,
			Size:          uint64(len(downloadBody)),
			Checksum:      &providerv1beta1.ResourceChecksum{Sum: "1f0c9f1b6e4b4b2a9c1d7f3e8a5b6c7d8e9f0a1b"},
		},
	}, nil)

	storageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write(downloadBody)
	}))
	t.Cleanup(storageServer.Close)

	gatewayClient.On("InitiateFileDownload", mock.Anything, mock.Anything).Return(&gatewayv1beta1.InitiateFileDownloadResponse{
		Status: status.NewOK(context.Background()),
		Protocols: []*gatewayv1beta1.FileDownloadProtocol{
			{Protocol: "spaces", DownloadEndpoint: storageServer.URL, Token: "download-token"},
		},
	}, nil)

	captured := &capturedUpload{}
	generatorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured.path = r.URL.Path
		if err := r.ParseMultipartForm(10 << 20); err == nil {
			for _, fh := range r.MultipartForm.File["image"] {
				captured.filename = filepath.Base(fh.Filename)
				captured.contentType = fh.Header.Get("Content-Type")
				file, ferr := fh.Open()
				if ferr != nil {
					continue
				}
				captured.data, _ = io.ReadAll(file)
				file.Close()
			}
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("thumbnail-output"))
	}))
	t.Cleanup(generatorSrv.Close)

	wf.generatorURL = generatorSrv.URL
	return wf, captured
}

type capturedUpload struct {
	path        string
	filename    string
	contentType string
	data        []byte
}

var _ = Describe("ThumbnailWorkflow", func() {
	var (
		wf            *ThumbnailWorkflow
		gatewayClient *cs3mocks.GatewayAPIClient
		generatorSrv  *httptest.Server
		logger        log.Logger
		testToken     string
		testCache     cache.ThumbnailCache
	)

	const publicLinkToken = "abc123public"

	BeforeEach(func() {
		pool.RemoveSelector("GatewaySelector" + "test.gateway")
		gatewayClient = &cs3mocks.GatewayAPIClient{}
		gatewaySelector := pool.GetSelector[gatewayv1beta1.GatewayAPIClient](
			"GatewaySelector",
			"test.gateway",
			func(cc grpc.ClientConnInterface) gatewayv1beta1.GatewayAPIClient {
				return gatewayClient
			},
		)

		logger = log.NewLogger()
		testToken = "test-reva-token"
		testCache = cache.NewInMemoryCache()

		var err error
		wf, err = NewWorkflow(
			WithGeneratorURL("http://generator-test"),
			WithCache(testCache),
			WithHTTPClient(&http.Client{}),
			WithWebdavNamespace("/users/{{.Id.OpaqueId}}"),
			WithSourceTypes(thumbnail.NewSourceTypes(nil)),
			WithFormats(generator.NewFormats(nil)),
			WithTypeMapping(thumbnail.NewTypeMapping(nil)),
			WithLogger(logger),
			WithStater(NewGatewayStater(gatewaySelector)),
			WithFileDownloader(NewGatewayFileDownloader(gatewaySelector, &http.Client{})),
			WithSpaceLookup(NewGatewaySpaceLookup(gatewaySelector)),
			WithUserResolver(NewGatewayUserResolver(gatewaySelector)),
		)
		Expect(err).ToNot(HaveOccurred())

		// The space lookup resolves path-only references to a space root. Public
		// link paths (/public/<token>/...) resolve to the public storage provider;
		// user home paths resolve to the users storage provider.
		gatewayClient.On("WhoAmI", mock.Anything, mock.Anything).Maybe().Return(&gatewayv1beta1.WhoAmIResponse{
			Status: status.NewOK(context.Background()),
			User: &userv1beta1.User{
				Id:       &userv1beta1.UserId{Idp: "https://opencloud-server:9200", OpaqueId: "test-opaque", Type: userv1beta1.UserType_USER_TYPE_PRIMARY},
				Username: "test",
			},
		}, nil)

		gatewayClient.On("ListStorageSpaces", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.ListStorageSpacesRequest) bool {
			return req.GetOpaque() != nil && req.GetOpaque().GetMap()["path"] != nil
		})).Maybe().Return(&providerv1beta1.ListStorageSpacesResponse{
			Status: status.NewOK(context.Background()),
			StorageSpaces: []*providerv1beta1.StorageSpace{
				{Id: &providerv1beta1.StorageSpaceId{OpaqueId: "users-space"}, SpaceType: "project", Root: &providerv1beta1.ResourceId{StorageId: "storage-users", SpaceId: "users-space", OpaqueId: "users-opaque"}},
			},
		}, nil)

		gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
			return strings.Contains(req.Ref.Path, "test.jpg") || strings.Contains(req.Ref.Path, "test.png")
		})).Return(&providerv1beta1.StatResponse{
			Status: status.NewOK(context.Background()),
			Info: &providerv1beta1.ResourceInfo{
				Type:          providerv1beta1.ResourceType_RESOURCE_TYPE_FILE,
				PermissionSet: &providerv1beta1.ResourcePermissions{InitiateFileDownload: true},
				MimeType:      "image/jpeg",
				Size:          1024,
				Checksum: &providerv1beta1.ResourceChecksum{
					// SHA-1 of "test.jpg", used as a realistic content checksum so the on-disk cache shard looks like a normal hash.
					Sum:  "cb56752477cae6405f85b131872c60d21b967c6a",
					Type: providerv1beta1.ResourceChecksumType_RESOURCE_CHECKSUM_TYPE_SHA1,
				},
			},
		}, nil)
	})

	AfterEach(func() {
		if generatorSrv != nil {
			generatorSrv.Close()
		}
		pool.RemoveSelector("GatewaySelector" + "test.gateway")
	})

	Describe("full miss path", func() {
		It("should download file, call generator, cache result, and return thumbnail", func() {
			downloadBody := testJPEG(800, 600)

			storageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				Expect(r.Header.Get(revactx.TokenHeader)).To(Equal(testToken))
				w.WriteHeader(http.StatusOK)
				w.Write(downloadBody)
			}))
			defer storageServer.Close()

			gatewayClient.On("InitiateFileDownload", mock.Anything, mock.Anything).Return(&gatewayv1beta1.InitiateFileDownloadResponse{
				Status: status.NewOK(context.Background()),
				Protocols: []*gatewayv1beta1.FileDownloadProtocol{
					{
						Protocol:         "spaces",
						DownloadEndpoint: storageServer.URL,
						Token:            "download-token",
					},
				},
			}, nil)

			thumbBytes := []byte("thumbnail-output")

			generatorSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				Expect(r.Method).To(Equal(http.MethodPost))
				Expect(r.Header.Get("Content-Type")).To(ContainSubstring("multipart/form-data"))

				body, _ := io.ReadAll(r.Body)
				Expect(body).To(ContainElement(downloadBody[0]))

				w.WriteHeader(http.StatusOK)
				w.Write(thumbBytes)
			}))
			defer generatorSrv.Close()

			wf.generatorURL = generatorSrv.URL

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "test.jpg"),
				Filename: "test.jpg",
				Width:    128,
				Height:   128,
			}

			result, err := wf.Execute(context.Background(), tr, testToken, logger)
			data, contentType := result.Data, result.ContentType
			Expect(err).ToNot(HaveOccurred())
			Expect(data).To(Equal(thumbBytes))
			Expect(contentType).To(Equal("image/jpeg"))

			cached, err := testCache.Get(thumbnailStorageKey("cb56752477cae6405f85b131872c60d21b967c6a", "image/jpeg", 128, 128, "jpg", "fill"))
			Expect(err).ToNot(HaveOccurred())
			Expect(cached).To(Equal(thumbBytes))
		})
	})

	Describe("path-only /webdav/ reference", func() {
		It("resolves the token owner via WhoAmI when no username is in the URL", func() {
			var statRef *providerv1beta1.Reference

			gatewayClient.On("WhoAmI", mock.Anything, mock.MatchedBy(func(req *gatewayv1beta1.WhoAmIRequest) bool {
				return req.GetToken() == testToken
			})).Return(&gatewayv1beta1.WhoAmIResponse{
				Status: status.NewOK(context.Background()),
				User: &userv1beta1.User{
					Id: &userv1beta1.UserId{
						Idp:      "https://opencloud-server:9200",
						OpaqueId: "test-opaque",
						Type:     userv1beta1.UserType_USER_TYPE_PRIMARY,
					},
					Username: "test",
				},
			}, nil)

			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
				statRef = req.GetRef()
				return strings.Contains(req.GetRef().GetPath(), "photo.jpeg")
			})).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(context.Background()),
				Info: &providerv1beta1.ResourceInfo{
					Type:          providerv1beta1.ResourceType_RESOURCE_TYPE_FILE,
					PermissionSet: &providerv1beta1.ResourcePermissions{InitiateFileDownload: true},
					MimeType:      "image/jpeg",
					Size:          1024,
					Checksum:      &providerv1beta1.ResourceChecksum{Sum: "webdavchecksum"},
				},
			}, nil)

			downloadBody := testJPEG(800, 600)
			var downloadRef *providerv1beta1.Reference

			storageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write(downloadBody)
			}))
			defer storageServer.Close()

			gatewayClient.On("InitiateFileDownload", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.InitiateFileDownloadRequest) bool {
				downloadRef = req.GetRef()
				return strings.Contains(req.GetRef().GetPath(), "photo.jpeg")
			})).Return(&gatewayv1beta1.InitiateFileDownloadResponse{
				Status: status.NewOK(context.Background()),
				Protocols: []*gatewayv1beta1.FileDownloadProtocol{
					{Protocol: "spaces", DownloadEndpoint: storageServer.URL, Token: "download-token"},
				},
			}, nil)

			generatorSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write([]byte("webdav-thumbnail"))
			}))
			defer generatorSrv.Close()
			wf.generatorURL = generatorSrv.URL

			tr := &requests.ThumbnailRequest{
				Ref:      &providerv1beta1.Reference{Path: "photo.jpeg"},
				Filename: "photo.jpeg",
				Width:    36,
				Height:   36,
			}

			result, err := wf.Execute(context.Background(), tr, testToken, logger)
			data, contentType := result.Data, result.ContentType
			Expect(err).ToNot(HaveOccurred())
			Expect(contentType).To(Equal("image/jpeg"))
			Expect(data).To(Equal([]byte("webdav-thumbnail")))

			// No username in the URL: the token owner (test) is resolved via WhoAmI.
			Expect(statRef.GetResourceId()).ToNot(BeNil())
			Expect(statRef.GetPath()).To(Equal("./users/test-opaque/photo.jpeg"))
			Expect(downloadRef.GetResourceId()).ToNot(BeNil())
			Expect(downloadRef.GetPath()).To(Equal("./users/test-opaque/photo.jpeg"))
		})
	})

	Describe("path-only reference for another user's file", func() {
		It("returns ErrNotFound when no storage space owns the path", func() {
			// Mirrors the acceptance scenario where Brian requests a preview of
			// Alice's file: the URL carries Alice's username (identifier) but the
			// request is authenticated as Brian. The path absolutizes to
			// /users/Alice/parent.txt, which no storage space visible to Brian
			// owns, so the space lookup returns none and the workflow must
			// surface 404 rather than a server error.

			// Drop the BeforeEach ListStorageSpaces mock (which resolves any path
			// to a space) so this test's "no space" expectation is the one that
			// matches. The username-scoped tests still rely on it.
			for i := len(gatewayClient.ExpectedCalls) - 1; i >= 0; i-- {
				if gatewayClient.ExpectedCalls[i].Method == "ListStorageSpaces" {
					gatewayClient.ExpectedCalls = append(
						gatewayClient.ExpectedCalls[:i],
						gatewayClient.ExpectedCalls[i+1:]...,
					)
				}
			}

			gatewayClient.On("GetUserByClaim", mock.Anything, mock.MatchedBy(func(req *userv1beta1.GetUserByClaimRequest) bool {
				return req.GetClaim() == "username" && req.GetValue() == "Alice"
			})).Return(&userv1beta1.GetUserByClaimResponse{
				Status: status.NewOK(context.Background()),
				User: &userv1beta1.User{
					Id: &userv1beta1.UserId{
						Idp:      "https://opencloud-server:9200",
						OpaqueId: "alice-opaque",
						Type:     userv1beta1.UserType_USER_TYPE_PRIMARY,
					},
					Username: "Alice",
				},
			}, nil)

			gatewayClient.On("ListStorageSpaces", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.ListStorageSpacesRequest) bool {
				m := req.GetOpaque().GetMap()
				return m["path"] != nil &&
					string(m["path"].GetValue()) == "/users/alice-opaque/parent.txt" &&
					m["unique"] != nil &&
					string(m["unique"].GetValue()) == "true"
			})).Return(&providerv1beta1.ListStorageSpacesResponse{
				Status:        status.NewOK(context.Background()),
				StorageSpaces: []*providerv1beta1.StorageSpace{},
			}, nil)

			tr := &requests.ThumbnailRequest{
				Ref:        &providerv1beta1.Reference{Path: "parent.txt"},
				Filename:   "parent.txt",
				Width:      32,
				Height:     32,
				Identifier: "Alice",
			}

			_, err := wf.Execute(context.Background(), tr, testToken, logger)
			Expect(err).To(HaveOccurred())
			Expect(errors.Is(err, ErrNotFound)).To(BeTrue())
		})
	})

	Describe("space-scoped reference", func() {
		It("anchors stat and download at the space ResourceId, not a path mount", func() {
			const (
				spaceID = "f7a965c2-17ad-476c-893c-f8aa2fbfec3a"
				storage = "storage-users-1"
			)
			ssid := storage + "$" + spaceID

			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
				rid := req.GetRef().GetResourceId()
				return rid != nil &&
					rid.StorageId == storage &&
					rid.SpaceId == spaceID &&
					req.GetRef().Path == "./photo.jpeg"
			})).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(context.Background()),
				Info: &providerv1beta1.ResourceInfo{
					Type:          providerv1beta1.ResourceType_RESOURCE_TYPE_FILE,
					PermissionSet: &providerv1beta1.ResourcePermissions{InitiateFileDownload: true},
					MimeType:      "image/jpeg",
					Size:          1024,
					Checksum:      &providerv1beta1.ResourceChecksum{Sum: "spacechecksum"},
				},
			}, nil)

			downloadBody := testJPEG(800, 600)
			var downloadRef *providerv1beta1.Reference

			storageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write(downloadBody)
			}))
			defer storageServer.Close()

			gatewayClient.On("InitiateFileDownload", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.InitiateFileDownloadRequest) bool {
				downloadRef = req.GetRef()
				rid := downloadRef.GetResourceId()
				return rid != nil && rid.StorageId == storage && rid.SpaceId == spaceID
			})).Return(&gatewayv1beta1.InitiateFileDownloadResponse{
				Status: status.NewOK(context.Background()),
				Protocols: []*gatewayv1beta1.FileDownloadProtocol{
					{Protocol: "spaces", DownloadEndpoint: storageServer.URL, Token: "download-token"},
				},
			}, nil)

			generatorSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write([]byte("space-thumbnail"))
			}))
			defer generatorSrv.Close()
			wf.generatorURL = generatorSrv.URL

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef(ssid, "photo.jpeg"),
				Filename: "photo.jpeg",
				Width:    36,
				Height:   36,
			}

			result, err := wf.Execute(context.Background(), tr, testToken, logger)
			data, contentType := result.Data, result.ContentType
			Expect(err).ToNot(HaveOccurred())
			Expect(contentType).To(Equal("image/jpeg"))
			Expect(data).To(Equal([]byte("space-thumbnail")))

			Expect(downloadRef.GetResourceId().StorageId).To(Equal(storage))
			Expect(downloadRef.GetResourceId().SpaceId).To(Equal(spaceID))
		})

		It("uses the shares space ResourceId directly for a shared file (no space lookup)", func() {
			// Regression: dav/spaces/{shares-space-id}/... requests must anchor stat
			// and download at the shares storage provider's ResourceId, not fall
			// back to a path-based space lookup that cannot resolve the share.
			const (
				sharesStorage = "a0ca6a90-a365-4782-871e-d44447bbc668"
				sharesSpace   = "a0ca6a90-a365-4782-871e-d44447bbc668"
				shareID       = "some-share-opaque-id"
			)
			ssid := sharesStorage + "$" + sharesSpace + "!" + shareID

			var statRef *providerv1beta1.Reference

			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
				statRef = req.GetRef()
				rid := req.GetRef().GetResourceId()
				return rid != nil &&
					rid.StorageId == sharesStorage &&
					rid.SpaceId == sharesSpace &&
					rid.OpaqueId == shareID &&
					req.GetRef().Path == "./lorem.txt"
			})).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(context.Background()),
				Info: &providerv1beta1.ResourceInfo{
					Type:          providerv1beta1.ResourceType_RESOURCE_TYPE_FILE,
					PermissionSet: &providerv1beta1.ResourcePermissions{InitiateFileDownload: true},
					MimeType:      "image/jpeg",
					Size:          1024,
					Checksum:      &providerv1beta1.ResourceChecksum{Sum: "sharechecksum"},
				},
			}, nil)

			downloadBody := testJPEG(800, 600)
			var downloadRef *providerv1beta1.Reference

			storageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write(downloadBody)
			}))
			defer storageServer.Close()

			gatewayClient.On("InitiateFileDownload", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.InitiateFileDownloadRequest) bool {
				downloadRef = req.GetRef()
				rid := downloadRef.GetResourceId()
				return rid != nil &&
					rid.StorageId == sharesStorage &&
					rid.SpaceId == sharesSpace &&
					rid.OpaqueId == shareID
			})).Return(&gatewayv1beta1.InitiateFileDownloadResponse{
				Status: status.NewOK(context.Background()),
				Protocols: []*gatewayv1beta1.FileDownloadProtocol{
					{Protocol: "spaces", DownloadEndpoint: storageServer.URL, Token: "download-token"},
				},
			}, nil)

			generatorSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write([]byte("share-thumbnail"))
			}))
			defer generatorSrv.Close()
			wf.generatorURL = generatorSrv.URL

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef(ssid, "lorem.txt"),
				Filename: "lorem.txt",
				Width:    36,
				Height:   36,
			}

			result, err := wf.Execute(context.Background(), tr, testToken, logger)
			data, contentType := result.Data, result.ContentType
			Expect(err).ToNot(HaveOccurred())
			Expect(contentType).To(Equal("image/jpeg"))
			Expect(data).To(Equal([]byte("share-thumbnail")))

			// The shares space ResourceId is used verbatim; no lookup was needed.
			Expect(statRef.GetResourceId().StorageId).To(Equal(sharesStorage))
			Expect(statRef.GetResourceId().SpaceId).To(Equal(sharesSpace))
			Expect(statRef.GetResourceId().OpaqueId).To(Equal(shareID))
			Expect(downloadRef.GetResourceId().StorageId).To(Equal(sharesStorage))
			Expect(downloadRef.GetResourceId().SpaceId).To(Equal(sharesSpace))
			Expect(downloadRef.GetResourceId().OpaqueId).To(Equal(shareID))
		})
	})

	Describe("username-scoped reference", func() {
		It("resolves a username identifier to the user's home path via GetUserByClaim", func() {
			var (
				statRef  *providerv1beta1.Reference
				claimCtx context.Context
			)

			gatewayClient.On("GetUserByClaim", mock.MatchedBy(func(ctx context.Context) bool {
				claimCtx = ctx
				return true
			}), mock.MatchedBy(func(req *userv1beta1.GetUserByClaimRequest) bool {
				return req.GetClaim() == "username" && req.GetValue() == "alice"
			})).Return(&userv1beta1.GetUserByClaimResponse{
				Status: status.NewOK(context.Background()),
				User: &userv1beta1.User{
					Id: &userv1beta1.UserId{
						Idp:      "https://opencloud-server:9200",
						OpaqueId: "alice-opaque",
						Type:     userv1beta1.UserType_USER_TYPE_PRIMARY,
					},
					Username: "alice",
				},
			}, nil)

			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
				statRef = req.GetRef()
				return strings.Contains(req.GetRef().GetPath(), "photo.jpeg")
			})).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(context.Background()),
				Info: &providerv1beta1.ResourceInfo{
					Type:          providerv1beta1.ResourceType_RESOURCE_TYPE_FILE,
					PermissionSet: &providerv1beta1.ResourcePermissions{InitiateFileDownload: true},
					MimeType:      "image/jpeg",
					Size:          1024,
					Checksum:      &providerv1beta1.ResourceChecksum{Sum: "userchecksum"},
				},
			}, nil)

			downloadBody := testJPEG(800, 600)
			var downloadRef *providerv1beta1.Reference

			storageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write(downloadBody)
			}))
			defer storageServer.Close()

			gatewayClient.On("InitiateFileDownload", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.InitiateFileDownloadRequest) bool {
				downloadRef = req.GetRef()
				return strings.Contains(req.GetRef().GetPath(), "photo.jpeg")
			})).Return(&gatewayv1beta1.InitiateFileDownloadResponse{
				Status: status.NewOK(context.Background()),
				Protocols: []*gatewayv1beta1.FileDownloadProtocol{
					{Protocol: "spaces", DownloadEndpoint: storageServer.URL, Token: "download-token"},
				},
			}, nil)

			generatorSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write([]byte("user-thumbnail"))
			}))
			defer generatorSrv.Close()
			wf.generatorURL = generatorSrv.URL

			tr := &requests.ThumbnailRequest{
				Ref:        &providerv1beta1.Reference{Path: "photo.jpeg"},
				Filename:   "photo.jpeg",
				Width:      36,
				Height:     36,
				Identifier: "alice",
			}

			result, err := wf.Execute(context.Background(), tr, testToken, logger)
			data, contentType := result.Data, result.ContentType
			Expect(err).ToNot(HaveOccurred())
			Expect(contentType).To(Equal("image/jpeg"))
			Expect(data).To(Equal([]byte("user-thumbnail")))

			// The username from the URL (alice) is resolved via GetUserByClaim and
			// the path is absolutized under alice's home, not the token owner's.
			// The lookup carries the requester's token, because the user provider
			// searches the requester's tenant.
			md, _ := grpcmetadata.FromOutgoingContext(claimCtx)
			Expect(md.Get(revactx.TokenHeader)).To(ConsistOf(testToken))
			Expect(statRef.GetResourceId()).ToNot(BeNil())
			Expect(statRef.GetPath()).To(Equal("./users/alice-opaque/photo.jpeg"))
			Expect(downloadRef.GetResourceId()).ToNot(BeNil())
			Expect(downloadRef.GetPath()).To(Equal("./users/alice-opaque/photo.jpeg"))
		})
	})

	Describe("preprocessing", func() {
		It("passes direct image mimes through to the generator unchanged", func() {
			pngBytes, err := os.ReadFile(filepath.Join("..", "..", "preprocessor", "test_assets", "noise.png"))
			Expect(err).ToNot(HaveOccurred())

			wf2, captured := setupPreprocessTest(GinkgoT(), gatewayClient, logger, testCache, "image/png", "img.png", pngBytes)

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "img.png"),
				Filename: "img.png",
				Width:    64,
				Height:   64,
			}

			_, err = wf2.Execute(context.Background(), tr, testToken, logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(captured.data).To(Equal(pngBytes))
		})

		It("streams an announced type without a converter through untouched", func() {
			pdfBytes := []byte("%PDF-1.4 not really a pdf")

			wf2, captured := setupPreprocessTest(GinkgoT(), gatewayClient, logger, testCache, "application/pdf", "doc.pdf", pdfBytes)
			wf2.sourceTypes = thumbnail.NewSourceTypes([]string{"application/pdf"})

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "doc.pdf"),
				Filename: "doc.pdf",
				Width:    64,
				Height:   64,
			}

			_, err := wf2.Execute(context.Background(), tr, testToken, logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(captured.data).To(Equal(pdfBytes))
			Expect(captured.contentType).To(Equal("application/pdf"), "the generator sees the file's own type, not a guess")
		})

		It("keeps what a converter made, under one key for the whole file", func() {
			wf2, captured := setupPreprocessTest(GinkgoT(), gatewayClient, logger, testCache, "text/plain", "notes.txt", []byte("some text"))

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "notes.txt"),
				Filename: "notes.txt",
				Width:    64,
				Height:   64,
			}

			_, err := wf2.Execute(context.Background(), tr, testToken, logger)
			Expect(err).ToNot(HaveOccurred())

			cached, err := testCache.Get(sourceStorageKey("1f0c9f1b6e4b4b2a9c1d7f3e8a5b6c7d8e9f0a1b", "text/plain", "oc-text"))
			Expect(err).ToNot(HaveOccurred())
			Expect(cached).To(Equal(captured.data), "the rendered image is kept as the source, not per size")
		})

		It("sends the kept source instead of extracting a second time", func() {
			pngBytes, err := os.ReadFile(filepath.Join("..", "..", "preprocessor", "test_assets", "noise.png"))
			Expect(err).ToNot(HaveOccurred())
			Expect(testCache.Put(sourceStorageKey("1f0c9f1b6e4b4b2a9c1d7f3e8a5b6c7d8e9f0a1b", "text/plain", "oc-text"), pngBytes)).To(Succeed())

			//rendering the text would make another image, so what reaches the
			//generator can only come from the cache
			wf2, captured := setupPreprocessTest(GinkgoT(), gatewayClient, logger, testCache, "text/plain", "notes.txt", []byte("some text"))

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "notes.txt"),
				Filename: "notes.txt",
				Width:    128,
				Height:   128,
			}

			_, err = wf2.Execute(context.Background(), tr, testToken, logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(captured.data).To(Equal(pngBytes))
		})

		It("asks once for a file that carries nothing, whatever size follows", func() {
			Expect(testCache.Put(sourceStorageKey("1f0c9f1b6e4b4b2a9c1d7f3e8a5b6c7d8e9f0a1b", "text/plain", "oc-text"), nil)).To(Succeed())

			wf2, captured := setupPreprocessTest(GinkgoT(), gatewayClient, logger, testCache, "text/plain", "notes.txt", []byte("some text"))

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "notes.txt"),
				Filename: "notes.txt",
				Width:    256,
				Height:   256,
			}

			_, err := wf2.Execute(context.Background(), tr, testToken, logger)
			Expect(err).To(MatchError(ErrNoThumbnail))
			Expect(captured.data).To(BeEmpty(), "the generator is not asked at all")

			_, err = testCache.Get(thumbnailStorageKey("1f0c9f1b6e4b4b2a9c1d7f3e8a5b6c7d8e9f0a1b", "text/plain", 256, 256, "jpg", "fill"))
			Expect(err).To(MatchError(cache.ErrCacheMiss), "only the source entry says there is nothing")
		})

		It("does not take another extractor's empty answer", func() {
			Expect(testCache.Put(sourceStorageKey("1f0c9f1b6e4b4b2a9c1d7f3e8a5b6c7d8e9f0a1b", "text/plain", "tika"), nil)).To(Succeed())

			wf2, captured := setupPreprocessTest(GinkgoT(), gatewayClient, logger, testCache, "text/plain", "notes.txt", []byte("some text"))

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "notes.txt"),
				Filename: "notes.txt",
				Width:    64,
				Height:   64,
			}

			_, err := wf2.Execute(context.Background(), tr, testToken, logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(captured.data).ToNot(BeEmpty())
		})

		It("renders text files to an image", func() {
			text := []byte("This is a test text for thumbnail rendering")

			wf2, captured := setupPreprocessTest(GinkgoT(), gatewayClient, logger, testCache, "text/plain", "notes.txt", text)

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "notes.txt"),
				Filename: "notes.txt",
				Width:    64,
				Height:   64,
			}

			_, err := wf2.Execute(context.Background(), tr, testToken, logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(captured.data).ToNot(BeEmpty())
			Expect(captured.data).ToNot(Equal(text))
		})

		It("passes gif files through to the generator undecoded", func() {
			gifBytes, err := os.ReadFile(filepath.Join("..", "..", "preprocessor", "test_assets", "noise.gif"))
			Expect(err).ToNot(HaveOccurred())

			wf2, captured := setupPreprocessTest(GinkgoT(), gatewayClient, logger, testCache, "image/gif", "anim.gif", gifBytes)

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "anim.gif"),
				Filename: "anim.gif",
				Width:    64,
				Height:   64,
			}

			_, err = wf2.Execute(context.Background(), tr, testToken, logger)
			Expect(err).ToNot(HaveOccurred())
			// Gifs are image/* and must reach the generator byte-for-byte; the
			// generator (imagor or thumbnailer) handles multi-frame resizing.
			Expect(captured.data).To(Equal(gifBytes))
		})

		It("returns an error when the file cannot be converted to an image", func() {
			tikaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer tikaSrv.Close()

			wf2, _ := setupPreprocessTest(GinkgoT(), gatewayClient, logger, testCache, "audio/mpeg", "bad.mp3", []byte("not a real audio file"))
			wf2.tika = thumbnail.NewTika(tikaSrv.URL, "thumbnail", []string{"audio/mpeg"}, nil)

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "bad.mp3"),
				Filename: "bad.mp3",
				Width:    64,
				Height:   64,
			}

			_, err := wf2.Execute(context.Background(), tr, testToken, logger)
			Expect(err).To(HaveOccurred())
			Expect(errors.Is(err, ErrNotFound)).To(BeTrue())
			Expect(err.Error()).To(ContainSubstring("could not get image"))
		})
	})

	Describe("output format", func() {
		DescribeTable("asks for the format the source type maps to",
			func(mimeType, filename, wantFilter, wantType, wantKey string) {
				wf2, captured := setupPreprocessTest(GinkgoT(), gatewayClient, logger, testCache, mimeType, filename, []byte("source-bytes"))

				tr := &requests.ThumbnailRequest{
					Ref:      spaceRef("storageid$spaceid!opaqueid", filename),
					Filename: filename,
					Width:    64,
					Height:   64,
				}

				result, err := wf2.Execute(context.Background(), tr, testToken, logger)
				contentType := result.ContentType
				Expect(err).ToNot(HaveOccurred())
				Expect(captured.path).To(ContainSubstring(wantFilter))
				Expect(contentType).To(Equal(wantType))

				_, err = testCache.Get(wantKey)
				Expect(err).ToNot(HaveOccurred(), "the format belongs in the cache key")
			},
			Entry("a png keeps its alpha channel",
				"image/png", "img.png", "smart/filters:format(png)", "image/png",
				thumbnailStorageKey("1f0c9f1b6e4b4b2a9c1d7f3e8a5b6c7d8e9f0a1b", "image/png", 64, 64, "png", "fill")),
			Entry("a gif keeps its animation",
				"image/gif", "anim.gif", "filters:format(gif)", "image/gif",
				thumbnailStorageKey("1f0c9f1b6e4b4b2a9c1d7f3e8a5b6c7d8e9f0a1b", "image/gif", 64, 64, "gif", "stretch")),
			Entry("a bmp becomes a jpeg",
				"image/bmp", "scan.bmp", "smart/filters:format(jpg)", "image/jpeg",
				thumbnailStorageKey("1f0c9f1b6e4b4b2a9c1d7f3e8a5b6c7d8e9f0a1b", "image/bmp", 64, 64, "jpg", "fill")),
		)

		It("follows a configured chain into a format the built-in generator cannot write", func() {
			wf2, captured := setupPreprocessTest(GinkgoT(), gatewayClient, logger, testCache, "image/png", "img.png", []byte("source-bytes"))
			wf2.typeMapping = thumbnail.NewTypeMapping([]string{"image/png:image/webp"})
			wf2.formats = generator.NewFormats([]string{"image/webp:webp"})

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "img.png"),
				Filename: "img.png",
				Width:    64,
				Height:   64,
			}

			result, err := wf2.Execute(context.Background(), tr, testToken, logger)
			contentType := result.ContentType
			Expect(err).ToNot(HaveOccurred())
			Expect(captured.path).To(ContainSubstring("smart/filters:format(webp)"))
			Expect(contentType).To(Equal("image/webp"))
		})

		It("falls back to a jpeg when the generator cannot write the mapped target", func() {
			wf2, captured := setupPreprocessTest(GinkgoT(), gatewayClient, logger, testCache, "image/png", "img.png", []byte("source-bytes"))
			wf2.typeMapping = thumbnail.NewTypeMapping([]string{"image/png:image/vnd.microsoft.icon"})

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "img.png"),
				Filename: "img.png",
				Width:    64,
				Height:   64,
			}

			result, err := wf2.Execute(context.Background(), tr, testToken, logger)
			contentType := result.ContentType
			Expect(err).ToNot(HaveOccurred())
			Expect(captured.path).To(ContainSubstring("smart/filters:format(jpg)"))
			Expect(contentType).To(Equal("image/jpeg"))
		})
	})

	Describe("cache hit shortcut", func() {
		It("should return cached thumbnail without calling generator or downloading the file", func() {
			cachedThumb := []byte("cached-thumbnail")
			err := testCache.Put(thumbnailStorageKey("cb56752477cae6405f85b131872c60d21b967c6a", "image/jpeg", 128, 128, "jpg", "fill"), cachedThumb)
			Expect(err).ToNot(HaveOccurred())

			// No download expectations are set up. If the workflow tried to
			// download the source on a cache hit, the gateway mock would fail.
			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "test.jpg"),
				Filename: "test.jpg",
				Width:    128,
				Height:   128,
			}

			result, err := wf.Execute(context.Background(), tr, testToken, logger)
			data, contentType := result.Data, result.ContentType
			Expect(err).ToNot(HaveOccurred())
			Expect(data).To(Equal(cachedThumb))
			Expect(contentType).To(Equal("image/jpeg"))
		})
	})

	Describe("mime type rejection", func() {
		It("should return error for unsupported mime types", func() {
			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
				return strings.Contains(req.Ref.Path, "document.pdf")
			})).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(context.Background()),
				Info: &providerv1beta1.ResourceInfo{
					Type:          providerv1beta1.ResourceType_RESOURCE_TYPE_FILE,
					PermissionSet: &providerv1beta1.ResourcePermissions{InitiateFileDownload: true},
					MimeType:      "application/pdf",
					Size:          2048,
					Checksum:      &providerv1beta1.ResourceChecksum{Sum: "pdfchecksum"},
				},
			}, nil)

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "document.pdf"),
				Filename: "document.pdf",
				Width:    64,
				Height:   64,
			}

			untouched := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				defer GinkgoRecover()
				Fail("a type outside the source types must never reach the generator")
			}))
			defer untouched.Close()
			wf.generatorURL = untouched.URL

			_, err := wf.Execute(context.Background(), tr, testToken, logger)
			Expect(err).To(HaveOccurred())
			Expect(errors.Is(err, ErrUnsupportedFileType)).To(BeTrue())
		})

		It("should return ErrNotAFile when the resource is a folder", func() {
			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
				return strings.Contains(req.Ref.Path, "myfolder")
			})).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(context.Background()),
				Info: &providerv1beta1.ResourceInfo{
					Type:     providerv1beta1.ResourceType_RESOURCE_TYPE_CONTAINER,
					MimeType: "application/zip",
					Size:     0,
				},
			}, nil)

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "myfolder/"),
				Filename: "myfolder",
				Width:    64,
				Height:   64,
			}

			_, err := wf.Execute(context.Background(), tr, testToken, logger)
			Expect(err).To(HaveOccurred())
			Expect(errors.Is(err, ErrNotAFile)).To(BeTrue())
		})
	})

	Describe("video", func() {
		var (
			videoBytes []byte
			frame      []byte
			extracts   []capturedUpload
			videoSrv   *httptest.Server
		)

		// videoWorkflow is a workflow for clip.mp4 with a video generator that
		// answers every extraction with the frame.
		videoWorkflow := func(filters ...string) (*ThumbnailWorkflow, *capturedUpload) {
			wf2, resized := setupPreprocessTest(GinkgoT(), gatewayClient, logger, testCache, "video/mp4", "clip.mp4", videoBytes)
			wf2.video = thumbnail.NewVideo(videoSrv.URL, 512, filters)
			wf2.videoHTTPClient = videoSrv.Client()

			return wf2, resized
		}

		request := func(edge int32) *requests.ThumbnailRequest {
			return &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "clip.mp4"),
				Filename: "clip.mp4",
				Width:    edge,
				Height:   edge,
			}
		}

		BeforeEach(func() {
			videoBytes = []byte("not really a video, the generator is a fake")
			frame = testJPEG(8, 8)
			extracts = nil

			videoSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upload := capturedUpload{path: r.URL.Path}
				mr, err := r.MultipartReader()
				Expect(err).ToNot(HaveOccurred())
				part, err := mr.NextPart()
				Expect(err).ToNot(HaveOccurred())
				upload.contentType = part.Header.Get("Content-Type")
				upload.data, _ = io.ReadAll(part)
				extracts = append(extracts, upload)

				_, _ = w.Write(frame)
			}))
			DeferCleanup(videoSrv.Close)
		})

		It("has the video generator extract a frame and the generator resize it", func() {
			wf2, resized := videoWorkflow(thumbnail.DefaultVideoFilters...)

			result, err := wf2.Execute(context.Background(), request(64), testToken, logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(result.ContentType).To(Equal("image/jpeg"))

			Expect(extracts).To(HaveLen(1))
			Expect(extracts[0].path).To(Equal("/unsafe/fit-in/512x512/filters:no_upscale():format(jpg)/"))
			Expect(extracts[0].contentType).To(Equal("video/mp4"))
			Expect(extracts[0].data).To(Equal(videoBytes), "the video reaches the generator as it is stored")

			Expect(resized.data).To(Equal(frame), "the resize works on the frame, not on the video")
			Expect(resized.contentType).To(Equal("image/jpeg"))
			Expect(resized.path).To(Equal("/unsafe/64x64/smart/filters:no_upscale():format(jpg)/"),
				"a box beyond the frame must not blow it up")
		})

		It("extracts once for all sizes", func() {
			wf2, resized := videoWorkflow(thumbnail.DefaultVideoFilters...)

			_, err := wf2.Execute(context.Background(), request(64), testToken, logger)
			Expect(err).ToNot(HaveOccurred())
			_, err = wf2.Execute(context.Background(), request(128), testToken, logger)
			Expect(err).ToNot(HaveOccurred())

			Expect(extracts).To(HaveLen(1))
			Expect(resized.path).To(ContainSubstring("/128x128/"))
			Expect(resized.data).To(Equal(frame))
		})

		It("extracts again when the filters change", func() {
			wf2, _ := videoWorkflow("video/*")
			_, err := wf2.Execute(context.Background(), request(64), testToken, logger)
			Expect(err).ToNot(HaveOccurred())

			wf2.video = thumbnail.NewVideo(videoSrv.URL, 512, []string{"video/*:seek(0.5)"})
			_, err = wf2.Execute(context.Background(), request(128), testToken, logger)
			Expect(err).ToNot(HaveOccurred())

			Expect(extracts).To(HaveLen(2))
			Expect(extracts[1].path).To(Equal("/unsafe/fit-in/512x512/filters:no_upscale():seek(0.5):format(jpg)/"))
		})

		It("extracts an animation in the type the thumbnail is returned in", func() {
			wf2, resized := videoWorkflow("video/*:gif(12,4)")
			wf2.typeMapping = thumbnail.NewTypeMapping([]string{"video/*:image/gif"})

			result, err := wf2.Execute(context.Background(), request(64), testToken, logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(result.ContentType).To(Equal("image/gif"))

			Expect(extracts[0].path).To(Equal("/unsafe/fit-in/512x512/filters:no_upscale():gif(12,4):format(gif)/"))
			Expect(resized.path).To(ContainSubstring("format(gif)"))
		})

		It("leaves a format the filters name alone", func() {
			wf2, resized := videoWorkflow("video/*:gif(12,4):format(webp)")
			wf2.typeMapping = thumbnail.NewTypeMapping([]string{"video/*:image/gif"})

			_, err := wf2.Execute(context.Background(), request(64), testToken, logger)
			Expect(err).ToNot(HaveOccurred())

			Expect(extracts[0].path).To(Equal("/unsafe/fit-in/512x512/filters:no_upscale():gif(12,4):format(webp)/"))
			Expect(resized.path).To(ContainSubstring("format(gif)"), "the thumbnail still has the type it is cached under")
		})

		It("measures a video against the limit for videos", func() {
			wf2, _ := videoWorkflow(thumbnail.DefaultVideoFilters...)
			wf2.maxInputSize = 1

			_, err := wf2.Execute(context.Background(), request(64), testToken, logger)
			Expect(err).ToNot(HaveOccurred(), "the limit for images does not apply")

			wf2.videoMaxInputSize = uint64(len(videoBytes)) - 1
			_, err = wf2.Execute(context.Background(), request(128), testToken, logger)
			Expect(errors.Is(err, ErrImageTooLarge)).To(BeTrue())
		})

		It("answers a video the generator cannot read as an unsupported type", func() {
			refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.WriteHeader(http.StatusNotAcceptable)
			}))
			defer refusing.Close()

			wf2, resized := videoWorkflow(thumbnail.DefaultVideoFilters...)
			wf2.video = thumbnail.NewVideo(refusing.URL, 512, thumbnail.DefaultVideoFilters)

			_, err := wf2.Execute(context.Background(), request(64), testToken, logger)
			Expect(errors.Is(err, ErrUnsupportedFileType)).To(BeTrue())
			Expect(resized.path).To(BeEmpty(), "nothing is left to resize")
		})

		It("makes no preview of a video without a video generator", func() {
			wf2, _ := videoWorkflow(thumbnail.DefaultVideoFilters...)
			wf2.video = thumbnail.NewVideo("", 512, thumbnail.DefaultVideoFilters)

			_, err := wf2.Execute(context.Background(), request(64), testToken, logger)
			Expect(errors.Is(err, ErrUnsupportedFileType)).To(BeTrue())
			Expect(extracts).To(BeEmpty())
		})

		It("leaves a type the Tika list names to Tika", func() {
			wf2, _ := videoWorkflow(thumbnail.DefaultVideoFilters...)
			Expect(wf2.takesVideo("video/mp4")).To(BeTrue())

			wf2.tika = thumbnail.NewTika("http://tika", "thumbnail", []string{"video/mp4"}, nil)
			Expect(wf2.takesVideo("video/mp4")).To(BeFalse())
			Expect(wf2.takesVideo("video/webm")).To(BeTrue())
		})
	})

	Describe("file size rejection", func() {
		It("should return error for files exceeding max input size", func() {
			wfWithLimit, err := NewWorkflow(
				WithGeneratorURL("http://generator-test"),
				WithCache(testCache),
				WithHTTPClient(&http.Client{}),
				WithMaxInputSize(1024),
				WithSourceTypes(thumbnail.NewSourceTypes(nil)),
				WithWebdavNamespace("/users/{{.Id.OpaqueId}}"),
				WithLogger(logger),
				WithStater(NewGatewayStater(pool.GetSelector[gatewayv1beta1.GatewayAPIClient](
					"GatewaySelector", "test.gateway",
					func(cc grpc.ClientConnInterface) gatewayv1beta1.GatewayAPIClient { return gatewayClient })),
				),
				WithFileDownloader(NewGatewayFileDownloader(pool.GetSelector[gatewayv1beta1.GatewayAPIClient](
					"GatewaySelector", "test.gateway",
					func(cc grpc.ClientConnInterface) gatewayv1beta1.GatewayAPIClient { return gatewayClient }), &http.Client{})),
				WithSpaceLookup(NewGatewaySpaceLookup(pool.GetSelector[gatewayv1beta1.GatewayAPIClient](
					"GatewaySelector", "test.gateway",
					func(cc grpc.ClientConnInterface) gatewayv1beta1.GatewayAPIClient { return gatewayClient }))),
			)
			Expect(err).ToNot(HaveOccurred())

			gatewayClient.On("ListStorageSpaces", mock.Anything, mock.Anything).Return(&providerv1beta1.ListStorageSpacesResponse{
				Status: status.NewOK(context.Background()),
				StorageSpaces: []*providerv1beta1.StorageSpace{
					{Id: &providerv1beta1.StorageSpaceId{OpaqueId: "spaceid"}, SpaceType: "project", Root: &providerv1beta1.ResourceId{StorageId: "storageid", SpaceId: "spaceid", OpaqueId: "opaqueid"}},
				},
			}, nil)

			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
				return strings.Contains(req.Ref.Path, "large.jpg")
			})).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(context.Background()),
				Info: &providerv1beta1.ResourceInfo{
					Type:          providerv1beta1.ResourceType_RESOURCE_TYPE_FILE,
					PermissionSet: &providerv1beta1.ResourcePermissions{InitiateFileDownload: true},
					MimeType:      "image/jpeg",
					Size:          2048,
					Checksum:      &providerv1beta1.ResourceChecksum{Sum: "largechecksum"},
				},
			}, nil)

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "large.jpg"),
				Filename: "large.jpg",
				Width:    64,
				Height:   64,
			}

			_, err = wfWithLimit.Execute(context.Background(), tr, testToken, logger)
			Expect(errors.Is(err, ErrImageTooLarge)).To(BeTrue())
		})
	})

	Describe("resolution passthrough", func() {
		It("should forward the requested dimensions to the generator unchanged", func() {
			thumbBytes := []byte("matched-thumbnail")

			storageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write(testJPEG(800, 600))
			}))
			defer storageServer.Close()

			gatewayClient.On("InitiateFileDownload", mock.Anything, mock.Anything).Return(&gatewayv1beta1.InitiateFileDownloadResponse{
				Status: status.NewOK(context.Background()),
				Protocols: []*gatewayv1beta1.FileDownloadProtocol{
					{Protocol: "spaces", DownloadEndpoint: storageServer.URL, Token: "download-token"},
				},
			}, nil)

			var receivedURL string
			generatorSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				receivedURL = r.URL.Path
				w.WriteHeader(http.StatusOK)
				w.Write(thumbBytes)
			}))
			defer generatorSrv.Close()

			wf.generatorURL = generatorSrv.URL

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "test.jpg"),
				Filename: "test.jpg",
				Width:    100,
				Height:   100,
			}

			_, err := wf.Execute(context.Background(), tr, testToken, logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(receivedURL).To(ContainSubstring("100x100"))
		})

		It("passes the requested resolution to the generator even when the source is smaller", func() {
			// webdav no longer inspects the image to resolve a "matched" size; it
			// forwards the requested resolution and the generator owns the
			// no-upscale behavior for small sources.
			storageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write(testJPEG(32, 32))
			}))
			defer storageServer.Close()

			gatewayClient.On("InitiateFileDownload", mock.Anything, mock.Anything).Return(&gatewayv1beta1.InitiateFileDownloadResponse{
				Status: status.NewOK(context.Background()),
				Protocols: []*gatewayv1beta1.FileDownloadProtocol{
					{Protocol: "spaces", DownloadEndpoint: storageServer.URL, Token: "download-token"},
				},
			}, nil)

			var receivedURL string
			generatorSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				receivedURL = r.URL.Path
				w.WriteHeader(http.StatusOK)
				w.Write([]byte("matched-thumbnail"))
			}))
			defer generatorSrv.Close()

			wf.generatorURL = generatorSrv.URL

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "test.jpg"),
				Filename: "test.jpg",
				Width:    64,
				Height:   64,
			}

			_, err := wf.Execute(context.Background(), tr, testToken, logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(receivedURL).To(ContainSubstring("64x64"))
		})
	})

	Describe("public link thumbnail support", func() {
		It("should authenticate via publicshares and return thumbnail", func() {
			publicLinkAuth := "public-link-token-123"

			gatewayClient.On("Authenticate", mock.Anything, mock.MatchedBy(func(req *gatewayv1beta1.AuthenticateRequest) bool {
				return req.Type == "publicshares" && req.ClientId == publicLinkToken
			})).Return(&gatewayv1beta1.AuthenticateResponse{
				Status: status.NewOK(context.Background()),
				Token:  publicLinkAuth,
			}, nil)

			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
				return strings.Contains(req.Ref.Path, "/public/"+publicLinkToken)
			})).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(context.Background()),
				Info: &providerv1beta1.ResourceInfo{
					Type:          providerv1beta1.ResourceType_RESOURCE_TYPE_FILE,
					PermissionSet: &providerv1beta1.ResourcePermissions{InitiateFileDownload: true},
					MimeType:      "image/jpeg",
					Size:          1024,
					Checksum: &providerv1beta1.ResourceChecksum{
						// Fixed realistic SHA-1-style content checksum so the on-disk cache shard looks like a normal hash.
						Sum:  "5ba1b086d95a7e0fd8ff4323caee0c412ab07fc3",
						Type: providerv1beta1.ResourceChecksumType_RESOURCE_CHECKSUM_TYPE_SHA1,
					},
				},
			}, nil)

			downloadBody := testJPEG(800, 600)

			storageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write(downloadBody)
			}))
			defer storageServer.Close()

			gatewayClient.On("InitiateFileDownload", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.InitiateFileDownloadRequest) bool {
				return strings.Contains(req.Ref.Path, "/public/"+publicLinkToken)
			})).Return(&gatewayv1beta1.InitiateFileDownloadResponse{
				Status: status.NewOK(context.Background()),
				Protocols: []*gatewayv1beta1.FileDownloadProtocol{
					{Protocol: "spaces", DownloadEndpoint: storageServer.URL, Token: "download-token"},
				},
			}, nil)

			thumbBytes := []byte("public-thumbnail-output")

			generatorSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write(thumbBytes)
			}))
			defer generatorSrv.Close()

			wf.generatorURL = generatorSrv.URL

			req := newPublicLinkRequest("/dav/public-files/"+publicLinkToken+"/folder/photo.jpg?x=64&y=64", publicLinkToken)
			auth, err := ResolvePublicLinkAuth(req.Context(), req, publicLinkToken, pool.GetSelector[gatewayv1beta1.GatewayAPIClient](
				"GatewaySelector", "test.gateway",
				func(cc grpc.ClientConnInterface) gatewayv1beta1.GatewayAPIClient { return gatewayClient }))
			Expect(err).ToNot(HaveOccurred())

			tr := &requests.ThumbnailRequest{
				Ref:      &providerv1beta1.Reference{Path: "/public/" + publicLinkToken + "/folder/photo.jpg"},
				Filename: "photo.jpg",
				Width:    64,
				Height:   64,
			}

			result, err := wf.Execute(req.Context(), tr, auth, logger)
			data, contentType := result.Data, result.ContentType
			Expect(err).ToNot(HaveOccurred())
			Expect(data).To(Equal(thumbBytes))
			Expect(contentType).To(Equal("image/jpeg"))

			cached, err := testCache.Get(thumbnailStorageKey("5ba1b086d95a7e0fd8ff4323caee0c412ab07fc3", "image/jpeg", 64, 64, "jpg", "fill"))
			Expect(err).ToNot(HaveOccurred())
			Expect(cached).To(Equal(thumbBytes))
		})

		It("should handle pre-signed public links with signature and expiration", func() {
			publicLinkAuth := "presigned-link-token"

			gatewayClient.On("Authenticate", mock.Anything, mock.MatchedBy(func(req *gatewayv1beta1.AuthenticateRequest) bool {
				return req.Type == "publicshares" &&
					req.ClientId == publicLinkToken &&
					req.ClientSecret == "signature|abc123sig|exp456exp"
			})).Return(&gatewayv1beta1.AuthenticateResponse{
				Status: status.NewOK(context.Background()),
				Token:  publicLinkAuth,
			}, nil)

			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
				return strings.Contains(req.Ref.Path, "/public/"+publicLinkToken)
			})).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(context.Background()),
				Info: &providerv1beta1.ResourceInfo{
					Type:          providerv1beta1.ResourceType_RESOURCE_TYPE_FILE,
					PermissionSet: &providerv1beta1.ResourcePermissions{InitiateFileDownload: true},
					MimeType:      "image/jpeg",
					Size:          1024,
					Checksum: &providerv1beta1.ResourceChecksum{
						Sum:  "5ba1b086d95a7e0fd8ff4323caee0c412ab07fc3",
						Type: providerv1beta1.ResourceChecksumType_RESOURCE_CHECKSUM_TYPE_SHA1,
					},
				},
			}, nil)

			downloadBody := testJPEG(800, 600)

			storageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write(downloadBody)
			}))
			defer storageServer.Close()

			gatewayClient.On("InitiateFileDownload", mock.Anything, mock.Anything).Return(&gatewayv1beta1.InitiateFileDownloadResponse{
				Status: status.NewOK(context.Background()),
				Protocols: []*gatewayv1beta1.FileDownloadProtocol{
					{Protocol: "spaces", DownloadEndpoint: storageServer.URL, Token: "download-token"},
				},
			}, nil)

			thumbBytes := []byte("presigned-thumbnail")

			generatorSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write(thumbBytes)
			}))
			defer generatorSrv.Close()

			wf.generatorURL = generatorSrv.URL

			req := newPublicLinkRequest("/dav/public-files/"+publicLinkToken+"/photo.jpg?x=64&y=64&signature=abc123sig&expiration=exp456exp", publicLinkToken)
			auth, err := ResolvePublicLinkAuth(req.Context(), req, publicLinkToken, pool.GetSelector[gatewayv1beta1.GatewayAPIClient](
				"GatewaySelector", "test.gateway",
				func(cc grpc.ClientConnInterface) gatewayv1beta1.GatewayAPIClient { return gatewayClient }))
			Expect(err).ToNot(HaveOccurred())

			tr := &requests.ThumbnailRequest{
				Ref:      &providerv1beta1.Reference{Path: "/public/" + publicLinkToken + "/photo.jpg"},
				Filename: "photo.jpg",
				Width:    64,
				Height:   64,
			}

			result, err := wf.Execute(req.Context(), tr, auth, logger)
			data := result.Data
			Expect(err).ToNot(HaveOccurred())
			Expect(data).To(Equal(thumbBytes))
		})

		It("should reject password-protected public link when auth fails", func() {
			gatewayClient.On("Authenticate", mock.Anything, mock.MatchedBy(func(req *gatewayv1beta1.AuthenticateRequest) bool {
				return req.Type == "publicshares" && req.ClientId == publicLinkToken
			})).Return(&gatewayv1beta1.AuthenticateResponse{
				Status: status.NewPermissionDenied(context.Background(), nil, "password required"),
			}, nil)

			req := newPublicLinkRequest("/dav/public-files/"+publicLinkToken+"/protected.jpg?x=64&y=64", publicLinkToken)
			_, err := ResolvePublicLinkAuth(req.Context(), req, publicLinkToken, pool.GetSelector[gatewayv1beta1.GatewayAPIClient](
				"GatewaySelector", "test.gateway",
				func(cc grpc.ClientConnInterface) gatewayv1beta1.GatewayAPIClient { return gatewayClient }))
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("password required"))
		})

		It("should reject expired token when auth fails", func() {
			gatewayClient.On("Authenticate", mock.Anything, mock.MatchedBy(func(req *gatewayv1beta1.AuthenticateRequest) bool {
				return req.Type == "publicshares" && req.ClientId == publicLinkToken
			})).Return(&gatewayv1beta1.AuthenticateResponse{
				Status: status.NewFailedPrecondition(context.Background(), nil, "token expired"),
			}, nil)

			req := newPublicLinkRequest("/dav/public-files/"+publicLinkToken+"/expired.jpg?x=64&y=64", publicLinkToken)
			_, err := ResolvePublicLinkAuth(req.Context(), req, publicLinkToken, pool.GetSelector[gatewayv1beta1.GatewayAPIClient](
				"GatewaySelector", "test.gateway",
				func(cc grpc.ClientConnInterface) gatewayv1beta1.GatewayAPIClient { return gatewayClient }))
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("expired"))
		})

		It("should return nil error on Head when file is accessible", func() {
			publicLinkAuth := "public-link-token-head"

			gatewayClient.On("Authenticate", mock.Anything, mock.MatchedBy(func(req *gatewayv1beta1.AuthenticateRequest) bool {
				return req.Type == "publicshares" && req.ClientId == publicLinkToken
			})).Return(&gatewayv1beta1.AuthenticateResponse{
				Status: status.NewOK(context.Background()),
				Token:  publicLinkAuth,
			}, nil)

			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
				return strings.Contains(req.Ref.Path, "/public/"+publicLinkToken)
			})).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(context.Background()),
				Info: &providerv1beta1.ResourceInfo{
					Type:          providerv1beta1.ResourceType_RESOURCE_TYPE_FILE,
					PermissionSet: &providerv1beta1.ResourcePermissions{InitiateFileDownload: true},
					MimeType:      "image/jpeg",
					Size:          1024,
					Checksum: &providerv1beta1.ResourceChecksum{
						Sum:  "publicchecksum",
						Type: providerv1beta1.ResourceChecksumType_RESOURCE_CHECKSUM_TYPE_SHA1,
					},
				},
			}, nil)

			req := newPublicLinkRequest("/dav/public-files/"+publicLinkToken+"/folder/photo.jpg?x=64&y=64", publicLinkToken)
			auth, err := ResolvePublicLinkAuth(req.Context(), req, publicLinkToken, pool.GetSelector[gatewayv1beta1.GatewayAPIClient](
				"GatewaySelector", "test.gateway",
				func(cc grpc.ClientConnInterface) gatewayv1beta1.GatewayAPIClient { return gatewayClient }))
			Expect(err).ToNot(HaveOccurred())

			tr := &requests.ThumbnailRequest{
				Ref:      &providerv1beta1.Reference{Path: "/public/" + publicLinkToken + "/folder/photo.jpg"},
				Filename: "photo.jpg",
				Width:    64,
				Height:   64,
			}

			err = wf.Head(req.Context(), tr, auth, logger)
			Expect(err).ToNot(HaveOccurred())
		})

		It("should return error on Head when file does not exist", func() {
			publicLinkAuth := "public-link-token-head"

			gatewayClient.On("Authenticate", mock.Anything, mock.MatchedBy(func(req *gatewayv1beta1.AuthenticateRequest) bool {
				return req.Type == "publicshares" && req.ClientId == publicLinkToken
			})).Return(&gatewayv1beta1.AuthenticateResponse{
				Status: status.NewOK(context.Background()),
				Token:  publicLinkAuth,
			}, nil)

			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
				return strings.Contains(req.Ref.Path, "nonexistent.jpg")
			})).Return(&providerv1beta1.StatResponse{
				Status: status.NewNotFound(context.Background(), "file not found"),
			}, nil)

			req := newPublicLinkRequest("/dav/public-files/"+publicLinkToken+"/nonexistent.jpg?x=64&y=64", publicLinkToken)
			auth, err := ResolvePublicLinkAuth(req.Context(), req, publicLinkToken, pool.GetSelector[gatewayv1beta1.GatewayAPIClient](
				"GatewaySelector", "test.gateway",
				func(cc grpc.ClientConnInterface) gatewayv1beta1.GatewayAPIClient { return gatewayClient }))
			Expect(err).ToNot(HaveOccurred())

			tr := &requests.ThumbnailRequest{
				Ref:      &providerv1beta1.Reference{Path: "/public/" + publicLinkToken + "/nonexistent.jpg"},
				Filename: "nonexistent.jpg",
				Width:    64,
				Height:   64,
			}

			err = wf.Head(req.Context(), tr, auth, logger)
			Expect(err).To(HaveOccurred())
		})

		It("should return error on Head when mime type is not supported", func() {
			publicLinkAuth := "public-link-token-head"

			gatewayClient.On("Authenticate", mock.Anything, mock.MatchedBy(func(req *gatewayv1beta1.AuthenticateRequest) bool {
				return req.Type == "publicshares" && req.ClientId == publicLinkToken
			})).Return(&gatewayv1beta1.AuthenticateResponse{
				Status: status.NewOK(context.Background()),
				Token:  publicLinkAuth,
			}, nil)

			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
				return strings.Contains(req.Ref.Path, "document.pdf")
			})).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(context.Background()),
				Info: &providerv1beta1.ResourceInfo{
					Type:          providerv1beta1.ResourceType_RESOURCE_TYPE_FILE,
					PermissionSet: &providerv1beta1.ResourcePermissions{InitiateFileDownload: true},
					MimeType:      "application/pdf",
					Size:          2048,
				},
			}, nil)

			req := newPublicLinkRequest("/dav/public-files/"+publicLinkToken+"/document.pdf?x=64&y=64", publicLinkToken)
			auth, err := ResolvePublicLinkAuth(req.Context(), req, publicLinkToken, pool.GetSelector[gatewayv1beta1.GatewayAPIClient](
				"GatewaySelector", "test.gateway",
				func(cc grpc.ClientConnInterface) gatewayv1beta1.GatewayAPIClient { return gatewayClient }))
			Expect(err).ToNot(HaveOccurred())

			tr := &requests.ThumbnailRequest{
				Ref:      &providerv1beta1.Reference{Path: "/public/" + publicLinkToken + "/document.pdf"},
				Filename: "document.pdf",
				Width:    64,
				Height:   64,
			}

			err = wf.Head(req.Context(), tr, auth, logger)
			Expect(err).To(HaveOccurred())
			Expect(errors.Is(err, ErrUnsupportedFileType)).To(BeTrue())
		})
	})

	Describe("permission check", func() {
		It("returns ErrPermissionDenied when the resource lacks download permission", func() {
			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
				return strings.Contains(req.Ref.Path, "restricted.jpg")
			})).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(context.Background()),
				Info: &providerv1beta1.ResourceInfo{
					Type:          providerv1beta1.ResourceType_RESOURCE_TYPE_FILE,
					PermissionSet: &providerv1beta1.ResourcePermissions{},
					MimeType:      "image/jpeg",
					Size:          1024,
					Checksum:      &providerv1beta1.ResourceChecksum{Sum: "restrictedchecksum"},
				},
			}, nil)

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "restricted.jpg"),
				Filename: "restricted.jpg",
				Width:    64,
				Height:   64,
			}

			_, err := wf.Execute(context.Background(), tr, testToken, logger)
			Expect(errors.Is(err, ErrPermissionDenied)).To(BeTrue())
		})

		It("returns ErrPermissionDenied on Head when the resource lacks download permission", func() {
			gatewayClient.On("Authenticate", mock.Anything, mock.MatchedBy(func(req *gatewayv1beta1.AuthenticateRequest) bool {
				return req.Type == "publicshares" && req.ClientId == publicLinkToken
			})).Return(&gatewayv1beta1.AuthenticateResponse{
				Status: status.NewOK(context.Background()),
				Token:  "public-link-token-head",
			}, nil)

			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
				return strings.Contains(req.Ref.Path, "/public/"+publicLinkToken)
			})).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(context.Background()),
				Info: &providerv1beta1.ResourceInfo{
					Type:          providerv1beta1.ResourceType_RESOURCE_TYPE_FILE,
					PermissionSet: &providerv1beta1.ResourcePermissions{},
					MimeType:      "image/jpeg",
					Size:          1024,
					Checksum:      &providerv1beta1.ResourceChecksum{Sum: "restrictedchecksum"},
				},
			}, nil)

			req := newPublicLinkRequest("/dav/public-files/"+publicLinkToken+"/folder/restricted.jpg?x=64&y=64", publicLinkToken)
			auth, err := ResolvePublicLinkAuth(req.Context(), req, publicLinkToken, pool.GetSelector[gatewayv1beta1.GatewayAPIClient](
				"GatewaySelector", "test.gateway",
				func(cc grpc.ClientConnInterface) gatewayv1beta1.GatewayAPIClient { return gatewayClient }))
			Expect(err).ToNot(HaveOccurred())

			tr := &requests.ThumbnailRequest{
				Ref:      &providerv1beta1.Reference{Path: "/public/" + publicLinkToken + "/folder/restricted.jpg"},
				Filename: "restricted.jpg",
				Width:    64,
				Height:   64,
			}

			err = wf.Head(req.Context(), tr, auth, logger)
			Expect(errors.Is(err, ErrPermissionDenied)).To(BeTrue())
		})
	})

	Describe("file processing", func() {
		It("returns ErrFileProcessing when the file is still being processed", func() {
			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
				return strings.Contains(req.Ref.Path, "processing.jpg")
			})).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(context.Background()),
				Info: &providerv1beta1.ResourceInfo{
					Type:          providerv1beta1.ResourceType_RESOURCE_TYPE_FILE,
					PermissionSet: &providerv1beta1.ResourcePermissions{InitiateFileDownload: true},
					MimeType:      "image/jpeg",
					Size:          1024,
					Checksum:      &providerv1beta1.ResourceChecksum{Sum: "processingchecksum"},
					Opaque: &types.Opaque{
						Map: map[string]*types.OpaqueEntry{
							"status": {Decoder: "plain", Value: []byte("processing")},
						},
					},
				},
			}, nil)

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "processing.jpg"),
				Filename: "processing.jpg",
				Width:    64,
				Height:   64,
			}

			_, err := wf.Execute(context.Background(), tr, testToken, logger)
			Expect(errors.Is(err, ErrFileProcessing)).To(BeTrue())
		})

		It("returns ErrFileProcessing on Head when the file is still being processed", func() {
			gatewayClient.On("Authenticate", mock.Anything, mock.MatchedBy(func(req *gatewayv1beta1.AuthenticateRequest) bool {
				return req.Type == "publicshares" && req.ClientId == publicLinkToken
			})).Return(&gatewayv1beta1.AuthenticateResponse{
				Status: status.NewOK(context.Background()),
				Token:  "public-link-token-head",
			}, nil)

			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
				return strings.Contains(req.Ref.Path, "/public/"+publicLinkToken)
			})).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(context.Background()),
				Info: &providerv1beta1.ResourceInfo{
					Type:          providerv1beta1.ResourceType_RESOURCE_TYPE_FILE,
					PermissionSet: &providerv1beta1.ResourcePermissions{InitiateFileDownload: true},
					MimeType:      "image/jpeg",
					Size:          1024,
					Checksum:      &providerv1beta1.ResourceChecksum{Sum: "processingchecksum"},
					Opaque: &types.Opaque{
						Map: map[string]*types.OpaqueEntry{
							"status": {Decoder: "plain", Value: []byte("processing")},
						},
					},
				},
			}, nil)

			req := newPublicLinkRequest("/dav/public-files/"+publicLinkToken+"/folder/photo.jpg?x=64&y=64", publicLinkToken)
			auth, err := ResolvePublicLinkAuth(req.Context(), req, publicLinkToken, pool.GetSelector[gatewayv1beta1.GatewayAPIClient](
				"GatewaySelector", "test.gateway",
				func(cc grpc.ClientConnInterface) gatewayv1beta1.GatewayAPIClient { return gatewayClient }))
			Expect(err).ToNot(HaveOccurred())

			tr := &requests.ThumbnailRequest{
				Ref:      &providerv1beta1.Reference{Path: "/public/" + publicLinkToken + "/folder/photo.jpg"},
				Filename: "photo.jpg",
				Width:    64,
				Height:   64,
			}

			err = wf.Head(req.Context(), tr, auth, logger)
			Expect(errors.Is(err, ErrFileProcessing)).To(BeTrue())
		})
	})

	Describe("stat not found", func() {
		It("returns ErrNotFound when the gateway reports the file as not found", func() {
			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
				return strings.Contains(req.Ref.Path, "otherusersfile.txt")
			})).Return(&providerv1beta1.StatResponse{
				Status: status.NewNotFound(context.Background(), "file not found"),
			}, nil)

			tr := &requests.ThumbnailRequest{
				Ref:      spaceRef("storageid$spaceid!opaqueid", "otherusersfile.txt"),
				Filename: "otherusersfile.txt",
				Width:    64,
				Height:   64,
			}

			_, err := wf.Execute(context.Background(), tr, testToken, logger)
			Expect(errors.Is(err, ErrNotFound)).To(BeTrue())
		})
	})
})

var _ = Describe("postToGenerator", func() {
	It("types the uploaded part so imagor's upload loader accepts it", func() {
		var partType, partDisposition string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mr, err := r.MultipartReader()
			Expect(err).ToNot(HaveOccurred())
			part, err := mr.NextPart()
			Expect(err).ToNot(HaveOccurred())
			partType = part.Header.Get("Content-Type")
			partDisposition = part.Header.Get("Content-Disposition")
			_, _ = io.Copy(io.Discard, part)
			_, _ = w.Write([]byte("thumb"))
		}))
		defer srv.Close()

		wf := &ThumbnailWorkflow{httpClient: srv.Client()}
		out, outType, err := wf.postToGenerator(context.Background(), srv.Client(), srv.URL, strings.NewReader("payload"), `we"ird.png`, "image/png")
		Expect(err).ToNot(HaveOccurred())
		Expect(string(out)).To(Equal("thumb"))
		Expect(outType).To(HavePrefix("text/plain"), "the generator's own answer, whatever it says")
		Expect(partType).To(Equal("image/png"), "application/octet-stream is rejected by imagor")
		Expect(partDisposition).To(Equal(`form-data; name="image"; filename="we\"ird.png"`))
	})
})

var _ = Describe("storage keys", func() {
	It("keeps a checksum from leaving the cache directory", func() {
		key := sourceStorageKey("../../../../../tmp/x", "audio/mpeg", "tika")
		Expect(key).To(MatchRegexp(`^[0-9a-f]{2}/[0-9a-f]{2}/[0-9a-f]{60}/source-tika$`))
	})

	It("gives the same bytes under two types two source entries", func() {
		Expect(sourceStorageKey("cb56752477cae6405f85b131872c60d21b967c6a", "application/pdf", "tika")).
			ToNot(Equal(sourceStorageKey("cb56752477cae6405f85b131872c60d21b967c6a", "text/plain", "oc-text")))
	})

	It("files a thumbnail and its source under one prefix", func() {
		source := sourceStorageKey("cb56752477cae6405f85b131872c60d21b967c6a", "image/x-nikon-nef", "tika")
		thumb := thumbnailStorageKey("cb56752477cae6405f85b131872c60d21b967c6a", "image/x-nikon-nef", 64, 64, "jpg", "fill")
		Expect(path.Dir(thumb)).To(Equal(path.Dir(source)))
	})
})
