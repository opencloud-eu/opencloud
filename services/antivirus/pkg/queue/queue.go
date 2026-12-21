// Package queue orders the virus scans by uploader, so that a bulk upload
// doesn't hold back the files of the other users.
//
// The scan requests wait in a JetStream work queue with two lanes. Every user
// can have a few scans queued or running in the high-priority lane, further
// scans of the user and scans that read a lot of data wait in the low-priority
// lane. Workers take a scan from the low lane when the high lane is empty.
// While both lanes are busy, every tenth scan the workers that take low lane
// scans start is from the low lane, so that it isn't starved. A bulk upload
// therefore holds back the scans of another user by at most the few scans it
// has in the high lane.
//
// The user is part of the subject of every queued scan, so the number of scans
// a user has in the high lane is what JetStream reports for its subject. A
// scan leaves the queue when its worker acknowledges it, so there is no counter
// that could drift when a scan fails or a service crashes.
package queue

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	user "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"golang.org/x/sync/errgroup"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/antivirus/pkg/metrics"
)

// Priority is the lane a scan waits in.
type Priority string

const (
	// PriorityHigh is the lane for the first few scans of every user.
	PriorityHigh Priority = "high"
	// PriorityLow is the lane of the bulk uploads.
	PriorityLow Priority = "low"
)

const (
	// StreamName is the name of the JetStream stream that holds the queued scans.
	StreamName = "antivirus-queue"

	// DuplicateWindow is how long the queue remembers the ID of a queued scan
	// request and drops a redelivery of it, see Job.ID. It is much longer
	// than the ack wait of the scan requests, as a redelivered request can
	// wait behind other requests before it is queued.
	DuplicateWindow = 30 * time.Minute

	subjectPrefix  = "antivirus.queue"
	defaultAckWait = time.Minute
	// a worker extends the lease of its scan this many times per ack wait
	heartbeatsPerAckWait = 3
	// idleWait is how long an idle worker waits for a high-priority scan before
	// it looks at the low lane again.
	idleWait = time.Second
	// lowLaneInterval makes the workers that take low-priority scans take
	// every lowLaneInterval-th scan from the low lane, if a scan waits there.
	lowLaneInterval = 10
	retryDelay      = time.Second
	// maxRetryDelay is the longest delay before a failed scan is retried.
	maxRetryDelay   = time.Minute
	backlogInterval = 5 * time.Second
)

// ErrUnavailable is wrapped by the errors of Enqueue and Run when the queue
// can't be used anymore: its stream or a consumer was deleted, e.g. by an
// administrator or because NATS lost its JetStream state, or the connection to
// NATS is closed for good. New creates them again.
var ErrUnavailable = errors.New("the scan queue is unavailable")

// Job is a queued scan request.
type Job struct {
	// ID is the ID of the event the job was created from. Within the duplicate
	// window, a job is only queued once per ID, so a redelivered event doesn't
	// cause a second scan. NATS forgets the IDs of finished scans when it
	// restarts, as it rebuilds its duplicate map only from the messages still
	// in the stream, so a redelivery after a restart of NATS can be scanned a
	// second time.
	ID          string                         `json:"id"`
	TraceParent string                         `json:"traceparent,omitempty"`
	InitiatorID string                         `json:"initiatorid,omitempty"`
	Event       events.StartPostprocessingStep `json:"event"`
}

// Handler scans a job. When it returns an error, the job is retried, after a
// delay that grows with every failed attempt. An error that wraps
// nats.ErrConnectionClosed also stops the workers and Run returns it, as the
// handler can't recover from it.
type Handler func(ctx context.Context, job Job) error

// Options configures a Queue.
type Options struct {
	// Prioritize enables the priority lanes. If false, every scan waits in the
	// high-priority lane, in the order of its upload.
	Prioritize bool
	// MaxHighScans is the number of scans a user can have queued or running in
	// the high-priority lane, at least 1. The further scans of the user go to
	// the low-priority lane.
	MaxHighScans int
	// LargeScanSize sends the scans that read more bytes than this to the
	// low-priority lane, 0 disables it. These scans don't count towards
	// MaxHighScans.
	LargeScanSize uint64
	// Replicas of the stream in a clustered NATS, at least 1.
	Replicas int
	// AckWait is how long a worker can hold a scan without extending its lease
	// before NATS hands it to another worker. Defaults to one minute.
	AckWait time.Duration
}

// Queue is the priority queue of the virus scans.
type Queue struct {
	js      jetstream.JetStream
	stream  jetstream.Stream
	high    jetstream.Consumer
	low     jetstream.Consumer
	opts    Options
	log     log.Logger
	metrics *metrics.Metrics
	// started counts the scans started by the workers that take low-priority
	// scans.
	started atomic.Uint64
	// lastQueued is when the last scan was queued before New.
	lastQueued time.Time
}

// New creates or updates the stream and the consumers of the queue.
func New(ctx context.Context, js jetstream.JetStream, opts Options, logger log.Logger, m *metrics.Metrics) (*Queue, error) {
	if opts.AckWait <= 0 {
		opts.AckWait = defaultAckWait
	}
	// The stream has no MaxAge: a queued scan only leaves the queue when it is
	// finished, a waiting upload would otherwise stay in processing.
	stream, err := js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:        StreamName,
		Description: "Virus scans waiting for the antivirus service",
		Subjects:    []string{subjectPrefix + ".>"},
		Retention:   jetstream.WorkQueuePolicy,
		Storage:     jetstream.FileStorage,
		Replicas:    max(opts.Replicas, 1),
		Duplicates:  DuplicateWindow,
	})
	if err != nil {
		return nil, fmt.Errorf("create the scan queue: %w", err)
	}

	high, err := newConsumer(ctx, stream, PriorityHigh, opts.AckWait)
	if err != nil {
		return nil, err
	}
	low, err := newConsumer(ctx, stream, PriorityLow, opts.AckWait)
	if err != nil {
		return nil, err
	}
	q := &Queue{js: js, stream: stream, high: high, low: low, opts: opts, log: logger, metrics: m}
	// the stream keeps the time of its last message also when it is empty
	if state := stream.CachedInfo().State; state.LastSeq > 0 {
		q.lastQueued = state.LastTime
	}
	return q, nil
}

// LastQueued returns when the last scan was queued before New, or the zero
// time if no scan was ever queued, e.g. because New created the stream.
func (q *Queue) LastQueued() time.Time {
	return q.lastQueued
}

// Enqueue queues a scan that reads scanSize bytes and returns its priority.
func (q *Queue) Enqueue(ctx context.Context, job Job, scanSize uint64) (Priority, error) {
	p, err := q.enqueue(ctx, job, scanSize)
	if err != nil {
		if lost := q.lost(ctx); lost != nil {
			return "", lost
		}
		return "", err
	}
	return p, nil
}

// Run scans the queued jobs with the given number of workers until ctx is
// done, and returns after the started scans are finished. The first reserved
// workers only take high-priority scans, at least one worker also takes
// low-priority scans. When the queue can't be used anymore, the workers stop
// and Run returns an error that wraps ErrUnavailable, and when the handler
// returns an error it can't recover from, Run returns that one.
func (q *Queue) Run(ctx context.Context, workers, reserved int, handle Handler) error {
	reserved = min(reserved, workers-1)

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		q.reportBacklog(ctx)
		return nil
	})
	for i := range workers {
		highOnly := i < reserved
		g.Go(func() error {
			for ctx.Err() == nil {
				msg, p, err := q.next(ctx, highOnly)
				if err != nil {
					if ctx.Err() != nil {
						continue
					}
					if lost := q.lost(ctx); lost != nil {
						return lost
					}
					q.log.Error().Err(err).Msg("cannot fetch a scan from the queue")
					sleep(ctx, retryDelay)
					continue
				}
				// a started scan is finished even when the service stops, a
				// repeated scan would be more expensive
				if err := q.process(context.WithoutCancel(ctx), msg, p, handle); err != nil {
					return err
				}
			}
			return nil
		})
	}
	return g.Wait()
}

// lost returns an error that wraps ErrUnavailable if the queue can't be used
// anymore. Retrying doesn't help then, only creating the queue again.
func (q *Queue) lost(ctx context.Context) error {
	for _, c := range []jetstream.Consumer{q.high, q.low} {
		_, err := c.Info(ctx)
		if errors.Is(err, jetstream.ErrStreamNotFound) || errors.Is(err, jetstream.ErrConsumerNotFound) || errors.Is(err, nats.ErrConnectionClosed) {
			return fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
	}
	return nil
}

func (q *Queue) enqueue(ctx context.Context, job Job, scanSize uint64) (Priority, error) {
	uploader := userToken(job.Event.ExecutingUser)
	p, err := q.priority(ctx, uploader, scanSize)
	if err != nil {
		return "", err
	}

	data, err := json.Marshal(job)
	if err != nil {
		return "", fmt.Errorf("encode the scan job: %w", err)
	}
	var opts []jetstream.PublishOpt
	if job.ID != "" {
		opts = append(opts, jetstream.WithMsgID(job.ID))
	}
	ack, err := q.js.Publish(ctx, subjectPrefix+"."+uploader+"."+string(p), data, opts...)
	if err != nil {
		return "", fmt.Errorf("queue the scan: %w", err)
	}
	if !ack.Duplicate {
		q.metrics.ScansQueued.WithLabelValues(string(p)).Inc()
	}
	return p, nil
}

func (q *Queue) priority(ctx context.Context, uploader string, scanSize uint64) (Priority, error) {
	if !q.opts.Prioritize {
		return PriorityHigh, nil
	}
	if q.opts.LargeScanSize > 0 && scanSize > q.opts.LargeScanSize {
		return PriorityLow, nil
	}
	high, err := q.highScans(ctx, uploader)
	if err != nil {
		return "", err
	}
	if limit := q.opts.MaxHighScans; limit < 1 || high >= uint64(limit) {
		return PriorityLow, nil
	}
	return PriorityHigh, nil
}

// highScans returns the number of scans the uploader has queued or running in
// the high-priority lane. A running scan stays in the stream until it is
// acknowledged.
func (q *Queue) highScans(ctx context.Context, uploader string) (uint64, error) {
	subject := subjectPrefix + "." + uploader + "." + string(PriorityHigh)
	info, err := q.stream.Info(ctx, jetstream.WithSubjectFilter(subject))
	if err != nil {
		return 0, fmt.Errorf("count the high-priority scans of the user: %w", err)
	}
	return info.State.Subjects[subject], nil
}

// next claims the next scan: a high-priority one if there is any, otherwise a
// low-priority one unless highOnly is set. Every lowLaneInterval-th scan of
// the workers without highOnly is a low-priority one if there is any, so that
// steady high-priority scans don't hold back the low lane forever. It blocks
// until there is a scan or ctx is done. A scan is only claimed when the worker
// starts it right away, so no claimed scan waits in a buffer while its lease
// runs out.
func (q *Queue) next(ctx context.Context, highOnly bool) (jetstream.Msg, Priority, error) {
	var wait time.Duration
	if highOnly {
		wait = idleWait
	} else if q.started.Add(1)%lowLaneInterval == 0 {
		msg, ok, err := claim(ctx, q.low, 0)
		if err != nil || ok {
			return msg, PriorityLow, err
		}
	}
	for {
		msg, ok, err := claim(ctx, q.high, wait)
		if err != nil || ok {
			return msg, PriorityHigh, err
		}
		if !highOnly {
			msg, ok, err = claim(ctx, q.low, 0)
			if err != nil || ok {
				return msg, PriorityLow, err
			}
		}
		// both lanes are empty, wait for a high-priority scan from now on
		wait = idleWait
	}
}

// process scans the job of the message. It returns the error of the handler
// if the handler can't recover from it.
func (q *Queue) process(ctx context.Context, msg jetstream.Msg, p Priority, handle Handler) error {
	var job Job
	if err := json.Unmarshal(msg.Data(), &job); err != nil {
		q.log.Error().Err(err).Str("subject", msg.Subject()).Msg("dropping a malformed scan job")
		if err := msg.Term(); err != nil {
			q.log.Error().Err(err).Msg("cannot drop the malformed scan job")
		}
		return nil
	}
	var attempt uint64
	if md, err := msg.Metadata(); err == nil {
		q.metrics.ScanWait.WithLabelValues(string(p)).Observe(time.Since(md.Timestamp).Seconds())
		attempt = md.NumDelivered
	}

	stop := keepAlive(msg, q.opts.AckWait/heartbeatsPerAckWait, q.log)
	err := handle(ctx, job)
	stop()

	if err != nil {
		q.log.Error().Err(err).Str("jobID", job.ID).Uint64("attempt", attempt).Msg("the scan failed and is retried")
		if err := msg.NakWithDelay(retryAfter(attempt)); err != nil {
			q.log.Error().Err(err).Str("jobID", job.ID).Msg("cannot release the failed scan")
		}
		if errors.Is(err, nats.ErrConnectionClosed) {
			return fmt.Errorf("the scan of job %s failed: %w", job.ID, err)
		}
		return nil
	}
	if err := msg.Ack(); err != nil {
		// NATS hands the scan to a worker again when the lease runs out
		q.log.Error().Err(err).Str("jobID", job.ID).Msg("cannot acknowledge the finished scan")
	}
	return nil
}

// retryAfter returns the delay before a scan is retried that failed in the
// given attempt. It doubles with every attempt up to maxRetryDelay, so that a
// scan that keeps failing, e.g. because its outcome can't be published, isn't
// repeated every second.
func retryAfter(attempt uint64) time.Duration {
	delay := retryDelay
	for i := uint64(1); i < attempt && delay < maxRetryDelay; i++ {
		delay *= 2
	}
	return min(delay, maxRetryDelay)
}

func (q *Queue) reportBacklog(ctx context.Context) {
	t := time.NewTicker(backlogInterval)
	defer t.Stop()
	for {
		for p, c := range map[Priority]jetstream.Consumer{PriorityHigh: q.high, PriorityLow: q.low} {
			if info, err := c.Info(ctx); err == nil {
				q.metrics.ScansWaiting.WithLabelValues(string(p)).Set(float64(info.NumPending))
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func newConsumer(ctx context.Context, stream jetstream.Stream, p Priority, ackWait time.Duration) (jetstream.Consumer, error) {
	c, err := stream.CreateOrUpdateConsumer(ctx, jetstream.ConsumerConfig{
		Durable:       "antivirus-" + string(p),
		Description:   "The " + string(p) + "-priority virus scans",
		FilterSubject: subjectPrefix + ".*." + string(p),
		AckPolicy:     jetstream.AckExplicitPolicy,
		AckWait:       ackWait,
	})
	if err != nil {
		return nil, fmt.Errorf("create the %s-priority scan consumer: %w", p, err)
	}
	return c, nil
}

// claim fetches the next message of the consumer. With a zero wait it only
// returns a message that is available right now.
func claim(ctx context.Context, c jetstream.Consumer, wait time.Duration) (jetstream.Msg, bool, error) {
	if wait <= 0 {
		batch, err := c.FetchNoWait(1)
		if err != nil {
			return nil, false, err
		}
		msg, ok := <-batch.Messages()
		if !ok {
			return nil, false, batch.Error()
		}
		return msg, true, nil
	}

	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	msg, err := c.Next(jetstream.FetchContext(waitCtx))
	switch {
	case err == nil:
		return msg, true, nil
	case ctx.Err() == nil && (errors.Is(err, nats.ErrTimeout) || errors.Is(err, context.DeadlineExceeded)):
		return nil, false, nil
	default:
		return nil, false, err
	}
}

// keepAlive extends the lease of the message every interval until the
// returned function is called, so that a long scan isn't handed to a second
// worker.
func keepAlive(msg jetstream.Msg, interval time.Duration, logger log.Logger) func() {
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if err := msg.InProgress(); err != nil {
					logger.Warn().Err(err).Msg("cannot extend the lease of the scan")
				}
			}
		}
	})
	return func() {
		close(done)
		wg.Wait()
	}
}

// userToken identifies the user in the subject of a queued scan. The hash
// keeps the user IDs out of the subjects, which may only contain some
// characters. Scans without a user share one token.
func userToken(u *user.User) string {
	sum := sha256.Sum256([]byte(u.GetId().GetIdp() + "\x00" + u.GetId().GetOpaqueId()))
	return hex.EncodeToString(sum[:])
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
