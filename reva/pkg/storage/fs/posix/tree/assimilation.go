// Copyright 2018-2021 CERN
// Copyright 2025 OpenCloud GmbH <mail@opencloud.eu>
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

package tree

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/pkg/errors"
	"github.com/pkg/xattr"
	"github.com/rs/zerolog/log"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"

	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/watcher"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/internal/goroutinelock"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

var (
	_errSkipAlreadyKnown = errors.New("skip already known item")
)

type ScanDebouncer struct {
	after      time.Duration
	f          func(item scanItem)
	pending    sync.Map
	inProgress sync.Map

	mutex sync.Mutex
}

type queueItem struct {
	item  scanItem
	timer *time.Timer
}

func dirtyFlag() string { return prefixes.OcPrefix + "dirty" }

type assimilationNode struct {
	path    string
	nodeId  string
	spaceID string
	lock    goroutinelock.Lock
}

func (d *assimilationNode) GetID() string {
	return d.nodeId
}

func (d *assimilationNode) GetSpaceID() string {
	return d.spaceID
}

func (d *assimilationNode) InternalPath() string {
	return d.path
}

func (d *assimilationNode) LockHeld() bool {
	return d.lock.Held()
}

func (d *assimilationNode) SetLockHeld(held bool) {
	if held {
		d.lock.Hold()
		return
	}
	d.lock.Release()
}

// NewScanDebouncer returns a new SpaceDebouncer instance
func NewScanDebouncer(d time.Duration, f func(item scanItem)) *ScanDebouncer {
	return &ScanDebouncer{
		after:      d,
		f:          f,
		pending:    sync.Map{},
		inProgress: sync.Map{},
	}
}

// Debounce restarts the debounce timer for the given space
func (d *ScanDebouncer) Debounce(item scanItem) {
	if d.after == 0 {
		d.f(item)
		return
	}

	d.mutex.Lock()
	defer d.mutex.Unlock()

	path := item.Path
	recurse := item.Recurse
	if i, ok := d.pending.Load(item.Path); ok {
		AssimilationPendingTasks.Dec()
		queueItem := i.(*queueItem)
		recurse = recurse || queueItem.item.Recurse
		queueItem.timer.Stop()
	}

	AssimilationPendingTasks.Inc()
	d.pending.Store(item.Path, &queueItem{
		item: item,
		timer: time.AfterFunc(d.after, func() {
			if _, ok := d.inProgress.Load(path); ok {
				// Reschedule this run for when the previous run has finished
				d.mutex.Lock()
				if i, ok := d.pending.Load(path); ok {
					i.(*queueItem).timer.Reset(d.after)
				}

				d.mutex.Unlock()
				return
			}

			AssimilationPendingTasks.Dec()
			d.pending.Delete(path)
			d.inProgress.Store(path, true)
			defer d.inProgress.Delete(path)
			d.f(scanItem{
				Path:    path,
				Recurse: recurse,
			})
		}),
	})
}

// InProgress returns true if the given path is currently being processed
func (d *ScanDebouncer) InProgress(path string) bool {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	if _, ok := d.pending.Load(path); ok {
		return true
	}

	_, ok := d.inProgress.Load(path)
	return ok
}

// Pending returns true if the given path is currently pending to be processed
func (d *ScanDebouncer) Pending(path string) bool {
	d.mutex.Lock()
	defer d.mutex.Unlock()

	_, ok := d.pending.Load(path)
	return ok
}

func (t *Tree) workScanQueue() {
	for i := 0; i < t.options.MaxConcurrency; i++ {
		go func() {
			for {
				var item scanItem
				select {
				case item = <-t.scanQueue:
				case <-t.ctx.Done():
					return
				}

				err := t.assimilate(item)
				if err != nil {
					if errors.Is(err, _errSkipAlreadyKnown) {
						log.Trace().Err(err).Str("path", item.Path).Msg("skip already known item")
						continue
					}
					log.Error().Err(err).Str("path", item.Path).Msg("failed to assimilate item")
					continue
				}

				if item.RefreshParent {
					err = t.WarmupIDCache(filepath.Dir(item.Path), true, true)
					if err != nil {
						log.Error().Err(err).Str("path", item.Path).Msg("failed to warmup id cache")
					}
				}

				if item.Recurse {
					err = t.WarmupIDCache(item.Path, true, true)
					if err != nil {
						log.Error().Err(err).Str("path", item.Path).Msg("failed to warmup id cache")
					}
				}
			}
		}()
	}
}

// Scan scans the given path and updates the id chache
func (t *Tree) Scan(path string, action watcher.EventAction, isDir bool) error {
	// cases:
	switch action {
	case watcher.ActionCreate:
		t.log.Debug().Str("path", path).Bool("isDir", isDir).Msg("scanning path (ActionCreate)")
		if !isDir {
			// 1. New file (could be emitted as part of a new directory)
			//	 -> assimilate file
			//   -> scan parent directory recursively to update tree size and catch nodes that weren't covered by an event
			AssimilationCounter.WithLabelValues(_labelFile, _labelAdded).Inc()
			if !t.scanDebouncer.Pending(filepath.Dir(path)) {
				// Use RefreshParent instead of scanning the parent recursively so that it can be skipped if
				// the current state is already known (based on the mtime on disk vs. metadata)
				t.scanDebouncer.Debounce(scanItem{
					Path:          path,
					RefreshParent: true,
				})
			}
			if err := t.setDirty(filepath.Dir(path), true); err != nil {
				t.log.Error().Err(err).Str("path", path).Bool("isDir", isDir).Msg("failed to mark directory as dirty")
			}
		} else {
			// 2. New directory
			//  -> scan directory
			if err := t.setDirty(path, true); err != nil {
				t.log.Error().Err(err).Str("path", path).Bool("isDir", isDir).Msg("failed to mark directory as dirty")
			}
			AssimilationCounter.WithLabelValues(_labelDir, _labelAdded).Inc()
			t.scanDebouncer.Debounce(scanItem{
				Path:    path,
				Recurse: true,
			})
		}

	case watcher.ActionUpdate:
		t.log.Debug().Str("path", path).Bool("isDir", isDir).Msg("scanning path (ActionUpdate)")
		// 3. Updated file
		//   -> update file unless parent directory is being rescanned
		if !t.scanDebouncer.InProgress(filepath.Dir(path)) {
			t.scanDebouncer.Debounce(scanItem{
				Path: path,
			})
		}

		if !isDir {
			AssimilationCounter.WithLabelValues(_labelFile, _labelUpdated).Inc()
		} else {
			AssimilationCounter.WithLabelValues(_labelDir, _labelUpdated).Inc()
		}

	case watcher.ActionMove:
		t.log.Debug().Str("path", path).Bool("isDir", isDir).Msg("scanning path (ActionMove)")
		// 4. Moved file
		//   -> update file
		// 5. Moved directory
		//   -> update directory and all children
		t.scanDebouncer.Debounce(scanItem{
			Path:    path,
			Recurse: isDir,
		})

		if !isDir {
			AssimilationCounter.WithLabelValues(_labelFile, _labelMoved).Inc()
		} else {
			AssimilationCounter.WithLabelValues(_labelDir, _labelMoved).Inc()
		}

	case watcher.ActionMoveFrom:
		t.log.Debug().Str("path", path).Bool("isDir", isDir).Msg("scanning path (ActionMoveFrom)")
		// 6. file/directory moved out of the watched directory
		//   -> remove from caches

		// remember the id of the moved away item
		spaceID, nodeID, err := t.lookup.IDsForPath(context.Background(), path)
		if err == nil {
			err = t.lookup.IDHistoryCache.Set(context.Background(), spaceID, nodeID, path)
			if err != nil {
				t.log.Error().Err(err).Str("path", path).Msg("failed to cache the id of the moved item")
			}
		}

		err = t.HandleFileDelete(path, false) // Do not send a item-trashed SSE in case of moves. They trigger a item-renamed event instead.
		if err != nil {
			t.log.Error().Err(err).Str("path", path).Bool("isDir", isDir).Msg("failed to handle moved away item")
		}

		// We do not do metrics here because this has been handled in `ActionMove`

	case watcher.ActionDelete:
		t.log.Debug().Str("path", path).Bool("isDir", isDir).Msg("handling deleted item")

		// 7. Deleted file or directory
		//   -> update parent and all children

		err := t.HandleFileDelete(path, true)
		if err != nil {
			t.log.Error().Err(err).Str("path", path).Bool("isDir", isDir).Msg("failed to handle deleted item")
		}

		t.scanDebouncer.Debounce(scanItem{
			Path:    filepath.Dir(path),
			Recurse: true,
		})

		if !isDir {
			AssimilationCounter.WithLabelValues(_labelFile, _labelDeleted).Inc()
		} else {
			AssimilationCounter.WithLabelValues(_labelDir, _labelDeleted).Inc()
		}
	}

	return nil
}

func (t *Tree) HandleFileDelete(path string, sendSSE bool) error {
	spaceID, id, err := t.lookup.IDsForPath(context.Background(), path)
	if err != nil {
		return err
	}
	n := node.NewBaseNode(spaceID, id, t.lookup)
	if n.InternalPath() != path {
		return fmt.Errorf("internal path does not match path")
	}
	_, err = os.Stat(path)
	if err == nil || !os.IsNotExist(err) {
		t.log.Info().Str("path", path).Msg("file that was about to be cleared still exists/exists again. We'll leave it alone")
		return nil
	}

	// purge metadata
	if err := t.lookup.IDCache.DeleteByPath(context.Background(), path); err != nil {
		t.log.Error().Err(err).Str("path", path).Msg("could not delete id cache entry by path")
	}
	if err := t.lookup.MetadataBackend().Purge(context.Background(), n); err != nil {
		t.log.Error().Err(err).Str("path", path).Msg("could not purge metadata")
	}

	if err = t.setDirty(filepath.Dir(path), true); err != nil {
		t.log.Error().Err(err).Str("path", path).Msg("could not set dirty flag")
	}

	if !sendSSE {
		return nil
	}

	parentNode, err := t.getNodeForPath(filepath.Dir(path))
	if err != nil {
		return err
	}
	t.PublishEvent(events.ItemTrashed{
		Owner: parentNode.Owner(),
		Ref: &provider.Reference{
			ResourceId: &provider.ResourceId{
				StorageId: t.options.MountID,
				SpaceId:   n.SpaceID,
				OpaqueId:  parentNode.ID,
			},
			Path: filepath.Base(path),
		},
		ID: &provider.ResourceId{
			StorageId: t.options.MountID,
			SpaceId:   n.SpaceID,
			OpaqueId:  n.ID,
		},
		Timestamp: utils.TSNow(),
	})

	return nil
}

func (t *Tree) getNodeForPath(path string) (*node.Node, error) {
	spaceID, nodeID, err := t.lookup.IDsForPath(context.Background(), path)
	if err != nil {
		return nil, err
	}

	return node.ReadNode(context.Background(), t.lookup, spaceID, nodeID, path, false, nil, false)
}

func (t *Tree) findSpaceId(path string) (string, error) {
	// find the space id, scope by the according user
	spaceCandidate := path
	for strings.HasPrefix(spaceCandidate, t.options.Root) {
		// jail at root
		if t.Ignorer.IsRootPath(spaceCandidate) {
			return "", ErrRootReached
		}

		spaceID, _, err := t.lookup.IDsForPath(context.Background(), spaceCandidate)
		if err == nil && len(spaceID) > 0 {
			if t.options.UseSpaceGroups {
				// set the uid and gid for the space
				fi, err := os.Stat(spaceCandidate)
				if err != nil {
					return "", err
				}
				sys := fi.Sys().(*syscall.Stat_t)
				gid := int(sys.Gid)
				_, err = t.userMapper.ScopeUserByIds(-1, gid)
				if err != nil {
					return "", err
				}
			}

			return spaceID, nil
		}
		spaceCandidate = filepath.Dir(spaceCandidate)
	}
	return "", fmt.Errorf("could not find space for path %s", path)
}

func (t *Tree) generateTempNodeId(path string) string {
	if len(path) < 240 {
		return strings.ReplaceAll(strings.TrimPrefix(path, "/"), "/", "-")
	} else {
		// Use sha256 if path too long
		pathHash := fmt.Sprintf("%x", sha256.Sum256([]byte(path)))
		t.log.Info().Str("path", path).Msg("path too long, using sha256 as lock: " + pathHash)
		return pathHash
	}
}

func (t *Tree) assimilate(item scanItem) error {
	t.log.Debug().Str("path", item.Path).Bool("recurse", item.Recurse).Msg("assimilate")
	var err error

	spaceID, id, parentID, _, err := t.lookup.MetadataBackend().IdentifyPath(context.Background(), item.Path)
	if err != nil {
		return err
	}
	if repaired, err := t.repairMoveAcrossSpaces(context.Background(), item.Path, pathIdentity{spaceID, id, parentID}, "", ""); err != nil {
		t.log.Error().Err(err).Str("path", item.Path).Msg("could not finish a move into another space")
	} else if repaired {
		if spaceID, id, _, _, err = t.lookup.MetadataBackend().IdentifyPath(context.Background(), item.Path); err != nil {
			return err
		}
	}

	if spaceID == "" {
		// node didn't have a space ID attached. try to find it by walking up the path on disk
		spaceID, err = t.findSpaceId(filepath.Dir(item.Path))
		switch {
		// ignore if we reached the root without finding a space
		case errors.Is(err, ErrRootReached):
			return nil
		case err != nil:
			return err
		}
	}

	fi, err := os.Lstat(item.Path)
	if err != nil {
		return err
	}
	if !fi.IsDir() && !fi.Mode().IsRegular() {
		t.log.Trace().Str("path", item.Path).Msg("skipping non-regular file")
		return nil
	}

	if id != "" {
		// the file has an id set, we already know it from the past

		// lock the file for re-assimilation
		assimilationNode := &assimilationNode{
			spaceID: spaceID,
			nodeId:  id,
			path:    item.Path,
		}

		unlock, err := t.lookup.MetadataBackend().Lock(assimilationNode)
		if err != nil {
			return errors.Wrap(err, "failed to lock item for assimilation")
		}
		locked := true
		defer func() {
			if !locked {
				return
			}
			_ = unlock()
		}()

		// read the metadata and the file again now that we hold the lock. The previous holder may have changed
		// both, e.g. an upload sets the mtime on disk before it writes the mtime attribute.
		_, _, parentID, mtime, err := t.lookup.MetadataBackend().IdentifyPath(context.Background(), item.Path)
		if err != nil {
			return err
		}
		fi, err = os.Lstat(item.Path)
		if err != nil {
			return err
		}
		// another process can have assimilated the item. Reload the stale cache before the code below reads from it.
		t.reloadStaleCache(assimilationNode, mtime, item.reloaded)

		previousPath, err := t.lookup.GetCachedID(context.Background(), spaceID, id)
		if previousPath == "" || err != nil {
			previousPath, err = t.lookup.IDHistoryCache.Get(context.Background(), spaceID, id)
		}

		// compare metadata mtime with actual mtime. if it matches AND the path hasn't changed (move operation)
		// we can skip the assimilation because the file was handled by us. A stored name or parent that differs from
		// the disk means a rename or a move was missed, even if the id cache already has the new path.
		if previousPath == item.Path && mtime.Equal(fi.ModTime()) && !t.metadataIsStale(item.Path) {
			return _errSkipAlreadyKnown
		}

		// was it moved or copied/restored with a clashing id?
		if err == nil && len(parentID) > 0 && previousPath != item.Path {
			_, err := os.Stat(previousPath)
			if err == nil {
				// this id clashes with an existing item -> clear metadata and re-assimilate
				t.log.Debug().Str("path", item.Path).Msg("ID clash detected, purging metadata and re-assimilating")

				err := unlock()
				if err != nil {
					t.log.Error().Err(err).Str("path", item.Path).Msg("could not unlock item for assimilation")
				}
				locked = false
				if err := t.lookup.MetadataBackend().Purge(context.Background(), assimilationNode); err != nil {
					t.log.Error().Err(err).Str("path", item.Path).Msg("could not purge metadata")
				}
				go func() {
					if err := t.assimilate(scanItem{Path: item.Path}); err != nil {
						t.log.Error().Err(err).Str("path", item.Path).Msg("could not re-assimilate")
					}
				}()
			} else {
				// this is a move
				t.log.Debug().Str("path", item.Path).Msg("move detected")

				if err := t.lookup.CacheID(context.Background(), spaceID, id, item.Path); err != nil {
					t.log.Error().Err(err).Str("spaceID", spaceID).Str("id", id).Str("path", item.Path).Msg("could not cache id")
				}
				_, attrs, err := t.updateFile(item.Path, id, spaceID, fi)
				if err != nil {
					return err
				}

				// Delete the path entry using DeletePath(reverse lookup), not the whole entry pair.
				if err := t.lookup.IDCache.DeletePath(context.Background(), previousPath); err != nil {
					t.log.Error().Err(err).Str("path", previousPath).Msg("could not delete id cache entry by path")
				}

				// a walk visits the children and calculates the sizes itself
				if fi.IsDir() && item.reloaded == nil {
					// if it was moved and it is a directory we need to propagate the move
					go func() {
						if err := t.WarmupIDCache(item.Path, false, false); err != nil {
							t.log.Error().Err(err).Str("path", item.Path).Msg("could not warmup id cache")
						}
					}()
				}

				newParentID := attrs.String(prefixes.ParentidAttr)
				if len(parentID) > 0 {
					ref := &provider.Reference{
						ResourceId: &provider.ResourceId{
							StorageId: t.options.MountID,
							SpaceId:   spaceID,
							OpaqueId:  newParentID,
						},
						Path: filepath.Base(item.Path),
					}
					oldRef := &provider.Reference{
						ResourceId: &provider.ResourceId{
							StorageId: t.options.MountID,
							SpaceId:   spaceID,
							OpaqueId:  parentID,
						},
						Path: filepath.Base(previousPath),
					}
					t.PublishEvent(events.ItemMoved{
						Ref:          ref,
						OldReference: oldRef,
						Timestamp:    utils.TSNow(),
					})
				}
			}
		} else {
			// This item had already been assimilated in the past. Update the path
			t.log.Debug().Str("path", item.Path).Msg("updating cached path")
			if err := t.lookup.CacheID(context.Background(), spaceID, id, item.Path); err != nil {
				t.log.Error().Err(err).Str("spaceID", spaceID).Str("id", id).Str("path", item.Path).Msg("could not cache id")
			}

			fi, attrs, err := t.updateFile(item.Path, id, spaceID, fi)
			if err != nil {
				return err
			}

			if !fi.IsDir() {
				ref := &provider.Reference{
					ResourceId: &provider.ResourceId{
						StorageId: t.options.MountID,
						SpaceId:   spaceID,
						OpaqueId:  id,
					},
				}
				parentResourceID := &provider.ResourceId{
					StorageId: t.options.MountID,
					SpaceId:   ref.ResourceId.SpaceId,
					OpaqueId:  string(attrs[prefixes.ParentidAttr]),
				}
				if fi.Size() == 0 {
					t.PublishEvent(events.FileTouched{
						Ref:       ref,
						ParentID:  parentResourceID,
						Timestamp: utils.TSNow(),
					})
				} else {
					t.PublishEvent(events.UploadReady{
						FileRef:    ref,
						ParentID:   parentResourceID,
						ResourceID: ref.ResourceId,
						Timestamp:  utils.TSNow(),
						IsVersion:  true,
					})
				}
			}
		}
	} else {
		t.log.Debug().Str("path", item.Path).Msg("new item detected")
		assimilationNode := &assimilationNode{
			spaceID: spaceID,
			// Use the path as the node ID (which is used for calculating the lock file path) since we do not have an ID yet
			// In the case path is too long, we do sha256 and extract first 240 characters
			nodeId: t.generateTempNodeId(item.Path),
		}
		unlock, err := t.lookup.MetadataBackend().Lock(assimilationNode)
		if err != nil {
			return err
		}
		defer func() { _ = unlock() }()

		// check if the file got an ID while we were waiting for the lock
		_, id, _, _, err = t.lookup.MetadataBackend().IdentifyPath(context.Background(), item.Path)
		if err != nil {
			return err
		}
		if id != "" {
			// file was assimilated by another thread while we were waiting for the lock
			t.log.Debug().Str("path", item.Path).Msg("file was assimilated by another thread")
			return nil
		}

		// assimilate new file
		newId := uuid.New().String()
		fi, attrs, err := t.updateFile(item.Path, newId, spaceID, nil)
		if err != nil {
			return err
		}

		var parentId *provider.ResourceId
		if len(attrs[prefixes.ParentidAttr]) > 0 {
			parentId = &provider.ResourceId{
				StorageId: t.options.MountID,
				SpaceId:   spaceID,
				OpaqueId:  string(attrs[prefixes.ParentidAttr]),
			}
		}
		ref := &provider.Reference{
			ResourceId: &provider.ResourceId{
				StorageId: t.options.MountID,
				SpaceId:   spaceID,
				OpaqueId:  newId,
			},
		}
		if fi.IsDir() {
			t.PublishEvent(events.ContainerCreated{
				Ref:       ref,
				ParentID:  parentId,
				Timestamp: utils.TSNow(),
			})
		} else {
			if fi.Size() == 0 {
				t.PublishEvent(events.FileTouched{
					Ref:       ref,
					ParentID:  parentId,
					Timestamp: utils.TSNow(),
				})
			} else {
				t.PublishEvent(events.UploadReady{
					FileRef:    ref,
					ParentID:   parentId,
					ResourceID: ref.ResourceId,
					Timestamp:  utils.TSNow(),
					IsVersion:  false,
				})
			}
		}
	}
	return nil
}

// updateFile updates the metadata of the given file and returns the new file info and attributes
// The according file is supposed to be locked for assimilation already when calling this function
func (t *Tree) updateFile(path, id, spaceID string, fi fs.FileInfo) (fs.FileInfo, node.Attributes, error) {
	retries := 1
	parentID := ""
	bn := &assimilationNode{spaceID: spaceID, nodeId: id, path: path}
	bn.SetLockHeld(true)
assimilate:
	if id != spaceID {
		// read parent
		var err error
		_, parentID, err = t.lookup.IDsForPath(context.Background(), filepath.Dir(path))
		if err != nil {
			return nil, nil, fmt.Errorf("failed to read parent id")
		}
		parentAttribs, err := t.lookup.MetadataBackend().All(context.Background(), node.NewBaseNode(spaceID, parentID, t.lookup))
		if err != nil {
			return nil, nil, fmt.Errorf("failed to read parent item attributes")
		}

		if len(parentAttribs) == 0 || len(parentAttribs[prefixes.IDAttr]) == 0 {
			if retries == 0 {
				return nil, nil, fmt.Errorf("got empty parent attribs even after assimilating")
			}

			// assimilate parent first
			err = t.assimilate(scanItem{Path: filepath.Dir(path)})
			if err != nil {
				return nil, nil, err
			}

			// retry
			retries--
			goto assimilate
		}
		parentID = string(parentAttribs[prefixes.IDAttr])
	}

	// assimilate file
	if fi == nil {
		var err error
		fi, err = os.Stat(path)
		if err != nil {
			return nil, nil, errors.Wrap(err, "failed to stat item")
		}
	}

	attrs, err := t.lookup.MetadataBackend().All(context.Background(), bn)
	if err != nil && !metadata.IsAttrUnset(err) {
		return nil, nil, errors.Wrap(err, "failed to get item attribs")
	}
	previousAttribs := node.Attributes(attrs)

	attributes := node.Attributes{
		prefixes.IDAttr:   []byte(id),
		prefixes.NameAttr: []byte(filepath.Base(path)),
	}
	if len(parentID) > 0 {
		attributes[prefixes.ParentidAttr] = []byte(parentID)
	}

	var n *node.Node
	sizeDiff := int64(0)
	if fi.IsDir() {
		// The Space's name attribute might not match the directory name. Use the name as
		// it was set before. Also the space root doesn't have a 'type' attribute
		// currently so only set it for normal directories.
		if t.Ignorer.IsSpaceRoot(path) {
			if previousAttribs != nil && previousAttribs[prefixes.NameAttr] != nil {
				attributes[prefixes.NameAttr] = previousAttribs[prefixes.NameAttr]
			}
		} else {
			attributes.SetInt64(prefixes.TypeAttr, int64(provider.ResourceType_RESOURCE_TYPE_CONTAINER))
		}
		attributes.SetInt64(prefixes.TreesizeAttr, 0)
		if previousAttribs != nil && previousAttribs[prefixes.TreesizeAttr] != nil {
			attributes[prefixes.TreesizeAttr] = previousAttribs[prefixes.TreesizeAttr]
		}
		attributes[prefixes.PropagationAttr] = []byte("1")
		treeSize, err := attributes.Int64(prefixes.TreesizeAttr)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to parse treesize")
		}
		n = node.New(spaceID, id, parentID, filepath.Base(path), treeSize, "", provider.ResourceType_RESOURCE_TYPE_CONTAINER, nil, t.lookup)
	} else {
		// CalculateChecksums reads the whole file, so skip an unchanged file that recently failed after
		// this point, e.g. because the service user can't set its xattrs
		if err := t.assimilationFailures.Recent(path, fi); err != nil {
			return nil, nil, err
		}
		// Record sees err because every failure below assigns it before returning
		defer func() { t.assimilationFailures.Record(path, fi, err) }()

		sha1h, md5h, adler32h, err := node.CalculateChecksums(context.Background(), path)
		if err == nil {
			attributes[prefixes.ChecksumPrefix+"sha1"] = sha1h.Sum(nil)
			attributes[prefixes.ChecksumPrefix+"md5"] = md5h.Sum(nil)
			attributes[prefixes.ChecksumPrefix+"adler32"] = adler32h.Sum(nil)
		}

		blobID := uuid.NewString()
		attributes.SetString(prefixes.BlobIDAttr, blobID)
		attributes.SetInt64(prefixes.BlobsizeAttr, fi.Size())
		attributes.SetInt64(prefixes.TypeAttr, int64(provider.ResourceType_RESOURCE_TYPE_FILE))
		n = node.New(spaceID, id, parentID, filepath.Base(path), fi.Size(), blobID, provider.ResourceType_RESOURCE_TYPE_FILE, nil, t.lookup)
		n.SpaceRoot = &node.Node{
			BaseNode: *node.NewBaseNode(spaceID, spaceID, t.lookup),
			Exists:   true,
		}

		prevBlobSize, err := previousAttribs.Int64(prefixes.BlobsizeAttr)
		if err != nil || prevBlobSize < 0 {
			prevBlobSize = 0
		}
		if prevBlobSize != fi.Size() {
			sizeDiff = fi.Size() - prevBlobSize
		}
	}
	attributes.SetTime(prefixes.MTimeAttr, fi.ModTime())

	n.SpaceRoot = &node.Node{
		BaseNode: *node.NewBaseNode(spaceID, spaceID, t.lookup),
		Exists:   true,
	}

	if !fi.IsDir() && t.options.EnableFSRevisions {
		go func() {
			// Copy the previous current version to a revision
			currentNode := node.NewBaseNode(n.SpaceID, n.ID+node.CurrentIDDelimiter, t.lookup)
			currentNode.SetLockHeld(true)

			currentPath := currentNode.InternalPath()
			stat, err := os.Stat(currentPath)
			if err == nil {
				// Named after the mtime of '.CURRENT', i.e. the time the content it preserves was
				// copied there, when the previous change was picked up (normally right after that
				// content was written), not after the time of this change.
				version := stat.ModTime().UTC().Format(time.RFC3339Nano)
				revisionPath := t.lookup.VersionPath(n.SpaceID, n.ID, version)

				err = os.Rename(currentPath, revisionPath)
				if err != nil {
					t.log.Error().Err(err).Str("path", path).Str("revisionPath", revisionPath).Msg("could not create revision")
					return
				}
				// The revision cleanup goes by the time a revision was created, i.e. the time
				// of this change, not by its name, see node.RevisionCreatedAttr. Without it, the
				// cleanup estimates that time, so a failure here is only logged.
				revisionNode := node.NewBaseNode(n.SpaceID, n.ID+node.RevisionIDDelimiter+version, t.lookup)
				if err := node.SetRevisionCreated(context.Background(), t.lookup.MetadataBackend(), revisionNode, time.Now()); err != nil {
					t.log.Warn().Err(err).Str("path", path).Str("revisionPath", revisionPath).Msg("could not record when the revision was created")
				}

				// A change on disk has just created a revision, apply the revision cleanup
				// strategy (see package revisioncleanup). This is the only trigger for those
				// revisions: they are created by the rename above and never go through
				// CreateRevision or the upload code, where the other triggers are.
				// It runs when this goroutine is done, after the new content was copied to
				// '.CURRENT' below (or that failed): '.CURRENT' is missing from the rename above
				// until then, and a change on disk in between would find no '.CURRENT' to create
				// a revision from, so the cleanup must not make that window any longer.
				// The cleanup takes the node lock itself. If the assimilation that started this
				// goroutine still holds it, the cleanup just waits, as nothing waits for this
				// goroutine there is no deadlock.
				// context.Background() carries no logger, pass t.log on or the cleanup's
				// logging would be lost.
				// The cleanup is handed the ids, not n: n is still used by the assimilation
				// that started this goroutine, and a node caches state without locking.
				// HandleRevisionCreatedByID reads a node of its own only to clean it up: not
				// at all if the cleanup is disabled, and in the background only in the worker.
				defer func() {
					ctx := appctx.WithLogger(context.Background(), t.log)
					t.revisionsCleanup.HandleRevisionCreatedByID(ctx, n.SpaceID, n.ID)
				}()
			}

			// Copy the new version to the current version
			if err := os.MkdirAll(filepath.Dir(currentPath), 0700); err != nil {
				t.log.Error().Err(err).Str("path", path).Str("currentPath", currentPath).Msg("could not create base path for current file")
				return
			}

			w, err := os.OpenFile(currentPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
			if err != nil {
				t.log.Error().Err(err).Str("path", path).Str("currentPath", currentPath).Msg("could not open current path for writing")
				return
			}
			defer func() {
				_ = w.Close()
			}()
			r, err := os.OpenFile(path, os.O_RDONLY, 0600)
			if err != nil {
				t.log.Error().Err(err).Str("path", path).Msg("could not open file for reading")
				return
			}
			defer func() {
				_ = r.Close()
			}()

			_, err = io.Copy(w, r)
			if err != nil {
				t.log.Error().Err(err).Str("currentPath", currentPath).Str("path", path).Msg("could not copy new version to current version")
				return
			}

			err = t.lookup.CopyMetadata(context.Background(), n, currentNode, func(attributeName string, value []byte) (newValue []byte, copy bool) {
				return value, strings.HasPrefix(attributeName, prefixes.ChecksumPrefix) ||
					attributeName == prefixes.TypeAttr ||
					attributeName == prefixes.BlobIDAttr ||
					attributeName == prefixes.BlobsizeAttr
			})
			if err != nil {
				t.log.Error().Err(err).Str("currentPath", currentPath).Str("path", path).Msg("failed to copy xattrs to 'current' file")
				return
			}
		}()
	}

	t.log.Debug().Str("path", path).Interface("attributes", attributes).Msg("setting attributes")
	err = t.lookup.MetadataBackend().SetMultiple(context.Background(), bn, attributes)
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed to set attributes")
	}

	// only propagate once the attributes are stored. If storing them failed after propagating, the file
	// would still have no blobsize and the next attempt would propagate its whole size again.
	err = t.Propagate(context.Background(), n, sizeDiff)
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed to propagate")
	}

	// clear the status attribute if it was set before, if there was any upload to this file in progress
	// it needs notice that this file was changes meanwhile.
	if _, ok := previousAttribs[prefixes.StatusPrefix]; ok {
		err = t.lookup.MetadataBackend().Remove(context.Background(), bn, prefixes.StatusPrefix)
		if err != nil {
			return nil, nil, errors.Wrap(err, "failed to clear status attribute")
		}

	}
	if err := t.lookup.CacheID(context.Background(), spaceID, id, path); err != nil {
		t.log.Error().Err(err).Str("spaceID", spaceID).Str("id", id).Str("path", path).Msg("could not cache id")
	}

	return fi, attributes, nil
}

// WarmupIDCache warms up the id cache
func (t *Tree) WarmupIDCache(root string, assimilate, onlyDirty bool) error {
	root = filepath.Clean(root)
	reloaded := newReloadedNodes()
	spaceID := ""

	scopeSpace := func(spaceCandidate string) error {
		if !t.options.UseSpaceGroups {
			return nil
		}

		// set the uid and gid for the space
		fi, err := os.Stat(spaceCandidate)
		if err != nil {
			return err
		}
		sys := fi.Sys().(*syscall.Stat_t)
		gid := int(sys.Gid)
		_, err = t.userMapper.ScopeUserByIds(-1, gid)
		return err
	}

	folders := map[string][2]string{}

	sizes := make(map[string]int64)
	addToParents := func(path string, size int64) {
		for dir := path; dir != root; {
			dir = filepath.Clean(filepath.Dir(dir))
			sizes[dir] += size
		}
	}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		// skip irrelevant files
		if t.Ignorer.IsIgnored(path) {
			switch {
			case t.Ignorer.IsSpaceRoot(path):
				// ignore the space root itself, but do not skip the whole tree
				return nil
			case t.Ignorer.IsRootPath(path):
				// ignor the root path itself, but do not skip the whole tree
				return nil
			case info.IsDir():
				return filepath.SkipDir
			default:
				return nil
			}
		}

		if !info.IsDir() && !info.Mode().IsRegular() {
			t.log.Trace().Str("path", path).Msg("skipping non-regular file")
			return nil
		}

		// calculate tree sizes
		if !info.IsDir() {
			addToParents(path, info.Size())
		} else {
			if onlyDirty {
				dirty, err := t.isDirty(path)
				if err != nil {
					return err
				}
				if !dirty {
					// the stored tree size of a clean directory is still valid. Count it for the
					// parents instead of overwriting it with the size of the files we skip.
					if size, ok := t.storedTreeSize(path); ok {
						addToParents(path, size)
						return filepath.SkipDir
					}
					// without a valid stored tree size, walk the directory to calculate it
				}
			}
			sizes[path] += 0 // Make sure to set the size to 0 for empty directories
		}

		nodeSpaceID, id, parentID, mtime, err := t.lookup.MetadataBackend().IdentifyPath(context.Background(), path)
		if err == nil {
			parent := folders[filepath.Dir(path)]
			if repaired, repairErr := t.repairMoveAcrossSpaces(context.Background(), path, pathIdentity{nodeSpaceID, id, parentID}, parent[0], parent[1]); repairErr != nil {
				t.log.Error().Err(repairErr).Str("path", path).Msg("could not finish a move into another space")
			} else if repaired {
				nodeSpaceID, id, parentID, mtime, err = t.lookup.MetadataBackend().IdentifyPath(context.Background(), path)
			}
		}
		if err == nil && len(id) > 0 && info.IsDir() {
			defer func() { folders[path] = [2]string{spaceID, id} }()
		}
		if err == nil && len(id) > 0 {
			if len(nodeSpaceID) > 0 {
				spaceID = nodeSpaceID

				err = scopeSpace(path)
				if err != nil {
					return err
				}
			} else {
				// try to find space
				spaceCandidate := path
				for strings.HasPrefix(spaceCandidate, t.options.Root) {
					spaceID, _, err = t.lookup.IDsForPath(context.Background(), spaceCandidate)
					if err == nil && len(spaceID) > 0 {
						err = scopeSpace(path)
						if err != nil {
							return err
						}
						break
					}

					spaceID, _, _, _, err = t.lookup.MetadataBackend().IdentifyPath(context.Background(), spaceCandidate)
					if err == nil && len(spaceID) > 0 {
						err = scopeSpace(path)
						if err != nil {
							return err
						}
						break
					}
					spaceCandidate = filepath.Dir(spaceCandidate)
				}
			}
			if len(spaceID) == 0 {
				return nil // no space found
			}

			if id != "" {
				// Check if the item on the previous path still exists. In this case it might have been a copy with extended attributes -> set new ID
				isCopy := false
				isMove := false
				previousPath, err := t.lookup.GetCachedID(context.Background(), spaceID, id)
				switch err.(type) {
				case errtypes.NotFound:
					// previous path not found -> not a copy
				case nil:
					if previousPath != path {
						_, err := os.Stat(previousPath)
						switch {
						case err == nil:
							// previous path (using the same id) still exists -> this is a copy
							isCopy = true
						case os.IsNotExist(err):
							// the item is gone from the previous path. It needs to be assimilated
							// again only when its own name or parent changed. When an ancestor was
							// renamed the item itself stayed as it was and the stale cache entry
							// is all there is to fix.
							// The walk visits a directory before its children, so a parent created since the
							// last scan already has its id here.
							_, parentOnDisk, _, _, perr := t.lookup.MetadataBackend().IdentifyPath(context.Background(), filepath.Dir(path))
							isMove = filepath.Base(previousPath) != filepath.Base(path) ||
								(perr == nil && len(parentOnDisk) > 0 && len(parentID) > 0 && parentID != parentOnDisk)
						}
					}
				default:
					return errors.Wrap(err, "failed to get previous path from cache")
				}

				// the metadata mtime lags behind the one on disk when a file changed outside of
				// opencloud. Directories are left out because their mtime on disk also changes
				// when a child is added or removed, and the walk visits those children anyway.
				isChanged := !info.IsDir() && !mtime.IsZero() && !mtime.Equal(info.ModTime())

				if isCopy || (assimilate && (isMove || isChanged || t.metadataIsStale(path))) {
					// a copy with a clashing id, a move or a change on disk -> re-assimilate.
					// assimilate skips items whose path and mtime still match the metadata
					err := t.assimilate(scanItem{Path: path, reloaded: reloaded})
					if err != nil && !errors.Is(err, _errSkipAlreadyKnown) {
						t.log.Error().Err(err).Str("path", path).Msg("could not assimilate item")
					}
				} else {
					// update cached id with new path
					if err := t.lookup.CacheID(context.Background(), spaceID, id, path); err != nil {
						t.log.Error().Err(err).Str("spaceID", spaceID).Str("id", id).Str("path", path).Msg("could not cache id")
					}
				}
			}
		} else if assimilate {
			if err := t.assimilate(scanItem{Path: path, reloaded: reloaded}); err != nil {
				t.log.Error().Err(err).Str("path", path).Msg("could not assimilate item")
			}
		}

		if info.IsDir() {
			return t.setDirty(path, false)
		}
		return nil
	})

	for dir, size := range sizes {
		if t.Ignorer.IsRootPath(dir) {
			continue
		}
		spaceID, id, err := t.lookup.IDsForPath(context.Background(), dir)
		if err != nil {
			t.log.Error().Err(err).Str("path", dir).Msg("could not get ids for path")
			continue
		}
		n, err := node.ReadNode(context.Background(), t.lookup, spaceID, id, dir, true, nil, false)
		if err != nil {
			t.log.Error().Err(err).Str("path", dir).Msg("could not read directory node")
			continue
		}
		if dir == root {
			// Propagate the size diff further up the tree
			if err := t.propagateSizeDiff(n, size); err != nil {
				t.log.Error().Err(err).Str("path", dir).Msg("could not propagate size diff")
			}
		}
		if err := t.lookup.MetadataBackend().Set(context.Background(), n, prefixes.TreesizeAttr, []byte(fmt.Sprintf("%d", size))); err != nil {
			t.log.Error().Err(err).Str("path", dir).Int64("size", size).Msg("could not set tree size")
		}
	}

	if err != nil {
		return err
	}

	return nil
}

// metadataIsStale reports whether the name or the parent id stored for an item differ from where the item is on
// disk. It reads the attributes from disk, like IdentifyPath, so a cached copy can't hide or fake a difference.
// Space roots are left out, because their name doesn't have to match the name of their directory.
func (t *Tree) metadataIsStale(path string) bool {
	if t.Ignorer.IsSpaceRoot(path) {
		return false
	}
	if name, err := xattr.Get(path, prefixes.NameAttr); err == nil && string(name) != filepath.Base(path) {
		return true
	}
	parentID, err := xattr.Get(path, prefixes.ParentidAttr)
	if err != nil || len(parentID) == 0 {
		return false
	}
	parentOnDisk, err := xattr.Get(filepath.Dir(path), prefixes.IDAttr)
	return err == nil && len(parentOnDisk) > 0 && string(parentID) != string(parentOnDisk)
}

// reloadStaleCache reloads the cached metadata of a known item and its parents up to the space root.
// It reloads when the cached mtime is missing or differs from the one on disk.
// Another process, e.g. 'opencloud posixfs scan', can assimilate the item with its own cache.
// That process also changes the tree size and tree time of the parents.
// The caller must hold the lock of n.
// Within one walk, reloaded remembers the nodes reloaded already: the parents are shared by many
// items, and a parent reloaded before had its own parents reloaded with it, so the walk up stops there.
func (t *Tree) reloadStaleCache(n *assimilationNode, mtime time.Time, reloaded *reloadedNodes) {
	backend := t.lookup.MetadataBackend()
	if cached, ok := backend.GetCached(context.Background(), n, prefixes.MTimeAttr); ok {
		if cachedMtime, err := time.Parse(time.RFC3339Nano, string(cached)); err == nil && cachedMtime.Equal(mtime) {
			return
		}
	}

	t.log.Debug().Str("path", n.path).Msg("metadata cache is missing or stale, reloading the item and its parents")
	an := n
	for {
		if !reloaded.add(an.nodeId) && an != n {
			return
		}
		if err := t.reloadCache(an); err != nil {
			t.log.Warn().Err(err).Str("path", an.path).Msg("could not reload the metadata cache")
		}
		parent := filepath.Dir(an.path)
		if an.nodeId == n.spaceID || t.Ignorer.IsRootPath(an.path) || parent == an.path {
			return
		}
		_, id, _, _, err := backend.IdentifyPath(context.Background(), parent)
		if err != nil || id == "" {
			return
		}
		an = &assimilationNode{spaceID: n.spaceID, nodeId: id, path: parent}
	}
}

// reloadCache reads the metadata of n from disk into the cache. It holds the lock of n
// meanwhile, so that no other holder of the lock reads from a missing cache entry.
func (t *Tree) reloadCache(n *assimilationNode) error {
	backend := t.lookup.MetadataBackend()
	unlock, err := backend.Lock(n)
	if err != nil {
		return err
	}
	defer func() { _ = unlock() }()
	if err := backend.InvalidateCache(context.Background(), n); err != nil {
		return err
	}
	_, err = backend.All(context.Background(), n)
	return err
}

func (t *Tree) propagateSizeDiff(n *node.Node, size int64) error {
	// read the old tree size from disk. Another process can have changed it.
	oldSize, ok := t.storedTreeSize(n.InternalPath())
	if !ok {
		return fmt.Errorf("could not read the tree size of %s", n.InternalPath())
	}
	return t.Propagate(context.Background(), n, size-oldSize)
}

func (t *Tree) setDirty(path string, dirty bool) error {
	return xattr.Set(path, dirtyFlag(), []byte(fmt.Sprintf("%t", dirty)))
}

func (t *Tree) storedTreeSize(path string) (int64, bool) {
	b, err := xattr.Get(path, prefixes.TreesizeAttr)
	if err != nil {
		return 0, false
	}
	size, err := strconv.ParseInt(string(b), 10, 64)
	return size, err == nil && size >= 0
}

func (t *Tree) isDirty(path string) (bool, error) {
	dirtyAttr, err := xattr.Get(path, dirtyFlag())
	if err != nil {
		if metadata.IsAttrUnset(err) {
			return true, nil
		}
		return false, err
	}
	return string(dirtyAttr) == "true", nil
}

// reloadedNodes is the set of nodes whose metadata cache a walk reloaded already.
type reloadedNodes struct {
	mu  sync.Mutex
	ids map[string]struct{}
}

func newReloadedNodes() *reloadedNodes {
	return &reloadedNodes{ids: map[string]struct{}{}}
}

// add records id and reports whether it is new. A nil set (outside of a walk) never remembers anything.
func (r *reloadedNodes) add(id string) bool {
	if r == nil {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.ids[id]; ok {
		return false
	}
	r.ids[id] = struct{}{}
	return true
}
