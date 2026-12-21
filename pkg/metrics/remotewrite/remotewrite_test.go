package remotewrite_test

import (
	"context"
	"encoding/pem"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/opencloud-eu/opencloud/pkg/metrics/remotewrite"
	"github.com/opencloud-eu/opencloud/pkg/metrics/remotewrite/remotewritetest"
)

// registry returns a registry with a counter vec, a gauge and a histogram.
func registry(t *testing.T) (*prometheus.Registry, *prometheus.CounterVec) {
	t.Helper()
	reg := prometheus.NewRegistry()
	counter := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_deleted_total", Help: "deleted things"}, []string{"space_type"})
	gauge := prometheus.NewGauge(prometheus.GaugeOpts{Name: "test_running", Help: "running things"})
	histogram := prometheus.NewHistogram(prometheus.HistogramOpts{Name: "test_seconds", Help: "durations", Buckets: []float64{1, 10}})
	reg.MustRegister(counter, gauge, histogram)
	counter.WithLabelValues("personal").Add(3)
	counter.WithLabelValues("project").Add(5)
	gauge.Set(2)
	histogram.Observe(4)
	return reg, counter
}

// byName returns the samples with the given metric name.
func byName(samples []remotewritetest.Sample, name string) []remotewritetest.Sample {
	var found []remotewritetest.Sample
	for _, s := range samples {
		if s.Name() == name {
			found = append(found, s)
		}
	}
	return found
}

func TestWrite(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	reg, _ := registry(t)
	c, err := remotewrite.NewClient(remotewrite.Options{
		URL:    receiver.URL + "/api/v1/write",
		Labels: map[string]string{"job": "test-job", "instance": "host1"},
	})
	require.NoError(t, err)

	before := time.Now().UnixMilli()
	require.NoError(t, c.Write(context.Background(), reg))
	after := time.Now().UnixMilli()

	requests := receiver.Requests()
	require.Len(t, requests, 1)
	h := requests[0].Header
	require.Equal(t, "snappy", h.Get("Content-Encoding"))
	require.Equal(t, "application/x-protobuf", h.Get("Content-Type"))
	require.Equal(t, "0.1.0", h.Get("X-Prometheus-Remote-Write-Version"))
	require.Contains(t, h.Get("User-Agent"), "OpenCloud/")

	samples := requests[0].Samples
	counters := byName(samples, "test_deleted_total")
	require.Len(t, counters, 2)
	values := map[string]float64{}
	for _, s := range counters {
		require.Equal(t, "test-job", s.Labels["job"])
		require.Equal(t, "host1", s.Labels["instance"])
		require.GreaterOrEqual(t, s.TimestampMs, before)
		require.LessOrEqual(t, s.TimestampMs, after)
		values[s.Labels["space_type"]] = s.Value
	}
	require.Equal(t, map[string]float64{"personal": 3, "project": 5}, values)

	gauge := byName(samples, "test_running")
	require.Len(t, gauge, 1)
	require.Equal(t, 2.0, gauge[0].Value)

	buckets := map[string]float64{}
	for _, s := range byName(samples, "test_seconds_bucket") {
		buckets[s.Labels["le"]] = s.Value
	}
	require.Equal(t, map[string]float64{"1": 0, "10": 1, "+Inf": 1}, buckets)
	require.Equal(t, 4.0, byName(samples, "test_seconds_sum")[0].Value)
	require.Equal(t, 1.0, byName(samples, "test_seconds_count")[0].Value)

	require.Equal(t, map[string]int{"test_deleted_total": 1, "test_running": 2, "test_seconds": 3}, requests[0].Metadata)
}

func TestWriteKeepsOwnLabelsAndTimestamps(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	g := prometheus.GathererFunc(func() ([]*dto.MetricFamily, error) {
		return []*dto.MetricFamily{{
			Name: proto.String("test_total"),
			Type: dto.MetricType_COUNTER.Enum(),
			Metric: []*dto.Metric{{
				Label:       []*dto.LabelPair{{Name: proto.String("job"), Value: proto.String("own")}},
				Counter:     &dto.Counter{Value: proto.Float64(0)},
				TimestampMs: proto.Int64(1234),
			}},
		}}, nil
	})
	c, err := remotewrite.NewClient(remotewrite.Options{URL: receiver.URL, Labels: map[string]string{"job": "extra", "instance": "host1"}})
	require.NoError(t, err)
	require.NoError(t, c.Write(context.Background(), g))

	samples := receiver.Samples()
	require.Len(t, samples, 1)
	require.Equal(t, map[string]string{"__name__": "test_total", "job": "own", "instance": "host1"}, samples[0].Labels)
	require.Equal(t, int64(1234), samples[0].TimestampMs)
}

func TestWriteNothing(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	c, err := remotewrite.NewClient(remotewrite.Options{URL: receiver.URL})
	require.NoError(t, err)
	// a vec without series has no metrics
	reg := prometheus.NewRegistry()
	reg.MustRegister(prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_total", Help: "x"}, []string{"l"}))
	require.NoError(t, c.Write(context.Background(), reg))
	require.Empty(t, receiver.Requests())
}

func TestWriteRetries(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	receiver.FailNext(http.StatusServiceUnavailable, http.StatusTooManyRequests)
	reg, _ := registry(t)
	c, err := remotewrite.NewClient(remotewrite.Options{URL: receiver.URL})
	require.NoError(t, err)
	remotewrite.SetBackoffForTest(c, time.Millisecond)

	require.NoError(t, c.Write(context.Background(), reg))
	require.Len(t, receiver.Requests(), 3)
	require.Len(t, byName(receiver.Samples(), "test_deleted_total"), 2)
}

func TestWriteGivesUp(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	receiver.FailNext(http.StatusInternalServerError, http.StatusInternalServerError, http.StatusInternalServerError)
	reg, _ := registry(t)
	c, err := remotewrite.NewClient(remotewrite.Options{URL: receiver.URL, Retries: 2})
	require.NoError(t, err)
	remotewrite.SetBackoffForTest(c, time.Millisecond)

	err = c.Write(context.Background(), reg)
	require.ErrorContains(t, err, "500 Internal Server Error")
	require.Len(t, receiver.Requests(), 3)
}

func TestWriteDoesNotRetryClientErrors(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	receiver.FailNext(http.StatusBadRequest)
	reg, _ := registry(t)
	c, err := remotewrite.NewClient(remotewrite.Options{URL: receiver.URL})
	require.NoError(t, err)
	remotewrite.SetBackoffForTest(c, time.Millisecond)

	require.ErrorContains(t, c.Write(context.Background(), reg), "400 Bad Request")
	require.Len(t, receiver.Requests(), 1)
}

func TestWriteStopsRetryingWhenCancelled(t *testing.T) {
	receiver := remotewritetest.NewReceiver(t)
	receiver.FailNext(http.StatusServiceUnavailable, http.StatusServiceUnavailable)
	reg, _ := registry(t)
	c, err := remotewrite.NewClient(remotewrite.Options{URL: receiver.URL})
	require.NoError(t, err)
	remotewrite.SetBackoffForTest(c, time.Hour)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, c.Write(ctx, reg), context.DeadlineExceeded)
	require.Len(t, receiver.Requests(), 1)
}

func TestAuth(t *testing.T) {
	reg, _ := registry(t)
	for name, tc := range map[string]struct {
		options remotewrite.Options
		want    string
	}{
		"basic":  {remotewrite.Options{Username: "user", Password: "secret"}, "Basic dXNlcjpzZWNyZXQ="},
		"bearer": {remotewrite.Options{BearerToken: "token"}, "Bearer token"},
		"none":   {remotewrite.Options{}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			receiver := remotewritetest.NewReceiver(t)
			tc.options.URL = receiver.URL
			c, err := remotewrite.NewClient(tc.options)
			require.NoError(t, err)
			require.NoError(t, c.Write(context.Background(), reg))
			require.Equal(t, tc.want, receiver.Requests()[0].Header.Get("Authorization"))
		})
	}
}

func TestTLS(t *testing.T) {
	reg, _ := registry(t)
	receiver := remotewritetest.NewTLSReceiver(t)

	// the certificate of the test server isn't trusted by the system
	c, err := remotewrite.NewClient(remotewrite.Options{URL: receiver.URL, Retries: -1})
	require.NoError(t, err)
	require.ErrorContains(t, c.Write(context.Background(), reg), "certificate")

	caFile := filepath.Join(t.TempDir(), "ca.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: receiver.Certificate().Raw})
	require.NoError(t, os.WriteFile(caFile, cert, 0o600))
	c, err = remotewrite.NewClient(remotewrite.Options{URL: receiver.URL, CAFile: caFile})
	require.NoError(t, err)
	require.NoError(t, c.Write(context.Background(), reg))

	c, err = remotewrite.NewClient(remotewrite.Options{URL: receiver.URL, InsecureSkipVerify: true})
	require.NoError(t, err)
	require.NoError(t, c.Write(context.Background(), reg))
	require.Len(t, receiver.Requests(), 2)
}

func TestNewClientRejects(t *testing.T) {
	emptyCA := filepath.Join(t.TempDir(), "empty.pem")
	require.NoError(t, os.WriteFile(emptyCA, []byte("no certificate"), 0o600))
	for name, tc := range map[string]struct {
		options remotewrite.Options
		want    string
	}{
		"no URL":           {remotewrite.Options{}, "must be an http or https URL"},
		"other scheme":     {remotewrite.Options{URL: "ftp://example.com/write"}, "must be an http or https URL"},
		"no host":          {remotewrite.Options{URL: "http:///write"}, "must be an http or https URL"},
		"user in URL":      {remotewrite.Options{URL: "http://user:secret@example.com/write"}, "not in the URL"},
		"basic and bearer": {remotewrite.Options{URL: "http://example.com", Username: "u", BearerToken: "t"}, "can't be combined"},
		"password only":    {remotewrite.Options{URL: "http://example.com", Password: "p"}, "needs a username"},
		"missing CA file":  {remotewrite.Options{URL: "https://example.com", CAFile: "/nonexistent"}, "could not read the CA file"},
		"empty CA file":    {remotewrite.Options{URL: "https://example.com", CAFile: emptyCA}, "no certificates found"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := remotewrite.NewClient(tc.options)
			require.ErrorContains(t, err, tc.want)
			require.NotContains(t, err.Error(), "secret")
		})
	}
}
