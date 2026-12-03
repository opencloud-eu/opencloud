package proxy

// Diagnostics for https://github.com/opencloud-eu/opencloud/issues/4211
//
// The proxy sometimes fails to copy the response body of a backend with
// "use of closed network connection": its own transport closed the
// connection while the body was still being read. This records where each
// backend connection was closed, and logs it when reading a response body
// fails because of it. Not meant to be merged.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"runtime/debug"
	"sync/atomic"
	"time"

	"github.com/opencloud-eu/opencloud/pkg/log"
)

// closeRecord is when and from where a connection was closed.
type closeRecord struct {
	at    time.Time
	stack []byte
}

// closeTracingConn records the first call of Close.
type closeTracingConn struct {
	net.Conn
	closed atomic.Pointer[closeRecord]
}

func (c *closeTracingConn) Close() error {
	c.closed.CompareAndSwap(nil, &closeRecord{at: time.Now(), stack: debug.Stack()})
	return c.Conn.Close()
}

type dialContextFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// closeTracingDial wraps the connections of dial in a closeTracingConn.
func closeTracingDial(dial dialContextFunc) dialContextFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &closeTracingConn{Conn: conn}, nil
	}
}

// closeTracingTransport logs where the connection was closed when reading
// a response body fails with net.ErrClosed.
type closeTracingTransport struct {
	base   http.RoundTripper
	logger log.Logger
}

func (t closeTracingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body := &closeTracingBody{logger: t.logger, req: req, start: time.Now()}
	trace := &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			body.connInfo = info
		},
	}
	res, err := t.base.RoundTrip(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
	if err != nil || res == nil || res.Body == nil {
		return res, err
	}
	body.ReadCloser = res.Body
	body.contentLength = res.ContentLength
	body.status = res.StatusCode
	res.Body = body
	return res, nil
}

type closeTracingBody struct {
	io.ReadCloser
	logger        log.Logger
	req           *http.Request
	start         time.Time
	connInfo      httptrace.GotConnInfo
	contentLength int64
	status        int
	read          int64
	logged        bool
}

func (b *closeTracingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.read += int64(n)
	if err != nil && errors.Is(err, net.ErrClosed) && !b.logged {
		b.logged = true
		b.logClose(err)
	}
	return n, err
}

func (b *closeTracingBody) logClose(err error) {
	now := time.Now()
	ev := b.logger.Error().Err(err).
		Str("method", b.req.Method).
		Str("url", b.req.URL.String()).
		Int("status", b.status).
		Int64("content_length", b.contentLength).
		Int64("bytes_read", b.read).
		Dur("since_request_start", now.Sub(b.start)).
		Bool("conn_reused", b.connInfo.Reused).
		Bool("conn_was_idle", b.connInfo.WasIdle).
		Dur("conn_idle_time", b.connInfo.IdleTime).
		AnErr("request_ctx_err", b.req.Context().Err()).
		AnErr("request_ctx_cause", context.Cause(b.req.Context()))

	conn := b.connInfo.Conn
	if nc, ok := conn.(interface{ NetConn() net.Conn }); ok {
		conn = nc.NetConn() // TLS
	}
	if tc, ok := conn.(*closeTracingConn); ok {
		ev = ev.Str("local_addr", tc.LocalAddr().String()).Str("remote_addr", tc.RemoteAddr().String())
		if r := tc.closed.Load(); r != nil {
			ev = ev.Dur("closed_before_read_error", now.Sub(r.at)).Str("close_stack", string(r.stack))
		} else {
			ev = ev.Bool("close_recorded", false)
		}
	} else {
		ev = ev.Str("conn_type", typeName(conn))
	}
	ev.Msg("issue 4211: backend connection closed while reading the response body")
}

func typeName(v any) string {
	return fmt.Sprintf("%T", v)
}
