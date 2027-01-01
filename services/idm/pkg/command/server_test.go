package command

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alexedwards/argon2id"
	"github.com/libregraph/idm/pkg/ldappassword"
	"github.com/libregraph/idm/pkg/ldbbolt"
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
	// argon2id.DefaultParams on a host with 256 CPUs: uint8(runtime.NumCPU())
	// wraps to 0 and the argon2 package panics.
	params := *argon2id.DefaultParams
	params.Parallelism = 0
	ldappassword.Argon2DefaultParams = &params

	logger := log.NewLogger()
	return logger, server.Config{
		Logger:     log.LogrusWrap(logger.Logger),
		LDAPBaseDN: "o=libregraph-idm",
		BoltDBFile: filepath.Join(t.TempDir(), "idm.boltdb"),
	}
}

func assertFiles(t *testing.T, srvcfg server.Config, pattern string, n int) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(filepath.Dir(srvcfg.BoltDBFile), pattern))
	require.NoError(t, err)
	assert.Len(t, files, n, files)
}

func TestBootstrapDatabaseErrorLeavesNoFiles(t *testing.T) {
	logger, srvcfg := bootstrapConfig(t)
	ldappassword.Argon2DefaultParams = crypto.Argon2Params
	cfg := defaults.DefaultConfig()
	cfg.AdminUserID = "id\nnot an ldif line"
	require.Error(t, bootstrapDatabase(logger, cfg, srvcfg))
	assertFiles(t, srvcfg, "*", 0)
}

func TestInitDatabase(t *testing.T) {
	for name, tc := range map[string]struct {
		setup  func(t *testing.T, logger log.Logger, srvcfg server.Config)
		keep   bool // the database is left as it is
		broken int  // blank databases moved aside
		err    bool
	}{
		"after a failed bootstrap": {setup: func(t *testing.T, logger log.Logger, srvcfg server.Config) {
			assert.Panics(t, func() { _ = bootstrapDatabase(logger, defaults.DefaultConfig(), srvcfg) })
			assertFiles(t, srvcfg, "*", 0)
			// What a process killed while bootstrapping leaves behind.
			require.NoError(t, os.WriteFile(srvcfg.BoltDBFile+bootstrapSuffix+"1", []byte("x"), 0o600))
		}},
		"empty file": {broken: 1, setup: func(t *testing.T, _ log.Logger, srvcfg server.Config) {
			require.NoError(t, os.WriteFile(srvcfg.BoltDBFile, nil, 0o600))
		}},
		"database without entries": {broken: 1, setup: func(t *testing.T, _ log.Logger, srvcfg server.Config) {
			bdb := &ldbbolt.LdbBolt{}
			require.NoError(t, bdb.Configure(srvcfg.Logger, srvcfg.LDAPBaseDN, srvcfg.BoltDBFile, nil))
			require.NoError(t, bdb.Initialize())
			bdb.Close()
		}},
		"bootstrapped database": {keep: true, setup: func(t *testing.T, logger log.Logger, srvcfg server.Config) {
			require.NoError(t, initDatabase(logger, defaults.DefaultConfig(), srvcfg))
		}},
		"not a bolt database": {keep: true, err: true, setup: func(t *testing.T, _ log.Logger, srvcfg server.Config) {
			require.NoError(t, os.WriteFile(srvcfg.BoltDBFile, []byte("not a bolt database"), 0o600))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			logger, srvcfg := bootstrapConfig(t)
			tc.setup(t, logger, srvcfg)
			before, _ := os.ReadFile(srvcfg.BoltDBFile)

			// Also sets the fixed argon2 parameters before bootstrapping.
			err := initDatabase(logger, defaults.DefaultConfig(), srvcfg)
			assert.Equal(t, tc.err, err != nil, err)
			assert.Equal(t, crypto.Argon2Params, ldappassword.Argon2DefaultParams)
			assertFiles(t, srvcfg, "*"+bootstrapSuffix+"*", 0)
			after, err := os.ReadFile(srvcfg.BoltDBFile)
			require.NoError(t, err)
			assertFiles(t, srvcfg, "*.broken-*", tc.broken)
			if tc.keep {
				assert.Equal(t, before, after)
				return
			}
			blank, err := isBlankDatabase(srvcfg.BoltDBFile)
			require.NoError(t, err)
			assert.False(t, blank)
		})
	}
}

func TestInitDatabaseDanglingSymlink(t *testing.T) {
	logger, srvcfg := bootstrapConfig(t)
	volume := filepath.Join(filepath.Dir(srvcfg.BoltDBFile), "volume")
	require.NoError(t, os.Mkdir(volume, 0o700))
	require.NoError(t, os.Symlink(filepath.Join("volume", "idm.boltdb"), srvcfg.BoltDBFile))

	require.NoError(t, initDatabase(logger, defaults.DefaultConfig(), srvcfg))
	info, err := os.Lstat(srvcfg.BoltDBFile)
	require.NoError(t, err)
	assert.NotZero(t, info.Mode()&os.ModeSymlink)
	blank, err := isBlankDatabase(filepath.Join(volume, "idm.boltdb"))
	require.NoError(t, err)
	assert.False(t, blank)
	entries, err := os.ReadDir(volume)
	require.NoError(t, err)
	assert.Len(t, entries, 1)
}
