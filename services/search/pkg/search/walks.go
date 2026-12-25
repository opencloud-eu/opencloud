package search

import (
	"slices"
	"sync"
)

// runningWalks remembers the items trashed in a space while a walk of that
// space runs. The walk may have read such an item before it was trashed, and
// its push then indexes it as live again, or for the first time when the item
// was too new for the index to hold it. The walk trashes them again after its
// push. The zero value is ready to use.
type runningWalks struct {
	mu      sync.Mutex
	bySpace map[string][]*spaceWalk
}

type spaceWalk struct {
	trashed map[string]struct{} // resource IDs, guarded by runningWalks.mu
}

// start registers a walk of the space, end returns what was trashed meanwhile
func (r *runningWalks) start(space string) *spaceWalk {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.bySpace == nil {
		r.bySpace = map[string][]*spaceWalk{}
	}
	w := &spaceWalk{trashed: map[string]struct{}{}}
	r.bySpace[space] = append(r.bySpace[space], w)
	return w
}

// end unregisters the walk and returns the IDs trashed in its space since it started
func (r *runningWalks) end(space string, w *spaceWalk) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	walks := slices.DeleteFunc(r.bySpace[space], func(o *spaceWalk) bool { return o == w })
	if len(walks) == 0 {
		delete(r.bySpace, space)
	} else {
		r.bySpace[space] = walks
	}
	ids := make([]string, 0, len(w.trashed))
	for id := range w.trashed {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// trashed records the item for every walk of the space and reports whether one runs
func (r *runningWalks) trashed(space, id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, w := range r.bySpace[space] {
		w.trashed[id] = struct{}{}
	}
	return len(r.bySpace[space]) > 0
}

// restored forgets the item: the walks must not trash it again
func (r *runningWalks) restored(space, id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, w := range r.bySpace[space] {
		delete(w.trashed, id)
	}
}
