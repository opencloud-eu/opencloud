package event_test

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	userv1beta1 "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	nserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
	searchMocks "github.com/opencloud-eu/opencloud/services/search/pkg/search/mocks"
	"github.com/opencloud-eu/opencloud/services/search/pkg/service/event"
	"github.com/opencloud-eu/reva/v3/pkg/events"
	"github.com/opencloud-eu/reva/v3/pkg/events/raw"
	rawMocks "github.com/opencloud-eu/reva/v3/pkg/events/raw/mocks"
	"github.com/stretchr/testify/mock"
)

var _ = DescribeTable("event",
	func(mcks []string, e any, asyncUploads bool) {
		var (
			s     = &searchMocks.Searcher{}
			calls atomic.Int32
		)

		stream := rawMocks.NewStream(GinkgoT())
		ch := make(chan raw.Event, 1)
		stream.EXPECT().Consume(mock.Anything, mock.Anything).Return((<-chan raw.Event)(ch), nil)

		event, err := event.New(context.Background(), stream, log.NewLogger(), nil, nil, s, search.NewSkippedSpaces(nil), 50, 1, asyncUploads, 50*time.Millisecond, 5)
		Expect(err).NotTo(HaveOccurred())

		go func() {
			err := event.Run()
			Expect(err).NotTo(HaveOccurred())
		}()
		defer event.Close()

		for _, mck := range mcks {
			s.On(mck, mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
				calls.Add(1)
			})
		}

		ch <- raw.Event{
			Event: events.Event{Event: e},
		}

		Eventually(func() int {
			return int(calls.Load())
		}, "2s").Should(Equal(len(mcks)))
	},
	Entry("SpaceDeleted", []string{"PurgeSpace"}, events.SpaceDeleted{}, false),
	Entry("ItemPurged", []string{"PurgeItem"}, events.ItemPurged{}, false),
	Entry("TrashbinPurged", []string{"PurgeDeleted"}, events.TrashbinPurged{}, false),
	Entry("LabelAdded", []string{"UpdateMetadata"}, events.LabelAdded{}, false),
	Entry("LabelRemoved", []string{"UpdateMetadata"}, events.LabelRemoved{}, false),
	Entry("ArbitraryMetadataChanged", []string{"UpdateMetadata"}, events.ArbitraryMetadataChanged{}, false),
	Entry("ItemTrashed", []string{"TrashItem", "IndexSpace"}, events.ItemTrashed{}, false),
	Entry("ItemMoved", []string{"MoveItem", "IndexSpace"}, events.ItemMoved{}, false),
	Entry("ItemRestored", []string{"RestoreItem", "IndexSpace"}, events.ItemRestored{}, false),
	Entry("ContainerCreated", []string{"IndexSpace"}, events.ContainerCreated{}, false),
	Entry("FileTouched", []string{"IndexSpace"}, events.FileTouched{}, false),
	Entry("FileVersionRestored", []string{"IndexSpace"}, events.FileVersionRestored{}, false),
	Entry("TagsAdded", []string{"UpdateMetadata", "IndexSpace"}, events.TagsAdded{}, false),
	Entry("TagsRemoved", []string{"UpdateMetadata", "IndexSpace"}, events.TagsRemoved{}, false),
	Entry("FileUploaded", []string{"IndexSpace"}, events.FileUploaded{}, false),
	Entry("UploadReady", []string{"IndexSpace"}, events.UploadReady{ExecutingUser: &userv1beta1.User{}}, true),
)

var _ = It("does not index the space of a failed upload", func() {
	var (
		s       = &searchMocks.Searcher{}
		mu      sync.Mutex
		indexed []string
	)
	indexedSpaces := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(indexed)
	}

	stream := rawMocks.NewStream(GinkgoT())
	ch := make(chan raw.Event, 2)
	stream.EXPECT().Consume(mock.Anything, mock.Anything).Return((<-chan raw.Event)(ch), nil)

	svc, err := event.New(context.Background(), stream, log.NewLogger(), nil, nil, s, search.NewSkippedSpaces(nil), 50, 1, true, 50*time.Millisecond, 5)
	Expect(err).NotTo(HaveOccurred())
	go func() {
		defer GinkgoRecover()
		Expect(svc.Run()).To(Succeed())
	}()
	defer svc.Close()

	s.On("IndexSpace", mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		mu.Lock()
		defer mu.Unlock()
		indexed = append(indexed, args.Get(0).(*provider.StorageSpaceId).GetOpaqueId())
	})

	ref := func(spaceID string) *provider.Reference {
		return &provider.Reference{ResourceId: &provider.ResourceId{StorageId: "storageid", SpaceId: spaceID}}
	}
	// the successful upload of another space marks when the failed one would have been indexed
	ch <- raw.Event{Event: events.Event{Event: events.UploadReady{ExecutingUser: &userv1beta1.User{}, FileRef: ref("failed"), Failed: true}}}
	ch <- raw.Event{Event: events.Event{Event: events.UploadReady{ExecutingUser: &userv1beta1.User{}, FileRef: ref("succeeded")}}}

	Eventually(indexedSpaces, "2s").Should(ContainElement("storageid$succeeded"))
	Consistently(indexedSpaces, "200ms").Should(Equal([]string{"storageid$succeeded"}))
})

var _ = Describe("nakWithDelay", func() {
	const delay = 50 * time.Millisecond

	var (
		svc    event.Service
		stream raw.Stream
		ch     <-chan raw.Event

		spaceid = &provider.StorageSpaceId{OpaqueId: "spaceid"}
	)

	BeforeEach(func() {
		ctx := context.Background()

		srv, err := nserver.NewServer(&nserver.Options{
			Port:      -1,
			JetStream: true,
			StoreDir:  GinkgoT().TempDir(),
			NoLog:     true,
			NoSigs:    true,
		})
		Expect(err).ToNot(HaveOccurred())
		go srv.Start()
		Expect(srv.ReadyForConnections(5 * time.Second)).To(BeTrue())
		DeferCleanup(srv.Shutdown)

		nc, err := nats.Connect(srv.ClientURL())
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(nc.Close)
		js, err := jetstream.New(nc)
		Expect(err).ToNot(HaveOccurred())
		_, err = js.CreateStream(ctx, jetstream.StreamConfig{Name: events.MainQueueName})
		Expect(err).ToNot(HaveOccurred())

		// an event that is not acknowledged in time shows up again
		stream, err = raw.FromConfig(ctx, "nakwithdelay-test", raw.Config{
			Endpoint:      srv.ClientURL(),
			MaxAckPending: 10,
			AckWait:       time.Second,
		})
		Expect(err).ToNot(HaveOccurred())
		ch, err = stream.Consume("nakwithdelay-test", events.FileTouched{})
		Expect(err).ToNot(HaveOccurred())

		svc, err = event.New(ctx, stream, log.NewLogger(), nil, nil, &searchMocks.Searcher{}, search.NewSkippedSpaces(nil), 50, 1, false, delay, 5)
		Expect(err).ToNot(HaveOccurred())

		data, err := json.Marshal(raw.RawEvent{
			Metadata: map[string]string{events.MetadatakeyEventType: reflect.TypeOf(events.FileTouched{}).String()},
			Payload:  []byte("{}"),
		})
		Expect(err).ToNot(HaveOccurred())
		_, err = js.Publish(ctx, events.MainQueueName, data)
		Expect(err).ToNot(HaveOccurred())
	})

	// delivered waits for the next delivery of the event and checks its delivery count
	delivered := func(count uint64) *raw.Event {
		var e raw.Event
		Eventually(ch, "5s").Should(Receive(&e))
		Expect(e.NumDelivered()).To(Equal(count))
		return &e
	}

	It("redelivers the event after the delay until it was delivered often enough", func() {
		for count := uint64(1); count < 5; count++ {
			e := delivered(count)
			Expect(svc.NakWithDelay(e, spaceid, delay)).To(Succeed())
		}
		delivered(5)
	})

	It("acknowledges the event once it was delivered often enough", func() {
		for count := uint64(1); count < 5; count++ {
			e := delivered(count)
			Expect(svc.NakWithDelay(e, spaceid, delay)).To(Succeed())
		}
		e := delivered(5)
		Expect(svc.NakWithDelay(e, spaceid, delay)).To(Succeed())

		// neither the delay nor the ack wait pass without a redelivery
		Consistently(ch, "1500ms").ShouldNot(Receive())
	})

	It("acknowledges the event once it was delivered as often as configured", func() {
		var err error
		svc, err = event.New(context.Background(), stream, log.NewLogger(), nil, nil, &searchMocks.Searcher{}, search.NewSkippedSpaces(nil), 50, 1, false, delay, 2)
		Expect(err).ToNot(HaveOccurred())

		Expect(svc.NakWithDelay(delivered(1), spaceid, delay)).To(Succeed())
		Expect(svc.NakWithDelay(delivered(2), spaceid, delay)).To(Succeed())

		Consistently(ch, "1500ms").ShouldNot(Receive())
	})

	It("gives up on an event without a message by acknowledging it", func() {
		err := svc.NakWithDelay(&raw.Event{}, spaceid, delay)
		Expect(err).To(MatchError("cannot ack event without message"))
	})
})
