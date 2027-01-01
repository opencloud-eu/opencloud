package search_test

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userv1beta1 "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpcv1beta1 "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	collaborationv1beta1 "github.com/cs3org/go-cs3apis/cs3/sharing/collaboration/v1beta1"
	sprovider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	typesv1beta1 "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	libregraph "github.com/opencloud-eu/libre-graph-api-go"
	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/testing/protocmp"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/opencloud-eu/opencloud/pkg/ast"
	"github.com/opencloud-eu/opencloud/pkg/conversions"
	"github.com/opencloud-eu/opencloud/pkg/log"
	searchmsg "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/messages/search/v0"
	searchsvc "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/services/search/v0"
	"github.com/opencloud-eu/opencloud/services/search/pkg/config"
	"github.com/opencloud-eu/opencloud/services/search/pkg/content"
	contentMocks "github.com/opencloud-eu/opencloud/services/search/pkg/content/mocks"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
	engineMocks "github.com/opencloud-eu/opencloud/services/search/pkg/search/mocks"
)

var _ = Describe("Searchprovider", func() {
	var (
		s               search.Searcher
		extractor       *contentMocks.Extractor
		gatewayClient   *cs3mocks.GatewayAPIClient
		gatewaySelector pool.Selectable[gateway.GatewayAPIClient]
		indexClient     *engineMocks.Engine
		ctx             context.Context
		logger          = log.NewLogger()
		user            = &userv1beta1.User{
			Id: &userv1beta1.UserId{
				OpaqueId: "user",
			},
		}
		otherUser = &userv1beta1.User{
			Id: &userv1beta1.UserId{
				OpaqueId: "otheruser",
			},
		}
		personalSpace = &sprovider.StorageSpace{
			Opaque: &typesv1beta1.Opaque{
				Map: map[string]*typesv1beta1.OpaqueEntry{
					"path": {
						Decoder: "plain",
						Value:   []byte("/foo"),
					},
				},
			},
			Id:        &sprovider.StorageSpaceId{OpaqueId: "storageid$personalspace!personalspace"},
			Root:      &sprovider.ResourceId{StorageId: "storageid", SpaceId: "personalspace", OpaqueId: "personalspace"},
			Name:      "personalspace",
			SpaceType: "personal",
		}

		ri = &sprovider.ResourceInfo{
			Id: &sprovider.ResourceId{
				StorageId: "storageid",
				OpaqueId:  "opaqueid",
			},
			ParentId: &sprovider.ResourceId{
				StorageId: "storageid",
				OpaqueId:  "parentopaqueid",
			},
			Path:  "foo.pdf",
			Size:  12345,
			Mtime: &typesv1beta1.Timestamp{Seconds: 4000},
		}
	)

	BeforeEach(func() {
		pool.RemoveSelector("GatewaySelector" + "eu.opencloud.api.gateway")
		gatewayClient = &cs3mocks.GatewayAPIClient{}
		gatewaySelector = pool.GetSelector[gateway.GatewayAPIClient](
			"GatewaySelector",
			"eu.opencloud.api.gateway",
			func(cc grpc.ClientConnInterface) gateway.GatewayAPIClient {
				return gatewayClient
			},
		)

		ctx = revactx.ContextSetUser(context.Background(), user)
		indexClient = &engineMocks.Engine{}
		extractor = &contentMocks.Extractor{}

		var err error
		s, err = search.NewService(gatewaySelector, indexClient, extractor, nil, logger, &config.Config{})
		Expect(err).ToNot(HaveOccurred())

		gatewayClient.On("Authenticate", mock.Anything, mock.Anything).Return(&gateway.AuthenticateResponse{
			Status: status.NewOK(ctx),
			Token:  "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJleHAiOjQxMDI0NDQ4MDB9.c2lnbmF0dXJl",
		}, nil)
		gatewayClient.On("GetPath", mock.Anything, mock.MatchedBy(func(req *sprovider.GetPathRequest) bool {
			return req.ResourceId.OpaqueId == ri.Id.OpaqueId
		})).Return(&sprovider.GetPathResponse{
			Status: status.NewOK(context.Background()),
			Path:   ri.Path,
		}, nil)
		gatewayClient.On("GetReceivedShare", mock.Anything, mock.Anything).Return(&collaborationv1beta1.GetReceivedShareResponse{
			Status: status.NewOK(ctx),
		}, nil)
		indexClient.On("DocCount").Return(uint64(1), nil)
	})

	Describe("New", func() {
		It("returns a new instance", func() {
			s, err := search.NewService(gatewaySelector, indexClient, extractor, nil, logger, &config.Config{})
			Expect(err).ToNot(HaveOccurred())
			Expect(s).ToNot(BeNil())
		})
	})

	Describe("IndexSpace", func() {
		It("walks the space and indexes all files", func() {
			batch := &engineMocks.BatchOperator{}
			batch.EXPECT().Push().Return(nil)
			gatewayClient.On("GetUserByClaim", mock.Anything, mock.Anything).Return(&userv1beta1.GetUserByClaimResponse{
				Status: status.NewOK(context.Background()),
				User:   user,
			}, nil)
			extractor.On("Extract", mock.Anything, mock.Anything, mock.Anything).Return(content.Document{}, nil)
			indexClient.On("NewBatch", mock.Anything).Return(batch, nil)
			batch.On("Upsert", mock.Anything, mock.Anything).Return(nil)
			indexClient.On("Get", mock.Anything, mock.Anything).Return(nil, search.ErrResourceNotFound)
			gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(&sprovider.StatResponse{
				Status: status.NewOK(context.Background()),
				Info:   ri,
			}, nil)

			err := s.IndexSpace(&sprovider.StorageSpaceId{OpaqueId: "storageid$spaceid!spaceid"}, false)
			Expect(err).ShouldNot(HaveOccurred())
		})

		It("removes an item trashed during the walk again after the push", func() {
			// the walk read the folder before it was trashed: the trash finds nothing
			// to remove yet, and the push indexes the folder as live
			trashed := &sprovider.ResourceId{StorageId: "storageid", SpaceId: "spaceid", OpaqueId: "trashed"}
			var calls []string
			batch := &engineMocks.BatchOperator{}
			batch.EXPECT().Push().RunAndReturn(func() error {
				calls = append(calls, "push")
				return nil
			})
			batch.On("Upsert", mock.Anything, mock.Anything).Run(func(mock.Arguments) {
				calls = append(calls, "upsert")
				s.TrashItem(trashed)
			}).Return(nil)
			indexClient.On("NewBatch", mock.Anything).Return(batch, nil)
			indexClient.On("Get", mock.Anything, mock.Anything).Return(nil, search.ErrResourceNotFound)
			indexClient.On("Delete", "storageid$spaceid!trashed").Run(func(mock.Arguments) {
				calls = append(calls, "delete")
			}).Return(search.ErrResourceNotFound).Once()
			indexClient.On("Delete", "storageid$spaceid!trashed").Run(func(mock.Arguments) {
				calls = append(calls, "delete")
			}).Return(nil).Once()
			gatewayClient.On("GetUserByClaim", mock.Anything, mock.Anything).Return(&userv1beta1.GetUserByClaimResponse{
				Status: status.NewOK(context.Background()),
				User:   user,
			}, nil)
			extractor.On("Extract", mock.Anything, mock.Anything, mock.Anything).Return(content.Document{}, nil)
			gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(&sprovider.StatResponse{
				Status: status.NewOK(context.Background()),
				Info:   ri,
			}, nil)

			Expect(s.IndexSpace(&sprovider.StorageSpaceId{OpaqueId: "storageid$spaceid!spaceid"}, false)).To(Succeed())
			Expect(calls).To(Equal([]string{"upsert", "delete", "push", "delete"}))
		})

		It("does not remove an item again that was restored during the walk", func() {
			trashed := &sprovider.ResourceId{StorageId: "storageid", SpaceId: "spaceid", OpaqueId: "trashed"}
			var calls []string
			batch := &engineMocks.BatchOperator{}
			batch.EXPECT().Push().RunAndReturn(func() error {
				calls = append(calls, "push")
				return nil
			})
			batch.On("Upsert", mock.Anything, mock.Anything).Run(func(mock.Arguments) {
				calls = append(calls, "upsert")
				s.TrashItem(trashed)
				s.RestoreItem(&sprovider.Reference{ResourceId: trashed})
			}).Return(nil)
			indexClient.On("NewBatch", mock.Anything).Return(batch, nil)
			indexClient.On("Get", mock.Anything, mock.Anything).Return(nil, search.ErrResourceNotFound)
			indexClient.On("Delete", "storageid$spaceid!trashed").Run(func(mock.Arguments) {
				calls = append(calls, "delete")
			}).Return(search.ErrResourceNotFound)
			indexClient.On("Restore", "storageid$spaceid!trashed").Run(func(mock.Arguments) {
				calls = append(calls, "restore")
			}).Return(search.ErrResourceNotFound)
			gatewayClient.On("GetUserByClaim", mock.Anything, mock.Anything).Return(&userv1beta1.GetUserByClaimResponse{
				Status: status.NewOK(context.Background()),
				User:   user,
			}, nil)
			extractor.On("Extract", mock.Anything, mock.Anything, mock.Anything).Return(content.Document{}, nil)
			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *sprovider.StatRequest) bool {
				return req.GetRef().GetResourceId().GetOpaqueId() == trashed.GetOpaqueId()
			})).Return(&sprovider.StatResponse{
				Status: status.NewOK(context.Background()),
				Info:   &sprovider.ResourceInfo{Id: trashed, Path: "trashed", Mtime: ri.Mtime},
			}, nil)
			gatewayClient.On("GetPath", mock.Anything, mock.MatchedBy(func(req *sprovider.GetPathRequest) bool {
				return req.GetResourceId().GetOpaqueId() == trashed.GetOpaqueId()
			})).Return(&sprovider.GetPathResponse{
				Status: status.NewOK(context.Background()),
				Path:   "trashed",
			}, nil)
			gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(&sprovider.StatResponse{
				Status: status.NewOK(context.Background()),
				Info:   ri,
			}, nil)

			Expect(s.IndexSpace(&sprovider.StorageSpaceId{OpaqueId: "storageid$spaceid!spaceid"}, false)).To(Succeed())
			Expect(calls).To(Equal([]string{"upsert", "delete", "restore", "push"}))
		})

		It("does not remove an item trashed in another space", func() {
			batch := &engineMocks.BatchOperator{}
			batch.EXPECT().Push().Return(nil)
			batch.On("Upsert", mock.Anything, mock.Anything).Run(func(mock.Arguments) {
				s.TrashItem(&sprovider.ResourceId{StorageId: "storageid", SpaceId: "otherspace", OpaqueId: "trashed"})
			}).Return(nil)
			indexClient.On("NewBatch", mock.Anything).Return(batch, nil)
			indexClient.On("Get", mock.Anything, mock.Anything).Return(nil, search.ErrResourceNotFound)
			indexClient.On("Delete", mock.Anything).Return(search.ErrResourceNotFound)
			gatewayClient.On("GetUserByClaim", mock.Anything, mock.Anything).Return(&userv1beta1.GetUserByClaimResponse{
				Status: status.NewOK(context.Background()),
				User:   user,
			}, nil)
			extractor.On("Extract", mock.Anything, mock.Anything, mock.Anything).Return(content.Document{}, nil)
			gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(&sprovider.StatResponse{
				Status: status.NewOK(context.Background()),
				Info:   ri,
			}, nil)

			Expect(s.IndexSpace(&sprovider.StorageSpaceId{OpaqueId: "storageid$spaceid!spaceid"}, false)).To(Succeed())
			indexClient.AssertNumberOfCalls(GinkgoT(), "Delete", 1)
		})

		It("updates the tags and favorites of an item changed during the walk again after the push", func() {
			// the tag comes in between the walk's reads and its push: a file the walk read
			// before the tag would be written without it
			tagged := &sprovider.ResourceId{StorageId: "storageid", SpaceId: "spaceid", OpaqueId: "tagged"}
			var calls []string
			batch := &engineMocks.BatchOperator{}
			batch.EXPECT().Push().RunAndReturn(func() error {
				calls = append(calls, "push")
				return nil
			})
			batch.On("Upsert", mock.Anything, mock.Anything).Run(func(mock.Arguments) {
				calls = append(calls, "upsert")
				s.UpdateMetadata(&sprovider.Reference{ResourceId: tagged})
			}).Return(nil)
			indexClient.On("NewBatch", mock.Anything).Return(batch, nil)
			indexClient.On("Get", mock.Anything, mock.Anything).Return(nil, search.ErrResourceNotFound)
			indexClient.On("Update", mock.Anything, "storageid$spaceid!tagged", search.MetadataUpdate{Tags: []string{"alpha"}}).Run(func(mock.Arguments) {
				calls = append(calls, "update")
			}).Return(nil)
			gatewayClient.On("GetUserByClaim", mock.Anything, mock.Anything).Return(&userv1beta1.GetUserByClaimResponse{
				Status: status.NewOK(context.Background()),
				User:   user,
			}, nil)
			extractor.On("Extract", mock.Anything, mock.Anything, mock.Anything).Return(content.Document{}, nil)
			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *sprovider.StatRequest) bool {
				return req.GetRef().GetResourceId().GetOpaqueId() == tagged.GetOpaqueId()
			})).Return(&sprovider.StatResponse{
				Status: status.NewOK(context.Background()),
				Info: &sprovider.ResourceInfo{
					Id:                tagged,
					Path:              "tagged",
					Mtime:             ri.Mtime,
					ArbitraryMetadata: &sprovider.ArbitraryMetadata{Metadata: map[string]string{"tags": "alpha"}},
				},
			}, nil)
			gatewayClient.On("GetPath", mock.Anything, mock.MatchedBy(func(req *sprovider.GetPathRequest) bool {
				return req.GetResourceId().GetOpaqueId() == tagged.GetOpaqueId()
			})).Return(&sprovider.GetPathResponse{
				Status: status.NewOK(context.Background()),
				Path:   "tagged",
			}, nil)
			gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(&sprovider.StatResponse{
				Status: status.NewOK(context.Background()),
				Info:   ri,
			}, nil)

			Expect(s.IndexSpace(&sprovider.StorageSpaceId{OpaqueId: "storageid$spaceid!spaceid"}, false)).To(Succeed())
			Expect(calls).To(Equal([]string{"upsert", "update", "push", "update"}))
		})

		It("does not update the metadata of an item changed in another space again", func() {
			info := func(id *sprovider.ResourceId) *sprovider.ResourceInfo {
				return &sprovider.ResourceInfo{Id: id, Path: id.GetOpaqueId(), Mtime: ri.Mtime}
			}
			elsewhere := &sprovider.ResourceId{StorageId: "storageid", SpaceId: "otherspace", OpaqueId: "elsewhere"}
			batch := &engineMocks.BatchOperator{}
			batch.EXPECT().Push().Return(nil)
			batch.On("Upsert", mock.Anything, mock.Anything).Run(func(mock.Arguments) {
				s.UpdateMetadata(&sprovider.Reference{ResourceId: elsewhere})
			}).Return(nil)
			indexClient.On("NewBatch", mock.Anything).Return(batch, nil)
			indexClient.On("Get", mock.Anything, mock.Anything).Return(nil, search.ErrResourceNotFound)
			indexClient.On("Update", mock.Anything, mock.Anything, mock.Anything).Return(nil)
			gatewayClient.On("GetUserByClaim", mock.Anything, mock.Anything).Return(&userv1beta1.GetUserByClaimResponse{
				Status: status.NewOK(context.Background()),
				User:   user,
			}, nil)
			extractor.On("Extract", mock.Anything, mock.Anything, mock.Anything).Return(content.Document{}, nil)
			gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *sprovider.StatRequest) bool {
				return req.GetRef().GetResourceId().GetOpaqueId() == elsewhere.GetOpaqueId()
			})).Return(&sprovider.StatResponse{Status: status.NewOK(context.Background()), Info: info(elsewhere)}, nil)
			gatewayClient.On("GetPath", mock.Anything, mock.MatchedBy(func(req *sprovider.GetPathRequest) bool {
				return req.GetResourceId().GetOpaqueId() == elsewhere.GetOpaqueId()
			})).Return(&sprovider.GetPathResponse{Status: status.NewOK(context.Background()), Path: elsewhere.GetOpaqueId()}, nil)
			gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(&sprovider.StatResponse{
				Status: status.NewOK(context.Background()),
				Info:   ri,
			}, nil)

			Expect(s.IndexSpace(&sprovider.StorageSpaceId{OpaqueId: "storageid$spaceid!spaceid"}, false)).To(Succeed())
			indexClient.AssertNumberOfCalls(GinkgoT(), "Update", 1)
		})

		It("descends into an unchanged folder and indexes only what is missing or outdated below it", func() {
			indexedAt := time.Unix(4000, 0)
			info := func(id string, t sprovider.ResourceType, seconds uint64) *sprovider.ResourceInfo {
				return &sprovider.ResourceInfo{
					Id:       &sprovider.ResourceId{StorageId: "storageid", SpaceId: "spaceid", OpaqueId: id},
					ParentId: &sprovider.ResourceId{StorageId: "storageid", SpaceId: "spaceid", OpaqueId: "spaceid"},
					Type:     t,
					Path:     id,
					Mtime:    &typesv1beta1.Timestamp{Seconds: seconds},
				}
			}
			root := info("spaceid", sprovider.ResourceType_RESOURCE_TYPE_CONTAINER, 4000)
			root.Path = "."
			children := []*sprovider.ResourceInfo{
				info("current", sprovider.ResourceType_RESOURCE_TYPE_FILE, 4000),
				info("outdated", sprovider.ResourceType_RESOURCE_TYPE_FILE, 5000),
				info("missing", sprovider.ResourceType_RESOURCE_TYPE_FILE, 4000),
				info("trashed", sprovider.ResourceType_RESOURCE_TYPE_FILE, 4000),
				info("failed-due", sprovider.ResourceType_RESOURCE_TYPE_FILE, 4000),
				info("failed-waiting", sprovider.ResourceType_RESOURCE_TYPE_FILE, 4000),
				info("failed-given-up", sprovider.ResourceType_RESOURCE_TYPE_FILE, 4000),
				info("failed-given-up-changed", sprovider.ResourceType_RESOURCE_TYPE_FILE, 5000),
				info("failed-unreachable", sprovider.ResourceType_RESOURCE_TYPE_FILE, 4000),
			}
			indexed := map[string]*search.Resource{
				"storageid$spaceid!spaceid":  {Document: content.Document{Mtime: &indexedAt}},
				"storageid$spaceid!current":  {Document: content.Document{Mtime: &indexedAt}},
				"storageid$spaceid!outdated": {Document: content.Document{Mtime: &indexedAt}},
				"storageid$spaceid!trashed":  {Document: content.Document{Mtime: &indexedAt}, Deleted: true},
				"storageid$spaceid!failed-due": {Document: content.Document{Mtime: &indexedAt},
					ExtractionFailure: &search.ExtractionFailure{Count: 1, RetryAt: ptr(time.Now().Add(-time.Minute))}},
				"storageid$spaceid!failed-waiting": {Document: content.Document{Mtime: &indexedAt},
					ExtractionFailure: &search.ExtractionFailure{Count: 2, RetryAt: ptr(time.Now().Add(time.Hour))}},
				"storageid$spaceid!failed-given-up": {Document: content.Document{Mtime: &indexedAt},
					ExtractionFailure: &search.ExtractionFailure{Count: 3}},
				"storageid$spaceid!failed-given-up-changed": {Document: content.Document{Mtime: &indexedAt},
					ExtractionFailure: &search.ExtractionFailure{Count: 3}},
				"storageid$spaceid!failed-unreachable": {Document: content.Document{Mtime: &indexedAt},
					ExtractionFailure: &search.ExtractionFailure{}},
			}

			gatewayClient.On("GetUserByClaim", mock.Anything, mock.Anything).Return(&userv1beta1.GetUserByClaimResponse{
				Status: status.NewOK(context.Background()),
				User:   user,
			}, nil)
			gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(
				func(_ context.Context, req *sprovider.StatRequest, _ ...grpc.CallOption) (*sprovider.StatResponse, error) {
					for _, child := range children {
						if req.GetRef().GetPath() == "./"+child.GetPath() {
							return &sprovider.StatResponse{Status: status.NewOK(context.Background()), Info: child}, nil
						}
					}
					return &sprovider.StatResponse{Status: status.NewOK(context.Background()), Info: root}, nil
				})
			gatewayClient.On("ListContainer", mock.Anything, mock.Anything).Return(&sprovider.ListContainerResponse{
				Status: status.NewOK(context.Background()),
				Infos:  children,
			}, nil)
			indexClient.On("Get", mock.Anything, mock.Anything).Return(
				func(_ context.Context, id string) (*search.Resource, error) {
					if r, ok := indexed[id]; ok {
						return r, nil
					}
					return nil, search.ErrResourceNotFound
				})
			extractor.On("Extract", mock.Anything, mock.Anything, mock.Anything).Return(content.Document{}, nil)

			var upserted []string
			batch := &engineMocks.BatchOperator{}
			batch.EXPECT().Push().Return(nil)
			batch.On("Upsert", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
				upserted = append(upserted, args.String(0))
			}).Return(nil)
			indexClient.On("NewBatch", mock.Anything).Return(batch, nil)

			err := s.IndexSpace(&sprovider.StorageSpaceId{OpaqueId: "storageid$spaceid!spaceid"}, false)
			Expect(err).ShouldNot(HaveOccurred())
			Expect(upserted).To(ConsistOf(
				"storageid$spaceid!outdated",
				"storageid$spaceid!missing",
				"storageid$spaceid!trashed",
				"storageid$spaceid!failed-due",
				"storageid$spaceid!failed-given-up-changed",
				"storageid$spaceid!failed-unreachable",
			))
		})

		Context("when tika or the files are out of reach", func() {
			var (
				files     []string
				extract   func(name string, attempt int) (content.Document, error)
				attempts  map[string]int
				upserted  map[string]search.Resource
				unreached = fmt.Errorf("%w: connection refused", content.ErrUnreachable)
			)

			BeforeEach(func() {
				DeferCleanup(search.SetUnreachableRetryDelay(time.Millisecond))
				attempts = map[string]int{}
				upserted = map[string]search.Resource{}

				root := &sprovider.ResourceInfo{
					Id:    &sprovider.ResourceId{StorageId: "storageid", SpaceId: "spaceid", OpaqueId: "spaceid"},
					Type:  sprovider.ResourceType_RESOURCE_TYPE_CONTAINER,
					Path:  ".",
					Mtime: &typesv1beta1.Timestamp{Seconds: 4000},
				}
				children := func() []*sprovider.ResourceInfo {
					infos := make([]*sprovider.ResourceInfo, 0, len(files))
					for _, name := range files {
						infos = append(infos, &sprovider.ResourceInfo{
							Id:       &sprovider.ResourceId{StorageId: "storageid", SpaceId: "spaceid", OpaqueId: name},
							ParentId: root.GetId(),
							Type:     sprovider.ResourceType_RESOURCE_TYPE_FILE,
							Path:     name,
							Mtime:    &typesv1beta1.Timestamp{Seconds: 4000},
						})
					}
					return infos
				}

				gatewayClient.On("GetUserByClaim", mock.Anything, mock.Anything).Return(&userv1beta1.GetUserByClaimResponse{
					Status: status.NewOK(context.Background()),
					User:   user,
				}, nil)
				gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(
					func(_ context.Context, req *sprovider.StatRequest, _ ...grpc.CallOption) (*sprovider.StatResponse, error) {
						for _, child := range children() {
							if req.GetRef().GetPath() == "./"+child.GetPath() {
								return &sprovider.StatResponse{Status: status.NewOK(context.Background()), Info: child}, nil
							}
						}
						return &sprovider.StatResponse{Status: status.NewOK(context.Background()), Info: root}, nil
					})
				gatewayClient.On("ListContainer", mock.Anything, mock.Anything).Return(
					func(context.Context, *sprovider.ListContainerRequest, ...grpc.CallOption) (*sprovider.ListContainerResponse, error) {
						return &sprovider.ListContainerResponse{Status: status.NewOK(context.Background()), Infos: children()}, nil
					})
				indexClient.On("Get", mock.Anything, mock.Anything).Return(nil, search.ErrResourceNotFound)
				extractor.On("Extract", mock.Anything, mock.Anything).Return(
					func(_ context.Context, info *sprovider.ResourceInfo) (content.Document, error) {
						if info.GetType() == sprovider.ResourceType_RESOURCE_TYPE_CONTAINER {
							return content.Document{}, nil
						}
						attempts[info.GetPath()]++
						return extract(info.GetPath(), attempts[info.GetPath()])
					})

				batch := &engineMocks.BatchOperator{}
				batch.EXPECT().Push().Return(nil)
				batch.On("Upsert", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
					upserted[args.String(0)] = args.Get(1).(search.Resource)
				}).Return(nil)
				indexClient.On("NewBatch", mock.Anything).Return(batch, nil)
			})

			It("retries the extraction and indexes the content once tika answers again", func() {
				files = []string{"report.pdf"}
				extract = func(_ string, attempt int) (content.Document, error) {
					if attempt < 3 {
						return content.Document{Name: "report.pdf"}, unreached
					}
					return content.Document{Name: "report.pdf", Content: "quarterly numbers"}, nil
				}

				Expect(s.IndexSpace(&sprovider.StorageSpaceId{OpaqueId: "storageid$spaceid!spaceid"}, false)).To(Succeed())
				Expect(attempts).To(Equal(map[string]int{"report.pdf": 3}))
				r := upserted["storageid$spaceid!report.pdf"]
				Expect(r.Content).To(Equal("quarterly numbers"))
				Expect(r.ExtractionFailure).To(BeNil())
			})

			It("indexes a file by name and reports it when tika does not answer, even below the streak limit", func() {
				files = []string{"gone.pdf"}
				extract = func(name string, _ int) (content.Document, error) {
					return content.Document{Name: name}, unreached
				}
				probing := probingExtractor{Extractor: extractor, remote: remoteFiles, probe: func() error { return unreached }}
				var err error
				s, err = search.NewService(gatewaySelector, indexClient, probing, nil, logger, &config.Config{})
				Expect(err).ToNot(HaveOccurred())

				err = s.IndexSpace(&sprovider.StorageSpaceId{OpaqueId: "storageid$spaceid!spaceid"}, false)
				Expect(err).To(MatchError(search.ErrTikaUnreachable))
				Expect(err).To(MatchError(content.ErrUnreachable))
				Expect(err).To(MatchError(ContainSubstring("1 files indexed by name only")))
				Expect(upserted["storageid$spaceid!gone.pdf"].ExtractionFailure).To(Equal(&search.ExtractionFailure{}))
			})

			It("indexes a file by name without failing the walk when only the download is out of reach", func() {
				files = []string{"gone.pdf", "report.pdf"}
				extract = func(name string, _ int) (content.Document, error) {
					if name == "gone.pdf" {
						return content.Document{Name: name}, unreached
					}
					return content.Document{Name: name}, nil
				}
				probing := probingExtractor{Extractor: extractor, remote: remoteFiles, probe: func() error { return nil }}
				var err error
				s, err = search.NewService(gatewaySelector, indexClient, probing, nil, logger, &config.Config{})
				Expect(err).ToNot(HaveOccurred())

				Expect(s.IndexSpace(&sprovider.StorageSpaceId{OpaqueId: "storageid$spaceid!spaceid"}, false)).To(Succeed())
				Expect(attempts).To(Equal(map[string]int{"gone.pdf": 6, "report.pdf": 1}))
				Expect(upserted).To(HaveKey("storageid$spaceid!report.pdf"))
				Expect(upserted["storageid$spaceid!gone.pdf"].ExtractionFailure).To(Equal(&search.ExtractionFailure{}))
			})

			It("does not retry a file tika cannot parse", func() {
				files = []string{"scan.png"}
				extract = func(name string, _ int) (content.Document, error) {
					return content.Document{Name: name}, fmt.Errorf("%w %q", content.ErrUnparsable, name)
				}

				Expect(s.IndexSpace(&sprovider.StorageSpaceId{OpaqueId: "storageid$spaceid!spaceid"}, false)).To(Succeed())
				Expect(attempts).To(Equal(map[string]int{"scan.png": 1}))
			})

			It("does not retry a download the storage refuses and counts it as a failure", func() {
				files = []string{"gone.pdf"}
				extract = func(name string, _ int) (content.Document, error) {
					return content.Document{Name: name}, errors.New("could not load resoure: not found")
				}

				Expect(s.IndexSpace(&sprovider.StorageSpaceId{OpaqueId: "storageid$spaceid!spaceid"}, false)).To(Succeed())
				Expect(attempts).To(Equal(map[string]int{"gone.pdf": 1}))
				Expect(upserted["storageid$spaceid!gone.pdf"].ExtractionFailure.Count).To(Equal(1))
			})

			It("stops retrying once the files stay out of reach, indexes the remaining files by name and reports it as no tika outage", func() {
				files = []string{"a.pdf", "b.pdf", "c.pdf", "d.pdf", "e.pdf", "f.pdf", "g.pdf"}
				extract = func(name string, _ int) (content.Document, error) {
					return content.Document{Name: name}, unreached
				}
				probing := probingExtractor{Extractor: extractor, remote: remoteFiles, probe: func() error { return nil }}
				var err error
				s, err = search.NewService(gatewaySelector, indexClient, probing, nil, logger, &config.Config{})
				Expect(err).ToNot(HaveOccurred())

				err = s.IndexSpace(&sprovider.StorageSpaceId{OpaqueId: "storageid$spaceid!spaceid"}, false)
				Expect(err).To(MatchError(unreached))
				Expect(errors.Is(err, search.ErrTikaUnreachable)).To(BeFalse())
				Expect(err).To(MatchError(ContainSubstring("7 files indexed by name only")))
				Expect(attempts).To(Equal(map[string]int{
					"a.pdf": 6, "b.pdf": 6, "c.pdf": 6, "d.pdf": 6, "e.pdf": 6,
					"f.pdf": 1, "g.pdf": 1,
				}))
				for _, name := range files {
					Expect(upserted).To(HaveKey("storageid$spaceid!" + name))
				}
			})

			It("retries again once an extraction succeeds after the files were out of reach", func() {
				files = []string{"a.pdf", "b.pdf", "c.pdf", "d.pdf", "e.pdf", "back.pdf", "z.pdf"}
				extract = func(name string, attempt int) (content.Document, error) {
					switch {
					case name == "back.pdf":
						return content.Document{Name: name}, nil
					case name == "z.pdf" && attempt > 1:
						return content.Document{Name: name}, nil
					}
					return content.Document{Name: name}, unreached
				}

				// the files were out of reach during the walk, which is still reported
				err := s.IndexSpace(&sprovider.StorageSpaceId{OpaqueId: "storageid$spaceid!spaceid"}, false)
				Expect(err).To(MatchError(ContainSubstring("5 files indexed by name only")))
				Expect(errors.Is(err, search.ErrTikaUnreachable)).To(BeFalse())
				Expect(attempts).To(HaveKeyWithValue("back.pdf", 1))
				Expect(attempts).To(HaveKeyWithValue("z.pdf", 2))
			})

			It("skips the extraction while tika does not answer its version", func() {
				files = []string{"a.pdf", "b.pdf", "c.pdf", "d.pdf", "e.pdf", "f.pdf", "g.pdf"}
				extract = func(name string, _ int) (content.Document, error) {
					if name == "g.pdf" {
						return content.Document{Name: name, Content: "back"}, nil
					}
					return content.Document{Name: name}, unreached
				}
				// tika hangs from the first file on and answers again once f.pdf is indexed
				probing := probingExtractor{Extractor: extractor, remote: remoteFiles, probe: func() error {
					if _, back := upserted["storageid$spaceid!f.pdf"]; attempts["a.pdf"] > 0 && !back {
						return unreached
					}
					return nil
				}}
				var err error
				s, err = search.NewService(gatewaySelector, indexClient, probing, nil, logger, &config.Config{})
				Expect(err).ToNot(HaveOccurred())

				err = s.IndexSpace(&sprovider.StorageSpaceId{OpaqueId: "storageid$spaceid!spaceid"}, false)
				Expect(err).To(MatchError(search.ErrTikaUnreachable))
				Expect(err).To(MatchError(unreached))
				Expect(attempts).To(Equal(map[string]int{"a.pdf": 1, "g.pdf": 1}))
				for _, name := range files {
					Expect(upserted).To(HaveKey("storageid$spaceid!" + name))
				}
				Expect(upserted["storageid$spaceid!g.pdf"].Content).To(Equal("back"))
			})

			It("keeps tika down across a file the extractor does not send to tika", func() {
				files = []string{"a.pdf", "b.pdf", "c.pdf", "d.pdf", "e.pdf", "huge.pdf", "f.pdf"}
				extract = func(name string, _ int) (content.Document, error) {
					if name == "huge.pdf" {
						return content.Document{Name: name}, nil
					}
					return content.Document{Name: name}, unreached
				}
				probing := probingExtractor{
					Extractor: extractor,
					remote: func(info *sprovider.ResourceInfo) bool {
						return remoteFiles(info) && info.GetPath() != "huge.pdf"
					},
					probe: func() error { return nil },
				}
				var err error
				s, err = search.NewService(gatewaySelector, indexClient, probing, nil, logger, &config.Config{})
				Expect(err).ToNot(HaveOccurred())

				err = s.IndexSpace(&sprovider.StorageSpaceId{OpaqueId: "storageid$spaceid!spaceid"}, false)
				Expect(err).To(MatchError(ContainSubstring("files indexed by name only")))
				Expect(errors.Is(err, search.ErrTikaUnreachable)).To(BeFalse())
				Expect(attempts).To(HaveKeyWithValue("huge.pdf", 1))
				Expect(attempts).To(HaveKeyWithValue("f.pdf", 1))
			})
		})
	})

	Describe("indexing a resource in full", func() {
		BeforeEach(func() {
			// a resource the index does not hold yet takes the full path
			indexClient.On("Update", mock.Anything, mock.Anything, mock.Anything).Return(search.ErrResourceNotFound)
		})

		DescribeTable("marks a resource hidden when a dot starts one of its names",
			func(path string, hidden bool) {
				info := &sprovider.ResourceInfo{
					Id:       &sprovider.ResourceId{StorageId: "storageid", SpaceId: "spaceid", OpaqueId: "hidden-opaqueid"},
					ParentId: &sprovider.ResourceId{StorageId: "storageid", OpaqueId: "parentopaqueid"},
					Path:     path,
				}
				gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(&sprovider.StatResponse{
					Status: status.NewOK(context.Background()),
					Info:   info,
				}, nil)
				gatewayClient.On("GetPath", mock.Anything, mock.MatchedBy(func(req *sprovider.GetPathRequest) bool {
					return req.GetResourceId().GetOpaqueId() == info.GetId().GetOpaqueId()
				})).Return(&sprovider.GetPathResponse{
					Status: status.NewOK(context.Background()),
					Path:   path,
				}, nil)
				extractor.On("Extract", mock.Anything, mock.Anything, mock.Anything).Return(content.Document{}, nil)

				var indexed search.Resource
				indexClient.On("Upsert", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
					indexed = args.Get(1).(search.Resource)
				}).Return(nil)

				s.UpdateMetadata(&sprovider.Reference{ResourceId: info.GetId()})
				Expect(indexed.Hidden).To(Equal(hidden))
			},
			Entry("./documents/notes.txt", "./documents/notes.txt", false),
			Entry("./documents/.notes.txt", "./documents/.notes.txt", true),
			Entry("documents/.notes.txt", "documents/.notes.txt", true),
			Entry("./.git/config", "./.git/config", true),
			Entry(".git/config", ".git/config", true),
			Entry("/.git/config", "/.git/config", true),
			Entry("./", "./", false),
			Entry("/", "/", false),
		)

		DescribeTable("indexes an unparsable resource by name and counts the failures of its version",
			func(previous *search.Resource, count int, retryIn time.Duration) {
				gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(&sprovider.StatResponse{
					Status: status.NewOK(context.Background()),
					Info:   ri,
				}, nil)
				extractor.On("Extract", mock.Anything, mock.Anything, mock.Anything).Return(content.Document{Name: "scan.png"}, fmt.Errorf("%w %q", content.ErrUnparsable, "scan.png"))
				if previous == nil {
					indexClient.On("Get", mock.Anything, mock.Anything).Return(nil, search.ErrResourceNotFound)
				} else {
					indexClient.On("Get", mock.Anything, mock.Anything).Return(previous, nil)
				}

				var indexed search.Resource
				indexClient.On("Upsert", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
					indexed = args.Get(1).(search.Resource)
				}).Return(nil)

				s.UpdateMetadata(&sprovider.Reference{ResourceId: ri.GetId()})
				Expect(indexed.Name).To(Equal("scan.png"))
				Expect(indexed.ExtractionFailure).ToNot(BeNil())
				Expect(indexed.ExtractionFailure.Count).To(Equal(count))
				if retryIn == 0 {
					Expect(indexed.ExtractionFailure.RetryAt).To(BeNil())
				} else {
					Expect(indexed.ExtractionFailure.RetryAt).NotTo(BeNil())
					Expect(*indexed.ExtractionFailure.RetryAt).To(BeTemporally("~", time.Now().Add(retryIn), time.Minute))
				}
			},
			Entry("first failure", nil, 1, time.Hour),
			Entry("second failure of the same version",
				&search.Resource{Document: content.Document{Mtime: ptr(time.Unix(4000, 0))}, ExtractionFailure: &search.ExtractionFailure{Count: 1}},
				2, 24*time.Hour),
			Entry("third failure of the same version gives up",
				&search.Resource{Document: content.Document{Mtime: ptr(time.Unix(4000, 0))}, ExtractionFailure: &search.ExtractionFailure{Count: 2}},
				3, time.Duration(0)),
			Entry("a new version starts over",
				&search.Resource{Document: content.Document{Mtime: ptr(time.Unix(3000, 0))}, ExtractionFailure: &search.ExtractionFailure{Count: 3}},
				1, time.Hour),
		)

		DescribeTable("indexes a resource by name without counting when tika or the file is unreachable",
			func(previous *search.Resource, getErr error, written bool) {
				gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(&sprovider.StatResponse{
					Status: status.NewOK(context.Background()),
					Info:   ri,
				}, nil)
				extractor.On("Extract", mock.Anything, mock.Anything, mock.Anything).Return(content.Document{Name: "scan.png"}, fmt.Errorf("%w: connection refused", content.ErrUnreachable))
				indexClient.On("Get", mock.Anything, mock.Anything).Return(previous, getErr)

				var indexed []search.Resource
				indexClient.On("Upsert", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
					indexed = append(indexed, args.Get(1).(search.Resource))
				}).Return(nil)

				s.UpdateMetadata(&sprovider.Reference{ResourceId: ri.GetId()})
				if !written {
					Expect(indexed).To(BeEmpty())
					return
				}
				Expect(indexed).To(HaveLen(1))
				Expect(indexed[0].Name).To(Equal("scan.png"))
				Expect(indexed[0].ExtractionFailure).To(Equal(&search.ExtractionFailure{}))
			},
			Entry("a new resource", nil, search.ErrResourceNotFound, true),
			Entry("an outdated entry",
				&search.Resource{Document: content.Document{Mtime: ptr(time.Unix(3000, 0)), Content: "old"}},
				nil, true),
			Entry("an outdated entry with parse failures starts over",
				&search.Resource{Document: content.Document{Mtime: ptr(time.Unix(3000, 0))}, ExtractionFailure: &search.ExtractionFailure{Count: 2}},
				nil, true),
			Entry("a current entry keeps its content",
				&search.Resource{Document: content.Document{Mtime: ptr(time.Unix(4000, 0)), Content: "extracted"}},
				nil, false),
			Entry("a current entry keeps its parse failures",
				&search.Resource{Document: content.Document{Mtime: ptr(time.Unix(4000, 0))}, ExtractionFailure: &search.ExtractionFailure{Count: 3}},
				nil, false),
			Entry("an unknown entry is left alone", nil, errors.New("index unavailable"), false),
		)

		Context("with facets stored on the resource", func() {
			var (
				info  *sprovider.ResourceInfo
				calls []string
				set   map[string]string
				unset []string
			)

			BeforeEach(func() {
				calls, set, unset = nil, nil, nil
				info = &sprovider.ResourceInfo{
					Id:       &sprovider.ResourceId{StorageId: "storageid", SpaceId: "spaceid", OpaqueId: "photo-opaqueid"},
					ParentId: &sprovider.ResourceId{StorageId: "storageid", OpaqueId: "parentopaqueid"},
					Path:     "./photo.jpg",
					ArbitraryMetadata: &sprovider.ArbitraryMetadata{
						Metadata: map[string]string{
							"libre.graph.photo.cameraMake":    "Canon",
							"libre.graph.photo.iso":           "100",
							"libre.graph.location.altitude":   "12",
							"http://owncloud.org/ns/favorite": "1",
						},
					},
				}
				gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(&sprovider.StatResponse{
					Status: status.NewOK(context.Background()),
					Info:   info,
				}, nil)
				gatewayClient.On("GetPath", mock.Anything, mock.MatchedBy(func(req *sprovider.GetPathRequest) bool {
					return req.GetResourceId().GetOpaqueId() == info.GetId().GetOpaqueId()
				})).Return(&sprovider.GetPathResponse{
					Status: status.NewOK(context.Background()),
					Path:   info.GetPath(),
				}, nil)
				indexClient.On("Upsert", mock.Anything, mock.Anything).Return(nil)
				gatewayClient.On("SetArbitraryMetadata", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
					calls = append(calls, "set")
					set = args.Get(1).(*sprovider.SetArbitraryMetadataRequest).GetArbitraryMetadata().GetMetadata()
				}).Return(&sprovider.SetArbitraryMetadataResponse{Status: status.NewOK(context.Background())}, nil)
				gatewayClient.On("UnsetArbitraryMetadata", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
					calls = append(calls, "unset")
					unset = args.Get(1).(*sprovider.UnsetArbitraryMetadataRequest).GetArbitraryMetadataKeys()
				}).Return(&sprovider.UnsetArbitraryMetadataResponse{Status: status.NewOK(context.Background())}, nil)
			})

			It("removes the facets the extraction no longer produces after storing the new ones", func() {
				extractor.On("Extract", mock.Anything, mock.Anything, mock.Anything).Return(content.Document{
					Photo: &libregraph.Photo{CameraMake: libregraph.PtrString("Nikon")},
				}, nil)

				s.UpdateMetadata(&sprovider.Reference{ResourceId: info.GetId()})
				Expect(calls).To(Equal([]string{"set", "unset"}))
				Expect(set).To(Equal(map[string]string{"libre.graph.photo.cameraMake": "Nikon"}))
				Expect(unset).To(ConsistOf("libre.graph.photo.iso", "libre.graph.location.altitude"))
			})

			It("removes all facets when the extraction produces none", func() {
				extractor.On("Extract", mock.Anything, mock.Anything, mock.Anything).Return(content.Document{}, nil)

				s.UpdateMetadata(&sprovider.Reference{ResourceId: info.GetId()})
				Expect(calls).To(Equal([]string{"unset"}))
				Expect(unset).To(ConsistOf("libre.graph.photo.cameraMake", "libre.graph.photo.iso", "libre.graph.location.altitude"))
			})

			It("removes keys of facets the indexer no longer knows", func() {
				info.ArbitraryMetadata.Metadata["libre.graph.retiredFacet.field"] = "value"
				extractor.On("Extract", mock.Anything, mock.Anything, mock.Anything).Return(content.Document{
					Photo:    &libregraph.Photo{CameraMake: libregraph.PtrString("Canon"), Iso: libregraph.PtrInt32(100)},
					Location: &libregraph.GeoCoordinates{Altitude: libregraph.PtrFloat64(12)},
				}, nil)

				s.UpdateMetadata(&sprovider.Reference{ResourceId: info.GetId()})
				Expect(calls).To(Equal([]string{"unset"}))
				Expect(unset).To(ConsistOf("libre.graph.retiredFacet.field"))
			})

			It("writes only the keys whose value changed", func() {
				extractor.On("Extract", mock.Anything, mock.Anything, mock.Anything).Return(content.Document{
					Photo:    &libregraph.Photo{CameraMake: libregraph.PtrString("Canon"), Iso: libregraph.PtrInt32(200)},
					Location: &libregraph.GeoCoordinates{Altitude: libregraph.PtrFloat64(12), Latitude: libregraph.PtrFloat64(48.1)},
				}, nil)

				s.UpdateMetadata(&sprovider.Reference{ResourceId: info.GetId()})
				Expect(calls).To(Equal([]string{"set"}))
				Expect(set).To(Equal(map[string]string{
					"libre.graph.photo.iso":         "200",
					"libre.graph.location.latitude": "48.1",
				}))
			})

			It("does not touch the storage when the extraction still produces every stored facet unchanged", func() {
				extractor.On("Extract", mock.Anything, mock.Anything, mock.Anything).Return(content.Document{
					Photo:    &libregraph.Photo{CameraMake: libregraph.PtrString("Canon"), Iso: libregraph.PtrInt32(100)},
					Location: &libregraph.GeoCoordinates{Altitude: libregraph.PtrFloat64(12)},
				}, nil)

				s.UpdateMetadata(&sprovider.Reference{ResourceId: info.GetId()})
				Expect(calls).To(BeEmpty())
			})

			It("keeps the stored facets when the extraction failed", func() {
				extractor.On("Extract", mock.Anything, mock.Anything, mock.Anything).Return(content.Document{}, content.ErrUnparsable)
				indexClient.On("Get", mock.Anything, mock.Anything).Return(nil, search.ErrResourceNotFound)

				s.UpdateMetadata(&sprovider.Reference{ResourceId: info.GetId()})
				Expect(calls).To(BeEmpty())
			})
		})
	})

	DescribeTable("SanitizeHighlights",
		func(highlights, expected string) {
			Expect(search.SanitizeHighlights(highlights)).To(Equal(expected))
		},
		Entry("plain text", "foo <mark>bar</mark> baz", "foo <mark>bar</mark> baz"),
		Entry("raw markup", "<img src=x> <mark>bar</mark>", "&lt;img src=x&gt; <mark>bar</mark>"),
		Entry("already escaped", "&lt;img src=x&gt; <mark>bar</mark>", "&lt;img src=x&gt; <mark>bar</mark>"),
		Entry("escaped text from the file stays as typed", "&amp;lt;img src=x&amp;gt; <mark>bar</mark>", "&amp;lt;img src=x&amp;gt; <mark>bar</mark>"),
		Entry("markup inside a mark", "<mark><b>bar</b></mark>", "<mark>&lt;b&gt;bar&lt;/b&gt;</mark>"),
		Entry("a mark with attributes", `<mark class="x">bar</mark>`, "&lt;mark class=&#34;x&#34;&gt;bar</mark>"),
		Entry("an escaped ampersand stays single", "Tom &amp; Jerry", "Tom &amp; Jerry"),
		Entry("empty", "", ""),
	)

	DescribeTable("IsHidden",
		func(path string, hidden bool) {
			Expect(search.IsHidden(path)).To(Equal(hidden))
		},
		Entry("a plain path", "./documents/notes.txt", false),
		Entry("a dot file", "./documents/.notes.txt", true),
		Entry("a dot folder above it", "./.git/config", true),
		Entry("the current folder", ".", false),
		Entry("a leading traversal", "../documents/notes.txt", false),
		Entry("a traversal in the middle", "./documents/../notes.txt", false),
		Entry("a traversal out of a dot folder", "./.git/../notes.txt", false),
	)

	Describe("UpdateMetadata", func() {
		var info *sprovider.ResourceInfo

		BeforeEach(func() {
			info = &sprovider.ResourceInfo{
				Id:       &sprovider.ResourceId{StorageId: "storageid", SpaceId: "spaceid", OpaqueId: "tagged-opaqueid"},
				ParentId: &sprovider.ResourceId{StorageId: "storageid", OpaqueId: "parentopaqueid"},
				Path:     "./report.pdf",
				Size:     12345,
				ArbitraryMetadata: &sprovider.ArbitraryMetadata{
					Metadata: map[string]string{"tags": "alpha,beta"},
				},
				Opaque: &typesv1beta1.Opaque{
					Map: map[string]*typesv1beta1.OpaqueEntry{
						"favorites": {Decoder: "json", Value: []byte(`["user-1"]`)},
					},
				},
			}
			gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(&sprovider.StatResponse{
				Status: status.NewOK(context.Background()),
				Info:   info,
			}, nil)
			gatewayClient.On("GetPath", mock.Anything, mock.MatchedBy(func(req *sprovider.GetPathRequest) bool {
				return req.GetResourceId().GetOpaqueId() == info.GetId().GetOpaqueId()
			})).Return(&sprovider.GetPathResponse{
				Status: status.NewOK(context.Background()),
				Path:   info.GetPath(),
			}, nil)
		})

		It("rewrites the tags and favorites without extracting the content", func() {
			indexClient.On("Update", mock.Anything, "storageid$spaceid!tagged-opaqueid", search.MetadataUpdate{
				Tags:      []string{"alpha", "beta"},
				Favorites: []string{"user-1"},
			}).Return(nil)

			s.UpdateMetadata(&sprovider.Reference{ResourceId: info.GetId()})
			indexClient.AssertNumberOfCalls(GinkgoT(), "Update", 1)
			extractor.AssertNotCalled(GinkgoT(), "Extract", mock.Anything, mock.Anything)
			indexClient.AssertNotCalled(GinkgoT(), "Upsert", mock.Anything, mock.Anything)
		})

		It("indexes the resource in full when the index does not hold it yet", func() {
			indexClient.On("Update", mock.Anything, mock.Anything, mock.Anything).Return(search.ErrResourceNotFound)
			extractor.On("Extract", mock.Anything, mock.Anything).Return(content.Document{Tags: []string{"alpha", "beta"}}, nil)

			var indexed search.Resource
			indexClient.On("Upsert", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
				indexed = args.Get(1).(search.Resource)
			}).Return(nil)

			s.UpdateMetadata(&sprovider.Reference{ResourceId: info.GetId()})
			Expect(indexed.ID).To(Equal("storageid$spaceid!tagged-opaqueid"))
			gatewayClient.AssertNumberOfCalls(GinkgoT(), "Stat", 1)
		})

		It("does not extract the content when the update fails for another reason", func() {
			indexClient.On("Update", mock.Anything, mock.Anything, mock.Anything).Return(errors.New("cluster unavailable"))

			s.UpdateMetadata(&sprovider.Reference{ResourceId: info.GetId()})
			extractor.AssertNotCalled(GinkgoT(), "Extract", mock.Anything, mock.Anything)
			indexClient.AssertNotCalled(GinkgoT(), "Upsert", mock.Anything, mock.Anything)
		})
	})

	Describe("Search", func() {
		It("fails when an empty query is given", func() {
			res, err := s.Search(ctx, &searchsvc.SearchRequest{
				Query: "",
			})
			Expect(err).To(HaveOccurred())
			Expect(res).To(BeNil())
		})

		Context("with a personal space", func() {
			BeforeEach(func() {
				gatewayClient.On("ListStorageSpaces", mock.Anything, mock.Anything).Return(&sprovider.ListStorageSpacesResponse{
					Status:        status.NewOK(ctx),
					StorageSpaces: []*sprovider.StorageSpace{personalSpace},
				}, nil)
				indexClient.On("Search", mock.Anything, mock.Anything).Return(&search.IndexResult{
					TotalMatches: 1,
					Matches: []*searchmsg.Match{
						{
							Score: 1,
							Entity: &searchmsg.Entity{
								Ref: &searchmsg.Reference{
									ResourceId: &searchmsg.ResourceID{
										StorageId: personalSpace.Root.StorageId,
										SpaceId:   personalSpace.Root.SpaceId,
										OpaqueId:  personalSpace.Root.OpaqueId,
									},
									Path: "./path/to/Foo.pdf",
								},
								Id: &searchmsg.ResourceID{
									StorageId: personalSpace.Root.StorageId,
									OpaqueId:  "foo-id",
								},
								Name:       "Foo.pdf",
								Highlights: `foo <img src=x> <mark>bar</mark>`,
							},
						},
					},
				}, nil)
				gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(&sprovider.StatResponse{
					Status: status.NewOK(context.Background()),
					Info:   ri,
				}, nil)
			})

			It("escapes the highlights whatever the engine returned", func() {
				res, err := s.Search(ctx, &searchsvc.SearchRequest{
					Query: "bar",
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(res.Matches).To(HaveLen(1))
				Expect(res.Matches[0].Entity.Highlights).To(Equal(`foo &lt;img src=x&gt; <mark>bar</mark>`))
			})

			It("does not mess with field-based searches", func() {
				_, err := s.Search(ctx, &searchsvc.SearchRequest{
					Query: "Size<10",
				})
				Expect(err).ToNot(HaveOccurred())
				indexClient.AssertCalled(GinkgoT(), "Search", mock.Anything, mock.MatchedBy(func(req *search.IndexQuery) bool {
					return render(req.Query.Nodes) == render(parse("Size<10").Nodes)
				}))
			})

			It("adds the query filter with the personal space root filled in", func() {
				s, err := search.NewService(gatewaySelector, indexClient, extractor, nil, logger, &config.Config{
					QueryTemplate: `({{.QUERY}}) AND (NOT path:"./.space" AND NOT id:{{.SPACE_ROOT_PERSONAL}})`,
				})
				Expect(err).ToNot(HaveOccurred())
				_, err = s.Search(ctx, &searchsvc.SearchRequest{Query: "foo"})
				Expect(err).ToNot(HaveOccurred())
				indexClient.AssertCalled(GinkgoT(), "Search", mock.Anything, mock.MatchedBy(func(req *search.IndexQuery) bool {
					return render(req.Query.Nodes) == render(parse(`(foo) AND (NOT path:"./.space" AND NOT id:"storageid$personalspace!personalspace")`).Nodes)
				}))
			})

			It("continues with the remaining spaces when one fails", func() {
				failingClient := &engineMocks.Engine{}
				failingClient.On("Search", mock.Anything, mock.Anything).Run(func(mock.Arguments) {
					panic("unexpected")
				}).Return(nil, nil)
				s, err := search.NewService(gatewaySelector, failingClient, extractor, nil, logger, &config.Config{})
				Expect(err).ToNot(HaveOccurred())

				res, err := s.Search(ctx, &searchsvc.SearchRequest{Query: "foo"})
				Expect(err).ToNot(HaveOccurred())
				Expect(res.TotalMatches).To(Equal(int32(0)))
				Expect(res.Matches).To(BeEmpty())
			})

			It("searches the personal user space", func() {
				res, err := s.Search(ctx, &searchsvc.SearchRequest{
					Query: "foo",
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(res).ToNot(BeNil())
				Expect(res.TotalMatches).To(Equal(int32(1)))
				Expect(len(res.Matches)).To(Equal(1))
				match := res.Matches[0]
				Expect(match.Entity.Id.OpaqueId).To(Equal("foo-id"))
				Expect(match.Entity.Name).To(Equal("Foo.pdf"))
				Expect(match.Entity.Ref.ResourceId.OpaqueId).To(Equal(personalSpace.Root.OpaqueId))
				Expect(match.Entity.Ref.Path).To(Equal("./path/to/Foo.pdf"))
			})

			It("forwards aggregations to the engine", func() {
				_, err := s.Search(ctx, &searchsvc.SearchRequest{
					Query: "foo",
					Aggregations: []*searchsvc.AggregationOption{
						{Field: "audio.artist", Size: 10},
					},
				})
				Expect(err).ToNot(HaveOccurred())
				indexClient.AssertCalled(GinkgoT(), "Search", mock.Anything, mock.MatchedBy(func(req *search.IndexQuery) bool {
					return len(req.Aggregations) == 1 &&
						req.Aggregations[0].Field == "audio.artist" &&
						req.Aggregations[0].Size == 10
				}))
			})
		})

		DescribeTable("rejects a request the index cannot answer without asking the engine",
			func(req *searchsvc.SearchRequest) {
				_, err := s.Search(ctx, req)
				Expect(err).To(BeAssignableToTypeOf(errtypes.BadRequest("")))
				indexClient.AssertNotCalled(GinkgoT(), "Search", mock.Anything, mock.Anything)
				gatewayClient.AssertNotCalled(GinkgoT(), "ListStorageSpaces", mock.Anything, mock.Anything)
			},
			Entry("a page size below -1", &searchsvc.SearchRequest{Query: "foo", PageSize: conversions.ToPointer(int32(-2))}),
			// the rules are pinned in the aggregation package
			Entry("an aggregation on an internal field", &searchsvc.SearchRequest{Query: "foo",
				Aggregations: []*searchsvc.AggregationOption{{Field: "Favorites"}}}),
			Entry("a filter on an internal field", &searchsvc.SearchRequest{Query: "foo",
				AggregationFilters: []*searchsvc.AggregationFilter{{Field: "Favorites", Terms: []string{"user-a"}}}}),
		)

		// two personal spaces, the engine answers each by its space id
		var (
			spaceA = &sprovider.StorageSpace{
				Id:        &sprovider.StorageSpaceId{OpaqueId: "storageid$a!a"},
				Root:      &sprovider.ResourceId{StorageId: "storageid", SpaceId: "a", OpaqueId: "a"},
				SpaceType: "personal",
			}
			spaceB = &sprovider.StorageSpace{
				Id:        &sprovider.StorageSpaceId{OpaqueId: "storageid$b!b"},
				Root:      &sprovider.ResourceId{StorageId: "storageid", SpaceId: "b", OpaqueId: "b"},
				SpaceType: "personal",
			}
		)
		listsSpacesAB := func() {
			gatewayClient.On("ListStorageSpaces", mock.Anything, mock.Anything).Return(&sprovider.ListStorageSpacesResponse{
				Status:        status.NewOK(ctx),
				StorageSpaces: []*sprovider.StorageSpace{spaceA, spaceB},
			}, nil)
		}
		searchOfSpace := func(id string) *mock.Call {
			return indexClient.On("Search", mock.Anything, mock.MatchedBy(func(req *search.IndexQuery) bool {
				return req.Ref.GetResourceId().GetSpaceId() == id
			}))
		}

		Context("with two personal spaces returning aggregations", func() {
			BeforeEach(func() {
				listsSpacesAB()
				searchOfSpace("a").Return(&search.IndexResult{
					TotalMatches: 2,
					Aggregations: []*searchsvc.AggregationResult{{Field: "audio.artist", Buckets: []*searchsvc.Bucket{{Key: "Saxon", Count: 2}, {Key: "Motörhead", Count: 1}}}},
				}, nil)
				searchOfSpace("b").Return(&search.IndexResult{
					TotalMatches: 3,
					Aggregations: []*searchsvc.AggregationResult{{Field: "audio.artist", Buckets: []*searchsvc.Bucket{{Key: "Saxon", Count: 3}, {Key: "Led Zeppelin", Count: 1}}}},
				}, nil)
			})

			It("merges bucket counts across spaces", func() {
				res, err := s.Search(ctx, &searchsvc.SearchRequest{
					Query: "mediatype:audio",
					Aggregations: []*searchsvc.AggregationOption{
						{Field: "audio.artist", Size: 10},
					},
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(res.Aggregations).To(BeComparableTo([]*searchsvc.AggregationResult{{Field: "audio.artist", Buckets: []*searchsvc.Bucket{
					{Key: "Saxon", Count: 5}, {Key: "Led Zeppelin", Count: 1}, {Key: "Motörhead", Count: 1},
				}}}, protocmp.Transform()))
			})
		})

		Context("with two personal spaces whose buckets exceed the limit together", func() {
			artists := func(space string) []*searchsvc.Bucket {
				buckets := make([]*searchsvc.Bucket, 40000)
				for i := range buckets {
					buckets[i] = &searchsvc.Bucket{Key: fmt.Sprintf("%s-%d", space, i), Count: 1}
				}
				return buckets
			}

			It("refuses the merged result as a bad request", func() {
				listsSpacesAB()
				for _, space := range []string{"a", "b"} {
					searchOfSpace(space).Return(&search.IndexResult{
						Aggregations: []*searchsvc.AggregationResult{{Field: "audio.artist", Buckets: artists(space)}},
					}, nil)
				}
				_, err := s.Search(ctx, &searchsvc.SearchRequest{
					Query:        "mediatype:audio",
					Aggregations: []*searchsvc.AggregationOption{{Field: "audio.artist"}},
				})
				Expect(err).To(BeAssignableToTypeOf(errtypes.BadRequest("")))
				Expect(err).To(MatchError(ContainSubstring("65535 buckets")))
			})
		})

		Context("with two personal spaces returning photos", func() {
			photoMatch := func(space, name string, taken int64, score float32) *searchmsg.Match {
				return &searchmsg.Match{Score: score, Entity: &searchmsg.Entity{
					Id:    &searchmsg.ResourceID{StorageId: "storageid", SpaceId: space, OpaqueId: name},
					Ref:   &searchmsg.Reference{ResourceId: &searchmsg.ResourceID{StorageId: "storageid", SpaceId: space, OpaqueId: space}, Path: "./" + name},
					Name:  name,
					Photo: &searchmsg.Photo{TakenDateTime: &timestamppb.Timestamp{Seconds: taken}},
				}}
			}
			names := func(req *searchsvc.SearchRequest) []string {
				res, err := s.Search(ctx, req)
				Expect(err).ToNot(HaveOccurred())
				out := []string{}
				for _, m := range res.Matches {
					out = append(out, m.GetEntity().GetName())
				}
				return out
			}

			BeforeEach(func() {
				listsSpacesAB()
				searchOfSpace("a").Return(&search.IndexResult{TotalMatches: 2, Matches: []*searchmsg.Match{
					photoMatch("a", "a-old.jpg", 100, 0.9), photoMatch("a", "a-new.jpg", 300, 0.1),
				}}, nil)
				searchOfSpace("b").Return(&search.IndexResult{TotalMatches: 2, Matches: []*searchmsg.Match{
					photoMatch("b", "b-newest.jpg", 400, 0.5), photoMatch("b", "b-mid.jpg", 200, 0.4),
				}}, nil)
			})

			It("forwards order_by to the engine and merges matches across spaces in that order", func() {
				byTaken := []*searchsvc.SortProperty{{Name: "photo.takenDateTime", IsDescending: true}}
				Expect(names(&searchsvc.SearchRequest{Query: "mediatype:image", OrderBy: byTaken})).To(Equal([]string{"b-newest.jpg", "a-new.jpg", "b-mid.jpg", "a-old.jpg"}))
				indexClient.AssertCalled(GinkgoT(), "Search", mock.Anything, mock.MatchedBy(func(req *search.IndexQuery) bool {
					return len(req.OrderBy) == 1 && req.OrderBy[0].GetName() == "photo.takenDateTime" && req.OrderBy[0].GetIsDescending()
				}))
			})

			It("merges matches by score when no order_by is given", func() {
				Expect(names(&searchsvc.SearchRequest{Query: "mediatype:image"})).To(Equal([]string{"a-old.jpg", "b-newest.jpg", "b-mid.jpg", "a-new.jpg"}))
			})
		})

		Context("with two personal spaces returning matches of the same score", func() {
			match := func(space, name string) *searchmsg.Match {
				return &searchmsg.Match{Score: 1, Entity: &searchmsg.Entity{
					Id:   &searchmsg.ResourceID{StorageId: "storageid", SpaceId: space, OpaqueId: name},
					Ref:  &searchmsg.Reference{ResourceId: &searchmsg.ResourceID{StorageId: "storageid", SpaceId: space, OpaqueId: space}, Path: "./" + name},
					Name: name,
				}}
			}

			// answers of the spaces arrive in the order of their delays
			searchWith := func(delayA, delayB time.Duration) {
				listsSpacesAB()
				searchOfSpace("a").After(delayA).Return(func(context.Context, *search.IndexQuery) (*search.IndexResult, error) {
					return &search.IndexResult{TotalMatches: 2, Matches: []*searchmsg.Match{match("a", "a1"), match("a", "a2")}}, nil
				})
				searchOfSpace("b").After(delayB).Return(func(context.Context, *search.IndexQuery) (*search.IndexResult, error) {
					return &search.IndexResult{TotalMatches: 2, Matches: []*searchmsg.Match{match("b", "b1"), match("b", "b2")}}, nil
				})
			}

			page := func(from int32) []string {
				res, err := s.Search(ctx, &searchsvc.SearchRequest{Query: "foo", From: from, PageSize: conversions.ToPointer(int32(2))})
				Expect(err).ToNot(HaveOccurred())
				names := []string{}
				for _, m := range res.Matches {
					names = append(names, m.GetEntity().GetName())
				}
				return names
			}

			DescribeTable("cuts pages that neither overlap nor skip, whichever space answers first",
				func(delayA, delayB time.Duration) {
					searchWith(delayA, delayB)
					Expect(page(0)).To(Equal([]string{"a1", "a2"}))
					Expect(page(2)).To(Equal([]string{"b1", "b2"}))
				},
				Entry("space a answers first", time.Duration(0), 20*time.Millisecond),
				Entry("space b answers first", 20*time.Millisecond, time.Duration(0)),
			)
		})

		Context("with a personal space with a filter", func() {
			BeforeEach(func() {
				gatewayClient.On("ListStorageSpaces", mock.Anything, mock.Anything).Return(&sprovider.ListStorageSpacesResponse{
					Status:        status.NewOK(ctx),
					StorageSpaces: []*sprovider.StorageSpace{personalSpace},
				}, nil)
				gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(&sprovider.StatResponse{
					Status: status.NewOK(context.Background()),
					Info: &sprovider.ResourceInfo{
						Id: &sprovider.ResourceId{StorageId: "storageid", SpaceId: "personalspace", OpaqueId: "scopefolder"},
						Space: &sprovider.StorageSpace{Root: &sprovider.ResourceId{
							StorageId: "storageid",
							SpaceId:   "personalspace",
							OpaqueId:  "personalspace",
						}},
					},
				}, nil)
				gatewayClient.On("GetPath", mock.Anything, mock.Anything).Return(&sprovider.GetPathResponse{
					Status: status.NewOK(ctx),
					Path:   "/path",
				}, nil)
				indexClient.On("Search", mock.Anything, mock.Anything).Return(&search.IndexResult{
					TotalMatches: 2,
					Matches: []*searchmsg.Match{
						{
							Score: 2,
							Entity: &searchmsg.Entity{
								Ref: &searchmsg.Reference{
									ResourceId: &searchmsg.ResourceID{
										StorageId: personalSpace.Root.StorageId,
										SpaceId:   personalSpace.Root.SpaceId,
										OpaqueId:  personalSpace.Root.OpaqueId,
									},
									Path: "./path/to/path",
								},
								Id: &searchmsg.ResourceID{
									StorageId: personalSpace.Root.StorageId,
									OpaqueId:  "namesake-id",
								},
								Name: "path",
							},
						},
						{
							Score: 1,
							Entity: &searchmsg.Entity{
								Ref: &searchmsg.Reference{
									ResourceId: &searchmsg.ResourceID{
										StorageId: personalSpace.Root.StorageId,
										SpaceId:   personalSpace.Root.SpaceId,
										OpaqueId:  personalSpace.Root.OpaqueId,
									},
									Path: "./path/to/Foo.pdf",
								},
								Id: &searchmsg.ResourceID{
									StorageId: personalSpace.Root.StorageId,
									OpaqueId:  "foo-id",
								},
								Name: "Foo.pdf",
							},
						},
					},
				}, nil)
			})

			It("searches the personal user space", func() {
				res, err := s.Search(ctx, &searchsvc.SearchRequest{
					Query: "foo scope:storageid$personalspace!personalspace/path",
					Ref: &searchmsg.Reference{
						ResourceId: &searchmsg.ResourceID{
							StorageId: "storageid",
							SpaceId:   "personalspace",
							OpaqueId:  "personalspace",
						},
					},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(res).ToNot(BeNil())
				Expect(res.TotalMatches).To(Equal(int32(2)))
				Expect(len(res.Matches)).To(Equal(2))
				Expect(res.Matches[0].Entity.Name).To(Equal("path"), "a match named like the scope folder stays")
				match := res.Matches[1]
				Expect(match.Entity.Id.OpaqueId).To(Equal("foo-id"))
				Expect(match.Entity.Name).To(Equal("Foo.pdf"))
				Expect(match.Entity.Ref.ResourceId.OpaqueId).To(Equal(personalSpace.Root.OpaqueId))
				Expect(match.Entity.Ref.Path).To(Equal("./path/to/Foo.pdf"))

				indexClient.AssertCalled(GinkgoT(), "Search", mock.Anything, mock.MatchedBy(func(req *search.IndexQuery) bool {
					return render(req.Query.Nodes) == render(parse(`(foo) AND NOT id:"storageid$personalspace!scopefolder"`).Nodes)
				}))
			})
		})

		Context("with a scope inside a received share", func() {
			var (
				grantSpace = &sprovider.StorageSpace{
					SpaceType: "grant",
					Owner:     otherUser,
					Id:        &sprovider.StorageSpaceId{OpaqueId: "storageproviderid$spaceid!sharedfolder"},
					Root:      &sprovider.ResourceId{StorageId: "storageproviderid", SpaceId: "spaceid", OpaqueId: "sharedfolder"},
					RootInfo: &sprovider.ResourceInfo{
						Id: &sprovider.ResourceId{StorageId: "storageproviderid", SpaceId: "spaceid", OpaqueId: "sharedfolder"},
					},
				}
				mountpointSpace = &sprovider.StorageSpace{
					SpaceType: "mountpoint",
					Owner:     otherUser,
					Id:        &sprovider.StorageSpaceId{OpaqueId: "sharejail$sharejail!shareid"},
					Root:      &sprovider.ResourceId{StorageId: "sharejail", SpaceId: "sharejail", OpaqueId: "shareid"},
					Opaque: &typesv1beta1.Opaque{
						Map: map[string]*typesv1beta1.OpaqueEntry{
							"grantStorageID": {Decoder: "plain", Value: []byte("storageproviderid")},
							"grantSpaceID":   {Decoder: "plain", Value: []byte("spaceid")},
							"grantOpaqueID":  {Decoder: "plain", Value: []byte("sharedfolder")},
						},
					},
				}
				byUser = func(c context.Context) bool {
					_, ok := revactx.ContextGetUser(c)
					return ok
				}
				byService = func(c context.Context) bool { return !byUser(c) }
				pathOf    = func(id string) any {
					return mock.MatchedBy(func(req *sprovider.GetPathRequest) bool { return req.GetResourceId().GetOpaqueId() == id })
				}
			)

			BeforeEach(func() {
				gatewayClient.On("ListStorageSpaces", mock.Anything, mock.Anything).Return(&sprovider.ListStorageSpacesResponse{
					Status:        status.NewOK(ctx),
					StorageSpaces: []*sprovider.StorageSpace{personalSpace, grantSpace, mountpointSpace},
				}, nil)
				gatewayClient.On("GetPath", mock.MatchedBy(byUser), pathOf("sub")).Return(&sprovider.GetPathResponse{
					Status: status.NewOK(ctx),
					Path:   "/sharedfolder/sub",
				}, nil)
				gatewayClient.On("GetPath", mock.MatchedBy(byService), pathOf("sub")).Return(&sprovider.GetPathResponse{
					Status: status.NewOK(ctx),
					Path:   "/owner/folders/sharedfolder/sub",
				}, nil)
				gatewayClient.On("GetPath", mock.MatchedBy(byService), pathOf("sharedfolder")).Return(&sprovider.GetPathResponse{
					Status: status.NewOK(ctx),
					Path:   "/owner/folders/sharedfolder",
				}, nil)
				indexClient.On("Search", mock.Anything, mock.Anything).Return(&search.IndexResult{
					TotalMatches: 1,
					Matches: []*searchmsg.Match{{
						Entity: &searchmsg.Entity{
							Ref: &searchmsg.Reference{
								ResourceId: &searchmsg.ResourceID{StorageId: "storageproviderid", SpaceId: "spaceid", OpaqueId: "spaceid"},
								Path:       "./owner/folders/sharedfolder/sub/Song.mp3",
							},
							Id:   &searchmsg.ResourceID{StorageId: "storageproviderid", SpaceId: "spaceid", OpaqueId: "song"},
							Name: "Song.mp3",
						},
					}},
				}, nil)
			})

			DescribeTable("searches below the whole path of the scope",
				func(scope, folder, below string) {
					asked := scope[strings.Index(scope, "!")+1:]
					gatewayClient.On("Stat", mock.MatchedBy(byUser), mock.MatchedBy(func(req *sprovider.StatRequest) bool {
						return req.GetRef().GetResourceId().GetOpaqueId() == asked
					})).Return(&sprovider.StatResponse{
						Status: status.NewOK(ctx),
						Info:   &sprovider.ResourceInfo{Id: &sprovider.ResourceId{StorageId: "storageproviderid", SpaceId: "spaceid", OpaqueId: folder}},
					}, nil)

					res, err := s.Search(ctx, &searchsvc.SearchRequest{Query: "foo scope:" + scope})

					Expect(err).ToNot(HaveOccurred())
					Expect(res.Matches).To(HaveLen(1))
					Expect(res.Matches[0].Entity.Ref.ResourceId.OpaqueId).To(Equal("shareid"))
					Expect(res.Matches[0].Entity.Ref.Path).To(Equal("./sub/Song.mp3"), "nothing above the shared folder")
					indexClient.AssertNumberOfCalls(GinkgoT(), "Search", 1)
					indexClient.AssertCalled(GinkgoT(), "Search", mock.Anything, mock.MatchedBy(func(req *search.IndexQuery) bool {
						return req.Ref.Path == below
					}))
				},
				Entry("a folder in the share", "storageproviderid$spaceid!sub", "sub", "/owner/folders/sharedfolder/sub"),
				Entry("the share by the id of its mountpoint", "sharejail$sharejail!shareid", "sharedfolder", "/owner/folders/sharedfolder"),
			)

			It("fails without searching when the Stat of the folder fails", func() {
				gatewayClient.On("Stat", mock.MatchedBy(byUser), mock.Anything).Return(&sprovider.StatResponse{
					Status: status.NewInternal(ctx, "storage down"),
				}, nil)

				_, err := s.Search(ctx, &searchsvc.SearchRequest{Query: "foo scope:storageproviderid$spaceid!sub"})

				Expect(err).To(HaveOccurred())
				indexClient.AssertNotCalled(GinkgoT(), "Search", mock.Anything, mock.Anything)
			})

			DescribeTable("fails without searching when the path lookup returns",
				func(getPath func(*mock.Call)) {
					gatewayClient.On("Stat", mock.MatchedBy(byUser), mock.Anything).Return(&sprovider.StatResponse{
						Status: status.NewOK(ctx),
						Info:   &sprovider.ResourceInfo{Id: &sprovider.ResourceId{StorageId: "storageproviderid", SpaceId: "spaceid", OpaqueId: "other"}},
					}, nil)
					getPath(gatewayClient.On("GetPath", mock.MatchedBy(byService), pathOf("other")))

					_, err := s.Search(ctx, &searchsvc.SearchRequest{Query: "foo scope:storageproviderid$spaceid!other"})

					Expect(err).To(HaveOccurred())
					indexClient.AssertNotCalled(GinkgoT(), "Search", mock.Anything, mock.Anything)
				},
				Entry("an error", func(c *mock.Call) { c.Return(nil, errors.New("gateway down")) }),
				Entry("a failed status", func(c *mock.Call) {
					c.Return(&sprovider.GetPathResponse{Status: status.NewInternal(ctx, "storage down")}, nil)
				}),
			)

			It("keeps the whole path out of the request", func() {
				gatewayClient.On("Stat", mock.MatchedBy(byUser), mock.Anything).Return(&sprovider.StatResponse{
					Status: status.NewOK(ctx),
					Info:   &sprovider.ResourceInfo{Id: &sprovider.ResourceId{StorageId: "storageproviderid", SpaceId: "spaceid", OpaqueId: "sub"}},
				}, nil)
				req := &searchsvc.SearchRequest{Query: "foo scope:storageproviderid$spaceid!sub"}

				_, err := s.Search(ctx, req)

				Expect(err).ToNot(HaveOccurred())
				Expect(req.GetRef().GetPath()).To(BeEmpty())
			})

			DescribeTable("finds nothing and does not look up the path when the Stat of the user answers",
				func(stat func() *rpcv1beta1.Status) {
					gatewayClient.On("Stat", mock.MatchedBy(byUser), mock.Anything).Return(&sprovider.StatResponse{Status: stat()}, nil)

					res, err := s.Search(ctx, &searchsvc.SearchRequest{
						Query:        "foo scope:storageproviderid$spaceid!sub",
						Aggregations: []*searchsvc.AggregationOption{{Field: "audio.artist", Size: 10}},
					})

					Expect(err).ToNot(HaveOccurred())
					Expect(res.Matches).To(BeEmpty())
					Expect(res.Aggregations).To(HaveLen(1), "the requested aggregations, empty")
					gatewayClient.AssertNotCalled(GinkgoT(), "GetPath", mock.Anything, mock.Anything)
					indexClient.AssertNotCalled(GinkgoT(), "Search", mock.Anything, mock.Anything)
				},
				Entry("not found", func() *rpcv1beta1.Status { return status.NewNotFound(ctx, "not found") }),
				Entry("permission denied", func() *rpcv1beta1.Status {
					return status.NewPermissionDenied(ctx, errors.New("denied"), "denied")
				}),
			)
		})

		Context("with several shares from one space", func() {
			type position int
			const (
				atTopLevel position = iota
				inBrackets
				nextToOR
			)
			type given struct {
				shares []string
				hidden []string
				member bool
				drive  string
				where  position
				scope  string
			}
			var (
				jail  = "a0ca6a90-a365-4782-871e-d44447bbc668"
				files = map[string]string{
					"song1": "./Music/A/sub/Song1.mp3",
					"song2": "./Music/A/B/Song2.mp3",
					"song3": "./Music/C/Song3.mp3",
					"song4": "./Music/AB/Song4.mp3",
					"song5": "./Private/Song5.mp3",
					"song6": "./A/sub/Song6.mp3",
				}
				folders = map[string]string{
					"a":   "/Music/A",
					"sub": "/Music/A/sub",
					"b":   "/Music/A/B",
					"c":   "/Music/C",
					"ab":  "/Music/AB",
				}
				projectSpace = &sprovider.StorageSpace{
					SpaceType: "project",
					Id:        &sprovider.StorageSpaceId{OpaqueId: "storageproviderid$spaceid!spaceid"},
					Root:      &sprovider.ResourceId{StorageId: "storageproviderid", SpaceId: "spaceid", OpaqueId: "spaceid"},
				}
				// "a-group" is a second share of the folder "a"
				folderOf         = func(share string) string { return strings.TrimSuffix(share, "-group") }
				pathForRecipient = func(shares []string, p string) string {
					out := p
					for _, s := range shares {
						root := folders[folderOf(s)]
						if p != root && !strings.HasPrefix(p, root+"/") {
							continue
						}
						if rel := path.Join("/", path.Base(root), strings.TrimPrefix(p, root)); out == p || len(rel) > len(out) {
							out = rel
						}
					}
					return out
				}
				mountpoint = func(share string) string { return jail + "$" + jail + "!share-" + share }
				share      = func(name string) []*sprovider.StorageSpace {
					folder := folderOf(name)
					return []*sprovider.StorageSpace{
						{
							SpaceType: "grant",
							Owner:     otherUser,
							Id:        &sprovider.StorageSpaceId{OpaqueId: "storageproviderid$spaceid!" + folder},
							Root:      &sprovider.ResourceId{StorageId: "storageproviderid", SpaceId: "spaceid", OpaqueId: folder},
						},
						{
							SpaceType: "mountpoint",
							Owner:     otherUser,
							Id:        &sprovider.StorageSpaceId{OpaqueId: mountpoint(name)},
							Root:      &sprovider.ResourceId{StorageId: jail, SpaceId: jail, OpaqueId: "share-" + name},
							Opaque: &typesv1beta1.Opaque{
								Map: map[string]*typesv1beta1.OpaqueEntry{
									"grantStorageID": {Decoder: "plain", Value: []byte("storageproviderid")},
									"grantSpaceID":   {Decoder: "plain", Value: []byte("spaceid")},
									"grantOpaqueID":  {Decoder: "plain", Value: []byte(folder)},
								},
							},
						},
					}
				}
				// the index of the owner's space, it answers with the files below the requested path
				index = func(_ context.Context, q *search.IndexQuery) (*search.IndexResult, error) {
					res := &search.IndexResult{}
					if q.Ref.GetResourceId().GetSpaceId() != "spaceid" {
						return res, nil
					}
					if drive := driveOf(q.Query.Nodes); drive != "" && drive != "storageproviderid$spaceid!spaceid" {
						return res, nil
					}
					below := "." + path.Join("/", q.Ref.GetPath())
					for id, p := range files {
						if below != "./" && !strings.HasPrefix(p, below+"/") {
							continue
						}
						res.Matches = append(res.Matches, &searchmsg.Match{Entity: &searchmsg.Entity{
							Id:   &searchmsg.ResourceID{StorageId: "storageproviderid", SpaceId: "spaceid", OpaqueId: id},
							Name: path.Base(p),
							Ref: &searchmsg.Reference{
								ResourceId: &searchmsg.ResourceID{StorageId: "storageproviderid", SpaceId: "spaceid", OpaqueId: "spaceid"},
								Path:       p,
							},
						}})
					}
					res.TotalMatches = int32(len(res.Matches))
					return res, nil
				}
			)

			run := func(g given, query string) *searchsvc.SearchResponse {
				GinkgoHelper()
				spaces := []*sprovider.StorageSpace{personalSpace}
				if g.member {
					spaces = append(spaces, projectSpace)
				}
				for _, name := range g.shares {
					spaces = append(spaces, share(name)...)
				}
				gatewayClient.On("ListStorageSpaces", mock.Anything, mock.Anything).Return(&sprovider.ListStorageSpacesResponse{
					Status:        status.NewOK(ctx),
					StorageSpaces: spaces,
				}, nil)
				gatewayClient.On("GetReceivedShare", mock.Anything, mock.Anything).Unset()
				gatewayClient.On("GetReceivedShare", mock.Anything, mock.Anything).Return(
					func(_ context.Context, in *collaborationv1beta1.GetReceivedShareRequest, _ ...grpc.CallOption) (*collaborationv1beta1.GetReceivedShareResponse, error) {
						name := strings.TrimPrefix(in.GetRef().GetId().GetOpaqueId(), "share-")
						return &collaborationv1beta1.GetReceivedShareResponse{
							Status: status.NewOK(ctx),
							Share:  &collaborationv1beta1.ReceivedShare{Hidden: slices.Contains(g.hidden, name)},
						}, nil
					})
				gatewayClient.On("GetPath", mock.Anything, mock.Anything).Return(
					func(c context.Context, in *sprovider.GetPathRequest, _ ...grpc.CallOption) (*sprovider.GetPathResponse, error) {
						p := folders[in.GetResourceId().GetOpaqueId()]
						if _, asUser := revactx.ContextGetUser(c); asUser && !g.member {
							p = pathForRecipient(g.shares, p)
						}
						return &sprovider.GetPathResponse{Status: status.NewOK(ctx), Path: p}, nil
					})
				if g.scope != "" {
					gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(&sprovider.StatResponse{
						Status: status.NewOK(ctx),
						Info: &sprovider.ResourceInfo{
							Id:    &sprovider.ResourceId{StorageId: "storageproviderid", SpaceId: "spaceid", OpaqueId: g.scope},
							Space: projectSpace,
						},
					}, nil)
					query += " scope:storageproviderid$spaceid!" + g.scope
				}
				indexClient.On("Search", mock.Anything, mock.Anything).Return(index)

				res, err := s.Search(ctx, &searchsvc.SearchRequest{Query: query})

				Expect(err).ToNot(HaveOccurred())
				return res
			}

			queryOf := func(g given) string {
				switch {
				case g.drive == "":
					return "foo"
				case g.where == nextToOR:
					return `foo AND (bar OR driveId:"` + mountpoint(g.drive) + `")`
				case g.where == inBrackets:
					return `foo AND (driveId:"` + mountpoint(g.drive) + `")`
				default:
					return `foo AND driveId:"` + mountpoint(g.drive) + `"`
				}
			}

			expectFound := func(g given, want ...string) {
				GinkgoHelper()
				res := run(g, queryOf(g))

				found := []string{}
				for _, m := range res.GetMatches() {
					ref := m.GetEntity().GetRef()
					found = append(found, ref.GetResourceId().GetOpaqueId()+" "+ref.GetPath())
					if ref.GetResourceId().GetOpaqueId() != "spaceid" {
						Expect(ref.GetPath()).ToNot(ContainSubstring("Music"), "nothing above the shared folder")
					}
				}
				Expect(found).To(ConsistOf(want))
				Expect(res.GetTotalMatches()).To(Equal(int32(len(want))))
			}

			DescribeTable("finds a file in the one space it searches",
				func(g given, want ...string) {
					expectFound(g, want...)
					indexClient.AssertNumberOfCalls(GinkgoT(), "Search", 1)
				},
				Entry("in the shared folder, not in a folder of the owner with the path the recipient sees",
					given{shares: []string{"a"}, scope: "sub"},
					"share-a ./sub/Song1.mp3"),
				Entry("through the share around the scope, not through the one next to it",
					given{shares: []string{"a", "c"}, scope: "sub"},
					"share-a ./sub/Song1.mp3"),
				Entry("through the deepest of two nested shares",
					given{shares: []string{"a", "b"}, scope: "b"},
					"share-b ./Song2.mp3"),
				Entry("through the outer share, not through one inside the scope",
					given{shares: []string{"a", "b"}, scope: "a"},
					"share-a ./sub/Song1.mp3", "share-a ./B/Song2.mp3"),
				Entry("through the outer share when the deepest one is hidden",
					given{shares: []string{"a", "b"}, hidden: []string{"b"}, scope: "b"},
					"share-a ./B/Song2.mp3"),
				Entry("in the space for a member, not through a share from it",
					given{member: true, shares: []string{"a"}, scope: "sub"},
					"spaceid ./Music/A/sub/Song1.mp3"),
				Entry("through the share a driveId names, not through any other",
					given{shares: []string{"a", "b", "c"}, drive: "a"},
					"share-a ./sub/Song1.mp3", "share-a ./B/Song2.mp3"),
				Entry("through the named share inside another one",
					given{shares: []string{"a", "b"}, drive: "b"},
					"share-b ./Song2.mp3"),
				Entry("through the named share, not through the deepest one around the scope",
					given{shares: []string{"a", "b"}, drive: "a", scope: "b"},
					"share-a ./B/Song2.mp3"),
				Entry("through the named share for a member of its space",
					given{member: true, shares: []string{"a"}, drive: "a"},
					"share-a ./sub/Song1.mp3", "share-a ./B/Song2.mp3"),
				Entry("through the named share of a folder shared twice",
					given{shares: []string{"a", "a-group"}, drive: "a"},
					"share-a ./sub/Song1.mp3", "share-a ./B/Song2.mp3"),
				Entry("through the other share of a folder shared twice",
					given{shares: []string{"a", "a-group"}, drive: "a-group"},
					"share-a-group ./sub/Song1.mp3", "share-a-group ./B/Song2.mp3"),
				Entry("through the share a driveId in brackets names, not through any other",
					given{shares: []string{"a", "b", "c"}, drive: "a", where: inBrackets},
					"share-a ./sub/Song1.mp3", "share-a ./B/Song2.mp3"),
				Entry("through the share brackets name, not through the deepest one around the scope",
					given{shares: []string{"a", "b"}, drive: "a", where: inBrackets, scope: "b"},
					"share-a ./B/Song2.mp3"),
				Entry("through the share brackets name of a folder shared twice",
					given{shares: []string{"a", "a-group"}, drive: "a", where: inBrackets},
					"share-a ./sub/Song1.mp3", "share-a ./B/Song2.mp3"),
				Entry("through the share around the scope when a driveId next to an OR names it",
					given{shares: []string{"a", "c"}, drive: "a", where: nextToOR, scope: "sub"},
					"share-a ./sub/Song1.mp3"),
			)

			DescribeTable("searches no space",
				func(g given) {
					expectFound(g)
					indexClient.AssertNumberOfCalls(GinkgoT(), "Search", 0)
				},
				Entry("nowhere when the only share around the scope is hidden",
					given{shares: []string{"a"}, hidden: []string{"a"}, scope: "sub"}),
				Entry("nowhere when a share only starts like the folder of the scope",
					given{shares: []string{"a", "ab"}, hidden: []string{"ab"}, scope: "ab"}),
				Entry("nowhere when the named share is hidden and the other one of the folder is not",
					given{shares: []string{"a", "a-group"}, hidden: []string{"a"}, drive: "a"}),
				Entry("nowhere when the scope lies outside the named share",
					given{shares: []string{"a", "c"}, drive: "c", scope: "sub"}),
				Entry("nowhere when the named share is hidden",
					given{shares: []string{"a"}, hidden: []string{"a"}, drive: "a"}),
				Entry("nowhere when the named share is not one of the user's",
					given{shares: []string{"a"}, drive: "x"}),
			)

			DescribeTable("finds a file in every space it reaches the user through",
				func(g given, want ...string) {
					expectFound(g, want...)
				},
				Entry("through every share around it without a scope",
					given{shares: []string{"a", "b", "c"}},
					"share-a ./sub/Song1.mp3", "share-a ./B/Song2.mp3", "share-b ./Song2.mp3", "share-c ./Song3.mp3"),
				Entry("in the space and through a share from it without a scope",
					given{member: true, shares: []string{"a"}},
					"spaceid ./Music/A/sub/Song1.mp3", "spaceid ./Music/A/B/Song2.mp3", "spaceid ./Music/C/Song3.mp3",
					"spaceid ./Music/AB/Song4.mp3", "spaceid ./Private/Song5.mp3", "spaceid ./A/sub/Song6.mp3",
					"share-a ./sub/Song1.mp3", "share-a ./B/Song2.mp3"),
				Entry("through the share a driveId names next to an OR",
					given{shares: []string{"a", "c"}, drive: "a", where: nextToOR},
					"share-a ./sub/Song1.mp3", "share-a ./B/Song2.mp3"),
				Entry("nowhere when a driveId next to an OR names a hidden share",
					given{shares: []string{"a", "c"}, hidden: []string{"a"}, drive: "a", where: nextToOR}),
				Entry("nowhere when a driveId next to an OR names a share that is not one of the user's",
					given{shares: []string{"a"}, drive: "x", where: nextToOR}),
			)

			// the drive the index gets asked for, by the path it is searched below
			drivesAsked := func() map[string]string {
				asked := map[string]string{}
				for _, call := range indexClient.Calls {
					if call.Method == "Search" {
						q := call.Arguments.Get(1).(*search.IndexQuery)
						asked[q.Ref.GetPath()] = driveOf(q.Query.Nodes)
					}
				}
				return asked
			}

			DescribeTable("asks the share for the drive of the owner where the drive of the share does not pin",
				func(query string) {
					run(given{shares: []string{"a", "c"}}, fmt.Sprintf(query, mountpoint("a")))

					Expect(drivesAsked()).To(Equal(map[string]string{
						"":          mountpoint("a"),
						"./Music/A": "storageproviderid$spaceid!spaceid",
						"./Music/C": mountpoint("a"),
					}))
				},
				Entry("joined with OR", `foo OR driveId:"%s"`),
				Entry("negated", `foo AND NOT driveId:"%s"`),
				Entry("inside a group with an OR", `foo AND (bar OR driveId:"%s")`),
			)

			DescribeTable("takes each mountpoint of a folder shared twice where it does not pin",
				func(named string) {
					run(given{shares: []string{"a", "a-group"}}, `foo AND (bar OR driveId:"`+mountpoint(named)+`")`)

					Expect(drivesAsked()).To(HaveKeyWithValue("./Music/A", "storageproviderid$spaceid!spaceid"))
				},
				Entry("the first one", "a"),
				Entry("the second one", "a-group"),
			)
		})

		Context("with received shares", func() {
			var (
				grantSpace      *sprovider.StorageSpace
				mountpointSpace *sprovider.StorageSpace
			)

			BeforeEach(func() {
				grantSpace = &sprovider.StorageSpace{
					SpaceType: "grant",
					Owner:     otherUser,
					Id:        &sprovider.StorageSpaceId{OpaqueId: "storageproviderid$spaceid!otherspacegrant"},
					Root:      &sprovider.ResourceId{StorageId: "storageproviderid", SpaceId: "spaceid", OpaqueId: "otherspacegrant"},
					Name:      "grantspace",
					RootInfo: &sprovider.ResourceInfo{
						Id: &sprovider.ResourceId{
							StorageId: "storageid",
							SpaceId:   "spaceid",
							OpaqueId:  "opaqueid",
						},
					},
				}
				mountpointSpace = &sprovider.StorageSpace{
					SpaceType: "mountpoint",
					Owner:     otherUser,
					Id:        &sprovider.StorageSpaceId{OpaqueId: "storageproviderid$spaceid!otherspacemountpoint"},
					Root:      &sprovider.ResourceId{StorageId: "storageproviderid", SpaceId: "spaceid", OpaqueId: "otherspacemountpoint"},
					Name:      "mountpointspace",
					Opaque: &typesv1beta1.Opaque{
						Map: map[string]*typesv1beta1.OpaqueEntry{
							"grantStorageID": {Decoder: "plain", Value: []byte("storageproviderid")},
							"grantSpaceID":   {Decoder: "plain", Value: []byte("spaceid")},
							"grantOpaqueID":  {Decoder: "plain", Value: []byte("otherspacegrant")},
						},
					},
				}
				gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(&sprovider.StatResponse{
					Status: status.NewOK(context.Background()),
					Info:   ri,
				}, nil)
				gatewayClient.On("GetPath", mock.Anything, mock.Anything).Return(&sprovider.GetPathResponse{
					Status: status.NewOK(ctx),
					Path:   "/grant/path",
				}, nil)
			})

			It("searches the received spaces", func() {
				gatewayClient.On("ListStorageSpaces", mock.Anything, mock.Anything).Return(&sprovider.ListStorageSpacesResponse{
					Status:        status.NewOK(ctx),
					StorageSpaces: []*sprovider.StorageSpace{grantSpace, mountpointSpace},
				}, nil)
				indexClient.On("Search", mock.Anything, mock.Anything).Return(&search.IndexResult{
					TotalMatches: 1,
					Matches: []*searchmsg.Match{
						{
							Entity: &searchmsg.Entity{
								Ref: &searchmsg.Reference{
									ResourceId: &searchmsg.ResourceID{
										StorageId: grantSpace.Root.StorageId,
										SpaceId:   grantSpace.Root.SpaceId,
										OpaqueId:  grantSpace.Root.OpaqueId,
									},
									Path: "./grant/path/to/Shared.pdf",
								},
								Id: &searchmsg.ResourceID{
									StorageId: grantSpace.Root.StorageId,
									OpaqueId:  "grant-shared-id",
								},
								Name: "Shared.pdf",
							},
						},
					},
				}, nil)

				res, err := s.Search(ctx, &searchsvc.SearchRequest{
					Query: "Foo",
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(res).ToNot(BeNil())
				Expect(len(res.Matches)).To(Equal(1))
				match := res.Matches[0]
				Expect(match.Entity.Id.OpaqueId).To(Equal("grant-shared-id"))
				Expect(match.Entity.Name).To(Equal("Shared.pdf"))
				Expect(match.Entity.Ref.ResourceId.OpaqueId).To(Equal(mountpointSpace.Root.OpaqueId))
				Expect(match.Entity.Ref.Path).To(Equal("./to/Shared.pdf"))
				Expect(match.Entity.RemoteItemId).To(Equal(&searchmsg.ResourceID{
					StorageId: grantSpace.RootInfo.Id.StorageId,
					SpaceId:   grantSpace.RootInfo.Id.SpaceId,
					OpaqueId:  grantSpace.RootInfo.Id.OpaqueId,
				}))
			})

			Context("when searching both spaces", func() {
				BeforeEach(func() {
					gatewayClient.On("ListStorageSpaces", mock.Anything, mock.Anything).Return(&sprovider.ListStorageSpacesResponse{
						Status:        status.NewOK(ctx),
						StorageSpaces: []*sprovider.StorageSpace{personalSpace, grantSpace, mountpointSpace},
					}, nil)
					indexClient.On("Search", mock.Anything, mock.MatchedBy(func(req *search.IndexQuery) bool {
						return req.Ref.ResourceId.OpaqueId == grantSpace.Root.SpaceId &&
							req.Ref.ResourceId.SpaceId == grantSpace.Root.SpaceId
					})).Return(&search.IndexResult{
						TotalMatches: 2,
						Matches: []*searchmsg.Match{
							{
								Score: 2,
								Entity: &searchmsg.Entity{
									Ref: &searchmsg.Reference{
										ResourceId: &searchmsg.ResourceID{
											StorageId: grantSpace.Root.StorageId,
											SpaceId:   grantSpace.Root.SpaceId,
											OpaqueId:  grantSpace.Root.OpaqueId,
										},
										Path: "./grant/path/to/Shared.pdf",
									},
									Id: &searchmsg.ResourceID{
										StorageId: grantSpace.Root.StorageId,
										OpaqueId:  "grant-shared-id",
									},
									Name: "Shared.pdf",
								},
							},
							{
								Score: 0.01,
								Entity: &searchmsg.Entity{
									Ref: &searchmsg.Reference{
										ResourceId: &searchmsg.ResourceID{
											StorageId: grantSpace.Root.StorageId,
											SpaceId:   grantSpace.Root.SpaceId,
											OpaqueId:  grantSpace.Root.OpaqueId,
										},
										Path: "./grant/path/to/Irrelevant.pdf",
									},
									Id: &searchmsg.ResourceID{
										StorageId: grantSpace.Root.StorageId,
										OpaqueId:  "grant-irrelevant-id",
									},
									Name: "Irrelevant.pdf",
								},
							},
						},
					}, nil)
					indexClient.On("Search", mock.Anything, mock.MatchedBy(func(req *search.IndexQuery) bool {
						return req.Ref.ResourceId.OpaqueId == personalSpace.Root.OpaqueId &&
							req.Ref.ResourceId.SpaceId == personalSpace.Root.SpaceId
					})).Return(&search.IndexResult{
						TotalMatches: 1,
						Matches: []*searchmsg.Match{
							{
								Score: 1,
								Entity: &searchmsg.Entity{
									Ref: &searchmsg.Reference{
										ResourceId: &searchmsg.ResourceID{
											StorageId: personalSpace.Root.StorageId,
											SpaceId:   personalSpace.Root.SpaceId,
											OpaqueId:  personalSpace.Root.OpaqueId,
										},
										Path: "./path/to/Foo.pdf",
									},
									Id: &searchmsg.ResourceID{
										StorageId: personalSpace.Root.StorageId,
										OpaqueId:  "foo-id",
									},
									Name: "Foo.pdf",
								},
							},
						},
					}, nil)
				})

				It("prunes the fan-out when the query pins a drive", func() {
					res, err := s.Search(ctx, &searchsvc.SearchRequest{
						Query: `driveId:"storageid$personalspace" AND foo`,
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(res).ToNot(BeNil())
					Expect(len(res.Matches)).To(Equal(1))
					Expect(res.Matches[0].Entity.Id.OpaqueId).To(Equal("foo-id"))
					indexClient.AssertNumberOfCalls(GinkgoT(), "Search", 1)
				})

				It("keeps the full fan-out for an OR query", func() {
					res, err := s.Search(ctx, &searchsvc.SearchRequest{
						Query: `driveId:"storageid$personalspace" OR foo`,
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(res).ToNot(BeNil())
					Expect(len(res.Matches)).To(Equal(3))
					indexClient.AssertNumberOfCalls(GinkgoT(), "Search", 2)
				})

				It("considers the search Ref parameter", func() {
					res, err := s.Search(ctx, &searchsvc.SearchRequest{
						Query: "foo",
						Ref: &searchmsg.Reference{
							ResourceId: &searchmsg.ResourceID{
								StorageId: "storageid",
								SpaceId:   "personalspace",
								OpaqueId:  "personalspace",
							},
						},
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(res).ToNot(BeNil())
					Expect(len(res.Matches)).To(Equal(1))
					Expect(res.Matches[0].Entity.Id.OpaqueId).To(Equal("foo-id"))
				})

				It("finds matches in both the personal space AND the grant", func() {
					res, err := s.Search(ctx, &searchsvc.SearchRequest{
						Query: "foo",
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(res).ToNot(BeNil())
					Expect(len(res.Matches)).To(Equal(3))
					ids := []string{res.Matches[0].Entity.Id.OpaqueId, res.Matches[1].Entity.Id.OpaqueId, res.Matches[2].Entity.Id.OpaqueId}
					Expect(ids).To(ConsistOf("foo-id", "grant-shared-id", "grant-irrelevant-id"))
				})

				It("sorts and limits the combined results from all spaces", func() {
					res, err := s.Search(ctx, &searchsvc.SearchRequest{
						Query:    "foo",
						PageSize: conversions.ToPointer(int32(2)),
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(res).ToNot(BeNil())
					Expect(len(res.Matches)).To(Equal(2))
					ids := []string{res.Matches[0].Entity.Id.OpaqueId, res.Matches[1].Entity.Id.OpaqueId}
					Expect(ids).To(Equal([]string{"grant-shared-id", "foo-id"}))
				})

				It("applies the from offset after the cross-space merge", func() {
					res, err := s.Search(ctx, &searchsvc.SearchRequest{
						Query:    "foo",
						PageSize: conversions.ToPointer(int32(2)),
						From:     1,
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(len(res.Matches)).To(Equal(2))
					ids := []string{res.Matches[0].Entity.Id.OpaqueId, res.Matches[1].Entity.Id.OpaqueId}
					Expect(ids).To(Equal([]string{"foo-id", "grant-irrelevant-id"}))

					for _, call := range indexClient.Calls {
						if call.Method != "Search" {
							continue
						}
						req := call.Arguments.Get(1).(*search.IndexQuery)
						Expect(*req.PageSize).To(Equal(int32(3)), "every space must return the full prefix up to from+size")
					}
				})

				It("returns no matches when from points past the merged list", func() {
					res, err := s.Search(ctx, &searchsvc.SearchRequest{
						Query:    "foo",
						PageSize: conversions.ToPointer(int32(2)),
						From:     10,
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(res.Matches).To(BeEmpty())
					Expect(res.TotalMatches).To(Equal(int32(3)))
				})
			})
		})
	})
})

func ptr[T any](v T) *T {
	return &v
}

// driveOf returns the drive a query is restricted to, wherever the restriction sits
func driveOf(nodes []ast.Node) string {
	for _, n := range nodes {
		switch node := n.(type) {
		case *ast.StringNode:
			if strings.EqualFold(node.Key, "driveId") {
				return node.Value
			}
		case *ast.GroupNode:
			if drive := driveOf(node.Nodes); drive != "" {
				return drive
			}
		}
	}
	return ""
}

// probingExtractor makes the extractor mock one that hands files to tika
type probingExtractor struct {
	*contentMocks.Extractor
	probe  func() error
	remote func(info *sprovider.ResourceInfo) bool
}

func (p probingExtractor) Probe(context.Context) error {
	return p.probe()
}

func (p probingExtractor) Remote(info *sprovider.ResourceInfo) bool {
	return p.remote(info)
}

func remoteFiles(info *sprovider.ResourceInfo) bool {
	return info.GetType() == sprovider.ResourceType_RESOURCE_TYPE_FILE
}
