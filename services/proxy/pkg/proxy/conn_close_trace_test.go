package proxy

import (
	"bytes"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"testing"
	"time"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/rs/zerolog"
)

func TestCloseTracingTransportLogsWhereTheConnectionWasClosed(t *testing.T) {
	previousLevel := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.TraceLevel)
	t.Cleanup(func() { zerolog.SetGlobalLevel(previousLevel) })

	release := make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("0123456789"))
		w.(http.Flusher).Flush()
		<-release
	}))
	defer backend.Close()
	defer close(release)

	var buf bytes.Buffer
	transport := closeTracingTransport{
		base:   &http.Transport{DialContext: closeTracingDial((&net.Dialer{}).DialContext)},
		logger: log.Logger{Logger: zerolog.New(&buf)},
	}

	var conn net.Conn
	req, _ := http.NewRequest(http.MethodGet, backend.URL, nil)
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) { conn = info.Conn },
	}))
	res, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	if _, err := io.ReadFull(res.Body, make([]byte, 10)); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	done := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(res.Body)
		done <- err
	}()
	select {
	case err = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the body read didn't fail after the connection was closed")
	}
	if !errors.Is(err, net.ErrClosed) {
		t.Fatalf("expected net.ErrClosed, got %v", err)
	}

	out := buf.String()
	for _, want := range []string{"issue 4211", "close_stack", "TestCloseTracingTransportLogsWhereTheConnectionWasClosed", "\"bytes_read\":10"} {
		if !bytes.Contains([]byte(out), []byte(want)) {
			t.Errorf("log entry lacks %q: %s", want, out)
		}
	}
}

// failingReader returns its data, then err.
type failingReader struct {
	data []byte
	err  error
}

func (r *failingReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, r.err
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func TestCloseTracingTransportLogsWhyWritingTheRequestFailed(t *testing.T) {
	previousLevel := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.TraceLevel)
	t.Cleanup(func() { zerolog.SetGlobalLevel(previousLevel) })

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
	}))
	defer backend.Close()

	var buf bytes.Buffer
	transport := closeTracingTransport{
		base:   &http.Transport{DialContext: closeTracingDial((&net.Dialer{}).DialContext)},
		logger: log.Logger{Logger: zerolog.New(&buf)},
	}

	bodyErr := errors.New("the request body broke")
	req, _ := http.NewRequest(http.MethodPost, backend.URL, io.NopCloser(&failingReader{data: []byte("01234"), err: bodyErr}))
	req.ContentLength = 100
	res, err := transport.RoundTrip(req)
	if err == nil {
		_ = res.Body.Close()
		t.Fatal("expected the round trip to fail")
	}

	out := buf.String()
	for _, want := range []string{"issue 4211: writing the request to the backend failed", "the request body broke", "\"request_body_err\"", "\"request_body_read\":5", "\"request_content_length\":100"} {
		if !bytes.Contains([]byte(out), []byte(want)) {
			t.Errorf("log entry lacks %q: %s", want, out)
		}
	}
}
