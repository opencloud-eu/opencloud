package service

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	user "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/opencloud-eu/reva/v3/pkg/events"
	"github.com/opencloud-eu/reva/v3/pkg/events/stream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	microevents "go-micro.dev/v4/events"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/antivirus/pkg/config"
	"github.com/opencloud-eu/opencloud/services/antivirus/pkg/config/defaults"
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

func startNATS(t *testing.T) string {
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
	return srv.Addr().String()
}

func TestRunScansTheQueuedFiles(t *testing.T) {
	endpoint := startNATS(t)
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "file content")
	}))
	t.Cleanup(files.Close)

	// the consumer of earlier versions
	nc, err := nats.Connect(endpoint)
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := jetstream.New(nc)
	require.NoError(t, err)
	mainQueue, err := js.CreateStream(t.Context(), jetstream.StreamConfig{Name: events.MainQueueName})
	require.NoError(t, err)
	_, err = mainQueue.CreateConsumer(t.Context(), jetstream.ConsumerConfig{Durable: legacyConsumerGroup})
	require.NoError(t, err)

	cfg := defaults.FullDefaultConfig()
	cfg.Events.Endpoint = endpoint
	cfg.Workers = 2
	cfg.Scanner.Type = config.ScannerTypeICap
	av, err := NewAntivirus(cfg, log.NopLogger(), noop.NewTracerProvider())
	require.NoError(t, err)
	scanner := fakeScanner{scanned: make(chan string, 1)}
	av.scanner = scanner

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

	// the service only receives the events published after it subscribed
	require.Eventually(t, func() bool {
		_, err := js.Consumer(t.Context(), events.MainQueueName, consumerGroup)
		return err == nil
	}, 10*time.Second, 50*time.Millisecond)
	require.Eventually(t, func() bool {
		_, err := js.Consumer(t.Context(), events.MainQueueName, legacyConsumerGroup)
		return errors.Is(err, jetstream.ErrConsumerNotFound)
	}, 10*time.Second, 50*time.Millisecond, "the consumer of earlier versions is deleted")

	bus, err := stream.NatsFromConfig("antivirus-test", false, stream.NatsConfig{Endpoint: endpoint})
	require.NoError(t, err)
	finished, err := events.Consume(bus, "antivirus-test", events.PostprocessingStepFinished{})
	require.NoError(t, err)

	executingUser := &user.User{Id: &user.UserId{Idp: "https://idp.example.org", OpaqueId: "alice"}}
	require.NoError(t, events.Publish(t.Context(), bus, events.StartPostprocessingStep{
		UploadID:      "other-step",
		ExecutingUser: executingUser,
		StepToStart:   events.PPStepPolicies,
	}))
	require.NoError(t, events.Publish(t.Context(), bus, events.StartPostprocessingStep{
		UploadID:      "upload",
		URL:           files.URL,
		ExecutingUser: executingUser,
		Filename:      "report.docx",
		Filesize:      uint64(len("file content")),
		StepToStart:   events.PPStepAntivirus,
	}))

	select {
	case body := <-scanner.scanned:
		assert.Equal(t, "file content", body)
	case <-time.After(10 * time.Second):
		t.Fatal("the file was not scanned")
	}
	select {
	case e := <-finished:
		ev, ok := e.Event.(events.PostprocessingStepFinished)
		require.True(t, ok)
		assert.Equal(t, "upload", ev.UploadID)
		assert.Equal(t, events.PPStepAntivirus, ev.FinishedStep)
		assert.Equal(t, events.PPOutcomeContinue, ev.Outcome)
	case <-time.After(10 * time.Second):
		t.Fatal("the outcome of the scan was not published")
	}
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
