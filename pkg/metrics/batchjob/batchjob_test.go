package batchjob_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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

func TestRemoteWriteZeroOfALaterSeries(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	counter := newCounter()
	run, err := batchjob.Start(context.Background(), batchjob.Options{
		Prefix:      prefix,
		Collectors:  []prometheus.Collector{counter},
		RemoteWrite: newClient(t, receiver),
		Interval:    10 * time.Millisecond,
	})
	require.NoError(t, err)
	counter.WithLabelValues("personal").Add(1)
	require.Eventually(t, func() bool { return len(receiver.Requests()) >= 3 }, 5*time.Second, 10*time.Millisecond)

	// a series that appears after some writes, e.g. hours into a run
	counter.WithLabelValues("project").Add(2)
	require.NoError(t, run.Finish(batchjob.Done))

	samples := receiver.Samples()
	personal := samplesOf(samples, "test_cleanup_deleted_total", "space_type", "personal")
	project := samplesOf(samples, "test_cleanup_deleted_total", "space_type", "project")
	require.Equal(t, 0.0, project[0].Value)
	// not at the start of the run, which Prometheus rejects after about an hour, but at the
	// write before its first value
	require.Greater(t, project[0].TimestampMs, personal[0].TimestampMs)
	require.Less(t, project[0].TimestampMs, project[1].TimestampMs)
	require.Equal(t, 2.0, project[1].Value)
}

func TestRemoteWriteZerosFirst(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	counter := newCounter()
	counter.WithLabelValues("personal").Add(1)
	// the first request, of the zeros, fails
	receiver.FailNext(http.StatusBadRequest)
	run, err := batchjob.Start(context.Background(), batchjob.Options{
		Prefix:      prefix,
		Collectors:  []prometheus.Collector{counter},
		RemoteWrite: newClient(t, receiver),
		Interval:    10 * time.Millisecond,
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(receiver.Requests()) >= 3 }, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, run.Finish(batchjob.Done))

	requests := receiver.Requests()
	// the zeros alone, failed: no values in the same write
	require.Len(t, requests[0].Samples, 1)
	require.Equal(t, 0.0, requests[0].Samples[0].Value)
	// the zeros again, at a later time, then the values
	require.Len(t, requests[1].Samples, 1)
	require.Equal(t, 0.0, requests[1].Samples[0].Value)
	require.Greater(t, requests[1].Samples[0].TimestampMs, requests[0].Samples[0].TimestampMs)
	require.Equal(t, 1.0, samplesOf(requests[2].Samples, "test_cleanup_deleted_total", "space_type", "personal")[0].Value)
	require.Greater(t, requests[2].Samples[0].TimestampMs, requests[1].Samples[0].TimestampMs)
	// no zeros after the values
	for _, req := range requests[3:] {
		for _, s := range samplesOf(req.Samples, "test_cleanup_deleted_total", "space_type", "personal") {
			require.Equal(t, 1.0, s.Value)
		}
	}
}

func TestFinishWritesTheValuesIfTheZerosFail(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	counter := newCounter()
	run, err := batchjob.Start(context.Background(), batchjob.Options{
		Prefix:      prefix,
		Collectors:  []prometheus.Collector{counter},
		RemoteWrite: newClient(t, receiver),
		Interval:    time.Hour,
	})
	require.NoError(t, err)
	counter.WithLabelValues("personal").Add(4)
	receiver.FailNext(http.StatusBadRequest)
	require.ErrorContains(t, run.Finish(batchjob.Done), "samples of 0")

	samples := receiver.Samples()
	require.Equal(t, 4.0, samplesOf(samples, "test_cleanup_deleted_total", "space_type", "personal")[0].Value)
	require.Equal(t, 4.0, samplesOf(samples, prefix+"_last_run_deleted", "space_type", "personal")[0].Value)
	require.Len(t, samplesOf(samples, prefix+"_last_success_timestamp_seconds", "job", "test-job"), 1)
}

func TestRemoteWriteRunTotals(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	counter := newCounter()
	run, err := batchjob.Start(context.Background(), batchjob.Options{
		Prefix:      prefix,
		Collectors:  []prometheus.Collector{counter},
		RemoteWrite: newClient(t, receiver),
		Interval:    10 * time.Millisecond,
	})
	require.NoError(t, err)
	counter.WithLabelValues("personal").Add(3)
	require.Eventually(t, func() bool { return len(receiver.Requests()) >= 4 }, 5*time.Second, 10*time.Millisecond)
	counter.WithLabelValues("project").Add(2)
	require.NoError(t, run.Finish(batchjob.Done))

	samples := receiver.Samples()
	// written once, at the end of the run, with the labels of the counter
	for spaceType, want := range map[string]float64{"personal": 3, "project": 2} {
		got := samplesOf(samples, prefix+"_last_run_deleted", "space_type", spaceType)
		require.Len(t, got, 1, spaceType)
		require.Equal(t, want, got[0].Value, spaceType)
		require.Equal(t, "test-job", got[0].Labels["job"])
	}
	requests := receiver.Requests()
	require.Equal(t, 2, requests[len(requests)-1].Metadata[prefix+"_last_run_deleted"], "a gauge")
}

func TestRemoteWriteRunTotalsNeedThePrefix(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	other := prometheus.NewCounter(prometheus.CounterOpts{Name: "other_deleted_total", Help: "deleted things"})
	clash := prometheus.NewCounter(prometheus.CounterOpts{Name: prefix + "_duration_seconds_total", Help: "time spent"})
	counter := newCounter()
	run, err := batchjob.Start(context.Background(), batchjob.Options{
		Prefix:      prefix,
		Collectors:  []prometheus.Collector{other, clash, counter},
		RemoteWrite: newClient(t, receiver),
	})
	require.NoError(t, err)
	other.Add(1)
	clash.Add(1)
	counter.WithLabelValues("personal").Add(1)
	err = run.Finish(batchjob.Done)
	require.ErrorContains(t, err, "other_deleted_total: it doesn't start with the prefix")
	require.ErrorContains(t, err, prefix+"_duration_seconds_total: "+prefix+"_last_run_duration_seconds is a gauge about the run")

	// the others are written all the same
	samples := receiver.Samples()
	require.Len(t, samplesOf(samples, prefix+"_last_run_deleted", "space_type", "personal"), 1)
	require.Len(t, samplesOf(samples, prefix+"_last_run_duration_seconds", "job", "test-job"), 1)
	require.Len(t, samplesOf(samples, "other_deleted_total", "job", "test-job"), 2)
}

func TestFileHasNoRunTotals(t *testing.T) {
	file := filepath.Join(t.TempDir(), "metrics.prom")
	counter := newCounter()
	run, err := batchjob.Start(context.Background(), batchjob.Options{Prefix: prefix, Collectors: []prometheus.Collector{counter}, File: file})
	require.NoError(t, err)
	counter.WithLabelValues("personal").Add(1)
	require.NoError(t, run.Finish(batchjob.Done))
	values := readFile(t, file)
	require.NotContains(t, values, prefix+"_last_run_deleted{space_type=personal}")
	require.Equal(t, 1.0, values["test_cleanup_deleted_total{space_type=personal}"])
}

func TestFinishCancelsAHangingWrite(t *testing.T) {
	var requests atomic.Int32
	hanging, done := make(chan struct{}), make(chan struct{})
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		// the server only notices that the client gave up once it read the body
		_, _ = io.Copy(io.Discard, req.Body)
		// the first write hangs until the client gives up, the others succeed
		if requests.Add(1) == 1 {
			close(hanging)
			select {
			case <-req.Context().Done():
			case <-done:
			}
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(receiver.Close)
	t.Cleanup(func() { close(done) }) // before Close, which waits for the handlers
	client, err := remotewrite.NewClient(remotewrite.Options{URL: receiver.URL, Timeout: time.Minute})
	require.NoError(t, err)
	counter := newCounter()
	counter.WithLabelValues("personal").Add(1)
	run, err := batchjob.Start(context.Background(), batchjob.Options{
		Prefix:      prefix,
		Collectors:  []prometheus.Collector{counter},
		RemoteWrite: client,
		Interval:    10 * time.Millisecond,
	})
	require.NoError(t, err)
	<-hanging

	started := time.Now()
	require.NoError(t, run.Finish(batchjob.Done))
	require.Less(t, time.Since(started), 5*time.Second, "Finish waits for the hanging write")
	require.Equal(t, int32(3), requests.Load(), "no other write after the hanging one (of the zeros), then the two of Finish (the zeros again, the values)")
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

func TestFileReplacesOneWithABadValue(t *testing.T) {
	file := filepath.Join(t.TempDir(), "metrics.prom")
	// the parser fails at the value, after it read the type of the family
	content := "# TYPE test_cleanup_deleted_total counter\ntest_cleanup_deleted_total{space_type=\"other\"} abc\n"
	require.NoError(t, os.WriteFile(file, []byte(content), 0o644))
	counter := newCounter()
	run, err := batchjob.Start(context.Background(), batchjob.Options{Prefix: prefix, Collectors: []prometheus.Collector{counter}, File: file})
	require.NoError(t, err)
	counter.WithLabelValues("personal").Add(3)
	require.ErrorContains(t, run.Finish(batchjob.Done), "could not read the previous metrics")
	values := readFile(t, file)
	require.Equal(t, 3.0, values["test_cleanup_deleted_total{space_type=personal}"])
	require.NotContains(t, values, "test_cleanup_deleted_total{space_type=other}")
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
