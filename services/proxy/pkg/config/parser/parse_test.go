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
		envVar string
		set    func(cfg *config.Config, expr string)
	}{
		{envVar: "PROXY_USER_OIDC_CLAIM", set: func(cfg *config.Config, expr string) { cfg.UserOIDCClaim = expr }},
		{envVar: "PROXY_ROLE_ASSIGNMENT_OIDC_CLAIM", set: func(cfg *config.Config, expr string) {
			cfg.RoleAssignment.Driver = "oidc"
			cfg.RoleAssignment.OIDCRoleMapper.RoleClaim = expr
		}},
		{envVar: "PROXY_TENANT_OIDC_CLAIM", set: func(cfg *config.Config, expr string) { cfg.TenantOIDCClaim = expr }},
		{envVar: "PROXY_AUTOPROVISION_CLAIM_USERNAME", set: func(cfg *config.Config, expr string) {
			cfg.AutoprovisionAccounts = true
			cfg.AutoProvisionClaims.Username = expr
		}},
		{envVar: "PROXY_AUTOPROVISION_CLAIM_DISPLAYNAME", set: func(cfg *config.Config, expr string) {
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
	tests := []struct {
		name      string
		expr      string
		wantError string
	}{
		{name: "plain", expr: "roles"},
		{name: "nested", expr: "realm_access.roles"},
		{name: "quoted", expr: `"sub.roles"`},
		{name: "quoted with colon", expr: `"cognito:groups"`},
		{name: "quoted with hyphen", expr: `"x-roles"`},
		{name: "nested quoted key with hyphen", expr: `resource_access."opencloud-web".roles`},
		{name: "hyphen in string literal", expr: `items(organization)[?[0] == 'school-a'] | [0][1].roles`},
		{name: "negative index", expr: `roles[-1]`},
		{name: "backslash-escaped dot", expr: `sub\.roles`, wantError: "SyntaxError"},
		{name: "unquoted colon", expr: "cognito:groups", wantError: "SyntaxError"},
		{name: "unquoted URL", expr: "https://example.com/roles", wantError: "SyntaxError"},
		{name: "unquoted hyphen", expr: `x-roles`, wantError: "quote claim keys containing hyphens"},
		{name: "nested unquoted key with hyphen", expr: `resource_access.opencloud-web.roles`, wantError: `resource_access."opencloud-web".roles`},
		{name: "arithmetic in a function argument", expr: `to_string(a + b)`, wantError: "arithmetic is not supported"},
		{name: "unary arithmetic", expr: `-value`, wantError: "arithmetic is not supported"},
	}
	for _, s := range settings {
		for _, tt := range tests {
			t.Run(s.envVar+"/"+tt.name, func(t *testing.T) {
				cfg := validProxyConfig()
				s.set(cfg, tt.expr)
				err := parser.Validate(cfg)
				if tt.wantError != "" {
					require.ErrorContains(t, err, s.envVar)
					require.ErrorContains(t, err, cfg.Service.Name)
					require.ErrorContains(t, err, tt.wantError)
				} else {
					require.NoError(t, err)
				}
			})
		}
	}

	t.Run("invalid role claim is ignored with the default driver", func(t *testing.T) {
		cfg := validProxyConfig()
		cfg.RoleAssignment.Driver = "default"
		cfg.RoleAssignment.OIDCRoleMapper.RoleClaim = `sub\.roles`
		require.NoError(t, parser.Validate(cfg))
	})

	t.Run("empty tenant claim", func(t *testing.T) {
		cfg := validProxyConfig()
		cfg.TenantOIDCClaim = ""
		require.NoError(t, parser.Validate(cfg))
	})

	t.Run("autoprovisioning settings are ignored when disabled", func(t *testing.T) {
		cfg := validProxyConfig()
		cfg.AutoProvisionClaims.Groups = `group\.names`
		require.NoError(t, parser.Validate(cfg))
	})

	t.Run("empty optional autoprovisioning expressions", func(t *testing.T) {
		cfg := validProxyConfig()
		cfg.AutoprovisionAccounts = true
		cfg.AutoProvisionClaims.Email = ""
		cfg.AutoProvisionClaims.Groups = ""
		require.NoError(t, parser.Validate(cfg))
	})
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
