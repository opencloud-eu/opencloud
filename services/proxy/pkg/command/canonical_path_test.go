package command

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/pkg/shared"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config/defaults"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/metrics"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/router"
	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel/trace"
)

// Test the production middleware chain: the malformed public path would otherwise
// authenticate as a public share while the router selects a protected DAV route.
func TestProxyRejectsNonCanonicalPaths(t *testing.T) {
	cfg := defaults.FullDefaultConfig()
	cfg.Commons = &shared.Commons{
		OpenCloudURL:     "https://cloud.example.test",
		URLSigningSecret: "test-url-signing-secret",
	}
	cfg.TransferSecret = "test-transfer-secret"
	cfg.Policies = defaults.DefaultPolicies()
	// The documented Radicale integration trusts the remote user header.
	cfg.Policies[0].Routes = append(cfg.Policies[0].Routes, config.Route{
		Endpoint:         "/caldav/",
		Service:          "radicale",
		RemoteUserHeader: "X-Remote-User",
		SkipXAccessToken: true,
	})
	cfg.OIDC.Issuer = ""
	cfg.AuthMiddleware.AllowAppAuth = false

	oldRegisterer := prometheus.DefaultRegisterer
	prometheus.DefaultRegisterer = prometheus.NewRegistry()
	t.Cleanup(func() { prometheus.DefaultRegisterer = oldRegisterer })
	logger := log.NopLogger()
	m, err := metrics.New(func(yield func(config.Route) bool) {
		for _, policy := range cfg.Policies {
			for _, route := range policy.Routes {
				if !yield(route) {
					return
				}
			}
		}
	}, &logger)
	if err != nil {
		t.Fatal(err)
	}
	chain, err := loadMiddlewares(logger, cfg, nil, nil, nil, trace.NewNoopTracerProvider(), *m, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	var forwardedService string
	handler := chain.Then(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwardedService = router.ContextRoutingInfo(r.Context()).Service()
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, tt := range []struct {
		name          string
		path          string
		gatewayTarget string
		forwardedHTTP bool
		status        int
		service       string
	}{
		{"public share", "/dav/public-files/share", "", false, http.StatusNoContent, "eu.opencloud.web.frontend"},
		{"public share with repeated slashes", "//dav//public-files/share", "", false, http.StatusNoContent, "eu.opencloud.web.frontend"},
		{"protected DAV", "/dav/files/alice", "", false, http.StatusUnauthorized, ""},
		{"protected DAV with repeated slashes", "//dav//files/alice", "", false, http.StatusUnauthorized, ""},
		{"encoded separator is matched decoded", "/dav/public-files%2Fshare", "", false, http.StatusNoContent, "eu.opencloud.web.frontend"},
		{"escaped group ID on protected Graph route", "/graph/v1.0/groups/Mgmt%2F%2FNSW%2FSydney", "", false, http.StatusUnauthorized, ""},
		{"escaped group ID containing a parent segment", "/graph/v1.0/groups/var%2F..%2Fetc", "", false, http.StatusUnauthorized, ""},
		{"escaped group ID containing an escaped parent segment", "/graph/v1.0/groups/var%2f%2e%2e%2fetc", "", false, http.StatusUnauthorized, ""},
		{"protected CalDAV", "/caldav/dennis/", "", false, http.StatusUnauthorized, ""},
		{"escaped separator traversal from archiver to CalDAV", "/archiver/..%2fcaldav/dennis/", "", false, http.StatusUnauthorized, ""},
		{"public OCM path", "/ocm/admin", "", false, http.StatusNoContent, "eu.opencloud.web.ocm"},
		{"escaped separator traversal from public path to CalDAV", "/ocm/..%2fcaldav/admin", "", false, http.StatusBadRequest, ""},
		{"escaped traversal out of unprotected route", "/status.php/%2e%2e/remote.php/dav/files/alice", "", false, http.StatusBadRequest, ""},
		// Reva cleans the decoded path and would serve the protected
		// /remote.php/dav/files/alice without a user.
		{"escaped separator traversal out of unprotected route", "/status.php%2f..%2fremote.php/dav/files/alice", "", false, http.StatusBadRequest, ""},
		{"escaped repeated slash on unprotected route", "/status.php%2f%2fremote.php", "", false, http.StatusBadRequest, ""},
		{"escaped separator traversal out of public path", "/dav/public-files/x%2f..%2f..%2f..%2fremote.php/dav/files/alice", "", false, http.StatusBadRequest, ""},
		{"escaped separator on public path", "/dav/public-files/share/dir%2Ffile.txt", "", false, http.StatusNoContent, "eu.opencloud.web.frontend"},
		{"encoded separator is decoded for Graph", "/graph%2fv1.0", "", false, http.StatusUnauthorized, ""},
		{"traversal out of public", "/dav/public-files/../../dav/files/alice", "", false, http.StatusBadRequest, ""},
		{"traversal into public", "/dav/files/../../dav/public-files/share", "", false, http.StatusBadRequest, ""},
		{"noncanonical before HTTPS redirect", "/dav/../dav/files/alice", "", true, http.StatusBadRequest, ""},
		{"canonical HTTPS redirect", "/dav/files/alice", "", true, http.StatusPermanentRedirect, ""},
		{"gateway public share", "", "http://storage.test/dav/public-files/share", false, http.StatusNoContent, "eu.opencloud.web.frontend"},
		{"gateway protected DAV", "", "http://storage.test/dav/files/alice", false, http.StatusUnauthorized, ""},
		{"gateway traversal out of public", "", "http://storage.test/dav/public-files/../../dav/files/alice", false, http.StatusBadRequest, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			forwardedService = ""
			path := tt.path
			if tt.gatewayTarget != "" {
				token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
					"target": tt.gatewayTarget,
					"exp":    time.Now().Add(time.Hour).Unix(),
				})
				signed, err := token.SignedString([]byte(cfg.TransferSecret))
				if err != nil {
					t.Fatal(err)
				}
				path = "/data/" + signed
			}
			req := httptest.NewRequest(http.MethodGet, "http://example.test"+path, nil)
			if tt.forwardedHTTP {
				req.Header.Set("X-Forwarded-Proto", "http")
			}
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)
			if rr.Code != tt.status || forwardedService != tt.service {
				t.Errorf("status = %d, forwarded service = %q; want %d, %q", rr.Code, forwardedService, tt.status, tt.service)
			}
			if tt.status == http.StatusBadRequest && rr.Header().Get("Location") != "" {
				t.Errorf("rejected request was redirected to %q", rr.Header().Get("Location"))
			}
		})
	}
}
