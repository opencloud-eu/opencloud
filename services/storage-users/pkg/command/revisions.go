package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
	"github.com/spf13/cobra"

	"github.com/opencloud-eu/opencloud/pkg/config/configlog"
	"github.com/opencloud-eu/opencloud/pkg/metrics/batchjob"
	"github.com/opencloud-eu/opencloud/pkg/metrics/remotewrite"
	opencloudstorage "github.com/opencloud-eu/opencloud/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/registry"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/revisioncleanup"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/opencloud-eu/opencloud/reva/pkg/store"
	"github.com/opencloud-eu/opencloud/services/storage-users/pkg/config"
	"github.com/opencloud-eu/opencloud/services/storage-users/pkg/config/parser"
	"github.com/opencloud-eu/opencloud/services/storage-users/pkg/event"
	"github.com/opencloud-eu/opencloud/services/storage-users/pkg/revaconfig"
)

// The exit codes of the revisions cleanup command
const (
	exitFailed  = 1 // the cleanup or some of its files failed, or it was interrupted
	exitStopped = 2 // stopped by --timeout before all files were cleaned up
)

// Revisions wraps the commands for the revisions (versions) of files.
func Revisions(cfg *config.Config) *cobra.Command {
	revisionsCmd := &cobra.Command{
		Use:   "revisions",
		Short: "manage the revisions (versions) of files",
	}
	revisionsCmd.AddCommand(RevisionsCleanup(cfg))
	return revisionsCmd
}

// RevisionsCleanup deletes old revisions of the files of whole spaces, folders or files.
func RevisionsCleanup(cfg *config.Config) *cobra.Command {
	cmd, _ := revisionsCleanupCommand(cfg)
	return cmd
}

// revisionsCleanupCommand returns the revisions cleanup command, and the values of its flags.
func revisionsCleanupCommand(cfg *config.Config) (*cobra.Command, *revisionsCleanupFlags) {
	f := &revisionsCleanupFlags{}
	cmd := &cobra.Command{
		Use:   "cleanup",
		Short: "Delete old revisions according to a cleanup strategy",
		Long: `Delete old revisions (versions) of files according to a cleanup strategy.

The storage-users service cleans up the revisions of a file whenever it gets a new one,
with the strategy configured in STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY, or the one of
the type of the file's space, STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY_PERSONAL or
STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY_PROJECT. This command cleans up the revisions of
files that are not changed anymore, or applies a different strategy once, e.g. after the
strategy was changed or to free storage.

Exactly one of these selects the files to clean up:
  --space <id>      all files of a space, repeatable; with --path, only that file or
                    folder within the space
  --all             all files of all spaces
  --fs-path <path>  a file or folder by its path on disk ('posix' driver only)

The strategies and the settings of the background workers default to the configured
ones (STORAGE_USERS_REVISIONS_CLEANUP_*) and can be overridden for this run:
--strategy-personal and --strategy-project replace the strategy of the personal or the
project spaces, --strategy applies one strategy to all spaces, whatever is configured
for their types, and can't be combined with the other two. See the
description of STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY for the strategies, e.g. '30d',
'10' or '7d, auto, 90d'. Only --queue-full defaults to 'block' without a timeout,
whatever is configured: the command finds files faster than the workers clean them up,
so dropping the files that find the queue full would skip most of them.

The times of the strategy (midnight for 'D' and 'W', the days, weeks and hours of
'auto') and the times the command prints are in its local time zone: the one set with
the TZ environment variable, or else the time zone of the system, or else UTC. Run it
with the same time zone as the server, otherwise it decides differently than the server
would, e.g. with 'TZ=UTC' if the server runs in UTC.

The command uses the storage directly, with the configuration of the storage-users
service, and can run while the service is running. It needs access to the storage and,
for the 'posix' driver, to NATS. With the single binary, NATS runs within the server:
without a running server, the command gives up after 10 seconds. Run it as the user
that OpenCloud runs as, e.g. with 'sudo -u': the lock files it creates belong to the
user that runs it, and OpenCloud may not be able to open them otherwise. Unless it is a
dry run, the command warns when the storage belongs to another user.

By default, it prints a line for every file it deleted revisions of, could not clean
up or skipped, and a summary; not for the files of spaces whose strategy is 'disabled'.
--verbose prints every file with its strategy and every revision, what was decided
about it and why. --json prints the same as JSON objects, one per line.

The server must learn about the revisions the command deletes: its file metadata cache must
be shared between processes, e.g. with STORAGE_USERS_FILEMETADATA_CACHE_STORE=nats-js-kv.
With a cache kept in the memory of each process ('memory', the default, or 'ocmem'), the
server lists the versions of a file from disk all the same, but a list of versions that is
already open keeps showing the deleted ones, and downloading or restoring one of them fails.
The command therefore refuses to run with such a cache, unless --allow-local-cache is given.
A dry run always keeps a cache of its own in its memory: it deletes nothing the server would
have to learn about, and leaves the shared cache alone.

--dry-run deletes nothing and prints what would be deleted. It changes nothing on
disk, and doesn't keep the files locked while it decides: its decisions are a
snapshot, and a real run may decide differently for files that change meanwhile.

--timeout stops the cleanup gracefully: the files being cleaned up are finished, the
files still waiting are skipped. It can't interrupt a file that waits for the lock of
another process, though, so the command can run longer than the timeout. As every run
starts over from the beginning, combine --timeout with --shuffle for regular runs, e.g.
by a cron job, so that every run starts in a different place.

Ctrl-C stops the cleanup like --timeout. A second ctrl-c ends the command right away,
e.g. when it waits for a lock: that can leave the content of a deleted revision on the
storage, unused, so use it only when the first one doesn't help.

The command can report its runs to the monitoring, e.g. of a cron job: the server exports
the metrics of the revisions it deletes, but the command ends when it is done and can't be
scraped. --remote-write-url writes them to a Prometheus remote write receiver (e.g.
Prometheus started with --web.enable-remote-write-receiver, Mimir or Grafana Cloud) every
15 seconds and at the end of the run: the counters of the server,
reva_revision_cleanup_revisions_deleted_total, reva_revision_cleanup_bytes_deleted_total and
reva_revision_cleanup_purge_failures_total, with the job label of --metrics-job, so that a
dashboard can add up what the server and the command deleted, and gauges about the run:
reva_revision_cleanup_last_run_timestamp_seconds,
reva_revision_cleanup_last_success_timestamp_seconds (a run stopped by --timeout counts as a
success), reva_revision_cleanup_last_run_duration_seconds and
reva_revision_cleanup_last_run_outcome, and what the run counted:
reva_revision_cleanup_last_run_revisions_deleted, reva_revision_cleanup_last_run_bytes_deleted
and reva_revision_cleanup_last_run_purge_failures. Written only once, the gauges need a query
with a range, e.g. 'last_over_time(reva_revision_cleanup_last_success_timestamp_seconds[3d])',
and add up exactly with 'sum_over_time(reva_revision_cleanup_last_run_bytes_deleted[1d])',
unlike increase() of the counters, which extrapolates. --metrics-file writes the counters and
the gauges about the run to a file at the end of the run, for the textfile collector of the
node exporter; the counters in it add up over the runs. A failed write is only a warning.
A dry run writes no metrics. The settings can also be given with the
STORAGE_USERS_REVISIONS_CLEANUP_METRICS_* environment variables, the password and the token
of the remote write receiver only there or in a file.

Exit codes: 0 when done, 1 if the cleanup or any file failed, or if it was interrupted
(ctrl-c, SIGTERM), 2 if --timeout stopped the cleanup before all files were cleaned up
(and nothing failed).`,
		Example: `  opencloud storage-users revisions cleanup --all --strategy "auto, 90d" --dry-run
  opencloud storage-users revisions cleanup --all --strategy-project "7d, auto, 52w" --dry-run --verbose
  opencloud storage-users revisions cleanup --space <space id> --path /Documents --strategy 10
  opencloud storage-users revisions cleanup --all --timeout 1h --shuffle`,
		PreRunE: func(_ *cobra.Command, _ []string) error {
			return configlog.ReturnError(parser.ParseConfig(cfg))
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			code, err := runRevisionsCleanup(cmd, cfg, f)
			if err != nil {
				return err
			}
			if code != 0 {
				os.Exit(code)
			}
			return nil
		},
	}
	flags := cmd.Flags()
	flags.StringSliceVar(&f.spaces, "space", nil, "the id of a space to clean up, repeatable")
	flags.StringVar(&f.o.request.Path, "path", "", "a file or folder within the space given by --space, to clean up only that")
	flags.StringVarP(&f.o.request.FSPath, "fs-path", "p", "", "a file or folder to clean up, by its path on disk ('posix' driver only)")
	flags.BoolVarP(&f.o.request.All, "all", "a", false, "clean up all spaces")
	flags.StringVarP(&f.strategy, "strategy", "s", "", "a cleanup strategy for all spaces, instead of the configured ones (STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY and those of the space types)")
	flags.StringVar(&f.strategyPersonal, "strategy-personal", "", "the cleanup strategy for personal spaces, defaults to STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY_PERSONAL; can't be combined with --strategy")
	flags.StringVar(&f.strategyProject, "strategy-project", "", "the cleanup strategy for project spaces, defaults to STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY_PROJECT; can't be combined with --strategy")
	flags.BoolVarP(&f.o.request.DryRun, "dry-run", "n", false, "delete nothing, only print what would be deleted")
	flags.BoolVarP(&f.o.verbose, "verbose", "v", false, "print every file and every revision, with the decision and its reason")
	flags.BoolVarP(&f.o.json, "json", "j", false, "print JSON objects, one per line, instead of text")
	flags.DurationVarP(&f.o.timeout, "timeout", "t", 0, "stop the cleanup gracefully after this time, e.g. 30m or 2h; 0 never stops it")
	flags.BoolVar(&f.o.request.Shuffle, "shuffle", false, "clean up the spaces and the files within each folder in a random order")
	flags.BoolVar(&f.async, "async", false, "clean up files in background workers, while looking for more, defaults to STORAGE_USERS_REVISIONS_CLEANUP_ASYNC")
	flags.IntVar(&f.workers, "workers", 0, "the number of background workers, 0 for automatic, defaults to STORAGE_USERS_REVISIONS_CLEANUP_ASYNC_WORKERS")
	flags.IntVar(&f.queueSize, "queue-size", 0, "the number of files that can wait for a worker, 0 for automatic, defaults to STORAGE_USERS_REVISIONS_CLEANUP_ASYNC_QUEUE_SIZE")
	flags.StringVar(&f.queueFull, "queue-full", string(revisioncleanup.QueueFullBlock), "'block' (wait for room) or 'drop' (skip) files when the queue is full")
	flags.DurationVar(&f.queueFullTimeout, "queue-full-timeout", 0, "with --queue-full block, skip a file after waiting this long for room, e.g. 10s; 0 waits as long as it takes")
	flags.BoolVar(&f.allowLocalCache, "allow-local-cache", false, "run even though the file metadata cache is kept in the memory of each process, so that the server doesn't learn about the deleted revisions")
	m := &f.metrics
	flags.StringVar(&m.RemoteWriteURL, "remote-write-url", "", "write the metrics of the run to this Prometheus remote write receiver, e.g. http://prometheus:9090/api/v1/write, defaults to STORAGE_USERS_REVISIONS_CLEANUP_METRICS_REMOTE_WRITE_URL")
	flags.StringVar(&m.RemoteWriteUsername, "remote-write-username", "", "the username for basic auth with the remote write receiver, defaults to STORAGE_USERS_REVISIONS_CLEANUP_METRICS_REMOTE_WRITE_USERNAME")
	flags.StringVar(&m.RemoteWritePasswordFile, "remote-write-password-file", "", "a file with the password for basic auth with the remote write receiver, defaults to STORAGE_USERS_REVISIONS_CLEANUP_METRICS_REMOTE_WRITE_PASSWORD_FILE")
	flags.StringVar(&m.RemoteWriteBearerTokenFile, "remote-write-bearer-token-file", "", "a file with a bearer token for the remote write receiver, defaults to STORAGE_USERS_REVISIONS_CLEANUP_METRICS_REMOTE_WRITE_BEARER_TOKEN_FILE")
	flags.StringVar(&m.RemoteWriteCAFile, "remote-write-ca-file", "", "a file with the certificates of the authorities to trust for the remote write receiver, defaults to STORAGE_USERS_REVISIONS_CLEANUP_METRICS_REMOTE_WRITE_CA_FILE")
	flags.BoolVar(&m.RemoteWriteInsecure, "remote-write-insecure", false, "don't verify the certificate of the remote write receiver, only for tests, defaults to STORAGE_USERS_REVISIONS_CLEANUP_METRICS_REMOTE_WRITE_INSECURE")
	flags.StringVar(&m.Job, "metrics-job", "", "the job label of the metrics written with remote write, defaults to STORAGE_USERS_REVISIONS_CLEANUP_METRICS_JOB")
	flags.StringVar(&m.Instance, "metrics-instance", "", "the instance label of the metrics written with remote write, defaults to STORAGE_USERS_REVISIONS_CLEANUP_METRICS_INSTANCE, or else the host name")
	flags.StringVar(&m.File, "metrics-file", "", "write the metrics of the run to this file at its end, for the textfile collector of the node exporter, defaults to STORAGE_USERS_REVISIONS_CLEANUP_METRICS_FILE")
	return cmd, f
}

// revisionsCleanupFlags holds the values of the flags of the revisions cleanup command: in o
// the ones that are used as they are, the others are turned into options by options.
type revisionsCleanupFlags struct {
	o        revisionsCleanupOptions
	spaces   []string
	strategy string
	// the strategies of the space types, see revisioncleanup.Request.StrategyPersonal
	strategyPersonal string
	strategyProject  string
	async            bool
	workers          int
	queueSize        int
	queueFull        string
	// the settings of a full queue, which, unlike the others, don't default to the configured
	// ones, see the help of the command
	queueFullTimeout time.Duration
	// run even with a file metadata cache local to each process, see checkFileMetadataCache
	allowLocalCache bool
	// the settings of the metrics given as flags, see metricsFlags
	metrics config.RevisionsCleanupMetrics
}

// revisionsCleanupOptions are the settings of a run of the revisions cleanup command
type revisionsCleanupOptions struct {
	request revisioncleanup.Request
	timeout time.Duration
	verbose bool
	json    bool
	// where to write the metrics of the run, see revisionsCleanupMetrics
	metrics config.RevisionsCleanupMetrics
}

// options builds the options of a run from the flags, with the configured strategy and async
// settings unless the flags override them; changed tells whether a flag was given.
func (f *revisionsCleanupFlags) options(cfg *config.Config, changed func(name string) bool) (revisionsCleanupOptions, error) {
	o := f.o
	r := &o.request

	for _, space := range f.spaces {
		// accept the ids as the APIs show them, e.g. <storage id>$<space id>
		id, err := storagespace.ParseID(space)
		if err != nil {
			return o, fmt.Errorf("invalid space id %q: %w", space, err)
		}
		if id.GetSpaceId() == "" {
			return o, fmt.Errorf("invalid space id %q: it has no space id", space)
		}
		// a resource id of a file or folder within the space would clean up the whole space
		if node := id.GetOpaqueId(); node != "" && node != id.GetSpaceId() {
			return o, fmt.Errorf("invalid space id %q: it is the id of a file or folder within space %q, give the space with --space and the file or folder with --path", space, id.GetSpaceId())
		}
		r.SpaceIDs = append(r.SpaceIDs, id.GetSpaceId())
	}
	if r.Path != "" && len(r.SpaceIDs) == 0 {
		return o, errors.New("--path requires --space")
	}
	// without --strategy, the storage driver applies the configured strategies, by the type
	// of each space, unless the flags of the space types replace them; with it, that one
	// strategy to all spaces
	if changed("strategy") {
		r.Strategy = f.strategy
	}
	if changed("strategy-personal") {
		r.StrategyPersonal = f.strategyPersonal
	}
	if changed("strategy-project") {
		r.StrategyProject = f.strategyProject
	}
	if r.Strategy != "" && (r.StrategyPersonal != "" || r.StrategyProject != "") {
		// the request would be rejected as well, but this names the flags
		return o, errors.New("--strategy applies to all spaces and can't be combined with --strategy-personal or --strategy-project")
	}
	err := r.Validate()
	if err != nil {
		return o, err
	}
	if r.FSPath != "" && cfg.Driver != "posix" {
		return o, fmt.Errorf("--fs-path is only supported by the 'posix' driver, not by %q", cfg.Driver)
	}
	// a dry run deletes nothing, so the server's cache can't go stale
	if !r.DryRun && !f.allowLocalCache {
		if err := checkFileMetadataCache(cfg.FilemetadataCache.Store); err != nil {
			return o, err
		}
	}

	if err := checkStrategies(cfg, *r); err != nil {
		return o, err
	}

	async := revisioncleanup.AsyncOptions{
		Enabled:   cfg.RevisionsCleanup.Async,
		Workers:   cfg.RevisionsCleanup.AsyncWorkers,
		QueueSize: cfg.RevisionsCleanup.AsyncQueueSize,
		// not the configured ones, see revisionsCleanupFlags.queueFullTimeout
		QueueFull:        revisioncleanup.QueueFullPolicy(f.queueFull),
		QueueFullTimeout: f.queueFullTimeout,
	}
	if changed("async") {
		async.Enabled = f.async
	}
	if changed("workers") {
		async.Workers = f.workers
	}
	if changed("queue-size") {
		async.QueueSize = f.queueSize
	}
	r.Async = &async

	if o.timeout < 0 {
		return o, fmt.Errorf("invalid timeout %s", o.timeout)
	}

	o.metrics = cfg.RevisionsCleanup.Metrics
	for _, flag := range f.metricsFlags(&o.metrics) {
		if changed(flag.name) {
			*flag.setting = flag.value
		}
	}
	if changed("remote-write-insecure") {
		o.metrics.RemoteWriteInsecure = f.metrics.RemoteWriteInsecure
	}
	return o, nil
}

// metricsFlag is a string flag of the metrics, with the setting it replaces when given.
type metricsFlag struct {
	name    string
	setting *string
	value   string
}

// metricsFlags returns the string flags of the metrics with the settings they replace in m.
// A file given as a flag also replaces the value configured instead of a file.
func (f *revisionsCleanupFlags) metricsFlags(m *config.RevisionsCleanupMetrics) []metricsFlag {
	return []metricsFlag{
		{"remote-write-url", &m.RemoteWriteURL, f.metrics.RemoteWriteURL},
		{"remote-write-username", &m.RemoteWriteUsername, f.metrics.RemoteWriteUsername},
		{"remote-write-password-file", &m.RemoteWritePasswordFile, f.metrics.RemoteWritePasswordFile},
		{"remote-write-password-file", &m.RemoteWritePassword, ""},
		{"remote-write-bearer-token-file", &m.RemoteWriteBearerTokenFile, f.metrics.RemoteWriteBearerTokenFile},
		{"remote-write-bearer-token-file", &m.RemoteWriteBearerToken, ""},
		{"remote-write-ca-file", &m.RemoteWriteCAFile, f.metrics.RemoteWriteCAFile},
		{"metrics-job", &m.Job, f.metrics.Job},
		{"metrics-instance", &m.Instance, f.metrics.Instance},
		{"metrics-file", &m.File, f.metrics.File},
	}
}

// checkStrategies checks the strategies of a run before the storage is opened: each of them,
// naming the flag or the setting of an invalid one, and that one of them deletes anything.
func checkStrategies(cfg *config.Config, r revisioncleanup.Request) error {
	policy := revisioncleanup.PolicyConfig{
		Default: cfg.RevisionsCleanup.Strategy,
		SpaceTypes: map[string]string{
			storagespace.TypePersonal: cfg.RevisionsCleanup.StrategyPersonal,
			storagespace.TypeProject:  cfg.RevisionsCleanup.StrategyProject,
		},
		Forced: r.Strategy,
	}
	settings := []struct{ name, strategy string }{
		{"--strategy", policy.Forced},
		{"STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY", policy.Default},
		{"STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY_PERSONAL", policy.SpaceTypes[storagespace.TypePersonal]},
		{"STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY_PROJECT", policy.SpaceTypes[storagespace.TypeProject]},
	}
	// the flags of the space types replace the configured ones, as the storage driver does
	for _, flag := range []struct{ name, spaceType, strategy string }{
		{"--strategy-personal", storagespace.TypePersonal, r.StrategyPersonal},
		{"--strategy-project", storagespace.TypeProject, r.StrategyProject},
	} {
		if strings.TrimSpace(flag.strategy) != "" {
			policy.SpaceTypes[flag.spaceType] = flag.strategy
			settings = append(settings, struct{ name, strategy string }{flag.name, flag.strategy})
		}
	}
	for _, s := range settings {
		if _, err := revisioncleanup.New(s.strategy); err != nil {
			return fmt.Errorf("invalid strategy %q in %s: %w", s.strategy, s.name, err)
		}
	}
	switch p, err := revisioncleanup.NewPolicy(policy); {
	case err != nil:
		return err
	case !p.Enabled():
		return errors.New("no strategy: the revisions cleanup is disabled, give one with --strategy, --strategy-personal or --strategy-project, or configure STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY, STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY_PERSONAL or STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY_PROJECT")
	}
	return nil
}

// localCacheStores are the cache stores that keep the cache in the memory of each process.
var localCacheStores = []string{store.TypeMemory, store.TypeOCMem}

// checkFileMetadataCache returns an error if the file metadata cache of the storage is kept in the
// memory of each process. The command runs in a process of its own, so the server doesn't learn
// about the revisions it deletes. The server lists the revisions of a file from disk, so a new
// list is right, but a list that is already open, e.g. in the Versions panel, keeps showing the
// deleted ones, and downloading or restoring one of them fails with "not found", as they are gone
// from disk.
func checkFileMetadataCache(storeType string) error {
	if !slices.Contains(localCacheStores, storeType) {
		return nil
	}
	return fmt.Errorf("the file metadata cache of the storage-users service is kept in the memory of each process (store %q): "+
		"the server doesn't learn about the revisions this command deletes, so a list of versions that is already open keeps showing them, "+
		"and downloading or restoring one of them fails. "+
		"Share the cache by setting STORAGE_USERS_FILEMETADATA_CACHE_STORE to 'nats-js-kv' "+
		"(OC_CACHE_STORE would set the cache store of all services), or run the command anyway with --allow-local-cache", storeType)
}

// runRevisionsCleanup runs the revisions cleanup command and returns its exit code.
func runRevisionsCleanup(cmd *cobra.Command, cfg *config.Config, f *revisionsCleanupFlags) (int, error) {
	o, err := f.options(cfg, cmd.Flags().Changed)
	if err != nil {
		return 0, err
	}

	// stop gracefully on ctrl-c as well, also while waiting for NATS
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		// Make sure that a second ctrl-c ends the process right away, e.g. when a file
		// waits for the lock of another process: this context and the one of the root
		// command keep listening to the signals otherwise. That can leave the blob of a
		// deleted revision behind, which the help says.
		signal.Reset()
	}()

	// warnings, e.g. about revisions dated in the future or a lost connection to NATS;
	// errors of the cleanup are reported
	logger := zerolog.New(zerolog.ConsoleWriter{Out: cmd.ErrOrStderr(), TimeFormat: time.RFC3339, NoColor: true}).
		With().Timestamp().Logger().Level(zerolog.WarnLevel)
	ctx = logger.WithContext(ctx)

	// a dry run changes nothing on disk, so it may run as any user
	if !o.request.DryRun {
		warnAboutStorageOwner(cfg, &logger)
	}
	run, err := revisionsCleanupMetrics(ctx, o.metrics, o.request.DryRun)
	if err != nil {
		return 0, err
	}
	code, err := func() (int, error) {
		onDemand, err := revisionsCleanupDriver(ctx, cfg, o.request.DryRun, &logger)
		if err != nil {
			return 0, err
		}
		return cleanupRevisions(ctx, onDemand, o, cmd.OutOrStdout())
	}()
	if err := run.Finish(revisionsCleanupOutcome(code, err)); err != nil {
		logger.Warn().Err(err).Msg("could not write the metrics of the run")
	}
	return code, err
}

// revisionsCleanupMetricsPrefix is the prefix of the names of the metrics of the revision
// cleanup in reva, which the gauges about a run of the command share.
const revisionsCleanupMetricsPrefix = "reva_revision_cleanup"

// revisionsCleanupMetrics starts reporting a run of the command as configured in m: with
// remote write and to a file, both optional. The run writes the counters of the server, which
// the cleanup increments in this process too, and its own gauges. A dry run deletes nothing
// and writes no metrics, nor does a run without anything to write to.
func revisionsCleanupMetrics(ctx context.Context, m config.RevisionsCleanupMetrics, dryRun bool) (*batchjob.Run, error) {
	if dryRun {
		if m.RemoteWriteURL != "" || m.File != "" {
			zerolog.Ctx(ctx).Warn().Msg("a dry run writes no metrics")
		}
		return batchjob.Start(ctx, batchjob.Options{})
	}
	var client *remotewrite.Client
	if m.RemoteWriteURL != "" {
		password, err := secret(m.RemoteWritePassword, m.RemoteWritePasswordFile, "STORAGE_USERS_REVISIONS_CLEANUP_METRICS_REMOTE_WRITE_PASSWORD")
		if err != nil {
			return nil, err
		}
		token, err := secret(m.RemoteWriteBearerToken, m.RemoteWriteBearerTokenFile, "STORAGE_USERS_REVISIONS_CLEANUP_METRICS_REMOTE_WRITE_BEARER_TOKEN")
		if err != nil {
			return nil, err
		}
		instance := m.Instance
		if instance == "" {
			instance, err = os.Hostname()
			if err != nil {
				return nil, fmt.Errorf("could not determine the host name for the instance label of the metrics, set it with --metrics-instance: %w", err)
			}
		}
		if m.Job == "" {
			return nil, errors.New("the job label of the metrics is empty, set it with --metrics-job")
		}
		client, err = remotewrite.NewClient(remotewrite.Options{
			URL:                m.RemoteWriteURL,
			Labels:             map[string]string{"job": m.Job, "instance": instance},
			Username:           m.RemoteWriteUsername,
			Password:           password,
			BearerToken:        token,
			CAFile:             m.RemoteWriteCAFile,
			InsecureSkipVerify: m.RemoteWriteInsecure,
		})
		if err != nil {
			return nil, err
		}
	}
	return batchjob.Start(ctx, batchjob.Options{
		Prefix: revisionsCleanupMetricsPrefix,
		Collectors: []prometheus.Collector{
			revisioncleanup.RevisionsDeleted,
			revisioncleanup.BytesDeleted,
			revisioncleanup.PurgeFailures,
		},
		RemoteWrite: client,
		File:        m.File,
	})
}

// secret returns a secret given as a value or in a file, without a newline at the end of the
// file. setting is the name of the setting of the value, for the error if both are given.
func secret(value, file, setting string) (string, error) {
	switch {
	case file == "":
		return value, nil
	case value != "":
		return "", fmt.Errorf("both %s and %s_FILE (or its flag) are set, set only one", setting, setting)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("could not read the secret of %s_FILE: %w", setting, err)
	}
	return strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r"), nil
}

// revisionsCleanupOutcome returns the outcome of a run for the metrics, by the exit code and
// the error of the command.
func revisionsCleanupOutcome(code int, err error) batchjob.Outcome {
	switch {
	case err != nil, code == exitFailed:
		return batchjob.Failed
	case code == exitStopped:
		return batchjob.Stopped
	}
	return batchjob.Done
}

// cleanupRevisions runs the cleanup with the given options, prints its results to w and
// returns the exit code of the command.
func cleanupRevisions(ctx context.Context, onDemand revisioncleanup.OnDemand, o revisionsCleanupOptions, w io.Writer) (int, error) {
	interrupted := ctx
	if o.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, o.timeout)
		defer cancel()
	}

	out := newRevisionsCleanupOutput(w, o)
	err := onDemand.CleanupRevisionsUnchecked(ctx, o.request, out.report)
	// Tell the timeout and an interruption by the contexts, not by the error: the storage
	// can return context errors of its own, e.g. when NATS doesn't answer in time.
	switch {
	case err != nil && interrupted.Err() != nil:
		out.summary("interrupted")
		return exitFailed, nil
	case err != nil && ctx.Err() != nil:
		out.summary(fmt.Sprintf("stopped after the timeout of %s", o.timeout))
		if out.failed() {
			return exitFailed, nil
		}
		return exitStopped, nil
	case err != nil:
		out.summary("")
		return 0, err
	}
	out.summary("")
	if out.err != nil {
		return 0, fmt.Errorf("could not write the output: %w", out.err)
	}
	if out.failed() {
		return exitFailed, nil
	}
	return 0, nil
}

// revisionsCleanupDriverConfig returns the name and the configuration of the storage
// driver to create, without the parts of the storage-users service that would
// interfere with the running service.
//
// A dry run gets a file metadata cache of its own, in its memory, whatever is configured, see
// dryRunFileMetadataCache.
func revisionsCleanupDriverConfig(cfg *config.Config, dryRun bool) (string, map[string]any, error) {
	// The deprecated driver names "ocis" and "s3ng" are aliases of "decomposed" and
	// "decomposeds3" since https://github.com/opencloud-eu/opencloud/pull/3859: there
	// are no driver entries of their own anymore, and StorageProviderDrivers sets the
	// legacy metadata prefix on the entry of the driver they resolve to. Resolve the
	// alias like the other storage-users commands (uploads, blobstore) do. When the
	// aliases are removed, so is storage.EffectiveDriver, and this resolution with it.
	driver := opencloudstorage.EffectiveDriver(cfg.Driver)
	drivers := revaconfig.StorageProviderDrivers(cfg)
	if driver == "posix" {
		// neither scan nor watch the file system, that is the service's job: e.g. a second
		// inotifywait would stop the one of the service
		drivers["posix"] = revaconfig.Posix(cfg, false, false)
	}
	driverConfig, ok := drivers[driver].(map[string]any)
	if !ok {
		return "", nil, fmt.Errorf("unknown storage driver %q", cfg.Driver)
	}
	// Without async uploads, the driver doesn't join the postprocessing consumer group of the
	// service: the events delivered to this short-lived process would be lost.
	driverConfig["asyncfileuploads"] = false
	if dryRun {
		if err := dryRunFileMetadataCache(driverConfig); err != nil {
			return "", nil, err
		}
	}
	return driver, driverConfig, nil
}

// dryRunFileMetadataCache makes the driver keep its file metadata cache in the memory of the
// process. A dry run reads the metadata of every file it looks at: with a cache shared with the
// server, e.g. 'nats-js-kv', it would fill that cache with entries for all of them, for a run that
// changes nothing. It doesn't need the shared cache either, as it deletes nothing that the server
// would have to see, and a cache of its own starts empty, so that it reads the metadata from disk.
// That a command walking a whole space should not fill the shared cache is one of the open points
// of https://github.com/opencloud-eu/opencloud/issues/4064, which proposes 'nats-js-kv' as the
// default.
func dryRunFileMetadataCache(driverConfig map[string]any) error {
	cache, ok := driverConfig["filemetadatacache"].(map[string]any)
	if !ok {
		return errors.New("the storage driver has no file metadata cache configuration")
	}
	cache["cache_store"] = store.TypeMemory
	return nil
}

// revisionsCleanupDriver creates the storage driver, see revisionsCleanupDriverConfig.
func revisionsCleanupDriver(ctx context.Context, cfg *config.Config, dryRun bool, log *zerolog.Logger) (revisioncleanup.OnDemand, error) {
	driver, driverConfig, err := revisionsCleanupDriverConfig(cfg, dryRun)
	if err != nil {
		return nil, err
	}
	newFS, ok := registry.NewFuncs[driver]
	if !ok {
		return nil, fmt.Errorf("unknown storage driver %q", cfg.Driver)
	}
	var stream events.Stream
	if driver == "posix" {
		// posix refuses to start without an event stream
		stream, err = newEventStream(ctx, cfg, eventStreamTimeout, event.NewStream)
		if err != nil {
			return nil, fmt.Errorf("could not create the event stream for the posix driver: %w", err)
		}
	}

	// The driver can't be interrupted: e.g. the id cache of the 'posix' driver waits for
	// NATS for up to 15 minutes. It keeps trying in the background until the command exits.
	fs, err := interruptible(ctx, func() (storage.FS, error) { return newFS(driverConfig, stream, log) })
	switch {
	case err != nil && ctx.Err() != nil:
		return nil, fmt.Errorf("interrupted while initializing the storage driver %q: %w", cfg.Driver, err)
	case err != nil:
		return nil, fmt.Errorf("could not initialize the storage driver %q: %w", cfg.Driver, err)
	}
	onDemand, ok := fs.(revisioncleanup.OnDemand)
	if !ok {
		return nil, fmt.Errorf("the %q driver can't clean up revisions", cfg.Driver)
	}
	return onDemand, nil
}

// eventStreamTimeout is how long the command waits for NATS. The event stream retries
// for up to 15 minutes, which suits the service, but not a command: with the single
// binary, NATS only runs within the server, see
// https://github.com/opencloud-eu/opencloud/issues/3805
const eventStreamTimeout = 10 * time.Second

// newEventStream creates the event stream with newStream, but gives up after timeout, or
// when ctx is done (e.g. on ctrl-c), as newStream itself waits for NATS for up to 15
// minutes and can't be interrupted. newStream then keeps trying in the background until
// the command exits.
func newEventStream[S any](ctx context.Context, cfg *config.Config, timeout time.Duration, newStream func(*config.Config) (S, error)) (S, error) {
	connect, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stream, err := interruptible(connect, func() (S, error) { return newStream(cfg) })
	switch {
	case err != nil && ctx.Err() != nil:
		return stream, fmt.Errorf("interrupted while connecting to NATS at %s: %w", cfg.Events.Addr, ctx.Err())
	case err != nil && connect.Err() != nil:
		return stream, fmt.Errorf("could not connect to NATS at %s within %s: the command needs NATS, i.e. a running OpenCloud server or a separate NATS", cfg.Events.Addr, timeout)
	}
	return stream, err
}

// interruptible returns what f returns, or the error of ctx when ctx is done first. f
// then keeps running in the background until the command exits.
func interruptible[T any](ctx context.Context, f func() (T, error)) (T, error) {
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := f()
		done <- result{value, err}
	}()

	select {
	case r := <-done:
		return r.value, r.err
	case <-ctx.Done():
		var none T
		return none, ctx.Err()
	}
}

// userName returns the name of the user with the id uid, or uid if it has no name.
func userName(uid string) string {
	u, err := user.LookupId(uid)
	if err != nil {
		return uid
	}
	return u.Username
}

// warnAboutStorageOwner logs the warning of storageOwnerWarning for the storage of the driver
// that the command creates, if there is one.
func warnAboutStorageOwner(cfg *config.Config, log *zerolog.Logger) {
	_, driverConfig, err := revisionsCleanupDriverConfig(cfg, false)
	if err != nil {
		// revisionsCleanupDriver reports it
		return
	}
	root, _ := driverConfig["root"].(string)
	if warning := storageOwnerWarning(root, os.Geteuid()); warning != "" {
		log.Warn().Msg(warning)
	}
}

// storageOwnerWarning returns a warning when the storage at root doesn't belong to the
// user euid, as the files that the command creates belong to that user, with permissions
// only for that user: the lock files of the files it cleans up. The
// server may then not be able to lock these files anymore.
func storageOwnerWarning(root string, euid int) string {
	info, err := os.Stat(root)
	if err != nil {
		// the driver reports it
		return ""
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) == euid {
		return ""
	}
	owner := userName(strconv.FormatUint(uint64(st.Uid), 10))
	runAs := userName(strconv.Itoa(euid))
	return fmt.Sprintf("the storage %s belongs to the user %s, but the command runs as %s: the lock files it creates belong to %s, and OpenCloud may not be able to lock these files anymore; run the command as %s, e.g. with 'sudo -u %s'", root, owner, runAs, runAs, owner, owner)
}

// revisionsCleanupOutput prints the results of a revisions cleanup as they come in, and
// sums them up.
type revisionsCleanupOutput struct {
	w       io.Writer
	o       revisionsCleanupOptions
	enc     *json.Encoder
	spaces  map[string]struct{}
	files   int
	cleaned int // files with deleted revisions
	deleted int
	bytes   uint64
	skipped int
	errors  int   // files that failed, as a whole or for some of their revisions
	err     error // the first error writing the output
}

func newRevisionsCleanupOutput(w io.Writer, o revisionsCleanupOptions) *revisionsCleanupOutput {
	out := &revisionsCleanupOutput{w: w, o: o, spaces: map[string]struct{}{}}
	if o.json {
		out.enc = json.NewEncoder(w)
	}
	return out
}

// revisionJSON is a revision in the JSON output
type revisionJSON struct {
	Key      string    `json:"key"`
	Time     time.Time `json:"time"`
	Size     uint64    `json:"size"`
	Decision string    `json:"decision"`
	Reason   string    `json:"reason,omitempty"`
	Error    string    `json:"error,omitempty"`
}

// fileJSON is a file in the JSON output
type fileJSON struct {
	Type         string         `json:"type"`
	SpaceID      string         `json:"space_id"`
	NodeID       string         `json:"node_id"`
	Path         string         `json:"path,omitempty"`
	DryRun       bool           `json:"dry_run"`
	Skipped      string         `json:"skipped,omitempty"`
	Error        string         `json:"error,omitempty"`
	Strategy     string         `json:"strategy,omitempty"`
	Source       string         `json:"strategy_source,omitempty"`
	Revisions    int            `json:"revisions"`
	Deleted      int            `json:"deleted"`
	DeletedBytes uint64         `json:"deleted_bytes"`
	Failed       int            `json:"failed"`
	Details      []revisionJSON `json:"details,omitempty"`
}

// summaryJSON is the summary in the JSON output
type summaryJSON struct {
	Type         string `json:"type"`
	DryRun       bool   `json:"dry_run"`
	Spaces       int    `json:"spaces"`
	Files        int    `json:"files"`
	Cleaned      int    `json:"cleaned"`
	Deleted      int    `json:"deleted"`
	DeletedBytes uint64 `json:"deleted_bytes"`
	Skipped      int    `json:"skipped"`
	Failed       int    `json:"failed"`
	Stopped      string `json:"stopped,omitempty"`
}

// report prints the Result of a file, it is called one result at a time.
func (out *revisionsCleanupOutput) report(r revisioncleanup.Result) {
	deleted, bytes := r.DeletedCount()
	failedRevisions := 0
	for _, rev := range r.Revisions {
		if rev.Err != nil {
			failedRevisions++
		}
	}
	failed := r.Err != nil || failedRevisions > 0
	// a file in a space whose strategy is "disabled", e.g. as that is the strategy of its type,
	// is skipped on purpose: like a file with nothing to delete, it needs no attention
	skipped := r.Skipped != "" && r.Strategy != revisionsCleanupDisabled

	out.spaces[r.SpaceID] = struct{}{}
	out.files++
	out.deleted += deleted
	out.bytes += bytes
	switch {
	case failed:
		out.errors++
	case skipped:
		out.skipped++
	}
	if deleted > 0 {
		out.cleaned++
	}

	// without --verbose, only what needs attention or changed something
	if !out.o.verbose && deleted == 0 && !failed && !skipped {
		return
	}
	if out.enc != nil {
		out.printJSON(r, deleted, bytes, failedRevisions)
		return
	}
	out.printText(r, deleted, bytes, failedRevisions)
}

func (out *revisionsCleanupOutput) printJSON(r revisioncleanup.Result, deleted int, bytes uint64, failedRevisions int) {
	f := fileJSON{
		Type:         "file",
		SpaceID:      r.SpaceID,
		NodeID:       r.NodeID,
		Path:         r.Path,
		DryRun:       r.DryRun,
		Skipped:      r.Skipped,
		Strategy:     r.Strategy,
		Source:       string(r.StrategySource),
		Revisions:    len(r.Revisions),
		Deleted:      deleted,
		DeletedBytes: bytes,
		Failed:       failedRevisions,
	}
	if r.Err != nil {
		f.Error = r.Err.Error()
	}
	if out.o.verbose {
		for _, rev := range r.Revisions {
			d := revisionJSON{Key: rev.Key, Time: rev.Time, Size: rev.Size, Decision: string(rev.Decision), Reason: rev.Reason}
			if rev.Err != nil {
				d.Error = rev.Err.Error()
			}
			f.Details = append(f.Details, d)
		}
	}
	out.write(out.enc.Encode(f))
}

func (out *revisionsCleanupOutput) printText(r revisioncleanup.Result, deleted int, bytes uint64, failedRevisions int) {
	file := r.Path
	if file == "" || out.o.verbose {
		file = strings.TrimSpace(file + " (node " + r.NodeID + ")")
	}
	line := fmt.Sprintf("%s %s: ", r.SpaceID, file)
	switch {
	case r.Err != nil:
		line += "failed: " + r.Err.Error()
	case r.Skipped != "":
		line += "skipped: " + r.Skipped
	default:
		verb := "deleted"
		if r.DryRun {
			verb = "would delete"
		}
		line += fmt.Sprintf("%s %d of %s (%s)", verb, deleted, plural(len(r.Revisions), "revision"), formatBytes(bytes))
		if failedRevisions > 0 {
			line += fmt.Sprintf(", %d could not be deleted", failedRevisions)
		}
	}
	if out.o.verbose && r.Strategy != "" {
		line += fmt.Sprintf(", strategy %q (%s)", r.Strategy, strategySourceText(r.StrategySource))
	}
	_, err := fmt.Fprintln(out.w, line)
	out.write(err)

	if !out.o.verbose {
		for _, rev := range r.Revisions {
			if rev.Err != nil {
				fmt.Fprintf(out.w, "  %s: %s\n", rev.Key, rev.Err)
			}
		}
		return
	}
	for _, rev := range r.Revisions {
		// in the local time zone of the command, like the times in the reasons, which should
		// be the server's (see the help)
		fmt.Fprintf(out.w, "  %-9s %s %9s  %s\n", rev.Decision, rev.Time.Local().Format(time.RFC3339), formatBytes(rev.Size), rev.Reason)
		if rev.Err != nil {
			fmt.Fprintf(out.w, "  %-9s could not be deleted: %s\n", "", rev.Err)
		}
	}
}

// revisionsCleanupDisabled is the strategy of a Result for a file whose strategy keeps all
// revisions, see revisioncleanup.New
const revisionsCleanupDisabled = "disabled"

// strategySourceText says where the strategy of a file came from, for the text output.
func strategySourceText(source revisioncleanup.StrategySource) string {
	switch source {
	case revisioncleanup.SourceForced:
		return "--strategy"
	case revisioncleanup.SourceSpaceType:
		return "of the space type"
	case revisioncleanup.SourceDefault:
		return "the default"
	}
	return string(source)
}

// summary prints the totals, stopped tells why the cleanup stopped early, if it did.
func (out *revisionsCleanupOutput) summary(stopped string) {
	if out.enc != nil {
		out.write(out.enc.Encode(summaryJSON{
			Type:         "summary",
			DryRun:       out.o.request.DryRun,
			Spaces:       len(out.spaces),
			Files:        out.files,
			Cleaned:      out.cleaned,
			Deleted:      out.deleted,
			DeletedBytes: out.bytes,
			Skipped:      out.skipped,
			Failed:       out.errors,
			Stopped:      stopped,
		}))
		return
	}
	verb := "deleted"
	if out.o.request.DryRun {
		verb = "would delete"
	}
	fmt.Fprintf(out.w, "%s in %s: %s %s (%s) of %s, %d skipped, %d failed\n",
		plural(out.files, "file"), plural(len(out.spaces), "space"), verb, plural(out.deleted, "revision"),
		formatBytes(out.bytes), plural(out.cleaned, "file"), out.skipped, out.errors)
	if stopped != "" {
		fmt.Fprintf(out.w, "The cleanup was %s, before all files were cleaned up.\n", stopped)
	}
}

// write records the first error writing the output.
func (out *revisionsCleanupOutput) write(err error) {
	if out.err == nil {
		out.err = err
	}
}

// failed tells whether the cleanup of any file failed.
func (out *revisionsCleanupOutput) failed() bool {
	return out.errors > 0
}

// plural returns the count with the noun, e.g. "1 file" or "2 files".
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// formatBytes formats a size in bytes with a binary unit, e.g. 1.5 MiB.
func formatBytes(b uint64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := uint64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}
