package search_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/mock"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/search/pkg/metrics"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search/mocks"
)

// newTestMetrics returns metrics with an isolated panics counter, so that tests don't share the global collectors.
func newTestMetrics() *metrics.Metrics {
	return &metrics.Metrics{
		EnginePanics: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "engine_panics_total"}, []string{"op"}),
	}
}

func panicCount(t *testing.T, m *metrics.Metrics, op string) float64 {
	t.Helper()

	var metric dto.Metric
	if err := m.EnginePanics.WithLabelValues(op).Write(&metric); err != nil {
		t.Fatalf("could not read the panics counter: %v", err)
	}

	return metric.GetCounter().GetValue()
}

func TestRecoveringEngineSearchRecoversPanic(t *testing.T) {
	engine := mocks.NewEngine(t)
	engine.EXPECT().Reload().Return(nil)
	engine.EXPECT().Search(mock.Anything, mock.Anything).Run(func(context.Context, *search.IndexQuery) {
		panic("assignment to entry in nil map")
	})

	res, err := search.NewRecoveringEngine(engine, log.NopLogger(), newTestMetrics()).Search(context.Background(), &search.IndexQuery{})
	if res != nil {
		t.Errorf("expected a nil result, got %v", res)
	}
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	if !strings.Contains(err.Error(), "search engine panic") {
		t.Errorf("expected the error to name the engine panic, got %q", err.Error())
	}
	if !strings.Contains(err.Error(), "assignment to entry in nil map") {
		t.Errorf("expected the error to carry the panic text, got %q", err.Error())
	}
}

func TestRecoveringEngineSearchLogsPanic(t *testing.T) {
	previousLevel := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.TraceLevel)
	t.Cleanup(func() { zerolog.SetGlobalLevel(previousLevel) })

	var buf bytes.Buffer
	logger := log.Logger{Logger: zerolog.New(&buf)}

	engine := mocks.NewEngine(t)
	engine.EXPECT().Reload().Return(nil)
	engine.EXPECT().Search(mock.Anything, mock.Anything).Run(func(context.Context, *search.IndexQuery) {
		panic("assignment to entry in nil map")
	})

	if _, err := search.NewRecoveringEngine(engine, logger, newTestMetrics()).Search(context.Background(), &search.IndexQuery{}); err == nil {
		t.Fatal("expected an error, got nil")
	}

	out := buf.String()
	if !strings.Contains(out, `"op":"Search"`) {
		t.Errorf("expected the op field, got %q", out)
	}
	if !strings.Contains(out, `"stack":"`) || strings.Contains(out, `"stack":""`) {
		t.Errorf("expected a non-empty stack field, got %q", out)
	}
}

func TestRecoveringEngineSearchReloadsAndRetries(t *testing.T) {
	expected := &search.IndexResult{TotalMatches: 1}

	engine := mocks.NewEngine(t)
	engine.EXPECT().Search(mock.Anything, mock.Anything).Run(func(context.Context, *search.IndexQuery) {
		panic("assignment to entry in nil map")
	}).Once()
	engine.EXPECT().Reload().Return(nil).Once()
	engine.EXPECT().Search(mock.Anything, mock.Anything).Return(expected, nil).Once()

	m := newTestMetrics()
	recovering := search.NewRecoveringEngine(engine, log.NopLogger(), m)

	if got := panicCount(t, m, "Search"); got != 0 {
		t.Errorf("expected no counted panic before a panic, got %v", got)
	}

	res, err := recovering.Search(context.Background(), &search.IndexQuery{})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if res != expected {
		t.Errorf("expected %v, got %v", expected, res)
	}
	if got := panicCount(t, m, "Search"); got != 1 {
		t.Errorf("expected 1 counted panic after a panic, got %v", got)
	}
}

func TestRecoveringEngineSearchReloadFailure(t *testing.T) {
	engine := mocks.NewEngine(t)
	engine.EXPECT().Search(mock.Anything, mock.Anything).Run(func(context.Context, *search.IndexQuery) {
		panic("assignment to entry in nil map")
	}).Once()
	engine.EXPECT().Reload().Return(errors.New("reload failed")).Once()

	m := newTestMetrics()

	_, err := search.NewRecoveringEngine(engine, log.NopLogger(), m).Search(context.Background(), &search.IndexQuery{})
	if err == nil || !strings.Contains(err.Error(), "search engine panic") {
		t.Errorf("expected the panic error, got %v", err)
	}
	if got := panicCount(t, m, "Search"); got != 1 {
		t.Errorf("expected 1 counted panic, got %v", got)
	}
}

func TestRecoveringEngineUpsertRecoversPanic(t *testing.T) {
	engine := mocks.NewEngine(t)
	engine.EXPECT().Upsert(mock.Anything, mock.Anything, mock.Anything).Run(func(string, search.Resource, search.DocVersion) {
		panic("assignment to entry in nil map")
	})

	err := search.NewRecoveringEngine(engine, log.NopLogger(), newTestMetrics()).Upsert("id", search.Resource{}, search.AnyDocVersion)
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	if !strings.Contains(err.Error(), "search engine panic") {
		t.Errorf("expected the error to name the engine panic, got %q", err.Error())
	}
}

func TestRecoveringEngineUpsertPanicIsCounted(t *testing.T) {
	engine := mocks.NewEngine(t)
	engine.EXPECT().Upsert(mock.Anything, mock.Anything, mock.Anything).Run(func(string, search.Resource, search.DocVersion) {
		panic("assignment to entry in nil map")
	})

	m := newTestMetrics()
	recovering := search.NewRecoveringEngine(engine, log.NopLogger(), m)

	if got := panicCount(t, m, "Upsert"); got != 0 {
		t.Errorf("expected no counted panic before a panic, got %v", got)
	}

	if err := recovering.Upsert("id", search.Resource{}, search.AnyDocVersion); err == nil {
		t.Fatal("expected an error, got nil")
	}
	if got := panicCount(t, m, "Upsert"); got != 1 {
		t.Errorf("expected 1 counted panic after a panic, got %v", got)
	}
	engine.AssertNotCalled(t, "Reload")
}

func TestRecoveringBatchPanicIsCounted(t *testing.T) {
	batch := mocks.NewBatchOperator(t)
	batch.EXPECT().Push().Run(func() {
		panic("assignment to entry in nil map")
	})

	engine := mocks.NewEngine(t)
	engine.EXPECT().NewBatch(mock.Anything).Return(batch, nil)

	m := newTestMetrics()
	recovering := search.NewRecoveringEngine(engine, log.NopLogger(), m)

	got, err := recovering.NewBatch(10)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if count := panicCount(t, m, "Batch.Push"); count != 0 {
		t.Errorf("expected no counted panic before a panic, got %v", count)
	}

	if err := got.Push(); err == nil {
		t.Fatal("expected an error, got nil")
	}
	if count := panicCount(t, m, "Batch.Push"); count != 1 {
		t.Errorf("expected 1 counted panic after a panic, got %v", count)
	}
	engine.AssertNotCalled(t, "Reload")
}

func TestRecoveringEngineDocCountRecoversPanic(t *testing.T) {
	engine := mocks.NewEngine(t)
	engine.EXPECT().DocCount().Run(func() {
		panic("assignment to entry in nil map")
	})

	m := newTestMetrics()

	_, err := search.NewRecoveringEngine(engine, log.NopLogger(), m).DocCount()
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	if !strings.Contains(err.Error(), "search engine panic") {
		t.Errorf("expected the error to name the engine panic, got %q", err.Error())
	}
	if got := panicCount(t, m, "DocCount"); got != 1 {
		t.Errorf("expected 1 counted panic, got %v", got)
	}
}

func TestRecoveringEnginePassThrough(t *testing.T) {
	sentinel := errors.New("index closed")

	engine := mocks.NewEngine(t)
	engine.EXPECT().DocCount().Return(uint64(42), nil).Once()
	engine.EXPECT().DocCount().Return(uint64(0), sentinel).Once()

	recovering := search.NewRecoveringEngine(engine, log.NopLogger(), newTestMetrics())

	count, err := recovering.DocCount()
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if count != 42 {
		t.Errorf("expected 42, got %d", count)
	}

	if _, err := recovering.DocCount(); !errors.Is(err, sentinel) {
		t.Errorf("expected %v, got %v", sentinel, err)
	}
}

func TestRecoveringBatchPushRecoversPanic(t *testing.T) {
	batch := mocks.NewBatchOperator(t)
	batch.EXPECT().Push().Run(func() {
		panic("assignment to entry in nil map")
	})

	engine := mocks.NewEngine(t)
	engine.EXPECT().NewBatch(mock.Anything).Return(batch, nil)

	m := newTestMetrics()

	got, err := search.NewRecoveringEngine(engine, log.NopLogger(), m).NewBatch(10)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	err = got.Push()
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	if !strings.Contains(err.Error(), "search engine panic") {
		t.Errorf("expected the error to name the engine panic, got %q", err.Error())
	}
	if count := panicCount(t, m, "Batch.Push"); count != 1 {
		t.Errorf("expected 1 counted panic, got %v", count)
	}
}

func TestRecoveringBatchPushPassThrough(t *testing.T) {
	sentinel := errors.New("index closed")

	batch := mocks.NewBatchOperator(t)
	batch.EXPECT().Push().Return(sentinel)

	engine := mocks.NewEngine(t)
	engine.EXPECT().NewBatch(mock.Anything).Return(batch, nil)

	got, err := search.NewRecoveringEngine(engine, log.NopLogger(), newTestMetrics()).NewBatch(10)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if err := got.Push(); !errors.Is(err, sentinel) {
		t.Errorf("expected %v, got %v", sentinel, err)
	}
}

func TestRecoveringBatchUpsertRecoversPanic(t *testing.T) {
	batch := mocks.NewBatchOperator(t)
	batch.EXPECT().Upsert(mock.Anything, mock.Anything, mock.Anything).Run(func(string, search.Resource, search.DocVersion) {
		panic("assignment to entry in nil map")
	})

	engine := mocks.NewEngine(t)
	engine.EXPECT().NewBatch(mock.Anything).Return(batch, nil)

	m := newTestMetrics()

	got, err := search.NewRecoveringEngine(engine, log.NopLogger(), m).NewBatch(10)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	err = got.Upsert("id", search.Resource{}, search.AnyDocVersion)
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	if !strings.Contains(err.Error(), "search engine panic") {
		t.Errorf("expected the error to name the engine panic, got %q", err.Error())
	}
	if count := panicCount(t, m, "Batch.Upsert"); count != 1 {
		t.Errorf("expected 1 counted panic, got %v", count)
	}
}

func TestRecoveringBatchUpsertPassThrough(t *testing.T) {
	batch := mocks.NewBatchOperator(t)
	batch.EXPECT().Upsert(mock.Anything, mock.Anything, mock.Anything).Return(nil)

	engine := mocks.NewEngine(t)
	engine.EXPECT().NewBatch(mock.Anything).Return(batch, nil)

	got, err := search.NewRecoveringEngine(engine, log.NopLogger(), newTestMetrics()).NewBatch(10)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if err := got.Upsert("id", search.Resource{}, search.AnyDocVersion); err != nil {
		t.Errorf("expected no error, got %v", err)
	}
}
