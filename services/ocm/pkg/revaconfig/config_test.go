package revaconfig

import (
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/pkg/config/binder"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/pkg/shared"
	"github.com/opencloud-eu/opencloud/services/ocm/pkg/config/defaults"
)

func TestNotificationConfigReachesSenderAndVerifier(t *testing.T) {
	root := t.TempDir()
	t.Setenv("OC_BASE_DATA_PATH", root)
	cfg := defaults.DefaultConfig()
	cfg.Commons = &shared.Commons{OpenCloudURL: "https://local.example:8443"}
	defaults.EnsureDefaults(cfg)
	require.Equal(t, filepath.Join(root, "ocm", "httpsig-ed25519.pem"), cfg.HTTPSigKeyFile)

	legacy := OCMConfigFromStruct(cfg, log.NopLogger())
	httpServices := mapAt(t, legacy, "http", "services")
	require.Equal(t, "", mapAt(t, httpServices, "wellknown", "ocmprovider")["http_sig_key_file"])
	receiver := mapAt(t, httpServices, "ocmd")
	sender := mapAt(t, legacy, "grpc", "services", "ocmshareprovider")
	for _, service := range []map[string]any{receiver, sender} {
		require.Equal(t, false, service["standard_notifications"])
		require.Equal(t, "permissive", service["notifications_signature_mode"])
	}

	sources := fstest.MapFS{"ocm.yaml": {Data: []byte(`
ocmd:
  standard_notifications: true
  notifications_signature_mode: strict
  notification_private_peers:
    "peer.example:9443":
      - "192.168.10.3:9443"
      - "[::1]:9443"
`)}}
	require.NoError(t, binder.BindSourcesToStructsFS(sources, "ocm.yaml", "ocm", cfg))
	privatePeers := map[string][]string{"peer.example:9443": {"192.168.10.3:9443", "[::1]:9443"}}
	require.Equal(t, privatePeers, cfg.OCMD.NotificationPrivatePeers)
	rcfg := OCMConfigFromStruct(cfg, log.NopLogger())
	httpServices = mapAt(t, rcfg, "http", "services")
	discovery := mapAt(t, httpServices, "wellknown", "ocmprovider")
	receiver = mapAt(t, httpServices, "ocmd")
	sender = mapAt(t, rcfg, "grpc", "services", "ocmshareprovider")

	require.Equal(t, cfg.HTTPSigKeyFile, discovery["http_sig_key_file"])
	require.Equal(t, cfg.HTTPSigKeyFile, sender["http_sig_key_file"])
	require.NotContains(t, receiver, "http_sig_key_file")
	require.Equal(t, cfg.Commons.OpenCloudURL, receiver["oc_url"])
	require.Equal(t, "local.example:8443", sender["provider_domain"])
	for _, service := range []map[string]any{receiver, sender} {
		require.Equal(t, true, service["standard_notifications"])
		require.Equal(t, "strict", service["notifications_signature_mode"])
		require.Equal(t, cfg.OCMD.NotificationPrivatePeers, service["notification_private_peers"])
	}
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
