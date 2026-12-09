package middleware

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
	"gotest.tools/v3/assert"
	"gotest.tools/v3/assert/cmp"
)

func TestSecurityStrictTransportSecurity(t *testing.T) {
	tests := []struct {
		name    string
		opts    SecurityOptions
		url     string
		headers map[string]string
		want    string
	}{
		{
			name: "https request gets the full header including subdomains",
			url:  "https://cloud.example.com/",
			want: "max-age=315360000; includeSubDomains; preload",
		},
		{
			name: "plain http request gets no header",
			url:  "http://cloud.example.com/",
			want: "",
		},
		{
			name:    "plain http request with X-Forwarded-Proto gets no header",
			url:     "http://cloud.example.com/",
			headers: map[string]string{"X-Forwarded-Proto": "https"},
			want:    "",
		},
		{
			name: "forced: plain http request gets the full header",
			opts: SecurityOptions{ForceStrictTransportSecurity: true},
			url:  "http://cloud.example.com/",
			want: "max-age=315360000; includeSubDomains; preload",
		},
		{
			name: "forced: https request gets the full header",
			opts: SecurityOptions{ForceStrictTransportSecurity: true},
			url:  "https://cloud.example.com/",
			want: "max-age=315360000; includeSubDomains; preload",
		},
	}

	cspConfig := &config.CSP{Directives: map[string][]string{"default-src": {"'none'"}}}
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := Security(cspConfig, tt.opts)(next)
			req := httptest.NewRequest(http.MethodGet, tt.url, nil)
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			assert.Equal(t, rec.Code, http.StatusOK)
			assert.Equal(t, rec.Header().Get("Strict-Transport-Security"), tt.want)
		})
	}
}

func TestSecurityXSSProtection(t *testing.T) {
	cspConfig := &config.CSP{Directives: map[string][]string{"default-src": {"'none'"}}}
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler := Security(cspConfig, SecurityOptions{})(next)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://cloud.example.com/", nil))

	assert.Equal(t, rec.Code, http.StatusOK)
	// "0", not left out: without the header, old browsers that still have an
	// XSS filter turn it on, and the filter can make safe pages vulnerable
	assert.DeepEqual(t, rec.Header().Values("X-XSS-Protection"), []string{"0"})
}

func TestLoadCSPConfig(t *testing.T) {
	// setup test env
	presetYaml := `
directives:
  frame-src:
    - '''self'''
    - 'https://embed.diagrams.net/'
    - 'https://${ONLYOFFICE_DOMAIN|onlyoffice.opencloud.test}/'
    - 'https://${COLLABORA_DOMAIN|collabora.opencloud.test}/'
`

	customYaml := `
directives:
  img-src:
    - '''self'''
    - 'data:'
  frame-src:
    - 'https://some.custom.domain/'
`
	config, err := loadCSPConfig([]byte(presetYaml), []byte(customYaml))
	if err != nil {
		t.Error(err)
	}
	assert.Assert(t, cmp.Contains(config.Directives["frame-src"], "'self'"))
	assert.Assert(t, cmp.Contains(config.Directives["frame-src"], "https://embed.diagrams.net/"))
	assert.Assert(t, cmp.Contains(config.Directives["frame-src"], "https://onlyoffice.opencloud.test/"))
	assert.Assert(t, cmp.Contains(config.Directives["frame-src"], "https://collabora.opencloud.test/"))

	assert.Assert(t, cmp.Contains(config.Directives["img-src"], "'self'"))
	assert.Assert(t, cmp.Contains(config.Directives["img-src"], "data:"))
}

func writeCSPFile(t *testing.T, path string, frameSrc string) {
	t.Helper()
	assert.NilError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	content := "directives:\n  frame-src:\n    - '" + frameSrc + "'\n"
	assert.NilError(t, os.WriteFile(path, []byte(content), 0o600))
}

func TestLoadCSPConfigFromLocations(t *testing.T) {
	dir := t.TempDir()
	writeCSPFile(t, filepath.Join(dir, "csp.yaml"), "https://global.test/")
	writeCSPFile(t, filepath.Join(dir, "apps", "a", "csp.yaml"), "https://a.test/")
	writeCSPFile(t, filepath.Join(dir, "apps", "b", "csp.yaml"), "https://b.test/")

	t.Run("single path", func(t *testing.T) {
		cspConfig, err := LoadCSPConfig(&config.Config{CSPConfigFileLocation: []string{filepath.Join(dir, "csp.yaml")}})
		assert.NilError(t, err)
		assert.Assert(t, cmp.Contains(cspConfig.Directives["frame-src"], "'self'"))
		assert.Assert(t, cmp.Contains(cspConfig.Directives["frame-src"], "https://global.test/"))
	})

	t.Run("list of path and glob", func(t *testing.T) {
		location := []string{filepath.Join(dir, "csp.yaml"), filepath.Join(dir, "apps", "*", "csp.yaml")}
		cspConfig, err := LoadCSPConfig(&config.Config{CSPConfigFileLocation: location})
		assert.NilError(t, err)
		frameSrc := cspConfig.Directives["frame-src"]
		assert.Assert(t, cmp.Contains(frameSrc, "'self'"))
		assert.DeepEqual(t, frameSrc[len(frameSrc)-3:], []string{"https://global.test/", "https://a.test/", "https://b.test/"})
	})

	t.Run("glob without matches is ignored", func(t *testing.T) {
		cspConfig, err := LoadCSPConfig(&config.Config{CSPConfigFileLocation: []string{filepath.Join(dir, "none", "*", "csp.yaml")}})
		assert.NilError(t, err)
		assert.Assert(t, cmp.Contains(cspConfig.Directives["frame-src"], "'self'"))
	})

	t.Run("empty locations are skipped", func(t *testing.T) {
		location := []string{filepath.Join(dir, "csp.yaml"), "", " "}
		cspConfig, err := LoadCSPConfig(&config.Config{CSPConfigFileLocation: location})
		assert.NilError(t, err)
		assert.Assert(t, cmp.Contains(cspConfig.Directives["frame-src"], "https://global.test/"))
	})

	t.Run("missing path fails", func(t *testing.T) {
		_, err := LoadCSPConfig(&config.Config{CSPConfigFileLocation: []string{filepath.Join(dir, "missing.yaml")}})
		assert.Assert(t, os.IsNotExist(err))
	})

	t.Run("override replaces the default and ignores locations", func(t *testing.T) {
		cspConfig, err := LoadCSPConfig(&config.Config{
			CSPConfigFileLocation:         []string{filepath.Join(dir, "apps", "a", "csp.yaml")},
			CSPConfigFileOverrideLocation: []string{filepath.Join(dir, "csp.yaml")},
		})
		assert.NilError(t, err)
		assert.DeepEqual(t, cspConfig.Directives["frame-src"], []string{"https://global.test/"})
	})

	t.Run("override list of path and glob", func(t *testing.T) {
		location := []string{filepath.Join(dir, "csp.yaml"), filepath.Join(dir, "apps", "*", "csp.yaml")}
		cspConfig, err := LoadCSPConfig(&config.Config{CSPConfigFileOverrideLocation: location})
		assert.NilError(t, err)
		assert.DeepEqual(t, cspConfig.Directives["frame-src"], []string{"https://global.test/", "https://a.test/", "https://b.test/"})
	})

	t.Run("override without any file fails", func(t *testing.T) {
		_, err := LoadCSPConfig(&config.Config{CSPConfigFileOverrideLocation: []string{filepath.Join(dir, "none", "*", "csp.yaml")}})
		assert.ErrorContains(t, err, "no CSP configuration file found")
	})
}
