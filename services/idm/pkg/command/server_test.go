package command

import (
	"path/filepath"
	"testing"

	"github.com/alexedwards/argon2id"
	"github.com/libregraph/idm/pkg/ldappassword"
	"github.com/libregraph/idm/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/pkg/crypto"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/idm/pkg/config/defaults"
)

func bootstrapConfig(t *testing.T) (log.Logger, server.Config) {
	t.Helper()
	orig := ldappassword.Argon2DefaultParams
	t.Cleanup(func() { ldappassword.Argon2DefaultParams = orig })
	ldappassword.Argon2DefaultParams = crypto.Argon2Params

	logger := log.NewLogger()
	return logger, server.Config{
		Logger:     log.LogrusWrap(logger.Logger),
		LDAPBaseDN: "o=libregraph-idm",
		BoltDBFile: filepath.Join(t.TempDir(), "idm.boltdb"),
	}
}

func TestBootstrap(t *testing.T) {
	logger, srvcfg := bootstrapConfig(t)
	cfg := defaults.DefaultConfig()
	cfg.ServiceUserPasswords.Idm = "idm-secret"

	require.NoError(t, bootstrap(logger, cfg, srvcfg))
	assert.FileExists(t, srvcfg.BoltDBFile)
}

func TestBootstrapErrorRemovesDatabase(t *testing.T) {
	logger, srvcfg := bootstrapConfig(t)
	cfg := defaults.DefaultConfig()
	cfg.AdminUserID = "id\nnot an ldif line"

	require.Error(t, bootstrap(logger, cfg, srvcfg))
	assert.NoFileExists(t, srvcfg.BoltDBFile)
}

func TestBootstrapPanicRemovesDatabase(t *testing.T) {
	logger, srvcfg := bootstrapConfig(t)
	cfg := defaults.DefaultConfig()
	cfg.ServiceUserPasswords.Idm = "idm-secret"

	// argon2id.DefaultParams on a host with 256 CPUs: uint8(runtime.NumCPU())
	// wraps to 0 and the argon2 package panics.
	params := *argon2id.DefaultParams
	params.Parallelism = 0
	ldappassword.Argon2DefaultParams = &params

	assert.Panics(t, func() { _ = bootstrap(logger, cfg, srvcfg) })
	assert.NoFileExists(t, srvcfg.BoltDBFile)
}
