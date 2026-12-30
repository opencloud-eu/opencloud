package parser

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	occfg "github.com/opencloud-eu/opencloud/pkg/config"
	"github.com/opencloud-eu/opencloud/pkg/middleware"
	"github.com/opencloud-eu/opencloud/pkg/shared"
	"github.com/opencloud-eu/opencloud/reva/pkg/conversions"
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
		if err := validateClaimSpaceManagement(cfg.ClaimSpaceManagement); err != nil {
			return fmt.Errorf("invalid claim managed spaces configuration in service %s: %w", cfg.Service.Name, err)
		}
	}

	return nil
}

func validateClaimSpaceManagement(cfg config.ClaimSpaceManagement) error {
	if strings.TrimSpace(cfg.Claim) == "" {
		return errors.New("PROXY_CLAIM_MANAGED_SPACES_CLAIMNAME must not be empty")
	}

	re, err := regexp.Compile(cfg.Regexp)
	if err != nil {
		return fmt.Errorf("PROXY_CLAIM_MANAGED_SPACES_REGEXP does not compile: %w", err)
	}
	if re.NumSubexp() != 2 {
		return fmt.Errorf("PROXY_CLAIM_MANAGED_SPACES_REGEXP must have exactly 2 capture groups (space id and role), it has %d", re.NumSubexp())
	}

	for _, m := range cfg.Mapping {
		oidcRole, role, ok := strings.Cut(m, ":")
		if !ok || oidcRole == "" || strings.Contains(role, ":") {
			return fmt.Errorf("PROXY_CLAIM_MANAGED_SPACES_MAPPING entry '%s' must have the form 'oidcrole:role'", m)
		}
		if conversions.RoleFromName(role).Name == conversions.RoleUnknown {
			return fmt.Errorf("PROXY_CLAIM_MANAGED_SPACES_MAPPING entry '%s' maps to the unknown role '%s'", m, role)
		}
	}

	return nil
}
