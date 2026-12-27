package raw

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

type fakeMsg struct {
	jetstream.Msg

	acked    bool
	nakDelay time.Duration
	md       *jetstream.MsgMetadata
	mdErr    error
}

func (m *fakeMsg) Ack() error {
	m.acked = true
	return nil
}

func (m *fakeMsg) NakWithDelay(delay time.Duration) error {
	m.nakDelay = delay
	return nil
}

func (m *fakeMsg) Metadata() (*jetstream.MsgMetadata, error) {
	return m.md, m.mdErr
}

func TestEventNakWithDelay(t *testing.T) {
	t.Run("without message", func(t *testing.T) {
		require.Error(t, (&Event{}).NakWithDelay(time.Second))
	})

	t.Run("with message", func(t *testing.T) {
		msg := &fakeMsg{}
		require.NoError(t, (&Event{msg: msg}).NakWithDelay(time.Second))
		require.Equal(t, time.Second, msg.nakDelay)
	})
}

func TestEventNumDelivered(t *testing.T) {
	t.Run("without message", func(t *testing.T) {
		_, err := (&Event{}).NumDelivered()
		require.Error(t, err)
	})

	t.Run("metadata error", func(t *testing.T) {
		mdErr := errors.New("no metadata")
		_, err := (&Event{msg: &fakeMsg{mdErr: mdErr}}).NumDelivered()
		require.ErrorIs(t, err, mdErr)
	})

	t.Run("with message", func(t *testing.T) {
		msg := &fakeMsg{md: &jetstream.MsgMetadata{NumDelivered: 3}}
		n, err := (&Event{msg: msg}).NumDelivered()
		require.NoError(t, err)
		require.Equal(t, uint64(3), n)
	})
}

func TestProcessAcknowledgesOnlyWhatWasHandled(t *testing.T) {
	handled, failed := &fakeMsg{}, &fakeMsg{}
	ch := make(chan Event, 2)
	ch <- Event{Event: events.Event{ID: "failed"}, msg: failed}
	ch <- Event{Event: events.Event{ID: "handled"}, msg: handled}
	close(ch)

	nop := zerolog.Nop()
	Process(ch, &nop, func(_ context.Context, ev events.Event) error {
		require.False(t, handled.acked, "acknowledged before it was handled")
		if ev.ID == "failed" {
			return errors.New("unavailable")
		}
		return nil
	})

	require.True(t, handled.acked)
	require.Zero(t, handled.nakDelay)
	require.False(t, failed.acked)
	require.Equal(t, retryDelay, failed.nakDelay)
}
