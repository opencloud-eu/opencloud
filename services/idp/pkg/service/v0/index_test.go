package svc

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/gomega"
	"golang.org/x/net/html"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/idp/pkg/config"
)

// TestIndexReplacesPlaceholders checks that the sign-in page is served with
// every placeholder of the template replaced.
func TestIndexReplacesPlaceholders(t *testing.T) {
	g := gomega.NewWithT(t)

	assetDir := t.TempDir()
	g.Expect(os.MkdirAll(filepath.Join(assetDir, "identifier"), 0o755)).To(gomega.Succeed())
	// the real template, so that a placeholder added to it later is checked too
	template, err := os.ReadFile(filepath.Join("..", "..", "..", "public", "index.html"))
	g.Expect(err).ToNot(gomega.HaveOccurred())
	g.Expect(os.WriteFile(filepath.Join(assetDir, "identifier", "index.html"), template, 0o644)).To(gomega.Succeed())

	cfg := &config.Config{}
	cfg.Asset.LoginBackgroundUrl = "https://cloud.example.com/background.jpg"
	cfg.Service.PasswordResetURI = "https://cloud.example.com/reset"
	idp := IDP{
		logger: log.NopLogger(),
		config: cfg,
		assets: http.Dir(assetDir),
	}

	index, err := idp.Index()
	g.Expect(err).ToNot(gomega.HaveOccurred())

	rec := httptest.NewRecorder()
	index.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/signin/v1/identifier", nil))

	g.Expect(rec.Code).To(gomega.Equal(http.StatusOK))
	body := rec.Body.String()
	g.Expect(body).ToNot(gomega.MatchRegexp(`__[A-Z_]+__`))
	g.Expect(body).To(gomega.ContainSubstring(`data-path-prefix="/signin/v1"`))
	g.Expect(body).To(gomega.ContainSubstring(`data-bg-img="https://cloud.example.com/background.jpg"`))
	g.Expect(body).To(gomega.ContainSubstring(`passwort-reset-link="https://cloud.example.com/reset"`))
	g.Expect(body).To(gomega.MatchRegexp(`<meta property="csp-nonce" content="[^"]+"`))
}

// TestIndexListsAuthorities checks that the sign-in page gets the ID and the
// name of every authority, but nothing else of its configuration.
func TestIndexListsAuthorities(t *testing.T) {
	g := gomega.NewWithT(t)

	assetDir := t.TempDir()
	g.Expect(os.MkdirAll(filepath.Join(assetDir, "identifier"), 0o755)).To(gomega.Succeed())
	template := []byte(`<main data-authorities="__AUTHORITIES__"></main>`)
	g.Expect(os.WriteFile(filepath.Join(assetDir, "identifier", "index.html"), template, 0o644)).To(gomega.Succeed())

	idp := IDP{
		logger: log.NopLogger(),
		config: &config.Config{
			Authorities: []config.Authority{
				{ID: "pocket-id", Name: `Pocket "ID" <1>`, Iss: "https://id.example.com", ClientID: "opencloud", ClientSecret: "s3cret"},
				{ID: "keycloak", Iss: "https://keycloak.example.com", ClientID: "opencloud"},
			},
		},
		assets: http.Dir(assetDir),
	}

	index, err := idp.Index()
	g.Expect(err).ToNot(gomega.HaveOccurred())

	rec := httptest.NewRecorder()
	index.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/signin/v1/identifier", nil))

	doc, err := html.Parse(rec.Body)
	g.Expect(err).ToNot(gomega.HaveOccurred())
	var authorities string
	for n := range doc.Descendants() {
		for _, a := range n.Attr {
			if a.Key == "data-authorities" {
				authorities = a.Val
			}
		}
	}
	g.Expect(authorities).To(gomega.MatchJSON(`[
		{"id": "pocket-id", "name": "Pocket \"ID\" <1>"},
		{"id": "keycloak", "name": "keycloak"}
	]`))
}
