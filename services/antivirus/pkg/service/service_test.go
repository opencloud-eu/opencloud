package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	user "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/events/stream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	microevents "go-micro.dev/v4/events"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/antivirus/pkg/config"
	"github.com/opencloud-eu/opencloud/services/antivirus/pkg/config/defaults"
	"github.com/opencloud-eu/opencloud/services/antivirus/pkg/metrics"
	"github.com/opencloud-eu/opencloud/services/antivirus/pkg/queue"
	"github.com/opencloud-eu/opencloud/services/antivirus/pkg/scanners"
)

// fakeScanner reports every file as clean and remembers what it scanned.
type fakeScanner struct {
	scanned chan string
}

func (s fakeScanner) Scan(in scanners.Input) (scanners.Result, error) {
	body, err := io.ReadAll(in.Body)
	if err != nil {
		return scanners.Result{}, err
	}
	s.scanned <- string(body)
	return scanners.Result{ScanTime: time.Now()}, nil
}

// natsServer is a NATS server with JetStream that runs until the test ends.
type natsServer struct {
	t    *testing.T
	port int
	dir  string
	srv  *server.Server
}

func runNATS(t *testing.T) *natsServer {
	t.Helper()
	n := &natsServer{t: t, port: server.RANDOM_PORT, dir: t.TempDir()}
	n.start()
	// a restarted server uses the same port, so that the clients reconnect
	n.port = n.srv.Addr().(*net.TCPAddr).Port
	return n
}

func (n *natsServer) start() {
	n.t.Helper()
	srv, err := server.NewServer(&server.Options{
		Host:      "127.0.0.1",
		Port:      n.port,
		JetStream: true,
		StoreDir:  n.dir,
		NoLog:     true,
		NoSigs:    true,
	})
	require.NoError(n.t, err)
	go srv.Start()
	n.t.Cleanup(srv.Shutdown)
	require.True(n.t, srv.ReadyForConnections(10*time.Second))
	n.srv = srv
}

// restart stops the server and starts it again with its state. The clients
// reconnect after their reconnect wait of two seconds.
func (n *natsServer) restart() {
	n.t.Helper()
	n.srv.Shutdown()
	n.srv.WaitForShutdown()
	n.start()
}

func (n *natsServer) endpoint() string {
	return n.srv.Addr().String()
}

func startNATS(t *testing.T) string {
	t.Helper()
	return runNATS(t).endpoint()
}

// fileServer serves the path of a request as the content of the file.
func fileServer(t *testing.T) *httptest.Server {
	t.Helper()
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.URL.Path)
	}))
	t.Cleanup(files.Close)
	return files
}

func newTestService(t *testing.T, endpoint string) (Antivirus, fakeScanner) {
	t.Helper()
	cfg := defaults.FullDefaultConfig()
	cfg.Events.Endpoint = endpoint
	cfg.Workers = 2
	cfg.Scanner.Type = config.ScannerTypeICap
	av, err := NewAntivirus(cfg, log.NopLogger(), noop.NewTracerProvider())
	require.NoError(t, err)
	scanner := fakeScanner{scanned: make(chan string, 10)}
	av.scanner = scanner
	// notice a deleted consumer of the scan requests quickly
	av.pullExpiry = 2 * time.Second
	return av, scanner
}

// runService runs the service until the test ends, and returns the channel
// that receives the error of Run.
func runService(t *testing.T, av Antivirus) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- av.Run() }()
	t.Cleanup(av.Close)
	return done
}

func waitForError(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(15 * time.Second):
		t.Fatal("the service kept running")
		return nil
	}
}

// startService runs the service until the test ends, and checks that it stops
// without an error.
func startService(t *testing.T, endpoint string) fakeScanner {
	t.Helper()
	av, scanner := newTestService(t, endpoint)
	done := make(chan error, 1)
	go func() { done <- av.Run() }()
	t.Cleanup(func() {
		av.Close()
		select {
		case err := <-done:
			assert.NoError(t, err)
		case <-time.After(10 * time.Second):
			t.Error("the service did not stop")
		}
	})
	return scanner
}

func jetStream(t *testing.T, endpoint string) jetstream.JetStream {
	t.Helper()
	nc, err := nats.Connect(endpoint)
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := jetstream.New(nc)
	require.NoError(t, err)
	return js
}

func waitForConsumer(t *testing.T, js jetstream.JetStream, name string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, err := js.Consumer(t.Context(), events.MainQueueName, name)
		return err == nil
	}, 10*time.Second, 50*time.Millisecond)
}

// waitForStoppedPulls waits until NATS dropped the pulls of the stopped
// instances. A message published while such a pull still waits at the server
// can be delivered to it, and then waits for the ack wait before another
// instance gets it.
func waitForStoppedPulls(t *testing.T, js jetstream.JetStream) {
	t.Helper()
	consumers := map[string][]string{
		events.MainQueueName: {consumerName},
		queue.StreamName:     {"antivirus-" + string(queue.PriorityHigh), "antivirus-" + string(queue.PriorityLow)},
	}
	require.Eventually(t, func() bool {
		for stream, names := range consumers {
			for _, name := range names {
				c, err := js.Consumer(t.Context(), stream, name)
				switch {
				case errors.Is(err, jetstream.ErrStreamNotFound), errors.Is(err, jetstream.ErrConsumerNotFound):
				case err != nil, c.CachedInfo().NumWaiting > 0:
					return false
				}
			}
		}
		return true
	}, 10*time.Second, 10*time.Millisecond, "NATS dropped the pulls of the stopped instance")
}

// waitForPull waits until the service waits for scan requests.
func waitForPull(t *testing.T, js jetstream.JetStream) {
	t.Helper()
	require.Eventually(t, func() bool {
		c, err := js.Consumer(t.Context(), events.MainQueueName, consumerName)
		return err == nil && c.CachedInfo().NumWaiting > 0
	}, 10*time.Second, 10*time.Millisecond, "the service waits for scan requests")
}

func waitForLegacyConsumerDeleted(t *testing.T, js jetstream.JetStream) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, err := js.Consumer(t.Context(), events.MainQueueName, legacyConsumerName)
		return errors.Is(err, jetstream.ErrConsumerNotFound)
	}, 10*time.Second, 50*time.Millisecond, "the consumer of earlier versions is deleted")
}

// scanRequest requests the scan of a file served by fileServer, its content
// is "/" and the upload ID.
func scanRequest(uploadID, filesURL string) events.StartPostprocessingStep {
	return events.StartPostprocessingStep{
		UploadID:      uploadID,
		URL:           filesURL + "/" + uploadID,
		ExecutingUser: &user.User{Id: &user.UserId{Idp: "https://idp.example.org", OpaqueId: "alice"}},
		Filename:      uploadID + ".docx",
		Filesize:      uint64(len("/" + uploadID)),
		StepToStart:   events.PPStepAntivirus,
	}
}

func waitScanned(t *testing.T, scanner fakeScanner) string {
	t.Helper()
	select {
	case body := <-scanner.scanned:
		return body
	case <-time.After(10 * time.Second):
		t.Fatal("no file was scanned")
		return ""
	}
}

func waitFinished(t *testing.T, finished <-chan events.Event) events.PostprocessingStepFinished {
	t.Helper()
	select {
	case e := <-finished:
		ev, ok := e.Event.(events.PostprocessingStepFinished)
		require.True(t, ok)
		return ev
	case <-time.After(10 * time.Second):
		t.Fatal("the outcome of the scan was not published")
		return events.PostprocessingStepFinished{}
	}
}

func TestRunScansTheQueuedFiles(t *testing.T) {
	endpoint := startNATS(t)
	files := fileServer(t)
	js := jetStream(t, endpoint)

	// the push consumer of earlier versions
	mainQueue, err := js.CreateStream(t.Context(), jetstream.StreamConfig{Name: events.MainQueueName})
	require.NoError(t, err)
	_, err = mainQueue.CreatePushConsumer(t.Context(), jetstream.ConsumerConfig{
		Durable:        legacyConsumerName,
		DeliverSubject: "deliver." + legacyConsumerName,
		DeliverGroup:   legacyConsumerName,
		AckPolicy:      jetstream.AckExplicitPolicy,
	})
	require.NoError(t, err)

	scanner := startService(t, endpoint)

	waitForConsumer(t, js, consumerName)
	waitForLegacyConsumerDeleted(t, js)

	bus, err := stream.NatsFromConfig("antivirus-test", false, stream.NatsConfig{Endpoint: endpoint})
	require.NoError(t, err)
	finished, err := events.Consume(bus, "antivirus-test", events.PostprocessingStepFinished{})
	require.NoError(t, err)

	otherStep := scanRequest("other-step", files.URL)
	otherStep.StepToStart = events.PPStepPolicies
	require.NoError(t, events.Publish(t.Context(), bus, otherStep))
	require.NoError(t, events.Publish(t.Context(), bus, scanRequest("upload", files.URL)))

	assert.Equal(t, "/upload", waitScanned(t, scanner))
	ev := waitFinished(t, finished)
	assert.Equal(t, "upload", ev.UploadID)
	assert.Equal(t, events.PPStepAntivirus, ev.FinishedStep)
	assert.Equal(t, events.PPOutcomeContinue, ev.Outcome)
}

// earlierVersion is an instance of an earlier version. It subscribed with a
// durable push consumer, and acknowledged a request when the event dispatcher
// of reva took it.
type earlierVersion struct {
	t       *testing.T
	conn    *nats.Conn
	js      nats.JetStreamContext
	worker  chan *nats.Msg
	stopped chan struct{}
	taken   uint64
}

func startEarlierVersion(t *testing.T, endpoint string) *earlierVersion {
	t.Helper()
	conn, err := nats.Connect(endpoint)
	require.NoError(t, err)
	js, err := conn.JetStream()
	require.NoError(t, err)
	v := &earlierVersion{t: t, conn: conn, js: js, worker: make(chan *nats.Msg), stopped: make(chan struct{})}
	_, err = js.QueueSubscribe(events.MainQueueName, legacyConsumerName, func(msg *nats.Msg) {
		select {
		case v.worker <- msg:
		case <-v.stopped:
		}
	}, nats.Durable(legacyConsumerName), nats.DeliverNew(), nats.AckExplicit())
	require.NoError(t, err)
	t.Cleanup(v.stop)
	return v
}

// take lets the event dispatcher take the next request and waits until it is
// acknowledged.
func (v *earlierVersion) take() {
	v.t.Helper()
	select {
	case <-v.worker:
	case <-time.After(10 * time.Second):
		v.t.Fatal("the earlier version received no request")
	}
	v.taken++
	require.Eventually(v.t, func() bool {
		info, err := v.js.ConsumerInfo(events.MainQueueName, legacyConsumerName)
		return err == nil && info.AckFloor.Consumer == v.taken
	}, 10*time.Second, 10*time.Millisecond, "the earlier version acknowledged the request its worker took")
}

// stop stops the instance. The requests its worker didn't take stay
// unacknowledged.
func (v *earlierVersion) stop() {
	select {
	case <-v.stopped:
	default:
		// closing the connection first, so that the waiting requests aren't
		// acknowledged when their callbacks return
		v.conn.Close()
		close(v.stopped)
	}
}

func TestRunScansTheRequestsWaitingForAnEarlierVersion(t *testing.T) {
	endpoint := startNATS(t)
	files := fileServer(t)
	js := jetStream(t, endpoint)
	bus, err := stream.NatsFromConfig("antivirus-test", false, stream.NatsConfig{Endpoint: endpoint})
	require.NoError(t, err)

	// the worker of the earlier version takes the first request, the others
	// still wait when it is stopped
	old := startEarlierVersion(t, endpoint)
	for _, id := range []string{"taken", "waiting-1", "waiting-2"} {
		require.NoError(t, events.Publish(t.Context(), bus, scanRequest(id, files.URL)))
	}
	old.take()
	old.stop()

	finished, err := events.Consume(bus, "antivirus-test", events.PostprocessingStepFinished{})
	require.NoError(t, err)
	scanner := startService(t, endpoint)

	assert.ElementsMatch(t, []string{"/waiting-1", "/waiting-2"}, []string{waitScanned(t, scanner), waitScanned(t, scanner)})
	assert.ElementsMatch(t, []string{"waiting-1", "waiting-2"}, []string{waitFinished(t, finished).UploadID, waitFinished(t, finished).UploadID})
	waitForLegacyConsumerDeleted(t, js)
	select {
	case body := <-scanner.scanned:
		t.Fatalf("%s was scanned, although an earlier version took it", body)
	case <-time.After(time.Second):
	}
}

func TestRunScansTheRequestsThatWaitedDuringADowngrade(t *testing.T) {
	endpoint := startNATS(t)
	files := fileServer(t)
	js := jetStream(t, endpoint)
	bus, err := stream.NatsFromConfig("antivirus-test", false, stream.NatsConfig{Endpoint: endpoint})
	require.NoError(t, err)

	av, scanner := newTestService(t, endpoint)
	done := make(chan error, 1)
	go func() { done <- av.Run() }()
	waitForConsumer(t, js, consumerName)
	require.NoError(t, events.Publish(t.Context(), bus, scanRequest("before", files.URL)))
	assert.Equal(t, "/before", waitScanned(t, scanner))
	av.Close()
	require.NoError(t, <-done)
	waitForStoppedPulls(t, js)

	// Uploads arrive while no version scans. The earlier version creates its
	// consumer at the end of the stream, so it never receives them, and
	// scans a later request: its consumer gets ahead of antivirus-pull.
	for _, id := range []string{"waiting-1", "waiting-2"} {
		require.NoError(t, events.Publish(t.Context(), bus, scanRequest(id, files.URL)))
	}
	old := startEarlierVersion(t, endpoint)
	require.NoError(t, events.Publish(t.Context(), bus, scanRequest("downgraded", files.URL)))
	old.take()
	old.stop()

	scanner = startService(t, endpoint)
	assert.ElementsMatch(t, []string{"/waiting-1", "/waiting-2", "/downgraded"},
		[]string{waitScanned(t, scanner), waitScanned(t, scanner), waitScanned(t, scanner)},
		"the requests nobody scanned are scanned, the one of the earlier version a second time")
	waitForLegacyConsumerDeleted(t, js)
}

func TestRunScansTheRequestsPublishedWhileTheConsumerWasMissing(t *testing.T) {
	endpoint := startNATS(t)
	files := fileServer(t)
	js := jetStream(t, endpoint)
	bus, err := stream.NatsFromConfig("antivirus-test", false, stream.NatsConfig{Endpoint: endpoint})
	require.NoError(t, err)

	av, scanner := newTestService(t, endpoint)
	done := runService(t, av)
	waitForPull(t, js)
	require.NoError(t, events.Publish(t.Context(), bus, scanRequest("before", files.URL)))
	assert.Equal(t, "/before", waitScanned(t, scanner))

	// an administrator deletes antivirus-pull, the service is restarted
	require.NoError(t, js.DeleteConsumer(t.Context(), events.MainQueueName, consumerName))
	require.NoError(t, events.Publish(t.Context(), bus, scanRequest("in-between", files.URL)))
	require.Error(t, waitForError(t, done))
	waitForStoppedPulls(t, js)

	scanner = startService(t, endpoint)
	assert.Equal(t, "/in-between", waitScanned(t, scanner))
	select {
	case body := <-scanner.scanned:
		t.Fatalf("%s was scanned a second time", body)
	case <-time.After(time.Second):
	}
}

func TestRunScansTheRequestsPublishedBeforeTheFirstStart(t *testing.T) {
	endpoint := startNATS(t)
	files := fileServer(t)
	bus, err := stream.NatsFromConfig("antivirus-test", false, stream.NatsConfig{Endpoint: endpoint})
	require.NoError(t, err)
	require.NoError(t, events.Publish(t.Context(), bus, scanRequest("early", files.URL)))

	scanner := startService(t, endpoint)
	assert.Equal(t, "/early", waitScanned(t, scanner))
}

func TestScanRequestConsumerStart(t *testing.T) {
	lastQueued := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	tests := []struct {
		name       string
		setup      func(t *testing.T, mainQueue jetstream.Stream)
		lastQueued time.Time
		check      func(t *testing.T, cfg jetstream.ConsumerConfig)
	}{
		{
			name: "after the consumer of earlier versions",
			setup: func(t *testing.T, mainQueue jetstream.Stream) {
				_, err := mainQueue.CreatePushConsumer(t.Context(), jetstream.ConsumerConfig{
					Durable:        legacyConsumerName,
					DeliverSubject: "deliver." + legacyConsumerName,
					AckPolicy:      jetstream.AckExplicitPolicy,
				})
				require.NoError(t, err)
			},
			lastQueued: lastQueued,
			check: func(t *testing.T, cfg jetstream.ConsumerConfig) {
				assert.Equal(t, jetstream.DeliverByStartSequencePolicy, cfg.DeliverPolicy)
				assert.Equal(t, uint64(1), cfg.OptStartSeq)
			},
		},
		{
			name:       "shortly before the last queued scan",
			lastQueued: lastQueued,
			check: func(t *testing.T, cfg jetstream.ConsumerConfig) {
				assert.Equal(t, jetstream.DeliverByStartTimePolicy, cfg.DeliverPolicy)
				require.NotNil(t, cfg.OptStartTime)
				assert.True(t, lastQueued.Add(-queue.DuplicateWindow).Equal(*cfg.OptStartTime), cfg.OptStartTime)
			},
		},
		{
			name: "with the oldest request if no scan was ever queued",
			check: func(t *testing.T, cfg jetstream.ConsumerConfig) {
				assert.Equal(t, jetstream.DeliverAllPolicy, cfg.DeliverPolicy)
			},
		},
		{
			name: "where the existing consumer stands",
			setup: func(t *testing.T, mainQueue jetstream.Stream) {
				_, err := mainQueue.CreateConsumer(t.Context(), jetstream.ConsumerConfig{
					Durable:       consumerName,
					DeliverPolicy: jetstream.DeliverNewPolicy,
					AckPolicy:     jetstream.AckExplicitPolicy,
				})
				require.NoError(t, err)
			},
			lastQueued: lastQueued,
			check: func(t *testing.T, cfg jetstream.ConsumerConfig) {
				assert.Equal(t, jetstream.DeliverNewPolicy, cfg.DeliverPolicy)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			js := jetStream(t, startNATS(t))
			mainQueue, err := js.CreateStream(t.Context(), jetstream.StreamConfig{Name: events.MainQueueName})
			require.NoError(t, err)
			if tt.setup != nil {
				tt.setup(t, mainQueue)
			}

			c, err := scanRequestConsumer(t.Context(), mainQueue, tt.lastQueued)
			require.NoError(t, err)
			tt.check(t, c.CachedInfo().Config)
		})
	}
}

func TestRunFailsWhenTheScanRequestsCannotBeRead(t *testing.T) {
	t.Run("consumer deleted while a pull waits", func(t *testing.T) {
		endpoint := startNATS(t)
		js := jetStream(t, endpoint)
		av, _ := newTestService(t, endpoint)
		done := runService(t, av)
		waitForPull(t, js)

		require.NoError(t, js.DeleteConsumer(t.Context(), events.MainQueueName, consumerName))
		assert.Error(t, waitForError(t, done), "the service is restarted and creates the consumer again")
	})

	t.Run("consumer deleted while the service is disconnected", func(t *testing.T) {
		nats := runNATS(t)
		endpoint := nats.endpoint()
		av, _ := newTestService(t, endpoint)
		done := runService(t, av)
		waitForPull(t, jetStream(t, endpoint))

		// The service reconnects after its reconnect wait, the consumer is
		// deleted before. No pull of the service waits at the server then, so
		// NATS doesn't tell it.
		nats.restart()
		js := jetStream(t, endpoint)
		require.NoError(t, js.DeleteConsumer(t.Context(), events.MainQueueName, consumerName))
		assert.ErrorIs(t, waitForError(t, done), jetstream.ErrConsumerNotFound, "the service is restarted and creates the consumer again")
	})
}

func TestConsumeFailsWhenTheConsumerIsDeletedBeforeTheFirstPull(t *testing.T) {
	endpoint := startNATS(t)
	js := jetStream(t, endpoint)
	mainQueue, err := js.CreateStream(t.Context(), jetstream.StreamConfig{Name: events.MainQueueName})
	require.NoError(t, err)
	consumer, err := mainQueue.CreateConsumer(t.Context(), jetstream.ConsumerConfig{Durable: consumerName, AckPolicy: jetstream.AckExplicitPolicy})
	require.NoError(t, err)
	scans, err := queue.New(t.Context(), js, queue.Options{MaxHighScans: 1}, log.NopLogger(), metrics.New())
	require.NoError(t, err)
	av, _ := newTestService(t, endpoint)

	require.NoError(t, mainQueue.DeleteConsumer(t.Context(), consumerName))
	requests, err := consumer.Messages(jetstream.PullExpiry(av.pullExpiry))
	require.NoError(t, err, "the iterator doesn't check that the consumer exists")
	t.Cleanup(requests.Stop)
	done := make(chan error, 1)
	go func() { done <- av.consume(t.Context(), scans, consumer, requests) }()
	select {
	case err := <-done:
		assert.ErrorIs(t, err, jetstream.ErrConsumerNotFound)
	case <-time.After(15 * time.Second):
		t.Fatal("the deleted consumer was not noticed")
	}
}

func TestRunKeepsScanningWhenNATSRestarts(t *testing.T) {
	nats := runNATS(t)
	endpoint := nats.endpoint()
	files := fileServer(t)
	av, scanner := newTestService(t, endpoint)
	done := runService(t, av)
	waitForPull(t, jetStream(t, endpoint))
	bus, err := stream.NatsFromConfig("antivirus-test", false, stream.NatsConfig{Endpoint: endpoint})
	require.NoError(t, err)

	nats.restart()
	require.Eventually(t, func() bool {
		return events.Publish(t.Context(), bus, scanRequest("after-restart", files.URL)) == nil
	}, 15*time.Second, 100*time.Millisecond, "the test reconnects")
	assert.Equal(t, "/after-restart", waitScanned(t, scanner))
	select {
	case err := <-done:
		t.Fatalf("the service stopped: %v", err)
	default:
	}
}

func TestRunFailsWhenTheScanQueueIsDeleted(t *testing.T) {
	endpoint := startNATS(t)
	js := jetStream(t, endpoint)
	av, _ := newTestService(t, endpoint)
	done := make(chan error, 1)
	go func() { done <- av.Run() }()
	t.Cleanup(av.Close)
	waitForConsumer(t, js, consumerName)

	require.NoError(t, js.DeleteStream(t.Context(), queue.StreamName))
	select {
	case err := <-done:
		assert.ErrorIs(t, err, queue.ErrUnavailable, "the service is restarted and creates the queue again")
	case <-time.After(10 * time.Second):
		t.Fatal("the service did not notice the deleted queue")
	}
}

func TestScanRequestsAreRedeliveredWithinTheDuplicateWindow(t *testing.T) {
	endpoint := startNATS(t)
	js := jetStream(t, endpoint)
	startService(t, endpoint)
	waitForConsumer(t, js, consumerName)

	requests, err := js.Consumer(t.Context(), events.MainQueueName, consumerName)
	require.NoError(t, err)
	scans, err := js.Stream(t.Context(), queue.StreamName)
	require.NoError(t, err)
	ackWait := requests.CachedInfo().Config.AckWait
	assert.Equal(t, requestAckWait, ackWait, "the ack wait doesn't depend on the default of the server")
	// a request that isn't acknowledged in time is redelivered, the queue
	// only drops the second copy within its duplicate window
	assert.GreaterOrEqual(t, scans.CachedInfo().Config.Duplicates, 10*ackWait)
}

func TestRunStopsWithoutAnErrorWhenClosedWhileStarting(t *testing.T) {
	endpoint := startNATS(t)
	av, _ := newTestService(t, endpoint)
	av.Close()
	done := make(chan error, 1)
	go func() { done <- av.Run() }()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the service did not stop")
	}
}

// consumerDeleter fails to delete a consumer a number of times.
type consumerDeleter struct {
	jetstream.Stream
	failures int
	err      error
	calls    int
}

func (s *consumerDeleter) DeleteConsumer(context.Context, string) error {
	s.calls++
	if s.calls <= s.failures {
		return errors.New("nats: timeout")
	}
	return s.err
}

func TestDeleteLegacyConsumer(t *testing.T) {
	tests := []struct {
		name      string
		stream    consumerDeleter
		wantErr   bool
		wantCalls int
	}{
		{name: "deleted", stream: consumerDeleter{}, wantCalls: 1},
		{name: "deleted already", stream: consumerDeleter{err: jetstream.ErrConsumerNotFound}, wantCalls: 1},
		{name: "deleted after a failure", stream: consumerDeleter{failures: 1}, wantCalls: 2},
		{name: "cannot be deleted", stream: consumerDeleter{failures: deleteAttempts}, wantErr: true, wantCalls: deleteAttempts},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := deleteLegacyConsumer(t.Context(), &tt.stream, time.Millisecond)
			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "nats consumer rm main-queue antivirus", "the error says how to fix it")
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.wantCalls, tt.stream.calls)
		})
	}
}

func encodedEvent(t *testing.T, ev any) []byte {
	t.Helper()
	payload, err := json.Marshal(ev)
	require.NoError(t, err)
	data, err := json.Marshal(microevents.Event{
		Metadata: map[string]string{
			events.MetadatakeyEventType:   reflect.TypeOf(ev).String(),
			events.MetadatakeyEventID:     "event-id",
			events.MetadatakeyTraceParent: "trace-parent",
			events.MetadatakeyInitiatorID: "initiator",
		},
		Payload: payload,
	})
	require.NoError(t, err)
	return data
}

func TestScanJob(t *testing.T) {
	request := scanRequest("upload", "https://example.org")
	job, ok, err := scanJob(encodedEvent(t, request))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "event-id", job.ID)
	assert.Equal(t, "trace-parent", job.TraceParent)
	assert.Equal(t, "initiator", job.InitiatorID)
	assert.Equal(t, "upload", job.Event.UploadID)
	assert.Equal(t, "https://example.org/upload", job.Event.URL)
	assert.Equal(t, "alice", job.Event.ExecutingUser.GetId().GetOpaqueId())

	otherStep := request
	otherStep.StepToStart = events.PPStepPolicies
	_, ok, err = scanJob(encodedEvent(t, otherStep))
	require.NoError(t, err)
	assert.False(t, ok, "another postprocessing step is not scanned")

	_, ok, err = scanJob(encodedEvent(t, events.UploadReady{UploadID: "upload"}))
	require.NoError(t, err)
	assert.False(t, ok, "another event is not scanned")

	_, _, err = scanJob([]byte("not an event"))
	assert.Error(t, err)
}

// flakyPublisher fails the first publish and remembers the published events.
type flakyPublisher struct {
	mu        sync.Mutex
	attempts  int
	published []any
}

func (p *flakyPublisher) Publish(_ string, ev any, _ ...microevents.PublishOption) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.attempts++
	if p.attempts == 1 {
		return errors.New("nats: timeout")
	}
	p.published = append(p.published, ev)
	return nil
}

func TestProcessJobRetriesThePublishWithoutScanningAgain(t *testing.T) {
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "file content")
	}))
	t.Cleanup(files.Close)

	cfg := defaults.FullDefaultConfig()
	cfg.Scanner.Type = config.ScannerTypeICap
	av, err := NewAntivirus(cfg, log.NopLogger(), noop.NewTracerProvider())
	require.NoError(t, err)
	scanner := fakeScanner{scanned: make(chan string, 2)}
	av.scanner = scanner

	pub := &flakyPublisher{}
	err = av.processJob(t.Context(), queue.Job{ID: "event", Event: events.StartPostprocessingStep{
		UploadID:    "upload",
		URL:         files.URL,
		Filesize:    uint64(len("file content")),
		StepToStart: events.PPStepAntivirus,
	}}, pub)
	require.NoError(t, err)
	assert.Len(t, scanner.scanned, 1, "the file is scanned once")
	assert.Equal(t, 2, pub.attempts)
	require.Len(t, pub.published, 1)
	assert.Equal(t, "upload", pub.published[0].(events.PostprocessingStepFinished).UploadID)
}

// closedPublisher fails like a publisher whose connection is closed for good.
type closedPublisher struct {
	attempts int
}

func (p *closedPublisher) Publish(string, any, ...microevents.PublishOption) error {
	p.attempts++
	return fmt.Errorf("Error publishing message to topic: %w", nats.ErrConnectionClosed)
}

func TestPublishGivesUpWhenTheConnectionIsClosed(t *testing.T) {
	av := Antivirus{log: log.NopLogger()}
	pub := &closedPublisher{}
	err := av.publish(t.Context(), pub, events.PostprocessingStepFinished{UploadID: "upload"})
	assert.ErrorIs(t, err, nats.ErrConnectionClosed, "the queue stops the service, which is restarted with a new connection")
	assert.Equal(t, 1, pub.attempts, "the connection doesn't come back")
}

func TestScanSize(t *testing.T) {
	tests := []struct {
		name        string
		maxScanSize uint64
		mode        config.MaxScanSizeMode
		filesize    uint64
		want        uint64
	}{
		{name: "no limit", maxScanSize: 0, mode: config.MaxScanSizeModePartial, filesize: 500, want: 500},
		{name: "below the limit", maxScanSize: 100, mode: config.MaxScanSizeModePartial, filesize: 100, want: 100},
		{name: "partial scan of a large file", maxScanSize: 100, mode: config.MaxScanSizeModePartial, filesize: 500, want: 100},
		{name: "skipped large file", maxScanSize: 100, mode: config.MaxScanSizeModeSkip, filesize: 500, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			av := Antivirus{config: &config.Config{MaxScanSizeMode: tt.mode}, maxScanSize: tt.maxScanSize}
			assert.Equal(t, tt.want, av.scanSize(tt.filesize))
		})
	}
}

func TestNewAntivirusRejectsAnInvalidLargeFileSize(t *testing.T) {
	cfg := defaults.FullDefaultConfig()
	cfg.Scanner.Type = config.ScannerTypeICap
	cfg.PriorityLargeFileSize = "large"
	_, err := NewAntivirus(cfg, log.NopLogger(), noop.NewTracerProvider())
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "large"), err.Error())
}
