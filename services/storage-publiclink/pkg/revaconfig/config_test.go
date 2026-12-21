package revaconfig

import (
	"testing"
	"time"

	"github.com/opencloud-eu/opencloud/pkg/shared"
	"github.com/opencloud-eu/opencloud/services/storage-publiclink/pkg/config"
	"github.com/opencloud-eu/opencloud/services/storage-publiclink/pkg/config/defaults"
	"github.com/stretchr/testify/require"
)

func defaultConfig() *config.Config {
	cfg := defaults.DefaultConfig()
	cfg.Commons = &shared.Commons{}
	defaults.EnsureDefaults(cfg)
	defaults.Sanitize(cfg)
	return cfg
}

// publicSharesManager returns the configuration of the auth manager for public shares.
func publicSharesManager(t *testing.T, cfg *config.Config) map[string]any {
	t.Helper()
	m := StoragePublicLinkConfigFromStruct(cfg)
	for _, key := range []string{"grpc", "services", "authprovider", "auth_managers", "publicshares"} {
		next, ok := m[key].(map[string]any)
		require.True(t, ok, "missing %q", key)
		m = next
	}
	return m
}

func TestBruteForceProtectionDefaults(t *testing.T) {
	manager := publicSharesManager(t, defaultConfig())

	// 5 wrong passwords an hour, counted in the store all instances share
	require.Equal(t, time.Hour, manager["brute_force_time_gap"])
	require.Equal(t, 5, manager["brute_force_max_attempts"])
	require.Equal(t, "nats-js-kv", manager["store_type"])
	require.Equal(t, []string{"127.0.0.1:9233"}, manager["store_nodes"])
	require.Equal(t, "storage-publiclink", manager["store_database"])
	require.Equal(t, "brute-force-protection", manager["store_table"])
	require.Equal(t, "", manager["store_username"])
	require.Equal(t, "", manager["store_password"])
	require.Equal(t, false, manager["store_enable_tls"])
	require.Equal(t, false, manager["store_tls_insecure"])
	require.Equal(t, "", manager["store_tls_root_ca_certificate"])
}

func TestBruteForceProtectionSettings(t *testing.T) {
	cfg := defaultConfig()
	cfg.BruteForce = config.BruteForce{TimeGap: 10 * time.Minute, MaxAttempts: 3}
	cfg.Store = config.Store{
		Store:                "memory",
		Nodes:                []string{"nats-1:4222", "nats-2:4222"},
		Database:             "database",
		Table:                "table",
		AuthUsername:         "user",
		AuthPassword:         "secret",
		EnableTLS:            true,
		TLSInsecure:          true,
		TLSRootCACertificate: "/certs/ca.pem",
	}

	manager := publicSharesManager(t, cfg)

	require.Equal(t, 10*time.Minute, manager["brute_force_time_gap"])
	require.Equal(t, 3, manager["brute_force_max_attempts"])
	require.Equal(t, "memory", manager["store_type"])
	require.Equal(t, []string{"nats-1:4222", "nats-2:4222"}, manager["store_nodes"])
	require.Equal(t, "database", manager["store_database"])
	require.Equal(t, "table", manager["store_table"])
	require.Equal(t, "user", manager["store_username"])
	require.Equal(t, "secret", manager["store_password"])
	require.Equal(t, true, manager["store_enable_tls"])
	require.Equal(t, true, manager["store_tls_insecure"])
	require.Equal(t, "/certs/ca.pem", manager["store_tls_root_ca_certificate"])
}

func TestBruteForceProtectionCanBeDisabled(t *testing.T) {
	cfg := defaultConfig()
	cfg.BruteForce = config.BruteForce{}

	manager := publicSharesManager(t, cfg)

	require.Equal(t, time.Duration(0), manager["brute_force_time_gap"])
	require.Equal(t, 0, manager["brute_force_max_attempts"])
}
