// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package movetest

import (
	"sync"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	microevents "go-micro.dev/v4/events"
)

// RecordingStream is an event stream that records the resources of the ResourcesUnshared events.
type RecordingStream struct {
	mu       sync.Mutex
	unshared []*provider.ResourceId
}

// Publish records the event.
func (r *RecordingStream) Publish(_ string, ev interface{}, _ ...microevents.PublishOption) error {
	if u, ok := ev.(events.ResourcesUnshared); ok {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.unshared = append(r.unshared, u.IDs...)
	}
	return nil
}

// Consume returns a channel without events.
func (r *RecordingStream) Consume(string, ...microevents.ConsumeOption) (<-chan microevents.Event, error) {
	return make(chan microevents.Event), nil
}

// Unshared lists the resources of all ResourcesUnshared events published so far.
func (r *RecordingStream) Unshared() []*provider.ResourceId {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*provider.ResourceId{}, r.unshared...)
}
