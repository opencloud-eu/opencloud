// Package batchjob reports the metrics of a run of a batch job, such as a command run by cron,
// which ends when its work is done and so can't be scraped by Prometheus.
//
// A Run writes the metrics of its collectors, typically the same counters the server exports,
// so that a dashboard can add up both, with remote write (see package remotewrite) every few
// seconds while it runs and once more at its end, and to a file for the textfile collector of
// the node exporter at its end. At its end, it adds gauges about the run itself, named after
// the prefix of the options:
//
//	<prefix>_last_run_timestamp_seconds     when the last run ended
//	<prefix>_last_success_timestamp_seconds when the last run ended that didn't fail
//	<prefix>_last_run_duration_seconds      how long the last run took
//	<prefix>_last_run_outcome{outcome}      1 for the outcome of the last run (done, failed or
//	                                        stopped), 0 for the others
//
// With remote write, it also adds a gauge for each counter, with what the run counted, e.g.
// <prefix>_last_run_deleted{space_type} for the counter <prefix>_deleted_total{space_type}.
// Written once per run, these add up exactly with sum_over_time(), e.g.
// sum_over_time(<prefix>_last_run_deleted[1d]). increase() only estimates what a counter
// counted: it extrapolates past the last sample of a series, so it counts a run with few
// samples, e.g. a run of a few seconds, up to half as much again.
//
// The counters of each run start at zero. With remote write, a counter gets a sample of 0
// before its first value, at the time of the write before, so that increase() counts all of
// the run; the next run starts at zero again, which Prometheus takes as a counter reset. The file keeps
// the counters adding up over the runs instead: each run adds its counts to the ones in the
// file, so that the node exporter sees counters that only grow. The file has no gauges of
// what the run counted: the node exporter reads the file again on every scrape, so that
// sum_over_time() would count a run once per scrape.
//
// The values written with remote write once at the end of a run are only found by a plain
// query for the 5 minutes that Prometheus looks back by default: query them with a range,
// e.g. last_over_time(<prefix>_last_success_timestamp_seconds[3d]).
package batchjob

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	"github.com/rs/zerolog"
	"google.golang.org/protobuf/proto"

	"github.com/opencloud-eu/opencloud/pkg/metrics/remotewrite"
)

// Outcome is how a run ended.
type Outcome string

const (
	// Done is a run that did all its work.
	Done Outcome = "done"
	// Failed is a run that failed, completely or in parts.
	Failed Outcome = "failed"
	// Stopped is a run that was stopped before it did all its work, e.g. by a timeout, without
	// failing. It counts as a success for <prefix>_last_success_timestamp_seconds.
	Stopped Outcome = "stopped"
)

// outcomes are all outcomes, for the series of the outcome gauge
var outcomes = []Outcome{Done, Failed, Stopped}

// the names of the gauges about the run, after the prefix of the options
const (
	suffixLastRun     = "_last_run_timestamp_seconds"
	suffixLastSuccess = "_last_success_timestamp_seconds"
	suffixDuration    = "_last_run_duration_seconds"
	suffixOutcome     = "_last_run_outcome"
	labelOutcome      = "outcome"
	// the gauge of what a run counted in a counter is named <prefix>_last_run_<name of the
	// counter without the prefix and _total>
	infixRunTotal = "_last_run_"
)

const (
	// defaultInterval is the time between two writes with remote write while a run lasts.
	defaultInterval = 15 * time.Second
	// the time the writes at the end of a run may take, also when the run was cancelled
	finishTimeout = 30 * time.Second
	// the permissions of the metrics file: readable by all, as the node exporter usually runs
	// as another user
	fileMode = 0o644
)

// Options are the settings of a Run.
type Options struct {
	// Prefix starts the names of the gauges about the run, e.g. "reva_revision_cleanup". It is
	// required if there is anything to write to.
	Prefix string
	// Collectors are the metrics to write, e.g. the counters of the work done. The names of
	// the counters must start with the prefix and an underscore, for the gauges of what the
	// run counted (see the package documentation).
	Collectors []prometheus.Collector
	// RemoteWrite writes the metrics while the run lasts and at its end, nil for none.
	RemoteWrite *remotewrite.Client
	// File is the file to write the metrics to at the end of the run, "" for none. It is
	// replaced as a whole, by renaming a new file in the same directory.
	File string
	// Interval is the time between two writes with remote write, 15 seconds if 0.
	Interval time.Duration
}

// Run reports the metrics of one run of a batch job. A Run without anything to write to does
// nothing.
type Run struct {
	o        Options
	registry *prometheus.Registry
	start    time.Time
	// the context of Start without its cancellation, for the writes at the end
	ctx context.Context
	log *zerolog.Logger

	// closed to stop the writes while the run lasts, and closed by them when they stopped
	stop, stopped chan struct{}
	// cancels a write while the run lasts that is still going on when the run finishes
	cancelWrites context.CancelFunc
	finish       sync.Once

	// serializes the writes with remote write
	mu sync.Mutex
	// the counter series written with remote write so far, see zeroSamples
	seen map[string]bool
	// when the metrics were last gathered for remote write, see zeroSamples
	lastGathered time.Time
}

// Start starts reporting a run. Errors in writing while the run lasts are logged as warnings,
// with the logger of ctx.
func Start(ctx context.Context, o Options) (*Run, error) {
	writes := o.RemoteWrite != nil || o.File != ""
	if writes && !model.LegacyValidation.IsValidMetricName(o.Prefix+suffixLastSuccess) {
		return nil, fmt.Errorf("batch job metrics: invalid prefix %q", o.Prefix)
	}
	start := time.Now()
	r := &Run{
		o:            o,
		registry:     prometheus.NewRegistry(),
		start:        start,
		ctx:          context.WithoutCancel(ctx),
		log:          zerolog.Ctx(ctx),
		seen:         map[string]bool{},
		lastGathered: start,
	}
	if r.o.Interval <= 0 {
		r.o.Interval = defaultInterval
	}
	for _, c := range o.Collectors {
		if err := r.registry.Register(c); err != nil {
			return nil, fmt.Errorf("batch job metrics: %w", err)
		}
	}
	if o.RemoteWrite != nil {
		r.stop, r.stopped = make(chan struct{}), make(chan struct{})
		var writes context.Context
		writes, r.cancelWrites = context.WithCancel(ctx)
		go r.writeWhileRunning(writes)
	}
	return r, nil
}

// Finish ends the run with its outcome and writes the metrics a last time, with the gauges
// about the run. It cancels a write while the run lasts that is still going on, as it writes
// all of the metrics again. Its writes may take up to 30 seconds, also when the context of
// Start is cancelled. A failed write doesn't keep the other one from being done: their errors are
// returned together. Only the first call does anything.
func (r *Run) Finish(outcome Outcome) error {
	var err error
	r.finish.Do(func() { err = r.doFinish(outcome) })
	return err
}

func (r *Run) doFinish(outcome Outcome) error {
	if r.stop != nil {
		close(r.stop)
		r.cancelWrites()
		<-r.stopped
	}
	if r.o.RemoteWrite == nil && r.o.File == "" {
		return nil
	}
	end := time.Now()
	gauges := r.runGauges(outcome, end)

	var errs []error
	if r.o.RemoteWrite != nil {
		ctx, cancel := context.WithTimeout(r.ctx, finishTimeout)
		defer cancel()
		errs = append(errs, r.writeRemote(ctx, gauges, true))
	}
	if r.o.File != "" {
		errs = append(errs, r.writeFile(gauges, outcome))
	}
	return errors.Join(errs...)
}

// writeWhileRunning writes the metrics with remote write every interval until stopped.
func (r *Run) writeWhileRunning(ctx context.Context) {
	defer close(r.stopped)
	ticker := time.NewTicker(r.o.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-r.stop:
			return
		case <-ticker.C:
			// select picks any ready case: don't start another write when stopped
			select {
			case <-r.stop:
				return
			default:
			}
			// a write cancelled by Finish is no failure, as Finish writes the metrics again
			if err := r.writeRemote(ctx, nil, false); err != nil && ctx.Err() == nil {
				r.log.Warn().Err(err).Msg("could not write the metrics of the run")
			}
		}
	}
}

// runGauges returns the gauges about the run.
func (r *Run) runGauges(outcome Outcome, end time.Time) prometheus.Gatherer {
	reg := prometheus.NewRegistry()
	gauge := func(suffix, help string, value float64) {
		g := prometheus.NewGauge(prometheus.GaugeOpts{Name: r.o.Prefix + suffix, Help: help})
		g.Set(value)
		reg.MustRegister(g)
	}
	endSeconds := float64(end.UnixNano()) / float64(time.Second)
	gauge(suffixLastRun, "Time the last run ended, in seconds since the epoch", endSeconds)
	if outcome != Failed {
		gauge(suffixLastSuccess, "Time the last run ended that didn't fail, in seconds since the epoch", endSeconds)
	}
	gauge(suffixDuration, "Duration of the last run in seconds", end.Sub(r.start).Seconds())
	o := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: r.o.Prefix + suffixOutcome,
		Help: "Outcome of the last run: 1 for the one it had (done, failed or stopped), 0 for the others",
	}, []string{labelOutcome})
	for _, each := range outcomes {
		if each == outcome {
			o.WithLabelValues(string(each)).Set(1)
		} else {
			o.WithLabelValues(string(each)).Set(0)
		}
	}
	reg.MustRegister(o)
	return reg
}

// writeRemote writes the metrics of the collectors with remote write. The last write of a
// run adds the gauges and those of what the run counted.
//
// The samples of 0 of new counter series go first, in a request of their own: Prometheus
// rejects a sample older than the newest one of its series ("out of order"), and with it the
// whole request. If a request is stored but its response gets lost, e.g. by a timeout, a
// request repeated with the zeros and the values would be rejected for good, as its zeros
// are older than the values already stored, and the next write would put a zero after them,
// which increase() takes as a reset and counts the run twice. A request of only the zeros,
// though, can be repeated: its zeros are the newest samples of their series, which
// Prometheus accepts again as duplicates. The values follow once the zeros are stored, and
// can be repeated the same way.
func (r *Run) writeRemote(ctx context.Context, gauges prometheus.Gatherer, last bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	families, err := r.registry.Gather()
	if err != nil {
		return fmt.Errorf("could not gather the metrics: %w", err)
	}
	zeros, newSeries := r.zeroSamples(families, now)
	r.lastGathered = now

	var errs []error
	if len(zeros) > 0 {
		err := r.o.RemoteWrite.Write(ctx, gatherer(zeros))
		switch {
		case err == nil:
			for _, key := range newSeries {
				r.seen[key] = true
			}
		case !last:
			// the next write writes the zeros again, at a later time
			return fmt.Errorf("could not write the samples of 0 of new series: %w", err)
		default:
			// the last chance for the values: without a zero before it, increase() misses the
			// first value of a series, but the gauge of what the run counted has it
			errs = append(errs, fmt.Errorf("could not write the samples of 0 of new series: %w", err))
		}
	}

	all := prometheus.Gatherers{gatherer(families)}
	if last {
		totals, err := r.runTotals(families)
		errs = append(errs, err)
		all = append(all, gatherer(totals), gauges)
	}
	errs = append(errs, r.o.RemoteWrite.Write(ctx, all))
	return errors.Join(errs...)
}

// gatherer returns a Gatherer of families.
func gatherer(families []*dto.MetricFamily) prometheus.Gatherer {
	return prometheus.GathererFunc(func() ([]*dto.MetricFamily, error) { return families, nil })
}

// runTotals returns a gauge for each counter family with what the run counted, see
// infixRunTotal. A counter whose gauge can't be named has no gauge, and an error.
func (r *Run) runTotals(families []*dto.MetricFamily) ([]*dto.MetricFamily, error) {
	reserved := map[string]bool{
		r.o.Prefix + suffixLastRun:  true,
		r.o.Prefix + suffixDuration: true,
		r.o.Prefix + suffixOutcome:  true,
	}
	var totals []*dto.MetricFamily
	var errs []error
	for _, f := range families {
		if f.GetType() != dto.MetricType_COUNTER {
			continue
		}
		rest, ok := strings.CutPrefix(f.GetName(), r.o.Prefix+"_")
		name := r.o.Prefix + infixRunTotal + strings.TrimSuffix(rest, "_total")
		switch {
		case !ok:
			errs = append(errs, fmt.Errorf("no gauge of what the run counted in %s: it doesn't start with the prefix %s_", f.GetName(), r.o.Prefix))
			continue
		case reserved[name]:
			errs = append(errs, fmt.Errorf("no gauge of what the run counted in %s: %s is a gauge about the run", f.GetName(), name))
			continue
		}
		metrics := make([]*dto.Metric, 0, len(f.GetMetric()))
		for _, m := range f.GetMetric() {
			metrics = append(metrics, &dto.Metric{Label: m.GetLabel(), Gauge: &dto.Gauge{Value: new(m.GetCounter().GetValue())}})
		}
		totals = append(totals, &dto.MetricFamily{
			Name:   new(name),
			Help:   new("What the last run counted in " + f.GetName() + ": " + f.GetHelp()),
			Type:   dto.MetricType_GAUGE.Enum(),
			Metric: metrics,
		})
	}
	return totals, errors.Join(errs...)
}

// zeroSamples returns a sample of 0 for each counter series not written before, and the keys
// of those series. Without it, increase() would not count the first value of a series that
// appears in the middle of a run, as with every counter vec.
//
// The sample has the time the metrics were last gathered (the start of the run for the first
// write), before which a new series can't have counted anything, and at least 1 ms before now,
// the time of its first value. Not the start of the run: Prometheus rejects samples older than
// about an hour before its newest ones, and with them the whole request.
func (r *Run) zeroSamples(families []*dto.MetricFamily, now time.Time) ([]*dto.MetricFamily, []string) {
	var zeros []*dto.MetricFamily
	var keys []string
	zeroMs := min(r.lastGathered.UnixMilli(), now.UnixMilli()-1)
	for _, f := range families {
		if f.GetType() != dto.MetricType_COUNTER {
			continue
		}
		var metrics []*dto.Metric
		for _, m := range f.GetMetric() {
			key := seriesKey(f.GetName(), m.GetLabel())
			if r.seen[key] {
				continue
			}
			keys = append(keys, key)
			metrics = append(metrics, &dto.Metric{
				Label:       m.GetLabel(),
				Counter:     &dto.Counter{Value: proto.Float64(0)},
				TimestampMs: new(zeroMs),
			})
		}
		if len(metrics) > 0 {
			zeros = append(zeros, &dto.MetricFamily{Name: f.Name, Help: f.Help, Type: f.Type, Metric: metrics})
		}
	}
	return zeros, keys
}

// seriesKey identifies a series by its name and labels.
func seriesKey(name string, labels []*dto.LabelPair) string {
	pairs := make([]string, 0, len(labels))
	for _, l := range labels {
		pairs = append(pairs, l.GetName()+"="+l.GetValue())
	}
	sort.Strings(pairs)
	return name + "{" + strings.Join(pairs, ",") + "}"
}

// writeFile writes the metrics of the collectors and the gauges to the file. The counters add
// up with those already in the file, and the time of the last success is kept from it if this
// run failed. A file that can't be read is replaced, and the error returned.
func (r *Run) writeFile(gauges prometheus.Gatherer, outcome Outcome) error {
	var errs []error
	old, err := readFile(r.o.File)
	if err != nil {
		// not what was read before the error, which may lack values, e.g. of a counter
		old = nil
		errs = append(errs, fmt.Errorf("could not read the previous metrics from %s, replacing them: %w", r.o.File, err))
	}
	current, err := prometheus.Gatherers{r.registry, gauges}.Gather()
	if err != nil {
		return errors.Join(append(errs, fmt.Errorf("could not gather the metrics: %w", err))...)
	}

	families := map[string]*dto.MetricFamily{}
	for _, f := range current {
		if prev := old[f.GetName()]; prev != nil && f.GetType() == dto.MetricType_COUNTER && prev.GetType() == dto.MetricType_COUNTER {
			f = addCounters(f, prev)
		}
		families[f.GetName()] = f
	}
	for name, f := range old {
		if _, ok := families[name]; ok {
			continue
		}
		// counters not counted by this run, e.g. of failures in an earlier run, and the last
		// success of an earlier run if this one failed
		if f.GetType() == dto.MetricType_COUNTER || (name == r.o.Prefix+suffixLastSuccess && outcome == Failed) {
			families[name] = f
		}
	}

	names := make([]string, 0, len(families))
	for name := range families {
		names = append(names, name)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	for _, name := range names {
		if _, err := expfmt.MetricFamilyToText(&buf, families[name]); err != nil {
			return errors.Join(append(errs, fmt.Errorf("could not encode the metrics: %w", err))...)
		}
	}
	if err := replaceFile(r.o.File, buf.Bytes()); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// addCounters returns the counter family f with the values of the same series in prev added,
// and the series of prev that f doesn't have.
func addCounters(f, prev *dto.MetricFamily) *dto.MetricFamily {
	prevValues := map[string]*dto.Metric{}
	for _, m := range prev.GetMetric() {
		prevValues[seriesKey(prev.GetName(), m.GetLabel())] = m
	}
	sum := &dto.MetricFamily{Name: f.Name, Help: f.Help, Type: f.Type}
	for _, m := range f.GetMetric() {
		key := seriesKey(f.GetName(), m.GetLabel())
		value := m.GetCounter().GetValue()
		if p := prevValues[key]; p != nil {
			value += p.GetCounter().GetValue()
			delete(prevValues, key)
		}
		sum.Metric = append(sum.Metric, &dto.Metric{Label: m.GetLabel(), Counter: &dto.Counter{Value: new(value)}})
	}
	for _, m := range prev.GetMetric() {
		if _, left := prevValues[seriesKey(prev.GetName(), m.GetLabel())]; left {
			sum.Metric = append(sum.Metric, m)
		}
	}
	return sum
}

// readFile reads the metrics of a file in the text format, none if it doesn't exist.
func readFile(path string) (map[string]*dto.MetricFamily, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]*dto.MetricFamily{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	parser := expfmt.NewTextParser(model.LegacyValidation)
	return parser.TextToMetricFamilies(f)
}

// replaceFile replaces the file at path with one of the given content, by renaming a new file
// in the same directory, so that the node exporter never reads a partial file. The file is
// readable by all, as the node exporter usually runs as another user.
func replaceFile(path string, content []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("could not write the metrics file: %w", err)
	}
	defer os.Remove(tmp.Name()) // fails after the rename, which is fine
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return fmt.Errorf("could not write the metrics file: %w", err)
	}
	if err := tmp.Chmod(fileMode); err != nil {
		tmp.Close()
		return fmt.Errorf("could not write the metrics file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("could not write the metrics file: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("could not write the metrics file: %w", err)
	}
	return nil
}
