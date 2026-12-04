package proxy

// Diagnostics for https://github.com/opencloud-eu/opencloud/issues/4211
//
// The proxy sometimes fails to copy the response body of a backend with
// "use of closed network connection": its own transport closed the
// connection while the body was still being read. This records where each
// backend connection was closed, and logs it when reading a response body
// fails because of it. Since the connection turned out to be closed by the
// transport's writeLoop, it also records how writing the request went, and
// how reading the request body went. Not meant to be merged.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/rs/zerolog"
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
// a response body fails with net.ErrClosed, and logs every failure to write
// a request to the backend.
type closeTracingTransport struct {
	base   http.RoundTripper
	logger log.Logger
}

// requestTrace is what happened while sending a request. The transport
// writes the request in another goroutine than the one reading the
// response, hence the mutex.
type requestTrace struct {
	mu       sync.Mutex
	start    time.Time
	connInfo httptrace.GotConnInfo

	wroteRequest    bool
	wroteRequestAt  time.Time
	wroteRequestErr error

	bodyRead     int64
	bodyErr      error
	bodyErrAt    time.Time
	bodyClosedAt time.Time
}

// addRequestFields adds what is known about writing the request.
// The caller holds t.mu.
func (t *requestTrace) addRequestFields(ev *zerolog.Event, req *http.Request, now time.Time) *zerolog.Event {
	ev = ev.Int64("request_content_length", req.ContentLength).
		Strs("request_transfer_encoding", req.TransferEncoding).
		Str("request_expect", req.Header.Get("Expect")).
		Bool("request_has_body", req.Body != nil && req.Body != http.NoBody).
		Int64("request_body_read", t.bodyRead).
		Bool("wrote_request", t.wroteRequest)
	if t.wroteRequest {
		ev = ev.Dur("wrote_request_after_start", t.wroteRequestAt.Sub(t.start))
	}
	if t.wroteRequestErr != nil {
		ev = ev.Str("wrote_request_err", t.wroteRequestErr.Error()).
			Str("wrote_request_err_type", typeName(t.wroteRequestErr)).
			Dur("wrote_request_err_before_now", now.Sub(t.wroteRequestAt))
	}
	if t.bodyErr != nil {
		ev = ev.Str("request_body_err", t.bodyErr.Error()).
			Str("request_body_err_type", typeName(t.bodyErr)).
			Dur("request_body_err_before_now", now.Sub(t.bodyErrAt))
	}
	if !t.bodyClosedAt.IsZero() {
		ev = ev.Dur("request_body_closed_before_now", now.Sub(t.bodyClosedAt))
	}
	return ev
}

func (t closeTracingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt := &requestTrace{start: time.Now()}
	trace := &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			rt.mu.Lock()
			rt.connInfo = info
			rt.mu.Unlock()
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			rt.mu.Lock()
			defer rt.mu.Unlock()
			rt.wroteRequest = true
			rt.wroteRequestAt = time.Now()
			rt.wroteRequestErr = info.Err
			if info.Err != nil {
				ev := t.logger.Warn().Err(info.Err).
					Str("method", req.Method).
					Str("url", req.URL.String()).
					Dur("since_request_start", rt.wroteRequestAt.Sub(rt.start)).
					AnErr("request_ctx_err", req.Context().Err())
				rt.addRequestFields(ev, req, rt.wroteRequestAt).
					Msg("issue 4211: writing the request to the backend failed")
			}
		},
	}
	out := req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
	// only wrap real bodies: the transport treats nil and http.NoBody
	// differently from other bodies
	if out.Body != nil && out.Body != http.NoBody {
		out.Body = &traceRequestBody{ReadCloser: out.Body, trace: rt}
	}
	res, err := t.base.RoundTrip(out)
	if err != nil || res == nil || res.Body == nil {
		return res, err
	}
	res.Body = &closeTracingBody{
		ReadCloser:    res.Body,
		logger:        t.logger,
		req:           req,
		trace:         rt,
		contentLength: res.ContentLength,
		status:        res.StatusCode,
	}
	return res, nil
}

// traceRequestBody records how reading the request body went.
type traceRequestBody struct {
	io.ReadCloser
	trace *requestTrace
}

func (b *traceRequestBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.trace.mu.Lock()
	b.trace.bodyRead += int64(n)
	if err != nil && err != io.EOF && b.trace.bodyErr == nil {
		b.trace.bodyErr = err
		b.trace.bodyErrAt = time.Now()
	}
	b.trace.mu.Unlock()
	return n, err
}

func (b *traceRequestBody) Close() error {
	b.trace.mu.Lock()
	if b.trace.bodyClosedAt.IsZero() {
		b.trace.bodyClosedAt = time.Now()
	}
	b.trace.mu.Unlock()
	return b.ReadCloser.Close()
}

type closeTracingBody struct {
	io.ReadCloser
	logger        log.Logger
	req           *http.Request
	trace         *requestTrace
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
	b.trace.mu.Lock()
	defer b.trace.mu.Unlock()
	connInfo := b.trace.connInfo
	ev := b.logger.Error().Err(err).
		Str("method", b.req.Method).
		Str("url", b.req.URL.String()).
		Int("status", b.status).
		Int64("content_length", b.contentLength).
		Int64("bytes_read", b.read).
		Dur("since_request_start", now.Sub(b.trace.start)).
		Bool("conn_reused", connInfo.Reused).
		Bool("conn_was_idle", connInfo.WasIdle).
		Dur("conn_idle_time", connInfo.IdleTime).
		AnErr("request_ctx_err", b.req.Context().Err()).
		AnErr("request_ctx_cause", context.Cause(b.req.Context()))
	ev = b.trace.addRequestFields(ev, b.req, now)

	conn := connInfo.Conn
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
