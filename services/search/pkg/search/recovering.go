package search

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/search/pkg/metrics"
)

// RecoveringEngine guards the engine calls that read from or write to the index.
// Every Engine method is implemented explicitly so that a method added to the
// interface later can't be left unguarded by accident.
type RecoveringEngine struct {
	next Engine

	log log.Logger

	panics *prometheus.CounterVec
}

var errEnginePanic = errors.New("search engine panic")

// NewRecoveringEngine wraps engine so that panics surface as errors instead of
// terminating the process. A recovered panic is logged and counted in
// opencloud_search_engine_panics_total{op}. A panic in Search reloads the engine
// and retries the search once.
func NewRecoveringEngine(engine Engine, logger log.Logger, m *metrics.Metrics) *RecoveringEngine {
	return &RecoveringEngine{next: engine, log: logger, panics: m.EnginePanics}
}

// recoverPanic converts a panic into errp, logs it with the stack and counts it
// in the panics counter, this function should be used always with defer
func recoverPanic(logger log.Logger, panics *prometheus.CounterVec, op string, errp *error) {
	if r := recover(); r != nil {
		panics.WithLabelValues(op).Inc()

		logger.Error().
			Str("op", op).
			Interface("panic", r).
			Str("stack", string(debug.Stack())).
			Msg("recovered panic from the search engine")

		*errp = fmt.Errorf("%s: %w: %v", op, errEnginePanic, r)
	}
}

// DocCount delegates to the wrapped Engine and converts a panic into an error.
func (e *RecoveringEngine) DocCount() (count uint64, err error) {
	defer recoverPanic(e.log, e.panics, "DocCount", &err)

	return e.next.DocCount()
}

// Search delegates to the wrapped Engine and converts a panic into an error. After a
// panic the index is reloaded and the search is retried once.
func (e *RecoveringEngine) Search(ctx context.Context, req *IndexQuery) (res *IndexResult, err error) {
	res, err = e.search(ctx, req)
	if !errors.Is(err, errEnginePanic) {
		return res, err
	}

	reloadErr := e.next.Reload()
	if reloadErr != nil {
		e.log.Error().Err(reloadErr).Msg("could not reload the search index")
		return nil, err
	}

	return e.search(ctx, req)
}

// Optimize delegates to the wrapped Engine and converts a panic into an error.
func (e *RecoveringEngine) Optimize(ctx context.Context) (err error) {
	defer recoverPanic(e.log, e.panics, "Optimize", &err)

	return e.next.Optimize(ctx)
}

// Upsert guards the engine level mutations as well: the backend builds its own
// batch internally, which is not wrapped by recoveringBatch
func (e *RecoveringEngine) Upsert(id string, r Resource, seen DocVersion) (err error) {
	defer recoverPanic(e.log, e.panics, "Upsert", &err)

	return e.next.Upsert(id, r, seen)
}

// Move delegates to the wrapped Engine and converts a panic into an error.
func (e *RecoveringEngine) Move(id string, parentID string, targetPath string) (err error) {
	defer recoverPanic(e.log, e.panics, "Move", &err)

	return e.next.Move(id, parentID, targetPath)
}

// Delete delegates to the wrapped Engine and converts a panic into an error.
func (e *RecoveringEngine) Delete(id string) (err error) {
	defer recoverPanic(e.log, e.panics, "Delete", &err)

	return e.next.Delete(id)
}

// Restore delegates to the wrapped Engine and converts a panic into an error.
func (e *RecoveringEngine) Restore(id string) (err error) {
	defer recoverPanic(e.log, e.panics, "Restore", &err)

	return e.next.Restore(id)
}

// Purge delegates to the wrapped Engine and converts a panic into an error.
func (e *RecoveringEngine) Purge(id string, onlyDeleted bool) (err error) {
	defer recoverPanic(e.log, e.panics, "Purge", &err)

	return e.next.Purge(id, onlyDeleted)
}

// PurgeSpace delegates to the wrapped Engine and converts a panic into an error.
func (e *RecoveringEngine) PurgeSpace(rootID string) (err error) {
	defer recoverPanic(e.log, e.panics, "PurgeSpace", &err)

	return e.next.PurgeSpace(rootID)
}

// Get delegates to the wrapped Engine and converts a panic into an error.
func (e *RecoveringEngine) Get(ctx context.Context, id string) (r *Resource, v DocVersion, err error) {
	defer recoverPanic(e.log, e.panics, "Get", &err)

	return e.next.Get(ctx, id)
}

// Update delegates to the wrapped Engine and converts a panic into an error.
func (e *RecoveringEngine) Update(ctx context.Context, id string, u MetadataUpdate) (err error) {
	defer recoverPanic(e.log, e.panics, "Update", &err)

	return e.next.Update(ctx, id, u)
}

// Reload delegates to the wrapped Engine.
func (e *RecoveringEngine) Reload() error {
	return e.next.Reload()
}

// NewBatch doesn't recover, creating a batch only allocates and never touches
// the index. It wraps the returned batch so its index writes are guarded too.
func (e *RecoveringEngine) NewBatch(batchSize int) (BatchOperator, error) {
	next, err := e.next.NewBatch(batchSize)
	if err != nil || next == nil {
		return next, err
	}

	return &recoveringBatch{next: next, log: e.log, panics: e.panics}, nil
}

// search converts a panic of the wrapped Engine into an error.
func (e *RecoveringEngine) search(ctx context.Context, req *IndexQuery) (res *IndexResult, err error) {
	defer recoverPanic(e.log, e.panics, "Search", &err)

	return e.next.Search(ctx, req)
}

// recoveringBatch guards the batch calls that read from or write to the index.
// Upsert is guarded too: the batch flushes (Push) to the index when it is full
// (e.g. bleve withSizeLimit), so staging a document can reach the index.
type recoveringBatch struct {
	next BatchOperator

	log log.Logger

	panics *prometheus.CounterVec
}

func (b *recoveringBatch) Upsert(id string, r Resource, seen DocVersion) (err error) {
	defer recoverPanic(b.log, b.panics, "Batch.Upsert", &err)

	return b.next.Upsert(id, r, seen)
}

func (b *recoveringBatch) Move(id string, parentID string, targetPath string) (err error) {
	defer recoverPanic(b.log, b.panics, "Batch.Move", &err)

	return b.next.Move(id, parentID, targetPath)
}

func (b *recoveringBatch) Delete(id string) (err error) {
	defer recoverPanic(b.log, b.panics, "Batch.Delete", &err)

	return b.next.Delete(id)
}

func (b *recoveringBatch) Restore(id string) (err error) {
	defer recoverPanic(b.log, b.panics, "Batch.Restore", &err)

	return b.next.Restore(id)
}

func (b *recoveringBatch) Purge(id string, onlyDeleted bool) (err error) {
	defer recoverPanic(b.log, b.panics, "Batch.Purge", &err)

	return b.next.Purge(id, onlyDeleted)
}

func (b *recoveringBatch) Push() (err error) {
	defer recoverPanic(b.log, b.panics, "Batch.Push", &err)

	return b.next.Push()
}
