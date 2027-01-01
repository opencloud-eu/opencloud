package revaconfig

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/pkg/shared"
	"github.com/opencloud-eu/opencloud/services/ocm/pkg/config"
	"github.com/opencloud-eu/opencloud/services/ocm/pkg/config/defaults"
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
