package command

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/services/ocm/pkg/config/defaults"
)

func TestSigningKeyIsCreatedOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ocm", "key.pem")
	t.Setenv("OC_CONFIG_DIR", t.TempDir())
	t.Setenv("OCM_SERVICE_ACCOUNT_ID", "id")
	t.Setenv("OCM_SERVICE_ACCOUNT_SECRET", "secret")
	t.Setenv("OCM_HTTP_SIG_KEY_FILE", path)
	start := func() error {
		cmd := Server(defaults.DefaultConfig())
		return cmd.PreRunE(cmd, nil)
	}
	read := func() string {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		return string(data)
	}

	require.NoError(t, start())
	require.NoFileExists(t, path, "signing is off")

	t.Setenv("OCM_HTTP_SIG_ENABLED", "true")
	require.NoError(t, start())
	key := read()
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode())

	require.NoError(t, start())
	require.Equal(t, key, read(), "a restart changed the key")

	require.NoError(t, os.WriteFile(path, []byte("no key"), 0o600))
	require.ErrorContains(t, start(), "OCM_HTTP_SIG_KEY_FILE")
	require.Equal(t, "no key", read(), "replaced a file it doesn't know")
}
