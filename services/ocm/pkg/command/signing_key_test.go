package command

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/services/ocm/pkg/config/defaults"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/httpsig"
)

func TestOCMSigningKeyConcurrentStartAndRestart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ocm")
	path := filepath.Join(dir, "key.pem")
	const starts = 8
	begin := make(chan struct{})
	results := make(chan error, starts)
	for range starts {
		go func() {
			<-begin
			results <- ensureOCMSigningKeyExists(path)
		}()
	}
	close(begin)
	for range starts {
		require.NoError(t, <-results)
	}

	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0600), info.Mode().Perm())
	initial, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, ensureOCMSigningKeyExists(path))
	afterRestart, err := os.ReadFile(path)
	require.NoError(t, err)
	require.True(t, bytes.Equal(initial, afterRestart), "restart changed the signing key")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

func TestOCMSigningKeyPreservesProvisionedKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "provisioned.pem")
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	provisioned := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	require.NoError(t, os.WriteFile(path, provisioned, 0600))

	require.NoError(t, ensureOCMSigningKeyExists(path))
	stored, err := os.ReadFile(path)
	require.NoError(t, err)
	require.True(t, bytes.Equal(provisioned, stored), "start replaced the provisioned key")
}

func signingKeyStartup(t *testing.T, path string) func(bool) error {
	t.Helper()
	t.Setenv("OC_CONFIG_DIR", t.TempDir())
	t.Setenv("OCM_SERVICE_ACCOUNT_ID", "test-id")
	t.Setenv("OCM_SERVICE_ACCOUNT_SECRET", "test-secret")
	t.Setenv("OCM_HTTP_SIG_MODE", "permissive")
	t.Setenv("OCM_HTTP_SIG_KEY_FILE", path)
	return func(enabled bool) error {
		t.Helper()
		t.Setenv("OCM_HTTP_SIG_ENABLED", strconv.FormatBool(enabled))
		cmd := Server(defaults.DefaultConfig())
		return cmd.PreRunE(cmd, nil)
	}
}

func TestOCMStartupSigningKeyLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ocm", "key.pem")
	start := signingKeyStartup(t, path)
	require.NoError(t, start(false))
	require.NoFileExists(t, path)
	require.NoDirExists(t, filepath.Dir(path))

	require.NoError(t, start(true))
	initial, err := os.ReadFile(path)
	require.NoError(t, err)
	firstKey, err := httpsig.LoadKey(path)
	require.NoError(t, err)
	require.NotEmpty(t, firstKey.ID)

	require.NoError(t, start(false))
	preserved, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, initial, preserved)

	require.NoError(t, start(true))
	reused, err := httpsig.LoadKey(path)
	require.NoError(t, err)
	require.Equal(t, firstKey.ID, reused.ID)
}

func TestOCMStartupRejectsMalformedSigningKeyOnlyWhenEnabled(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "malformed.pem")
	content := []byte("malformed fixture")
	require.NoError(t, os.WriteFile(path, content, 0600))
	start := signingKeyStartup(t, path)
	require.NoError(t, start(false))
	require.ErrorContains(t, start(true), "PKCS#8 Ed25519 PEM")
	stored, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, content, stored)
	require.ErrorContains(t, ensureOCMSigningKeyExists(dir), "regular file")
}
