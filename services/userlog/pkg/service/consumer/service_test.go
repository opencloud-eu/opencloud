package consumer_test

import (
	"context"
	"encoding/json"
	"time"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	user "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/reva/v3/pkg/events"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/reva/v3/pkg/store"
	"github.com/opencloud-eu/reva/v3/pkg/utils"
	cs3mocks "github.com/opencloud-eu/reva/v3/tests/cs3mocks/mocks"
	"github.com/stretchr/testify/mock"
	microstore "go-micro.dev/v4/store"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"

	"github.com/opencloud-eu/opencloud/internal/eventstest"
	"github.com/opencloud-eu/opencloud/pkg/log"
	settingsmsg "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/messages/settings/v0"
	settingssvc "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/services/settings/v0"
	settingsmocks "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/services/settings/v0/mocks"
	"github.com/opencloud-eu/opencloud/services/userlog/pkg/config"
	"github.com/opencloud-eu/opencloud/services/userlog/pkg/service"
	consumersvc "github.com/opencloud-eu/opencloud/services/userlog/pkg/service/consumer"
)

var _ = Describe("Userlog consumer", func() {
	var (
		cfg = &config.Config{
			MaxConcurrency: 5,
			DisableSSE:     true,
			Service: config.Service{
				Name: "userlog",
			},
		}

		cs  *consumersvc.Service
		bus eventstest.TestBus
		sto microstore.Store

		gatewayClient   *cs3mocks.GatewayAPIClient
		gatewaySelector pool.Selectable[gateway.GatewayAPIClient]

		vc settingsmocks.ValueService
	)

	BeforeEach(func() {
		var err error
		sto = store.Create()
		bus = eventstest.NewTestBus()

		pool.RemoveSelector("GatewaySelector" + "eu.opencloud.api.gateway")
		gatewayClient = &cs3mocks.GatewayAPIClient{}
		gatewaySelector = pool.GetSelector[gateway.GatewayAPIClient](
			"GatewaySelector",
			"eu.opencloud.api.gateway",
			func(cc grpc.ClientConnInterface) gateway.GatewayAPIClient {
				return gatewayClient
			},
		)

		o := utils.AppendJSONToOpaque(nil, "grants", map[string]*provider.ResourcePermissions{"userid": {Stat: true}})
		gatewayClient.On("ListStorageSpaces", mock.Anything, mock.Anything).Return(&provider.ListStorageSpacesResponse{StorageSpaces: []*provider.StorageSpace{
			{
				Opaque:    o,
				SpaceType: "project",
			},
		}, Status: &rpc.Status{Code: rpc.Code_CODE_OK}}, nil)
		gatewayClient.On("GetUser", mock.Anything, mock.Anything).Return(&user.GetUserResponse{User: &user.User{Id: &user.UserId{OpaqueId: "userid"}}, Status: &rpc.Status{Code: rpc.Code_CODE_OK}}, nil)
		gatewayClient.On("Authenticate", mock.Anything, mock.Anything).Return(&gateway.AuthenticateResponse{Status: &rpc.Status{Code: rpc.Code_CODE_OK}}, nil)
		vc.On("GetValueByUniqueIdentifiers", mock.Anything, mock.Anything).Return(&settingssvc.GetValueResponse{
			Value: &settingsmsg.ValueWithIdentifier{
				Value: &settingsmsg.Value{
					Value: &settingsmsg.Value_CollectionValue{
						CollectionValue: &settingsmsg.CollectionValue{
							Values: []*settingsmsg.CollectionOption{
								{
									Key:    "in-app",
									Option: &settingsmsg.CollectionOption_BoolValue{BoolValue: true},
								},
							},
						},
					},
				},
			},
		}, nil)

		ul, err := service.NewUserlogService(
			service.Store(sto),
			service.Logger(log.NewLogger()),
			service.TraceProvider(trace.NewNoopTracerProvider()),
		)
		Expect(err).ToNot(HaveOccurred())

		cs, err = consumersvc.New(
			ul,
			bus,
			consumersvc.Context(context.Background()),
			consumersvc.Logger(log.NewLogger()),
			consumersvc.Config(cfg),
			consumersvc.GatewaySelector(gatewaySelector),
			consumersvc.ValueClient(&vc),
			consumersvc.RegisteredEvents([]events.Unmarshaller{
				events.SpaceDisabled{},
				events.OCMCoreShareCreated{},
				events.OCMCoreShareUpdated{},
				events.OCMCoreShareDelete{},
				events.OCMContactRemoved{},
			}),
		)
		Expect(err).ToNot(HaveOccurred())
	})

	It("stores events without HTTP (consumer-only mode)", func() {
		go func() {
			Expect(cs.Run()).To(Succeed())
		}()

		ids := make(map[string]struct{})
		ids[bus.Push(events.SpaceDisabled{Executant: &user.UserId{OpaqueId: "executinguserid"}, ID: &provider.StorageSpaceId{OpaqueId: "spaceid"}})] = struct{}{}

		time.Sleep(500 * time.Millisecond)

		cs.Close()

		recs, err := sto.Read("userid")
		Expect(err).ToNot(HaveOccurred())
		Expect(len(recs)).To(Equal(1))

		var storedIDs []string
		err = json.Unmarshal(recs[0].Value, &storedIDs)
		Expect(err).ToNot(HaveOccurred())
		Expect(len(storedIDs)).To(Equal(1))
		_, exists := ids[storedIDs[0]]
		Expect(exists).To(BeTrue())
	})

	It("stores OCM events only for their local recipient even when the actor shares its opaque ID", func() {
		done := make(chan error, 1)
		go func() { done <- cs.Run() }()
		DeferCleanup(func() {
			cs.Close()
			Eventually(done).Should(Receive(Succeed()))
		})

		local := &user.UserId{OpaqueId: "recipient", Idp: "https://local.example", Type: user.UserType_USER_TYPE_PRIMARY}
		remote := &user.UserId{OpaqueId: local.OpaqueId, Idp: "remote.example", Type: user.UserType_USER_TYPE_FEDERATED}
		otherActor := &user.UserId{OpaqueId: "remote-actor", Idp: remote.Idp, Type: remote.Type}
		bus.Push(events.OCMCoreShareCreated{Executant: otherActor})
		bus.Push(events.OCMCoreShareUpdated{Executant: otherActor, Grantee: &user.UserId{}})
		bus.Push(events.OCMCoreShareDelete{Executant: otherActor})
		bus.Push(events.OCMContactRemoved{Executant: otherActor, Recipient: &user.UserId{}})
		valid := []any{
			events.OCMCoreShareCreated{Executant: remote, GranteeUserID: local},
			events.OCMCoreShareUpdated{Executant: remote, Grantee: local},
			events.OCMCoreShareDelete{Executant: remote, Grantee: local},
			events.OCMContactRemoved{Executant: remote, Recipient: local},
		}

		// Read back each delivery before sending the next, as the existing
		// userlog store does not combine concurrent appends to one feed.
		var want []string
		for _, event := range valid {
			want = append(want, bus.Push(event))
			Eventually(func(g Gomega) {
				recs, err := sto.Read(local.OpaqueId)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(recs).To(HaveLen(1))
				var ids []string
				g.Expect(json.Unmarshal(recs[0].Value, &ids)).To(Succeed())
				g.Expect(ids).To(Equal(want))
			}).Should(Succeed())
		}
		keys, err := sto.List()
		Expect(err).NotTo(HaveOccurred())
		Expect(keys).To(ConsistOf(local.OpaqueId))
	})

	AfterEach(func() {
		close(bus)
	})
})
