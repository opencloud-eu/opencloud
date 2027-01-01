package command

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/libregraph/idm/pkg/ldappassword"
	"github.com/libregraph/idm/pkg/ldbbolt"
	"github.com/libregraph/idm/server"
	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/idm/pkg/config"
)

func TestUserDN(t *testing.T) {
	dn, err := userDN("alice", "user")
	require.NoError(t, err)
	require.Equal(t, "uid=alice,ou=users,o=libregraph-idm", dn)

	dn, err = userDN("reva", "service")
	require.NoError(t, err)
	require.Equal(t, "uid=reva,ou=sysusers,o=libregraph-idm", dn)

	_, err = userDN("reva", "system")
	require.Error(t, err)
}

func TestBindPasswordSettingsIgnoresCase(t *testing.T) {
	require.NotEmpty(t, bindPasswordSettings("reva"))
	require.Equal(t, bindPasswordSettings("reva"), bindPasswordSettings("REVA"))
	require.Empty(t, bindPasswordSettings("alice"))
}

func bootstrapTestDB(t *testing.T) (log.Logger, *config.Config) {
	t.Helper()
	// LogrusWrap can't map the disabled level of log.NopLogger
	logger := log.NewLogger(log.Level("error"))
	cfg := &config.Config{
		IDM: config.Settings{DatabasePath: filepath.Join(t.TempDir(), "idm.boltdb")},
		ServiceUserPasswords: config.ServiceUserPasswords{
			OCAdmin: "admin-secret",
			Idm:     "idm-secret",
			Reva:    "reva-secret",
			Idp:     "idp-secret",
		},
		AdminUserID: "00000000-0000-0000-0000-000000000001",
	}
	srvcfg := server.Config{
		Logger:     log.LogrusWrap(logger.Logger),
		LDAPBaseDN: idmBaseDN,
		BoltDBFile: cfg.IDM.DatabasePath,
	}
	require.NoError(t, bootstrap(logger, cfg, srvcfg))
	return logger, cfg
}

func storedPassword(t *testing.T, logger log.Logger, cfg *config.Config, dn string) string {
	t.Helper()
	bdb := &ldbbolt.LdbBolt{}
	require.NoError(t, bdb.Configure(log.LogrusWrap(logger.Logger), idmBaseDN, cfg.IDM.DatabasePath, nil))
	defer bdb.Close()
	entries, err := bdb.Search(dn, 0)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	return entries[0].GetEqualFoldAttributeValue("userPassword")
}

func TestResetPasswordServiceUser(t *testing.T) {
	logger, cfg := bootstrapTestDB(t)
	dn, err := userDN("reva", userTypeService)
	require.NoError(t, err)
	upperDN, err := userDN("REVA", userTypeService)
	require.NoError(t, err)

	err = resetPassword(context.Background(), logger, cfg, upperDN, func() (string, error) { return "new-secret", nil })
	require.NoError(t, err)

	stored := storedPassword(t, logger, cfg, dn)
	require.True(t, strings.HasPrefix(stored, "{ARGON2}"), "password must be stored as an argon2 hash")
	match, err := ldappassword.Validate("new-secret", stored)
	require.NoError(t, err)
	require.True(t, match)
}

func TestResetPasswordUnknownUser(t *testing.T) {
	logger, cfg := bootstrapTestDB(t)
	// reva is a service user, there is no regular user of that name
	dn, err := userDN("reva", userTypeUser)
	require.NoError(t, err)

	err = resetPassword(context.Background(), logger, cfg, dn, func() (string, error) { return "new-secret", nil })
	require.Error(t, err)
}
