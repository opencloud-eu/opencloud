package service

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/r3labs/sse/v2"

	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/sse/pkg/config"
)

// SSE defines implements the business logic for Service.
type SSE struct {
	c         *config.Config
	l         log.Logger
	m         *chi.Mux
	sse       *sse.Server
	evChannel <-chan events.Event
	conns     *connections
}

// NewSSE returns a service implementation for Service.
func NewSSE(c *config.Config, l log.Logger, ch <-chan events.Event, mux *chi.Mux) (SSE, error) {
	server := sse.New()
	// set once for all streams: setting it on an existing stream per connection races with the
	// stream's own goroutine, which reads it
	server.AutoReplay = false

	s := SSE{
		c:         c,
		l:         l,
		m:         mux,
		sse:       server,
		evChannel: ch,
		conns:     newConnections(),
	}
	mux.Route("/ocs/v2.php/apps/notifications/api/v1/notifications", func(r chi.Router) {
		r.Get("/sse", s.HandleSSE)
	})

	go s.ListenForEvents()

	return s, nil
}

// ConnectionCount returns the number of open sse connections of this replica.
func (s SSE) ConnectionCount() int {
	return s.conns.total()
}

// ServeHTTP fulfills Handler interface
func (s SSE) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.m.ServeHTTP(w, r)
}

// ListenForEvents listens for events
func (s SSE) ListenForEvents() {
	for e := range s.evChannel {
		switch ev := e.Event.(type) {
		case events.BroadcastSSE:
			// in the order of the event bus, so that e.g. two quick changes of the announcement
			// can't arrive swapped. TryPublish doesn't block, so this doesn't hold up the loop.
			s.broadcast(ev)
		default:
			go s.handle(e)
		}
	}
}

// broadcast sends the event to every user with an open connection. It uses TryPublish: a
// connection that doesn't read anymore must not stop the event for all other users. A client that
// misses a broadcast catches up on its own.
func (s SSE) broadcast(ev events.BroadcastSSE) {
	event := &sse.Event{Event: []byte(ev.Type), Data: ev.Message}
	dropped := broadcast(s.conns.userIDs(), func(uid string) bool {
		return s.sse.TryPublish(uid, event)
	})
	if dropped > 0 {
		s.l.Debug().Str("type", ev.Type).Int("dropped", dropped).Msg("broadcast not delivered to some users, their streams are full or gone")
	}
}

// handle handles the events that may block, each in its own goroutine.
func (s SSE) handle(e events.Event) {
	switch ev := e.Event.(type) {
	default:
		s.l.Error().Interface("event", ev).Msg("unhandled event")
	case events.SendSSE:
		for _, uid := range ev.UserIDs {
			s.sse.Publish(uid, &sse.Event{
				Event: []byte(ev.Type),
				Data:  ev.Message,
			})
		}
	}
}

// HandleSSE is the GET handler for events
func (s SSE) HandleSSE(w http.ResponseWriter, r *http.Request) {
	u, ok := revactx.ContextGetUser(r.Context())
	if !ok {
		s.l.Error().Msg("sse: no user in context")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	uid := u.GetId().GetOpaqueId()
	if uid == "" {
		s.l.Error().Msg("sse: user in context is broken")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	s.conns.add(uid)
	defer s.conns.remove(uid)

	s.sse.CreateStream(uid)

	if s.c.KeepAliveInterval != 0 {
		ticker := time.NewTicker(s.c.KeepAliveInterval)
		// Stop doesn't close the ticker's channel, so the goroutine needs its own signal to end
		done := make(chan struct{})
		defer func() {
			ticker.Stop()
			close(done)
		}()
		go func() {
			for {
				select {
				case <-done:
					return
				case <-ticker.C:
					// a keepalive may be dropped if the stream is full; waiting would keep this
					// goroutine alive after the connection has ended
					s.sse.TryPublish(uid, &sse.Event{
						Comment: []byte("keepalive"),
					})
				}
			}
		}()
	}

	// add stream to URL
	q := r.URL.Query()
	q.Set("stream", uid)
	r.URL.RawQuery = q.Encode()

	s.sse.ServeHTTP(w, r)
}
