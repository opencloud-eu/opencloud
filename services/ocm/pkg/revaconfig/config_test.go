package revaconfig

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/pkg/shared"
	"github.com/opencloud-eu/opencloud/services/ocm/pkg/config"
	"github.com/opencloud-eu/opencloud/services/ocm/pkg/config/defaults"
	"github.com/opencloud-eu/opencloud/services/ocm/pkg/config/parser"
)

func TestReceivedStorageServiceAccount(t *testing.T) {
	cfg := defaults.DefaultConfig()
	cfg.Commons = &shared.Commons{}
	defaults.EnsureDefaults(cfg)
	cfg.ServiceAccount = config.ServiceAccount{ID: "id", Secret: "secret"}

	m := OCMConfigFromStruct(cfg, log.NopLogger())
	for protocol, service := range map[string]string{"http": "dataprovider", "grpc": "storageprovider"} {
		services := m[protocol].(map[string]any)["services"].(map[string]any)
		driver := services[service].(map[string]any)["drivers"].(map[string]any)["ocmreceived"].(map[string]any)
		require.Equal(t, "id", driver["service_account_id"], service)
		require.Equal(t, "secret", driver["service_account_secret"], service)
	}
}

func TestHTTPSigConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("OC_CONFIG_DIR", dir)
	t.Setenv("OCM_SERVICE_ACCOUNT_ID", "id")
	t.Setenv("OCM_SERVICE_ACCOUNT_SECRET", "secret")
	t.Setenv("OCM_HTTP_SIG_KEY_FILE", "/key.pem")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ocm.yaml"), []byte("http_sig_private_peers:\n  peer.example:\n    - 10.0.0.1:443\n"), 0o600))

	for _, tc := range []struct {
		enabled, mode, key string
		wantErr            bool
	}{
		{enabled: "false", mode: "permissive"},
		{enabled: "true", mode: "permissive", key: "/key.pem"},
		{enabled: "true", mode: "strict", key: "/key.pem"},
		{enabled: "false", mode: "strict", wantErr: true},
		{enabled: "true", mode: "sometimes", wantErr: true},
	} {
		t.Run(tc.enabled+" "+tc.mode, func(t *testing.T) {
			t.Setenv("OCM_HTTP_SIG_ENABLED", tc.enabled)
			t.Setenv("OCM_HTTP_SIG_MODE", tc.mode)
			cfg := defaults.DefaultConfig()
			cfg.Commons = &shared.Commons{OpenCloudURL: "https://cloud.example"}
			if err := parser.ParseConfig(cfg); tc.wantErr {
				require.ErrorContains(t, err, "OCM_HTTP_SIG_MODE")
				return
			} else {
				require.NoError(t, err)
			}
			c := OCMConfigFromStruct(cfg, log.NopLogger())
			http := c["http"].(map[string]any)["services"].(map[string]any)
			grpc := c["grpc"].(map[string]any)["services"].(map[string]any)
			ocmd := http["ocmd"].(map[string]any)
			require.Equal(t, tc.enabled == "true", ocmd["http_sig"])
			require.Equal(t, tc.mode, ocmd["http_sig_mode"])
			require.Equal(t, "https://cloud.example", ocmd["endpoint"])
			require.Equal(t, map[string][]string{"peer.example": {"10.0.0.1:443"}}, ocmd["http_sig_private_peers"])
			wellknown := http["wellknown"].(map[string]any)["ocmprovider"].(map[string]any)
			require.Equal(t, tc.mode, wellknown["http_sig_mode"])
			received := func(service any) map[string]any {
				return service.(map[string]any)["drivers"].(map[string]any)["ocmreceived"].(map[string]any)
			}
			storage, data := received(grpc["storageprovider"]), received(http["dataprovider"])
			for _, s := range []any{wellknown, grpc["ocminvitemanager"], grpc["ocmshareprovider"], storage, data} {
				require.Equal(t, tc.key, s.(map[string]any)["signing_key"])
			}
			for _, s := range []map[string]any{storage, data} {
				require.Equal(t, "cloud.example", s["provider_domain"])
				require.Equal(t, ocmd["http_sig_private_peers"], s["http_sig_private_peers"])
			}
		})
	}

	for _, entry := range []string{`{"https://peer.example": ["10.0.0.1:443"]}`, `{"peer.example": ["10.0.0.1"]}`} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "ocm.yaml"), []byte("http_sig_private_peers: "+entry), 0o600))
		require.ErrorContains(t, parser.ParseConfig(defaults.DefaultConfig()), "http_sig_private_peers", entry)
	}
}
