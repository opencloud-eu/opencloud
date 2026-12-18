package search

import (
	"maps"
	"slices"
	"sync"
)

// runningWalks remembers the items trashed in a space, or whose tags or
// favorites changed, while a walk of that space runs. The walk may have read
// such an item before the change, and its push then writes the old state over
// it: a trashed item is indexed as live again, or for the first time when it
// was too new for the index to hold it, and new tags or favorites are lost.
// The walk applies the changes again after its push. The zero value is ready
// to use.
type runningWalks struct {
	mu      sync.Mutex
	bySpace map[string][]*spaceWalk
}

type spaceWalk struct {
	// resource IDs, guarded by runningWalks.mu
	trashed         map[string]struct{}
	metadataChanged map[string]struct{}
}

// walkChanges holds the IDs of the items changed in a space during a walk, sorted
type walkChanges struct {
	trashed         []string
	metadataChanged []string
}

// start registers a walk of the space, end returns what changed meanwhile
func (r *runningWalks) start(space string) *spaceWalk {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.bySpace == nil {
		r.bySpace = map[string][]*spaceWalk{}
	}
	w := &spaceWalk{trashed: map[string]struct{}{}, metadataChanged: map[string]struct{}{}}
	r.bySpace[space] = append(r.bySpace[space], w)
	return w
}

// end unregisters the walk and returns the items changed in its space since it started
func (r *runningWalks) end(space string, w *spaceWalk) walkChanges {
	r.mu.Lock()
	defer r.mu.Unlock()
	walks := slices.DeleteFunc(r.bySpace[space], func(o *spaceWalk) bool { return o == w })
	if len(walks) == 0 {
		delete(r.bySpace, space)
	} else {
		r.bySpace[space] = walks
	}
	return walkChanges{
		trashed:         slices.Sorted(maps.Keys(w.trashed)),
		metadataChanged: slices.Sorted(maps.Keys(w.metadataChanged)),
	}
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

// changedMetadata records the item for every walk of the space: its tags or favorites changed
func (r *runningWalks) changedMetadata(space, id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, w := range r.bySpace[space] {
		w.metadataChanged[id] = struct{}{}
	}
}

// restored forgets the item: the walks must not trash it again
func (r *runningWalks) restored(space, id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, w := range r.bySpace[space] {
		delete(w.trashed, id)
	}
}
