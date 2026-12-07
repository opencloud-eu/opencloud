package proxy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/middleware"
	"github.com/rs/zerolog"
)

// gatedBody passes the request body through, but holds back the read after
// the last byte, the one that would return io.EOF, until gate is closed.
// It reports the result of that read on result.
type gatedBody struct {
	io.ReadCloser
	remaining int64
	gate      <-chan struct{}
	result    chan<- error
}

func (b *gatedBody) Read(p []byte) (int, error) {
	if b.remaining > 0 {
		if int64(len(p)) > b.remaining {
			p = p[:b.remaining]
		}
		n, err := b.ReadCloser.Read(p)
		b.remaining -= int64(n)
		return n, err
	}
	<-b.gate
	n, err := b.ReadCloser.Read(p)
	b.result <- err
	return n, err
}

// TestProxyKeepsReadingTheRequestBodyWhileForwardingTheResponse covers
// https://github.com/opencloud-eu/opencloud/issues/4211: the transport reads
// the request body once more after its last byte, to see the EOF. If the
// backend answered before that read, and the proxy started to send the answer
// to the client, the HTTP/1.1 server had already closed the request body: the
// read failed, and the transport closed the backend connection while the
// response was still being copied, cutting it off.
func TestProxyKeepsReadingTheRequestBodyWhileForwardingTheResponse(t *testing.T) {
	finish := make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, "first,")
		w.(http.Flusher).Flush()
		select {
		case <-finish:
		case <-r.Context().Done(): // the test failed
			return
		}
		_, _ = io.WriteString(w, "second")
	}))
	defer backend.Close()
	backendURL, err := url.Parse(backend.URL)
	if err != nil {
		t.Fatal(err)
	}

	rp, err := NewMultiHostReverseProxy(Config(testConfig(nil)))
	if err != nil {
		t.Fatal(err)
	}

	gate := make(chan struct{})
	result := make(chan error, 1)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// skip the routing, and send the request straight to the backend
		out := r.WithContext(context.WithValue(r.Context(), middleware.DatagatewaySkipRoutingKey, true))
		out.URL.Scheme = backendURL.Scheme
		out.URL.Host = backendURL.Host
		out.Body = &gatedBody{ReadCloser: r.Body, remaining: r.ContentLength, gate: gate, result: result}
		// the proxy's middlewares wrap the ResponseWriter
		rp.ServeHTTP(chimiddleware.NewWrapResponseWriter(w, r.ProtoMajor), out)
	}))
	defer front.Close()

	res, err := front.Client().Post(front.URL+"/api/v0/settings/values-list", "application/json", strings.NewReader(`{"account_uuid":"me"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	// the client got the response headers: let the transport look for the EOF
	close(gate)
	select {
	case err := <-result:
		if !errors.Is(err, io.EOF) {
			t.Errorf("reading the request body after its last byte: expected io.EOF, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the transport didn't read the request body to its end")
	}

	close(finish)
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("reading the response: %v (got %q)", err, body)
	}
	if string(body) != "first,second" {
		t.Errorf("expected the whole response, got %q", body)
	}
}

// TestProxyWarnsOnceWhenFullDuplexIsUnavailable makes sure that a
// ResponseWriter without full duplex support, e.g. behind a wrapper without
// Unwrap, still gets the response, and is logged only once rather than for
// every request.
func TestProxyWarnsOnceWhenFullDuplexIsUnavailable(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, "ok")
	}))
	defer backend.Close()
	backendURL, err := url.Parse(backend.URL)
	if err != nil {
		t.Fatal(err)
	}

	// the global level is raised elsewhere in the tests, see oidc_test.go
	previousLevel := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.TraceLevel)
	t.Cleanup(func() { zerolog.SetGlobalLevel(previousLevel) })

	var logs bytes.Buffer
	rp, err := NewMultiHostReverseProxy(Config(testConfig(nil)), Logger(log.Logger{Logger: zerolog.New(&logs)}))
	if err != nil {
		t.Fatal(err)
	}

	for range 3 {
		req := httptest.NewRequest(http.MethodPost, "/api/v0/settings/values-list", strings.NewReader("{}"))
		req = req.WithContext(context.WithValue(req.Context(), middleware.DatagatewaySkipRoutingKey, true))
		req.URL.Scheme = backendURL.Scheme
		req.URL.Host = backendURL.Host
		// httptest.ResponseRecorder doesn't support full duplex
		rec := httptest.NewRecorder()
		rp.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
			t.Errorf("expected the backend's response, got %d %q", rec.Code, rec.Body.String())
		}
	}

	if n := strings.Count(logs.String(), "could not enable full duplex"); n != 1 {
		t.Errorf("expected one warning, got %d: %s", n, logs.String())
	}
}
