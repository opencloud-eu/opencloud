package svc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc"

	libregraph "github.com/opencloud-eu/libre-graph-api-go"
	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/pkg/shared"
	searchsvc "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/services/search/v0"
	searchmocks "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/services/search/v0/mocks"
	"github.com/opencloud-eu/opencloud/services/graph/mocks"
	"github.com/opencloud-eu/opencloud/services/graph/pkg/config"
	"github.com/opencloud-eu/opencloud/services/graph/pkg/config/defaults"
	identitymocks "github.com/opencloud-eu/opencloud/services/graph/pkg/identity/mocks"
	"github.com/opencloud-eu/opencloud/services/graph/pkg/metrics"
	service "github.com/opencloud-eu/opencloud/services/graph/pkg/service/v0"
)

var _ = Describe("GetTags", func() {
	var (
		svc           service.Service
		searchService *searchmocks.SearchProviderService
		tape          *httptest.ResponseRecorder
	)

	// tagBuckets answers like the search does: one bucket per tag
	tagBuckets := func(tags ...string) *searchsvc.SearchResponse {
		buckets := make([]*searchsvc.Bucket, 0, len(tags))
		for _, tag := range tags {
			buckets = append(buckets, &searchsvc.Bucket{Key: tag, Count: 1})
		}
		return &searchsvc.SearchResponse{Aggregations: []*searchsvc.AggregationResult{{Field: "Tags", Buckets: buckets}}}
	}

	getTags := func() []string {
		svc.GetTags(tape, httptest.NewRequest(http.MethodGet, "/graph/v1.0/extensions/org.libregraph/tags", nil))
		Expect(tape.Code).To(Equal(http.StatusOK))

		var collection libregraph.CollectionOfTags
		Expect(json.Unmarshal(tape.Body.Bytes(), &collection)).To(Succeed())
		return collection.GetValue()
	}

	BeforeEach(func() {
		logger := log.NewLogger()
		metrics, _ := metrics.New(prometheus.NewRegistry(), &logger, func([]string) (string, string) { return "", "" })
		searchService = searchmocks.NewSearchProviderService(GinkgoT())
		tape = httptest.NewRecorder()

		cfg := defaults.FullDefaultConfig()
		cfg.Identity.LDAP.CACert = "" // skip the startup checks, we don't use LDAP at all in this tests
		cfg.TokenManager.JWTSecret = "loremipsum"
		cfg.Commons = &shared.Commons{}
		cfg.GRPCClientTLS = &shared.GRPCClientTLS{}

		var err error
		svc, err = service.NewService(
			service.Config(cfg),
			service.Metrics(metrics),
			service.WithIdentityBackend(&identitymocks.Backend{}),
			service.WithSearchService(searchService),
		)
		Expect(err).ToNot(HaveOccurred())
	})

	It("asks the search for the first tags in byte order, without matches", func() {
		searchService.EXPECT().Search(mock.Anything, mock.MatchedBy(func(req *searchsvc.SearchRequest) bool {
			aggs := req.GetAggregations()
			return req.GetQuery() == "Tags:*" && req.PageSize != nil && req.GetPageSize() == 0 &&
				len(aggs) == 1 && aggs[0].GetField() == "Tags" &&
				aggs[0].GetSize() == int32(service.MaxListedTagsForTest) &&
				aggs[0].GetBucketDefinition().GetSortBy() == searchsvc.BucketSortBy_BUCKET_SORT_BY_KEY_AS_STRING &&
				!aggs[0].GetBucketDefinition().GetIsDescending()
		})).Return(&searchsvc.SearchResponse{}, nil)

		Expect(getTags()).To(BeEmpty())
	})

	It("renders an empty list when no tags are in use", func() {
		searchService.EXPECT().Search(mock.Anything, mock.Anything).Return(tagBuckets(), nil)

		svc.GetTags(tape, httptest.NewRequest(http.MethodGet, "/graph/v1.0/extensions/org.libregraph/tags", nil))
		Expect(tape.Code).To(Equal(http.StatusOK))
		Expect(tape.Body.String()).To(MatchJSON(`{"value": []}`))
	})

	It("lists the tags as the search orders them", func() {
		searchService.EXPECT().Search(mock.Anything, mock.Anything).Return(tagBuckets("Apple", "Banana", "apple", "cherry"), nil)

		Expect(getTags()).To(Equal([]string{"Apple", "Banana", "apple", "cherry"}))
	})

	It("fails when the search fails", func() {
		searchService.EXPECT().Search(mock.Anything, mock.Anything).Return(nil, errors.New("search is down"))

		svc.GetTags(tape, httptest.NewRequest(http.MethodGet, "/graph/v1.0/extensions/org.libregraph/tags", nil))
		Expect(tape.Code).To(Equal(http.StatusInternalServerError))
	})
})

var _ = Describe("Tags", func() {
	var (
		svc             service.Service
		ctx             context.Context
		cfg             *config.Config
		gatewayClient   *cs3mocks.GatewayAPIClient
		gatewaySelector pool.Selectable[gateway.GatewayAPIClient]
		eventsPublisher *mocks.Publisher
		rr              *httptest.ResponseRecorder
		published       []events.TagsAdded

		currentUser = &userpb.User{Id: &userpb.UserId{OpaqueId: "user"}}
		resourceID  = "storage$space!node"
	)

	BeforeEach(func() {
		published = nil
		eventsPublisher = &mocks.Publisher{}
		eventsPublisher.On("Publish", mock.Anything, mock.Anything, mock.Anything).
			Run(func(args mock.Arguments) {
				if ev, ok := args.Get(1).(events.TagsAdded); ok {
					published = append(published, ev)
				}
			}).Return(nil)

		pool.RemoveSelector("GatewaySelector" + "eu.opencloud.api.gateway")
		gatewayClient = &cs3mocks.GatewayAPIClient{}
		gatewaySelector = pool.GetSelector[gateway.GatewayAPIClient](
			"GatewaySelector",
			"eu.opencloud.api.gateway",
			func(cc grpc.ClientConnInterface) gateway.GatewayAPIClient {
				return gatewayClient
			},
		)

		logger := log.NewLogger()
		m, _ := metrics.New(prometheus.NewRegistry(), &logger, func([]string) (string, string) { return "", "" })
		rr = httptest.NewRecorder()
		ctx = context.Background()

		cfg = defaults.FullDefaultConfig()
		cfg.Identity.LDAP.CACert = ""
		cfg.TokenManager.JWTSecret = "loremipsum"
		cfg.Commons = &shared.Commons{}
		cfg.GRPCClientTLS = &shared.GRPCClientTLS{}

		var err error
		svc, err = service.NewService(
			service.Config(cfg),
			service.Metrics(m),
			service.WithGatewaySelector(gatewaySelector),
			service.EventsPublisher(eventsPublisher),
			service.WithIdentityBackend(&identitymocks.Backend{}),
		)
		Expect(err).ToNot(HaveOccurred())
	})

	numberedTags := func(prefix string, n int) []string {
		ts := make([]string, 0, n)
		for i := 0; i < n; i++ {
			ts = append(ts, fmt.Sprintf("%s%d", prefix, i))
		}
		return ts
	}

	stat := func(currentTags string) {
		gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(&provider.StatResponse{
			Status: status.NewOK(ctx),
			Info: &provider.ResourceInfo{
				Id:                &provider.ResourceId{StorageId: "storage", SpaceId: "space", OpaqueId: "node"},
				Owner:             currentUser.Id,
				PermissionSet:     &provider.ResourcePermissions{InitiateFileUpload: true},
				ArbitraryMetadata: &provider.ArbitraryMetadata{Metadata: map[string]string{"tags": currentTags}},
			},
		}, nil)
	}

	assign := func(ts ...string) {
		body := fmt.Sprintf(`{"resourceId":%q,"tags":["%s"]}`, resourceID, strings.Join(ts, `","`))
		r := httptest.NewRequest(http.MethodPut, "/graph/v1.0/extensions/org.libregraph/tags", bytes.NewBufferString(body))
		r = r.WithContext(revactx.ContextSetUser(ctx, currentUser))
		svc.AssignTags(rr, r)
	}

	Describe("AssignTags", func() {
		It("rejects the whole request when the new tags exceed the maximum", func() {
			stat(strings.Join(numberedTags("old", 95), ","))

			assign(numberedTags("new", 10)...)

			Expect(rr.Code).To(Equal(http.StatusBadRequest))
			Expect(rr.Body.String()).To(ContainSubstring("at most 100 per resource"))
			gatewayClient.AssertNotCalled(GinkgoT(), "SetArbitraryMetadata", mock.Anything, mock.Anything)
			Expect(published).To(BeEmpty())
		})

		It("accepts tags up to the maximum", func() {
			stat(strings.Join(numberedTags("old", 95), ","))
			var stored string
			gatewayClient.On("SetArbitraryMetadata", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
				stored = args.Get(1).(*provider.SetArbitraryMetadataRequest).GetArbitraryMetadata().GetMetadata()["tags"]
			}).Return(&provider.SetArbitraryMetadataResponse{
				Status: status.NewOK(ctx),
			}, nil)

			assign(numberedTags("new", 5)...)

			Expect(rr.Code).To(Equal(http.StatusOK))
			gatewayClient.AssertNumberOfCalls(GinkgoT(), "SetArbitraryMetadata", 1)
			Expect(strings.Split(stored, ",")).To(HaveLen(100))
			Expect(published).To(HaveLen(1))
			Expect(published[0].Tags).To(Equal(strings.Join(numberedTags("new", 5), ",")))
		})

		It("counts duplicates and existing tags only once at the maximum", func() {
			stat(strings.Join(numberedTags("old", 95), ","))
			gatewayClient.On("SetArbitraryMetadata", mock.Anything, mock.Anything).Return(&provider.SetArbitraryMetadataResponse{
				Status: status.NewOK(ctx),
			}, nil)

			assign(append(numberedTags("new", 5), "new0", " new1", "old3", "old4")...)

			Expect(rr.Code).To(Equal(http.StatusOK))
			Expect(published).To(HaveLen(1))
			Expect(published[0].Tags).To(Equal(strings.Join(numberedTags("new", 5), ",")))
		})

		It("counts every tag of a comma-separated list", func() {
			stat(strings.Join(numberedTags("old", 99), ","))

			assign("x,y")

			Expect(rr.Code).To(Equal(http.StatusBadRequest))
			Expect(rr.Body.String()).To(ContainSubstring("at most 100 per resource"))
			gatewayClient.AssertNotCalled(GinkgoT(), "SetArbitraryMetadata", mock.Anything, mock.Anything)
			Expect(published).To(BeEmpty())
		})

		It("only publishes the tags that were actually added", func() {
			stat("a,b")
			gatewayClient.On("SetArbitraryMetadata", mock.Anything, mock.Anything).Return(&provider.SetArbitraryMetadataResponse{
				Status: status.NewOK(ctx),
			}, nil)

			assign("a", "c", "c", "d")

			Expect(rr.Code).To(Equal(http.StatusOK))
			Expect(published).To(HaveLen(1))
			Expect(published[0].Tags).To(Equal("c,d"))
		})
		It("counts tags as the storage does, after trimming them", func() {
			stat("a,b")
			gatewayClient.On("SetArbitraryMetadata", mock.Anything, mock.Anything).Return(&provider.SetArbitraryMetadataResponse{
				Status: status.NewOK(ctx),
			}, nil)

			assign(" a", "c ", "c")

			Expect(rr.Code).To(Equal(http.StatusOK))
			Expect(published).To(HaveLen(1))
			Expect(published[0].Tags).To(Equal("c"))
		})
	})
})
