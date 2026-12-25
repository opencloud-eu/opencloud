// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package peer

import (
	"time"

	"github.com/jellydator/ttlcache/v3"
	"golang.org/x/sync/singleflight"
)

const (
	metadataTTL     = time.Minute
	refreshCooldown = 10 * time.Second
	maxCachedPeers  = 128
)

// cache keeps the answers of recent successful requests.
type cache[V any] struct {
	items  *ttlcache.Cache[string, V]
	flight singleflight.Group
}

func newCache[V any]() *cache[V] {
	return &cache[V]{items: ttlcache.New(
		ttlcache.WithTTL[string, V](metadataTTL),
		ttlcache.WithCapacity[string, V](maxCachedPeers),
		ttlcache.WithDisableTouchOnHit[string, V](),
	)}
}

// get returns the entry for key if it is younger than maxAge, else it fetches a new one.
// Requests that need the same entry at once share one fetch.
func (c *cache[V]) get(key string, maxAge time.Duration, fetch func() (V, error)) (V, error) {
	fresh := func() *ttlcache.Item[string, V] {
		if item := c.items.Get(key); item != nil && time.Until(item.ExpiresAt()) > metadataTTL-maxAge {
			return item
		}
		return nil
	}
	if item := fresh(); item != nil {
		return item.Value(), nil
	}
	v, err, _ := c.flight.Do(key, func() (any, error) {
		if item := fresh(); item != nil {
			return item.Value(), nil
		}
		value, err := fetch()
		if err == nil {
			c.items.Set(key, value, ttlcache.DefaultTTL)
		}
		return value, err
	})
	return v.(V), err
}
