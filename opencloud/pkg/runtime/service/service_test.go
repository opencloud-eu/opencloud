package service

import (
	"context"
	"errors"
	"testing"
)

func TestFailureIgnoresAStopFromTheParent(t *testing.T) {
	parent, stop := context.WithCancelCause(context.Background())
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)

	stop(errors.New("terminated signal received"))

	if err := failure(parent, ctx); err != nil {
		t.Fatalf("expected no failure, got %v", err)
	}
}

func TestFailureReturnsTheServiceCause(t *testing.T) {
	parent, stop := context.WithCancelCause(context.Background())
	defer stop(nil)
	ctx, cancel := context.WithCancelCause(parent)
	cause := errors.New("service proxy failed")

	cancel(cause)

	if err := failure(parent, ctx); !errors.Is(err, cause) {
		t.Fatalf("expected %v, got %v", cause, err)
	}
}

func TestFailureKeepsTheServiceCauseWhenASignalFollows(t *testing.T) {
	parent, stop := context.WithCancelCause(context.Background())
	ctx, cancel := context.WithCancelCause(parent)
	cause := errors.New("service proxy failed")

	cancel(cause)
	stop(errors.New("terminated signal received"))

	if err := failure(parent, ctx); !errors.Is(err, cause) {
		t.Fatalf("expected %v, got %v", cause, err)
	}
}
