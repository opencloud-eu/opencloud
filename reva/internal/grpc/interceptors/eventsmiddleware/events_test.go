package eventsmiddleware

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/opencloud-eu/opencloud/reva/pkg/audit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakePublisher struct {
	mu   sync.Mutex
	msgs []*nats.Msg
}

func (f *fakePublisher) Publish(_ context.Context, msg *nats.Msg) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs = append(f.msgs, msg)
	return nil
}

func (f *fakePublisher) published() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.msgs)
}

func TestEmitterCloserFlushesTheBuffer(t *testing.T) {
	pub := &fakePublisher{}
	emitter := audit.NewEmitter(pub, audit.Options{Service: audit.Service{Name: "gateway"}})
	closer := emitterCloser{Emitter: emitter, calls: &atomic.Int64{}}

	ev := audit.Event{Definition: audit.FileUpload, Target: audit.Target{ID: "f"}}
	for range 5 {
		require.NoError(t, emitter.Emit(context.Background(), ev))
	}
	require.NoError(t, closer.Close())

	// every event that is not stored is dropped and counted, so all of them
	// being published means none was dropped
	assert.Equal(t, 5, pub.published())
	assert.NoError(t, closer.Close(), "closing twice is fine")
}

func TestEmitterCloserDiscard(t *testing.T) {
	assert.NoError(t, emitterCloser{Emitter: audit.Discard{}, calls: &atomic.Int64{}}.Close())
}

func TestEmitterCloserWaitsForRunningCalls(t *testing.T) {
	pub := &fakePublisher{}
	emitter := audit.NewEmitter(pub, audit.Options{Service: audit.Service{Name: "gateway"}})
	calls := &atomic.Int64{}
	closer := emitterCloser{Emitter: emitter, calls: calls}
	ev := audit.Event{Definition: audit.FileUpload, Target: audit.Target{ID: "f"}}

	calls.Add(1)
	closed := make(chan error, 1)
	go func() { closed <- closer.Close() }()

	select {
	case <-closed:
		t.Fatal("Close returned while a call was running")
	case <-time.After(50 * time.Millisecond):
	}

	// the call emits its record only now, after the closer started
	require.NoError(t, emitter.Emit(context.Background(), ev))
	calls.Add(-1)

	select {
	case err := <-closed:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return after the call ended")
	}
	assert.Equal(t, 1, pub.published(), "the late record is flushed, not dropped")
}

func TestEmitterCloserFlushesWhenCallsDoNotEnd(t *testing.T) {
	old := inflightWaitTimeout
	inflightWaitTimeout = 50 * time.Millisecond
	t.Cleanup(func() { inflightWaitTimeout = old })

	pub := &fakePublisher{}
	emitter := audit.NewEmitter(pub, audit.Options{Service: audit.Service{Name: "gateway"}})
	calls := &atomic.Int64{}
	closer := emitterCloser{Emitter: emitter, calls: calls}
	ev := audit.Event{Definition: audit.FileUpload, Target: audit.Target{ID: "f"}}

	calls.Add(1) // never ends
	for range 3 {
		require.NoError(t, emitter.Emit(context.Background(), ev))
	}

	start := time.Now()
	require.NoError(t, closer.Close())

	assert.GreaterOrEqual(t, time.Since(start), inflightWaitTimeout)
	assert.Equal(t, 3, pub.published())
}
