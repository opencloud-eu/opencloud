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

func TestHTTPSigConfigReachesRevaServices(t *testing.T) {
	root := t.TempDir()
	t.Setenv("OC_BASE_DATA_PATH", root)
	t.Setenv("OC_CONFIG_DIR", root)
	t.Setenv("OC_SERVICE_ACCOUNT_ID", "test-id")
	t.Setenv("OC_SERVICE_ACCOUNT_SECRET", "test-secret")
	for _, name := range []string{"OCM_HTTP_SIG_ENABLED", "OCM_HTTP_SIG_MODE", "OCM_HTTP_SIG_KEY_FILE"} {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
	const endpoint = "https://local.example:8443"
	parse := func(t *testing.T) map[string]any {
		t.Helper()
		cfg := defaults.DefaultConfig()
		cfg.Commons = &shared.Commons{OpenCloudURL: endpoint}
		require.NoError(t, parser.ParseConfig(cfg))
		return OCMConfigFromStruct(cfg, log.NopLogger())
	}

	assertWiring := func(t *testing.T, cfg map[string]any, enabled bool, mode, key string, peers map[string][]string) {
		t.Helper()
		httpServices := mapAt(t, cfg, "http", "services")
		discovery := mapAt(t, httpServices, "wellknown", "ocmprovider")
		receiver := mapAt(t, httpServices, "ocmd")
		rpcServices := mapAt(t, cfg, "grpc", "services")
		shares := mapAt(t, rpcServices, "ocmshareprovider")
		invites := mapAt(t, rpcServices, "ocminvitemanager")
		for _, service := range []map[string]any{discovery, receiver} {
			require.Equal(t, mode, service["http_sig_mode"])
			require.Equal(t, endpoint, service["endpoint"])
		}
		require.Equal(t, enabled, receiver["http_sig"])
		require.NotContains(t, receiver, "signing_key")
		require.NotContains(t, receiver, "insecure")
		for _, service := range []map[string]any{shares, invites, discovery} {
			require.Equal(t, key, service["signing_key"])
		}
		require.NotContains(t, shares, "http_sig")
		require.NotContains(t, shares, "http_sig_mode")
		require.Equal(t, "local.example:8443", shares["provider_domain"])
		if peers != nil {
			require.Equal(t, peers, receiver["http_sig_private_peers"])
			require.Equal(t, peers, shares["http_sig_private_peers"])
			require.Equal(t, peers, invites["http_sig_private_peers"])
		}
	}

	t.Run("default off", func(t *testing.T) {
		assertWiring(t, parse(t), false, "permissive", "", nil)
	})

	require.NoError(t, os.WriteFile(filepath.Join(root, "ocm.yaml"), []byte(`
http_sig_enabled: true
http_sig_mode: strict
http_sig_private_peers:
  "peer.example:9443":
    - "192.168.10.3:9443"
    - "[::1]:9443"
`), 0600))
	peers := map[string][]string{"peer.example:9443": {"192.168.10.3:9443", "[::1]:9443"}}
	t.Run("top-level YAML", func(t *testing.T) {
		assertWiring(t, parse(t), true, "strict", filepath.Join(root, "ocm", "httpsig-ed25519.pem"), peers)
	})
	t.Run("environment takes precedence", func(t *testing.T) {
		t.Setenv("OCM_HTTP_SIG_ENABLED", "false")
		t.Setenv("OCM_HTTP_SIG_MODE", "permissive")
		t.Setenv("OCM_HTTP_SIG_KEY_FILE", filepath.Join(root, "env.pem"))
		assertWiring(t, parse(t), false, "permissive", "", peers)

		t.Setenv("OCM_HTTP_SIG_ENABLED", "true")
		assertWiring(t, parse(t), true, "permissive", filepath.Join(root, "env.pem"), peers)
	})
}

func TestInviteManagerUsesExistingOCMEventSettings(t *testing.T) {
	cfg := defaults.DefaultConfig()
	cfg.Commons = &shared.Commons{OpenCloudURL: "https://local.example"}
	defaults.EnsureDefaults(cfg)
	cfg.Events = config.Events{
		Endpoint: "broker.example:4222", Cluster: "test-cluster",
		EnableTLS: true, TLSInsecure: true, TLSRootCACertificate: "/example/ca.pem",
		AuthUsername: "test-user", AuthPassword: "test-password",
	}
	mapped := OCMConfigFromStruct(cfg, log.NopLogger())
	mesh := mapAt(t, mapped, "http", "services", "sciencemesh", "events")
	require.Equal(t, mesh, mapAt(t, mapped, "grpc", "services", "ocminvitemanager", "events"))
	require.Equal(t, "", mapAt(t, mapped, "grpc", "services", "ocminvitemanager")["signing_key"])
}

func mapAt(t *testing.T, data map[string]any, keys ...string) map[string]any {
	t.Helper()
	for _, key := range keys {
		value, ok := data[key].(map[string]any)
		require.True(t, ok, "missing config map %q", key)
		data = value
	}
	return data
}
