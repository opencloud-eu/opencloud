package batchjob_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/pkg/metrics/batchjob"
	"github.com/opencloud-eu/opencloud/pkg/metrics/remotewrite"
	"github.com/opencloud-eu/opencloud/pkg/metrics/remotewrite/remotewritetest"
)

const prefix = "test_cleanup"

// newCounter returns a counter vec as a batch job would count its work with.
func newCounter() *prometheus.CounterVec {
	return prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_cleanup_deleted_total", Help: "deleted things"}, []string{"space_type"})
}

func newClient(t *testing.T, receiver *remotewritetest.Receiver) *remotewrite.Client {
	t.Helper()
	c, err := remotewrite.NewClient(remotewrite.Options{URL: receiver.URL, Labels: map[string]string{"job": "test-job", "instance": "host1"}})
	require.NoError(t, err)
	return c
}

// samplesOf returns the samples of the series with the given name and label value.
func samplesOf(samples []remotewritetest.Sample, name, label, value string) []remotewritetest.Sample {
	var found []remotewritetest.Sample
	for _, s := range samples {
		if s.Name() == name && s.Labels[label] == value {
			found = append(found, s)
		}
	}
	return found
}

func TestRemoteWrite(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	counter := newCounter()
	before := time.Now().UnixMilli()
	run, err := batchjob.Start(context.Background(), batchjob.Options{
		Prefix:      prefix,
		Collectors:  []prometheus.Collector{counter},
		RemoteWrite: newClient(t, receiver),
		Interval:    10 * time.Millisecond,
	})
	require.NoError(t, err)

	// a series that appears in the middle of the run
	counter.WithLabelValues("personal").Add(3)
	require.Eventually(t, func() bool {
		return len(samplesOf(receiver.Samples(), "test_cleanup_deleted_total", "space_type", "personal")) >= 2
	}, 5*time.Second, 10*time.Millisecond)
	counter.WithLabelValues("personal").Add(2)
	require.NoError(t, run.Finish(batchjob.Done))
	after := time.Now().UnixMilli()

	samples := receiver.Samples()
	personal := samplesOf(samples, "test_cleanup_deleted_total", "space_type", "personal")
	// the sample of 0 at the start comes first, and only once
	require.Equal(t, 0.0, personal[0].Value)
	require.GreaterOrEqual(t, personal[0].TimestampMs, before)
	// then the values while the run lasts (3, or 5 after the second Add), in order, and 5 at
	// the end
	require.Equal(t, 3.0, personal[1].Value)
	for i, s := range personal[1:] {
		require.Contains(t, []float64{3, 5}, s.Value)
		require.GreaterOrEqual(t, s.Value, personal[i].Value)
		require.GreaterOrEqual(t, s.TimestampMs, personal[i].TimestampMs)
	}
	last := personal[len(personal)-1]
	require.Equal(t, 5.0, last.Value)
	require.Equal(t, "test-job", last.Labels["job"])
	require.Equal(t, "host1", last.Labels["instance"])

	lastRun := samplesOf(samples, prefix+"_last_run_timestamp_seconds", "job", "test-job")
	require.Len(t, lastRun, 1)
	require.InDelta(t, float64(after)/1000, lastRun[0].Value, 1)
	require.Len(t, samplesOf(samples, prefix+"_last_success_timestamp_seconds", "job", "test-job"), 1)
	duration := samplesOf(samples, prefix+"_last_run_duration_seconds", "job", "test-job")
	require.Len(t, duration, 1)
	require.Greater(t, duration[0].Value, 0.0)
	for outcome, want := range map[string]float64{"done": 1, "failed": 0, "stopped": 0} {
		got := samplesOf(samples, prefix+"_last_run_outcome", "outcome", outcome)
		require.Len(t, got, 1, outcome)
		require.Equal(t, want, got[0].Value, outcome)
	}
}

func TestRemoteWriteFailedRun(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	run, err := batchjob.Start(context.Background(), batchjob.Options{Prefix: prefix, RemoteWrite: newClient(t, receiver)})
	require.NoError(t, err)
	require.NoError(t, run.Finish(batchjob.Failed))

	samples := receiver.Samples()
	require.Len(t, samplesOf(samples, prefix+"_last_run_timestamp_seconds", "job", "test-job"), 1)
	require.Empty(t, samplesOf(samples, prefix+"_last_success_timestamp_seconds", "job", "test-job"))
	require.Equal(t, 1.0, samplesOf(samples, prefix+"_last_run_outcome", "outcome", "failed")[0].Value)
}

func TestRemoteWriteStoppedRunIsASuccess(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	run, err := batchjob.Start(context.Background(), batchjob.Options{Prefix: prefix, RemoteWrite: newClient(t, receiver)})
	require.NoError(t, err)
	require.NoError(t, run.Finish(batchjob.Stopped))
	require.Len(t, samplesOf(receiver.Samples(), prefix+"_last_success_timestamp_seconds", "job", "test-job"), 1)
}

func TestFinishAfterCancel(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	ctx, cancel := context.WithCancel(context.Background())
	run, err := batchjob.Start(ctx, batchjob.Options{Prefix: prefix, RemoteWrite: newClient(t, receiver)})
	require.NoError(t, err)
	// e.g. by a timeout of the run or ctrl-c
	cancel()
	require.NoError(t, run.Finish(batchjob.Stopped))
	require.NotEmpty(t, receiver.Samples())

	// only the first call does anything
	require.NoError(t, run.Finish(batchjob.Done))
	require.Len(t, receiver.Requests(), 1)
}

func TestFinishReturnsWriteErrors(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	receiver.FailNext(400)
	file := filepath.Join(t.TempDir(), "metrics.prom")
	run, err := batchjob.Start(context.Background(), batchjob.Options{Prefix: prefix, RemoteWrite: newClient(t, receiver), File: file})
	require.NoError(t, err)
	require.ErrorContains(t, run.Finish(batchjob.Done), "400 Bad Request")
	// the file is written all the same
	require.FileExists(t, file)
}

// readFile parses a metrics file.
func readFile(t *testing.T, path string) map[string]float64 {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	parser := expfmt.NewTextParser(model.LegacyValidation)
	families, err := parser.TextToMetricFamilies(f)
	require.NoError(t, err)
	values := map[string]float64{}
	for name, family := range families {
		for _, m := range family.GetMetric() {
			key := name
			for _, l := range m.GetLabel() {
				key += "{" + l.GetName() + "=" + l.GetValue() + "}"
			}
			switch {
			case m.Counter != nil:
				values[key] = m.GetCounter().GetValue()
			case m.Gauge != nil:
				values[key] = m.GetGauge().GetValue()
			}
		}
	}
	return values
}

func TestFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "metrics.prom")

	// first run: done
	counter := newCounter()
	run, err := batchjob.Start(context.Background(), batchjob.Options{Prefix: prefix, Collectors: []prometheus.Collector{counter}, File: file})
	require.NoError(t, err)
	counter.WithLabelValues("personal").Add(3)
	counter.WithLabelValues("project").Add(4)
	require.NoError(t, run.Finish(batchjob.Done))

	first := readFile(t, file)
	require.Equal(t, 3.0, first["test_cleanup_deleted_total{space_type=personal}"])
	require.Equal(t, 4.0, first["test_cleanup_deleted_total{space_type=project}"])
	require.Equal(t, 1.0, first[prefix+"_last_run_outcome{outcome=done}"])
	success := first[prefix+"_last_success_timestamp_seconds"]
	require.InDelta(t, float64(time.Now().Unix()), success, 5)
	require.Equal(t, success, first[prefix+"_last_run_timestamp_seconds"])
	info, err := os.Stat(file)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o644), info.Mode().Perm())

	// second run: failed, in a new process, with counters starting at zero
	time.Sleep(10 * time.Millisecond)
	counter = newCounter()
	run, err = batchjob.Start(context.Background(), batchjob.Options{Prefix: prefix, Collectors: []prometheus.Collector{counter}, File: file})
	require.NoError(t, err)
	counter.WithLabelValues("personal").Add(2)
	counter.WithLabelValues("other").Add(1)
	require.NoError(t, run.Finish(batchjob.Failed))

	second := readFile(t, file)
	// the counters add up over the runs, also those not counted by this run
	require.Equal(t, 5.0, second["test_cleanup_deleted_total{space_type=personal}"])
	require.Equal(t, 4.0, second["test_cleanup_deleted_total{space_type=project}"])
	require.Equal(t, 1.0, second["test_cleanup_deleted_total{space_type=other}"])
	// the last success is still the one of the first run
	require.Equal(t, success, second[prefix+"_last_success_timestamp_seconds"])
	require.Greater(t, second[prefix+"_last_run_timestamp_seconds"], success)
	require.Equal(t, 1.0, second[prefix+"_last_run_outcome{outcome=failed}"])
	require.Equal(t, 0.0, second[prefix+"_last_run_outcome{outcome=done}"])

	// no temporary files are left behind
	entries, err := os.ReadDir(filepath.Dir(file))
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

func TestFileReplacesAnUnreadableOne(t *testing.T) {
	file := filepath.Join(t.TempDir(), "metrics.prom")
	require.NoError(t, os.WriteFile(file, []byte("this is not { the text format\n"), 0o644))
	run, err := batchjob.Start(context.Background(), batchjob.Options{Prefix: prefix, File: file})
	require.NoError(t, err)
	require.ErrorContains(t, run.Finish(batchjob.Done), "could not read the previous metrics")
	require.Equal(t, 1.0, readFile(t, file)[prefix+"_last_run_outcome{outcome=done}"])
}

func TestNothingToWriteTo(t *testing.T) {
	// the prefix is only needed with something to write to
	run, err := batchjob.Start(context.Background(), batchjob.Options{Collectors: []prometheus.Collector{newCounter()}})
	require.NoError(t, err)
	require.NoError(t, run.Finish(batchjob.Done))
}

func TestStartRejects(t *testing.T) {
	file := filepath.Join(t.TempDir(), "metrics.prom")
	_, err := batchjob.Start(context.Background(), batchjob.Options{Prefix: "not a prefix", File: file})
	require.ErrorContains(t, err, "invalid prefix")

	counter := newCounter()
	_, err = batchjob.Start(context.Background(), batchjob.Options{Prefix: prefix, File: file, Collectors: []prometheus.Collector{counter, counter}})
	require.Error(t, err)
	require.NoFileExists(t, file)
	require.False(t, strings.HasPrefix(err.Error(), "invalid prefix"))
}
