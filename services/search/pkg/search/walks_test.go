package search

import (
	"slices"
	"testing"
)

func TestRunningWalks(t *testing.T) {
	var r runningWalks

	if r.trashed("space", "a") {
		t.Fatal("no walk runs, but trashed reports one")
	}
	r.changedMetadata("space", "m")

	first := r.start("space")
	second := r.start("space")
	other := r.start("other")
	if !r.trashed("space", "a") || !r.trashed("space", "b") {
		t.Fatal("walks run, but trashed reports none")
	}
	r.restored("space", "b")
	r.changedMetadata("space", "x")

	if got := r.end("space", first); !slices.Equal(got.trashed, []string{"a"}) || !slices.Equal(got.metadataChanged, []string{"x"}) {
		t.Fatalf("first walk: got %+v, want trashed [a], metadata changed [x]", got)
	}
	if !r.trashed("space", "c") {
		t.Fatal("the second walk still runs, but trashed reports none")
	}
	r.changedMetadata("space", "y")
	if got := r.end("space", second); !slices.Equal(got.trashed, []string{"a", "c"}) || !slices.Equal(got.metadataChanged, []string{"x", "y"}) {
		t.Fatalf("second walk: got %+v, want trashed [a c], metadata changed [x y]", got)
	}
	if got := r.end("other", other); len(got.trashed) != 0 || len(got.metadataChanged) != 0 {
		t.Fatalf("walk of another space: got %+v, want nothing", got)
	}
	if r.trashed("space", "d") {
		t.Fatal("all walks ended, but trashed reports one")
	}
}
