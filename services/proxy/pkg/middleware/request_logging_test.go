package middleware

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/todo/pool"
	"github.com/rs/zerolog"
	"google.golang.org/grpc"
)

// requestWithSecrets is a request to a public link with a signed URL: its
// token and its signature must not end up in the logs.
func requestWithSecrets() *http.Request {
	return httptest.NewRequest(http.MethodGet, "/remote.php/dav/public-files/aBcDeF/file.txt?OC-Signature=s3cr3t&OC-Expires=1200", nil)
}

// bufferLogger returns a logger that writes every level to buf. Other tests
// of the package change the global level, so it is set here as well.
func bufferLogger(t *testing.T, buf *bytes.Buffer) log.Logger {
	t.Helper()
	previous := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.TraceLevel)
	t.Cleanup(func() { zerolog.SetGlobalLevel(previous) })
	return log.Logger{Logger: zerolog.New(buf)}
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
	logger := bufferLogger(t, &buf)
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
	logger := bufferLogger(t, &buf)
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

// gatewaySelector hands out client, or fails with err.
type gatewaySelector struct {
	client gateway.GatewayAPIClient
	err    error
}

func (s gatewaySelector) Next(...pool.Option) (gateway.GatewayAPIClient, error) {
	return s.client, s.err
}

// unreachableGateway fails every authentication.
type unreachableGateway struct {
	gateway.GatewayAPIClient
}

func (unreachableGateway) Authenticate(context.Context, *gateway.AuthenticateRequest, ...grpc.CallOption) (*gateway.AuthenticateResponse, error) {
	return nil, errors.New("gateway unreachable")
}

func TestPublicShareAuthLeavesOutSecrets(t *testing.T) {
	tests := []struct {
		name     string
		url      string
		selector gatewaySelector
	}{
		{
			name:     "signature without expiration",
			url:      "/dav/public-files/aBcDeF/file.txt?public-token=aBcDeF&signature=s3cr3t",
			selector: gatewaySelector{client: unreachableGateway{}},
		},
		{
			name:     "no gateway",
			url:      "/dav/public-files/aBcDeF/file.txt?public-token=aBcDeF",
			selector: gatewaySelector{err: errors.New("no gateway")},
		},
		{
			name:     "gateway unreachable",
			url:      "/dav/public-files/aBcDeF/file.txt?public-token=aBcDeF",
			selector: gatewaySelector{client: unreachableGateway{}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			a := PublicShareAuthenticator{
				Logger:              bufferLogger(t, &buf),
				RevaGatewaySelector: tt.selector,
			}
			req := httptest.NewRequest(http.MethodGet, tt.url, nil)
			req.SetBasicAuth("public", "password")

			a.Authenticate(req)

			out := buf.String()
			if out == "" {
				t.Fatal("nothing was logged")
			}
			assertNoSecrets(t, out)
		})
	}
}
