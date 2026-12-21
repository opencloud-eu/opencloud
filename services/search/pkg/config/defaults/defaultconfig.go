package defaults

import (
	"path/filepath"
	"time"

	"github.com/opencloud-eu/opencloud/pkg/config/defaults"
	"github.com/opencloud-eu/opencloud/pkg/shared"
	"github.com/opencloud-eu/opencloud/pkg/structs"
	"github.com/opencloud-eu/opencloud/services/search/pkg/config"
)

// the task timeout of tika server 3, tika 4 allows up to an hour per file
const defaultTikaTimeout = 5 * time.Minute

// FullDefaultConfig returns a fully initialized default configuration
func FullDefaultConfig() *config.Config {
	cfg := DefaultConfig()

	EnsureDefaults(cfg)

	return cfg
}

// DefaultConfig returns a basic default configuration
func DefaultConfig() *config.Config {
	return &config.Config{
		Debug: config.Debug{
			Addr:  "127.0.0.1:9224",
			Token: "",
		},
		GRPC: config.GRPCConfig{
			Addr:      "127.0.0.1:9220",
			Namespace: "eu.opencloud.api",
		},
		Service: config.Service{
			Name: "search",
		},
		Reva: shared.DefaultRevaConfig(),
		Engine: config.Engine{
			Type: "bleve",
			Bleve: config.EngineBleve{
				Datapath: filepath.Join(defaults.BaseDataPath(), "search"),
			},
			OpenSearch: config.EngineOpenSearch{
				ResourceIndex: config.EngineOpenSearchResourceIndex{
					Name: "opencloud-resource",
				},
			},
		},
		Extractor: config.Extractor{
			Type:             "basic",
			CS3AllowInsecure: false,
			Tika: config.ExtractorTika{
				TikaURL:        "http://127.0.0.1:9998",
				CleanStopWords: false,
				Timeout:        defaultTikaTimeout,
			},
		},
		Events: config.Events{
			Endpoint:         "127.0.0.1:9233",
			Cluster:          "opencloud-cluster",
			DebounceDuration: 1000,
			AsyncUploads:     true,
			NumConsumers:     1,
			EnableTLS:        false,
			MaxAckPending:    1000,
			AckWait:          1 * time.Minute,
			IndexRetryDelay:  2 * time.Minute,
			IndexMaxRuns:     5,
		},
		ContentExtractionSizeLimit: 20 * 1024 * 1024, // Limit content extraction to <20MB files by default
		ContentExtractionTextLimit: 16 * 1024 * 1024, // as much text as one index batch holds
		BatchSize:                  50,
		ReindexMaxConcurrency:      3,
		QueryTemplate:              "(" + config.QueryPlaceholder + `) AND (NOT path:"./.space" AND NOT id:` + config.PersonalSpaceRootPlaceholder + `)`,
	}
}

// EnsureDefaults adds default values to the configuration if they are not set yet
func EnsureDefaults(cfg *config.Config) {
	if cfg.LogLevel == "" {
		cfg.LogLevel = "error"
	}

	if cfg.TokenManager == nil && cfg.Commons != nil && cfg.Commons.TokenManager != nil {
		cfg.TokenManager = &config.TokenManager{
			JWTSecret: cfg.Commons.TokenManager.JWTSecret,
		}
	} else if cfg.TokenManager == nil {
		cfg.TokenManager = &config.TokenManager{}
	}

	if cfg.Reva == nil && cfg.Commons != nil {
		cfg.Reva = structs.CopyOrZeroValue(cfg.Commons.Reva)
	}
	if cfg.GRPCClientTLS == nil && cfg.Commons != nil {
		cfg.GRPCClientTLS = structs.CopyOrZeroValue(cfg.Commons.GRPCClientTLS)
	}
	if cfg.GRPCClientOptions == nil && cfg.Commons != nil {
		cfg.GRPCClientOptions = structs.CopyOrZeroValue(cfg.Commons.GRPCClientOptions)
	}
	if cfg.GRPC.TLS == nil && cfg.Commons != nil {
		cfg.GRPC.TLS = structs.CopyOrZeroValue(cfg.Commons.GRPCServiceTLS)
	}
}

// Sanitize sanitizes the configuration
func Sanitize(cfg *config.Config) {
	// no http endpoint to be sanitized
}
