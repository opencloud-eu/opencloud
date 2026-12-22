// Copyright 2018-2021 CERN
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

package decomposedfs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"

	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
)

// Revision entries are stored inside the node folder and start with the same uuid as the current version.
// The `.REV.` indicates it is a revision and what follows is a timestamp, so multiple versions
// can be kept in the same location as the current file content. This prevents new fileuploads
// to trigger cross storage moves when revisions accidentally are stored on another partition,
// because the admin mounted a different partition there.
// We can add a background process to move old revisions to a slower storage
// and replace the revision file with a symbolic link in the future, if necessary.

func (fs *Decomposedfs) ListRevisions(ctx context.Context, ref *provider.Reference) (revisions []*provider.FileVersion, err error) {
	_, span := tracer.Start(ctx, "ListRevisions")
	defer span.End()
	n, err := fs.lu.NodeFromResource(ctx, ref)
	if err != nil {
		return nil, err
	}
	if !n.Exists {
		return nil, errtypes.NotFound(filepath.Join(n.ParentID, n.Name))
	}

	rp, err := fs.p.AssemblePermissions(ctx, n)
	switch {
	case err != nil:
		return nil, err
	case !rp.ListFileVersions:
		f, _ := storagespace.FormatReference(ref)
		if rp.Stat {
			return nil, errtypes.PermissionDenied(f)
		}
		return nil, errtypes.NotFound(f)
	}

	return fs.tp.ListRevisions(ctx, n)
}

// DownloadRevision returns a reader for the specified revision
// FIXME the CS3 api should explicitly allow initiating revision and trash download, a related issue is https://github.com/cs3org/reva/issues/1813
func (fs *Decomposedfs) DownloadRevision(ctx context.Context, ref *provider.Reference, revisionKey string, openReaderFunc func(md *provider.ResourceInfo) bool) (*provider.ResourceInfo, io.ReadCloser, error) {
	_, span := tracer.Start(ctx, "DownloadRevision")
	defer span.End()
	log := appctx.GetLogger(ctx)

	// verify revision key format
	kp := strings.SplitN(revisionKey, node.RevisionIDDelimiter, 2)
	if len(kp) != 2 || !node.IsValidID(revisionKey) {
		log.Error().Str("revisionKey", revisionKey).Msg("malformed revisionKey")
		return nil, nil, errtypes.NotFound(revisionKey)
	}
	log.Debug().Str("revisionKey", revisionKey).Msg("DownloadRevision")

	// check if the node is available and has not been deleted
	n, err := node.ReadNode(ctx, fs.lu, ref.ResourceId.SpaceId, kp[0], "", false, nil, false)
	if err != nil {
		return nil, nil, err
	}
	if !n.Exists {
		return nil, nil, errtypes.NotFound(filepath.Join(n.ParentID, n.Name))
	}

	rp, err := fs.p.AssemblePermissions(ctx, n)
	switch {
	case err != nil:
		return nil, nil, err
	case !rp.ListFileVersions || !rp.InitiateFileDownload: // TODO add explicit permission in the CS3 api?
		f, _ := storagespace.FormatReference(ref)
		if rp.Stat {
			return nil, nil, errtypes.PermissionDenied(f)
		}
		return nil, nil, errtypes.NotFound(f)
	}

	return fs.tp.DownloadRevision(ctx, n, revisionKey, rp, openReaderFunc)
}

// RestoreRevision restores the specified revision of the resource
func (fs *Decomposedfs) RestoreRevision(ctx context.Context, ref *provider.Reference, revisionKey string) (_ *storage.RestoreRevisionResult, returnErr error) {
	_, span := tracer.Start(ctx, "RestoreRevision")
	defer span.End()
	log := appctx.GetLogger(ctx)

	// verify revision key format
	kp := strings.SplitN(revisionKey, node.RevisionIDDelimiter, 2)
	if len(kp) != 2 || !node.IsValidID(revisionKey) {
		log.Error().Str("revisionKey", revisionKey).Msg("malformed revisionKey")
		return nil, errtypes.NotFound(revisionKey)
	}

	spaceID := ref.ResourceId.SpaceId
	// check if the node is available and has not been deleted
	n, err := node.ReadNode(ctx, fs.lu, spaceID, kp[0], "", false, nil, false)
	if err != nil {
		return nil, err
	}
	if !n.Exists {
		err = errtypes.NotFound(filepath.Join(n.ParentID, n.Name))
		return nil, err
	}
	setAuditItem(ctx, n)
	fs.setAuditPath(ctx, n, ref)

	rp, err := fs.p.AssemblePermissions(ctx, n)
	switch {
	case err != nil:
		return nil, err
	case !rp.RestoreFileVersion:
		f, _ := storagespace.FormatReference(ref)
		if rp.Stat {
			return nil, errtypes.PermissionDenied(f)
		}
		return nil, errtypes.NotFound(f)
	}

	spaceOwner := n.SpaceOwnerOrManager(ctx)

	// check lock
	if err := n.CheckLock(ctx); err != nil {
		return nil, err
	}
	if n.IsProcessing(ctx) {
		return nil, errtypes.ResourceProcessing(ref.String())
	}

	// write lock node before copying metadata
	unlock, err := fs.lu.MetadataBackend().Lock(n)
	if err != nil {
		return nil, err
	}
	// released before the revision cleanup at the end, or on any return before that
	unlockNode := sync.OnceValue(unlock)
	defer func() { _ = unlockNode() }()

	// The revision must still exist on disk. Its metadata may come from a stale cache
	// entry: another process, e.g. `opencloud storage-users revisions cleanup` with the
	// default in-memory metadata cache, may have deleted it. Restoring it anyway would
	// point the node to the revision's deleted blob, and it would leave a revision of the
	// current content behind. Checked under the node's lock, which deleting a revision
	// takes too (Node.DeleteRevisionUnchecked).
	revisionNode := node.NewBaseNode(spaceID, revisionKey, fs.lu)
	if _, err := os.Stat(revisionNode.InternalPath()); err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		// drop the stale cache entry, if there is one
		_ = fs.lu.MetadataBackend().Purge(ctx, revisionNode)
		return nil, errtypes.NotFound(revisionKey)
	}
	// restoring a revision of an upload that is still processing would point the node to
	// content that isn't there yet, or on posix, give it the content from before that upload
	processing, err := node.RevisionInProcessing(ctx, fs.lu.MetadataBackend(), revisionNode)
	switch {
	case err != nil:
		return nil, err
	case processing:
		return nil, errtypes.TooEarly(revisionKey)
	}

	// move current version to new revision
	mtime, err := n.GetMTime(ctx)
	if err != nil {
		log.Error().Err(err).Interface("ref", ref).Str("originalnode", kp[0]).Str("revisionKey", revisionKey).Msg("cannot read mtime")
		return nil, err
	}

	// The revision of the current content is named after the mtime of the content it preserves,
	// not after the time it is created; the revision cleanup goes by the time it is created, which
	// CreateRevision records (see node.RevisionCreatedAttr).
	newRevision := mtime.UTC().Format(time.RFC3339Nano)

	// the blob id the node gets back, for the mark of the revision created below
	restoredBlobID, err := fs.lu.MetadataBackend().Get(ctx, revisionNode, prefixes.BlobIDAttr)
	if err != nil {
		log.Warn().Err(err).Interface("ref", ref).Str("revisionKey", revisionKey).Msg("could not read the blob id of the revision, the revision of the replaced content won't be protected from the revision cleanup")
	}

	// revision 5, current 10 (restore a smaller blob) -> 5-10 = -5
	// revision 10, current 5 (restore a bigger blob) -> 10-5 = +5
	// Read before the revision of the current content is created below, so that failing to read
	// it leaves no revision behind.
	revisionSize, err := fs.lu.MetadataBackend().GetInt64(ctx, revisionNode, prefixes.BlobsizeAttr)
	if err != nil {
		return nil, errtypes.InternalError("failed to read blob size xattr from old revision")
	}
	sizeDiff := revisionSize - n.Blobsize

	// what the node points to before the restore, to tell whether a restore that fails has
	// replaced the content of the node already
	before, err := fs.lu.MetadataBackend().Reload(ctx, n)
	if err != nil {
		return nil, err
	}

	// create a revision of the current node
	newRevisionNode := node.NewBaseNode(spaceID, n.ID+node.RevisionIDDelimiter+newRevision, fs.lu)
	// A revision can have the name of the new one already, e.g. after an upload with the same mtime
	// as the content before it: CreateRevision renames it to make room.
	_, statErr := os.Stat(newRevisionNode.InternalPath())
	nameTaken := statErr == nil
	if _, err := fs.tp.CreateRevision(ctx, n, newRevision); err != nil {
		return nil, err
	}
	// the revision to restore, which CreateRevision may have renamed
	restoreFrom := revisionNode
	// the revision CreateRevision renamed to make room, if it did
	var displaced *node.BaseNode
	if nameTaken {
		displaced, err = fs.revisionRenamedToMakeRoom(newRevisionNode)
		if err != nil {
			if rerr := fs.removeRevisionFiles(ctx, newRevisionNode); rerr != nil {
				log.Error().Err(rerr).Interface("ref", ref).Str("revision", newRevisionNode.ID).Msg("could not remove the revision of the current content after a failed restore")
			}
			return nil, err
		}
		if newRevision == kp[1] {
			restoreFrom = displaced
		}
	}

	// restore revision
	if err := fs.tp.RestoreRevision(ctx, restoreFrom, n, time.Now()); err != nil {
		// Without the restore, the revision created above holds the content the node still has:
		// remove it, or every failed attempt would add a version of the current content
		// (https://github.com/opencloud-eu/reva/issues/1154), and give the revision CreateRevision
		// renamed to make room its name back, under which it can be listed and downloaded again.
		// Only while the node still points to the content it had: a restore can fail after it
		// replaced the content, e.g. on posix when updating the metadata cache fails after the
		// rename, and the revision then holds the only copy of the replaced content.
		unchanged, blobID := fs.contentUnchanged(ctx, n, before)
		if unchanged {
			if rerr := fs.removeRevisionFiles(ctx, newRevisionNode); rerr != nil {
				log.Error().Err(rerr).Interface("ref", ref).Str("revision", newRevisionNode.ID).Msg("could not remove the revision of the current content after a failed restore")
			} else if displaced != nil {
				if rerr := fs.renameRevision(displaced, newRevisionNode); rerr != nil {
					log.Error().Err(rerr).Interface("ref", ref).Str("revision", displaced.ID).Msg("could not give the revision its name back after a failed restore")
				}
			}
		} else {
			// Marked with the blob id the node has now, which needn't be the restored one: a
			// restore in place that failed while writing leaves the node with the blob id it had.
			if len(blobID) == 0 {
				blobID = restoredBlobID
			}
			fs.keepAfterRestore(ctx, newRevisionNode, blobID)
		}
		return nil, err
	}

	fs.keepAfterRestore(ctx, newRevisionNode, restoredBlobID)

	// drop old revision
	if err := fs.removeRevisionFiles(ctx, restoreFrom); err != nil {
		log.Warn().Err(err).Interface("ref", ref).Str("originalnode", kp[0]).Str("revisionKey", revisionKey).Msg("could not delete the old revision completely, continuing")
	}

	if err := fs.tp.Propagate(ctx, n, sizeDiff); err != nil {
		return nil, err
	}

	// The restore created a new revision from the previous content, so apply the
	// revision cleanup strategy (see package revisioncleanup). It runs last, once the
	// restore is complete, and never fails the restore. It keeps the revision marked above.
	// The node lock is released first: the cleanup takes it itself, and when it runs in the
	// background, waiting for room in its queue while holding the lock could deadlock with
	// a worker waiting for the lock.
	_ = unlockNode()
	fs.revisionsCleanup.HandleRevisionCreated(ctx, n)
	return &storage.RestoreRevisionResult{SpaceOwner: spaceOwner, SpaceID: n.SpaceID}, nil
}

// DeleteRevision deletes the specified revision of the resource
func (fs *Decomposedfs) DeleteRevision(ctx context.Context, ref *provider.Reference, revisionKey string) error {
	_, span := tracer.Start(ctx, "DeleteRevision")
	defer span.End()
	n, err := fs.getRevisionNode(ctx, ref, revisionKey, func(rp *provider.ResourcePermissions) bool {
		return rp.RestoreFileVersion
	})
	if err != nil {
		return err
	}

	return fs.deleteRevisionFile(ctx, n, revisionKey)
}

// deleteRevisionFile deletes the revision node identified by revisionKey
// (nodeID + RevisionIDDelimiter + timestamp) together with its metadata
// sidecars and its own blob. It is a no-op if the revision does not exist.
func (fs *Decomposedfs) deleteRevisionFile(ctx context.Context, n *node.Node, revisionKey string) error {
	kp := strings.SplitN(revisionKey, node.RevisionIDDelimiter, 2)
	if len(kp) != 2 || !node.IsValidID(revisionKey) {
		return errtypes.NotFound(revisionKey)
	}

	blobID, err := n.DeleteRevisionUnchecked(ctx, kp[1])
	if err != nil {
		return err
	}
	if blobID == "" {
		// no blob to delete (0-byte file or current-revision revert)
		return nil
	}

	return fs.tp.DeleteBlob(&node.Node{BaseNode: node.BaseNode{SpaceID: n.SpaceID}, BlobID: blobID})
}

func (fs *Decomposedfs) getRevisionNode(ctx context.Context, ref *provider.Reference, revisionKey string, hasPermission func(*provider.ResourcePermissions) bool) (*node.Node, error) {
	_, span := tracer.Start(ctx, "getRevisionNode")
	defer span.End()
	log := appctx.GetLogger(ctx)

	// verify revision key format
	kp := strings.SplitN(revisionKey, node.RevisionIDDelimiter, 2)
	if len(kp) != 2 || !node.IsValidID(revisionKey) {
		log.Error().Str("revisionKey", revisionKey).Msg("malformed revisionKey")
		return nil, errtypes.NotFound(revisionKey)
	}
	log.Debug().Str("revisionKey", revisionKey).Msg("DownloadRevision")

	spaceID := ref.ResourceId.SpaceId
	// check if the node is available and has not been deleted
	n, err := node.ReadNode(ctx, fs.lu, spaceID, kp[0], "", false, nil, false)
	if err != nil {
		return nil, err
	}
	if !n.Exists {
		err = errtypes.NotFound(filepath.Join(n.ParentID, n.Name))
		return nil, err
	}

	p, err := fs.p.AssemblePermissions(ctx, n)
	switch {
	case err != nil:
		return nil, err
	case !hasPermission(p):
		return nil, errtypes.PermissionDenied(filepath.Join(n.ParentID, n.Name))
	}

	// Set space owner in context
	storagespace.ContextSetSpaceOwner(ctx, n.SpaceOwnerOrManager(ctx))

	return n, nil
}

// contentUnchanged tells whether the node still points to the content it had in before, the
// attributes read before a restore: the same blob and the same mtime, both of which a restore
// sets. They are read from disk, not from the metadata cache. When they can't be read, it
// assumes that the content changed. It also returns the blob id the node has now, nil when it
// can't be read.
func (fs *Decomposedfs) contentUnchanged(ctx context.Context, n *node.Node, before map[string][]byte) (unchanged bool, blobID []byte) {
	after, err := fs.lu.MetadataBackend().Reload(ctx, n)
	if err != nil {
		return false, nil
	}
	for _, attr := range []string{prefixes.BlobIDAttr, prefixes.MTimeAttr} {
		if !bytes.Equal(before[attr], after[attr]) {
			return false, after[prefixes.BlobIDAttr]
		}
	}
	return true, after[prefixes.BlobIDAttr]
}

// revisionRenamedToMakeRoom returns the revision that CreateRevision renamed to make room for a new
// revision with the name of revisionNode: of the revisions named like it with a number appended,
// the one with the highest number. The caller must hold the lock of the node, so that no other
// revision was created since.
func (fs *Decomposedfs) revisionRenamedToMakeRoom(revisionNode *node.BaseNode) (*node.BaseNode, error) {
	path := revisionNode.InternalPath()
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	prefix := filepath.Base(path) + "."
	highest := 0
	for _, e := range entries {
		// the metadata and lock files of a revision don't parse as a number
		if num, err := strconv.Atoi(strings.TrimPrefix(e.Name(), prefix)); err == nil && strings.HasPrefix(e.Name(), prefix) && num > highest {
			highest = num
		}
	}
	if highest == 0 {
		return nil, errtypes.InternalError("could not find the revision renamed to make room for " + revisionNode.ID)
	}
	return node.NewBaseNode(revisionNode.SpaceID, revisionNode.ID+"."+strconv.Itoa(highest), fs.lu), nil
}

// renameRevision renames a revision, its metadata first, as CreateRevision does.
func (fs *Decomposedfs) renameRevision(from, to *node.BaseNode) error {
	if err := fs.lu.MetadataBackend().Rename(from, to); err != nil {
		return err
	}
	return os.Rename(from.InternalPath(), to.InternalPath())
}

// removeRevisionFiles removes a revision: its file, its metadata and its lock file, and its entry
// in the metadata cache. It doesn't delete the blob of the revision.
func (fs *Decomposedfs) removeRevisionFiles(ctx context.Context, revisionNode *node.BaseNode) error {
	var errs []error
	for _, path := range []string{
		revisionNode.InternalPath(),
		fs.lu.MetadataBackend().MetadataPath(revisionNode),
		fs.lu.MetadataBackend().LockfilePath(revisionNode),
	} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	// the metadata file is gone by now, which Purge of the messagepack backend removes as well
	if err := fs.lu.MetadataBackend().Purge(ctx, revisionNode); err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// keepAfterRestore marks the revision a restore created of the content it replaced, with the blob
// id of the node after the restore: the cleanup keeps the revision while the node has that blob id.
// A restore is a deliberate user action, and the revision cleanup must not drop the content the
// user just replaced, e.g. because its revision is older than the strategy allows, or as the
// 'auto' strategy thins out revisions that are close in time. Also after a restore that failed
// once it had replaced the content: the revision then holds the only copy of the replaced
// content, and is marked with the blob id the node has after the failure. Marked on disk, while
// the node is still locked, so that every cleanup sees it, see node.KeepAfterRestoreAttr. Not
// marking it doesn't fail the restore: the revision is only protected less.
func (fs *Decomposedfs) keepAfterRestore(ctx context.Context, revisionNode *node.BaseNode, blobID []byte) {
	if len(blobID) == 0 {
		return
	}
	if err := fs.lu.MetadataBackend().Set(ctx, revisionNode, node.KeepAfterRestoreAttr, blobID); err != nil {
		appctx.GetLogger(ctx).Error().Err(err).Str("revision", revisionNode.ID).Msg("could not mark the revision of the replaced content, the revision cleanup may delete it")
	}
}
