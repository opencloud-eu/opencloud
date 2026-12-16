package event

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/events/raw"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/search/pkg/metrics"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

var tracer trace.Tracer

func init() {
	tracer = otel.Tracer("github.com/opencloud-eu/opencloud/services/search/pkg/service/event")
}

// Service defines the service handlers.
type Service struct {
	ctx                 context.Context
	log                 log.Logger
	tp                  trace.TracerProvider
	m                   *metrics.Metrics
	index               search.Searcher
	skippedSpaces       *search.SkippedSpaces
	events              []events.Unmarshaller
	stream              raw.Stream
	indexSpaceDebouncer *SpaceDebouncer
	numConsumers        int
	maxIndexRuns        uint64
	stopCh              chan struct{}
	stopped             *atomic.Bool
}

// New returns a service implementation for Service.
func New(ctx context.Context, stream raw.Stream, logger log.Logger, tp trace.TracerProvider, m *metrics.Metrics, index search.Searcher, skippedSpaces *search.SkippedSpaces, debounceDuration int, numConsumers int, asyncUploads bool, indexRetryDelay time.Duration, maxIndexRuns uint64) (Service, error) {
	svc := Service{
		ctx:           ctx,
		log:           logger,
		tp:            tp,
		m:             m,
		index:         index,
		skippedSpaces: skippedSpaces,
		stream:        stream,
		maxIndexRuns:  maxIndexRuns,
		stopCh:        make(chan struct{}, 1),
		stopped:       new(atomic.Bool),
		events: []events.Unmarshaller{
			events.ItemTrashed{},
			events.ItemPurged{},
			events.ItemRestored{},
			events.ItemMoved{},
			events.TrashbinPurged{},
			events.ContainerCreated{},
			events.FileTouched{},
			events.FileVersionRestored{},
			events.TagsAdded{},
			events.TagsRemoved{},
			events.SpaceRenamed{},
			events.SpaceDeleted{},
			events.SpaceEnabled{},
			events.LabelAdded{},
			events.LabelRemoved{},
			events.ArbitraryMetadataChanged{},
		},
		numConsumers: numConsumers,
	}

	if asyncUploads {
		svc.events = append(svc.events, events.UploadReady{})
	} else {
		svc.events = append(svc.events, events.FileUploaded{})
	}

	svc.indexSpaceDebouncer = NewSpaceDebouncer(time.Duration(debounceDuration)*time.Millisecond, 30*time.Second, indexRetryDelay, func(id *provider.StorageSpaceId, force bool) error {
		err := svc.index.IndexSpace(id, force)
		if err != nil {
			svc.log.Error().Err(err).Interface("spaceID", id).Msg("error while indexing a space")
		}
		return err
	}, svc.log)

	return svc, nil
}

// Run to fulfil Runner interface
func (s Service) Run() error {
	ch, err := s.stream.Consume("search-pull", s.events...)
	if err != nil {
		return err
	}

	if s.m != nil {
		monitorMetrics(s.ctx, s.stream, "search-pull", s.m, s.log)
	}

	var wg sync.WaitGroup
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()

	s.log.Debug().Int("worker.count", s.numConsumers).
		Str("messaging.consumer.group.name", "search-pull").
		Str("messaging.system", "nats").
		Str("messaging.operation.name", "receive").
		Msg("starting event processing workers")

	// start workers
	for i := 0; i < s.numConsumers; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case e, ok := <-ch:
					if !ok {
						return
					}
					if err := s.processEvent(e); err != nil {
						s.log.Error().Err(err).
							Int("worker", workerID).
							Interface("event", e).
							Msg("failed to process event")
					}
				}
			}
		}(i)
	}

	// wait for stop signal
	<-s.stopCh
	cancel() // signal workers to stop
	wg.Wait()

	return nil
}

// Close will make the service to stop processing, so the `Run`
// method can finish.
// TODO: Underlying services can't be stopped. This means that some goroutines
// will get stuck trying to push events through a channel nobody is reading
// from, so resources won't be freed and there will be memory leaks. For now,
// if the service is stopped, you should close the app soon after.
func (s Service) Close() {
	if s.stopped.CompareAndSwap(false, true) {
		close(s.stopCh)
	}
}

func isBundleKey(key string) bool {
	return strings.HasPrefix(key, "oc.bundle.")
}

func getSpaceID(ref *provider.Reference) *provider.StorageSpaceId {
	return &provider.StorageSpaceId{
		OpaqueId: storagespace.FormatResourceID(
			&provider.ResourceId{
				StorageId: ref.GetResourceId().GetStorageId(),
				SpaceId:   ref.GetResourceId().GetSpaceId(),
			},
		),
	}
}

// nakWithDelay redelivers the event after delay, unless it was delivered
// maxIndexRuns times already, then it acknowledges it instead
func (s Service) nakWithDelay(e *raw.Event, id *provider.StorageSpaceId, delay time.Duration) error {
	n, err := e.NumDelivered()
	if err != nil {
		s.log.Error().Err(err).Interface("spaceID", id).Msg("failed to get the delivery count of the event, giving up on it")
		return e.Ack()
	}
	// NumDelivered also counts redeliveries caused by an expired ack wait
	if n >= s.maxIndexRuns {
		s.log.Warn().Interface("spaceID", id).Uint64("deliveries", n).Msg("the space still has files indexed by name only, run `opencloud search index` to retry them once tika is back")
		return e.Ack()
	}
	return e.NakWithDelay(delay)
}

func (s Service) processEvent(e raw.Event) error {
	ctx := e.GetTraceContext(s.ctx)
	_, span := tracer.Start(ctx, "processEvent")
	defer span.End()

	if err := e.InProgress(); err != nil {
		s.log.Debug().Err(err).Interface("event", e).Msg("failed to set event progress")
	}

	s.log.Debug().Interface("event", e).Msg("updating index")

	ack := e.Ack

	debounce := func(id *provider.StorageSpaceId, force bool) {
		ack = func() error { return nil }
		nack := func(delay time.Duration) error { return s.nakWithDelay(&e, id, delay) }
		s.indexSpaceDebouncer.Debounce(id, e.Ack, nack, force)
	}

	var err error

	switch ev := e.Event.Event.(type) {
	case events.ItemTrashed:
		// A redelivered event (after NakWithDelay) replays all of processEvent, not just the debounce,
		// so TrashItem runs again without a stat. A file restored in the meantime stays marked as
		// deleted until the next walk fixes it.
		s.index.TrashItem(ev.ID)
		debounce(getSpaceID(ev.Ref), false)
	case events.ItemPurged:
		s.index.PurgeItem(ev.Ref)
	case events.TrashbinPurged:
		err = s.index.PurgeDeleted(getSpaceID(ev.Ref))
	case events.ItemMoved:
		s.index.MoveItem(ev.Ref)
		debounce(getSpaceID(ev.Ref), false)
	case events.ItemRestored:
		s.index.RestoreItem(ev.Ref)
		debounce(getSpaceID(ev.Ref), false)
	case events.ContainerCreated:
		debounce(getSpaceID(ev.Ref), false)
	case events.FileTouched:
		debounce(getSpaceID(ev.Ref), false)
	case events.FileVersionRestored:
		debounce(getSpaceID(ev.Ref), false)
	case events.TagsAdded:
		s.index.UpdateMetadata(ev.Ref)
		debounce(getSpaceID(ev.Ref), false)
	case events.TagsRemoved:
		s.index.UpdateMetadata(ev.Ref)
		debounce(getSpaceID(ev.Ref), false)
	case events.FileUploaded:
		debounce(getSpaceID(ev.Ref), false)
	case events.UploadReady:
		// a failed upload left nothing new to index
		if !ev.Failed {
			debounce(getSpaceID(ev.FileRef), false)
		}
	case events.SpaceRenamed:
		debounce(ev.ID, false)
	case events.SpaceEnabled:
		// A space that was skipped during (re)indexing while it was disabled
		// needs to be reindexed now that it is enabled again.
		marked, force, err := s.skippedSpaces.IsMarked(ev.ID)
		if err != nil {
			s.log.Error().Err(err).Interface("spaceID", ev.ID).Msg("failed to check whether space was skipped while disabled")
			break
		}
		if !marked {
			break
		}
		if err = s.skippedSpaces.Unmark(ev.ID); err != nil {
			s.log.Error().Err(err).Interface("spaceID", ev.ID).Msg("failed to remove space from the skipped spaces bucket")
		}
		debounce(ev.ID, force)
	case events.SpaceDeleted:
		err = s.index.PurgeSpace(ev.ID)
		if err = s.skippedSpaces.Unmark(ev.ID); err != nil {
			s.log.Error().Err(err).Interface("spaceID", ev.ID).Msg("failed to remove space from the skipped spaces bucket")
		}
	case events.LabelAdded:
		s.index.UpdateMetadata(ev.Ref)
	case events.LabelRemoved:
		s.index.UpdateMetadata(ev.Ref)
	case events.ArbitraryMetadataChanged:
		if slices.ContainsFunc(ev.ChangedKeys, isBundleKey) {
			debounce(getSpaceID(ev.Ref), false)
		}
	default:
		s.log.Error().Interface("event", e).Msg("unhandled event type, acknowledged without indexing")
	}

	return errors.Join(err, ack())
}

func monitorMetrics(ctx context.Context, stream raw.Stream, name string, m *metrics.Metrics, logger log.Logger) {
	consumer, err := stream.JetStream().Consumer(ctx, name)
	if err != nil {
		logger.Error().Err(err).Msg("failed to get consumer")
	}
	ticker := time.NewTicker(5 * time.Second)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				info, err := consumer.Info(ctx)
				if err != nil {
					logger.Error().Err(err).Msg("failed to get consumer")
					continue
				}

				m.EventsOutstandingAcks.Set(float64(info.NumAckPending))
				m.EventsUnprocessed.Set(float64(info.NumPending))
				m.EventsRedelivered.Set(float64(info.NumRedelivered))
				logger.Trace().Msg("updated search event metrics")
			}
		}
	}()
}
