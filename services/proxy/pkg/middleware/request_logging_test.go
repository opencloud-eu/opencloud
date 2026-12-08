package middleware

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/rs/zerolog"
)

// requestWithSecrets is a request to a public link with a signed URL: its
// token and its signature must not end up in the logs.
func requestWithSecrets() *http.Request {
	return httptest.NewRequest(http.MethodGet, "/remote.php/dav/public-files/aBcDeF/file.txt?OC-Signature=s3cr3t&OC-Expires=1200", nil)
}

func assertNoSecrets(t *testing.T, out string) {
	t.Helper()
	for _, secret := range []string{"aBcDeF", "s3cr3t"} {
		if strings.Contains(out, secret) {
			t.Errorf("log entry contains %q: %s", secret, out)
		}
	}
}

func TestAccessLogLeavesOutSecrets(t *testing.T) {
	var buf bytes.Buffer
	logger := log.Logger{Logger: zerolog.New(&buf)}
	h := AccessLog(logger)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))

	h.ServeHTTP(httptest.NewRecorder(), requestWithSecrets())

	out := buf.String()
	assertNoSecrets(t, out)
	if !strings.Contains(out, `"path":"/remote.php/dav/public-files/***/file.txt"`) {
		t.Errorf("log entry lacks the redacted path: %s", out)
	}
}

func TestContextLoggerLeavesOutSecrets(t *testing.T) {
	var buf bytes.Buffer
	logger := log.Logger{Logger: zerolog.New(&buf)}
	h := ContextLogger(logger)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		zerolog.Ctx(r.Context()).Info().Msg("test")
	}))

	h.ServeHTTP(httptest.NewRecorder(), requestWithSecrets())

	out := buf.String()
	assertNoSecrets(t, out)
	if !strings.Contains(out, `"query":"OC-Signature=***&OC-Expires=1200"`) {
		t.Errorf("log entry lacks the redacted query: %s", out)
	}
}
