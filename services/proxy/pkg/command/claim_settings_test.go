package command

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config/defaults"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

func TestLogLegacyClaimSettings(t *testing.T) {
	level := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.DebugLevel)
	t.Cleanup(func() { zerolog.SetGlobalLevel(level) })

	cfg := defaults.FullDefaultConfig()
	cfg.UserOIDCClaim = `li\.un`
	cfg.RoleAssignment.Driver = "oidc"
	cfg.RoleAssignment.OIDCRoleMapper.RoleClaim = "resource_access.opencloud-web.roles"
	cfg.TenantOIDCClaim = "tenant"
	cfg.ClaimSpaceManagement.Enabled = true
	cfg.ClaimSpaceManagement.Claim = "space-roles"

	var buf bytes.Buffer
	logLegacyClaimSettings(log.Logger{Logger: zerolog.New(&buf)}, cfg)

	var entries []map[string]string
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		entry := map[string]string{}
		require.NoError(t, json.Unmarshal([]byte(line), &entry))
		delete(entry, "message")
		entries = append(entries, entry)
	}
	// the tenant claim is valid JMESPath and logs nothing
	require.Equal(t, []map[string]string{
		{
			"level":      "warn",
			"setting":    "PROXY_USER_OIDC_CLAIM",
			"value":      `li\.un`,
			"expression": `"li.un"`,
		},
		{
			"level":               "warn",
			"setting":             "PROXY_ROLE_ASSIGNMENT_OIDC_CLAIM",
			"value":               "resource_access.opencloud-web.roles",
			"expression":          `"resource_access"."opencloud-web"."roles"`,
			"claimNameExpression": `"resource_access.opencloud-web.roles"`,
		},
		{
			"level":      "warn",
			"setting":    "PROXY_CLAIM_MANAGED_SPACES_CLAIMNAME",
			"value":      "space-roles",
			"expression": `"space-roles"`,
		},
	}, entries)
}
