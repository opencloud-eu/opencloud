package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	"github.com/go-chi/chi/v5"
	revactx "github.com/opencloud-eu/reva/v3/pkg/ctx"
	"github.com/opencloud-eu/reva/v3/pkg/events"
	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/sse/pkg/config"
)

func TestHandleSSEEndsItsKeepaliveGoroutine(t *testing.T) {
	ch := make(chan events.Event)
	defer close(ch)
	s, err := NewSSE(&config.Config{KeepAliveInterval: 5 * time.Millisecond}, log.NopLogger(), ch, chi.NewMux())
	require.NoError(t, err)

	connect := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		ctx = revactx.ContextSetUser(ctx, &userpb.User{Id: &userpb.UserId{OpaqueId: "alice"}})
		req := httptest.NewRequest(http.MethodGet, "/sse", nil).WithContext(ctx)
		s.HandleSSE(httptest.NewRecorder(), req)
	}

	// the first connection creates the stream of the user, which stays
	connect()
	time.Sleep(50 * time.Millisecond)
	baseline := runtime.NumGoroutine()

	for i := 0; i < 20; i++ {
		connect()
	}

	// before the fix, every connection left one goroutine behind
	require.Eventually(t, func() bool {
		return runtime.NumGoroutine() <= baseline+2
	}, 2*time.Second, 20*time.Millisecond, "goroutines: %d, baseline: %d", runtime.NumGoroutine(), baseline)
}
