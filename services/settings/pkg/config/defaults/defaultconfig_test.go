package defaults

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/pkg/config/envdecode"
	rdefaults "github.com/opencloud-eu/opencloud/services/settings/pkg/store/defaults"
)

func roleNames(t *testing.T, e2eeForUsers bool, bundlesPath string) []string {
	cfg := DefaultConfig()
	cfg.E2EEForUsers = e2eeForUsers
	cfg.BundlesPath = bundlesPath
	require.NoError(t, LoadBundles(cfg))
	names := make([]string, 0, len(cfg.Bundles))
	for _, b := range cfg.Bundles {
		names = append(names, b.GetName())
	}
	return names
}

func TestLoadBundlesE2EEForUsers(t *testing.T) {
	assert.True(t, DefaultConfig().E2EEForUsers, "users may create end-to-end encrypted folders and spaces by default")
	assert.NotContains(t, roleNames(t, true, ""), "user-e2ee")
	assert.NotContains(t, roleNames(t, true, ""), "user-e2ee-personal")
	assert.Contains(t, roleNames(t, false, ""), "user-e2ee")
	assert.Contains(t, roleNames(t, false, ""), "user-e2ee-personal")

	// roles from a file are taken as they are
	path := filepath.Join(t.TempDir(), "roles.json")
	require.NoError(t, os.WriteFile(path, []byte(`[{"id": "`+rdefaults.BundleUUIDRoleUser+`", "name": "user", "type": "TYPE_ROLE"}]`), 0o600))
	assert.Equal(t, []string{"user"}, roleNames(t, false, path))
}

func TestE2EEForUsersFromEnvironment(t *testing.T) {
	t.Setenv("SETTINGS_E2EE_FOR_USERS", "false")
	cfg := DefaultConfig()
	require.NoError(t, envdecode.Decode(cfg))
	assert.False(t, cfg.E2EEForUsers)
	require.NoError(t, LoadBundles(cfg))
	names := make([]string, 0, len(cfg.Bundles))
	for _, b := range cfg.Bundles {
		names = append(names, b.GetName())
	}
	assert.Contains(t, names, "user-e2ee")
	assert.Contains(t, names, "user-e2ee-personal")
}
