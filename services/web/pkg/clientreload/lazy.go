// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package clientreload

import (
	"context"
	"errors"
	"sync/atomic"
)

// ErrNotConnected is returned while the web service isn't connected to the event bus yet.
var ErrNotConnected = errors.New("not connected to the event bus yet")

// LazyPublisher is a Publisher that works once its stream is set, so that the web service can
// serve the web client while it connects to the event bus in the background.
type LazyPublisher struct {
	publisher atomic.Pointer[StreamPublisher]
}

// Set makes the publisher send its events with the given publisher.
func (l *LazyPublisher) Set(p StreamPublisher) {
	l.publisher.Store(&p)
}

// Publish sends the event, or returns ErrNotConnected while no stream is set.
func (l *LazyPublisher) Publish(ctx context.Context, ev Event) error {
	p := l.publisher.Load()
	if p == nil {
		return ErrNotConnected
	}
	return p.Publish(ctx, ev)
}
