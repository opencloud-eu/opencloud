// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package clientreload

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/opencloud-eu/opencloud/pkg/log"
)

// _replicaKeyPrefix is the prefix of the keys under which every running replica of the web
// service keeps the fingerprint of its configuration.
const _replicaKeyPrefix = "client-reload.replicas."

const (
	// _defaultInterval is how often a replica renews its entry and checks. The renewal is a sign
	// of life: a replica that crashes can't remove its entry, so an entry that isn't renewed for
	// three intervals counts as stale. Shorter values announce a change sooner after a crash,
	// at the price of more writes. See "Changes at Startup" in services/web/README.md.
	_defaultInterval = 10 * time.Second
	// _defaultMarkerAge is the age of the delete markers each replica removes at its start.
	_defaultMarkerAge = time.Hour
	// _purgeTimeout limits the removal of a delete marker.
	_purgeTimeout = 30 * time.Second
	// _syncTimeout limits how long Check waits for the watch to deliver the replica's own entry.
	_syncTimeout = 5 * time.Second
)

// CoordinatorOptions configures a Coordinator.
type CoordinatorOptions struct {
	KV          jetstream.KeyValue
	Publisher   Publisher
	Logger      log.Logger
	Fingerprint Fingerprint
	// Delay is the time after the start before the replica checks for a change for the first time.
	Delay time.Duration
	// Interval is how often the replica renews its entry and checks for a change.
	// 0 means 10 seconds.
	Interval time.Duration
	// StaleAfter is the age after which the entry of a replica counts as left behind by a
	// replica that has stopped. 0 means three intervals.
	StaleAfter time.Duration
	// Spread decides the spread sent with the event.
	Spread SpreadPolicy
	// MarkerAge is the age of the delete markers of replica entries that are removed: every
	// replica leaves one behind when it stops, and a bucket without expiry would keep them
	// forever. 0 means one hour, a negative value removes all.
	MarkerAge time.Duration
	// PurgeKey removes a key of the bucket completely, delete markers included. Without it, no
	// delete markers are removed.
	PurgeKey func(ctx context.Context, key string) error
	// Host names this replica in its key and its entry. Empty means the host name of the
	// machine, e.g. the name of the pod in Kubernetes.
	Host string
}

// ReplicaInfo is the entry of a replica. The replicas only compare the fingerprint; the host
// and the start time tell an operator which replica an entry belongs to.
type ReplicaInfo struct {
	Fingerprint Fingerprint `json:"fingerprint"`
	Host        string      `json:"host"`
	Started     time.Time   `json:"started"`
}

// replicaEntry is what the watch has seen of the entry of a replica.
type replicaEntry struct {
	fingerprint Fingerprint
	valid       bool
	// created is the time the NATS server stored the entry, so clock differences between the
	// replicas don't matter.
	created  time.Time
	revision uint64
}

// Coordinator tells the web clients about a changed configuration once all running replicas of
// the web service use it. During a rolling update, old and new replicas run side by side, and
// an old replica can even start again. Sending the event only when all replicas agree sends it
// once, after the update, so that the clients don't get the old configuration from an old
// replica.
//
// Every replica keeps its fingerprint under its own key and renews it regularly. A long-lived
// watch on these keys keeps the entries of all replicas in memory.
type Coordinator struct {
	opts      CoordinatorOptions
	replicaID string
	host      string
	started   time.Time

	mu       sync.Mutex
	entries  map[string]replicaEntry
	seen     uint64
	watching bool
	// ctx is the context of the watch, for the removal of old delete markers
	ctx context.Context
}

// NewCoordinator returns a Coordinator for this replica. Call Start before Check.
func NewCoordinator(opts CoordinatorOptions) *Coordinator {
	if opts.Interval <= 0 {
		opts.Interval = _defaultInterval
	}
	if opts.StaleAfter <= 0 {
		opts.StaleAfter = 3 * opts.Interval
	}
	if opts.MarkerAge == 0 {
		opts.MarkerAge = _defaultMarkerAge
	}
	host := opts.Host
	if host == "" {
		host, _ = os.Hostname()
	}
	return &Coordinator{
		opts:      opts,
		replicaID: replicaID(host),
		host:      host,
		started:   time.Now(),
		entries:   make(map[string]replicaEntry),
	}
}

// replicaID returns the id of a replica: the host name, so that an operator can tell which
// replica an entry belongs to, and a random suffix, so that two processes on the same host never
// share an entry. Characters other than letters, digits, '-' and '_' become '-': a dot would
// split the key into more tokens than the watch of the replica keys matches.
func replicaID(host string) string {
	name := strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, host)
	if len(name) > 63 {
		name = name[:63]
	}
	if name == "" {
		name = "web"
	}

	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	return name + "-" + hex.EncodeToString(suffix)
}

func (c *Coordinator) replicaKey() string {
	return _replicaKeyPrefix + c.replicaID
}

// Key returns the key of the entry of this replica.
func (c *Coordinator) Key() string {
	return c.replicaKey()
}

// Start starts watching the entries of all replicas until the context is done.
func (c *Coordinator) Start(ctx context.Context) error {
	watcher, err := c.opts.KV.WatchFiltered(ctx, []string{_replicaKeyPrefix + "*"})
	if err != nil {
		return err
	}

	c.mu.Lock()
	c.watching = true
	c.ctx = ctx
	c.mu.Unlock()

	go func() {
		defer func() {
			_ = watcher.Stop()
			c.mu.Lock()
			c.watching = false
			c.mu.Unlock()
		}()
		for entry := range watcher.Updates() {
			if entry == nil {
				// all existing entries have been delivered
				continue
			}
			c.apply(entry)
		}
	}()
	return nil
}

func (c *Coordinator) apply(entry jetstream.KeyValueEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if entry.Revision() > c.seen {
		c.seen = entry.Revision()
	}
	if entry.Operation() != jetstream.KeyValuePut {
		delete(c.entries, entry.Key())
		c.purgeOldMarker(entry)
		return
	}

	var info ReplicaInfo
	err := json.Unmarshal(entry.Value(), &info)
	c.entries[entry.Key()] = replicaEntry{
		fingerprint: info.Fingerprint,
		valid:       err == nil,
		created:     entry.Created(),
		revision:    entry.Revision(),
	}
}

// purgeOldMarker removes the delete marker of a stopped replica once it is older than
// MarkerAge. The watch delivers the existing markers when it starts, so old ones are removed at
// the next start of any replica. It doesn't block the watch. Call it with the mutex held.
func (c *Coordinator) purgeOldMarker(entry jetstream.KeyValueEntry) {
	if c.opts.PurgeKey == nil || c.ctx == nil {
		return
	}
	if c.opts.MarkerAge > 0 && time.Since(entry.Created()) < c.opts.MarkerAge {
		return
	}
	ctx, key := c.ctx, entry.Key()
	go func() {
		ctx, cancel := context.WithTimeout(ctx, _purgeTimeout)
		defer cancel()
		if err := c.opts.PurgeKey(ctx, key); err != nil {
			c.opts.Logger.Debug().Err(err).Str("key", key).Msg("could not remove the delete marker of a stopped replica")
		}
	}()
}

// Register stores or renews the entry of this replica and returns its revision.
func (c *Coordinator) Register(ctx context.Context) (uint64, error) {
	value, err := json.Marshal(ReplicaInfo{
		Fingerprint: c.opts.Fingerprint,
		Host:        c.host,
		Started:     c.started,
	})
	if err != nil {
		return 0, err
	}
	return c.opts.KV.Put(ctx, c.replicaKey(), value)
}

// Unregister removes the entry of this replica, so that the other replicas don't wait for it.
func (c *Coordinator) Unregister(ctx context.Context) error {
	if err := c.opts.KV.Delete(ctx, c.replicaKey()); err != nil && !errors.Is(err, jetstream.ErrKeyNotFound) {
		return err
	}
	return nil
}

// waitFor waits until the watch has delivered the given revision. NATS delivers the changes in
// order, so the watch has then also seen everything that was written before.
func (c *Coordinator) waitFor(ctx context.Context, revision uint64) error {
	ctx, cancel := context.WithTimeout(ctx, _syncTimeout)
	defer cancel()

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		c.mu.Lock()
		seen, watching := c.seen, c.watching
		c.mu.Unlock()
		if seen >= revision {
			return nil
		}
		if !watching {
			return errors.New("the watch of the replica entries isn't running")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// Check renews the entry of this replica and returns the mode the web clients need to apply a
// changed configuration. It returns false while the running replicas use different
// configurations, when nothing has changed, or when another replica sends the event.
func (c *Coordinator) Check(ctx context.Context) (Mode, bool, error) {
	change, err := c.check(ctx)
	if err != nil || change == nil {
		return "", false, err
	}
	return change.Mode, true, nil
}

// check is Check, but returns the change, so that it can be reverted if the event can't be sent.
func (c *Coordinator) check(ctx context.Context) (*Change, error) {
	revision, err := c.Register(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.waitFor(ctx, revision); err != nil {
		return nil, err
	}
	if !c.converged(ctx) {
		return nil, nil
	}
	return Announce(ctx, c.opts.KV, c.opts.Fingerprint)
}

// converged reports whether all running replicas use the fingerprint of this replica. Entries
// of stopped replicas are removed on the way.
func (c *Coordinator) converged(ctx context.Context) bool {
	type staleEntry struct {
		key      string
		revision uint64
	}
	var stale []staleEntry
	converged := true

	c.mu.Lock()
	// without its own entry, this replica can't know if the others agree with it
	own, isRegistered := c.entries[c.replicaKey()]
	if !isRegistered {
		c.mu.Unlock()
		return false
	}
	for key, entry := range c.entries {
		// the own entry was just renewed: comparing with its time, which the NATS server set,
		// keeps the local clock out of it
		if own.created.Sub(entry.created) > c.opts.StaleAfter {
			stale = append(stale, staleEntry{key: key, revision: entry.revision})
			continue
		}
		if !entry.valid || entry.fingerprint != c.opts.Fingerprint {
			converged = false
		}
	}
	c.mu.Unlock()

	for _, s := range stale {
		// only delete the entry if its replica hasn't renewed it in the meantime
		if err := c.opts.KV.Delete(ctx, s.key, jetstream.LastRevision(s.revision)); err != nil {
			// e.g. renewed after all: the replica may be alive with another configuration, so
			// don't count on agreement before the next check
			c.opts.Logger.Debug().Err(err).Str("key", s.key).Msg("could not remove the entry of a stopped replica")
			converged = false
		}
	}

	return converged
}

// Seconds returns the duration in whole seconds, as used for the spread of an event.
func Seconds(d time.Duration) *int {
	s := int(d / time.Second)
	return &s
}

// Run registers this replica and checks regularly whether the web clients need to be told about
// a changed configuration, until the context is done. Then it removes the entry of this replica.
// Call it in its own goroutine.
func (c *Coordinator) Run(ctx context.Context) {
	logger := c.opts.Logger
	if err := c.Start(ctx); err != nil {
		logger.Error().Err(err).Msg("could not watch the web configurations of the replicas, the web clients won't be told about changes")
		return
	}
	if _, err := c.Register(ctx); err != nil {
		logger.Error().Err(err).Msg("could not register the web configuration of this replica")
	} else {
		logger.Info().Str("key", c.replicaKey()).Str("page", c.opts.Fingerprint.Page).Str("config", c.opts.Fingerprint.Config).Msg("registered the web configuration of this replica")
	}
	defer func() {
		// the context is done already
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := c.Unregister(cleanupCtx); err != nil {
			logger.Warn().Err(err).Msg("could not remove the web configuration of this replica")
		}
	}()

	firstCheck := time.Now().Add(c.opts.Delay)
	ticker := time.NewTicker(c.opts.Interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		if time.Now().Before(firstCheck) {
			if _, err := c.Register(ctx); err != nil {
				logger.Error().Err(err).Msg("could not renew the web configuration of this replica")
			}
			continue
		}

		change, err := c.check(ctx)
		if err != nil {
			logger.Error().Err(err).Msg("could not check whether the web configuration has changed")
			continue
		}
		if change == nil {
			continue
		}
		mode := change.Mode

		logger.Info().Str("mode", string(mode)).Msg("the web configuration has changed, telling the web clients")
		ev := c.opts.Spread.Event(ctx, mode)
		if mode == ModePage {
			// clients that loaded the page after the change already have this state
			ev.Fingerprint = c.opts.Fingerprint.Page
		}
		if err := c.opts.Publisher.Publish(ctx, ev); err != nil {
			logger.Error().Err(err).Str("mode", string(mode)).Msg("could not tell the web clients about the changed configuration, retrying with the next check")
			// otherwise the change counts as announced and is never sent
			if err := change.Revert(ctx, c.opts.KV); err != nil {
				logger.Error().Err(err).Msg("could not undo the stored fingerprint, the web clients won't be told about this change")
			}
		}
	}
}
