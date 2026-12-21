package parser

import (
	"errors"
	"fmt"
	"strings"

	"github.com/jmespath-community/go-jmespath/pkg/parsing"
	occfg "github.com/opencloud-eu/opencloud/pkg/config"
	"github.com/opencloud-eu/opencloud/pkg/middleware"
	"github.com/opencloud-eu/opencloud/pkg/shared"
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

	if cfg.UserOIDCClaim != "" {
		if err := validateClaimExpression(cfg.UserOIDCClaim, "PROXY_USER_OIDC_CLAIM", cfg.Service.Name); err != nil {
			return err
		}
	}
	if cfg.RoleAssignment.Driver == "oidc" {
		if err := validateClaimExpression(cfg.RoleAssignment.OIDCRoleMapper.RoleClaim, "PROXY_ROLE_ASSIGNMENT_OIDC_CLAIM", cfg.Service.Name); err != nil {
			return err
		}
	}
	if cfg.TenantOIDCClaim != "" {
		if err := validateClaimExpression(cfg.TenantOIDCClaim, "PROXY_TENANT_OIDC_CLAIM", cfg.Service.Name); err != nil {
			return err
		}
	}
	if cfg.AutoprovisionAccounts {
		claims := cfg.AutoProvisionClaims
		for _, claim := range []struct {
			expression string
			envVar     string
			optional   bool
		}{
			{expression: claims.Username, envVar: "PROXY_AUTOPROVISION_CLAIM_USERNAME"},
			{expression: claims.DisplayName, envVar: "PROXY_AUTOPROVISION_CLAIM_DISPLAYNAME"},
			{expression: claims.Email, envVar: "PROXY_AUTOPROVISION_CLAIM_EMAIL", optional: true},
			{expression: claims.Groups, envVar: "PROXY_AUTOPROVISION_CLAIM_GROUPS", optional: true},
		} {
			if claim.optional && claim.expression == "" {
				continue
			}
			if err := validateClaimExpression(claim.expression, claim.envVar, cfg.Service.Name); err != nil {
				return err
			}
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

	return nil
}

// validateClaimExpression checks JMESPath syntax and disallows arithmetic in claim expressions.
func validateClaimExpression(expr, envVar, service string) error {
	ast, err := parsing.NewParser().Parse(expr)
	if err != nil {
		return fmt.Errorf("invalid JMESPath expression '%s' for %s in service %s (keys with special characters must be quoted, e.g. '\"sub.roles\"'): %w", expr, envVar, service, err)
	}
	if hasArithmetic(ast) {
		return fmt.Errorf("invalid JMESPath expression '%s' for %s in service %s: arithmetic is not supported in claim expressions; quote claim keys containing hyphens, e.g. 'resource_access.\"opencloud-web\".roles'", expr, envVar, service)
	}
	return nil
}

func hasArithmetic(node parsing.ASTNode) bool {
	if node.NodeType == parsing.ASTArithmeticExpression || node.NodeType == parsing.ASTArithmeticUnaryExpression {
		return true
	}
	for _, child := range node.Children {
		if hasArithmetic(child) {
			return true
		}
	}
	return false
}
