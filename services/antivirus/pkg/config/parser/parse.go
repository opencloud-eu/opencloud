package parser

import (
	"errors"

	occfg "github.com/opencloud-eu/opencloud/pkg/config"
	"github.com/opencloud-eu/opencloud/services/antivirus/pkg/config"
	"github.com/opencloud-eu/opencloud/services/antivirus/pkg/config/defaults"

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

// Validate validates our little config
func Validate(cfg *config.Config) error {
	switch {
	case cfg.Workers < 1:
		return errors.New("ANTIVIRUS_WORKERS must be at least 1")
	case cfg.PriorityMaxOutstandingJobs < 1:
		return errors.New("ANTIVIRUS_PRIORITY_MAX_OUTSTANDING_JOBS must be at least 1")
	case cfg.HighPriorityReservedWorkers < 0:
		return errors.New("ANTIVIRUS_HIGH_PRIORITY_RESERVED_WORKERS must not be negative")
	case cfg.QueueReplicas < 1:
		return errors.New("ANTIVIRUS_QUEUE_REPLICAS must be at least 1")
	}
	return nil
}
