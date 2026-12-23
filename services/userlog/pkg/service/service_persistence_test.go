package service_test

import (
	"context"
	"time"

	natssrv "github.com/nats-io/nats-server/v2/server"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/mock"
	microstore "go-micro.dev/v4/store"
	"go.opentelemetry.io/otel/trace"

	"github.com/opencloud-eu/opencloud/pkg/log"
	ehmsg "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/messages/eventhistory/v0"
	ehsvc "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/services/eventhistory/v0"
	"github.com/opencloud-eu/opencloud/protogen/gen/opencloud/services/eventhistory/v0/mocks"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/store"
	"github.com/opencloud-eu/opencloud/services/userlog/pkg/config/defaults"
	"github.com/opencloud-eu/opencloud/services/userlog/pkg/service"
)

var _ = Describe("The default store", func() {
	It("keeps the events of a user when the service restarts", func() {
		ns, err := natssrv.NewServer(&natssrv.Options{
			Host:      "127.0.0.1",
			Port:      natssrv.RANDOM_PORT,
			JetStream: true,
			StoreDir:  GinkgoT().TempDir(),
		})
		Expect(err).ToNot(HaveOccurred())
		ns.Start()
		DeferCleanup(func() {
			ns.Shutdown()
			ns.WaitForShutdown()
		})
		Expect(ns.ReadyForConnections(10 * time.Second)).To(BeTrue())

		start := func() *service.UserlogService {
			cfg := defaults.DefaultConfig().Persistence
			ehc := &mocks.EventHistoryService{}
			ehc.On("GetEvents", mock.Anything, mock.Anything).Return(&ehsvc.GetEventsResponse{
				Events: []*ehmsg.Event{{Id: "event-id"}},
			}, nil)
			ul, err := service.NewUserlogService(
				service.Store(store.Create(
					store.Store(cfg.Store),
					store.TTL(cfg.TTL),
					microstore.Nodes(ns.Addr().String()),
					microstore.Database(cfg.Database),
					microstore.Table(cfg.Table),
				)),
				service.Logger(log.NopLogger()),
				service.HistoryClient(ehc),
				service.TraceProvider(trace.NewNoopTracerProvider()),
			)
			Expect(err).ToNot(HaveOccurred())
			return ul
		}

		Expect(start().AddEventToUser("userid", events.Event{ID: "event-id"})).To(Succeed())

		evs, err := start().GetEvents(context.Background(), "userid")
		Expect(err).ToNot(HaveOccurred())
		Expect(evs).To(HaveLen(1))
	})
})
