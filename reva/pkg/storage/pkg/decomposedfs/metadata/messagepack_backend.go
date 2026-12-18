// Copyright 2018-2023 CERN
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// In applying this license, CERN does not waive the privileges and immunities
// granted to it by virtue of its status as an Intergovernmental Organization
// or submit itself to any jurisdiction.

package metadata

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/renameio/v2"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/cache"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/pkg/xattr"
	"github.com/vmihailenco/msgpack/v5"
	"go.opentelemetry.io/otel/codes"
)

// MessagePackBackend persists the attributes in messagepack format inside the file
type MessagePackBackend struct {
	metaCache cache.FileMetadataCache
	metrics   *backendMetrics
}

// NewMessagePackBackend returns a new MessagePackBackend instance
func NewMessagePackBackend(o cache.Config) MessagePackBackend {
	return MessagePackBackend{
		metaCache: cache.GetFileMetadataCache(o),
		metrics:   newBackendMetrics("messagepack"),
	}
}

// Name returns the name of the backend
func (MessagePackBackend) Name() string { return "messagepack" }

// IdentifyPath returns the id and mtime of a file
func (b MessagePackBackend) IdentifyPath(_ context.Context, path string) (string, string, string, time.Time, error) {
	metaPath := filepath.Clean(path + ".mpk")
	b.metrics.reads.Inc()
	source, err := os.Open(metaPath)
	// // No cached entry found. Read from storage and store in cache
	if err != nil {
		return "", "", "", time.Time{}, err
	}
	msgBytes, err := io.ReadAll(source)
	if err != nil || len(msgBytes) == 0 {
		return "", "", "", time.Time{}, err

	}
	attribs := map[string][]byte{}
	err = msgpack.Unmarshal(msgBytes, &attribs)
	if err != nil {
		return "", "", "", time.Time{}, err
	}

	spaceID := attribs[prefixes.IDAttr]
	id := attribs[prefixes.IDAttr]
	parentID := attribs[prefixes.ParentidAttr]

	mtimeAttr := attribs[prefixes.MTimeAttr]
	mtime, err := time.Parse(time.RFC3339Nano, string(mtimeAttr))
	if err != nil {
		return "", "", "", time.Time{}, err
	}
	return string(spaceID), string(id), string(parentID), mtime, nil
}

// All reads all extended attributes for a node
func (b MessagePackBackend) All(ctx context.Context, n MetadataNode) (map[string][]byte, error) {
	return b.loadAttributes(ctx, n)
}

// Reload reads all extended attributes for a node from storage, never from the cache,
// and updates the cache with them
func (b MessagePackBackend) Reload(ctx context.Context, n MetadataNode) (map[string][]byte, error) {
	return b.readAttributes(ctx, n)
}

// Get an extended attribute value for the given key
func (b MessagePackBackend) Get(ctx context.Context, n MetadataNode, key string) ([]byte, error) {
	attribs, err := b.loadAttributes(ctx, n)
	if err != nil {
		return []byte{}, err
	}
	val, ok := attribs[key]
	if !ok {
		return []byte{}, &xattr.Error{Op: "mpk.get", Path: n.InternalPath(), Name: key, Err: xattr.ENOATTR}
	}
	return val, nil
}

// GetCached reads an attribute from the cache without falling back to disk.
func (b MessagePackBackend) GetCached(ctx context.Context, n MetadataNode, key string) ([]byte, bool) {
	attribs := map[string][]byte{}
	if err := b.metaCache.PullFromCache(b.cacheKey(n), &attribs); err != nil {
		return nil, false
	}
	val, ok := attribs[key]
	return val, ok
}

// GetInt64 reads a string as int64 from the xattrs
func (b MessagePackBackend) GetInt64(ctx context.Context, n MetadataNode, key string) (int64, error) {
	attribs, err := b.loadAttributes(ctx, n)
	if err != nil {
		return 0, err
	}
	val, ok := attribs[key]
	if !ok {
		return 0, &xattr.Error{Op: "mpk.get", Path: n.InternalPath(), Name: key, Err: xattr.ENOATTR}
	}
	i, err := strconv.ParseInt(string(val), 10, 64)
	if err != nil {
		return 0, err
	}
	return i, nil
}

// Set sets one attribute for the given path
func (b MessagePackBackend) Set(ctx context.Context, n MetadataNode, key string, val []byte) error {
	return b.SetMultiple(ctx, n, map[string][]byte{key: val})
}

// SetMultiple sets a set of attribute for the given path
func (b MessagePackBackend) SetMultiple(ctx context.Context, n MetadataNode, attribs map[string][]byte) error {
	return b.saveAttributes(ctx, n, attribs, nil)
}

// Remove an extended attribute key
func (b MessagePackBackend) Remove(ctx context.Context, n MetadataNode, key string) error {
	return b.saveAttributes(ctx, n, nil, []string{key})
}

func (b MessagePackBackend) saveAttributes(ctx context.Context, n MetadataNode, setAttribs map[string][]byte, deleteAttribs []string) error {
	var (
		err error
	)
	ctx, span := tracer.Start(ctx, "saveAttributes")
	defer func() {
		if err != nil {
			span.SetStatus(codes.Error, err.Error())
		} else {
			span.SetStatus(codes.Ok, "")
		}
		span.End()
	}()

	metaPath := b.MetadataPath(n)
	if !n.LockHeld() {
		unlock, err := b.Lock(n)
		if err != nil {
			return err
		}
		defer func() { _ = unlock() }()
	}
	// Read current state
	b.metrics.reads.Inc()
	_, subspan := tracer.Start(ctx, "os.ReadFile")
	var msgBytes []byte
	msgBytes, err = os.ReadFile(metaPath)
	subspan.End()
	attribs := map[string][]byte{}
	switch {
	case err != nil:
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	case len(msgBytes) == 0:
		// ugh. an empty file? bail out
		return errors.New("encountered empty metadata file")
	default:
		// only unmarshal if we read data
		err = msgpack.Unmarshal(msgBytes, &attribs)
		if err != nil {
			return err
		}
	}

	// prepare metadata
	for key, val := range setAttribs {
		attribs[key] = val
	}
	for _, key := range deleteAttribs {
		delete(attribs, key)
	}
	var d []byte
	d, err = msgpack.Marshal(attribs)
	if err != nil {
		return err
	}

	// overwrite file atomically
	b.metrics.writes.Inc()
	_, subspan = tracer.Start(ctx, "renameio.Writefile")
	err = renameio.WriteFile(metaPath, d, 0600)
	if err != nil {
		return err
	}
	subspan.End()

	_, subspan = tracer.Start(ctx, "metaCache.PushToCache")
	err = b.metaCache.PushToCache(b.cacheKey(n), attribs)
	subspan.End()
	return err
}

func (b MessagePackBackend) loadAttributes(ctx context.Context, n MetadataNode) (map[string][]byte, error) {
	ctx, span := tracer.Start(ctx, "loadAttributes")
	defer span.End()
	attribs := map[string][]byte{}
	err := b.metaCache.PullFromCache(b.cacheKey(n), &attribs)
	b.metrics.cacheLookup(err == nil)
	if err == nil {
		return attribs, err
	}

	// No cached entry found. Read from storage and store in cache
	return b.readAttributes(ctx, n)
}

// readAttributes reads the attributes of a node from storage and stores them in the cache
func (b MessagePackBackend) readAttributes(ctx context.Context, n MetadataNode) (map[string][]byte, error) {
	attribs := map[string][]byte{}
	metaPath := b.MetadataPath(n)

	b.metrics.reads.Inc()
	_, subspan := tracer.Start(ctx, "os.Open")
	source, err := os.Open(metaPath)
	subspan.End()
	if err != nil {
		if os.IsNotExist(err) {
			// some of the callers rely on ENOTEXISTS to be returned when the
			// actual file (not the metafile) does not exist in order to
			// determine whether a node exists or not -> stat the actual node
			_, subspan := tracer.Start(ctx, "os.Stat")
			_, err := os.Stat(n.InternalPath())
			subspan.End()
			if err != nil {
				return nil, err
			}
			return attribs, nil // no attributes set yet
		}
		return nil, err
	}

	_, subspan = tracer.Start(ctx, "io.ReadAll")
	msgBytes, err := io.ReadAll(source)
	_ = source.Close()
	subspan.End()
	if err != nil {
		return nil, err
	}
	if len(msgBytes) > 0 {
		err = msgpack.Unmarshal(msgBytes, &attribs)
		if err != nil {
			return nil, err
		}
	}

	_, subspan = tracer.Start(ctx, "metaCache.PushToCache")
	err = b.metaCache.PushToCache(b.cacheKey(n), attribs)
	subspan.End()
	if err != nil {
		return nil, err
	}

	return attribs, nil
}

// IsMetaFile returns whether the given path represents a meta file
func (MessagePackBackend) IsMetaFile(path string) bool {
	return strings.HasSuffix(path, ".mpk") || strings.HasSuffix(path, ".mlock")
}

// Purge purges the data of a given path
func (b MessagePackBackend) Purge(_ context.Context, n MetadataNode) error {
	if err := b.metaCache.RemoveMetadata(b.cacheKey(n)); err != nil {
		return err
	}

	b.metrics.writes.Inc()
	return os.Remove(b.MetadataPath(n))
}

// InvalidateCache drops the cached metadata of a node, so that the next read goes to disk
func (b MessagePackBackend) InvalidateCache(_ context.Context, n MetadataNode) error {
	return b.metaCache.Invalidate(b.cacheKey(n))
}

// Rename moves the data for a given path to a new path
func (b MessagePackBackend) Rename(oldNode, newNode MetadataNode) error {
	data := map[string][]byte{}
	err := b.metaCache.PullFromCache(b.cacheKey(oldNode), &data)
	if err == nil {
		err = b.metaCache.PushToCache(b.cacheKey(newNode), data)
		if err != nil {
			return err
		}
	}
	err = b.metaCache.RemoveMetadata(b.cacheKey(oldNode))
	if err != nil {
		return err
	}

	b.metrics.writes.Inc()
	return os.Rename(b.MetadataPath(oldNode), b.MetadataPath(newNode))
}

// MetadataPath returns the path of the file holding the metadata for the given path
func (MessagePackBackend) MetadataPath(n MetadataNode) string { return n.InternalPath() + ".mpk" }

// LockfilePath returns the path of the lock file
func (MessagePackBackend) LockfilePath(n MetadataNode) string { return n.InternalPath() + ".mlock" }

// Lock locks the metadata for the given path
func (b MessagePackBackend) Lock(n MetadataNode) (UnlockFunc, error) {
	if n.LockHeld() {
		return func() error { return nil }, nil
	}

	metaLockPath := b.LockfilePath(n)
	mlock, err := lockFile(n, metaLockPath, os.O_RDWR|os.O_CREATE, b.metrics)
	if err != nil {
		return nil, err
	}
	n.SetLockHeld(true)
	return func() error {
		n.SetLockHeld(false)
		// Warning: do not remove the lockfile or we may lock the same file more than once, https://github.com/opencloud-eu/opencloud/issues/1793
		return mlock.Close()
	}, nil
}

func (b MessagePackBackend) cacheKey(n MetadataNode) string {
	return n.GetSpaceID() + "/" + n.GetID()
}
