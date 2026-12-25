// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

// Package movetx moves a node within a space or into another space of the same storage as one
// transaction: either the move completes, or the storage is left as it was before, also when
// the process stops in the middle of it.
//
// A move is a journal of operations in three parts: the operations before the commit only add
// to the storage or change what they can change back, the commit is a single atomic rename
// that makes the move visible, and the operations after the commit clean up. Before the first
// operation runs, the journal is written to disk. If an operation before the commit fails, the
// engine undoes all of them and the storage is as it was. Once the commit ran, the move is
// done, and the operations after it are completed, in the background if they fail, or by the
// recovery when the storage starts again. While a process runs a move, it holds a lock on the
// journal, so that the recovery of another process sharing the storage leaves it alone.
package movetx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gofrs/flock"
	"github.com/google/uuid"
	"github.com/rs/zerolog"

	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
)

// Hook is called before each step of a move runs, with the number of the step, counted from 0,
// and its name. If it returns an error, the step does not run and the move fails with that
// error. It exists for tests, to make a move fail at every one of its steps.
type Hook func(step int, name string) error

// ErrSimulatedCrash, returned by a Hook, stops the move where it is, without undoing the steps
// that ran before, as if the process had stopped. Recovery has to clean up when the storage
// starts again.
var ErrSimulatedCrash = errors.New("movetx: simulated crash")

// HookSetter is implemented by the trees that move nodes with a transaction.
type HookSetter interface {
	SetMoveHook(h Hook)
}

// FinishPrefix starts the names of the steps after the commit. A failure there does not fail
// the move, which is done already.
const FinishPrefix = "finish: "

// Op is an operation of a move. Its fields are interpreted by the Executor of the storage.
type Op struct {
	Kind  string            `json:"kind"`
	From  string            `json:"from,omitempty"`
	To    string            `json:"to,omitempty"`
	Space string            `json:"space,omitempty"`
	Node  string            `json:"node,omitempty"`
	Blob  string            `json:"blob,omitempty"`
	Set   map[string][]byte `json:"set,omitempty"`
	Size  int64             `json:"size,omitempty"`
}

func (op Op) key() string {
	return strings.Join([]string{op.Kind, op.From, op.To, op.Space, op.Node, op.Blob}, "\x00")
}

func (op Op) String() string {
	return strings.TrimSpace(fmt.Sprintf("%s %s %s %s", op.Kind, op.Node, op.From, op.To))
}

// Journal is a move, written to disk before it starts.
type Journal struct {
	ID string `json:"id"`
	// Spaces are the spaces the move changes, which the recovery locks, see SetSpaceLocker
	Spaces []string `json:"spaces,omitempty"`
	// Staged are the operations that ran before the spaces were locked, see Engine.Stage. They
	// are undone like the operations before the commit.
	Staged []Op `json:"staged,omitempty"`
	Before []Op `json:"before"`
	Commit Op   `json:"commit"`
	After  []Op `json:"after"`
	// Committed is set once the commit ran. A journal without it is only known to have
	// committed if Executor.Committed says so.
	Committed bool `json:"committed,omitempty"`
	// CommittedAt is when the commit ran, or when the recovery found out that it did
	CommittedAt time.Time `json:"committed_at,omitzero"`
	// Done counts the operations after the commit that completed
	Done int `json:"done"`
}

// pendingOps are the operations of the move that may still change the storage
func (j *Journal) pendingOps() []Op {
	if j.Committed {
		return j.After[min(j.Done, len(j.After)):]
	}
	return slices.Concat([]Op{j.Commit}, j.Staged, j.Before, j.After)
}

func (j *Journal) commit() {
	j.Committed, j.CommittedAt = true, time.Now()
}

// Executor runs the operations of a storage.
type Executor interface {
	// Do runs an operation. Operations after the commit must be idempotent, as they run
	// again when the process stopped before their completion was written to the journal.
	Do(ctx context.Context, op Op) error
	// Undo reverts an operation before the commit. It must succeed whether the operation
	// ran completely, partly or not at all.
	Undo(ctx context.Context, op Op) error
	// Committed tells from the state of the storage whether the commit operation ran.
	Committed(ctx context.Context, op Op) (bool, error)
}

type deferredKey struct{}

// IsDeferred tells an Executor whether it runs in the recovery of a move or in a retry in the
// background, after the move returned, rather than in the move itself. The spaces of the move
// may have changed since it planned its operations: an Undo must not bring back what was
// changed in the meantime.
func IsDeferred(ctx context.Context) bool {
	v, _ := ctx.Value(deferredKey{}).(bool)
	return v
}

type committedAtKey struct{}

// CommittedAt tells an Executor when the move committed whose operations after the commit it runs.
func CommittedAt(ctx context.Context) time.Time {
	at, _ := ctx.Value(committedAtKey{}).(time.Time)
	return at
}

// SpaceLocker locks spaces exclusively and returns a function that unlocks them.
type SpaceLocker func(spaces []string) (func(), error)

// ErrTargetExists is returned, wrapped, by an operation that found its target in place and
// changed nothing. The engine does not undo such an operation, so that it keeps what the move
// did not create.
var ErrTargetExists = errors.New("movetx: the target of the operation exists")

const (
	retryDelay    = time.Second
	maxRetryDelay = 5 * time.Minute
)

// Engine runs moves with the journals in a directory.
type Engine struct {
	dir     string
	lockDir string
	ex      Executor
	log     *zerolog.Logger
	hook    atomic.Pointer[Hook]

	lockSpaces atomic.Pointer[SpaceLocker]

	retryDelay time.Duration
	ctx        context.Context
	cancel     context.CancelFunc
	retries    sync.WaitGroup

	pendingMu    sync.Mutex
	pendingMtime time.Time
	pendingNodes map[string]bool
}

// New returns an engine that keeps its journals in dir and their locks in lockDir.
func New(dir, lockDir string, ex Executor, log *zerolog.Logger) *Engine {
	if log == nil {
		nop := zerolog.Nop()
		log = &nop
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Engine{dir: dir, lockDir: lockDir, ex: ex, log: log, retryDelay: retryDelay, ctx: ctx, cancel: cancel}
}

// SetHook sets the hook that is called before each step.
func (e *Engine) SetHook(h Hook) {
	if h == nil {
		e.hook.Store(nil)
		return
	}
	e.hook.Store(&h)
}

// SetSpaceLocker sets the SpaceLocker the recovery and the retries in the background hold the
// spaces of a move with, so that nothing else changes them in the meantime.
func (e *Engine) SetSpaceLocker(l SpaceLocker) {
	if l == nil {
		e.lockSpaces.Store(nil)
		return
	}
	e.lockSpaces.Store(&l)
}

// RecoverEvery runs Recover every interval, until the engine is closed, so that the moves of a
// process that stopped are recovered also while no process starts.
func (e *Engine) RecoverEvery(interval time.Duration) {
	e.retries.Add(1)
	go func() {
		defer e.retries.Done()
		for {
			select {
			case <-e.ctx.Done():
				return
			case <-time.After(interval):
			}
			if err := e.Recover(e.ctx); err != nil {
				e.log.Error().Err(err).Msg("movetx: could not recover all moves that stopped in the middle, retrying later")
			}
		}
	}()
}

// Close stops the retries of the moves that failed after their commit, without waiting for
// them to succeed: the recovery completes them when the storage starts again.
func (e *Engine) Close() {
	e.cancel()
	e.retries.Wait()
}

func (e *Engine) path(id string) string { return filepath.Join(e.dir, id+".json") }

func (e *Engine) lockPath(id string) string { return filepath.Join(e.lockDir, id+".lock") }

func (e *Engine) lock(id string) (*flock.Flock, error) {
	if err := os.MkdirAll(e.lockDir, 0700); err != nil {
		return nil, err
	}
	l := flock.New(e.lockPath(id))
	if err := l.Lock(); err != nil {
		return nil, err
	}
	return l, nil
}

func (e *Engine) tryLock(id string) (*flock.Flock, bool, error) {
	if err := os.MkdirAll(e.lockDir, 0700); err != nil {
		return nil, false, err
	}
	l := flock.New(e.lockPath(id))
	ok, err := l.TryLock()
	if err != nil || !ok {
		return nil, false, err
	}
	return l, true, nil
}

func (e *Engine) unlock(l *flock.Flock, done bool) {
	if done {
		_ = os.Remove(l.Path())
	}
	_ = l.Unlock()
}

func (e *Engine) step() func(name string) error {
	step := 0
	return func(name string) error {
		defer func() { step++ }()
		h := e.hook.Load()
		if h == nil {
			return nil
		}
		return (*h)(step, name)
	}
}

func (e *Engine) write(j *Journal) error {
	if err := os.MkdirAll(e.dir, 0700); err != nil {
		return err
	}
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	tmp := e.path(j.ID) + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, e.path(j.ID)); err != nil {
		return err
	}
	return syncDir(e.dir)
}

// claimBlobs locks the blobs of a space against other moves that start to copy them, until the
// journal of the move is written, see writeClaim.
func (e *Engine) claimBlobs(space string) (func(), error) {
	l, err := e.lock("claims-" + space)
	if err != nil {
		return nil, fmt.Errorf("movetx: could not lock the blobs of a space: %w", err)
	}
	return func() { e.unlock(l, false) }, nil
}

// writeClaim writes the journal, unless another move that was not completed or undone changes
// one of the blobs that j copies. An undo deletes the copies, so it must be the only move that
// makes them: otherwise the undo of one move takes away the blobs of the other.
func (e *Engine) writeClaim(j *Journal) error {
	blobs := map[string]bool{}
	for _, op := range slices.Concat(j.Staged, j.Before) {
		if op.Blob != "" {
			blobs[op.Blob] = true
		}
	}
	if len(blobs) > 0 {
		for _, id := range e.Pending() {
			if id == j.ID {
				continue
			}
			other, err := e.read(id)
			if err != nil {
				continue
			}
			for _, op := range other.pendingOps() {
				if blobs[op.Blob] {
					return errtypes.Unavailable("a blob is changed by a move that is not finished yet")
				}
			}
		}
	}
	if err := e.write(j); err != nil {
		return fmt.Errorf("movetx: could not write the journal: %w", err)
	}
	return nil
}

func (e *Engine) register(j *Journal) error {
	var spaces []string
	for _, op := range j.Before {
		if op.Blob != "" {
			spaces = append(spaces, op.Space)
		}
	}
	slices.Sort(spaces)
	for _, space := range slices.Compact(spaces) {
		release, err := e.claimBlobs(space)
		if err != nil {
			return err
		}
		defer release()
	}
	return e.writeClaim(j)
}

func (e *Engine) remove(j *Journal) error {
	if err := os.Remove(e.path(j.ID)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return syncDir(e.dir)
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	// some file systems do not support syncing a directory, the journal is written anyway
	_ = d.Sync()
	return nil
}

// Run runs the move. It returns an error if the move did not happen, in which case the storage
// is as it was before. A failure after the commit is logged and retried in the background, the
// move counts as done.
func (e *Engine) Run(ctx context.Context, j *Journal) error {
	return e.RunStaged(ctx, j, nil)
}

// RunStaged runs the move like Run, continuing st, which it takes over. j.ID must be the id of
// st, and j.Staged the operations of st the move needs, see Stage.Has. The others are undone
// before the move starts.
func (e *Engine) RunStaged(ctx context.Context, j *Journal, st *Stage) error {
	var (
		l    *flock.Flock
		call func(name string) error
		err  error
	)
	if st != nil {
		if st.done {
			return errors.New("movetx: the stage was used already")
		}
		st.done = true
		if j.ID != st.j.ID {
			e.undoStaged(ctx, st.l, st.j)
			return errors.New("movetx: the journal does not continue the stage")
		}
		l, call = st.l, st.call
		used := map[string]bool{}
		for _, op := range j.Staged {
			used[op.key()] = true
		}
		var unused []Op
		for _, op := range st.j.Staged {
			if !used[op.key()] {
				unused = append(unused, op)
			}
		}
		if err := e.undo(ctx, unused); err != nil {
			e.log.Error().Err(err).Str("journal", j.ID).Msg("movetx: could not undo the staged operations a move does not need")
			return e.abort(ctx, l, &Journal{ID: j.ID, Spaces: j.Spaces, Staged: st.j.Staged}, 0, err)
		}
	} else {
		if j.ID == "" {
			j.ID = uuid.New().String()
		}
		if len(j.Staged) > 0 {
			return errors.New("movetx: a journal with staged operations needs its stage")
		}
		if l, err = e.lock(j.ID); err != nil {
			return fmt.Errorf("movetx: could not lock the journal: %w", err)
		}
		call = e.step()
	}
	if err := e.register(j); err != nil {
		if st != nil {
			return e.abort(ctx, l, &Journal{ID: j.ID, Spaces: j.Spaces, Staged: j.Staged}, 0, err)
		}
		e.unlock(l, true)
		return err
	}

	for i, op := range j.Before {
		err := call("prepare: " + op.Kind)
		if err == nil {
			err = e.ex.Do(ctx, op)
		}
		if errors.Is(err, ErrSimulatedCrash) {
			e.unlock(l, false)
			return err
		}
		if errors.Is(err, ErrTargetExists) {
			return e.abort(ctx, l, j, i, err)
		}
		if err != nil {
			return e.abort(ctx, l, j, i+1, err)
		}
	}

	err = call("commit: " + j.Commit.Kind)
	if err == nil {
		err = e.ex.Do(ctx, j.Commit)
	}
	if errors.Is(err, ErrSimulatedCrash) {
		e.unlock(l, false)
		return err
	}
	if err != nil {
		return e.abort(ctx, l, j, len(j.Before), err)
	}
	if err := call(FinishPrefix + "record the commit"); errors.Is(err, ErrSimulatedCrash) {
		e.unlock(l, false)
		return err
	}
	j.commit()
	if err := e.write(j); err != nil {
		e.log.Error().Err(err).Str("journal", j.ID).Msg("movetx: could not record the commit of a move")
	}

	return e.finish(ctx, l, j, call)
}

// Finish runs the operations after the commit of a change that is committed already, such as a
// move on disk, past the storage. j must have no operations before the commit.
func (e *Engine) Finish(ctx context.Context, j *Journal) error {
	if len(j.Before) > 0 {
		return errors.New("movetx: a committed change has no operations before the commit")
	}
	if j.ID == "" {
		j.ID = uuid.New().String()
	}
	j.commit()
	l, err := e.lock(j.ID)
	if err != nil {
		return fmt.Errorf("movetx: could not lock the journal: %w", err)
	}
	if err := e.write(j); err != nil {
		e.unlock(l, true)
		return fmt.Errorf("movetx: could not write the journal: %w", err)
	}
	return e.finish(ctx, l, j, e.step())
}

func (e *Engine) finish(ctx context.Context, l *flock.Flock, j *Journal, call func(name string) error) error {
	ctx = context.WithValue(ctx, committedAtKey{}, j.CommittedAt)
	for i := j.Done; i < len(j.After); i++ {
		op := j.After[i]
		err := call(FinishPrefix + op.Kind)
		if err == nil {
			err = e.ex.Do(ctx, op)
		}
		if err == nil {
			err = call(FinishPrefix + "record " + op.Kind)
		}
		if errors.Is(err, ErrSimulatedCrash) {
			e.unlock(l, false)
			return err
		}
		if err != nil {
			e.log.Error().Err(err).Str("journal", j.ID).Str("op", op.String()).Msg("movetx: could not finish a move, retrying in the background")
			e.retry(l, j)
			return nil
		}
		j.Done = i + 1
		if err := e.write(j); err != nil {
			e.log.Error().Err(err).Str("journal", j.ID).Msg("movetx: could not record the progress of a move")
		}
	}
	if err := e.remove(j); err != nil {
		e.log.Error().Err(err).Str("journal", j.ID).Msg("movetx: could not remove the journal of a completed move")
	}
	e.unlock(l, true)
	return nil
}

// retry completes or undoes the move of j in the background, holding its lock l, until it
// succeeds or the engine is closed.
func (e *Engine) retry(l *flock.Flock, j *Journal) {
	e.retries.Add(1)
	go func() {
		defer e.retries.Done()
		delay := e.retryDelay
		for {
			select {
			case <-e.ctx.Done():
				e.unlock(l, false)
				return
			case <-time.After(delay):
			}
			err := e.resume(context.WithValue(e.ctx, deferredKey{}, true), j)
			if err == nil {
				e.unlock(l, true)
				return
			}
			e.log.Error().Err(err).Str("journal", j.ID).Dur("delay", delay).Msg("movetx: could not recover a move, retrying")
			delay = min(delay*2, maxRetryDelay)
		}
	}()
}

func (e *Engine) abort(ctx context.Context, l *flock.Flock, j *Journal, n int, cause error) error {
	if n < len(j.Before) {
		j.Before = j.Before[:n]
		if err := e.write(j); err != nil {
			e.log.Error().Err(err).Str("journal", j.ID).Msg("movetx: could not record how far a failed move got")
		}
	}
	if err := e.undo(ctx, append(append([]Op{}, j.Staged...), j.Before[:n]...)); err != nil {
		e.log.Error().Err(err).Str("journal", j.ID).Msg("movetx: could not undo a failed move, retrying in the background")
		e.retry(l, j)
		return errors.Join(cause, err)
	}
	if err := e.remove(j); err != nil {
		e.log.Error().Err(err).Str("journal", j.ID).Msg("movetx: could not remove the journal of an undone move")
	}
	e.unlock(l, true)
	return cause
}

func (e *Engine) undo(ctx context.Context, ops []Op) error {
	var errs []error
	for i := len(ops) - 1; i >= 0; i-- {
		if err := e.ex.Undo(ctx, ops[i]); err != nil {
			errs = append(errs, fmt.Errorf("undoing %s: %w", ops[i], err))
		}
	}
	return errors.Join(errs...)
}

// Pending lists the ids of the moves that were not completed or undone.
func (e *Engine) Pending() []string {
	entries, err := os.ReadDir(e.dir)
	if err != nil {
		return nil
	}
	ids := []string{}
	for _, entry := range entries {
		if name, ok := strings.CutSuffix(entry.Name(), ".json"); ok {
			ids = append(ids, name)
		}
	}
	return ids
}

// PendingNodes returns the ids of the nodes that the moves that were not completed or undone
// change.
func (e *Engine) PendingNodes() map[string]bool {
	return e.nodesOfPending("")
}

func (e *Engine) nodesOfPending(skip string) map[string]bool {
	nodes := map[string]bool{}
	for _, id := range e.Pending() {
		if id == skip {
			continue
		}
		j, err := e.read(id)
		if err != nil {
			continue
		}
		for _, op := range j.pendingOps() {
			if op.Node != "" {
				nodes[op.Node] = true
			}
		}
	}
	return nodes
}

// pendingCacheAge is how old the last change of the journals must be for Holds to keep what it
// read, as a newer change may have the same modification time as one after it
const pendingCacheAge = time.Second

// Holds tells whether a move that was not completed or undone yet changes one of the nodes.
func (e *Engine) Holds(nodeIDs ...string) bool {
	pending := e.cachedPendingNodes()
	for _, id := range nodeIDs {
		if pending[id] {
			return true
		}
	}
	return false
}

// HoldsBesides is Holds without the move that continues st.
func (e *Engine) HoldsBesides(st *Stage, nodeIDs ...string) bool {
	if st == nil {
		return e.Holds(nodeIDs...)
	}
	pending := e.nodesOfPending(st.ID())
	for _, id := range nodeIDs {
		if pending[id] {
			return true
		}
	}
	return false
}

func (e *Engine) cachedPendingNodes() map[string]bool {
	fi, err := os.Stat(e.dir)
	if err != nil {
		return nil
	}
	e.pendingMu.Lock()
	defer e.pendingMu.Unlock()
	if e.pendingNodes != nil && fi.ModTime().Equal(e.pendingMtime) {
		return e.pendingNodes
	}
	nodes := e.PendingNodes()
	if time.Since(fi.ModTime()) > pendingCacheAge {
		e.pendingMtime, e.pendingNodes = fi.ModTime(), nodes
	} else {
		e.pendingNodes = nil
	}
	return nodes
}

func (e *Engine) read(id string) (*Journal, error) {
	b, err := os.ReadFile(e.path(id))
	if err != nil {
		return nil, err
	}
	j := &Journal{}
	if err := json.Unmarshal(b, j); err != nil {
		return nil, fmt.Errorf("movetx: journal %s: %w", id, err)
	}
	return j, nil
}

// Recover completes or undoes the moves that stopped in the middle, depending on whether they
// committed. It leaves alone the moves another process is running. A move it cannot recover
// keeps its journal and is tried again at the next start.
func (e *Engine) Recover(ctx context.Context) error {
	var errs []error
	for _, id := range e.Pending() {
		l, ok, err := e.tryLock(id)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !ok {
			continue
		}
		j, err := e.read(id)
		if errors.Is(err, fs.ErrNotExist) {
			e.unlock(l, true)
			continue
		}
		if err == nil {
			err = e.resume(context.WithValue(ctx, deferredKey{}, true), j)
		}
		if err != nil {
			e.log.Error().Err(err).Str("journal", id).Msg("movetx: could not recover a move")
			errs = append(errs, err)
			e.unlock(l, false)
			continue
		}
		e.unlock(l, true)
	}
	if tmps, err := filepath.Glob(filepath.Join(e.dir, "*.json.tmp")); err == nil {
		for _, tmp := range tmps {
			e.removeStale(tmp)
		}
	}
	return errors.Join(errs...)
}

// removeStale removes a file that a process left behind when it stopped while it wrote a
// journal, but not the one of a move that is running
func (e *Engine) removeStale(tmp string) {
	id := strings.TrimSuffix(filepath.Base(tmp), ".json.tmp")
	l, ok, err := e.tryLock(id)
	if err != nil || !ok {
		return
	}
	_ = os.Remove(tmp)
	_, err = os.Lstat(e.path(id))
	e.unlock(l, errors.Is(err, fs.ErrNotExist))
}

func (e *Engine) resume(ctx context.Context, j *Journal) error {
	if l := e.lockSpaces.Load(); l != nil && len(j.Spaces) > 0 {
		unlock, err := (*l)(j.Spaces)
		if err != nil {
			return fmt.Errorf("locking the spaces of the move: %w", err)
		}
		defer unlock()
	}
	committed := j.Committed
	if !committed && j.Commit.Kind != "" {
		var err error
		if committed, err = e.ex.Committed(ctx, j.Commit); err != nil {
			return err
		}
	}
	if !committed {
		if err := e.undo(ctx, append(append([]Op{}, j.Staged...), j.Before...)); err != nil {
			return err
		}
		e.log.Info().Str("journal", j.ID).Msg("movetx: undid a move that did not commit")
		return e.remove(j)
	}
	if !j.Committed {
		j.commit()
		if err := e.write(j); err != nil {
			return err
		}
	}
	ctx = context.WithValue(ctx, committedAtKey{}, j.CommittedAt)
	for i := j.Done; i < len(j.After); i++ {
		if err := e.ex.Do(ctx, j.After[i]); err != nil {
			return fmt.Errorf("finishing %s: %w", j.After[i], err)
		}
		j.Done = i + 1
		if err := e.write(j); err != nil {
			return err
		}
	}
	e.log.Info().Str("journal", j.ID).Msg("movetx: completed a move that committed")
	return e.remove(j)
}

// Stage is the start of a move, the operations that run before the spaces of the move are
// locked, e.g. copying the blobs into another space, which may take long and cannot change
// what other changes of the spaces see. See Engine.Stage.
type Stage struct {
	e    *Engine
	j    *Journal
	l    *flock.Flock
	call func(name string) error
	done bool
}

// Stage runs the operations plan returns ahead of a move out of the space and returns the move to
// continue with RunStaged, or to Discard, or nil if there are none. No other move starts to copy
// blobs of the space while plan runs, so that it sees all that finished before. An operation that
// finds its target in place is left out. If an operation fails, the ones that ran are undone. The
// stage is journaled, so the recovery undoes it if the process stops before the move commits.
func (e *Engine) Stage(ctx context.Context, space string, plan func() ([]Op, error)) (*Stage, error) {
	release, err := e.claimBlobs(space)
	if err != nil {
		return nil, err
	}
	release = sync.OnceFunc(release)
	defer release()
	ops, err := plan()
	if err != nil || len(ops) == 0 {
		return nil, err
	}
	j := &Journal{ID: uuid.New().String(), Staged: ops}
	l, err := e.lock(j.ID)
	if err != nil {
		return nil, fmt.Errorf("movetx: could not lock the journal: %w", err)
	}
	if err := e.writeClaim(j); err != nil {
		e.unlock(l, true)
		return nil, err
	}
	release()
	call := e.step()
	done := make([]Op, 0, len(ops))
	for i, op := range ops {
		err := call("stage: " + op.Kind)
		if err == nil {
			err = e.ex.Do(ctx, op)
		}
		switch {
		case errors.Is(err, ErrSimulatedCrash):
			e.unlock(l, false)
			return nil, err
		case errors.Is(err, ErrTargetExists):
			j.Staged = append(append([]Op{}, done...), ops[i+1:]...)
			if err := e.write(j); err != nil {
				e.undoStaged(ctx, l, &Journal{ID: j.ID, Staged: done})
				return nil, fmt.Errorf("movetx: could not write the journal: %w", err)
			}
		case err != nil:
			j.Staged = append(append([]Op{}, done...), op)
			e.undoStaged(ctx, l, j)
			return nil, err
		default:
			done = append(done, op)
		}
	}
	j.Staged = done
	return &Stage{e: e, j: j, l: l, call: call}, nil
}

// ID is the id of the move, the journal continuing the stage must have it
func (st *Stage) ID() string { return st.j.ID }

// Has tells whether the stage ran the operation
func (st *Stage) Has(op Op) bool {
	for _, staged := range st.j.Staged {
		if staged.key() == op.key() {
			return true
		}
	}
	return false
}

// Discard undoes the stage, unless RunStaged took it over.
func (st *Stage) Discard(ctx context.Context) {
	if st == nil || st.done {
		return
	}
	st.done = true
	st.e.undoStaged(ctx, st.l, st.j)
}

func (e *Engine) undoStaged(ctx context.Context, l *flock.Flock, j *Journal) {
	if err := e.undo(ctx, j.Staged); err != nil {
		e.log.Error().Err(err).Str("journal", j.ID).Msg("movetx: could not undo the staged operations of a move, retrying in the background")
		e.retry(l, j)
		return
	}
	if err := e.remove(j); err != nil {
		e.log.Error().Err(err).Str("journal", j.ID).Msg("movetx: could not remove the journal of an undone move")
	}
	e.unlock(l, true)
}

type stageKey struct{}

// ContextWithStage returns a context that hands st to the move that continues it.
func ContextWithStage(ctx context.Context, st *Stage) context.Context {
	return context.WithValue(ctx, stageKey{}, st)
}

// StageFromContext returns the stage ContextWithStage added, if any.
func StageFromContext(ctx context.Context) *Stage {
	st, _ := ctx.Value(stageKey{}).(*Stage)
	return st
}
