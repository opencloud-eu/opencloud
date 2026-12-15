// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package eventsmiddleware

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/stretchr/testify/require"
	microevents "go-micro.dev/v4/events"
)

type flakyPublisher struct {
	mu        sync.Mutex
	failures  int
	published []interface{}
}

func (p *flakyPublisher) Publish(_ string, ev interface{}, _ ...microevents.PublishOption) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failures > 0 {
		p.failures--
		return errors.New("unavailable")
	}
	p.published = append(p.published, ev)
	return nil
}

func TestPublishUnsharedRetries(t *testing.T) {
	delays := unsharedPublishDelays
	unsharedPublishDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { unsharedPublishDelays = delays })

	p := &flakyPublisher{failures: 2}
	evs := events.NewResourcesUnshared(nil, []*provider.ResourceId{{OpaqueId: "a"}}, nil)
	publishUnshared(context.Background(), p, evs)

	require.Len(t, p.published, 1)
}

func TestPublishUnsharedGivesUp(t *testing.T) {
	delays := unsharedPublishDelays
	unsharedPublishDelays = []time.Duration{time.Millisecond}
	t.Cleanup(func() { unsharedPublishDelays = delays })

	p := &flakyPublisher{failures: 2}
	publishUnshared(context.Background(), p, events.NewResourcesUnshared(nil, []*provider.ResourceId{{OpaqueId: "a"}}, nil))

	require.Empty(t, p.published)
}
