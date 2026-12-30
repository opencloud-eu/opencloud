package parser

import (
	"errors"
	"fmt"
	"strings"

	occfg "github.com/opencloud-eu/opencloud/pkg/config"
	"github.com/opencloud-eu/opencloud/pkg/middleware"
	"github.com/opencloud-eu/opencloud/pkg/oidc"
	"github.com/opencloud-eu/opencloud/pkg/shared"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/claimsmapper"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config/defaults"

	"github.com/opencloud-eu/opencloud/pkg/config/envdecode"
)

// ParseConfig loads configuration from known paths.
func ParseConfig(cfg *config.Config) error {
	err := occfg.BindSourcesToStructs(cfg.Service.Name, cfg)
	if err != nil {
		return err
	}

	defaults.EnsureDefaults(cfg)
	// load all env variables relevant to the config in the current context.
	if err := envdecode.Decode(cfg); err != nil {
		// no environment variable set for this config is an expected "error"
		if !errors.Is(err, envdecode.ErrNoTargetFieldsAreSet) {
			return err
		}
	}

	defaults.Sanitize(cfg)

	return Validate(cfg)
}

func Validate(cfg *config.Config) error {
	if cfg.MachineAuthAPIKey == "" {
		return shared.MissingMachineAuthApiKeyError(cfg.Service.Name)
	}

	if cfg.TransferSecret == "" {
		return shared.MissingRevaTransferSecretError(cfg.Service.Name)
	}

	if cfg.OIDC.AccessTokenVerifyMethod != config.AccessTokenVerificationNone &&
		cfg.OIDC.AccessTokenVerifyMethod != config.AccessTokenVerificationJWT {
		return fmt.Errorf(
			"Invalid value '%s' for 'access_token_verify_method' in service %s. Possible values are: '%s' or '%s'.",
			cfg.OIDC.AccessTokenVerifyMethod, cfg.Service.Name,
			config.AccessTokenVerificationJWT, config.AccessTokenVerificationNone,
		)
	}
	if cfg.OIDC.AccessTokenVerifyMethod == "none" && cfg.OIDC.SkipUserInfo {
		return fmt.Errorf(
			"Incompatible value '%t' for 'skip_user_info' in service %s. Must be false when 'access_token_verify_method' is 'none'.",
			cfg.OIDC.SkipUserInfo, cfg.Service.Name,
		)
	}
	if cfg.OIDC.MaxAccessTokenLifetime <= 0 {
		return fmt.Errorf("The maximum access token lifetime (PROXY_OIDC_MAX_ACCESS_TOKEN_LIFETIME) in service %s must be greater than 0.", cfg.Service.Name)
	}
	if len(cfg.OIDC.Audiences) > 0 && cfg.OIDC.AccessTokenVerifyMethod != config.AccessTokenVerificationJWT {
		return fmt.Errorf("OIDC audiences (PROXY_OIDC_AUDIENCES) in service %s require access_token_verify_method to be 'jwt'", cfg.Service.Name)
	}
	for _, audience := range cfg.OIDC.Audiences {
		if strings.TrimSpace(audience) == "" {
			return fmt.Errorf("OIDC audiences (PROXY_OIDC_AUDIENCES) in service %s must not contain empty or whitespace-only entries", cfg.Service.Name)
		}
	}

	if _, err := middleware.ParseTrustedProxies(cfg.ClientIP.TrustedProxies); err != nil {
		return fmt.Errorf("invalid PROXY_TRUSTED_PROXIES in service %s: %w", cfg.Service.Name, err)
	}

	for _, claim := range ClaimSettings(cfg) {
		if _, _, err := oidc.ClaimExpression(claim.Value); err != nil {
			return fmt.Errorf("invalid claim setting '%s' for %s in service %s: %w", claim.Value, claim.EnvVar, cfg.Service.Name, err)
		}
	}

	if cfg.ServiceAccount.ServiceAccountID == "" {
		return shared.MissingServiceAccountID(cfg.Service.Name)
	}

	if cfg.ServiceAccount.ServiceAccountSecret == "" {
		return shared.MissingServiceAccountSecret(cfg.Service.Name)
	}

	if cfg.Commons.URLSigningSecret == "" {
		return shared.MissingURLSigningSecret(cfg.Service.Name)
	}

	if cfg.ClaimSpaceManagement.Enabled {
		// the service account has no tenant and can't see or change the spaces of one
		if cfg.Commons.MultiTenantEnabled {
			return fmt.Errorf("claim managed spaces (OC_CLAIM_MANAGED_SPACES_ENABLED) in service %s don't support multi-tenancy (OC_MULTI_TENANT_ENABLED)", cfg.Service.Name)
		}
		if err := validateClaimSpaceManagement(cfg.ClaimSpaceManagement); err != nil {
			return fmt.Errorf("invalid claim managed spaces configuration in service %s: %w", cfg.Service.Name, err)
		}
	}

	return nil
}

// ClaimSetting is an OIDC claim setting of the proxy.
type ClaimSetting struct {
	EnvVar string
	Value  string
}

// ClaimSettings returns the OIDC claim settings that the proxy evaluates with cfg.
// Optional settings are left out when they are empty.
func ClaimSettings(cfg *config.Config) []ClaimSetting {
	var settings []ClaimSetting
	if cfg.UserOIDCClaim != "" {
		settings = append(settings, ClaimSetting{EnvVar: "PROXY_USER_OIDC_CLAIM", Value: cfg.UserOIDCClaim})
	}
	if cfg.RoleAssignment.Driver == "oidc" {
		settings = append(settings, ClaimSetting{EnvVar: "PROXY_ROLE_ASSIGNMENT_OIDC_CLAIM", Value: cfg.RoleAssignment.OIDCRoleMapper.RoleClaim})
	}
	if cfg.TenantOIDCClaim != "" {
		settings = append(settings, ClaimSetting{EnvVar: "PROXY_TENANT_OIDC_CLAIM", Value: cfg.TenantOIDCClaim})
	}
	if cfg.OIDC.PictureClaim != "" {
		settings = append(settings, ClaimSetting{EnvVar: "PROXY_OIDC_PICTURE_CLAIM", Value: cfg.OIDC.PictureClaim})
	}
	if cfg.AutoprovisionAccounts {
		claims := cfg.AutoProvisionClaims
		settings = append(settings,
			ClaimSetting{EnvVar: "PROXY_AUTOPROVISION_CLAIM_USERNAME", Value: claims.Username},
			ClaimSetting{EnvVar: "PROXY_AUTOPROVISION_CLAIM_DISPLAYNAME", Value: claims.DisplayName},
		)
		if claims.Email != "" {
			settings = append(settings, ClaimSetting{EnvVar: "PROXY_AUTOPROVISION_CLAIM_EMAIL", Value: claims.Email})
		}
		if claims.Groups != "" {
			settings = append(settings, ClaimSetting{EnvVar: "PROXY_AUTOPROVISION_CLAIM_GROUPS", Value: claims.Groups})
		}
	}
	if cfg.ClaimSpaceManagement.Enabled {
		settings = append(settings, ClaimSetting{EnvVar: "PROXY_CLAIM_MANAGED_SPACES_CLAIMNAME", Value: cfg.ClaimSpaceManagement.Claim})
	}
	return settings
}

func validateClaimSpaceManagement(cfg config.ClaimSpaceManagement) error {
	if strings.TrimSpace(cfg.Claim) == "" {
		return errors.New("PROXY_CLAIM_MANAGED_SPACES_CLAIMNAME must not be empty")
	}

	_, err := claimsmapper.NewClaimsMapper(cfg.Regexp, cfg.Mapping)
	return err
}
