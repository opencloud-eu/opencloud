package revaconfig

import (
	"bytes"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/options"
	"github.com/opencloud-eu/opencloud/reva/pkg/upload"
	"github.com/test-go/testify/require"

	"github.com/opencloud-eu/opencloud/pkg/config/envdecode"
	"github.com/opencloud-eu/opencloud/pkg/shared"
	"github.com/opencloud-eu/opencloud/pkg/storage"
	"github.com/opencloud-eu/opencloud/services/storage-users/pkg/config/defaults"
)

func TestMetadataPrefixReachesAllDrivers(t *testing.T) {
	t.Setenv("OC_METADATA_PREFIX", "user.foreign.")
	cfg := defaults.FullDefaultConfig()
	cfg.Commons = &shared.Commons{GRPCClientTLS: &shared.GRPCClientTLS{}}
	require.NoError(t, envdecode.Decode(cfg))

	for name, driver := range map[string]map[string]any{
		"posix":                  Posix(cfg, false, false),
		"decomposed":             Decomposed(cfg),
		"decomposed no events":   DecomposedNoEvents(cfg),
		"decomposeds3":           DecomposedS3(cfg),
		"decomposeds3 no events": DecomposedS3NoEvents(cfg),
	} {
		require.Equal(t, "user.foreign.", driver["metadata_prefix"], name)
	}
}

func TestSpacesMaxQuotaReachesAllDrivers(t *testing.T) {
	t.Setenv("OC_SPACES_MAX_QUOTA", "50")
	cfg := defaults.FullDefaultConfig()
	cfg.Commons = &shared.Commons{GRPCClientTLS: &shared.GRPCClientTLS{}}
	require.NoError(t, envdecode.Decode(cfg))

	for name, driver := range map[string]map[string]any{
		"posix":                  Posix(cfg, false, false),
		"decomposed":             Decomposed(cfg),
		"decomposed no events":   DecomposedNoEvents(cfg),
		"decomposeds3":           DecomposedS3(cfg),
		"decomposeds3 no events": DecomposedS3NoEvents(cfg),
	} {
		require.Equal(t, uint64(50), driver["max_quota"], name)
	}
}

func TestSSECKeyReachesS3Drivers(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32))
	t.Setenv("STORAGE_USERS_DECOMPOSEDS3_SSE_C_KEY", key)
	cfg := defaults.FullDefaultConfig()
	cfg.Commons = &shared.Commons{GRPCClientTLS: &shared.GRPCClientTLS{}}
	require.NoError(t, envdecode.Decode(cfg))
	require.Equal(t, key, DecomposedS3(cfg)["s3.sse_c_key"])
	require.Equal(t, key, DecomposedS3NoEvents(cfg)["s3.sse_c_key"])
}

func TestLegacyDriverAliases(t *testing.T) {
	for _, tc := range []struct{ legacy, replacement string }{
		{"ocis", "decomposed"},
		{"s3ng", "decomposeds3"},
	} {
		t.Run(tc.legacy, func(t *testing.T) {
			cfg := defaults.FullDefaultConfig()
			cfg.Commons = &shared.Commons{GRPCClientTLS: &shared.GRPCClientTLS{}}
			cfg.GRPC.TLS = &shared.GRPCServiceTLS{}
			cfg.Driver = tc.legacy
			cfg.Drivers.Decomposed.MetadataPrefix = "user.other."
			cfg.Drivers.DecomposedS3.MetadataPrefix = "user.other."

			rcfg := StorageUsersConfigFromStruct(cfg)
			// Both Reva services must resolve the alias to the replacement driver and
			// use the legacy prefix instead of the configured one.
			for _, service := range []struct{ protocol, name string }{{"grpc", "storageprovider"}, {"http", "dataprovider"}} {
				services := rcfg[service.protocol].(map[string]any)["services"].(map[string]any)
				c := services[service.name].(map[string]any)
				require.Equal(t, tc.replacement, c["driver"])
				drivers := c["drivers"].(map[string]any)
				driver := drivers[tc.replacement].(map[string]any)
				require.Equal(t, storage.LegacyMetadataPrefix(), driver["metadata_prefix"])
				_, present := drivers[tc.legacy]
				require.False(t, present)
			}
			// Resolving an alias must not change the original OpenCloud config.
			require.Equal(t, "user.other.", cfg.Drivers.Decomposed.MetadataPrefix)
			require.Equal(t, "user.other.", cfg.Drivers.DecomposedS3.MetadataPrefix)
		})
	}
}

func TestRevisionsCleanupReachesAllDrivers(t *testing.T) {
	drivers := func(t *testing.T) map[string]map[string]any {
		cfg := defaults.FullDefaultConfig()
		cfg.Commons = &shared.Commons{GRPCClientTLS: &shared.GRPCClientTLS{}}
		if err := envdecode.Decode(cfg); !errors.Is(err, envdecode.ErrNoTargetFieldsAreSet) {
			require.NoError(t, err)
		}
		return map[string]map[string]any{
			"posix":                  Posix(cfg, false, false),
			"decomposed":             Decomposed(cfg),
			"decomposed no events":   DecomposedNoEvents(cfg),
			"decomposeds3":           DecomposedS3(cfg),
			"decomposeds3 no events": DecomposedS3NoEvents(cfg),
		}
	}

	t.Run("defaults keep all revisions", func(t *testing.T) {
		for name, driver := range drivers(t) {
			o, err := options.New(driver)
			require.NoError(t, err, name)
			require.Equal(t, "disabled", o.RevisionsCleanupStrategy, name)
			require.Empty(t, o.RevisionsCleanupStrategyPersonal, name)
			require.Empty(t, o.RevisionsCleanupStrategyProject, name)
			require.True(t, o.RevisionsCleanupAsync, name)
			require.Equal(t, 0, o.RevisionsCleanupAsyncWorkers, name)
			require.Equal(t, 0, o.RevisionsCleanupAsyncQueueSize, name)
			require.Equal(t, "drop", o.RevisionsCleanupAsyncQueueFull, name)
			require.Equal(t, 5*time.Second, o.RevisionsCleanupAsyncQueueFullTimeout, name)
		}
	})

	t.Run("environment variables", func(t *testing.T) {
		t.Setenv("STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY", "7d, auto, 90d")
		t.Setenv("STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY_PERSONAL", "5, 30d")
		t.Setenv("STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY_PROJECT", "disabled")
		t.Setenv("STORAGE_USERS_REVISIONS_CLEANUP_ASYNC", "false")
		t.Setenv("STORAGE_USERS_REVISIONS_CLEANUP_ASYNC_WORKERS", "3")
		t.Setenv("STORAGE_USERS_REVISIONS_CLEANUP_ASYNC_QUEUE_SIZE", "42")
		t.Setenv("STORAGE_USERS_REVISIONS_CLEANUP_ASYNC_QUEUE_FULL", "block")
		t.Setenv("STORAGE_USERS_REVISIONS_CLEANUP_ASYNC_QUEUE_FULL_TIMEOUT", "1m")
		for name, driver := range drivers(t) {
			// decoded by reva, so that a key it does not know would show up as a default value
			o, err := options.New(driver)
			require.NoError(t, err, name)
			require.Equal(t, "7d, auto, 90d", o.RevisionsCleanupStrategy, name)
			require.Equal(t, "5, 30d", o.RevisionsCleanupStrategyPersonal, name)
			require.Equal(t, "disabled", o.RevisionsCleanupStrategyProject, name)
			require.False(t, o.RevisionsCleanupAsync, name)
			require.Equal(t, 3, o.RevisionsCleanupAsyncWorkers, name)
			require.Equal(t, 42, o.RevisionsCleanupAsyncQueueSize, name)
			require.Equal(t, "block", o.RevisionsCleanupAsyncQueueFull, name)
			require.Equal(t, time.Minute, o.RevisionsCleanupAsyncQueueFullTimeout, name)
		}
	})
}

func TestCommitRetriesReachAllDrivers(t *testing.T) {
	drivers := func(t *testing.T) map[string]map[string]any {
		cfg := defaults.FullDefaultConfig()
		cfg.Commons = &shared.Commons{GRPCClientTLS: &shared.GRPCClientTLS{}}
		if err := envdecode.Decode(cfg); !errors.Is(err, envdecode.ErrNoTargetFieldsAreSet) {
			require.NoError(t, err)
		}
		// only the drivers with events run the postprocessing that commits the uploads
		return map[string]map[string]any{
			"posix":        Posix(cfg, false, false),
			"decomposed":   Decomposed(cfg),
			"decomposeds3": DecomposedS3(cfg),
		}
	}

	t.Run("defaults are the ones of reva", func(t *testing.T) {
		reva := upload.AsyncConfFromDriverConf(map[string]any{})
		for name, driver := range drivers(t) {
			ac := upload.AsyncConfFromDriverConf(driver)
			require.Equal(t, reva.CommitMaxRetries, ac.CommitMaxRetries, name)
			require.Equal(t, reva.CommitRetryBackoff, ac.CommitRetryBackoff, name)
		}
	})

	t.Run("environment variables", func(t *testing.T) {
		t.Setenv("STORAGE_USERS_EVENTS_COMMIT_MAX_RETRIES", "720")
		t.Setenv("STORAGE_USERS_EVENTS_COMMIT_RETRY_BACKOFF", "10s")
		for name, driver := range drivers(t) {
			// decoded by reva, so that a key it does not know would show up as its default
			ac := upload.AsyncConfFromDriverConf(driver)
			require.Equal(t, 720, ac.CommitMaxRetries, name)
			require.Equal(t, 10*time.Second, ac.CommitRetryBackoff, name)
		}
	})
}
