package search

import (
	"testing"
)

func TestRunningWalks(t *testing.T) {
	var r runningWalks

	if r.trashed("space", "a") {
		t.Fatal("no walk runs, but trashed reports one")
	}

	first := r.start("space")
	second := r.start("space")
	other := r.start("other")
	if !r.trashed("space", "a") || !r.trashed("space", "b") {
		t.Fatal("walks run, but trashed reports none")
	}
	r.restored("space", "b")

	if got := r.end("space", first); len(got) != 1 || got[0] != "a" {
		t.Fatalf("first walk: got %v, want [a]", got)
	}
	if !r.trashed("space", "c") {
		t.Fatal("the second walk still runs, but trashed reports none")
	}
	if got := r.end("space", second); len(got) != 2 || got[0] != "a" || got[1] != "c" {
		t.Fatalf("second walk: got %v, want [a c]", got)
	}
	if got := r.end("other", other); len(got) != 0 {
		t.Fatalf("walk of another space: got %v, want none", got)
	}
	if r.trashed("space", "d") {
		t.Fatal("all walks ended, but trashed reports one")
	}
}
