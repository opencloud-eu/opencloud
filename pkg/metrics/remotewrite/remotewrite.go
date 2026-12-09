// Package remotewrite writes metrics to a receiver of the Prometheus remote write protocol,
// version 1.0: Prometheus itself (started with --web.enable-remote-write-receiver), Grafana
// Mimir, Thanos Receive, VictoriaMetrics, Grafana Cloud and others.
//
// It is meant for processes that can't be scraped because they end when their work is done,
// such as commands run by cron: unlike the Pushgateway, which Prometheus scrapes, every value
// written is stored once, with its own time, so that the counters of several runs add up in
// queries such as increase().
//
// See https://prometheus.io/docs/specs/prw/remote_write_spec/ for the protocol.
package remotewrite

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"time"

	"github.com/klauspost/compress/snappy"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"

	"github.com/opencloud-eu/opencloud/pkg/version"
)

// Options are the settings of a Client.
type Options struct {
	// URL is the endpoint of the receiver, e.g. http://prometheus:9090/api/v1/write.
	URL string
	// Labels are added to every series written, e.g. job and instance, so that the series of
	// a command can be told from those of the server and from those of the same command on
	// other hosts. A label of the same name that a series has itself takes precedence, as with
	// the external labels of Prometheus.
	Labels map[string]string

	// Username and Password authenticate with basic auth, if Username is set.
	Username string
	Password string
	// BearerToken authenticates with an Authorization header of the type Bearer, if set. It
	// can't be combined with basic auth.
	BearerToken string

	// CAFile is a file with the PEM encoded certificates of the authorities to trust for an
	// https URL, instead of those of the system.
	CAFile string
	// InsecureSkipVerify doesn't verify the certificate of an https URL. Only for tests.
	InsecureSkipVerify bool

	// Timeout limits each request, 30 seconds if 0.
	Timeout time.Duration
	// Retries is the number of times a request is repeated after a network error, a server
	// error (5xx) or 429 Too Many Requests, waiting 1, 2, 4, ... seconds in between. 0 means
	// the default of 3, a negative value no retries.
	Retries int
}

const (
	defaultTimeout = 30 * time.Second
	defaultRetries = 3
	// the time to wait before the first retry, doubled for each further one
	firstBackoff = 1 * time.Second
	// the most of the body of an error response that goes into the error
	maxErrorBodyBytes = 512
)

// Client writes metrics to a remote write receiver. It is safe for concurrent use.
type Client struct {
	url     string
	labels  map[string]string
	auth    func(*http.Request)
	http    *http.Client
	retries int
	// the time to wait before the first retry, a field for the tests
	backoff time.Duration
}

// NewClient checks the options and returns a Client for them.
func NewClient(o Options) (*Client, error) {
	u, err := url.Parse(o.URL)
	switch {
	case err != nil:
		return nil, fmt.Errorf("invalid remote write URL %q: %w", o.URL, err)
	case u.Scheme != "http" && u.Scheme != "https", u.Host == "":
		return nil, fmt.Errorf("invalid remote write URL %q: it must be an http or https URL", o.URL)
	case u.User != nil:
		// it would show up in logs and errors
		return nil, fmt.Errorf("invalid remote write URL %q: give the credentials separately, not in the URL", u.Redacted())
	}

	c := &Client{
		url:     o.URL,
		labels:  o.Labels,
		retries: o.Retries,
		backoff: firstBackoff,
	}
	switch {
	case o.Retries == 0:
		c.retries = defaultRetries
	case o.Retries < 0:
		c.retries = 0
	}
	// every combination of the options of the authentication is handled, the invalid ones
	// with an error
	switch hasUser, hasPassword, hasToken := o.Username != "", o.Password != "", o.BearerToken != ""; {
	case hasUser && hasToken:
		return nil, errors.New("remote write: basic auth and a bearer token can't be combined")
	case hasUser:
		c.auth = func(r *http.Request) { r.SetBasicAuth(o.Username, o.Password) }
	case hasPassword:
		return nil, errors.New("remote write: a password needs a username")
	case hasToken:
		c.auth = func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+o.BearerToken) }
	default:
		// no authentication, e.g. for a Prometheus in the same network
		c.auth = func(*http.Request) {}
	}

	tlsConfig := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: o.InsecureSkipVerify, //nolint:gosec // only on request, see Options
	}
	if o.CAFile != "" {
		pem, err := os.ReadFile(o.CAFile)
		if err != nil {
			return nil, fmt.Errorf("remote write: could not read the CA file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("remote write: no certificates found in the CA file %q", o.CAFile)
		}
		tlsConfig.RootCAs = pool
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = tlsConfig
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	c.http = &http.Client{Transport: transport, Timeout: timeout}
	return c, nil
}

// Write gathers the metrics of g and writes them to the receiver, with the labels of the
// options. A metric without a timestamp of its own gets the current time. Nothing is sent if
// g has no metrics.
//
// Counters, gauges and untyped metrics are written as they are, summaries and (classic)
// histograms as their series of quantiles or buckets, sum and count. Native histograms are not
// supported: of a histogram that only has native buckets, only the sum and count are written.
func (c *Client) Write(ctx context.Context, g prometheus.Gatherer) error {
	families, err := g.Gather()
	if err != nil {
		return fmt.Errorf("remote write: could not gather the metrics: %w", err)
	}
	body := encodeWriteRequest(families, c.labels, time.Now())
	if body == nil {
		return nil
	}
	return c.send(ctx, snappy.Encode(nil, body))
}

// send posts a compressed write request, with retries.
func (c *Client) send(ctx context.Context, body []byte) error {
	wait := c.backoff
	for attempt := 0; ; attempt++ {
		err := c.post(ctx, body)
		var permanent permanentError
		if err == nil || errors.As(err, &permanent) || attempt >= c.retries {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-time.After(wait):
		}
		wait *= 2
	}
}

// permanentError is an error that a retry won't fix, e.g. 400 Bad Request.
type permanentError struct{ error }

// post sends one request.
func (c *Client) post(ctx context.Context, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return permanentError{fmt.Errorf("remote write: %w", err)}
	}
	req.Header.Set("Content-Type", "application/x-protobuf")
	req.Header.Set("Content-Encoding", "snappy")
	req.Header.Set("X-Prometheus-Remote-Write-Version", "0.1.0")
	req.Header.Set("User-Agent", "OpenCloud/"+version.GetString())
	c.auth(req)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("remote write to %s: %w", c.url, err)
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	// read the rest, so that the connection can be reused
	_, _ = io.Copy(io.Discard, resp.Body)

	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
		return nil
	}
	err = fmt.Errorf("remote write to %s: %s: %s", c.url, resp.Status, bytes.TrimSpace(msg))
	if resp.StatusCode >= http.StatusInternalServerError || resp.StatusCode == http.StatusTooManyRequests {
		return err
	}
	return permanentError{err}
}

// The field numbers and types of the messages of the protocol, from prompb/remote.proto and
// prompb/types.proto of Prometheus. Encoding the few messages here saves the dependency on the
// Prometheus module.
const (
	// WriteRequest
	fieldWriteRequestTimeseries = 1
	fieldWriteRequestMetadata   = 3
	// TimeSeries
	fieldTimeSeriesLabels  = 1
	fieldTimeSeriesSamples = 2
	// Label
	fieldLabelName  = 1
	fieldLabelValue = 2
	// Sample
	fieldSampleValue     = 1
	fieldSampleTimestamp = 2
	// MetricMetadata
	fieldMetadataType       = 1
	fieldMetadataFamilyName = 2
	fieldMetadataHelp       = 4

	// MetricMetadata.MetricType
	metadataTypeCounter        = 1
	metadataTypeGauge          = 2
	metadataTypeHistogram      = 3
	metadataTypeGaugeHistogram = 4
	metadataTypeSummary        = 5
	metadataTypeUnknown        = 0
)

// label is a label of a series.
type label struct{ name, value string }

// encodeWriteRequest returns the WriteRequest for families, not yet compressed, or nil if
// they have no metrics. now is the time of the metrics without a timestamp of their own.
func encodeWriteRequest(families []*dto.MetricFamily, extra map[string]string, now time.Time) []byte {
	var b []byte
	nowMs := now.UnixMilli()
	for _, f := range families {
		name := f.GetName()
		for _, m := range f.GetMetric() {
			ts := nowMs
			if m.TimestampMs != nil {
				ts = m.GetTimestampMs()
			}
			labels := seriesLabels(m.GetLabel(), extra)
			add := func(suffix string, value float64, more ...label) {
				b = appendTimeSeries(b, name+suffix, labels, more, value, ts)
			}
			switch f.GetType() {
			case dto.MetricType_COUNTER:
				add("", m.GetCounter().GetValue())
			case dto.MetricType_GAUGE:
				add("", m.GetGauge().GetValue())
			case dto.MetricType_UNTYPED:
				add("", m.GetUntyped().GetValue())
			case dto.MetricType_SUMMARY:
				s := m.GetSummary()
				for _, q := range s.GetQuantile() {
					add("", q.GetValue(), label{"quantile", formatFloat(q.GetQuantile())})
				}
				add("_sum", s.GetSampleSum())
				add("_count", float64(s.GetSampleCount()))
			case dto.MetricType_HISTOGRAM, dto.MetricType_GAUGE_HISTOGRAM:
				h := m.GetHistogram()
				infSeen := false
				for _, bucket := range h.GetBucket() {
					infSeen = infSeen || math.IsInf(bucket.GetUpperBound(), +1)
					add("_bucket", float64(bucket.GetCumulativeCount()), label{"le", formatFloat(bucket.GetUpperBound())})
				}
				if len(h.GetBucket()) > 0 && !infSeen {
					add("_bucket", float64(h.GetSampleCount()), label{"le", "+Inf"})
				}
				add("_sum", h.GetSampleSum())
				add("_count", float64(h.GetSampleCount()))
			}
		}
	}
	if b == nil {
		return nil
	}
	for _, f := range families {
		if len(f.GetMetric()) > 0 {
			b = appendMetadata(b, f)
		}
	}
	return b
}

// seriesLabels returns the labels of a metric with the extra labels it doesn't have itself.
func seriesLabels(own []*dto.LabelPair, extra map[string]string) []label {
	labels := make([]label, 0, len(own)+len(extra))
	has := make(map[string]bool, len(own))
	for _, l := range own {
		labels = append(labels, label{l.GetName(), l.GetValue()})
		has[l.GetName()] = true
	}
	for name, value := range extra {
		if !has[name] {
			labels = append(labels, label{name, value})
		}
	}
	return labels
}

// appendTimeSeries appends a TimeSeries with one sample to a WriteRequest. The labels are
// sorted by name, with the name of the metric as label __name__, as the protocol demands.
func appendTimeSeries(b []byte, name string, labels, more []label, value float64, ts int64) []byte {
	all := make([]label, 0, len(labels)+len(more)+1)
	all = append(all, label{"__name__", name})
	all = append(all, labels...)
	all = append(all, more...)
	sort.Slice(all, func(i, j int) bool { return all[i].name < all[j].name })

	var series []byte
	for _, l := range all {
		var lb []byte
		lb = appendString(lb, fieldLabelName, l.name)
		lb = appendString(lb, fieldLabelValue, l.value)
		series = appendBytes(series, fieldTimeSeriesLabels, lb)
	}
	var sample []byte
	sample = appendDouble(sample, fieldSampleValue, value)
	sample = appendVarint(sample, fieldSampleTimestamp, uint64(ts)) //nolint:gosec // an int64 field is encoded as its two's complement
	series = appendBytes(series, fieldTimeSeriesSamples, sample)
	return appendBytes(b, fieldWriteRequestTimeseries, series)
}

// appendMetadata appends the MetricMetadata of a family to a WriteRequest.
func appendMetadata(b []byte, f *dto.MetricFamily) []byte {
	typ := metadataTypeUnknown
	switch f.GetType() {
	case dto.MetricType_COUNTER:
		typ = metadataTypeCounter
	case dto.MetricType_GAUGE:
		typ = metadataTypeGauge
	case dto.MetricType_HISTOGRAM:
		typ = metadataTypeHistogram
	case dto.MetricType_GAUGE_HISTOGRAM:
		typ = metadataTypeGaugeHistogram
	case dto.MetricType_SUMMARY:
		typ = metadataTypeSummary
	}
	var m []byte
	if typ != metadataTypeUnknown {
		m = appendVarint(m, fieldMetadataType, uint64(typ))
	}
	m = appendString(m, fieldMetadataFamilyName, f.GetName())
	if f.GetHelp() != "" {
		m = appendString(m, fieldMetadataHelp, f.GetHelp())
	}
	return appendBytes(b, fieldWriteRequestMetadata, m)
}

// formatFloat formats the value of a le or quantile label as Prometheus does.
func formatFloat(f float64) string {
	switch {
	case math.IsInf(f, +1):
		return "+Inf"
	case math.IsInf(f, -1):
		return "-Inf"
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}
