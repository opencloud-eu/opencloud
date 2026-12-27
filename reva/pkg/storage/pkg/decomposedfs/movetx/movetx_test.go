// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package movetx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
)

type fakeExecutor struct {
	mu             sync.Mutex
	done           []string
	undone         []string
	deferredUndone []string
	fail           map[string]error
	committed      bool
	committedAt    []time.Time
}

func (f *fakeExecutor) Do(ctx context.Context, op Op) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if at := CommittedAt(ctx); !at.IsZero() {
		f.committedAt = append(f.committedAt, at)
	}
	if err := f.fail[op.Kind]; err != nil {
		return err
	}
	f.done = append(f.done, op.Kind)
	return nil
}

func (f *fakeExecutor) Undo(ctx context.Context, op Op) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.undone = append(f.undone, op.Kind)
	if IsDeferred(ctx) {
		f.deferredUndone = append(f.deferredUndone, op.Kind)
	}
	return nil
}

func (f *fakeExecutor) Committed(context.Context, Op) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.committed, nil
}

func (f *fakeExecutor) setFail(kind string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail[kind] = err
}

func (f *fakeExecutor) state() (done, undone []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.done...), append([]string{}, f.undone...)
}

func newEngine(t *testing.T, ex Executor) (*Engine, string) {
	root := t.TempDir()
	e := New(filepath.Join(root, "moves"), filepath.Join(root, "locks"), ex, nil)
	e.retryDelay = 10 * time.Millisecond
	t.Cleanup(e.Close)
	return e, root
}

func ops(ops ...Op) func() ([]Op, error) {
	return func() ([]Op, error) { return ops, nil }
}

func journal() *Journal {
	return &Journal{
		Before: []Op{{Kind: "copy-a"}, {Kind: "copy-b"}},
		Commit: Op{Kind: "commit", Node: "n1"},
		After:  []Op{{Kind: "cleanup-a"}, {Kind: "cleanup-b", Node: "n1"}},
	}
}

func TestRecoverNeverUndoesACommittedMove(t *testing.T) {
	ex := &fakeExecutor{fail: map[string]error{"cleanup-b": errors.New("boom")}}
	e, root := newEngine(t, ex)

	require.NoError(t, e.Run(context.Background(), journal()))
	e.Close()
	require.Len(t, e.Pending(), 1)

	ex.setFail("cleanup-b", nil)
	ex.committed = false
	restarted := New(filepath.Join(root, "moves"), filepath.Join(root, "locks"), ex, nil)
	require.NoError(t, restarted.Recover(context.Background()))

	done, undone := ex.state()
	require.Empty(t, undone)
	require.Equal(t, []string{"copy-a", "copy-b", "commit", "cleanup-a", "cleanup-b"}, done)
	require.Empty(t, restarted.Pending())
}

func TestFailedFinishIsRetriedInTheBackground(t *testing.T) {
	ex := &fakeExecutor{fail: map[string]error{"cleanup-b": errors.New("boom")}}
	e, _ := newEngine(t, ex)

	require.NoError(t, e.Run(context.Background(), journal()))
	require.True(t, e.Holds("n1"))

	ex.setFail("cleanup-b", nil)
	require.Eventually(t, func() bool { return len(e.Pending()) == 0 }, 5*time.Second, 10*time.Millisecond)
	done, undone := ex.state()
	require.Empty(t, undone)
	require.Equal(t, []string{"copy-a", "copy-b", "commit", "cleanup-a", "cleanup-b"}, done)
	require.False(t, e.Holds("n1"))
}

func TestRecoverLeavesTheMovesOfOtherProcessesAlone(t *testing.T) {
	ex := &fakeExecutor{fail: map[string]error{"cleanup-b": errors.New("boom")}}
	e, root := newEngine(t, ex)
	e.retryDelay = time.Hour

	require.NoError(t, e.Run(context.Background(), journal()))

	other := &fakeExecutor{fail: map[string]error{}}
	second := New(filepath.Join(root, "moves"), filepath.Join(root, "locks"), other, nil)
	require.NoError(t, second.Recover(context.Background()))

	done, undone := other.state()
	require.Empty(t, done)
	require.Empty(t, undone)
	require.Len(t, second.Pending(), 1)
}

func TestAnOperationThatFindsItsTargetIsNotUndone(t *testing.T) {
	ex := &fakeExecutor{fail: map[string]error{"copy-b": fmt.Errorf("x: %w", ErrTargetExists)}}
	e, _ := newEngine(t, ex)

	err := e.Run(context.Background(), journal())
	require.ErrorIs(t, err, ErrTargetExists)
	_, undone := ex.state()
	require.Equal(t, []string{"copy-a"}, undone)
	require.Empty(t, e.Pending())
}

func TestSpaceLocksTimeOut(t *testing.T) {
	l := NewSpaceLocks(t.TempDir(), 50*time.Millisecond)
	unlock, err := l.Lock([]string{"a"}, nil)
	require.NoError(t, err)
	defer func() { _ = unlock() }()

	_, err = l.Lock(nil, []string{"a"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "unavailable")
}

func TestAWaitingExclusiveLockKeepsNewSharedOnesOut(t *testing.T) {
	dir := t.TempDir()
	l := NewSpaceLocks(dir, 5*time.Second)
	unlockShared, err := l.Lock(nil, []string{"a"})
	require.NoError(t, err)

	exclusive := make(chan func() error)
	go func() {
		unlock, err := l.Lock([]string{"a"}, nil)
		if err != nil {
			close(exclusive)
			return
		}
		exclusive <- unlock
	}()
	time.Sleep(100 * time.Millisecond)

	short := NewSpaceLocks(dir, 100*time.Millisecond)
	_, err = short.Lock(nil, []string{"a"})
	require.Error(t, err, "a new shared lock got in before the waiting exclusive one")

	require.NoError(t, unlockShared())
	unlock, ok := <-exclusive
	require.True(t, ok)
	require.NoError(t, unlock())
}

func TestRunContinuesAStage(t *testing.T) {
	ex := &fakeExecutor{fail: map[string]error{}}
	e, _ := newEngine(t, ex)

	st, err := e.Stage(context.Background(), "space", ops([]Op{{Kind: "stage-a"}, {Kind: "stage-b"}}...))
	require.NoError(t, err)
	require.True(t, st.Has(Op{Kind: "stage-a"}))
	require.Len(t, e.Pending(), 1)

	j := journal()
	j.ID = st.ID()
	j.Staged = []Op{{Kind: "stage-a"}}
	require.NoError(t, e.RunStaged(context.Background(), j, st))
	st.Discard(context.Background())

	done, undone := ex.state()
	require.Equal(t, []string{"stage-a", "stage-b", "copy-a", "copy-b", "commit", "cleanup-a", "cleanup-b"}, done)
	require.Equal(t, []string{"stage-b"}, undone)
	require.Empty(t, e.Pending())
}

func TestAFailedMoveUndoesItsStage(t *testing.T) {
	ex := &fakeExecutor{fail: map[string]error{"copy-b": errors.New("boom")}}
	e, _ := newEngine(t, ex)

	st, err := e.Stage(context.Background(), "space", ops([]Op{{Kind: "stage-a"}}...))
	require.NoError(t, err)
	j := journal()
	j.ID = st.ID()
	j.Staged = []Op{{Kind: "stage-a"}}
	require.Error(t, e.RunStaged(context.Background(), j, st))

	_, undone := ex.state()
	require.Equal(t, []string{"copy-b", "copy-a", "stage-a"}, undone)
	require.Empty(t, e.Pending())
}

func TestDiscardUndoesAStage(t *testing.T) {
	ex := &fakeExecutor{fail: map[string]error{}}
	e, _ := newEngine(t, ex)

	st, err := e.Stage(context.Background(), "space", ops([]Op{{Kind: "stage-a"}, {Kind: "stage-b"}}...))
	require.NoError(t, err)
	st.Discard(context.Background())

	_, undone := ex.state()
	require.Equal(t, []string{"stage-b", "stage-a"}, undone)
	require.Empty(t, e.Pending())
}

func TestAStageLeavesOutWhatIsThereAndUndoesAFailure(t *testing.T) {
	ex := &fakeExecutor{fail: map[string]error{
		"stage-b": fmt.Errorf("x: %w", ErrTargetExists),
		"stage-c": errors.New("boom"),
	}}
	e, _ := newEngine(t, ex)

	_, err := e.Stage(context.Background(), "space", ops([]Op{{Kind: "stage-a"}, {Kind: "stage-b"}, {Kind: "stage-c"}}...))
	require.Error(t, err)

	_, undone := ex.state()
	require.Equal(t, []string{"stage-c", "stage-a"}, undone)
	require.Empty(t, e.Pending())
}

func TestRecoverUndoesTheStageOfAStoppedProcess(t *testing.T) {
	ex := &fakeExecutor{fail: map[string]error{}}
	e, root := newEngine(t, ex)
	e.SetHook(func(step int, _ string) error {
		if step == 1 {
			return ErrSimulatedCrash
		}
		return nil
	})

	_, err := e.Stage(context.Background(), "space", ops([]Op{{Kind: "stage-a"}, {Kind: "stage-b"}}...))
	require.ErrorIs(t, err, ErrSimulatedCrash)
	require.Len(t, e.Pending(), 1)

	restarted := New(filepath.Join(root, "moves"), filepath.Join(root, "locks"), ex, nil)
	require.NoError(t, restarted.Recover(context.Background()))

	ex.mu.Lock()
	defer ex.mu.Unlock()
	require.Equal(t, []string{"stage-b", "stage-a"}, ex.deferredUndone)
	require.Empty(t, restarted.Pending())
}

func TestOnlyALaterUndoIsDeferred(t *testing.T) {
	ex := &fakeExecutor{fail: map[string]error{"commit": errors.New("boom")}}
	e, root := newEngine(t, ex)

	require.Error(t, e.Run(context.Background(), journal()))
	ex.mu.Lock()
	require.Equal(t, []string{"copy-b", "copy-a"}, ex.undone)
	require.Empty(t, ex.deferredUndone)
	ex.undone = nil
	ex.mu.Unlock()

	e.SetHook(func(_ int, name string) error {
		if name == "commit: commit" {
			return ErrSimulatedCrash
		}
		return nil
	})
	require.ErrorIs(t, e.Run(context.Background(), journal()), ErrSimulatedCrash)
	restarted := New(filepath.Join(root, "moves"), filepath.Join(root, "locks"), ex, nil)
	require.NoError(t, restarted.Recover(context.Background()))

	ex.mu.Lock()
	defer ex.mu.Unlock()
	require.Equal(t, []string{"copy-b", "copy-a"}, ex.deferredUndone)
}

func TestRecoverLocksTheSpacesOfAMove(t *testing.T) {
	ex := &fakeExecutor{fail: map[string]error{}}
	e, root := newEngine(t, ex)
	e.SetHook(func(_ int, name string) error {
		if name == "commit: commit" {
			return ErrSimulatedCrash
		}
		return nil
	})
	j := journal()
	j.Spaces = []string{"space-a", "space-b"}
	require.ErrorIs(t, e.Run(context.Background(), j), ErrSimulatedCrash)

	restarted := New(filepath.Join(root, "moves"), filepath.Join(root, "locks"), ex, nil)
	var locked []string
	restarted.SetSpaceLocker(func(spaces []string) (func(), error) {
		locked = append(locked, spaces...)
		return func() {}, nil
	})
	require.NoError(t, restarted.Recover(context.Background()))
	require.Equal(t, []string{"space-a", "space-b"}, locked)

	busy := New(filepath.Join(root, "moves"), filepath.Join(root, "locks"), ex, nil)
	require.ErrorIs(t, e.Run(context.Background(), j), ErrSimulatedCrash)
	busy.SetSpaceLocker(func([]string) (func(), error) { return nil, errors.New("busy") })
	require.Error(t, busy.Recover(context.Background()))
	require.Len(t, busy.Pending(), 1, "a move whose spaces could not be locked is recovered later")
}

func TestRecoverEveryRecoversWhileRunning(t *testing.T) {
	ex := &fakeExecutor{fail: map[string]error{}}
	e, root := newEngine(t, ex)
	e.SetHook(func(_ int, name string) error {
		if name == "commit: commit" {
			return ErrSimulatedCrash
		}
		return nil
	})
	require.ErrorIs(t, e.Run(context.Background(), journal()), ErrSimulatedCrash)

	running := New(filepath.Join(root, "moves"), filepath.Join(root, "locks"), ex, nil)
	t.Cleanup(running.Close)
	running.RecoverEvery(10 * time.Millisecond)
	require.Eventually(t, func() bool { return len(running.Pending()) == 0 }, 5*time.Second, 10*time.Millisecond)
}

func TestHoldsSeesEveryChangeOfTheJournals(t *testing.T) {
	ex := &fakeExecutor{fail: map[string]error{}}
	e, root := newEngine(t, ex)
	require.False(t, e.Holds("n1"))

	e.SetHook(func(_ int, name string) error {
		if name == "commit: commit" {
			return ErrSimulatedCrash
		}
		return nil
	})
	require.ErrorIs(t, e.Run(context.Background(), journal()), ErrSimulatedCrash)
	require.True(t, e.Holds("n1"))

	dir := filepath.Join(root, "moves")
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(dir, old, old))
	require.True(t, e.Holds("n1"))
	require.True(t, e.Holds("n1"), "from the cache")

	require.NoError(t, e.Recover(context.Background()))
	require.False(t, e.Holds("n1"))
}

func TestRecoverKeepsTheFilesOfAJournalBeingWritten(t *testing.T) {
	ex := &fakeExecutor{fail: map[string]error{}}
	e, root := newEngine(t, ex)
	dir := filepath.Join(root, "moves")
	require.NoError(t, os.MkdirAll(dir, 0700))
	l, err := e.lock("running")
	require.NoError(t, err)
	running, stale := filepath.Join(dir, "running.json.tmp"), filepath.Join(dir, "stale.json.tmp")
	for _, f := range []string{running, stale} {
		require.NoError(t, os.WriteFile(f, []byte("{"), 0600))
	}

	second := New(dir, filepath.Join(root, "locks"), ex, nil)
	require.NoError(t, second.Recover(context.Background()))
	require.FileExists(t, running)
	require.NoFileExists(t, stale)

	e.unlock(l, true)
	require.NoError(t, second.Recover(context.Background()))
	require.NoFileExists(t, running)
}

func TestAStageOfTheBlobsOfAnotherMoveIsRefused(t *testing.T) {
	ex := &fakeExecutor{fail: map[string]error{}}
	e, _ := newEngine(t, ex)
	st, err := e.Stage(context.Background(), "a", ops(Op{Kind: "copy", Space: "a", To: "b", Node: "folder", Blob: "blob"}))
	require.NoError(t, err)

	same := Op{Kind: "copy", Space: "a", To: "b", Node: "file", Blob: "blob"}
	_, err = e.Stage(context.Background(), "a", ops(same))
	require.ErrorAs(t, err, new(errtypes.Unavailable))
	j := journal()
	j.Before = append(j.Before, same)
	require.ErrorAs(t, e.Run(context.Background(), j), new(errtypes.Unavailable))
	_, undone := ex.state()
	require.Empty(t, undone)
	require.Equal(t, []string{st.ID()}, e.Pending())

	st.Discard(context.Background())
	again, err := e.Stage(context.Background(), "a", ops(same))
	require.NoError(t, err)
	again.Discard(context.Background())
}

func TestACommittedMoveOnlyHoldsWhatItStillChanges(t *testing.T) {
	ex := &fakeExecutor{fail: map[string]error{"publish": errors.New("boom")}}
	e, _ := newEngine(t, ex)
	e.retryDelay = time.Hour
	j := journal()
	j.After = []Op{{Kind: "remove", Node: "n1", Blob: "blob"}, {Kind: "publish"}}
	require.NoError(t, e.Run(context.Background(), j))

	require.Len(t, e.Pending(), 1)
	require.False(t, e.Holds("n1"))
	st, err := e.Stage(context.Background(), "a", ops(Op{Kind: "copy", Space: "a", To: "b", Blob: "blob"}))
	require.NoError(t, err)
	st.Discard(context.Background())
}

func TestTheRecoveryKeepsTheTimeOfTheCommit(t *testing.T) {
	ex := &fakeExecutor{fail: map[string]error{}}
	e, root := newEngine(t, ex)
	e.SetHook(func(_ int, name string) error {
		if name == FinishPrefix+"cleanup-b" {
			return ErrSimulatedCrash
		}
		return nil
	})
	before := time.Now()
	require.ErrorIs(t, e.Run(context.Background(), journal()), ErrSimulatedCrash)
	after := time.Now()

	time.Sleep(10 * time.Millisecond)
	restarted := New(filepath.Join(root, "moves"), filepath.Join(root, "locks"), ex, nil)
	require.NoError(t, restarted.Recover(context.Background()))
	ex.mu.Lock()
	defer ex.mu.Unlock()
	require.Len(t, ex.committedAt, 2)
	require.True(t, ex.committedAt[0].Equal(ex.committedAt[1]))
	require.False(t, ex.committedAt[0].Before(before))
	require.False(t, ex.committedAt[0].After(after))
}
