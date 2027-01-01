package middleware_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/libregraph/lico/identity/clients"
	"github.com/onsi/gomega"
	"github.com/sirupsen/logrus"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/idp/pkg/middleware"
)

func newTestRegistry(t *testing.T) *clients.Registry {
	t.Helper()
	g := gomega.NewWithT(t)

	logger := logrus.New()
	logger.SetOutput(io.Discard)
	trustedURI, err := url.Parse("https://cloud.example.com")
	g.Expect(err).ToNot(gomega.HaveOccurred())
	registry, err := clients.NewRegistry(context.Background(), trustedURI, "", false, 0, nil, logger)
	g.Expect(err).ToNot(gomega.HaveOccurred())

	g.Expect(registry.Register(&clients.ClientRegistration{
		ID:           "web",
		Trusted:      true,
		RedirectURIs: []string{"https://cloud.example.com/oidc-callback.html"},
	})).To(gomega.Succeed())
	g.Expect(registry.Register(&clients.ClientRegistration{
		ID:              "desktop",
		ApplicationType: "native",
		RedirectURIs:    []string{"http://127.0.0.1", "http://localhost"},
	})).To(gomega.Succeed())
	g.Expect(registry.Register(&clients.ClientRegistration{
		ID:              "android",
		ApplicationType: "native",
		RedirectURIs:    []string{"oc://android.example.com"},
	})).To(gomega.Succeed())
	g.Expect(registry.Register(&clients.ClientRegistration{
		ID:              "cli",
		ApplicationType: "native",
		RedirectURIs:    []string{"http://localhost/callback"},
	})).To(gomega.Succeed())
	return registry
}

// requestObject returns a request object with the claims. The middleware
// doesn't verify its signature, so any key will do.
func requestObject(t *testing.T, claims jwt.MapClaims) string {
	t.Helper()
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("test-key"))
	gomega.NewWithT(t).Expect(err).ToNot(gomega.HaveOccurred())
	return token
}

func TestValidateRedirectURI(t *testing.T) {
	const authorize = "/konnect/v1/authorize"
	query := func(pairs ...string) string {
		values := url.Values{}
		for i := 0; i < len(pairs); i += 2 {
			values.Add(pairs[i], pairs[i+1])
		}
		return authorize + "?" + values.Encode()
	}

	tests := []struct {
		name       string
		request    func(t *testing.T) *http.Request
		wantPassed bool
	}{
		{
			name: "no redirect_uri",
			request: func(*testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, query("client_id", "web"), nil)
			},
			wantPassed: true,
		},
		{
			name: "registered redirect_uri",
			request: func(*testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, query("client_id", "web", "redirect_uri", "https://cloud.example.com/oidc-callback.html"), nil)
			},
			wantPassed: true,
		},
		{
			name: "registered redirect_uri with a query",
			request: func(*testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, query("client_id", "web", "redirect_uri", "https://cloud.example.com/oidc-callback.html?foo=bar"), nil)
			},
			wantPassed: true,
		},
		{
			name: "native client on a loopback address with a port",
			request: func(*testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, query("client_id", "desktop", "redirect_uri", "http://127.0.0.1:43215/callback"), nil)
			},
			wantPassed: true,
		},
		{
			name: "native client with a custom scheme",
			request: func(*testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, query("client_id", "android", "redirect_uri", "oc://android.example.com"), nil)
			},
			wantPassed: true,
		},
		{
			name: "unregistered client on the issuer's own host",
			request: func(*testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, query("client_id", "other", "redirect_uri", "https://cloud.example.com/somewhere"), nil)
			},
			wantPassed: true,
		},
		{
			name: "registered redirect_uri in a request object",
			request: func(t *testing.T) *http.Request {
				ro := requestObject(t, jwt.MapClaims{"client_id": "web", "redirect_uri": "https://cloud.example.com/oidc-callback.html"})
				return httptest.NewRequest(http.MethodGet, query("client_id", "web", "request", ro), nil)
			},
			wantPassed: true,
		},
		{
			name: "unregistered redirect_uri",
			request: func(*testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, query("client_id", "web", "redirect_uri", "https://evil.example.org/"), nil)
			},
		},
		{
			name: "redirect_uri of another client",
			request: func(*testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, query("client_id", "android", "redirect_uri", "https://cloud.example.com/oidc-callback.html"), nil)
			},
		},
		{
			name: "web client on a loopback address",
			request: func(*testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, query("client_id", "web", "redirect_uri", "http://127.0.0.1:43215/"), nil)
			},
		},
		{
			name: "unknown client",
			request: func(*testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, query("client_id", "unknown", "redirect_uri", "https://evil.example.org/"), nil)
			},
		},
		{
			name: "no client_id",
			request: func(*testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, query("redirect_uri", "https://cloud.example.com/oidc-callback.html"), nil)
			},
		},
		{
			name: "repeated redirect_uri",
			request: func(*testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, query("client_id", "web",
					"redirect_uri", "https://cloud.example.com/oidc-callback.html",
					"redirect_uri", "https://evil.example.org/"), nil)
			},
		},
		{
			name: "repeated client_id",
			request: func(*testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, query("client_id", "android", "client_id", "web",
					"redirect_uri", "oc://android.example.com"), nil)
			},
		},
		{
			name: "repeated values of a registered client",
			request: func(*testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, query(
					"client_id", "desktop", "Client_ID", "desktop", "CLIENT_ID", "desktop",
					"redirect_uri", "http://127.0.0.1:43215/", "redirect_uri", "http://127.0.0.1:43215/",
					"Redirect_URI", "http://127.0.0.1:43216/"), nil)
			},
			wantPassed: true,
		},
		{
			name: "form body that can't be parsed",
			request: func(*testing.T) *http.Request {
				r := httptest.NewRequest(http.MethodPost, authorize, strings.NewReader("client_id=web&redirect_uri=%zz"))
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				return r
			},
		},
		{
			name: "redirect_uri in a form body",
			request: func(*testing.T) *http.Request {
				form := url.Values{"client_id": {"web"}, "redirect_uri": {"https://evil.example.org/"}}
				r := httptest.NewRequest(http.MethodPost, authorize, strings.NewReader(form.Encode()))
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				return r
			},
		},
		{
			name: "redirect_uri in a request object",
			request: func(t *testing.T) *http.Request {
				ro := requestObject(t, jwt.MapClaims{"client_id": "web", "redirect_uri": "https://evil.example.org/"})
				return httptest.NewRequest(http.MethodGet, query("client_id", "web",
					"redirect_uri", "https://cloud.example.com/oidc-callback.html", "request", ro), nil)
			},
		},
		{
			name: "malformed request object",
			request: func(*testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, query("client_id", "web", "request", "not-a-jwt"), nil)
			},
		},
		{
			name: "malformed redirect_uri",
			request: func(*testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, query("client_id", "web", "redirect_uri", "https://cloud.example.com/%zz"), nil)
			},
		},
		{
			name: "redirect_uri in another case",
			request: func(*testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, query("client_id", "web", "Redirect_URI", "https://evil.example.org/"), nil)
			},
		},
		{
			name: "request object in another case",
			request: func(t *testing.T) *http.Request {
				ro := requestObject(t, jwt.MapClaims{"client_id": "web", "redirect_uri": "https://evil.example.org/"})
				return httptest.NewRequest(http.MethodGet, query("client_id", "web",
					"redirect_uri", "https://cloud.example.com/oidc-callback.html", "REQUEST", ro), nil)
			},
		},
		{
			name: "client_id in another case",
			request: func(*testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, query("client_id", "android", "Client_Id", "web",
					"redirect_uri", "oc://android.example.com"), nil)
			},
		},
		{
			name: "empty request object",
			request: func(*testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, query("client_id", "web",
					"redirect_uri", "https://cloud.example.com/oidc-callback.html", "request", ""), nil)
			},
			wantPassed: true,
		},
		{
			name: "token request with the client in the Basic authorization",
			request: func(*testing.T) *http.Request {
				form := url.Values{"grant_type": {"authorization_code"}, "code": {"abc"}, "redirect_uri": {"oc://android.example.com"}}
				r := httptest.NewRequest(http.MethodPost, "/konnect/v1/token", strings.NewReader(form.Encode()))
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				r.SetBasicAuth("android", "secret")
				return r
			},
			wantPassed: true,
		},
		{
			name: "token request with another client in the Basic authorization",
			request: func(*testing.T) *http.Request {
				form := url.Values{"grant_type": {"authorization_code"}, "code": {"abc"}, "redirect_uri": {"oc://android.example.com"}}
				r := httptest.NewRequest(http.MethodPost, "/konnect/v1/token", strings.NewReader(form.Encode()))
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				r.SetBasicAuth("web", "secret")
				return r
			},
		},
		{
			name: "Basic authorization next to a client_id",
			request: func(*testing.T) *http.Request {
				r := httptest.NewRequest(http.MethodGet, query("client_id", "desktop", "redirect_uri", "http://127.0.0.1:43215/"), nil)
				r.SetBasicAuth("alice", "password")
				return r
			},
			wantPassed: true,
		},
		{
			name: "token request without a client",
			request: func(*testing.T) *http.Request {
				form := url.Values{"grant_type": {"authorization_code"}, "code": {"abc"}, "redirect_uri": {"oc://android.example.com"}}
				r := httptest.NewRequest(http.MethodPost, "/konnect/v1/token", strings.NewReader(form.Encode()))
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				return r
			},
		},
	}

	registry := newTestRegistry(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := gomega.NewWithT(t)
			passed := false
			next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				passed = true
				w.WriteHeader(http.StatusFound)
			})
			rec := httptest.NewRecorder()

			middleware.ValidateRedirectURI(registry, log.NopLogger())(next).ServeHTTP(rec, tt.request(t))

			g.Expect(passed).To(gomega.Equal(tt.wantPassed))
			if tt.wantPassed {
				g.Expect(rec.Code).To(gomega.Equal(http.StatusFound))
			} else {
				g.Expect(rec.Code).To(gomega.Equal(http.StatusBadRequest))
			}
		})
	}
}

// TestValidateRedirectURILoopback covers the redirect URIs of native clients
// that listen on a loopback address: they pick a free port at runtime, so the
// port can't be part of the registration.
func TestValidateRedirectURILoopback(t *testing.T) {
	tests := []struct {
		name        string
		clientID    string
		redirectURI string
		wantPassed  bool
	}{
		{name: "localhost without a port", clientID: "desktop", redirectURI: "http://localhost/", wantPassed: true},
		{name: "localhost with a port", clientID: "desktop", redirectURI: "http://localhost:51515/", wantPassed: true},
		{name: "IPv4 loopback without a port", clientID: "desktop", redirectURI: "http://127.0.0.1/", wantPassed: true},
		{name: "IPv4 loopback with a port and no path", clientID: "desktop", redirectURI: "http://127.0.0.1:51515", wantPassed: true},
		{name: "IPv6 loopback without a port", clientID: "desktop", redirectURI: "http://[::1]/", wantPassed: true},
		{name: "IPv6 loopback with a port", clientID: "desktop", redirectURI: "http://[::1]:51515/", wantPassed: true},
		{name: "loopback with a path and a query", clientID: "desktop", redirectURI: "http://127.0.0.1:51515/callback?state=abc", wantPassed: true},
		{name: "registered path with a port", clientID: "cli", redirectURI: "http://localhost:51515/callback", wantPassed: true},
		{name: "registered path on another loopback host than the registered one", clientID: "cli", redirectURI: "http://127.0.0.1:51515/callback", wantPassed: true},
		{name: "registered path with a query", clientID: "cli", redirectURI: "http://localhost:51515/callback?state=abc", wantPassed: true},
		{name: "another path than the registered one", clientID: "cli", redirectURI: "http://localhost:51515/other"},
		{name: "registered path with a trailing slash", clientID: "cli", redirectURI: "http://localhost:51515/callback/"},
		{name: "loopback address as the user info of another host", clientID: "desktop", redirectURI: "http://localhost:8080@evil.example.org/"},
		{name: "host name that starts with localhost", clientID: "desktop", redirectURI: "http://localhost.evil.example.org:51515/"},
		{name: "another address of the loopback network", clientID: "desktop", redirectURI: "http://127.0.0.2:51515/"},
		{name: "https on a loopback address", clientID: "desktop", redirectURI: "https://localhost:51515/"},
	}

	registry := newTestRegistry(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := gomega.NewWithT(t)
			passed := false
			next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				passed = true
				w.WriteHeader(http.StatusFound)
			})
			query := url.Values{"client_id": {tt.clientID}, "redirect_uri": {tt.redirectURI}}
			req := httptest.NewRequest(http.MethodGet, "/konnect/v1/authorize?"+query.Encode(), nil)
			rec := httptest.NewRecorder()

			middleware.ValidateRedirectURI(registry, log.NopLogger())(next).ServeHTTP(rec, req)

			g.Expect(passed).To(gomega.Equal(tt.wantPassed))
			if tt.wantPassed {
				g.Expect(rec.Code).To(gomega.Equal(http.StatusFound))
			} else {
				g.Expect(rec.Code).To(gomega.Equal(http.StatusBadRequest))
			}
		})
	}
}
