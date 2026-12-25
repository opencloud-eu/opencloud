package revaconfig

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/pkg/shared"
	"github.com/opencloud-eu/opencloud/services/gateway/pkg/config"
	"github.com/opencloud-eu/opencloud/services/gateway/pkg/config/defaults"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSpacesProvidersRules(t *testing.T) {
	tests := []struct {
		name  string
		rules []string
		want  map[string]map[string]any
	}{
		{
			name:  "single rule",
			rules: []string{"/users=eu.opencloud.api.storage-users"},
			want: map[string]map[string]any{
				"/users": {"address": "eu.opencloud.api.storage-users"},
			},
		},
		{
			name:  "multiple rules",
			rules: []string{"/users=eu.opencloud.api.storage-users", "/public=eu.opencloud.api.storage-publiclink"},
			want: map[string]map[string]any{
				"/users":  {"address": "eu.opencloud.api.storage-users"},
				"/public": {"address": "eu.opencloud.api.storage-publiclink"},
			},
		},
		{
			name:  "only the first separator splits the rule",
			rules: []string{"key=address=extra"},
			want: map[string]map[string]any{
				"key": {"address": "address=extra"},
			},
		},
		{
			// only a rule without a separator is rejected, empty parts are still accepted
			name:  "empty address",
			rules: []string{"key="},
			want: map[string]map[string]any{
				"key": {"address": ""},
			},
		},
		{
			name:  "empty key",
			rules: []string{"=address"},
			want: map[string]map[string]any{
				"": {"address": "address"},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			cfg := defaults.DefaultConfig()
			cfg.StorageRegistry.Rules = tc.rules

			providers := spacesProviders(cfg, captureLogs(t, &logs))

			assert.Equal(t, tc.want, providers)
			assert.Empty(t, logs.String())
		})
	}
}

func TestSpacesProvidersRulesInvalid(t *testing.T) {
	tests := []struct {
		name        string
		rules       []string
		invalidRule string
	}{
		{
			name:        "rule without separator",
			rules:       []string{"invalid-rule"},
			invalidRule: "invalid-rule",
		},
		{
			name:        "empty rule",
			rules:       []string{""},
			invalidRule: "",
		},
		{
			name:        "invalid rule after valid rules",
			rules:       []string{"/users=eu.opencloud.api.storage-users", "invalid-rule"},
			invalidRule: "invalid-rule",
		},
		{
			name:        "invalid rule before valid rules",
			rules:       []string{"invalid-rule", "/users=eu.opencloud.api.storage-users"},
			invalidRule: "invalid-rule",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			cfg := defaults.DefaultConfig()
			cfg.StorageRegistry.Rules = tc.rules

			providers := spacesProviders(cfg, captureLogs(t, &logs))

			// without providers reva falls back to its built-in default, so the log entry is all that points at the misconfiguration
			assert.Nil(t, providers)
			assert.Contains(t, logs.String(), `"level":"error"`)
			assert.Contains(t, logs.String(), `"rule":"`+tc.invalidRule+`"`)
			assert.Contains(t, logs.String(), "Failed to parse storage registry rule. Expected key=address")
		})
	}
}

func TestSpacesProvidersDefaults(t *testing.T) {
	cfg := defaults.DefaultConfig()

	providers := spacesProviders(cfg, log.NopLogger())

	require.Len(t, providers, 4)
	for _, endpoint := range []string{
		cfg.StorageUsersEndpoint,
		cfg.StorageSharesEndpoint,
		cfg.StoragePublicLinkEndpoint,
		cfg.OCMEndpoint,
	} {
		require.Contains(t, providers, endpoint)
		assert.Contains(t, providers[endpoint], "spaces")
	}

	usersSpaces := providers[cfg.StorageUsersEndpoint]["spaces"].(map[string]any)
	assert.Equal(t, "/users", usersSpaces["personal"].(map[string]any)["mount_point"])
}

func TestSpacesProvidersRulesOverrideJSON(t *testing.T) {
	tests := []struct {
		name  string
		rules []string
		want  map[string]map[string]any
	}{
		{
			name:  "rules win over the json file",
			rules: []string{"/users=eu.opencloud.api.storage-users"},
			want: map[string]map[string]any{
				"/users": {"address": "eu.opencloud.api.storage-users"},
			},
		},
		{
			// the json file and the generated rules are not used to recover from a broken rule
			name:  "invalid rule does not fall back to the json file",
			rules: []string{"invalid-rule"},
			want:  nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := defaults.DefaultConfig()
			cfg.StorageRegistry.JSON = storageRegistryJSON(t, t.TempDir())
			cfg.StorageRegistry.Rules = tc.rules

			assert.Equal(t, tc.want, spacesProviders(cfg, log.NopLogger()))
		})
	}
}

func TestSpacesProvidersJSON(t *testing.T) {
	dir := t.TempDir()

	invalidFile := filepath.Join(dir, "invalid.json")
	require.NoError(t, os.WriteFile(invalidFile, []byte(`{not json`), 0600))

	tests := []struct {
		name string
		path string
		want map[string]map[string]any
	}{
		{
			name: "valid file",
			path: storageRegistryJSON(t, dir),
			want: map[string]map[string]any{
				"eu.opencloud.api.storage-users": {
					"providerid": "users",
					"spaces": map[string]any{
						"personal": map[string]any{"mount_point": "/users"},
					},
				},
			},
		},
		{name: "missing file", path: filepath.Join(dir, "missing.json"), want: nil},
		{name: "invalid json", path: invalidFile, want: nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := defaults.DefaultConfig()
			cfg.StorageRegistry.JSON = tc.path

			assert.Equal(t, tc.want, spacesProviders(cfg, log.NopLogger()))
		})
	}
}

func TestGatewayConfigFromStructInvalidRule(t *testing.T) {
	cfg := defaults.DefaultConfig()
	cfg.Commons = &shared.Commons{}
	cfg.GRPC.TLS = &shared.GRPCServiceTLS{}
	cfg.TokenManager = &config.TokenManager{JWTSecret: "test-secret"}
	cfg.StorageRegistry.Rules = []string{"invalid-rule"}

	rcfg := GatewayConfigFromStruct(cfg, log.NopLogger())

	spaces := rcfg
	for _, key := range []string{"grpc", "services", "storageregistry", "drivers", "spaces"} {
		next, ok := spaces[key].(map[string]any)
		require.True(t, ok, "no map at %q", key)
		spaces = next
	}
	require.Contains(t, spaces, "providers")

	// nil providers make reva fall back to its built-in single provider default
	assert.Nil(t, spaces["providers"])
}

// captureLogs returns a logger that writes to logs. It lowers the global log level for the test: the init of pkg/log
// leaves it at fatal, which drops entries of lower levels before they reach the writer.
func captureLogs(t *testing.T, logs *bytes.Buffer) log.Logger {
	t.Helper()

	previousLevel := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.TraceLevel)
	t.Cleanup(func() { zerolog.SetGlobalLevel(previousLevel) })

	return log.Logger{Logger: zerolog.New(logs)}
}

// storageRegistryJSON writes providers for the spaces registry to a JSON file in dir and returns its path.
func storageRegistryJSON(t *testing.T, dir string) string {
	t.Helper()

	path := filepath.Join(dir, "registry.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"eu.opencloud.api.storage-users": {"providerid": "users", "spaces": {"personal": {"mount_point": "/users"}}}}`), 0600))
	return path
}
