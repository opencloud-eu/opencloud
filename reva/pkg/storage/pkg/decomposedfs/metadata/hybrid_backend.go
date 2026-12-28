package metadata

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/renameio/v2"
	"github.com/pkg/errors"
	"github.com/pkg/xattr"
	"github.com/vmihailenco/msgpack/v5"

	"github.com/opencloud-eu/opencloud/reva/pkg/storage/cache"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
)

func metadataOffloadedAttr() string { return prefixes.OcPrefix + "metadata_offloaded" }

type MetadataPathFunc func(MetadataNode) string

// HybridBackend stores the file attributes in extended attributes
type HybridBackend struct {
	offloadLimit     int
	metaCache        cache.FileMetadataCache
	metadataPathFunc MetadataPathFunc
	metrics          *backendMetrics
}

// NewMessageBackend returns a new HybridBackend instance
func NewHybridBackend(offloadLimit int, metadataPathFunc MetadataPathFunc, o cache.Config) HybridBackend {
	return HybridBackend{
		offloadLimit:     offloadLimit,
		metaCache:        cache.GetFileMetadataCache(o),
		metadataPathFunc: metadataPathFunc,
		metrics:          newBackendMetrics("hybrid"),
	}
}

// Name returns the name of the backend
func (HybridBackend) Name() string { return "hybrid" }

// IdentifyPath returns the space id, node id and mtime of a file
func (b HybridBackend) IdentifyPath(_ context.Context, path string) (string, string, string, time.Time, error) {
	b.metrics.reads.Inc()
	spaceID, err := xattr.Get(path, prefixes.SpaceIDAttr)
	if err != nil {
		if IsNotExist(err) {
			return "", "", "", time.Time{}, err
		}
	}
	id, _ := xattr.Get(path, prefixes.IDAttr)
	parentID, _ := xattr.Get(path, prefixes.ParentidAttr)

	mtimeAttr, _ := xattr.Get(path, prefixes.MTimeAttr)
	mtime, _ := time.Parse(time.RFC3339Nano, string(mtimeAttr))
	return string(spaceID), string(id), string(parentID), mtime, nil
}

// Get an extended attribute value for the given key
// No file locking is involved here as reading a single xattr is
// considered to be atomic.
func (b HybridBackend) Get(ctx context.Context, n MetadataNode, key string) ([]byte, error) {
	attribs := map[string][]byte{}
	err := b.metaCache.PullFromCache(b.cacheKey(n), &attribs)
	found := err == nil && len(attribs[key]) > 0
	b.metrics.cacheLookup(found)
	if found {
		return attribs[key], err
	}

	b.metrics.reads.Inc()
	if isOffloadingAttribute(key) {
		// check if key is offloaded
		offloaded, err := xattr.Get(n.InternalPath(), metadataOffloadedAttr())
		if err == nil && string(offloaded) == "1" {
			msgpackAttribs := map[string][]byte{}
			msgBytes, err := os.ReadFile(b.MetadataPath(n))
			if err != nil {
				return nil, err
			}
			err = msgpack.Unmarshal(msgBytes, &msgpackAttribs)
			if err != nil {
				return nil, err
			}
			if val, ok := msgpackAttribs[key]; ok {
				return val, nil
			} else {
				return nil, &xattr.Error{Op: "HybridBackend.Get", Path: n.InternalPath(), Err: xattr.ENOATTR} // attribute not found
			}
		}
	}
	return xattr.Get(n.InternalPath(), key)
}

// GetCached reads an attribute from the cache without falling back to disk.
func (b HybridBackend) GetCached(ctx context.Context, n MetadataNode, key string) ([]byte, bool) {
	attribs := map[string][]byte{}
	if err := b.metaCache.PullFromCache(b.cacheKey(n), &attribs); err != nil {
		return nil, false
	}
	val, ok := attribs[key]
	return val, ok
}

// GetInt64 reads a string as int64 from the xattrs
func (b HybridBackend) GetInt64(ctx context.Context, n MetadataNode, key string) (int64, error) {
	attr, err := b.Get(ctx, n, key)
	if err != nil {
		return 0, err
	}
	v, err := strconv.ParseInt(string(attr), 10, 64)
	if err != nil {
		return 0, err
	}
	return v, nil
}

func (b HybridBackend) list(ctx context.Context, n MetadataNode) (attribs []string, err error) {
	filePath := n.InternalPath()

	if len(filePath) == 0 {
		return nil, &xattr.Error{Op: "HybridBackend.list", Path: n.InternalPath(), Err: syscall.ENOENT} // attribute not found
	}

	return listXattr(ctx, filePath)
}

// All reads all extended attributes for a node. It acquires a shared file lock
// unless the caller already holds the node's metadata lock (n.LockHeld()).
func (b HybridBackend) All(ctx context.Context, n MetadataNode) (map[string][]byte, error) {
	attribs := map[string][]byte{}

	err := b.metaCache.PullFromCache(b.cacheKey(n), &attribs)
	b.metrics.cacheLookup(err == nil)
	if err == nil {
		return attribs, err
	}

	if !n.LockHeld() {
		unlock, locked, err := b.lockToRead(ctx, n)
		if err != nil {
			return nil, err
		}
		defer func() { _ = unlock() }()
		if !locked {
			// read without a lock, see WithReadOnly: it may see a write halfway through, so
			// don't cache it, where it could replace what the writer just cached
			return b.readAll(ctx, n, false)
		}
	}

	return b.getAll(ctx, n, false)
}

// Reload reads all extended attributes for a node from storage, never from the cache,
// and updates the cache with them, except after a read without a lock (see WithReadOnly).
// It acquires a shared file lock unless the caller already holds the node's metadata lock
// (n.LockHeld()).
func (b HybridBackend) Reload(ctx context.Context, n MetadataNode) (map[string][]byte, error) {
	if !n.LockHeld() {
		unlock, locked, err := b.lockToRead(ctx, n)
		if err != nil {
			return nil, err
		}
		defer func() { _ = unlock() }()
		if !locked {
			// read without a lock, see WithReadOnly: it may see a write halfway through, so
			// don't cache it, where it could replace what the writer just cached
			return b.readAll(ctx, n, false)
		}
	}

	return b.getAll(ctx, n, false)
}

// getAll reads all attributes of n from storage, like readAll, and caches them.
// If the read fails, it drops the cached attributes of n, so that the next read goes to storage.
func (b HybridBackend) getAll(ctx context.Context, n MetadataNode, skipOffloaded bool) (map[string][]byte, error) {
	attribs, err := b.readAll(ctx, n, skipOffloaded)
	if err != nil {
		// SetMultiple and Remove refresh the cache with getAll after they changed the
		// attributes on storage: if that read fails, the cached attributes are outdated
		// and would be served until their TTL runs out. The read error is what matters to
		// the caller, a failure to drop the entry is left out.
		_ = b.metaCache.RemoveMetadata(b.cacheKey(n))
		return nil, err
	}
	if err := b.metaCache.PushToCache(b.cacheKey(n), attribs); err != nil {
		return nil, err
	}
	return attribs, nil
}

// readAll reads all attributes of n from storage, without caching them.
func (b HybridBackend) readAll(ctx context.Context, n MetadataNode, skipOffloaded bool) (map[string][]byte, error) {
	b.metrics.reads.Inc()
	attribs := map[string][]byte{}
	attrNames, err := b.list(ctx, n)
	if err != nil {
		return nil, err
	}

	if len(attrNames) == 0 {
		return attribs, nil
	}

	path := n.InternalPath()
	attribs, err = readXattrs(path, attrNames, xattr.Get)
	if err != nil {
		return nil, err
	}

	// merge the attributes from the offload file
	offloaded, err := xattr.Get(path, metadataOffloadedAttr())
	if err != nil && !IsAttrUnset(err) {
		return nil, err
	}
	if !skipOffloaded && err == nil && string(offloaded) == "1" {
		msgpackAttribs := map[string][]byte{}
		msgBytes, err := os.ReadFile(b.MetadataPath(n))
		if err != nil {
			return nil, err
		}
		err = msgpack.Unmarshal(msgBytes, &msgpackAttribs)
		if err != nil {
			return nil, err
		}
		for key, val := range msgpackAttribs {
			attribs[key] = val
		}
	}

	return attribs, nil
}

// readXattrs reads the named attributes of path with get. If any of them can't be read, it
// fails as a whole: its result gets cached, and must not miss attributes, or be nil.
// It used to keep only the error of the last attribute, so a failure followed by a successful
// read returned no error and a nil map, which then got cached,
// https://github.com/opencloud-eu/reva/issues/1073.
func readXattrs(path string, names []string, get func(path, name string) ([]byte, error)) (map[string][]byte, error) {
	attribs := make(map[string][]byte, len(names))
	failed := 0
	var firstErr error
	for _, name := range names {
		val, err := get(path, name)
		if err != nil && !IsAttrUnset(err) {
			if failed == 0 {
				firstErr = err
			}
			failed++
			continue
		}
		attribs[name] = val
	}
	if failed > 0 {
		return nil, fmt.Errorf("failed to read %d of %d xattrs, the first: %w", failed, len(names), firstErr)
	}
	return attribs, nil
}

// Set sets one attribute for the given path
func (b HybridBackend) Set(ctx context.Context, n MetadataNode, key string, val []byte) (err error) {
	return b.SetMultiple(ctx, n, map[string][]byte{key: val})
}

// SetMultiple sets a set of attribute for the given path
func (b HybridBackend) SetMultiple(ctx context.Context, n MetadataNode, attribs map[string][]byte) (err error) {
	path := n.InternalPath()
	if !n.LockHeld() {
		unlock, err := b.Lock(n)
		if err != nil {
			return err
		}
		defer func() { _ = unlock() }()
	}

	// counts once together with reading the offloaded metadata below
	b.metrics.reads.Inc()
	offloadAttr, err := xattr.Get(path, metadataOffloadedAttr())
	offloaded := err == nil && string(offloadAttr) == "1"

	// offload if the offloading metadata size exceeds the limit
	hasOffloadingAttrs := false
	for key := range attribs {
		if isOffloadingAttribute(key) {
			hasOffloadingAttrs = true
			break
		}
	}
	if hasOffloadingAttrs && !offloaded {
		mdSize := 0
		for key := range attribs {
			if isOffloadingAttribute(key) {
				mdSize += len(attribs[key]) + len(key)
			}
		}
		existingAttribs, err := b.getAll(ctx, n, true)
		if err != nil {
			return err
		}
		for key := range existingAttribs {
			if isOffloadingAttribute(key) {
				mdSize += len(existingAttribs[key]) + len(key)
			}
		}

		if mdSize > b.offloadLimit {
			err = b.offloadMetadata(ctx, n)
			if err != nil {
				return err
			}
			offloaded = true
		}
	}

	b.metrics.writes.Inc()
	if offloaded {
		metaPath := b.MetadataPath(n)
		var msgBytes []byte
		msgBytes, err = os.ReadFile(metaPath)

		mpkAttribs := map[string][]byte{}
		switch {
		case err != nil:
			if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		default:
			err = msgpack.Unmarshal(msgBytes, &mpkAttribs)
			if err != nil {
				return err
			}
		}

		// prepare offloaded metadata
		for key, val := range attribs {
			if isOffloadingAttribute(key) {
				mpkAttribs[key] = val
				delete(attribs, key)
			}
		}
		var d []byte
		d, err = msgpack.Marshal(mpkAttribs)
		if err != nil {
			return err
		}

		// overwrite file atomically
		err = renameio.WriteFile(metaPath, d, 0600)
		if err != nil {
			return err
		}
	}
	xerrs := 0
	total := 0
	var xerr error
	// error handling: Count if there are errors while setting the attribs.
	// if there were any, return an error.
	for key, val := range attribs {
		total++
		if xerr = xattr.Set(path, key, val); xerr != nil {
			// log
			xerrs++
		}
	}
	if xerrs > 0 {
		return fmt.Errorf("failed to set %d/%d xattrs: %w", xerrs, total, xerr)
	}

	// Update the cache with the new values
	_, err = b.getAll(ctx, n, false)
	return err
}

func (b HybridBackend) offloadMetadata(ctx context.Context, n MetadataNode) error {
	path := n.InternalPath()
	msgpackAttribs := map[string][]byte{}
	xerrs := 0
	var xerr error

	// collect attributes to move
	existingAttribs, err := b.getAll(ctx, n, true)
	if err != nil {
		return err
	}
	for key, val := range existingAttribs {
		if isOffloadingAttribute(key) {
			msgpackAttribs[key] = val
		}
	}

	var d []byte
	d, err = msgpack.Marshal(msgpackAttribs)
	if err != nil {
		return err
	}

	err = os.MkdirAll(filepath.Dir(b.MetadataPath(n)), 0700)
	if err != nil {
		return err
	}

	b.metrics.writes.Inc()
	err = renameio.WriteFile(b.MetadataPath(n), d, 0600)
	if err != nil {
		return err
	}

	// set the metadata offloaded attribute
	err = xattr.Set(path, metadataOffloadedAttr(), []byte("1"))
	if err != nil {
		return err
	}
	// remove offloaded attributes from xattrs
	for key := range msgpackAttribs {
		if err := xattr.Remove(path, key); err != nil {
			if xerrs == 0 {
				// the first one: the last one may have been removed fine, so its nil error
				// would have reported success (errors.Wrap(nil, ...) is nil)
				xerr = err
			}
			xerrs++
		}
	}
	if xerrs > 0 {
		return fmt.Errorf("failed to remove %d of %d xattrs while offloading, the first: %w", xerrs, len(msgpackAttribs), xerr)
	}

	return nil
}

// Remove an extended attribute key
func (b HybridBackend) Remove(ctx context.Context, n MetadataNode, key string) error {
	path := n.InternalPath()
	if !n.LockHeld() {
		unlock, err := b.Lock(n)
		if err != nil {
			return err
		}
		defer func() { _ = unlock() }()
	}

	if isOffloadingAttribute(key) {
		b.metrics.reads.Inc()
		offloadAttr, err := xattr.Get(path, metadataOffloadedAttr())
		offloaded := err == nil && string(offloadAttr) == "1"
		if offloaded {
			// remove from offloaded metadata

			// 1. read offloaded metadata
			metaPath := b.MetadataPath(n)
			var msgBytes []byte
			msgBytes, err = os.ReadFile(metaPath)

			mpkAttribs := map[string][]byte{}
			switch {
			case err != nil:
				if !errors.Is(err, fs.ErrNotExist) {
					return err
				}
			default:
				err = msgpack.Unmarshal(msgBytes, &mpkAttribs)
				if err != nil {
					return err
				}
			}
			if _, ok := mpkAttribs[key]; !ok {
				return &xattr.Error{Op: "HybridBackend.Remove", Path: n.InternalPath(), Err: xattr.ENOATTR} // attribute not found
			}

			// 2. remove attribute
			delete(mpkAttribs, key)

			// 3. write back to file
			var d []byte
			d, err = msgpack.Marshal(mpkAttribs)
			if err != nil {
				return err
			}

			b.metrics.writes.Inc()
			err = renameio.WriteFile(b.MetadataPath(n), d, 0600)
			if err != nil {
				return err
			}
		} else {
			// remove from xattrs
			b.metrics.writes.Inc()
			err := xattr.Remove(path, key)
			if err != nil {
				return err
			}
		}
	} else {
		// remove from xattrs
		b.metrics.writes.Inc()
		err := xattr.Remove(path, key)
		if err != nil {
			return err
		}
	}

	// Update the cache with the new values
	_, err := b.getAll(ctx, n, false)
	return err
}

// IsMetaFile returns whether the given path represents a meta file
func (HybridBackend) IsMetaFile(path string) bool { return strings.HasSuffix(path, ".meta.lock") }

// Purge purges the data of a given path
func (b HybridBackend) Purge(ctx context.Context, n MetadataNode) error {
	path := n.InternalPath()
	_, err := os.Stat(path)
	if err == nil {
		unlock, err := b.Lock(n)
		if err != nil {
			return err
		}
		defer func() { _ = unlock() }()

		attribs, err := b.getAll(ctx, n, false)
		if err == nil {
			b.metrics.writes.Inc()
			for attr := range attribs {
				if strings.HasPrefix(attr, prefixes.OcPrefix) {
					_ = xattr.Remove(path, attr)
				}
			}
		}
	}

	return b.metaCache.RemoveMetadata(b.cacheKey(n))
}

// InvalidateCache drops the cached metadata of a node, so that the next read goes to disk
func (b HybridBackend) InvalidateCache(_ context.Context, n MetadataNode) error {
	return b.metaCache.Invalidate(b.cacheKey(n))
}

// Rename moves the data for a given path to a new path
func (b HybridBackend) Rename(oldNode, newNode MetadataNode) error {
	data := map[string][]byte{}
	err := b.metaCache.PullFromCache(b.cacheKey(oldNode), &data)
	if err == nil {
		err = b.metaCache.PushToCache(b.cacheKey(newNode), data)
		if err != nil {
			return err
		}
	}
	return b.metaCache.RemoveMetadata(b.cacheKey(oldNode))
}

// MetadataPath returns the path of the file holding the metadata for the given path
func (b HybridBackend) MetadataPath(n MetadataNode) string {
	base := b.metadataPathFunc(n)

	return filepath.Join(base, pathify(n.GetID(), 4, 2)+".mpk")
}

// LockfilePath returns the path of the lock file
func (b HybridBackend) LockfilePath(n MetadataNode) string {
	base := b.metadataPathFunc(n)

	return filepath.Join(base, "locks", n.GetID()+".mlock")
}

// Lock locks the metadata for the given path
func (b HybridBackend) Lock(n MetadataNode) (UnlockFunc, error) {
	if n.LockHeld() {
		return func() error { return nil }, nil
	}

	metaLockPath := b.LockfilePath(n)
	mlock, err := lockFile(n, metaLockPath, os.O_RDWR|os.O_CREATE, b.metrics)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// The lock file's parent directories don't exist yet (or anymore).
			// We may only create the space's metadata directories, never the
			// space's base directory itself: locking a node (i.e. the space
			// root) whose space has been removed (or has not been created yet)
			// must not resurrect the spaca.
			base := b.metadataPathFunc(n)
			if base == "" {
				return nil, err
			}
			// base is the space's metadata directory (e.g. <spaceRoot>/.oc-nodes).
			// Create it and the locks directory one level at a time: unlike MkdirAll,
			// Mkdir fails when the space root is removed concurrently.
			for _, dir := range []string{base, filepath.Dir(metaLockPath)} {
				if err = os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
					return nil, err
				}
			}
			mlock, err = lockFile(n, metaLockPath, os.O_RDWR|os.O_CREATE, b.metrics)
			if err != nil {
				return nil, err
			}
		} else {
			return nil, err
		}
	}
	n.SetLockHeld(true)
	return func() error {
		n.SetLockHeld(false)
		// Warning: do not remove the lockfile or we may lock the same file more than once, https://github.com/opencloud-eu/opencloud/issues/1793
		return mlock.Close()
	}, nil
}

// lockToRead locks n to read its metadata, like Lock. Under WithReadOnly, it doesn't create the
// lock file: it locks the lock file only if it exists, and doesn't lock otherwise, which locked
// tells.
func (b HybridBackend) lockToRead(ctx context.Context, n MetadataNode) (unlock UnlockFunc, locked bool, err error) {
	if !IsReadOnly(ctx) {
		unlock, err = b.Lock(n)
		return unlock, err == nil, err
	}
	mlock, locked, err := lockExisting(n, b.LockfilePath(n), os.O_RDWR, b.metrics)
	if err != nil {
		return nil, false, err
	}
	if !locked {
		return func() error { return nil }, false, nil
	}
	n.SetLockHeld(true)
	return func() error {
		n.SetLockHeld(false)
		return mlock.Close()
	}, true, nil
}

func (b HybridBackend) cacheKey(n MetadataNode) string {
	// rootPath is guaranteed to have no trailing slash
	// the cache key shouldn't begin with a slash as some stores drop it which can cause
	// confusion
	return n.GetSpaceID() + "/" + n.GetID()
}

func isOffloadingAttribute(key string) bool {
	return strings.HasPrefix(key, prefixes.GrantPrefix) ||
		strings.HasPrefix(key, prefixes.MetadataPrefix) ||
		strings.HasPrefix(key, prefixes.MetadataTypePrefix)
}

func pathify(id string, depth, width int) string {
	b := strings.Builder{}
	i := 0
	for ; i < depth; i++ {
		if len(id) <= i*width+width {
			break
		}
		b.WriteString(id[i*width : i*width+width])
		b.WriteRune(filepath.Separator)
	}
	b.WriteString(id[i*width:])
	return b.String()
}
