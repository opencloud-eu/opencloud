package parser_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/opencloud-eu/opencloud/pkg/shared"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config/defaults"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config/parser"
	"github.com/stretchr/testify/require"
)

func TestParseMaxAccessTokenLifetime(t *testing.T) {
	tests := []struct {
		name    string
		env     string
		setEnv  bool
		want    time.Duration
		wantErr bool
	}{
		{name: "default", want: 24 * time.Hour},
		{name: "ENV", setEnv: true, env: "1h", want: time.Hour},
		{name: "zero", setEnv: true, env: "0s", wantErr: true},
		{name: "negative", setEnv: true, env: "-1h", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("OC_CONFIG_DIR", t.TempDir())
			t.Setenv("PROXY_OIDC_MAX_ACCESS_TOKEN_LIFETIME", tt.env)
			if !tt.setEnv {
				require.NoError(t, os.Unsetenv("PROXY_OIDC_MAX_ACCESS_TOKEN_LIFETIME"))
			}
			cfg := validProxyConfig()
			err := parser.ParseConfig(cfg)
			if tt.wantErr {
				require.ErrorContains(t, err, "PROXY_OIDC_MAX_ACCESS_TOKEN_LIFETIME")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, cfg.OIDC.MaxAccessTokenLifetime)
		})
	}
}

func TestParseOIDCAudiences(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		env     string
		method  string
		setEnv  bool
		want    []string
		wantErr string
	}{
		{name: "unset defaults to disabled"},
		{name: "YAML", yaml: "oidc:\n  audiences: [opencloud, opencloud-api]\n", want: []string{"opencloud", "opencloud-api"}},
		{name: "empty YAML list", yaml: "oidc:\n  audiences: []\n"},
		{name: "null YAML list", yaml: "oidc:\n  audiences: null\n"},
		{name: "ENV", setEnv: true, env: "opencloud,opencloud-api", want: []string{"opencloud", "opencloud-api"}},
		{name: "ENV trims list entries", setEnv: true, env: " opencloud, opencloud-api ", want: []string{"opencloud", "opencloud-api"}},
		{name: "ENV precedence", yaml: "oidc:\n  audiences: [yaml-audience]\n", setEnv: true, env: "env-audience", want: []string{"env-audience"}},
		{name: "empty ENV disables YAML", yaml: "oidc:\n  audiences: [opencloud]\n", setEnv: true},
		{name: "existing ENV empty segment handling", setEnv: true, env: "opencloud,,opencloud-api", want: []string{"opencloud", "opencloud-api"}},
		{name: "YAML blank entry", yaml: "oidc:\n  audiences: ['']\n", wantErr: "empty or whitespace-only"},
		{name: "YAML whitespace entry", yaml: "oidc:\n  audiences: ['  ']\n", wantErr: "empty or whitespace-only"},
		{name: "ENV whitespace entry", setEnv: true, env: "opencloud, ", wantErr: "empty or whitespace-only"},
		{name: "ENV whitespace only", setEnv: true, env: " ", wantErr: "empty or whitespace-only"},
		{name: "YAML preserves case", yaml: "oidc:\n  audiences: [OpenCloud]\n", want: []string{"OpenCloud"}},
		{name: "YAML incompatible verification", yaml: "oidc:\n  audiences: [opencloud]\n  access_token_verify_method: none\n", wantErr: "require access_token_verify_method to be 'jwt'"},
		{name: "ENV incompatible verification", setEnv: true, env: "opencloud", method: "none", wantErr: "require access_token_verify_method to be 'jwt'"},
		{name: "ENV enables JWT over YAML none", yaml: "oidc:\n  audiences: [opencloud]\n  access_token_verify_method: none\n", method: "jwt", want: []string{"opencloud"}},
		{name: "empty ENV restores none compatibility", yaml: "oidc:\n  audiences: [opencloud]\n  access_token_verify_method: none\n", setEnv: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("OC_CONFIG_DIR", dir)
			t.Setenv("PROXY_OIDC_ACCESS_TOKEN_VERIFY_METHOD", "")
			require.NoError(t, os.Unsetenv("PROXY_OIDC_ACCESS_TOKEN_VERIFY_METHOD"))
			if tt.method != "" {
				t.Setenv("PROXY_OIDC_ACCESS_TOKEN_VERIFY_METHOD", tt.method)
			}
			t.Setenv("PROXY_OIDC_SKIP_USER_INFO", "false")
			t.Setenv("PROXY_OIDC_AUDIENCES", "")
			require.NoError(t, os.Unsetenv("PROXY_OIDC_AUDIENCES"))
			if tt.setEnv {
				t.Setenv("PROXY_OIDC_AUDIENCES", tt.env)
			}
			require.NoError(t, os.WriteFile(filepath.Join(dir, "proxy.yaml"), []byte(tt.yaml), 0600))
			cfg := validProxyConfig()
			err := parser.ParseConfig(cfg)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				require.ErrorContains(t, err, "PROXY_OIDC_AUDIENCES")
				return
			}
			require.NoError(t, err)
			if len(tt.want) == 0 {
				require.Empty(t, cfg.OIDC.Audiences)
			} else {
				require.Equal(t, tt.want, cfg.OIDC.Audiences)
			}
		})
	}
}

func TestValidateOIDCAudiences(t *testing.T) {
	for _, tt := range []struct {
		name      string
		audiences []string
		method    string
		wantErr   string
	}{
		{name: "disabled JWT", method: "jwt"},
		{name: "disabled none", method: "none"},
		{name: "enabled JWT", audiences: []string{"opencloud"}, method: "jwt"},
		{name: "enabled none", audiences: []string{"opencloud"}, method: "none", wantErr: "require access_token_verify_method to be 'jwt'"},
		{name: "blank", audiences: []string{""}, method: "jwt", wantErr: "empty or whitespace-only"},
		{name: "whitespace", audiences: []string{" \t"}, method: "jwt", wantErr: "empty or whitespace-only"},
		{name: "mixed valid and blank", audiences: []string{"opencloud", ""}, method: "jwt", wantErr: "empty or whitespace-only"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validProxyConfig()
			cfg.OIDC.Audiences = tt.audiences
			cfg.OIDC.AccessTokenVerifyMethod = tt.method
			err := parser.Validate(cfg)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				require.ErrorContains(t, err, "PROXY_OIDC_AUDIENCES")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestValidateDefaults(t *testing.T) {
	require.NoError(t, parser.Validate(validProxyConfig()))
}

func TestValidateClaimExpressions(t *testing.T) {
	settings := []struct {
		envVar   string
		required bool
		set      func(cfg *config.Config, expr string)
	}{
		{envVar: "PROXY_USER_OIDC_CLAIM", set: func(cfg *config.Config, expr string) { cfg.UserOIDCClaim = expr }},
		{envVar: "PROXY_ROLE_ASSIGNMENT_OIDC_CLAIM", required: true, set: func(cfg *config.Config, expr string) {
			cfg.RoleAssignment.Driver = "oidc"
			cfg.RoleAssignment.OIDCRoleMapper.RoleClaim = expr
		}},
		{envVar: "PROXY_TENANT_OIDC_CLAIM", set: func(cfg *config.Config, expr string) { cfg.TenantOIDCClaim = expr }},
		{envVar: "PROXY_AUTOPROVISION_CLAIM_USERNAME", required: true, set: func(cfg *config.Config, expr string) {
			cfg.AutoprovisionAccounts = true
			cfg.AutoProvisionClaims.Username = expr
		}},
		{envVar: "PROXY_AUTOPROVISION_CLAIM_DISPLAYNAME", required: true, set: func(cfg *config.Config, expr string) {
			cfg.AutoprovisionAccounts = true
			cfg.AutoProvisionClaims.DisplayName = expr
		}},
		{envVar: "PROXY_AUTOPROVISION_CLAIM_EMAIL", set: func(cfg *config.Config, expr string) {
			cfg.AutoprovisionAccounts = true
			cfg.AutoProvisionClaims.Email = expr
		}},
		{envVar: "PROXY_AUTOPROVISION_CLAIM_GROUPS", set: func(cfg *config.Config, expr string) {
			cfg.AutoprovisionAccounts = true
			cfg.AutoProvisionClaims.Groups = expr
		}},
	}
	// all of them are accepted: valid JMESPath, or the claim path syntax used before
	valid := []string{
		"roles",
		"realm_access.roles",
		`"sub.roles"`,
		`resource_access."opencloud-web".roles`,
		`items(organization)[?[0] == 'school-a'] | [0][1].roles`,
		`sub\.roles`,
		"cognito:groups",
		"https://example.com/roles",
		"x-roles",
		"resource_access.opencloud-web.roles",
	}
	for _, s := range settings {
		for _, expr := range valid {
			t.Run(s.envVar+"/"+expr, func(t *testing.T) {
				cfg := validProxyConfig()
				s.set(cfg, expr)
				require.NoError(t, parser.Validate(cfg))
			})
		}
		t.Run(s.envVar+"/empty", func(t *testing.T) {
			cfg := validProxyConfig()
			s.set(cfg, "")
			err := parser.Validate(cfg)
			if s.required {
				require.ErrorContains(t, err, s.envVar)
				require.ErrorContains(t, err, cfg.Service.Name)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestClaimSettings(t *testing.T) {
	cfg := validProxyConfig()
	cfg.UserOIDCClaim = "sub"
	cfg.RoleAssignment.Driver = "default"
	cfg.TenantOIDCClaim = ""
	cfg.OIDC.PictureClaim = ""
	cfg.AutoprovisionAccounts = false
	require.Equal(t, []parser.ClaimSetting{{EnvVar: "PROXY_USER_OIDC_CLAIM", Value: "sub"}}, parser.ClaimSettings(cfg))

	cfg.RoleAssignment.Driver = "oidc"
	cfg.RoleAssignment.OIDCRoleMapper.RoleClaim = "roles"
	cfg.TenantOIDCClaim = "tenant"
	cfg.OIDC.PictureClaim = "profile.avatar"
	cfg.AutoprovisionAccounts = true
	cfg.AutoProvisionClaims.Username = "preferred_username"
	cfg.AutoProvisionClaims.DisplayName = "name"
	cfg.AutoProvisionClaims.Email = ""
	cfg.AutoProvisionClaims.Groups = "groups"
	require.Equal(t, []parser.ClaimSetting{
		{EnvVar: "PROXY_USER_OIDC_CLAIM", Value: "sub"},
		{EnvVar: "PROXY_ROLE_ASSIGNMENT_OIDC_CLAIM", Value: "roles"},
		{EnvVar: "PROXY_TENANT_OIDC_CLAIM", Value: "tenant"},
		{EnvVar: "PROXY_OIDC_PICTURE_CLAIM", Value: "profile.avatar"},
		{EnvVar: "PROXY_AUTOPROVISION_CLAIM_USERNAME", Value: "preferred_username"},
		{EnvVar: "PROXY_AUTOPROVISION_CLAIM_DISPLAYNAME", Value: "name"},
		{EnvVar: "PROXY_AUTOPROVISION_CLAIM_GROUPS", Value: "groups"},
	}, parser.ClaimSettings(cfg))
}

func validProxyConfig() *config.Config {
	cfg := defaults.FullDefaultConfig()
	cfg.MachineAuthAPIKey = "test-machine-key"
	cfg.TransferSecret = "test-transfer-secret"
	cfg.ServiceAccount.ServiceAccountID = "test-service-account"
	cfg.ServiceAccount.ServiceAccountSecret = "test-service-secret"
	cfg.Commons = &shared.Commons{URLSigningSecret: "test-url-secret"}
	return cfg
}

func TestGuestLinkAuthConfig(t *testing.T) {
	t.Run("feature disabled by default", func(t *testing.T) {
		cfg := defaults.FullDefaultConfig()
		require.Equal(t, "__Host-oc_guest_session", cfg.GuestLinkAuth.CookieName)
	})

	t.Run("custom cookie name is accepted", func(t *testing.T) {
		cfg := validProxyConfig()
		cfg.GuestLinkAuth.CookieName = "custom-guest-cookie"
		require.NoError(t, parser.Validate(cfg))
		require.Equal(t, "custom-guest-cookie", cfg.GuestLinkAuth.CookieName)
	})
}

func TestValidateClaimSpaceManagementMultiTenancy(t *testing.T) {
	cfg := validProxyConfig()
	cfg.Commons.MultiTenantEnabled = true
	require.NoError(t, parser.Validate(cfg))

	cfg.ClaimSpaceManagement = config.ClaimSpaceManagement{
		Enabled: true,
		Claim:   "entitlements",
		Regexp:  "^spaces:([a-z0-9-]+):([a-z]+)$",
	}
	require.ErrorContains(t, parser.Validate(cfg), "OC_MULTI_TENANT_ENABLED")
}

func TestValidateClaimSpaceManagement(t *testing.T) {
	valid := config.ClaimSpaceManagement{
		Enabled: true,
		Claim:   "entitlements",
		Regexp:  "^spaces:([a-z0-9-]+):([a-z]+)$",
	}
	for _, tt := range []struct {
		name    string
		modify  func(c *config.ClaimSpaceManagement)
		wantErr string
	}{
		{name: "valid"},
		{name: "valid with mapping", modify: func(c *config.ClaimSpaceManagement) { c.Mapping = []string{"read:spaceviewer", "admin:manager"} }},
		{name: "disabled is not validated", modify: func(c *config.ClaimSpaceManagement) { *c = config.ClaimSpaceManagement{} }},
		{name: "empty claim", modify: func(c *config.ClaimSpaceManagement) { c.Claim = " " }, wantErr: "PROXY_CLAIM_MANAGED_SPACES_CLAIMNAME"},
		{name: "claim missing in the settings", modify: func(c *config.ClaimSpaceManagement) { c.Claim = "" }, wantErr: "PROXY_CLAIM_MANAGED_SPACES_CLAIMNAME"},
		{name: "empty regexp", modify: func(c *config.ClaimSpaceManagement) { c.Regexp = "" }, wantErr: "exactly 2 capture groups"},
		{name: "invalid regexp", modify: func(c *config.ClaimSpaceManagement) { c.Regexp = "(" }, wantErr: "does not compile"},
		{name: "one capture group", modify: func(c *config.ClaimSpaceManagement) { c.Regexp = "^spaces:(.+)$" }, wantErr: "exactly 2 capture groups"},
		{name: "three capture groups", modify: func(c *config.ClaimSpaceManagement) { c.Regexp = "^(a):(b):(c)$" }, wantErr: "exactly 2 capture groups"},
		{name: "mapping without separator", modify: func(c *config.ClaimSpaceManagement) { c.Mapping = []string{"read"} }, wantErr: "must have the form"},
		{name: "mapping with too many separators", modify: func(c *config.ClaimSpaceManagement) { c.Mapping = []string{"a:b:manager"} }, wantErr: "must have the form"},
		{name: "mapping without oidc role", modify: func(c *config.ClaimSpaceManagement) { c.Mapping = []string{":manager"} }, wantErr: "must have the form"},
		{name: "mapping to unknown role", modify: func(c *config.ClaimSpaceManagement) { c.Mapping = []string{"read:reader"} }, wantErr: "'reader'"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validProxyConfig()
			cfg.ClaimSpaceManagement = valid
			if tt.modify != nil {
				tt.modify(&cfg.ClaimSpaceManagement)
			}
			err := parser.Validate(cfg)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
