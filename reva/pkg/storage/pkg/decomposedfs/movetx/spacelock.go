// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package movetx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/gofrs/flock"

	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
)

// DefaultSpaceLockTimeout is how long SpaceLocks wait for the locks of the spaces by default.
const DefaultSpaceLockTimeout = time.Minute

const spaceLockRetryDelay = 10 * time.Millisecond

// RecoveryInterval is how often the moves that stopped in the middle are recovered
const RecoveryInterval = time.Minute

// SpaceLocksDir is the directory of the SpaceLocks of the storage at root
func SpaceLocksDir(root string) string {
	return filepath.Join(root, "locks", "spaces")
}

// ExclusiveSpaceLocker returns a SpaceLocker that locks the spaces exclusively with l
func ExclusiveSpaceLocker(l *SpaceLocks) SpaceLocker {
	return func(spaces []string) (func(), error) {
		unlock, err := l.Lock(spaces, nil)
		if err != nil {
			return nil, err
		}
		return func() { _ = unlock() }, nil
	}
}

// SpaceLocks are locks on whole spaces, shared between the processes that use the same
// storage. A move into another space copies the moved nodes before it commits, so nothing
// may change them in the meantime: it locks the source space exclusively, while all other
// changes to a space hold a shared lock on it.
//
// Each space also has a gate, which a caller holds while it waits for the lock of the space,
// so that one waiting for an exclusive lock keeps new shared ones out until it got it.
type SpaceLocks struct {
	dir     string
	timeout time.Duration
}

// NewSpaceLocks keeps the lock files in dir. Lock gives up after timeout.
func NewSpaceLocks(dir string, timeout time.Duration) *SpaceLocks {
	return &SpaceLocks{dir: dir, timeout: timeout}
}

// Lock takes the locks on the spaces, exclusive ones on the spaces in exclusive and shared ones
// on the others, in the order of the ids of the spaces, so that two callers cannot wait for
// each other. It returns a function that releases them, or errtypes.Unavailable if it could not
// get them in time.
func (l *SpaceLocks) Lock(exclusive []string, shared []string) (func() error, error) {
	modes := map[string]bool{}
	for _, id := range shared {
		if id != "" {
			modes[id] = false
		}
	}
	for _, id := range exclusive {
		if id != "" {
			modes[id] = true
		}
	}
	ids := make([]string, 0, len(modes))
	for id := range modes {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	if err := os.MkdirAll(l.dir, 0700); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), l.timeout)
	defer cancel()

	var locks []*flock.Flock
	unlock := func() error {
		var errs []error
		for i := len(locks) - 1; i >= 0; i-- {
			errs = append(errs, locks[i].Unlock())
		}
		return errors.Join(errs...)
	}
	for _, id := range ids {
		lock, err := l.lockSpace(ctx, id, modes[id])
		if err != nil {
			_ = unlock()
			return nil, err
		}
		locks = append(locks, lock)
	}
	return unlock, nil
}

func (l *SpaceLocks) lockSpace(ctx context.Context, id string, exclusive bool) (*flock.Flock, error) {
	gate := flock.New(filepath.Join(l.dir, id+".gate"))
	ok, err := gate.TryLockContext(ctx, spaceLockRetryDelay)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return nil, err
	}
	if !ok {
		return nil, errtypes.Unavailable("timed out waiting for the lock of space " + id)
	}
	defer func() { _ = gate.Unlock() }()

	lock := flock.New(filepath.Join(l.dir, id+".lock"))
	if exclusive {
		ok, err = lock.TryLockContext(ctx, spaceLockRetryDelay)
	} else {
		ok, err = lock.TryRLockContext(ctx, spaceLockRetryDelay)
	}
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return nil, err
	}
	if !ok {
		return nil, errtypes.Unavailable("timed out waiting for the lock of space " + id)
	}
	return lock, nil
}
