package search

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync/atomic"

	"github.com/opencloud-eu/opencloud/pkg/log"
)

// RecoveringEngine guards the engine calls that read from or write to the index.
// Every Engine method is implemented explicitly so that a method added to the
// interface later can't be left unguarded by accident.
type RecoveringEngine struct {
	next Engine

	log log.Logger

	unhealthy atomic.Bool
}

var errEnginePanic = errors.New("search engine panic")

// NewRecoveringEngine wraps engine so that panics surface as errors instead of
// terminating the process. A panic in Search reloads the engine and retries the
// search once. A panic recovered in any call marks the engine unhealthy until the
// service restarts, because the index may be stale.
func NewRecoveringEngine(engine Engine, logger log.Logger) *RecoveringEngine {
	return &RecoveringEngine{next: engine, log: logger}
}

// Healthy returns an error once a panic was recovered in any engine or batch call.
// The index may be stale then, so restart the service and reindex.
func (e *RecoveringEngine) Healthy() error {
	if e.unhealthy.Load() {
		return errors.New("search index panicked, fix the cause, restart the service and reindex")
	}

	return nil
}

// recoverPanic converts a panic into errp, logs it with the stack and marks the
// engine unhealthy, this function should be used always with defer
func recoverPanic(logger log.Logger, unhealthy *atomic.Bool, op string, errp *error) {
	if r := recover(); r != nil {
		unhealthy.Store(true)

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
	defer recoverPanic(e.log, &e.unhealthy, "DocCount", &err)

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
	defer recoverPanic(e.log, &e.unhealthy, "Optimize", &err)

	return e.next.Optimize(ctx)
}

// Upsert guards the engine level mutations as well: the backend builds its own
// batch internally, which is not wrapped by recoveringBatch
func (e *RecoveringEngine) Upsert(id string, r Resource) (err error) {
	defer recoverPanic(e.log, &e.unhealthy, "Upsert", &err)

	return e.next.Upsert(id, r)
}

// Move delegates to the wrapped Engine and converts a panic into an error.
func (e *RecoveringEngine) Move(id string, parentID string, targetPath string) (err error) {
	defer recoverPanic(e.log, &e.unhealthy, "Move", &err)

	return e.next.Move(id, parentID, targetPath)
}

// Delete delegates to the wrapped Engine and converts a panic into an error.
func (e *RecoveringEngine) Delete(id string) (err error) {
	defer recoverPanic(e.log, &e.unhealthy, "Delete", &err)

	return e.next.Delete(id)
}

// Restore delegates to the wrapped Engine and converts a panic into an error.
func (e *RecoveringEngine) Restore(id string) (err error) {
	defer recoverPanic(e.log, &e.unhealthy, "Restore", &err)

	return e.next.Restore(id)
}

// Purge delegates to the wrapped Engine and converts a panic into an error.
func (e *RecoveringEngine) Purge(id string, onlyDeleted bool) (err error) {
	defer recoverPanic(e.log, &e.unhealthy, "Purge", &err)

	return e.next.Purge(id, onlyDeleted)
}

// PurgeSpace delegates to the wrapped Engine and converts a panic into an error.
func (e *RecoveringEngine) PurgeSpace(rootID string) (err error) {
	defer recoverPanic(e.log, &e.unhealthy, "PurgeSpace", &err)

	return e.next.PurgeSpace(rootID)
}

// Get delegates to the wrapped Engine and converts a panic into an error.
func (e *RecoveringEngine) Get(ctx context.Context, id string) (r *Resource, err error) {
	defer recoverPanic(e.log, &e.unhealthy, "Get", &err)

	return e.next.Get(ctx, id)
}

// Update delegates to the wrapped Engine and converts a panic into an error.
func (e *RecoveringEngine) Update(ctx context.Context, id string, u MetadataUpdate) (err error) {
	defer recoverPanic(e.log, &e.unhealthy, "Update", &err)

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

	return &recoveringBatch{next: next, log: e.log, unhealthy: &e.unhealthy}, nil
}

// search converts a panic of the wrapped Engine into an error.
func (e *RecoveringEngine) search(ctx context.Context, req *IndexQuery) (res *IndexResult, err error) {
	defer recoverPanic(e.log, &e.unhealthy, "Search", &err)

	return e.next.Search(ctx, req)
}

// recoveringBatch guards the batch calls that read from or write to the index.
// Upsert is guarded too: the batch flushes (Push) to the index when it is full
// (e.g. bleve withSizeLimit), so staging a document can reach the index.
type recoveringBatch struct {
	next BatchOperator

	log log.Logger

	unhealthy *atomic.Bool
}

func (b *recoveringBatch) Upsert(id string, r Resource) (err error) {
	defer recoverPanic(b.log, b.unhealthy, "Batch.Upsert", &err)

	return b.next.Upsert(id, r)
}

func (b *recoveringBatch) Move(id string, parentID string, targetPath string) (err error) {
	defer recoverPanic(b.log, b.unhealthy, "Batch.Move", &err)

	return b.next.Move(id, parentID, targetPath)
}

func (b *recoveringBatch) Delete(id string) (err error) {
	defer recoverPanic(b.log, b.unhealthy, "Batch.Delete", &err)

	return b.next.Delete(id)
}

func (b *recoveringBatch) Restore(id string) (err error) {
	defer recoverPanic(b.log, b.unhealthy, "Batch.Restore", &err)

	return b.next.Restore(id)
}

func (b *recoveringBatch) Purge(id string, onlyDeleted bool) (err error) {
	defer recoverPanic(b.log, b.unhealthy, "Batch.Purge", &err)

	return b.next.Purge(id, onlyDeleted)
}

func (b *recoveringBatch) Push() (err error) {
	defer recoverPanic(b.log, b.unhealthy, "Batch.Push", &err)

	return b.next.Push()
}
