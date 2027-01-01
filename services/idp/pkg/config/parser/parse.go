package parser

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	occfg "github.com/opencloud-eu/opencloud/pkg/config"
	"github.com/opencloud-eu/opencloud/pkg/shared"
	"github.com/opencloud-eu/opencloud/services/idp/pkg/config"
	"github.com/opencloud-eu/opencloud/services/idp/pkg/config/defaults"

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
	switch cfg.IDP.IdentityManager {
	case "cs3":
		if cfg.MachineAuthAPIKey == "" {
			return shared.MissingMachineAuthApiKeyError(cfg.Service.Name)
		}
	case "ldap":
		if cfg.Ldap.BindPassword == "" {
			return shared.MissingLDAPBindPassword(cfg.Service.Name)
		}
	}

	ids := make(map[string]bool, len(cfg.Authorities))
	for _, authority := range cfg.Authorities {
		switch {
		case authority.ID == "":
			return fmt.Errorf("the %s service has an authority without id", cfg.Service.Name)
		case ids[authority.ID]:
			return fmt.Errorf("the %s service has more than one authority with the id %q", cfg.Service.Name, authority.ID)
		case !strings.HasPrefix(authority.Iss, "https://"):
			return fmt.Errorf("the iss of the %s authority %q must start with https://", cfg.Service.Name, authority.ID)
		case authority.ClientID == "":
			return fmt.Errorf("the %s service has the authority %q without client_id", cfg.Service.Name, authority.ID)
		case len(authority.Scopes) > 0 && !slices.Contains(authority.Scopes, "openid"):
			return fmt.Errorf("the scopes of the %s authority %q must include openid", cfg.Service.Name, authority.ID)
		}
		ids[authority.ID] = true
	}

	return nil
}
