package parser

import (
	"errors"
	"fmt"

	occfg "github.com/opencloud-eu/opencloud/pkg/config"
	"github.com/opencloud-eu/opencloud/pkg/shared"
	"github.com/opencloud-eu/opencloud/pkg/structs"
	"github.com/opencloud-eu/opencloud/services/ocm/pkg/config"
	"github.com/opencloud-eu/opencloud/services/ocm/pkg/config/defaults"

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

// Validate validates the config
func Validate(cfg *config.Config) error {
	switch cfg.OCMD.NotificationsSignatureMode {
	case "", "permissive":
		cfg.OCMD.NotificationsSignatureMode = "permissive"
	case "strict":
		if !cfg.OCMD.StandardNotifications {
			return errors.New("OCM_OCMD_NOTIFICATIONS_SIGNATURE_MODE=strict requires OCM_OCMD_STANDARD_NOTIFICATIONS=true")
		}
	default:
		return fmt.Errorf(
			"invalid OCM_OCMD_NOTIFICATIONS_SIGNATURE_MODE %q (expected permissive or strict)",
			cfg.OCMD.NotificationsSignatureMode,
		)
	}

	if cfg.GRPCClientTLS == nil && cfg.Commons != nil {
		cfg.GRPCClientTLS = structs.CopyOrZeroValue(cfg.Commons.GRPCClientTLS)
	}

	if cfg.ServiceAccount.ID == "" {
		return shared.MissingServiceAccountID(cfg.Service.Name)
	}
	if cfg.ServiceAccount.Secret == "" {
		return shared.MissingServiceAccountSecret(cfg.Service.Name)
	}

	return nil
}
