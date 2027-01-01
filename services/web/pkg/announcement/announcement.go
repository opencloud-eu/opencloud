// Package announcement persists and serves the web announcement banner.
package announcement

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/opencloud-eu/opencloud/services/web/pkg/config"
)

// _storeKey is the single key under which the announcement is persisted.
const _storeKey = "announcement"

// Announcement is a banner message shown above the top bar to all users.
type Announcement struct {
	// Enabled controls whether the announcement is live (injected into config.json).
	Enabled    bool   `json:"enabled"`
	BannerText string `json:"bannerText"`
	InfoText   string `json:"infoText"`
}

// Live returns the announcement as config.json exposes it, or nil when it is disabled or has no
// banner text.
func (a Announcement) Live() *config.Announcement {
	if !a.Enabled || a.BannerText == "" {
		return nil
	}
	return &config.Announcement{BannerText: a.BannerText, InfoText: a.InfoText}
}

// Store persists a single announcement in a NATS JetStream key-value bucket.
type Store struct {
	kv jetstream.KeyValue
	// cached is the announcement as the watch has seen it last, nil while no watch is running.
	cached atomic.Pointer[Announcement]
}

// NewStore returns a new announcement Store backed by the given key-value bucket.
func NewStore(kv jetstream.KeyValue) *Store {
	return &Store{kv: kv}
}

// Get returns the currently stored announcement. An unset announcement is returned as the zero value.
func (s *Store) Get(ctx context.Context) (Announcement, error) {
	var a Announcement

	entry, err := s.kv.Get(ctx, _storeKey)
	if err != nil {
		if errors.Is(err, jetstream.ErrKeyNotFound) {
			return a, nil
		}
		return a, err
	}

	if err := json.Unmarshal(entry.Value(), &a); err != nil {
		return a, err
	}

	return a, nil
}

// Watch keeps the announcement in memory until the context is done, so that Current doesn't
// need to ask the store for every request of config.json.
func (s *Store) Watch(ctx context.Context) error {
	watcher, err := s.kv.Watch(ctx, _storeKey)
	if err != nil {
		return err
	}

	go func() {
		defer func() {
			_ = watcher.Stop()
			// without the watch, the cached value would go stale
			s.cached.Store(nil)
		}()
		for entry := range watcher.Updates() {
			var a Announcement
			switch {
			case entry == nil:
				// all existing values have been delivered; without one, there is no announcement
				if s.cached.Load() != nil {
					continue
				}
			case entry.Operation() == jetstream.KeyValuePut:
				// an unreadable value is shown as no announcement, like Get fails for it
				_ = json.Unmarshal(entry.Value(), &a)
			}
			s.cached.Store(&a)
		}
	}()
	return nil
}

// Current returns the announcement as the watch has seen it last, or reads it from the store
// while no watch is running.
func (s *Store) Current(ctx context.Context) (Announcement, error) {
	if a := s.cached.Load(); a != nil {
		return *a, nil
	}
	return s.Get(ctx)
}

// Set persists the given announcement, overwriting any existing one.
func (s *Store) Set(ctx context.Context, a Announcement) error {
	value, err := json.Marshal(a)
	if err != nil {
		return err
	}

	_, err = s.kv.Put(ctx, _storeKey, value)
	return err
}

// Delete removes the stored announcement. Deleting a missing announcement is a no-op.
func (s *Store) Delete(ctx context.Context) error {
	if err := s.kv.Delete(ctx, _storeKey); err != nil && !errors.Is(err, jetstream.ErrKeyNotFound) {
		return err
	}
	return nil
}
