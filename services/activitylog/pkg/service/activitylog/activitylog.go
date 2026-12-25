package activitylog

import (
	"context"
	"encoding/base32"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/jellydator/ttlcache/v2"
	"github.com/nats-io/nats.go"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/vmihailenco/msgpack/v5"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
)

var tracer trace.Tracer

func init() {
	tracer = otel.Tracer("github.com/opencloud-eu/opencloud/services/activitylog/pkg/service/activitylog")
}

const batchKeyParts = 3

var (
	_maxActivitiesDefault = 6000
	_writeBufferDuration  = 10 * time.Second
)

// Activitylog stores and retrieves activities for resources and their parents from a nats kv
type ActivityLog struct {
	log log.Logger
	// FIXME the lock does not protect agains concurrent resource activities on multiple instances
	// known since https://github.com/owncloud/ocis/pull/9361#pullrequestreview-2135350157
	// current ocis discussion in https://github.com/owncloud/ocis/issues/12475
	lock          sync.RWMutex
	debouncer     *Debouncer
	parentIdCache *ttlcache.Cache
	natskv        nats.KeyValue
	js            nats.JetStreamContext

	maxActivities int
}

type batchInfo struct {
	key       string
	count     int
	timestamp time.Time
}

// New creates a new ActivitylogService
func New(kv nats.KeyValue, opts ...Option) (*ActivityLog, error) {
	o := &Options{
		MaxActivities:       _maxActivitiesDefault,
		WriteBufferDuration: _writeBufferDuration,
		Logger:              log.NopLogger(),
	}
	for _, opt := range opts {
		opt(o)
	}

	cache := ttlcache.NewCache()
	err := cache.SetTTL(30 * time.Second)
	if err != nil {
		return nil, err
	}

	s := &ActivityLog{
		log:           o.Logger,
		lock:          sync.RWMutex{},
		parentIdCache: cache,
		maxActivities: o.MaxActivities,
		natskv:        kv,
		js:            o.JetStream,
	}
	s.debouncer = NewDebouncer(o.WriteBufferDuration, s.StoreActivity)

	// run migrations
	err = s.runMigrations(context.Background(), kv)
	if err != nil {
		return nil, err
	}

	return s, nil
}

// RemoveResource removes the resource from the store
func (a *ActivityLog) RemoveResource(rid *provider.ResourceId) error {
	if rid == nil {
		return fmt.Errorf("resource id is required")
	}

	a.lock.Lock()
	defer a.lock.Unlock()

	keys, err := a.resourceKeys(storagespace.FormatResourceID(rid))
	if err != nil {
		return fmt.Errorf("could not list activities of resource %s: %w", rid.GetOpaqueId(), err)
	}
	for _, key := range keys {
		if err := a.natskv.Delete(key); err != nil {
			return fmt.Errorf("could not delete resource %s: %w", rid.GetOpaqueId(), err)
		}
	}
	return nil
}

// RawActivity represents an activity as it is stored in the activitylog store
type RawActivity struct {
	EventID   string    `json:"event_id"`
	Depth     int       `json:"depth"`
	Timestamp time.Time `json:"timestamp"`
}

func (a *ActivityLog) AddActivity(ctx context.Context, initRef *provider.Reference, parentId *provider.ResourceId, eventID string, timestamp time.Time, getResource func(context.Context, *provider.Reference) (*provider.ResourceInfo, error)) error {
	var (
		err   error
		depth int
		ref   = initRef
	)
	ctx, span := tracer.Start(ctx, "AddActivity")
	defer span.End()
	for {
		var info *provider.ResourceInfo
		id := ref.GetResourceId()
		if ref.Path != "" {
			// Path based reference, we need to resolve the resource id
			ctx, span = tracer.Start(ctx, "AddActivity.getResource")
			info, err = getResource(ctx, ref)
			span.End()
			if err != nil {
				// TODO If the resource was deleted should we still log an activity in the parent?
				return fmt.Errorf("could not get resource info for reference %v: %w", ref, err)
			}
			id = info.GetId()
		}
		if id == nil {
			return fmt.Errorf("resource id is required")
		}

		key := storagespace.FormatResourceID(id)
		a.debouncer.Debounce(key, RawActivity{
			EventID:   eventID,
			Depth:     depth,
			Timestamp: timestamp,
		})

		if id.OpaqueId == id.SpaceId {
			// we are at the root of the space, no need to go further
			break
		}

		// check if parent id is cached
		// parent id is cached in the format <storageid>$<spaceid>!<resourceid>
		// if it is not cached, get the resource info and cache it
		if parentId == nil {
			if v, err := a.parentIdCache.Get(key); err != nil {
				if info == nil {
					ctx, span := tracer.Start(ctx, "AddActivity.getResource parent")
					info, err = getResource(ctx, ref)
					span.End()
					if err != nil || info.GetParentId() == nil || info.GetParentId().GetOpaqueId() == "" {
						return fmt.Errorf("could not get parent id: %w", err)
					}
				}
				parentId = info.GetParentId()
				a.parentIdCache.Set(key, parentId)
			} else {
				parentId = v.(*provider.ResourceId)
			}
		} else {
			a.log.Debug().Msg("parent id is cached")
		}

		depth++
		ref = &provider.Reference{ResourceId: parentId}
		parentId = nil // reset parent id so it's not reused in the next iteration
	}

	return nil
}

func (a *ActivityLog) StoreActivity(resourceID string, activities []RawActivity) error {
	a.lock.Lock()
	defer a.lock.Unlock()

	ctx, span := tracer.Start(context.Background(), "storeActivity")
	defer span.End()

	_, subspan := tracer.Start(ctx, "storeActivity.Marshal")
	b, err := msgpack.Marshal(activities)
	if err != nil {
		return err
	}
	subspan.End()

	_, subspan = tracer.Start(ctx, "storeActivity.natskv.Put")
	key := natsKey(resourceID, len(activities))
	_, err = a.natskv.Put(key, b)
	if err != nil {
		return err
	}
	subspan.End()

	ctx, subspan = tracer.Start(ctx, "storeActivity.enforceMaxActivities")
	a.enforceMaxActivities(ctx, resourceID)
	subspan.End()
	return nil
}

func (a *ActivityLog) enforceMaxActivities(ctx context.Context, resourceID string) {
	if a.maxActivities <= 0 {
		return
	}

	key := fmt.Sprintf("%s.>", base32.StdEncoding.EncodeToString([]byte(resourceID)))

	_, subspan := tracer.Start(ctx, "enforceMaxActivities.watch")
	watcher, err := a.natskv.Watch(key, nats.IgnoreDeletes())
	if err != nil {
		a.log.Error().Err(err).Str("resourceID", resourceID).Msg("could not watch")
		return
	}
	defer watcher.Stop()

	var keys []string
	values := make(map[string][]RawActivity)
	for update := range watcher.Updates() {
		if update == nil {
			break
		}

		var batchActivities []RawActivity
		if err := msgpack.Unmarshal(update.Value(), &batchActivities); err != nil {
			a.log.Debug().Err(err).Str("resourceID", resourceID).Msg("could not unmarshal messagepack, trying json")
		}
		keys = append(keys, update.Key())
		values[update.Key()] = batchActivities
	}
	subspan.End()

	_, subspan = tracer.Start(ctx, "enforceMaxActivities.compile")
	// Parse keys into batches
	batches := make([]batchInfo, 0)
	for _, k := range keys {
		parts := strings.SplitN(k, ".", 3)
		if len(parts) < 3 {
			a.log.Warn().Str("key", k).Msg("skipping key, not enough parts")
			continue
		}

		c, err := strconv.Atoi(parts[1])
		if err != nil {
			a.log.Warn().Str("key", k).Msg("skipping key, can not parse count")
			continue
		}

		// parse timestamp
		nano, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil {
			a.log.Warn().Str("key", k).Msg("skipping key, can not parse timestamp")
			continue
		}

		batches = append(batches, batchInfo{
			key:       k,
			count:     c,
			timestamp: time.Unix(0, nano),
		})
	}

	// sort batches by timestamp, the lower count first for equal timestamps
	sort.Slice(batches, func(i, j int) bool {
		if batches[i].timestamp.Equal(batches[j].timestamp) {
			return batches[i].count < batches[j].count
		}
		return batches[i].timestamp.Before(batches[j].timestamp)
	})
	subspan.End()

	// A failed rewrite can leave the old batch next to the new one. replaceBatch keeps
	// the timestamp, and the new batch holds a part of the old activities. Remove such an
	// old batch before counting, otherwise activities are counted twice and valid history
	// is evicted. Batches that merely share a timestamp are kept.
	unique := make([]batchInfo, 0, len(batches))
	var activitiesCount int
	for _, b := range batches {
		superseded := false
		for i := len(unique) - 1; i >= 0 && unique[i].timestamp.Equal(b.timestamp) && !superseded; i-- {
			superseded = isPartOf(values[unique[i].key], values[b.key])
		}
		if superseded {
			if err := a.natskv.Delete(b.key); err != nil {
				a.log.Error().Err(err).Str("key", b.key).Msg("could not delete superseded key, not enforcing max activities")
				return
			}
			continue
		}
		unique = append(unique, b)
		activitiesCount += b.count
	}

	_, subspan = tracer.Start(ctx, "enforceMaxActivities.delete")
	// remove oldest keys until we are at max activities
	for _, b := range unique {
		if activitiesCount-b.count < a.maxActivities {
			break
		}

		activitiesCount -= b.count
		err = a.natskv.Delete(b.key)
		if err != nil {
			a.log.Error().Err(err).Str("key", b.key).Msg("could not delete key")
			break
		}
	}
	subspan.End()
}

// isPartOf reports whether part is a non-empty, smaller selection of the activities in batch.
func isPartOf(part, batch []RawActivity) bool {
	if len(part) == 0 || len(part) >= len(batch) {
		return false
	}
	used := make([]bool, len(batch))
next:
	for _, p := range part {
		for i, b := range batch {
			if !used[i] && p.EventID == b.EventID && p.Depth == b.Depth && p.Timestamp.Equal(b.Timestamp) {
				used[i] = true
				continue next
			}
		}
		return false
	}
	return true
}

func (a *ActivityLog) InvalidateCachedParentID(purgeId *provider.ResourceId) {
	// The parent id cache is populated lazily and its entries expire, so a
	// missing key is the expected case rather than an error.
	if err := a.parentIdCache.Remove(storagespace.FormatResourceID(purgeId)); err != nil {
		a.log.Debug().Interface("event", purgeId).Err(err).Msg("could not delete parent id cache")
	}
}

func natsKey(resourceID string, activitiesCount int) string {
	return fmt.Sprintf("%s.%d.%d",
		base32.StdEncoding.EncodeToString([]byte(resourceID)),
		activitiesCount,
		time.Now().UnixNano())
}

func (a *ActivityLog) Activities(rid *provider.ResourceId) ([]RawActivity, error) {
	a.lock.RLock()
	defer a.lock.RUnlock()

	return a.activities(rid)
}

func (a *ActivityLog) activities(rid *provider.ResourceId) ([]RawActivity, error) {
	resourceID := storagespace.FormatResourceID(rid)

	glob := fmt.Sprintf("%s.>", base32.StdEncoding.EncodeToString([]byte(resourceID)))

	watcher, err := a.natskv.Watch(glob, nats.IgnoreDeletes())
	if err != nil {
		return nil, err
	}
	defer watcher.Stop()

	var activities []RawActivity
	for update := range watcher.Updates() {
		if update == nil {
			break
		}

		var batchActivities []RawActivity
		if err := msgpack.Unmarshal(update.Value(), &batchActivities); err != nil {
			a.log.Debug().Err(err).Str("resourceID", resourceID).Msg("could not unmarshal messagepack")
		}
		activities = append(activities, batchActivities...)
	}

	return activities, nil
}

// RemoveActivities removes the activities from the given resource
func (a *ActivityLog) RemoveActivities(rid *provider.ResourceId, toDelete map[string]struct{}) error {
	if rid == nil {
		return errors.New("resource id is required")
	}
	if len(toDelete) == 0 {
		return nil
	}

	a.lock.Lock()
	defer a.lock.Unlock()

	keys, values, err := a.batchKeys(storagespace.FormatResourceID(rid))
	if err != nil {
		return err
	}

	for _, key := range keys {
		batch := values[key]
		kept := make([]RawActivity, 0, len(batch))
		for _, act := range batch {
			if _, ok := toDelete[act.EventID]; !ok {
				kept = append(kept, act)
			}
		}

		switch {
		case len(kept) == len(batch):
			continue
		case len(kept) == 0:
			if err := a.natskv.Delete(key); err != nil {
				return fmt.Errorf("could not delete key %s: %w", key, err)
			}
		default:
			// keep the original timestamp so the batch keeps its position for enforceMaxActivities,
			// but update the count, which enforceMaxActivities parses from the key
			parts := strings.SplitN(key, ".", batchKeyParts)
			if len(parts) < batchKeyParts {
				return fmt.Errorf("invalid activitylog key %s", key)
			}
			newKey := fmt.Sprintf("%s.%d.%s", parts[0], len(kept), parts[2])

			b, err := msgpack.Marshal(kept)
			if err != nil {
				return err
			}
			if err := a.replaceBatch(key, newKey, b); err != nil {
				return err
			}
		}
	}
	return nil
}

// watchBatches calls fn for every batch of the resource. It fails if the watcher
// did not deliver all of them, so that callers never treat a partial list as complete.
func (a *ActivityLog) watchBatches(resourceID string, fn func(nats.KeyValueEntry) error, opts ...nats.WatchOpt) error {
	glob := base32.StdEncoding.EncodeToString([]byte(resourceID)) + ".>"

	watcher, err := a.natskv.Watch(glob, append(opts, nats.IgnoreDeletes())...)
	if err != nil {
		return err
	}
	defer func() { _ = watcher.Stop() }()

	for update := range watcher.Updates() {
		if update == nil {
			// the nil marker is also sent after a timeout, which is only reported on the error channel
			select {
			case err := <-watcher.Error():
				if err != nil {
					return fmt.Errorf("could not watch keys: %w", err)
				}
			default:
			}
			return nil
		}
		if err := fn(update); err != nil {
			return err
		}
	}
	return errors.New("could not watch keys: watcher closed before all keys were received")
}

// resourceKeys returns all NATS KV batch keys of the resource without reading their values.
func (a *ActivityLog) resourceKeys(resourceID string) ([]string, error) {
	var keys []string
	err := a.watchBatches(resourceID, func(entry nats.KeyValueEntry) error {
		keys = append(keys, entry.Key())
		return nil
	}, nats.MetaOnly())
	if err != nil {
		return nil, err
	}
	return keys, nil
}

// batchKeys returns all NATS KV batch keys and their decoded activities for the given resource.
func (a *ActivityLog) batchKeys(resourceID string) ([]string, map[string][]RawActivity, error) {
	var keys []string
	values := make(map[string][]RawActivity)
	err := a.watchBatches(resourceID, func(entry nats.KeyValueEntry) error {
		var batchActivities []RawActivity
		if err := msgpack.Unmarshal(entry.Value(), &batchActivities); err != nil {
			return fmt.Errorf("could not unmarshal activities of key %s: %w", entry.Key(), err)
		}
		keys = append(keys, entry.Key())
		values[entry.Key()] = batchActivities
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return keys, values, nil
}

// replaceBatch stores value under newKey and removes oldKey. NATS KV has no atomic
// rename, and keeping both keys would count the remaining activities twice, so that
// enforceMaxActivities evicts valid history too early. A failure therefore removes
// newKey again, as long as oldKey still holds the activities.
func (a *ActivityLog) replaceBatch(oldKey, newKey string, value []byte) error {
	if _, err := a.natskv.Put(newKey, value); err != nil {
		err = fmt.Errorf("could not put key %s: %w", newKey, err)
		if newKey == oldKey {
			return err
		}
		// the value may have been stored even though the put reported an error
		return a.rollbackBatch(newKey, err)
	}
	if newKey == oldKey {
		return nil
	}

	deleteErr := a.natskv.Delete(oldKey)
	if deleteErr == nil {
		return nil
	}
	err := fmt.Errorf("could not delete key %s: %w", oldKey, deleteErr)

	switch _, getErr := a.natskv.Get(oldKey); {
	case errors.Is(getErr, nats.ErrKeyNotFound):
		// oldKey is gone after all, newKey is now the only copy
		return nil
	case getErr != nil:
		// unknown state: a retry can repair a duplicate, but not lost activities
		return errors.Join(err, fmt.Errorf("could not check key %s, keeping %s: %w", oldKey, newKey, getErr))
	}
	return a.rollbackBatch(newKey, err)
}

// rollbackBatch removes key again after cause and returns cause, joined with any rollback error.
func (a *ActivityLog) rollbackBatch(key string, cause error) error {
	if err := a.natskv.Delete(key); err != nil && !errors.Is(err, nats.ErrKeyNotFound) {
		return errors.Join(cause, fmt.Errorf("could not roll back key %s: %w", key, err))
	}
	return cause
}
