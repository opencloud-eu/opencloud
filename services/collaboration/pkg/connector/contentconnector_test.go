package connector_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/opencloud-eu/opencloud/services/collaboration/mocks"
	"github.com/stretchr/testify/mock"

	appproviderv1beta1 "github.com/cs3org/go-cs3apis/cs3/app/provider/v1beta1"
	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	providerv1beta1 "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/services/collaboration/pkg/config"
	"github.com/opencloud-eu/opencloud/services/collaboration/pkg/connector"
	"github.com/opencloud-eu/opencloud/services/collaboration/pkg/middleware"

	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
)

var _ = Describe("ContentConnector", func() {
	var (
		cc              *connector.ContentConnector
		gatewayClient   *cs3mocks.GatewayAPIClient
		gatewaySelector *mocks.Selectable[gateway.GatewayAPIClient]
		cfg             *config.Config
		wopiCtx         middleware.WopiContext

		srv           *httptest.Server
		srvReqHeader  http.Header
		srvRequests   map[string]int
		randomContent string
	)

	BeforeEach(func() {
		// contentConnector only uses "cfg.CS3Api.DataGateway.Insecure", which is irrelevant for the tests
		cfg = &config.Config{}
		gatewayClient = cs3mocks.NewGatewayAPIClient(GinkgoT())

		gatewaySelector = mocks.NewSelectable[gateway.GatewayAPIClient](GinkgoT())
		gatewaySelector.On("Next").Return(gatewayClient, nil)
		cc = connector.NewContentConnector(gatewaySelector, cfg)

		wopiCtx = middleware.WopiContext{
			AccessToken: "abcdef123456",
			FileReference: &providerv1beta1.Reference{
				ResourceId: &providerv1beta1.ResourceId{
					StorageId: "abc",
					OpaqueId:  "12345",
					SpaceId:   "zzz",
				},
				Path: ".",
			},
			ViewMode: appproviderv1beta1.ViewMode_VIEW_MODE_READ_WRITE,
		}

		randomContent = "This is the content of the test.txt file"
		srvRequests = map[string]int{}
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			srvReqHeader = req.Header // save the request header to check later
			srvRequests[req.URL.Path]++
			switch req.URL.Path {
			case "/download/failed.png":
				w.WriteHeader(404)
			case "/download/postprocessing.txt":
				// still in postprocessing for the first two requests
				if srvRequests[req.URL.Path] <= 2 {
					w.WriteHeader(http.StatusTooEarly)
					return
				}
				w.Write([]byte(randomContent))
			case "/download/stuck.txt":
				w.WriteHeader(http.StatusTooEarly)
			case "/download/test.txt":
				w.Write([]byte(randomContent))
			case "/upload/failed.png":
				w.WriteHeader(404)
			case "/upload/test.txt":
				w.WriteHeader(200)
			}
		}))
	})

	AfterEach(func() {
		srv.Close()
	})

	Describe("GetFile", func() {
		BeforeEach(func() {
			gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(context.Background()),
				Info: &providerv1beta1.ResourceInfo{
					Id: &providerv1beta1.ResourceId{
						StorageId: "abc",
						OpaqueId:  "12345",
						SpaceId:   "zzz",
					},
					Path: ".",
				},
			}, nil)
		})
		It("No valid context", func() {
			gatewaySelector.EXPECT().Next().Unset()
			gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything).Unset()
			sb := httptest.NewRecorder()
			ctx := context.Background()
			err := cc.GetFile(ctx, sb)
			Expect(err).To(HaveOccurred())
		})

		It("Initiate download failed", func() {
			sb := httptest.NewRecorder()
			ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)

			targetErr := errors.New("Something went wrong")
			gatewayClient.On("InitiateFileDownload", mock.Anything, mock.Anything).Times(1).Return(&gateway.InitiateFileDownloadResponse{
				Status: status.NewInternal(ctx, "Something failed"),
			}, targetErr)

			err := cc.GetFile(ctx, sb)
			Expect(err).To(Equal(targetErr))
		})

		It("Initiate download status not ok", func() {
			sb := httptest.NewRecorder()
			ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)

			gatewayClient.On("InitiateFileDownload", mock.Anything, mock.Anything).Times(1).Return(&gateway.InitiateFileDownloadResponse{
				Status: status.NewInternal(ctx, "Something failed"),
			}, nil)

			err := cc.GetFile(ctx, sb)
			targetErr := connector.NewConnectorError(500, "CODE_INTERNAL Something failed")
			Expect(err).To(Equal(targetErr))
		})

		It("Missing download endpoint", func() {
			sb := httptest.NewRecorder()
			ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)

			gatewayClient.On("InitiateFileDownload", mock.Anything, mock.Anything).Times(1).Return(&gateway.InitiateFileDownloadResponse{
				Status: status.NewOK(ctx),
			}, nil)

			err := cc.GetFile(ctx, sb)
			Expect(err).To(HaveOccurred())
			conErr := err.(*connector.ConnectorError)
			Expect(conErr.HttpCodeOut).To(Equal(500))
		})

		It("Download request failed", func() {
			sb := httptest.NewRecorder()
			ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)

			gatewayClient.On("InitiateFileDownload", mock.Anything, mock.Anything).Times(1).Return(&gateway.InitiateFileDownloadResponse{
				Status: status.NewOK(ctx),
				Protocols: []*gateway.FileDownloadProtocol{
					{
						Protocol:         "simple",
						DownloadEndpoint: srv.URL + "/download/failed.png",
						Token:            "MyDownloadToken",
					},
				},
			}, nil)

			err := cc.GetFile(ctx, sb)
			Expect(srvReqHeader.Get("X-Access-Token")).To(Equal(wopiCtx.AccessToken))
			Expect(srvReqHeader.Get("X-Reva-Transfer")).To(Equal("MyDownloadToken"))
			Expect(err).To(HaveOccurred())
			conErr := err.(*connector.ConnectorError)
			Expect(conErr.HttpCodeOut).To(Equal(500))
		})

		It("Download request success", func() {
			sb := httptest.NewRecorder()
			ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)

			gatewayClient.On("InitiateFileDownload", mock.Anything, mock.Anything).Times(1).Return(&gateway.InitiateFileDownloadResponse{
				Status: status.NewOK(ctx),
				Protocols: []*gateway.FileDownloadProtocol{
					{
						Protocol:         "simple",
						DownloadEndpoint: srv.URL + "/download/test.txt",
						Token:            "MyDownloadToken",
					},
				},
			}, nil)

			err := cc.GetFile(ctx, sb)
			Expect(srvReqHeader.Get("X-Access-Token")).To(Equal(wopiCtx.AccessToken))
			Expect(srvReqHeader.Get("X-Reva-Transfer")).To(Equal("MyDownloadToken"))
			Expect(err).To(Succeed())
			Expect(sb.Body.String()).To(Equal(randomContent))
		})

		It("Download retried while the file is in postprocessing", func() {
			sb := httptest.NewRecorder()
			ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)

			gatewayClient.On("InitiateFileDownload", mock.Anything, mock.Anything).Times(1).Return(&gateway.InitiateFileDownloadResponse{
				Status: status.NewOK(ctx),
				Protocols: []*gateway.FileDownloadProtocol{
					{
						Protocol:         "simple",
						DownloadEndpoint: srv.URL + "/download/postprocessing.txt",
						Token:            "MyDownloadToken",
					},
				},
			}, nil)

			err := cc.GetFile(ctx, sb)
			Expect(err).To(Succeed())
			Expect(srvRequests["/download/postprocessing.txt"]).To(Equal(3))
			Expect(srvReqHeader.Get("X-Access-Token")).To(Equal(wopiCtx.AccessToken))
			Expect(srvReqHeader.Get("X-Reva-Transfer")).To(Equal("MyDownloadToken"))
			Expect(sb.Body.String()).To(Equal(randomContent))
		})

		It("Download still in postprocessing after the retries", func() {
			sb := httptest.NewRecorder()
			ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)

			gatewayClient.On("InitiateFileDownload", mock.Anything, mock.Anything).Times(1).Return(&gateway.InitiateFileDownloadResponse{
				Status: status.NewOK(ctx),
				Protocols: []*gateway.FileDownloadProtocol{
					{
						Protocol:         "simple",
						DownloadEndpoint: srv.URL + "/download/stuck.txt",
						Token:            "MyDownloadToken",
					},
				},
			}, nil)

			err := cc.GetFile(ctx, sb)
			Expect(err).To(HaveOccurred())
			conErr := err.(*connector.ConnectorError)
			Expect(conErr.HttpCodeOut).To(Equal(500))
			// the first attempt and 6 retries
			Expect(srvRequests["/download/stuck.txt"]).To(Equal(7))
		})

		It("Download retries stop when the request is canceled", func() {
			sb := httptest.NewRecorder()
			ctx, cancel := context.WithTimeout(middleware.WopiContextToCtx(context.Background(), wopiCtx), 50*time.Millisecond)
			defer cancel()

			gatewayClient.On("InitiateFileDownload", mock.Anything, mock.Anything).Times(1).Return(&gateway.InitiateFileDownloadResponse{
				Status: status.NewOK(ctx),
				Protocols: []*gateway.FileDownloadProtocol{
					{
						Protocol:         "simple",
						DownloadEndpoint: srv.URL + "/download/stuck.txt",
						Token:            "MyDownloadToken",
					},
				},
			}, nil)

			err := cc.GetFile(ctx, sb)
			Expect(err).To(MatchError(context.DeadlineExceeded))
			Expect(srvRequests["/download/stuck.txt"]).To(BeNumerically("<", 7))
		})

		It("ViewOnlyMode Download request success", func() {
			sb := httptest.NewRecorder()

			wopiCtx = middleware.WopiContext{
				AccessToken:   "abcdef123456",
				ViewOnlyToken: "view.only.123456",
				FileReference: &providerv1beta1.Reference{
					ResourceId: &providerv1beta1.ResourceId{
						StorageId: "abc",
						OpaqueId:  "12345",
						SpaceId:   "zzz",
					},
					Path: ".",
				},
				ViewMode: appproviderv1beta1.ViewMode_VIEW_MODE_VIEW_ONLY,
			}

			ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)

			gatewayClient.On("InitiateFileDownload",
				mock.MatchedBy(func(ctx context.Context) bool {
					return revactx.ContextMustGetToken(ctx) == "view.only.123456"
				}), mock.Anything).Times(1).Return(&gateway.InitiateFileDownloadResponse{
				Status: status.NewOK(ctx),
				Protocols: []*gateway.FileDownloadProtocol{
					{
						Protocol:         "simple",
						DownloadEndpoint: srv.URL + "/download/test.txt",
						Token:            "MyDownloadToken",
					},
				},
			}, nil)

			err := cc.GetFile(ctx, sb)
			Expect(srvReqHeader.Get("X-Access-Token")).To(Equal(wopiCtx.ViewOnlyToken))
			Expect(srvReqHeader.Get("X-Reva-Transfer")).To(Equal("MyDownloadToken"))
			Expect(err).To(Succeed())
			Expect(sb.Body.String()).To(Equal(randomContent))
		})
	})

	Describe("PutFile", func() {
		It("No valid context", func() {
			gatewaySelector.EXPECT().Next().Unset()
			reader := strings.NewReader("Content to upload is here!")
			ctx := context.Background()
			response, err := cc.PutFile(ctx, reader, reader.Size(), "notARandomLockId", "")
			Expect(err).To(HaveOccurred())
			Expect(response).To(BeNil())
		})

		It("Stat call failed", func() {
			reader := strings.NewReader("Content to upload is here!")
			ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)

			targetErr := errors.New("Something went wrong")
			gatewayClient.On("Stat", mock.Anything, mock.Anything).Times(1).Return(&providerv1beta1.StatResponse{
				Status: status.NewInternal(ctx, "Something failed"),
			}, targetErr)

			response, err := cc.PutFile(ctx, reader, reader.Size(), "notARandomLockId", "")
			Expect(err).To(Equal(targetErr))
			Expect(response).To(BeNil())
		})

		It("Stat call status not ok", func() {
			reader := strings.NewReader("Content to upload is here!")
			ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)

			gatewayClient.On("Stat", mock.Anything, mock.Anything).Times(1).Return(&providerv1beta1.StatResponse{
				Status: status.NewInternal(ctx, "Something failed"),
			}, nil)

			response, err := cc.PutFile(ctx, reader, reader.Size(), "notARandomLockId", "")
			targetErr := connector.NewConnectorError(500, "CODE_INTERNAL Something failed")
			Expect(err).To(Equal(targetErr))
			Expect(response).To(BeNil())
		})

		It("Mismatched lockId", func() {
			reader := strings.NewReader("Content to upload is here!")
			ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)

			gatewayClient.On("Stat", mock.Anything, mock.Anything).Times(1).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(ctx),
				Info: &providerv1beta1.ResourceInfo{
					Lock: &providerv1beta1.Lock{
						LockId: "goodAndValidLock",
						Type:   providerv1beta1.LockType_LOCK_TYPE_WRITE,
					},
				},
			}, nil)

			response, err := cc.PutFile(ctx, reader, reader.Size(), "notARandomLockId", "")
			Expect(err).ToNot(HaveOccurred())
			Expect(response.Status).To(Equal(409))
			Expect(response.Headers).To(HaveLen(2))
			Expect(response.Headers[connector.HeaderWopiLock]).To(Equal("goodAndValidLock"))
			Expect(response.Headers[connector.HeaderWopiLockFailureReason]).To(Equal("Lock Mismatch"))
		})

		It("Upload without lockId but on a non empty file", func() {
			reader := strings.NewReader("Content to upload is here!")
			ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)

			gatewayClient.On("Stat", mock.Anything, mock.Anything).Times(1).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(ctx),
				Info: &providerv1beta1.ResourceInfo{
					Lock: nil,
					Size: uint64(123456789),
				},
			}, nil)

			response, err := cc.PutFile(ctx, reader, reader.Size(), "", "")
			Expect(err).ToNot(HaveOccurred())
			Expect(response.Status).To(Equal(409))
			Expect(response.Headers[connector.HeaderWopiLock]).To(Equal(""))
		})

		It("Initiate upload fails", func() {
			reader := strings.NewReader("Content to upload is here!")
			ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)

			gatewayClient.On("Stat", mock.Anything, mock.Anything).Times(1).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(ctx),
				Info: &providerv1beta1.ResourceInfo{
					Lock: &providerv1beta1.Lock{
						LockId: "goodAndValidLock",
						Type:   providerv1beta1.LockType_LOCK_TYPE_WRITE,
					},
					Size: uint64(123456789),
				},
			}, nil)

			targetErr := errors.New("Something went wrong")
			gatewayClient.On("InitiateFileUpload", mock.Anything, mock.Anything).Times(1).Return(&gateway.InitiateFileUploadResponse{
				Status: status.NewInternal(ctx, "Something failed"),
			}, targetErr)

			response, err := cc.PutFile(ctx, reader, reader.Size(), "goodAndValidLock", "")
			Expect(err).To(HaveOccurred())
			Expect(response).To(BeNil())
		})

		It("Initiate upload status not ok", func() {
			reader := strings.NewReader("Content to upload is here!")
			ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)

			gatewayClient.On("Stat", mock.Anything, mock.Anything).Times(1).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(ctx),
				Info: &providerv1beta1.ResourceInfo{
					Lock: &providerv1beta1.Lock{
						LockId: "goodAndValidLock",
						Type:   providerv1beta1.LockType_LOCK_TYPE_WRITE,
					},
					Size: uint64(123456789),
				},
			}, nil)

			gatewayClient.On("InitiateFileUpload", mock.Anything, mock.Anything).Times(1).Return(&gateway.InitiateFileUploadResponse{
				Status: status.NewInternal(ctx, "Something failed"),
			}, nil)

			response, err := cc.PutFile(ctx, reader, reader.Size(), "goodAndValidLock", "")
			targetErr := connector.NewConnectorError(500, "CODE_INTERNAL Something failed")
			Expect(err).To(Equal(targetErr))
			Expect(response).To(BeNil())
		})

		It("Empty upload successful", func() {
			reader := strings.NewReader("")
			ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)

			gatewayClient.On("Stat", mock.Anything, mock.Anything).Times(1).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(ctx),
				Info: &providerv1beta1.ResourceInfo{
					Lock: &providerv1beta1.Lock{
						LockId: "goodAndValidLock",
						Type:   providerv1beta1.LockType_LOCK_TYPE_WRITE,
					},
					Size:  uint64(123456789),
					Mtime: utils.TimeToTS(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)),
				},
			}, nil)

			// the empty file is written when the upload is initiated
			gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything).Times(1).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(ctx),
				Info: &providerv1beta1.ResourceInfo{
					Mtime: utils.TimeToTS(time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)),
				},
			}, nil)

			gatewayClient.On("InitiateFileUpload", mock.Anything, mock.Anything).Times(1).Return(&gateway.InitiateFileUploadResponse{
				Status: status.NewOK(ctx),
			}, nil)

			response, err := cc.PutFile(ctx, reader, reader.Size(), "goodAndValidLock", "")
			Expect(err).ToNot(HaveOccurred())
			Expect(response.Status).To(Equal(200))
			Expect(response.Headers).To(HaveLen(1))
			Expect(response.Headers[connector.HeaderWopiVersion]).To(Equal("v16094592000"))
		})

		It("Missing upload endpoint", func() {
			reader := strings.NewReader("Content to upload is here!")
			ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)

			gatewayClient.On("Stat", mock.Anything, mock.Anything).Times(1).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(ctx),
				Info: &providerv1beta1.ResourceInfo{
					Lock: &providerv1beta1.Lock{
						LockId: "goodAndValidLock",
						Type:   providerv1beta1.LockType_LOCK_TYPE_WRITE,
					},
					Size: uint64(123456789),
				},
			}, nil)

			gatewayClient.On("InitiateFileUpload", mock.Anything, mock.Anything).Times(1).Return(&gateway.InitiateFileUploadResponse{
				Status: status.NewOK(ctx),
			}, nil)

			response, err := cc.PutFile(ctx, reader, reader.Size(), "goodAndValidLock", "")
			targetErr := connector.NewConnectorError(500, "url is missing")
			Expect(err).To(Equal(targetErr))
			Expect(response).To(BeNil())
		})

		It("upload request failed", func() {
			reader := strings.NewReader("Content to upload is here!")
			ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)

			gatewayClient.On("Stat", mock.Anything, mock.Anything).Times(1).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(ctx),
				Info: &providerv1beta1.ResourceInfo{
					Lock: &providerv1beta1.Lock{
						LockId: "goodAndValidLock",
						Type:   providerv1beta1.LockType_LOCK_TYPE_WRITE,
					},
					Size: uint64(123456789),
				},
			}, nil)

			gatewayClient.On("InitiateFileUpload", mock.Anything, mock.Anything).Times(1).Return(&gateway.InitiateFileUploadResponse{
				Status: status.NewOK(ctx),
				Protocols: []*gateway.FileUploadProtocol{
					{
						Protocol:       "simple",
						UploadEndpoint: srv.URL + "/upload/failed.png",
					},
				},
			}, nil)

			response, err := cc.PutFile(ctx, reader, reader.Size(), "goodAndValidLock", "")
			Expect(srvReqHeader.Get("X-Access-Token")).To(Equal(wopiCtx.AccessToken))
			targetErr := connector.NewConnectorError(500, "unexpected status code 404 from the upload endpoint")
			Expect(err).To(Equal(targetErr))
			Expect(response).To(BeNil())
		})

		It("upload request success", func() {
			reader := strings.NewReader("Content to upload is here!")
			ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)

			gatewayClient.On("Stat", mock.Anything, mock.Anything).Times(1).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(ctx),
				Info: &providerv1beta1.ResourceInfo{
					Lock: &providerv1beta1.Lock{
						LockId: "goodAndValidLock",
						Type:   providerv1beta1.LockType_LOCK_TYPE_WRITE,
					},
					Size: uint64(123456789),
				},
			}, nil)

			gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything).Times(1).Return(&providerv1beta1.StatResponse{
				Status: status.NewOK(ctx),
				Info: &providerv1beta1.ResourceInfo{
					Lock: &providerv1beta1.Lock{
						LockId: "goodAndValidLock",
						Type:   providerv1beta1.LockType_LOCK_TYPE_WRITE,
					},
					Size: uint64(123456789),
					Id: &providerv1beta1.ResourceId{
						StorageId: "storageID",
						OpaqueId:  "opaqueID",
						SpaceId:   "spaceID",
					},
					Mtime: utils.TimeToTS(time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)),
				},
			}, nil)

			gatewayClient.On("InitiateFileUpload", mock.Anything, mock.Anything).Times(1).Return(&gateway.InitiateFileUploadResponse{
				Status: status.NewOK(ctx),
				Protocols: []*gateway.FileUploadProtocol{
					{
						Protocol:       "simple",
						UploadEndpoint: srv.URL + "/upload/test.txt",
					},
				},
			}, nil)

			response, err := cc.PutFile(ctx, reader, reader.Size(), "goodAndValidLock", "")
			Expect(srvReqHeader.Get("X-Access-Token")).To(Equal(wopiCtx.AccessToken))
			Expect(err).ToNot(HaveOccurred())
			Expect(response.Status).To(Equal(200))
			Expect(response.Headers).To(HaveLen(1))
			Expect(response.Headers[connector.HeaderWopiVersion]).To(Equal("v16094592000"))
		})

		Describe("With the last modified time of the edited version", func() {
			var (
				mtime    = time.Date(2026, 12, 1, 13, 16, 8, 721065000, time.UTC)
				newMtime = time.Date(2026, 12, 1, 13, 20, 41, 560291700, time.UTC)
			)

			// stat returns a file with the size and the mtime
			stat := func(size uint64, mtime time.Time, lock *providerv1beta1.Lock) *providerv1beta1.StatResponse {
				return &providerv1beta1.StatResponse{
					Status: status.NewOK(context.Background()),
					Info: &providerv1beta1.ResourceInfo{
						Lock:  lock,
						Size:  size,
						Mtime: utils.TimeToTS(mtime),
					},
				}
			}

			// expectUpload expects an upload, after which the file has the newMtime
			expectUpload := func() {
				gatewayClient.EXPECT().InitiateFileUpload(mock.Anything, mock.Anything).Times(1).Return(&gateway.InitiateFileUploadResponse{
					Status: status.NewOK(context.Background()),
					Protocols: []*gateway.FileUploadProtocol{
						{
							Protocol:       "simple",
							UploadEndpoint: srv.URL + "/upload/test.txt",
						},
					},
				}, nil)
				gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything).Times(1).Return(stat(26, newMtime, nil), nil)
			}

			putFile := func(lockID, timestamp string) *connector.ConnectorResponse {
				reader := strings.NewReader("Content to upload is here!")
				ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)
				response, err := cc.PutFile(ctx, reader, reader.Size(), lockID, timestamp)
				Expect(err).ToNot(HaveOccurred())
				return response
			}

			BeforeEach(func() {
				cfg.App.Product = "Collabora"
			})

			DescribeTable("saves if the file is still the same",
				func(timestamp string) {
					lock := &providerv1beta1.Lock{LockId: "goodAndValidLock"}
					gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything).Times(1).Return(stat(123456789, mtime, lock), nil)
					expectUpload()

					response := putFile("goodAndValidLock", timestamp)
					Expect(response.Status).To(Equal(200))
					Expect(response.Headers).To(HaveKey(connector.HeaderWopiVersion))
					Expect(response.Body).To(Equal(map[string]any{"LastModifiedTime": "2026-12-01T13:20:41.0000000Z"}))
				},
				Entry("no timestamp", ""),
				Entry("same format as in CheckFileInfo", "2026-12-01T13:16:08.0000000Z"),
				Entry("without a fraction", "2026-12-01T13:16:08Z"),
				Entry("with the full precision", "2026-12-01T13:16:08.7210650Z"),
				Entry("in another time zone", "2026-12-01T15:16:08+02:00"),
			)

			// the mock fails the test if an upload is initiated
			DescribeTable("doesn't save if the file changed",
				func(timestamp string) {
					lock := &providerv1beta1.Lock{LockId: "goodAndValidLock"}
					gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything).Times(1).Return(stat(123456789, mtime, lock), nil)

					response := putFile("goodAndValidLock", timestamp)
					Expect(response.Status).To(Equal(409))
					Expect(response.Headers).To(BeEmpty())
					Expect(response.Body).To(Equal(map[string]any{"COOLStatusCode": 1010}))
				},
				Entry("the file in storage is newer", "2020-01-01T00:00:00.0000000Z"),
				Entry("the file in storage is a second newer", "2026-12-01T13:16:07.0000000Z"),
				Entry("the file in storage is older", "2026-12-01T13:16:09.0000000Z"),
				Entry("same time of day in another time zone", "2026-12-01T13:16:08+02:00"),
				Entry("the timestamp can't be parsed", "yesterday"),
			)

			It("Reports a wrong lock first", func() {
				lock := &providerv1beta1.Lock{LockId: "goodAndValidLock"}
				gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything).Times(1).Return(stat(123456789, mtime, lock), nil)

				response := putFile("notARandomLockId", "2020-01-01T00:00:00.0000000Z")
				Expect(response.Status).To(Equal(409))
				Expect(response.Headers[connector.HeaderWopiLock]).To(Equal("goodAndValidLock"))
				Expect(response.Body).To(BeNil())
			})

			It("Saves to a new empty file without a lock", func() {
				gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything).Times(1).Return(stat(0, mtime, nil), nil)
				expectUpload()

				response := putFile("", "2026-12-01T13:16:08.0000000Z")
				Expect(response.Status).To(Equal(200))
			})

			It("Doesn't save to an empty file that changed", func() {
				gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything).Times(1).Return(stat(0, mtime, nil), nil)

				response := putFile("", "2020-01-01T00:00:00.0000000Z")
				Expect(response.Status).To(Equal(409))
				Expect(response.Body).To(Equal(map[string]any{"COOLStatusCode": 1010}))
			})

			It("Saves if there is no file to overwrite", func() {
				gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything).Times(1).Return(&providerv1beta1.StatResponse{
					Status: status.NewNotFound(context.Background(), "not found"),
				}, nil)
				expectUpload()

				response := putFile("", "2026-12-01T13:16:08.0000000Z")
				Expect(response.Status).To(Equal(200))
			})

			It("Accepts the time from the response in the next save", func() {
				lock := &providerv1beta1.Lock{LockId: "goodAndValidLock"}
				gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything).Times(1).Return(stat(123456789, mtime, lock), nil)
				expectUpload()
				response := putFile("goodAndValidLock", "2026-12-01T13:16:08.0000000Z")
				Expect(response.Status).To(Equal(200))
				timestamp := response.Body.(map[string]any)["LastModifiedTime"].(string)

				gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything).Times(1).Return(stat(26, newMtime, lock), nil)
				expectUpload()
				response = putFile("goodAndValidLock", timestamp)
				Expect(response.Status).To(Equal(200))
			})

			It("Returns the new time after an empty upload", func() {
				lock := &providerv1beta1.Lock{LockId: "goodAndValidLock"}
				gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything).Times(1).Return(stat(123456789, mtime, lock), nil)
				expectUpload()

				reader := strings.NewReader("")
				ctx := middleware.WopiContextToCtx(context.Background(), wopiCtx)
				response, err := cc.PutFile(ctx, reader, reader.Size(), "goodAndValidLock", "2026-12-01T13:16:08.0000000Z")
				Expect(err).ToNot(HaveOccurred())
				Expect(response.Status).To(Equal(200))
				Expect(response.Body).To(Equal(map[string]any{"LastModifiedTime": "2026-12-01T13:20:41.0000000Z"}))
			})

			It("Sends no body to the other office apps", func() {
				cfg.App.Product = "OnlyOffice"
				lock := &providerv1beta1.Lock{LockId: "goodAndValidLock"}
				gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything).Times(1).Return(stat(123456789, mtime, lock), nil)
				expectUpload()

				response := putFile("goodAndValidLock", "")
				Expect(response.Status).To(Equal(200))
				Expect(response.Body).To(BeNil())
			})
		})
	})
})
