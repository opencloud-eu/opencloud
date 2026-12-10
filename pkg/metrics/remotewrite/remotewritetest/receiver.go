// Package remotewritetest provides a fake remote write receiver for tests.
package remotewritetest

import (
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/klauspost/compress/snappy"
	"google.golang.org/protobuf/encoding/protowire"
)

// Sample is a sample received, with the labels of its series.
type Sample struct {
	// Labels of the series, including __name__
	Labels map[string]string
	Value  float64
	// TimestampMs is the time of the sample in milliseconds since the epoch.
	TimestampMs int64
}

// Name returns the name of the metric of the sample.
func (s Sample) Name() string { return s.Labels["__name__"] }

// Request is a write request received.
type Request struct {
	Header  http.Header
	Samples []Sample
	// Metadata maps the names of the metric families to their type (1 counter, 2 gauge, ...).
	Metadata map[string]int
}

// Receiver is a remote write receiver for tests, which records the requests it gets.
type Receiver struct {
	*httptest.Server

	t *testing.T

	mu       sync.Mutex
	requests []Request
	// statuses are the status codes to answer the next requests with, then 204
	statuses []int
}

// NewReceiver starts a Receiver, which is closed at the end of the test. Its URL is the
// endpoint to write to.
func NewReceiver(t *testing.T) *Receiver {
	t.Helper()
	r := &Receiver{t: t}
	r.Server = httptest.NewServer(http.HandlerFunc(r.handle))
	t.Cleanup(r.Close)
	return r
}

// NewTLSReceiver starts a Receiver with https, see httptest.NewTLSServer.
func NewTLSReceiver(t *testing.T) *Receiver {
	t.Helper()
	r := &Receiver{t: t}
	r.Server = httptest.NewTLSServer(http.HandlerFunc(r.handle))
	t.Cleanup(r.Close)
	return r
}

// FailNext makes the receiver answer the next requests with these status codes, one each.
func (r *Receiver) FailNext(statuses ...int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.statuses = append(r.statuses, statuses...)
}

// Requests returns the requests received so far, including those answered with an error.
func (r *Receiver) Requests() []Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Request(nil), r.requests...)
}

// Samples returns the samples of all requests answered with success, in the order received.
func (r *Receiver) Samples() []Sample {
	r.mu.Lock()
	defer r.mu.Unlock()
	var samples []Sample
	for _, req := range r.requests {
		if req.Header.Get("X-Test-Status") == "" {
			samples = append(samples, req.Samples...)
		}
	}
	return samples
}

func (r *Receiver) handle(w http.ResponseWriter, req *http.Request) {
	compressed, err := io.ReadAll(req.Body)
	if err != nil {
		r.t.Errorf("remotewritetest: reading the body: %v", err)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	body, err := snappy.Decode(nil, compressed)
	if err != nil {
		r.t.Errorf("remotewritetest: the body is not snappy compressed: %v", err)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	decoded, err := decodeWriteRequest(body)
	if err != nil {
		r.t.Errorf("remotewritetest: invalid write request: %v", err)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	decoded.Header = req.Header.Clone()

	r.mu.Lock()
	status := http.StatusNoContent
	if len(r.statuses) > 0 {
		status, r.statuses = r.statuses[0], r.statuses[1:]
		// marks the request as failed for Samples
		decoded.Header.Set("X-Test-Status", strconv.Itoa(status))
	}
	r.requests = append(r.requests, decoded)
	r.mu.Unlock()

	if status != http.StatusNoContent {
		http.Error(w, http.StatusText(status), status)
		return
	}
	w.WriteHeader(status)
}

// the field numbers of Label, see remotewrite.go
const (
	fieldLabelName  = 1
	fieldLabelValue = 2
)

// decodeWriteRequest decodes a WriteRequest (prompb/remote.proto of Prometheus), and checks
// that the labels of each series are sorted by name and unique, as the protocol demands.
func decodeWriteRequest(b []byte) (Request, error) {
	req := Request{Metadata: map[string]int{}}
	err := fields(b, func(num protowire.Number, typ protowire.Type, v []byte, _ uint64) error {
		switch {
		case num == 1 && typ == protowire.BytesType:
			samples, err := decodeTimeSeries(v)
			req.Samples = append(req.Samples, samples...)
			return err
		case num == 3 && typ == protowire.BytesType:
			var name string
			var metricType int
			err := fields(v, func(num protowire.Number, typ protowire.Type, v []byte, n uint64) error {
				switch {
				case num == 1 && typ == protowire.VarintType:
					metricType = int(n) //nolint:gosec // an enum of a few values
				case num == 2 && typ == protowire.BytesType:
					name = string(v)
				}
				return nil
			})
			req.Metadata[name] = metricType
			return err
		}
		return fmt.Errorf("unexpected field %d of type %d in WriteRequest", num, typ)
	})
	return req, err
}

func decodeTimeSeries(b []byte) ([]Sample, error) {
	labels := map[string]string{}
	var names []string
	var samples []Sample
	err := fields(b, func(num protowire.Number, typ protowire.Type, v []byte, _ uint64) error {
		switch {
		case num == 1 && typ == protowire.BytesType:
			var name, value string
			if err := fields(v, func(num protowire.Number, _ protowire.Type, v []byte, _ uint64) error {
				switch num {
				case fieldLabelName:
					name = string(v)
				case fieldLabelValue:
					value = string(v)
				}
				return nil
			}); err != nil {
				return err
			}
			if _, dup := labels[name]; dup {
				return fmt.Errorf("label %q twice", name)
			}
			labels[name] = value
			names = append(names, name)
		case num == 2 && typ == protowire.BytesType:
			var s Sample
			if err := fields(v, func(num protowire.Number, typ protowire.Type, _ []byte, n uint64) error {
				switch {
				case num == 1 && typ == protowire.Fixed64Type:
					s.Value = math.Float64frombits(n)
				case num == 2 && typ == protowire.VarintType:
					s.TimestampMs = int64(n) //nolint:gosec // the encoding of an int64 field
				}
				return nil
			}); err != nil {
				return err
			}
			samples = append(samples, s)
		default:
			return fmt.Errorf("unexpected field %d of type %d in TimeSeries", num, typ)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !sort.StringsAreSorted(names) {
		return nil, fmt.Errorf("labels not sorted: %s", strings.Join(names, ", "))
	}
	if labels["__name__"] == "" {
		return nil, errors.New("series without __name__")
	}
	for i := range samples {
		samples[i].Labels = labels
	}
	return samples, nil
}

// fields calls f for every field of the message b, with the bytes of a bytes field, or the
// value of a varint or fixed64 field.
func fields(b []byte, f func(num protowire.Number, typ protowire.Type, v []byte, n uint64) error) error {
	for len(b) > 0 {
		num, typ, l := protowire.ConsumeTag(b)
		if l < 0 {
			return protowire.ParseError(l)
		}
		b = b[l:]
		var err error
		switch typ {
		case protowire.BytesType:
			v, l := protowire.ConsumeBytes(b)
			if l < 0 {
				return protowire.ParseError(l)
			}
			err, b = f(num, typ, v, 0), b[l:]
		case protowire.VarintType:
			n, l := protowire.ConsumeVarint(b)
			if l < 0 {
				return protowire.ParseError(l)
			}
			err, b = f(num, typ, nil, n), b[l:]
		case protowire.Fixed64Type:
			n, l := protowire.ConsumeFixed64(b)
			if l < 0 {
				return protowire.ParseError(l)
			}
			err, b = f(num, typ, nil, n), b[l:]
		default:
			return fmt.Errorf("unexpected wire type %d", typ)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
