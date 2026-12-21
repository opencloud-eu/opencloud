package svc

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/libregraph/lico/identity/clients"
	"github.com/onsi/gomega"
	"github.com/sirupsen/logrus"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/idp/pkg/config"
)

// TestInitMuxValidatesRedirectURI checks which routes check the redirect_uri:
// the ones of the OpenID Connect provider, but not the sign-in page.
func TestInitMuxValidatesRedirectURI(t *testing.T) {
	g := gomega.NewWithT(t)

	assetDir := t.TempDir()
	g.Expect(os.MkdirAll(filepath.Join(assetDir, "identifier"), 0o755)).To(gomega.Succeed())
	g.Expect(os.WriteFile(filepath.Join(assetDir, "identifier", "index.html"), []byte("<html>__PATH_PREFIX__</html>"), 0o644)).To(gomega.Succeed())

	logger := logrus.New()
	logger.SetOutput(io.Discard)
	registry, err := clients.NewRegistry(context.Background(), nil, "", false, 0, nil, logger)
	g.Expect(err).ToNot(gomega.HaveOccurred())
	g.Expect(registry.Register(&clients.ClientRegistration{
		ID:           "web",
		RedirectURIs: []string{"https://cloud.example.com/oidc-callback.html"},
	})).To(gomega.Succeed())

	providerCalled := false
	provider := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		providerCalled = true
		w.WriteHeader(http.StatusFound)
	})

	idp := IDP{
		logger: log.NopLogger(),
		config: &config.Config{},
		assets: http.Dir(assetDir),
		tp:     noop.NewTracerProvider(),
	}
	g.Expect(idp.initMux(context.Background(), nil, provider, registry, Options{Logger: log.NopLogger()})).To(gomega.Succeed())

	tests := []struct {
		name           string
		path           string
		redirectURI    string
		wantStatus     int
		wantToProvider bool
	}{
		{"provider with a registered redirect_uri", "/konnect/v1/authorize", "https://cloud.example.com/oidc-callback.html", http.StatusFound, true},
		{"provider with an unregistered redirect_uri", "/konnect/v1/authorize", "https://evil.example.org/", http.StatusBadRequest, false},
		{"sign-in page", "/signin/v1/identifier", "https://evil.example.org/", http.StatusOK, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := gomega.NewWithT(t)
			providerCalled = false
			query := url.Values{"client_id": {"web"}, "redirect_uri": {tt.redirectURI}}
			rec := httptest.NewRecorder()

			idp.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path+"?"+query.Encode(), nil))

			g.Expect(rec.Code).To(gomega.Equal(tt.wantStatus))
			g.Expect(providerCalled).To(gomega.Equal(tt.wantToProvider))
		})
	}
}
