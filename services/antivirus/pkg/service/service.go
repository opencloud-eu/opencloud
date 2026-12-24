package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/opencloud-eu/opencloud/reva/pkg/bytesize"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/events/raw"
	"github.com/opencloud-eu/opencloud/reva/pkg/events/stream"
	"github.com/opencloud-eu/opencloud/reva/pkg/rhttp"
	"go.opentelemetry.io/otel/trace"

	"github.com/opencloud-eu/opencloud/pkg/generators"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/antivirus/pkg/config"
	"github.com/opencloud-eu/opencloud/services/antivirus/pkg/metrics"
	"github.com/opencloud-eu/opencloud/services/antivirus/pkg/queue"
	"github.com/opencloud-eu/opencloud/services/antivirus/pkg/scanners"
)

// Scanner is an abstraction for the actual virus scan
type Scanner interface {
	Scan(body scanners.Input) (scanners.Result, error)
}

// NewAntivirus returns a service implementation for Service.
func NewAntivirus(cfg *config.Config, logger log.Logger, tracerProvider trace.TracerProvider) (Antivirus, error) {
	var scanner Scanner
	var err error
	switch cfg.Scanner.Type {
	default:
		return Antivirus{}, fmt.Errorf("unknown av scanner: '%s'", cfg.Scanner.Type)
	case config.ScannerTypeClamAV:
		scanner, err = scanners.NewClamAV(cfg.Scanner.ClamAV.Socket, cfg.Scanner.ClamAV.Timeout)
	case config.ScannerTypeICap:
		scanner, err = scanners.NewICAP(cfg.Scanner.ICAP.URL, cfg.Scanner.ICAP.Service, cfg.Scanner.ICAP.Timeout)
	}
	if err != nil {
		return Antivirus{}, err
	}

	av := Antivirus{
		config:         cfg,
		log:            logger,
		tracerProvider: tracerProvider,
		scanner:        scanner,
		client:         rhttp.GetHTTPClient(rhttp.Insecure(true)),
		pullExpiry:     jetstream.DefaultExpires,
		stopCh:         make(chan struct{}, 1),
		stopped:        new(atomic.Bool),
	}

	switch mode := cfg.MaxScanSizeMode; mode {
	case config.MaxScanSizeModeSkip, config.MaxScanSizeModePartial:
		break
	default:
		return av, fmt.Errorf("unknown max scan size mode '%s'", cfg.MaxScanSizeMode)
	}

	switch outcome := events.PostprocessingOutcome(cfg.InfectedFileHandling); outcome {
	case events.PPOutcomeContinue, events.PPOutcomeAbort, events.PPOutcomeDelete:
		av.outcome = outcome
	default:
		return av, fmt.Errorf("unknown infected file handling '%s'", outcome)
	}

	if cfg.MaxScanSize != "" {
		b, err := bytesize.Parse(cfg.MaxScanSize)
		if err != nil {
			return av, err
		}

		av.maxScanSize = b.Bytes()
	}

	if cfg.PriorityLargeFileSize != "" {
		b, err := bytesize.Parse(cfg.PriorityLargeFileSize)
		if err != nil {
			return av, err
		}

		av.largeScanSize = b.Bytes()
	}

	return av, nil
}

// Antivirus defines implements the business logic for Service.
type Antivirus struct {
	config         *config.Config
	log            log.Logger
	scanner        Scanner
	outcome        events.PostprocessingOutcome
	maxScanSize    uint64
	largeScanSize  uint64
	tracerProvider trace.TracerProvider

	client *http.Client
	// pullExpiry is how long a pull for scan requests waits at the server.
	// Without an answer from the server for that long, the service checks
	// whether antivirus-pull still exists.
	pullExpiry time.Duration
	stopCh     chan struct{}
	stopped    *atomic.Bool
}

const (
	// consumerName is the consumer of the scan requests in the main event
	// queue.
	consumerName = "antivirus-pull"
	// legacyConsumerName is the push consumer of earlier versions, which
	// can't be turned into a pull consumer.
	legacyConsumerName = "antivirus"
	// requestAckWait is how long an instance can hold a scan request before
	// NATS hands it out again. The queue drops a redelivered request only
	// within its duplicate window, which is much longer.
	requestAckWait = time.Minute
	// bufferedRequests is how many scan requests an instance fetches ahead.
	// Few, so that they are queued long before their ack wait runs out.
	bufferedRequests = 10
	// retryDelay is the delay before an event that could not be queued is
	// retried.
	retryDelay = time.Second
	// publishAttempts is how often the outcome of a scan is published before
	// the scan is given up and repeated later.
	publishAttempts = 3
	// deleteAttempts is how often the consumer of earlier versions is deleted
	// before the service gives up starting.
	deleteAttempts = 5
)

// scanRequestType is the type of the events that start a postprocessing
// step, as stated in their metadata.
var scanRequestType = reflect.TypeFor[events.StartPostprocessingStep]().String()

// Run runs the service
func (av Antivirus) Run() error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-av.stopCh:
			cancel()
		case <-ctx.Done():
		}
	}()

	// Close while the service starts makes a step of the start fail, which
	// is no error.
	startErr := func(err error) error {
		if av.stopped.Load() {
			return nil
		}
		return err
	}

	connName := generators.GenerateConnectionName(av.config.Service.Name, generators.NTypeBus)
	natsStream, err := stream.NatsFromConfig(connName, false, stream.NatsConfig(av.config.Events))
	if err != nil {
		return startErr(err)
	}

	js, err := raw.JetStream(ctx, connName, raw.Config{
		Endpoint:             av.config.Events.Endpoint,
		Cluster:              av.config.Events.Cluster,
		TLSInsecure:          av.config.Events.TLSInsecure,
		TLSRootCACertificate: av.config.Events.TLSRootCACertificate,
		EnableTLS:            av.config.Events.EnableTLS,
		AuthUsername:         av.config.Events.AuthUsername,
		AuthPassword:         av.config.Events.AuthPassword,
	})
	if err != nil {
		return startErr(err)
	}
	defer js.Conn().Close()
	scans, err := queue.New(ctx, js, queue.Options{
		Prioritize:    av.config.PriorityEnabled,
		MaxHighScans:  av.config.PriorityMaxOutstandingJobs,
		LargeScanSize: av.largeScanSize,
		Replicas:      av.config.QueueReplicas,
	}, av.log, metrics.New())
	if err != nil {
		return startErr(err)
	}

	mainQueue, err := js.Stream(ctx, events.MainQueueName)
	if err != nil {
		return startErr(err)
	}
	consumer, err := scanRequestConsumer(ctx, mainQueue, scans.LastQueued())
	if err != nil {
		return startErr(fmt.Errorf("create the consumer of the scan requests: %w", err))
	}
	// Instances of an earlier version would still receive every scan request
	// with the consumer of earlier versions and scan the files a second time.
	if err := deleteLegacyConsumer(ctx, mainQueue, retryDelay); err != nil {
		return startErr(err)
	}
	requests, err := consumer.Messages(jetstream.PullMaxMessages(bufferedRequests), jetstream.PullExpiry(av.pullExpiry))
	if err != nil {
		return startErr(err)
	}
	defer requests.Stop()

	// a single goroutine queues the scan requests, so that a user can't get
	// more scans into the high-priority lane than allowed
	var wg sync.WaitGroup
	var consumeErr error
	wg.Go(func() {
		consumeErr = av.consume(ctx, scans, consumer, requests)
		cancel()
	})

	runErr := scans.Run(ctx, av.config.Workers, av.config.HighPriorityReservedWorkers, func(ctx context.Context, job queue.Job) error {
		return av.processJob(ctx, job, natsStream)
	})
	cancel()
	wg.Wait()

	return errors.Join(consumeErr, runErr)
}

// scanRequestConsumer returns the consumer of the scan requests in the main
// event queue. A new one starts after the requests the consumer of earlier
// versions acknowledged, so that the requests waiting for an earlier version
// are scanned too. Without that consumer, it starts shortly before lastQueued,
// when the last scan was queued, or with the oldest request if no scan was
// ever queued.
func scanRequestConsumer(ctx context.Context, mainQueue jetstream.Stream, lastQueued time.Time) (jetstream.Consumer, error) {
	c, err := mainQueue.Consumer(ctx, consumerName)
	if !errors.Is(err, jetstream.ErrConsumerNotFound) {
		// An existing consumer is kept, also when instances of an earlier
		// version scanned requests it didn't take yet, after a downgrade or
		// while their consumer couldn't be deleted. Where their consumer
		// started is unknown: an earlier version creates it at the end of
		// the stream, so starting after it could skip requests that nobody
		// scanned. The requests an earlier version scanned are scanned a
		// second time instead, postprocessing ignores the second outcome of
		// a finished upload.
		return c, err
	}

	cfg := jetstream.ConsumerConfig{
		Durable:     consumerName,
		Description: "Virus scan requests for the antivirus service",
		AckPolicy:   jetstream.AckExplicitPolicy,
		AckWait:     requestAckWait,
	}
	legacy, err := mainQueue.PushConsumer(ctx, legacyConsumerName)
	switch {
	case err == nil:
		// Earlier versions acknowledged a request when the event dispatcher
		// of reva took it, before a worker was free to scan it. The request
		// the dispatcher of a stopped instance held and the scans cut off by
		// the stop stay in postprocessing until they are resumed. Requests
		// acknowledged after the ack floor by another instance are scanned a
		// second time.
		cfg.DeliverPolicy = jetstream.DeliverByStartSequencePolicy
		cfg.OptStartSeq = legacy.CachedInfo().AckFloor.Stream + 1
	case !errors.Is(err, jetstream.ErrConsumerNotFound):
		return nil, err
	case !lastQueued.IsZero():
		// The consumer was deleted, e.g. by an administrator, and where it
		// stood is lost. It starts a duplicate window before the last scan
		// was queued, so that no request is skipped that was published before
		// that scan but not queued yet. The queue drops the requests it
		// queued within its duplicate window, older ones are scanned a second
		// time.
		start := lastQueued.Add(-queue.DuplicateWindow)
		cfg.DeliverPolicy = jetstream.DeliverByStartTimePolicy
		cfg.OptStartTime = &start
	default:
		// A new installation, or NATS lost its state: the requests published
		// before the service started for the first time wait in the main
		// event queue, which keeps events for 7 days. The other events are
		// skipped.
		cfg.DeliverPolicy = jetstream.DeliverAllPolicy
	}

	c, err = mainQueue.CreateConsumer(ctx, cfg)
	if errors.Is(err, jetstream.ErrConsumerExists) {
		// another instance created it in the meantime
		return mainQueue.Consumer(ctx, consumerName)
	}
	return c, err
}

// deleteLegacyConsumer deletes the consumer of earlier versions. The consumer
// of the scan requests must exist already, so that it receives the requests
// the deleted consumer didn't hand to a worker.
func deleteLegacyConsumer(ctx context.Context, mainQueue jetstream.Stream, delay time.Duration) error {
	var err error
	for attempt := range deleteAttempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * delay):
			}
		}
		err = mainQueue.DeleteConsumer(ctx, legacyConsumerName)
		if err == nil || errors.Is(err, jetstream.ErrConsumerNotFound) {
			return nil
		}
	}
	return fmt.Errorf("cannot delete the consumer of earlier versions, delete it with 'nats consumer rm %s %s': %w", events.MainQueueName, legacyConsumerName, err)
}

// Close stops the service. Run returns once the started scans are finished.
func (av Antivirus) Close() {
	if av.stopped.CompareAndSwap(false, true) {
		close(av.stopCh)
	}
}

// consume queues the scan requests that the iterator reads from the consumer
// until ctx is done. It returns an error when the requests can't be read or
// queued anymore, e.g. because the consumer or the scan queue was deleted.
func (av Antivirus) consume(ctx context.Context, scans *queue.Queue, consumer jetstream.Consumer, requests jetstream.MessagesContext) error {
	for {
		msg, err := requests.Next(jetstream.NextContext(ctx))
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		switch {
		case errors.Is(err, jetstream.ErrMsgIteratorClosed):
			return fmt.Errorf("cannot read the scan requests: %w", err)
		case err != nil:
			// NATS only tells the pulls waiting at the server that the
			// consumer was deleted, e.g. not while the service was
			// disconnected. Later pulls get no answer at all.
			if errors.Is(err, jetstream.ErrNoHeartbeat) {
				if _, infoErr := consumer.Info(ctx); errors.Is(infoErr, jetstream.ErrConsumerNotFound) || errors.Is(infoErr, jetstream.ErrStreamNotFound) {
					return fmt.Errorf("cannot read the scan requests: %w", infoErr)
				}
			}
			// a terminal error closes the iterator, the next call reports it
			av.log.Error().Err(err).Msg("cannot read the scan requests")
			continue
		}
		if err := av.enqueue(ctx, scans, msg); err != nil {
			return err
		}
	}
}

// enqueue moves a virus scan request from the main event queue into the scan
// queue. The event is only acknowledged once the scan is queued, and queuing
// a redelivered event again has no effect within the duplicate window of the
// queue, unless NATS restarted after the scan was finished, see queue.Job. It
// returns an error when the scan queue can't be used anymore.
func (av Antivirus) enqueue(ctx context.Context, scans *queue.Queue, msg jetstream.Msg) error {
	job, ok, err := scanJob(msg.Data())
	switch {
	case err != nil:
		// a redelivery would fail the same way
		av.log.Error().Err(err).Msg("dropping a virus scan request that cannot be decoded")
		if err := msg.Term(); err != nil {
			av.log.Error().Err(err).Msg("cannot drop the virus scan request")
		}
		return nil
	case !ok:
		if err := msg.Ack(); err != nil {
			av.log.Error().Err(err).Msg("cannot acknowledge event")
		}
		return nil
	}

	ev := job.Event
	priority, err := scans.Enqueue(ctx, job, av.scanSize(ev.Filesize))
	if err != nil {
		av.log.Error().Err(err).Str("uploadid", ev.UploadID).Msg("cannot queue virus scan, retrying")
		if err := msg.NakWithDelay(retryDelay); err != nil {
			av.log.Error().Err(err).Str("uploadid", ev.UploadID).Msg("cannot release event")
		}
		if errors.Is(err, queue.ErrUnavailable) {
			return err
		}
		return nil
	}
	if err := msg.Ack(); err != nil {
		av.log.Error().Err(err).Str("uploadid", ev.UploadID).Msg("cannot acknowledge queued virus scan")
	}
	av.log.Debug().Str("uploadid", ev.UploadID).Str("priority", string(priority)).Msg("Queued virus scan.")
	return nil
}

// scanJob decodes an event of the main event queue into a scan job. It returns
// false for the events that don't request a virus scan.
func scanJob(data []byte) (queue.Job, bool, error) {
	var e raw.RawEvent
	if err := json.Unmarshal(data, &e); err != nil {
		return queue.Job{}, false, fmt.Errorf("decode the event: %w", err)
	}
	if e.Metadata[events.MetadatakeyEventType] != scanRequestType {
		return queue.Job{}, false, nil
	}
	var ev events.StartPostprocessingStep
	if err := json.Unmarshal(e.Payload, &ev); err != nil {
		return queue.Job{}, false, fmt.Errorf("decode the %s event: %w", scanRequestType, err)
	}
	if ev.StepToStart != events.PPStepAntivirus {
		return queue.Job{}, false, nil
	}
	return queue.Job{
		ID:          e.Metadata[events.MetadatakeyEventID],
		TraceParent: e.Metadata[events.MetadatakeyTraceParent],
		InitiatorID: e.Metadata[events.MetadatakeyInitiatorID],
		Event:       ev,
	}, true, nil
}

// processJob scans the file of a queued job and publishes the outcome. An error
// means that the outcome could not be published, and the scan is retried.
func (av Antivirus) processJob(ctx context.Context, job queue.Job, s events.Publisher) error {
	e := events.Event{TraceParent: job.TraceParent}
	ctx = ctxpkg.ContextSetInitiator(e.GetTraceContext(ctx), job.InitiatorID)
	ctx, span := av.tracerProvider.Tracer("antivirus").Start(ctx, "processJob")
	defer span.End()
	av.log.Info().Str("traceID", span.SpanContext().TraceID().String()).Msg("TraceID")

	ev := job.Event
	if av.config.DebugScanOutcome != "" {
		av.log.Warn().Str("antivir, clamav", ">>>>>>> ANTIVIRUS_DEBUG_SCAN_OUTCOME IS SET NO ACTUAL VIRUS SCAN IS PERFORMED!").Send()
		return av.publish(ctx, s, events.PostprocessingStepFinished{
			FinishedStep:  events.PPStepAntivirus,
			Outcome:       events.PostprocessingOutcome(av.config.DebugScanOutcome),
			UploadID:      ev.UploadID,
			ExecutingUser: ev.ExecutingUser,
			Filename:      ev.Filename,
			Result: events.VirusscanResult{
				Infected:    true,
				Description: "DEBUG: forced outcome",
				Scandate:    time.Now(),
				ResourceID:  ev.ResourceID,
			},
		})
	}

	av.log.Debug().Str("uploadid", ev.UploadID).Str("filename", ev.Filename).Msg("Starting virus scan.")

	var errmsg string
	start := time.Now()
	res, err := av.process(ev)
	if err != nil {
		errmsg = err.Error()
	}
	duration := time.Since(start)

	var outcome events.PostprocessingOutcome
	switch {
	case res.Infected:
		outcome = av.outcome
	case !res.Infected && err == nil:
		outcome = events.PPOutcomeContinue
	case err != nil:
		outcome = events.PPOutcomeRetry
	default:
		// Not sure what this is about. Abort.
		outcome = events.PPOutcomeAbort
	}

	av.log.Info().Str("uploadid", ev.UploadID).Interface("resourceID", ev.ResourceID).Str("virus", res.Description).Str("outcome", string(outcome)).Str("filename", ev.Filename).Str("user", ev.ExecutingUser.GetId().GetOpaqueId()).Bool("infected", res.Infected).Dur("duration", duration).Msg("File scanned")
	return av.publish(ctx, s, events.PostprocessingStepFinished{
		FinishedStep:  events.PPStepAntivirus,
		Outcome:       outcome,
		UploadID:      ev.UploadID,
		ExecutingUser: ev.ExecutingUser,
		Filename:      ev.Filename,
		Result: events.VirusscanResult{
			Infected:    res.Infected,
			Description: res.Description,
			Scandate:    time.Now(),
			ResourceID:  ev.ResourceID,
			ErrorMsg:    errmsg,
		},
	})
}

// publish publishes the outcome of a scan. It tries a few times, so that a
// short outage of the event system doesn't make the file scanned again.
func (av Antivirus) publish(ctx context.Context, s events.Publisher, ev events.PostprocessingStepFinished) error {
	var err error
	for attempt := range publishAttempts {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * retryDelay)
		}
		if err = events.Publish(ctx, s, ev); err == nil {
			return nil
		}
		av.log.Error().Err(err).Str("uploadid", ev.UploadID).Str("filename", ev.Filename).Int("attempt", attempt+1).Msg("cannot publish events")
		if errors.Is(err, nats.ErrConnectionClosed) {
			// a closed connection doesn't come back, the service has to be
			// restarted
			break
		}
	}
	return fmt.Errorf("cannot publish events: %w", err)
}

// scanSize returns how many bytes of a file of the given size the scanner reads.
func (av Antivirus) scanSize(filesize uint64) uint64 {
	switch {
	case av.maxScanSize == 0 || filesize <= av.maxScanSize:
		return filesize
	case av.config.MaxScanSizeMode == config.MaxScanSizeModeSkip:
		return 0
	default:
		return av.maxScanSize
	}
}

// process the scan
func (av Antivirus) process(ev events.StartPostprocessingStep) (scanners.Result, error) {
	if ev.Filesize == 0 {
		av.log.Info().Str("uploadid", ev.UploadID).Msg("Skipping file to be virus scanned, file size is 0.")
		return scanners.Result{ScanTime: time.Now()}, nil
	}

	filesize := av.scanSize(ev.Filesize)
	headers := make(map[string]string)
	switch {
	case filesize == 0:
		// skip the file if it is bigger than the max scan size
		av.log.Info().Str("uploadid", ev.UploadID).Uint64("filesize", ev.Filesize).
			Msg("Skipping file to be virus scanned, file size is bigger than max scan size.")
		return scanners.Result{ScanTime: time.Now()}, nil
	case filesize < ev.Filesize:
		// set the range header to only download the first maxScanSize bytes,
		// the scanner is informed that we are only scanning part of the file
		headers["Range"] = fmt.Sprintf("bytes=0-%d", filesize-1)
	}

	var err error
	var rrc io.ReadCloser

	switch ev.UploadID {
	default:
		rrc, err = av.downloadViaToken(ev.URL, headers)
	case "":
		rrc, err = av.downloadViaReva(ev.URL, ev.Token, ev.RevaToken, headers)
	}
	if err != nil {
		av.log.Error().Err(err).Str("uploadid", ev.UploadID).Msg("error downloading file")
		return scanners.Result{}, err
	}
	defer func() {
		_ = rrc.Close()
	}()

	av.log.Debug().Str("uploadid", ev.UploadID).Msg("Downloaded file successfully, starting virusscan")

	res, err := av.scanner.Scan(scanners.Input{Body: rrc, Size: int64(filesize), Url: ev.URL, Name: ev.Filename})
	if err != nil {
		av.log.Error().Err(err).Str("uploadid", ev.UploadID).Msg("error scanning file")
	}

	return res, err
}

// download will download the file
func (av Antivirus) downloadViaToken(url string, headers map[string]string) (io.ReadCloser, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	return av.doDownload(req, headers)
}

// download will download the file
func (av Antivirus) downloadViaReva(url string, dltoken string, revatoken string, headers map[string]string) (io.ReadCloser, error) {
	req, err := rhttp.NewRequest(ctxpkg.ContextSetToken(context.Background(), revatoken), http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Reva-Transfer", dltoken)

	return av.doDownload(req, headers)
}

func (av Antivirus) doDownload(req *http.Request, headers map[string]string) (io.ReadCloser, error) {
	for k, v := range headers {
		req.Header.Add(k, v)
	}

	res, err := av.client.Do(req)
	if err != nil {
		return nil, err
	}

	if !slices.Contains([]int{http.StatusOK, http.StatusPartialContent}, res.StatusCode) {
		_ = res.Body.Close()
		return nil, fmt.Errorf("unexpected status code from Download %v", res.StatusCode)
	}

	return res.Body, nil
}
