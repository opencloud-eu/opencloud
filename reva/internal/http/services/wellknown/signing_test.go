// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package wellknown

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/httpsig"
)

func TestDiscoveryAnnouncesSigning(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key.pem")
	key, err := httpsig.LoadOrCreateKey(path)
	require.NoError(t, err)
	jwks, err := key.JWKS()
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		key, mode string
		criteria  []string
	}{
		"off":        {},
		"permissive": {key: path, mode: "permissive"},
		"strict":     {key: path, mode: "strict", criteria: []string{"must-use-http-sig"}},
	} {
		t.Run(name, func(t *testing.T) {
			log := zerolog.Nop()
			s, err := New(map[string]any{"ocmprovider": map[string]any{
				"endpoint": "https://cloud.example", "ocm_prefix": "mesh", "signing_key": tc.key, "http_sig_mode": tc.mode,
			}}, &log)
			require.NoError(t, err)
			get := func(path string) *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
				return w
			}
			var d OcmDiscoveryData
			require.NoError(t, json.Unmarshal(get("/.well-known/ocm").Body.Bytes(), &d))
			require.Equal(t, tc.criteria, d.Criteria)
			w := get("/.well-known/jwks.json")
			if tc.key == "" {
				require.NotContains(t, d.Capabilities, "http-sig")
				require.Empty(t, d.JWKSURI)
				require.NotContains(t, d.Capabilities, "exchange-token")
				require.Empty(t, d.TokenEndPoint)
				require.Equal(t, http.StatusNotFound, w.Code)
				return
			}
			require.Contains(t, d.Capabilities, "http-sig")
			require.Contains(t, d.Capabilities, "exchange-token")
			require.Equal(t, "https://cloud.example/mesh/token", d.TokenEndPoint)
			require.Equal(t, "https://cloud.example/.well-known/jwks.json", d.JWKSURI)
			require.JSONEq(t, string(jwks), w.Body.String())
		})
	}
}
