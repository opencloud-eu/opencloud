package queue

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	user "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/antivirus/pkg/metrics"
)

func newTestQueue(t *testing.T, opts Options) *Queue {
	t.Helper()
	srv, err := server.NewServer(&server.Options{
		Host:      "127.0.0.1",
		Port:      server.RANDOM_PORT,
		JetStream: true,
		StoreDir:  t.TempDir(),
		NoLog:     true,
		NoSigs:    true,
	})
	require.NoError(t, err)
	go srv.Start()
	t.Cleanup(srv.Shutdown)
	require.True(t, srv.ReadyForConnections(10*time.Second))

	nc, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := jetstream.New(nc)
	require.NoError(t, err)

	q, err := New(t.Context(), js, opts, log.NopLogger(), metrics.New())
	require.NoError(t, err)
	return q
}

func scanJob(id, userID string) Job {
	return Job{
		ID: id,
		Event: events.StartPostprocessingStep{
			UploadID:      id,
			ExecutingUser: &user.User{Id: &user.UserId{Idp: "https://idp.example.org", OpaqueId: userID}},
			StepToStart:   events.PPStepAntivirus,
		},
	}
}

func enqueue(t *testing.T, q *Queue, job Job, scanSize uint64) Priority {
	t.Helper()
	p, err := q.Enqueue(t.Context(), job, scanSize)
	require.NoError(t, err)
	return p
}

// run processes the queue until the test ends.
func run(t *testing.T, q *Queue, workers, reserved int, handle Handler) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		assert.NoError(t, q.Run(ctx, workers, reserved, handle))
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
}

// recorder records the IDs of the scanned jobs in their order.
type recorder struct {
	mu  sync.Mutex
	ids []string
}

func (r *recorder) handle(_ context.Context, job Job) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ids = append(r.ids, job.ID)
	return nil
}

func (r *recorder) scanned() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.ids...)
}

// gate holds scans back until it is opened. Register its open as a cleanup
// after calling run, so that a failing test doesn't wait forever for a scan
// that is held back: the cleanups run in reverse order.
type gate struct {
	ch   chan struct{}
	once sync.Once
}

func newGate() *gate { return &gate{ch: make(chan struct{})} }

func (g *gate) wait() { <-g.ch }

func (g *gate) open() { g.once.Do(func() { close(g.ch) }) }

// waitStarted returns the ID of the next scan that started.
func waitStarted(t *testing.T, started <-chan string) string {
	t.Helper()
	select {
	case id := <-started:
		return id
	case <-time.After(10 * time.Second):
		t.Fatal("no scan started")
		return ""
	}
}

func queuedMessages(t *testing.T, q *Queue) uint64 {
	t.Helper()
	info, err := q.stream.Info(t.Context())
	require.NoError(t, err)
	return info.State.Msgs
}

func TestBulkUploaderGoesToTheLowLane(t *testing.T) {
	q := newTestQueue(t, Options{Prioritize: true, MaxHighScans: 3})

	var got []Priority
	for i := range 6 {
		got = append(got, enqueue(t, q, scanJob("bulk-"+strconv.Itoa(i), "bulk"), 1))
	}
	assert.Equal(t, []Priority{PriorityHigh, PriorityHigh, PriorityHigh, PriorityLow, PriorityLow, PriorityLow}, got)
	assert.Equal(t, PriorityHigh, enqueue(t, q, scanJob("light", "light"), 1), "another user is not affected by the bulk upload")
}

func TestLightUserIsScannedBeforeTheBulkBacklog(t *testing.T) {
	q := newTestQueue(t, Options{Prioritize: true, MaxHighScans: 2})
	for i := range 10 {
		enqueue(t, q, scanJob("bulk-"+strconv.Itoa(i), "bulk"), 1)
	}
	enqueue(t, q, scanJob("light", "light"), 1)

	var r recorder
	run(t, q, 1, 0, r.handle)

	require.Eventually(t, func() bool { return len(r.scanned()) == 11 }, 10*time.Second, 10*time.Millisecond)
	assert.Equal(t, []string{
		"bulk-0", "bulk-1", "light",
		"bulk-2", "bulk-3", "bulk-4", "bulk-5", "bulk-6", "bulk-7", "bulk-8", "bulk-9",
	}, r.scanned())
	require.Eventually(t, func() bool { return queuedMessages(t, q) == 0 }, 5*time.Second, 10*time.Millisecond)
}

func TestLowLaneIsScannedWhileOtherUsersKeepTheHighLaneBusy(t *testing.T) {
	q := newTestQueue(t, Options{Prioritize: true, MaxHighScans: 1})
	require.Equal(t, PriorityHigh, enqueue(t, q, scanJob("bulk-0", "bulk"), 1))
	require.Equal(t, PriorityLow, enqueue(t, q, scanJob("bulk-1", "bulk"), 1))
	for i := range 2 * lowLaneInterval {
		require.Equal(t, PriorityHigh, enqueue(t, q, scanJob("light-"+strconv.Itoa(i), "light-"+strconv.Itoa(i)), 1))
	}

	var r recorder
	run(t, q, 1, 0, r.handle)

	require.Eventually(t, func() bool { return len(r.scanned()) == 2*lowLaneInterval+2 }, 10*time.Second, 10*time.Millisecond)
	assert.Equal(t, lowLaneInterval-1, slices.Index(r.scanned(), "bulk-1"),
		"the worker takes the low-priority scan at its turn, although high-priority scans wait")
}

func TestQueuedScansDoNotExpire(t *testing.T) {
	q := newTestQueue(t, Options{Prioritize: true, MaxHighScans: 1})
	info, err := q.stream.Info(t.Context())
	require.NoError(t, err)
	assert.Zero(t, info.Config.MaxAge, "a scan that waits long must not be deleted, its upload would stay in processing")
}

func TestRunningScanUsesItsSlotUntilItIsFinished(t *testing.T) {
	q := newTestQueue(t, Options{Prioritize: true, MaxHighScans: 1})
	started := make(chan string, 2)
	g := newGate()
	run(t, q, 1, 0, func(_ context.Context, job Job) error {
		started <- job.ID
		g.wait()
		return nil
	})
	t.Cleanup(g.open)

	require.Equal(t, PriorityHigh, enqueue(t, q, scanJob("first", "u"), 1))
	require.Equal(t, "first", waitStarted(t, started))
	assert.Equal(t, PriorityLow, enqueue(t, q, scanJob("second", "u"), 1), "the running scan uses the slot of the user")

	g.open()
	require.Equal(t, "second", waitStarted(t, started))
	require.Eventually(t, func() bool { return queuedMessages(t, q) == 0 }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, PriorityHigh, enqueue(t, q, scanJob("third", "u"), 1), "the finished scan frees the slot")
}

func TestBacklogInTheLowLaneDoesNotDemoteTheUser(t *testing.T) {
	q := newTestQueue(t, Options{Prioritize: true, MaxHighScans: 2})
	var got []Priority
	for i := range 5 {
		got = append(got, enqueue(t, q, scanJob("u-"+strconv.Itoa(i), "u"), 1))
	}
	require.Equal(t, []Priority{PriorityHigh, PriorityHigh, PriorityLow, PriorityLow, PriorityLow}, got)

	started := make(chan string, 5)
	g := newGate()
	run(t, q, 1, 0, func(_ context.Context, job Job) error {
		started <- job.ID
		if job.ID == "u-2" {
			g.wait() // the low-priority backlog waits, e.g. behind another bulk upload
		}
		return nil
	})
	t.Cleanup(g.open)
	require.Equal(t, []string{"u-0", "u-1", "u-2"}, []string{waitStarted(t, started), waitStarted(t, started), waitStarted(t, started)})
	require.Eventually(t, func() bool {
		n, err := q.highScans(t.Context(), userToken(scanJob("", "u").Event.ExecutingUser))
		return err == nil && n == 0
	}, 5*time.Second, 10*time.Millisecond)

	assert.Equal(t, PriorityHigh, enqueue(t, q, scanJob("document", "u"), 1),
		"a document saved while older scans of the user wait in the low lane is scanned right away")
	g.open()
}

func TestLargeScansDoNotUseTheSlotsOfTheUser(t *testing.T) {
	q := newTestQueue(t, Options{Prioritize: true, MaxHighScans: 1, LargeScanSize: 100})
	for i := range 3 {
		require.Equal(t, PriorityLow, enqueue(t, q, scanJob("video-"+strconv.Itoa(i), "u"), 101))
	}
	assert.Equal(t, PriorityHigh, enqueue(t, q, scanJob("document", "u"), 1))
}

func TestLargeScanGoesToTheLowLane(t *testing.T) {
	q := newTestQueue(t, Options{Prioritize: true, MaxHighScans: 10, LargeScanSize: 100})
	assert.Equal(t, PriorityHigh, enqueue(t, q, scanJob("small", "u"), 100))
	assert.Equal(t, PriorityLow, enqueue(t, q, scanJob("large", "u"), 101))
}

func TestWithoutPriorityEveryScanUsesTheHighLane(t *testing.T) {
	q := newTestQueue(t, Options{Prioritize: false, MaxHighScans: 1, LargeScanSize: 1})
	for i := range 3 {
		assert.Equal(t, PriorityHigh, enqueue(t, q, scanJob(strconv.Itoa(i), "u"), 1000))
	}
}

func TestLastQueued(t *testing.T) {
	q := newTestQueue(t, Options{Prioritize: true, MaxHighScans: 10})
	assert.Zero(t, q.LastQueued(), "the new stream never had a scan")

	enqueue(t, q, scanJob("job", "u"), 1)
	var r recorder
	run(t, q, 1, 0, r.handle)
	require.Eventually(t, func() bool { return queuedMessages(t, q) == 0 }, 5*time.Second, 10*time.Millisecond)

	again, err := New(t.Context(), q.js, Options{Prioritize: true, MaxHighScans: 10}, log.NopLogger(), metrics.New())
	require.NoError(t, err)
	info, err := q.stream.Info(t.Context())
	require.NoError(t, err)
	assert.Equal(t, info.State.LastTime, again.LastQueued(), "the stream remembers the last scan when it is empty")
}

func TestRedeliveredEventIsQueuedOnce(t *testing.T) {
	q := newTestQueue(t, Options{Prioritize: true, MaxHighScans: 10})
	enqueue(t, q, scanJob("event-id", "u"), 1)
	enqueue(t, q, scanJob("event-id", "u"), 1)
	assert.Equal(t, uint64(1), queuedMessages(t, q))
}

func TestReservedWorkerOnlyTakesHighPriorityScans(t *testing.T) {
	q := newTestQueue(t, Options{Prioritize: true, MaxHighScans: 10, LargeScanSize: 1})
	started := make(chan string, 3)
	g := newGate()
	run(t, q, 2, 1, func(_ context.Context, job Job) error {
		started <- job.ID
		g.wait()
		return nil
	})
	t.Cleanup(g.open)

	require.Equal(t, PriorityLow, enqueue(t, q, scanJob("bulk-0", "bulk"), 2))
	require.Equal(t, PriorityLow, enqueue(t, q, scanJob("bulk-1", "bulk"), 2))
	require.Equal(t, "bulk-0", waitStarted(t, started))
	select {
	case id := <-started:
		t.Fatalf("the reserved worker started the low-priority scan %s", id)
	case <-time.After(2 * idleWait):
	}

	require.Equal(t, PriorityHigh, enqueue(t, q, scanJob("light", "light"), 1))
	select {
	case id := <-started:
		assert.Equal(t, "light", id, "the reserved worker scans the high-priority file while the bulk scan runs")
	case <-time.After(5 * time.Second):
		t.Fatal("the high-priority scan waited for the bulk scan")
	}

	g.open()
	require.Equal(t, "bulk-1", waitStarted(t, started))
}

func TestFailedScanIsRetried(t *testing.T) {
	q := newTestQueue(t, Options{Prioritize: true, MaxHighScans: 10})
	var mu sync.Mutex
	attempts := 0
	run(t, q, 1, 0, func(context.Context, Job) error {
		mu.Lock()
		defer mu.Unlock()
		attempts++
		if attempts == 1 {
			return errors.New("cannot publish the outcome")
		}
		return nil
	})

	enqueue(t, q, scanJob("job", "u"), 1)
	require.Eventually(t, func() bool { return queuedMessages(t, q) == 0 }, 10*time.Second, 10*time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 2, attempts)
}

func TestScanThatKeepsFailingIsRetriedLessOften(t *testing.T) {
	q := newTestQueue(t, Options{Prioritize: true, MaxHighScans: 10})
	var mu sync.Mutex
	var attempts []time.Time
	run(t, q, 1, 0, func(context.Context, Job) error {
		mu.Lock()
		defer mu.Unlock()
		attempts = append(attempts, time.Now())
		if len(attempts) < 3 {
			return errors.New("cannot publish the outcome")
		}
		return nil
	})

	enqueue(t, q, scanJob("job", "u"), 1)
	require.Eventually(t, func() bool { return queuedMessages(t, q) == 0 }, 10*time.Second, 10*time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, attempts, 3)
	assert.GreaterOrEqual(t, attempts[2].Sub(attempts[1]), 2*retryDelay-100*time.Millisecond,
		"the second retry waits longer than the first one")
}

func TestRetryAfter(t *testing.T) {
	assert.Equal(t, retryDelay, retryAfter(0))
	assert.Equal(t, retryDelay, retryAfter(1))
	assert.Equal(t, 2*retryDelay, retryAfter(2))
	assert.Equal(t, 4*retryDelay, retryAfter(3))
	assert.Equal(t, maxRetryDelay, retryAfter(10))
	assert.Equal(t, maxRetryDelay, retryAfter(math.MaxUint64))
}

func TestRunFailsWhenTheHandlerCannotRecover(t *testing.T) {
	q := newTestQueue(t, Options{Prioritize: true, MaxHighScans: 10})
	enqueue(t, q, scanJob("job", "u"), 1)
	done := make(chan error, 1)
	go func() {
		done <- q.Run(t.Context(), 2, 0, func(context.Context, Job) error {
			return fmt.Errorf("cannot publish events: %w", nats.ErrConnectionClosed)
		})
	}()

	select {
	case err := <-done:
		assert.ErrorIs(t, err, nats.ErrConnectionClosed, "the service is restarted with a new connection")
	case <-time.After(10 * time.Second):
		t.Fatal("the workers kept running")
	}
	assert.Equal(t, uint64(1), queuedMessages(t, q), "the scan is retried")
}

func TestLongScanKeepsItsLease(t *testing.T) {
	q := newTestQueue(t, Options{Prioritize: true, MaxHighScans: 10, AckWait: time.Second})
	var r recorder
	run(t, q, 2, 0, func(ctx context.Context, job Job) error {
		time.Sleep(3 * time.Second)
		return r.handle(ctx, job)
	})

	enqueue(t, q, scanJob("job", "u"), 1)
	require.Eventually(t, func() bool { return queuedMessages(t, q) == 0 }, 10*time.Second, 10*time.Millisecond)
	assert.Equal(t, []string{"job"}, r.scanned(), "the scan was not handed to the second worker")
}

func TestMalformedJobIsDropped(t *testing.T) {
	q := newTestQueue(t, Options{Prioritize: true, MaxHighScans: 10})
	_, err := q.js.Publish(t.Context(), subjectPrefix+"."+userToken(nil)+"."+string(PriorityHigh), []byte("not a job"))
	require.NoError(t, err)

	var r recorder
	run(t, q, 1, 0, r.handle)
	require.Eventually(t, func() bool { return queuedMessages(t, q) == 0 }, 5*time.Second, 10*time.Millisecond)
	assert.Empty(t, r.scanned())
}

func TestRunFailsWhenTheQueueIsDeleted(t *testing.T) {
	tests := []struct {
		name   string
		delete func(q *Queue) error
	}{
		{name: "stream", delete: func(q *Queue) error { return q.js.DeleteStream(context.Background(), StreamName) }},
		{name: "high-priority consumer", delete: func(q *Queue) error {
			return q.stream.DeleteConsumer(context.Background(), "antivirus-"+string(PriorityHigh))
		}},
		{name: "low-priority consumer", delete: func(q *Queue) error {
			return q.stream.DeleteConsumer(context.Background(), "antivirus-"+string(PriorityLow))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := newTestQueue(t, Options{Prioritize: true, MaxHighScans: 10})
			var r recorder
			done := make(chan error, 1)
			go func() { done <- q.Run(t.Context(), 2, 1, r.handle) }()

			require.NoError(t, tt.delete(q))
			select {
			case err := <-done:
				assert.ErrorIs(t, err, ErrUnavailable, "the service is restarted and creates the queue again")
			case <-time.After(10 * time.Second):
				t.Fatal("the workers did not notice the deleted queue")
			}
		})
	}
}

func TestEnqueueFailsWhenTheQueueIsDeleted(t *testing.T) {
	for _, prioritize := range []bool{true, false} {
		q := newTestQueue(t, Options{Prioritize: prioritize, MaxHighScans: 10})
		require.NoError(t, q.js.DeleteStream(t.Context(), StreamName))
		_, err := q.Enqueue(t.Context(), scanJob("job", "u"), 1)
		assert.ErrorIs(t, err, ErrUnavailable, "prioritize: %v", prioritize)
	}
}

func TestUserToken(t *testing.T) {
	alice := &user.User{Id: &user.UserId{Idp: "https://idp.example.org", OpaqueId: "alice"}}
	bob := &user.User{Id: &user.UserId{Idp: "https://idp.example.org", OpaqueId: "bob"}}

	assert.Equal(t, userToken(alice), userToken(&user.User{Id: &user.UserId{Idp: "https://idp.example.org", OpaqueId: "alice"}}))
	assert.NotEqual(t, userToken(alice), userToken(bob))
	assert.Equal(t, userToken(nil), userToken(&user.User{}), "scans without a user share one token")
	assert.Regexp(t, "^[0-9a-f]{64}$", userToken(alice), "the token is a valid subject token")
}
