package command

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/revisioncleanup"
	"github.com/rs/zerolog"
	"github.com/test-go/testify/require"

	"github.com/opencloud-eu/opencloud/pkg/metrics/batchjob"
	"github.com/opencloud-eu/opencloud/pkg/metrics/remotewrite/remotewritetest"
	"github.com/opencloud-eu/opencloud/services/storage-users/pkg/config"
)

func TestRevisionsCleanupMetricsOptions(t *testing.T) {
	configured := func() *config.Config {
		cfg := revisionsCleanupConfig()
		cfg.RevisionsCleanup.Metrics = config.RevisionsCleanupMetrics{
			RemoteWriteURL:      "http://prometheus:9090/api/v1/write",
			RemoteWriteUsername: "user",
			RemoteWritePassword: "secret",
			Job:                 "opencloud-revisions-cleanup",
			File:                "/var/lib/node_exporter/cleanup.prom",
		}
		return cfg
	}

	t.Run("the configuration is the default", func(t *testing.T) {
		cfg := configured()
		o, err := revisionsCleanupOptionsFor(t, cfg, "--all")
		require.NoError(t, err)
		require.Equal(t, cfg.RevisionsCleanup.Metrics, o.metrics)
	})

	t.Run("flags replace the configuration", func(t *testing.T) {
		o, err := revisionsCleanupOptionsFor(t, configured(), "--all",
			"--remote-write-url", "https://mimir/api/v1/push",
			"--remote-write-username", "other",
			"--remote-write-password-file", "/run/secrets/password",
			"--remote-write-bearer-token-file", "/run/secrets/token",
			"--remote-write-ca-file", "/etc/ca.pem",
			"--remote-write-insecure",
			"--metrics-job", "cron",
			"--metrics-instance", "node1",
			"--metrics-file", "/tmp/cleanup.prom",
		)
		require.NoError(t, err)
		require.Equal(t, config.RevisionsCleanupMetrics{
			RemoteWriteURL:             "https://mimir/api/v1/push",
			RemoteWriteUsername:        "other",
			RemoteWritePasswordFile:    "/run/secrets/password",
			RemoteWriteBearerTokenFile: "/run/secrets/token",
			RemoteWriteCAFile:          "/etc/ca.pem",
			RemoteWriteInsecure:        true,
			Job:                        "cron",
			Instance:                   "node1",
			File:                       "/tmp/cleanup.prom",
		}, o.metrics, "a file given as a flag replaces the configured password")
	})

	t.Run("empty flags turn the configured targets off", func(t *testing.T) {
		o, err := revisionsCleanupOptionsFor(t, configured(), "--all", "--remote-write-url", "", "--metrics-file", "")
		require.NoError(t, err)
		require.Empty(t, o.metrics.RemoteWriteURL)
		require.Empty(t, o.metrics.File)
	})
}

func TestRevisionsCleanupMetrics(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	file := filepath.Join(t.TempDir(), "cleanup.prom")
	run, err := revisionsCleanupMetrics(context.Background(), config.RevisionsCleanupMetrics{
		RemoteWriteURL: receiver.URL,
		Job:            "opencloud-revisions-cleanup",
		Instance:       "node1",
		File:           file,
	}, false)
	require.NoError(t, err)
	// as the cleanup counts what it deletes; a space type of its own, as the counters are global
	revisioncleanup.BytesDeleted.WithLabelValues("metrics-test").Add(2048)
	require.NoError(t, run.Finish(batchjob.Stopped))

	var bytesDeleted, runBytesDeleted, outcome []remotewritetest.Sample
	for _, s := range receiver.Samples() {
		switch {
		case s.Name() == "reva_revision_cleanup_bytes_deleted_total" && s.Labels["space_type"] == "metrics-test":
			bytesDeleted = append(bytesDeleted, s)
		case s.Name() == "reva_revision_cleanup_last_run_bytes_deleted" && s.Labels["space_type"] == "metrics-test":
			runBytesDeleted = append(runBytesDeleted, s)
		case s.Name() == "reva_revision_cleanup_last_run_outcome" && s.Labels["outcome"] == "stopped":
			outcome = append(outcome, s)
		}
	}
	require.Len(t, bytesDeleted, 2, "the sample of 0 at the start and the value")
	require.Equal(t, 2048.0, bytesDeleted[1].Value)
	require.Equal(t, "opencloud-revisions-cleanup", bytesDeleted[1].Labels["job"])
	require.Equal(t, "node1", bytesDeleted[1].Labels["instance"])
	require.Len(t, runBytesDeleted, 1, "the gauge of what the run deleted, once")
	require.Equal(t, 2048.0, runBytesDeleted[0].Value)
	require.Len(t, outcome, 1)
	require.Equal(t, 1.0, outcome[0].Value)

	content, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Contains(t, string(content), `reva_revision_cleanup_bytes_deleted_total{space_type="metrics-test"} 2048`)
	require.Contains(t, string(content), "reva_revision_cleanup_last_success_timestamp_seconds ")
}

func TestRevisionsCleanupMetricsDefaultInstance(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	run, err := revisionsCleanupMetrics(context.Background(), config.RevisionsCleanupMetrics{RemoteWriteURL: receiver.URL, Job: "cleanup"}, false)
	require.NoError(t, err)
	require.NoError(t, run.Finish(batchjob.Done))
	host, err := os.Hostname()
	require.NoError(t, err)
	samples := receiver.Samples()
	require.NotEmpty(t, samples)
	require.Equal(t, host, samples[0].Labels["instance"])
}

func TestRevisionsCleanupMetricsAuth(t *testing.T) {
	dir := t.TempDir()
	passwordFile := filepath.Join(dir, "password")
	require.NoError(t, os.WriteFile(passwordFile, []byte("secret\n"), 0o600))
	receiver := remotewritetest.NewReceiver(t)
	run, err := revisionsCleanupMetrics(context.Background(), config.RevisionsCleanupMetrics{
		RemoteWriteURL:          receiver.URL,
		RemoteWriteUsername:     "user",
		RemoteWritePasswordFile: passwordFile,
		Job:                     "cleanup",
	}, false)
	require.NoError(t, err)
	require.NoError(t, run.Finish(batchjob.Done))
	// user:secret, without the newline of the file
	require.Equal(t, "Basic dXNlcjpzZWNyZXQ=", receiver.Requests()[0].Header.Get("Authorization"))
}

func TestRevisionsCleanupMetricsDryRun(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	file := filepath.Join(t.TempDir(), "cleanup.prom")
	// a package of the test binary sets the global level to fatal
	level := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.TraceLevel)
	t.Cleanup(func() { zerolog.SetGlobalLevel(level) })
	var log bytes.Buffer
	ctx := zerolog.New(&log).WithContext(context.Background())
	run, err := revisionsCleanupMetrics(ctx, config.RevisionsCleanupMetrics{RemoteWriteURL: receiver.URL, Job: "cleanup", File: file}, true)
	require.NoError(t, err)
	require.NoError(t, run.Finish(batchjob.Done))
	require.Empty(t, receiver.Requests())
	_, err = os.Stat(file)
	require.True(t, errors.Is(err, os.ErrNotExist), "no metrics file: %v", err)
	require.Contains(t, log.String(), "a dry run writes no metrics")
}

func TestRevisionsCleanupMetricsRejects(t *testing.T) {
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("token"), 0o600))
	for name, tc := range map[string]struct {
		metrics config.RevisionsCleanupMetrics
		want    string
	}{
		"invalid URL": {config.RevisionsCleanupMetrics{RemoteWriteURL: "prometheus:9090", Job: "cleanup"}, "must be an http or https URL"},
		"token twice": {config.RevisionsCleanupMetrics{RemoteWriteURL: "http://prometheus", Job: "cleanup", RemoteWriteBearerToken: "t", RemoteWriteBearerTokenFile: tokenFile},
			"both STORAGE_USERS_REVISIONS_CLEANUP_METRICS_REMOTE_WRITE_BEARER_TOKEN and STORAGE_USERS_REVISIONS_CLEANUP_METRICS_REMOTE_WRITE_BEARER_TOKEN_FILE"},
		"missing password file": {config.RevisionsCleanupMetrics{RemoteWriteURL: "http://prometheus", Job: "cleanup", RemoteWriteUsername: "u", RemoteWritePasswordFile: filepath.Join(dir, "missing")},
			"could not read the secret of STORAGE_USERS_REVISIONS_CLEANUP_METRICS_REMOTE_WRITE_PASSWORD_FILE"},
		"no job": {config.RevisionsCleanupMetrics{RemoteWriteURL: "http://prometheus"}, "--metrics-job"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := revisionsCleanupMetrics(context.Background(), tc.metrics, false)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestRevisionsCleanupOutcome(t *testing.T) {
	require.Equal(t, batchjob.Done, revisionsCleanupOutcome(0, nil))
	require.Equal(t, batchjob.Failed, revisionsCleanupOutcome(exitFailed, nil))
	require.Equal(t, batchjob.Stopped, revisionsCleanupOutcome(exitStopped, nil))
	require.Equal(t, batchjob.Failed, revisionsCleanupOutcome(0, errors.New("could not open the storage")))
}
