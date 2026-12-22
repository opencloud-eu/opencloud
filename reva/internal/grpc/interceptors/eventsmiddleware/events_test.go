package eventsmiddleware

import (
	"context"
	"sync"
	"testing"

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
	closer := emitterCloser{emitter}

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
	assert.NoError(t, emitterCloser{audit.Discard{}}.Close())
}
