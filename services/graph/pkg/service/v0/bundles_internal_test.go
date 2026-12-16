package svc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	collaboration "github.com/cs3org/go-cs3apis/cs3/sharing/collaboration/v1beta1"
	storageprovider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/go-chi/chi/v5"
	"github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/graph/pkg/config"
)

// bundleStore serves the content of one bundle like the dataprovider does, with an eTag that changes on every write.
type bundleStore struct {
	mu      sync.Mutex
	items   []string
	trashed []string
	version int
	puts    int
}

func (s *bundleStore) etag() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fmt.Sprintf(`"v%d"`, s.version)
}

func (s *bundleStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.Method {
	case http.MethodGet:
		w.Header().Set("ETag", fmt.Sprintf(`"v%d"`, s.version))
		_ = json.NewEncoder(w).Encode(bundleContent{Version: 1, Items: s.items, Trashed: s.trashed})
	case http.MethodPut:
		var c bundleContent
		if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.items = c.Items
		s.trashed = c.Trashed
		s.version++
		s.puts++
	}
}

// changeConcurrently stands for another request that changes the bundle between our read and our write.
func (s *bundleStore) changeConcurrently(item string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items = append(s.items, item)
	s.version++
}

var _ = ginkgo.Describe("Bundles", func() {
	var (
		g             Graph
		gatewayClient *cs3mocks.GatewayAPIClient
		store         *bundleStore
		server        *httptest.Server
		rr            *httptest.ResponseRecorder

		drive  = &storageprovider.ResourceId{StorageId: "storage", SpaceId: "space", OpaqueId: "space"}
		bundle = &storageprovider.ResourceId{StorageId: "storage", SpaceId: "space", OpaqueId: "bundle"}
		song   = &storageprovider.ResourceId{StorageId: "storage", SpaceId: "space", OpaqueId: "song"}
	)

	bundleInfo := func(name, bundleType string, items int) *storageprovider.ResourceInfo {
		return &storageprovider.ResourceInfo{
			Id:            bundle,
			Type:          storageprovider.ResourceType_RESOURCE_TYPE_FILE,
			Name:          "6f1c.json",
			PermissionSet: &storageprovider.ResourcePermissions{Stat: true, InitiateFileDownload: true, InitiateFileUpload: true},
			ArbitraryMetadata: &storageprovider.ArbitraryMetadata{Metadata: map[string]string{
				_bundleNameKey:       name,
				_bundleTypeKey:       bundleType,
				_bundleChildCountKey: fmt.Sprint(items),
			}},
		}
	}

	// statsAs answers stats of the bundle with info and of everything else with a plain file
	statsAs := func(info *storageprovider.ResourceInfo) {
		gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(
			func(_ context.Context, req *storageprovider.StatRequest, _ ...grpc.CallOption) (*storageprovider.StatResponse, error) {
				if req.GetRef().GetResourceId().GetOpaqueId() == bundle.GetOpaqueId() {
					return &storageprovider.StatResponse{Status: status.NewOK(context.Background()), Info: info}, nil
				}
				return &storageprovider.StatResponse{Status: status.NewOK(context.Background()), Info: &storageprovider.ResourceInfo{
					Id:   req.GetRef().GetResourceId(),
					Type: storageprovider.ResourceType_RESOURCE_TYPE_FILE,
					Name: "song.mp3",
				}}, nil
			})
	}

	// transfers hands out the store as download and upload endpoint. An upload with an eTag that does not
	// match is aborted like reva does, beforeUpload runs before every upload.
	transfers := func(beforeUpload func(attempt int)) {
		gatewayClient.On("InitiateFileDownload", mock.Anything, mock.Anything).Return(&gateway.InitiateFileDownloadResponse{
			Status:    status.NewOK(context.Background()),
			Protocols: []*gateway.FileDownloadProtocol{{Protocol: "spaces", DownloadEndpoint: server.URL}},
		}, nil)
		attempt := 0
		gatewayClient.On("InitiateFileUpload", mock.Anything, mock.Anything).Return(
			func(_ context.Context, req *storageprovider.InitiateFileUploadRequest, _ ...grpc.CallOption) (*gateway.InitiateFileUploadResponse, error) {
				attempt++
				if beforeUpload != nil {
					beforeUpload(attempt)
				}
				if ifMatch := req.GetIfMatch(); ifMatch != "" && ifMatch != store.etag() {
					return &gateway.InitiateFileUploadResponse{Status: status.NewAborted(context.Background(), nil, "etag mismatch")}, nil
				}
				return &gateway.InitiateFileUploadResponse{
					Status:    status.NewOK(context.Background()),
					Protocols: []*gateway.FileUploadProtocol{{Protocol: "simple", UploadEndpoint: server.URL}},
				}, nil
			})
	}

	metadataSet := func() {
		gatewayClient.On("SetArbitraryMetadata", mock.Anything, mock.Anything).Return(&storageprovider.SetArbitraryMetadataResponse{Status: status.NewOK(context.Background())}, nil)
	}

	params := func(extra ...string) map[string]string {
		p := map[string]string{
			"driveID": storagespace.FormatStorageID(drive.GetStorageId(), drive.GetSpaceId()),
			"itemID":  storagespace.FormatResourceID(bundle),
		}
		for i := 0; i+1 < len(extra); i += 2 {
			p[extra[i]] = extra[i+1]
		}
		return p
	}

	request := func(method, target, body string, params map[string]string) *http.Request {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		ctx := revactx.ContextSetUser(context.Background(), &userpb.User{Id: &userpb.UserId{OpaqueId: "alan"}})
		ctx = revactx.ContextSetToken(ctx, "token")
		rctx := chi.NewRouteContext()
		for k, v := range params {
			rctx.URLParams.Add(k, v)
		}
		return r.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx))
	}

	ginkgo.BeforeEach(func() {
		gatewayClient = &cs3mocks.GatewayAPIClient{}
		pool.RemoveSelector("GatewaySelector" + "eu.opencloud.api.gateway")
		selector := pool.GetSelector[gateway.GatewayAPIClient]("GatewaySelector", "eu.opencloud.api.gateway", func(grpc.ClientConnInterface) gateway.GatewayAPIClient { return gatewayClient })
		logger := log.NewLogger()
		g = Graph{BaseGraphService: BaseGraphService{logger: &logger, gatewaySelector: selector, config: &config.Config{}}}
		store = &bundleStore{items: []string{}, version: 1}
		server = httptest.NewServer(store)
		ginkgo.DeferCleanup(server.Close)
		rr = httptest.NewRecorder()
	})

	ginkgo.Describe("AddBundleChild", func() {
		ginkgo.It("starts over when the bundle was changed concurrently", func() {
			existing := storagespace.FormatResourceID(&storageprovider.ResourceId{StorageId: "storage", SpaceId: "space", OpaqueId: "existing"})
			concurrent := storagespace.FormatResourceID(&storageprovider.ResourceId{StorageId: "storage", SpaceId: "space", OpaqueId: "concurrent"})
			store.items = []string{existing}
			statsAs(bundleInfo("Road Trip", "playlist", 1))
			transfers(func(attempt int) {
				if attempt == 1 {
					store.changeConcurrently(concurrent)
				}
			})
			gatewayClient.On("CreateShare", mock.Anything, mock.Anything).Return(&collaboration.CreateShareResponse{Status: status.NewOK(context.Background())}, nil)
			metadataSet()

			added := storagespace.FormatResourceID(song)
			g.AddBundleChild(rr, request(http.MethodPost, "/children", fmt.Sprintf(`{"id":%q}`, added), params()))

			Expect(rr.Code).To(Equal(http.StatusNoContent), rr.Body.String())
			Expect(store.items).To(Equal([]string{existing, concurrent, added}), "neither change is lost")
			Expect(store.puts).To(Equal(1), "the stale write is aborted before the content is sent")
			gatewayClient.AssertNumberOfCalls(ginkgo.GinkgoT(), "InitiateFileUpload", 2)
			gatewayClient.AssertCalled(ginkgo.GinkgoT(), "SetArbitraryMetadata", mock.Anything, mock.MatchedBy(func(req *storageprovider.SetArbitraryMetadataRequest) bool {
				return req.GetArbitraryMetadata().GetMetadata()[_bundleChildCountKey] == "3"
			}))
			gatewayClient.AssertCalled(ginkgo.GinkgoT(), "CreateShare", mock.Anything, mock.MatchedBy(func(req *collaboration.CreateShareRequest) bool {
				return req.GetResourceInfo().GetId().GetOpaqueId() == song.GetOpaqueId()
			}))
		})

		ginkgo.It("rejects bundles as children", func() {
			gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(&storageprovider.StatResponse{Status: status.NewOK(context.Background()), Info: bundleInfo("Road Trip", "playlist", 0)}, nil)

			g.AddBundleChild(rr, request(http.MethodPost, "/children", fmt.Sprintf(`{"id":%q}`, storagespace.FormatResourceID(bundle)), params()))

			Expect(rr.Code).To(Equal(http.StatusBadRequest))
			gatewayClient.AssertNotCalled(ginkgo.GinkgoT(), "CreateShare", mock.Anything, mock.Anything)
			gatewayClient.AssertNotCalled(ginkgo.GinkgoT(), "InitiateFileUpload", mock.Anything, mock.Anything)
		})
	})

	ginkgo.Describe("RemoveBundleChild", func() {
		ginkgo.It("does not touch the bundle for an item that is not part of it", func() {
			statsAs(bundleInfo("Road Trip", "playlist", 0))
			transfers(nil)

			g.RemoveBundleChild(rr, request(http.MethodDelete, "/children/song", "", params("childID", storagespace.FormatResourceID(song))))

			Expect(rr.Code).To(Equal(http.StatusNotFound))
			Expect(store.puts).To(BeZero())
			gatewayClient.AssertNotCalled(ginkgo.GinkgoT(), "RemoveShare", mock.Anything, mock.Anything)
		})
	})

	ginkgo.Describe("UpdateBundle", func() {
		ginkgo.It("refuses a stale If-Match", func() {
			info := bundleInfo("Road Trip", "playlist", 0)
			info.Etag = `"current"`
			statsAs(info)

			r := request(http.MethodPatch, "/", `{"name":"Night Drive"}`, params())
			r.Header.Set("If-Match", `"stale"`)
			g.UpdateBundle(rr, r)

			Expect(rr.Code).To(Equal(http.StatusPreconditionFailed))
			gatewayClient.AssertNotCalled(ginkgo.GinkgoT(), "SetArbitraryMetadata", mock.Anything, mock.Anything)
			gatewayClient.AssertNotCalled(ginkgo.GinkgoT(), "InitiateFileUpload", mock.Anything, mock.Anything)
		})

		ginkgo.It("refuses an If-Match that another change outdates before the write", func() {
			info := bundleInfo("Road Trip", "playlist", 0)
			info.Etag = store.etag()
			statsAs(info)
			transfers(func(int) { store.changeConcurrently("other") })

			r := request(http.MethodPatch, "/", `{"name":"Night Drive"}`, params())
			r.Header.Set("If-Match", info.Etag)
			g.UpdateBundle(rr, r)

			Expect(rr.Code).To(Equal(http.StatusPreconditionFailed))
			gatewayClient.AssertNotCalled(ginkgo.GinkgoT(), "SetArbitraryMetadata", mock.Anything, mock.Anything)
		})

		ginkgo.It("renames the bundle, changes its type and gives it a new eTag", func() {
			statsAs(bundleInfo("Road Trip", "playlist", 0))
			transfers(nil)
			metadataSet()

			g.UpdateBundle(rr, request(http.MethodPatch, "/", `{"name":"Night Drive","bundle":{"@libre.graph.type":"album"}}`, params()))

			Expect(rr.Code).To(Equal(http.StatusOK), rr.Body.String())
			Expect(store.puts).To(Equal(1), "the content is rewritten for a new eTag")
			gatewayClient.AssertCalled(ginkgo.GinkgoT(), "SetArbitraryMetadata", mock.Anything, mock.MatchedBy(func(req *storageprovider.SetArbitraryMetadataRequest) bool {
				md := req.GetArbitraryMetadata().GetMetadata()
				return md[_bundleNameKey] == "Night Drive" && md[_bundleTypeKey] == "album"
			}))
		})
	})

	ginkgo.Describe("DeleteBundle", func() {
		ginkgo.It("skips the recycle bin", func() {
			statsAs(bundleInfo("Road Trip", "playlist", 0))
			gatewayClient.On("Delete", mock.Anything, mock.Anything).Return(&storageprovider.DeleteResponse{Status: status.NewOK(context.Background())}, nil)
			gatewayClient.On("PurgeRecycle", mock.Anything, mock.Anything).Return(&storageprovider.PurgeRecycleResponse{Status: status.NewOK(context.Background())}, nil)

			g.DeleteBundle(rr, request(http.MethodDelete, "/", "", params()))

			Expect(rr.Code).To(Equal(http.StatusNoContent), rr.Body.String())
			gatewayClient.AssertCalled(ginkgo.GinkgoT(), "PurgeRecycle", mock.Anything, mock.MatchedBy(func(req *storageprovider.PurgeRecycleRequest) bool {
				return req.GetKey() == bundle.GetOpaqueId() && req.GetRef().GetResourceId().GetOpaqueId() == drive.GetOpaqueId()
			}))
		})
	})

	ginkgo.Describe("ListBundles", func() {
		ginkgo.It("lists the bundles of one type", func() {
			album := bundleInfo("Abbey Road", "album", 3)
			album.Id = &storageprovider.ResourceId{StorageId: "storage", SpaceId: "space", OpaqueId: "album"}
			gatewayClient.On("ListContainer", mock.Anything, mock.MatchedBy(func(req *storageprovider.ListContainerRequest) bool {
				return req.GetRef().GetPath() == "./.bundles"
			})).Return(&storageprovider.ListContainerResponse{
				Status: status.NewOK(context.Background()),
				Infos: []*storageprovider.ResourceInfo{
					bundleInfo("Road Trip", "playlist", 2),
					album,
					{Id: song, Type: storageprovider.ResourceType_RESOURCE_TYPE_FILE, Name: "stray.json"},
				},
			}, nil)

			p := params()
			delete(p, "itemID")
			g.ListBundles(rr, request(http.MethodGet, "/bundles?$filter=bundle/@libre.graph.type%20eq%20'album'", "", p))

			Expect(rr.Code).To(Equal(http.StatusOK))
			var res struct {
				Value []struct {
					Name   string          `json:"name"`
					WebURL *string         `json:"webUrl"`
					File   json.RawMessage `json:"file"`
					Bundle struct {
						Type       string `json:"@libre.graph.type"`
						ChildCount int    `json:"childCount"`
					} `json:"bundle"`
				} `json:"value"`
			}
			Expect(json.Unmarshal(rr.Body.Bytes(), &res)).To(Succeed())
			Expect(res.Value).To(HaveLen(1))
			Expect(res.Value[0].Name).To(Equal("Abbey Road"))
			Expect(res.Value[0].Bundle.Type).To(Equal("album"))
			Expect(res.Value[0].Bundle.ChildCount).To(Equal(3))
			Expect(res.Value[0].WebURL).To(BeNil())
			Expect(res.Value[0].File).To(BeNil())
		})
	})

	ginkgo.Describe("bundleItemHandler", func() {
		var hits []string
		handler := func() http.HandlerFunc {
			handled := func(name string) http.HandlerFunc {
				return func(_ http.ResponseWriter, r *http.Request) {
					hits = append(hits, fmt.Sprintf("%s hidden=%t", name, revactx.ContextGetHiddenAccess(r.Context())))
				}
			}
			return g.bundleItemHandler(handled("bundle"), handled("other"))
		}

		ginkgo.BeforeEach(func() {
			hits = nil
		})

		ginkgo.It("serves bundles with the bundle handler and hidden access", func() {
			statsAs(bundleInfo("Road Trip", "playlist", 0))
			handler()(rr, request(http.MethodPatch, "/", "", params()))
			Expect(hits).To(Equal([]string{"bundle hidden=true"}))
		})

		ginkgo.It("serves other items with the other handler", func() {
			gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(&storageprovider.StatResponse{Status: status.NewOK(context.Background()), Info: &storageprovider.ResourceInfo{Id: song}}, nil)
			handler()(rr, request(http.MethodPatch, "/", "", params("itemID", storagespace.FormatResourceID(song))))
			Expect(hits).To(Equal([]string{"other hidden=false"}))
		})

		ginkgo.It("passes the share jail through without a stat", func() {
			handler()(rr, request(http.MethodPatch, "/", "", map[string]string{
				"driveID": "a0ca6a90-a365-4782-871e-d44447bbc668$a0ca6a90-a365-4782-871e-d44447bbc668",
				"itemID":  "a0ca6a90-a365-4782-871e-d44447bbc668$a0ca6a90-a365-4782-871e-d44447bbc668!share",
			}))
			Expect(hits).To(Equal([]string{"other hidden=false"}))
			gatewayClient.AssertNotCalled(ginkgo.GinkgoT(), "Stat", mock.Anything, mock.Anything)
		})
	})

	ginkgo.Describe("syncBundle", func() {
		var songID, otherID string

		ginkgo.BeforeEach(func() {
			songID = storagespace.FormatResourceID(song)
			otherID = storagespace.FormatResourceID(&storageprovider.ResourceId{StorageId: "storage", SpaceId: "space", OpaqueId: "other"})
			store.items = []string{songID, otherID}
			statsAs(bundleInfo("Road Trip", "playlist", 2))
			transfers(nil)
			metadataSet()
		})

		ctx := func() context.Context {
			return request(http.MethodGet, "/", "", nil).Context()
		}
		childCountSetTo := func(n string) {
			gatewayClient.AssertCalled(ginkgo.GinkgoT(), "SetArbitraryMetadata", mock.Anything, mock.MatchedBy(func(req *storageprovider.SetArbitraryMetadataRequest) bool {
				return req.GetArbitraryMetadata().GetMetadata()[_bundleChildCountKey] == n
			}))
		}
		eventItem := func() []*storageprovider.ResourceId {
			return []*storageprovider.ResourceId{{StorageId: "other-storage-id", SpaceId: song.GetSpaceId(), OpaqueId: song.GetOpaqueId()}}
		}
		bundleID := func() string { return storagespace.FormatResourceID(bundle) }

		ginkgo.It("leaves a trashed item out of the child count and keeps it", func() {
			Expect(g.syncBundle(ctx(), bundleID(), eventItem(), bundleItemsTrashed)).To(Succeed())
			Expect(store.items).To(Equal([]string{songID, otherID}))
			Expect(store.trashed).To(Equal([]string{songID}))
			childCountSetTo("1")
		})

		ginkgo.It("counts a restored item again", func() {
			store.trashed = []string{songID}
			Expect(g.syncBundle(ctx(), bundleID(), eventItem(), bundleItemsRestored)).To(Succeed())
			Expect(store.trashed).To(BeEmpty())
			childCountSetTo("2")
		})

		ginkgo.It("removes a purged item", func() {
			store.trashed = []string{songID}
			Expect(g.syncBundle(ctx(), bundleID(), eventItem(), bundleItemsPurged)).To(Succeed())
			Expect(store.items).To(Equal([]string{otherID}))
			Expect(store.trashed).To(BeEmpty())
			childCountSetTo("1")
		})

		ginkgo.It("leaves the bundle alone when nothing changes", func() {
			unrelated := []*storageprovider.ResourceId{{StorageId: "storage", SpaceId: "space", OpaqueId: "unrelated"}}
			Expect(g.syncBundle(ctx(), bundleID(), unrelated, bundleItemsTrashed)).To(Succeed())
			Expect(store.puts).To(BeZero())
			gatewayClient.AssertNotCalled(ginkgo.GinkgoT(), "SetArbitraryMetadata", mock.Anything, mock.Anything)
		})
	})

	ginkgo.Describe("ListBundleChildren", func() {
		ginkgo.It("leaves out the children in the trash", func() {
			songID := storagespace.FormatResourceID(song)
			other := storagespace.FormatResourceID(&storageprovider.ResourceId{StorageId: "storage", SpaceId: "space", OpaqueId: "other"})
			store.items = []string{songID, other}
			store.trashed = []string{songID}
			statsAs(bundleInfo("Road Trip", "playlist", 1))
			transfers(nil)

			g.ListBundleChildren(rr, request(http.MethodGet, "/children", "", params()))

			Expect(rr.Code).To(Equal(http.StatusOK), rr.Body.String())
			var res struct {
				Value []struct {
					ID string `json:"id"`
				} `json:"value"`
			}
			Expect(json.Unmarshal(rr.Body.Bytes(), &res)).To(Succeed())
			Expect(res.Value).To(HaveLen(1))
			Expect(res.Value[0].ID).To(Equal(other))
			Expect(store.puts).To(BeZero(), "reading does not change the bundle")
		})
	})

	ginkgo.It("does not create links to bundles", func() {
		bundleLinksNotSupported(rr, httptest.NewRequest(http.MethodPost, "/createLink", nil))
		Expect(rr.Code).To(Equal(http.StatusBadRequest))
		Expect(rr.Body.String()).To(ContainSubstring("links to bundles are not supported"))
	})
})
