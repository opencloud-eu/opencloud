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
// granted to it by virtue of its status as an Intergovernmental Organization.

package decomposedfs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/pkg/errors"

	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/revisioncleanup"
)

// MarkProcessing toggles the processing marker on a resource for a single upload session.
func (fs *Decomposedfs) MarkProcessing(ctx context.Context, ref *provider.Reference, processing bool, sessionID string) error {
	unlockSpace, lockErr := fs.lockSpaces(ref)
	if lockErr != nil {
		return lockErr
	}
	defer unlockSpace()

	resolved, err := fs.lu.NodeFromResource(ctx, ref)
	if err != nil {
		return err
	}
	if !resolved.Exists {
		return errtypes.NotFound(ref.String())
	}

	n, unlock, err := node.LockAndReadNode(ctx, fs.lu, resolved.SpaceID, resolved.ID, "", false, resolved.SpaceRoot, false)
	if err != nil {
		return err
	}
	defer func() {
		if err := unlock(); err != nil {
			appctx.GetLogger(ctx).Error().Err(err).Str("nodeid", n.ID).Msg("could not close mark-processing lock")
		}
	}()

	if !processing {
		if !n.IsProcessing(ctx) {
			return nil
		}
		id, _ := n.ProcessingID(ctx)
		if id != sessionID {
			return nil
		}
		return n.RemoveXattr(ctx, prefixes.StatusPrefix)
	}

	// a newer upload takes over the mark, the last writer wins
	return n.SetXattrsWithContext(ctx, node.Attributes{
		prefixes.StatusPrefix: []byte(node.ProcessingStatus + sessionID),
	})
}

// CommitUpload writes the staged bytes from source to the resource at ref.
// sessionID identifies the upload that PrepareUpload wrote onto the node.
// Caller owns source.Body and must close it after CommitUpload returns.
//
// The bytes are written against the real node, so drivers that keep the content
// in the node itself (posix) can replace it atomically. If a newer upload took
// over the node in the meantime, the bytes go to the revision that upload created
// for this session instead. Without such a revision (versioning disabled) they are
// discarded: nothing references them anymore.
//
// The upload must still carry the processing mark PrepareUpload set. Without it CommitUpload
// writes nothing and returns no error, so that a repeated commit does no harm. Uploads that
// PrepareUpload finished itself (PrepareUploadResult.Committed) have no mark and must not be
// committed again.
func (fs *Decomposedfs) CommitUpload(ctx context.Context, ref *provider.Reference, sessionID string, source storage.UploadSource) error {
	unlockSpace, lockErr := fs.lockSpaces(ref)
	if lockErr != nil {
		return lockErr
	}
	defer unlockSpace()

	if source.Body == nil && source.Path == "" {
		return errtypes.BadRequest("Decomposedfs: source has neither body nor path")
	}
	if sessionID == "" {
		return errtypes.BadRequest("Decomposedfs: sessionID is empty")
	}

	n, err := fs.lu.NodeFromResource(ctx, ref)
	if err != nil {
		appctx.GetLogger(ctx).Error().Err(err).Msg("CommitUpload: unexpected NodeFromResource failure")
		return errtypes.InternalError("CommitUpload: node lookup failed unexpectedly")
	}
	if !n.Exists {
		return errtypes.NotFound(ref.String())
	}
	n.SpaceRoot, err = node.ReadNode(ctx, fs.lu, n.SpaceID, n.SpaceID, "", false, nil, false)
	if err != nil {
		return err
	}

	// set once this upload wrote its content into the revision a newer upload created for it
	cleanupRevisions := false
	// That revision only becomes a version here, when its processing mark is removed, after the
	// cleanup triggered by the newer upload left it alone: apply the revision cleanup strategy
	// (see package revisioncleanup) once more. HandleUploadFinished, which triggers it for all
	// other uploads, can't tell this case: the versionCreated of this upload is about the content
	// it replaced itself, not about this revision. It never fails the upload. Registered before
	// the lock of the node is taken, so that it runs once that lock is released, for the reasons
	// given in RestoreRevision. The space stays locked until it returned.
	defer func() {
		if cleanupRevisions {
			fs.revisionsCleanup.HandleRevisionCreated(revisioncleanup.WithSpaceLocked(ctx, n.SpaceID), n)
		}
	}()

	unlock, err := fs.lu.MetadataBackend().Lock(n)
	if err != nil {
		return errors.Wrap(err, "Decomposedfs: could not lock node")
	}
	defer func() {
		_ = unlock()
	}()

	// re-read the blob id while holding the lock, a newer upload may have taken over.
	// read the attribute itself: the posix lookup's ReadBlobIDAndSizeAttr reports no blob id
	blobID, err := fs.lu.MetadataBackend().Get(ctx, n, prefixes.BlobIDAttr)
	if err != nil {
		return errors.Wrap(err, "Decomposedfs: could not read blob id")
	}
	n.BlobID = string(blobID)

	target := n
	if n.BlobID != sessionID {
		revision, revisionUnlock, err := fs.uploadRevision(ctx, n, sessionID)
		if err != nil {
			return err
		}
		if revision == nil {
			appctx.GetLogger(ctx).Info().Str("nodeid", n.ID).Str("sessionid", sessionID).Msg("upload was superseded and has no revision, discarding its bytes")
			// a newer upload took over the node, nothing references the old blob anymore
			if source.ObsoleteBlobID != sessionID {
				fs.deleteObsoleteBlob(ctx, n, source.ObsoleteBlobID)
			}
			return nil
		}
		defer func() {
			_ = revisionUnlock()
		}()
		target = revision
	}

	// PrepareUpload marked the node for this upload. Without the mark the upload was already
	// committed or rolled back, and this is a repeated delivery of its event: the staged bytes
	// may be gone, and the blob belongs to the finished upload, so leave both alone.
	mark, err := fs.lu.MetadataBackend().Get(ctx, target, prefixes.StatusPrefix)
	if err != nil && !metadata.IsAttrUnset(err) {
		return errors.Wrap(err, "Decomposedfs: could not read processing mark")
	}
	if string(mark) != node.ProcessingStatus+sessionID {
		appctx.GetLogger(ctx).Info().Str("nodeid", n.ID).Str("sessionid", sessionID).Msg("upload was already committed or rolled back, nothing to do")
		return nil
	}

	if source.Path != "" {
		err = fs.tp.WriteBlob(target, source.Path)
	} else {
		err = fs.tp.WriteBlobFromReader(target, source.Body, source.Length)
	}
	if err != nil {
		// Without the staged file this commit may not have written anything, and the blob may be
		// from an earlier one whose mark could not be removed. Checked after the write, because
		// the file can go away until the blobstore opens it. Rather leak a blob than lose it.
		cleanup := true
		if source.Path != "" {
			_, serr := os.Stat(source.Path)
			cleanup = serr == nil
		}
		if cleanup {
			if derr := fs.tp.DeleteBlob(target); derr != nil {
				appctx.GetLogger(ctx).Error().Err(derr).Str("nodeid", n.ID).Str("blobid", sessionID).Msg("could not clean up orphaned blob after failed write")
			}
		}
		return errors.Wrap(err, "Decomposedfs: failed to write blob")
	}

	// the node points to the new content now: the blob it pointed to before has no
	// reference left
	if source.ObsoleteBlobID != sessionID {
		fs.deleteObsoleteBlob(ctx, n, source.ObsoleteBlobID)
	}

	// on the node that holds the content, not the session: the session is deleted when the
	// upload finishes
	if !source.ScanDate.IsZero() {
		if err := target.SetScanData(ctx, source.ScanResult, source.ScanDate); err != nil {
			appctx.GetLogger(ctx).Error().Err(err).Str("nodeid", target.ID).Msg("could not set scan results")
		}
	}

	// This upload is done. Remove its mark before the lock is released, a repeated commit that
	// waits for the lock must not find it. On a revision it also keeps a restore from marking
	// the node again.
	if err := target.RemoveXattr(ctx, prefixes.StatusPrefix); err != nil && !metadata.IsAttrUnset(err) {
		appctx.GetLogger(ctx).Error().Err(err).Str("nodeid", target.ID).Msg("could not remove the processing mark")
	}
	if target != n {
		cleanupRevisions = true
	} else {
		// revisions kept only for a rollback of this upload served their purpose; versions
		// stay, also the ones created before versioning was disabled
		fs.removeRevisions(ctx, n)
	}

	now := time.Now()
	if p, err := n.Parent(ctx); err != nil {
		appctx.GetLogger(ctx).Error().Err(err).Str("nodeid", n.ID).Msg("could not read parent for etag propagation")
	} else {
		_ = p.SetTMTime(ctx, &now)
		if err := fs.tp.Propagate(ctx, p, 0); err != nil {
			appctx.GetLogger(ctx).Error().Err(err).Str("nodeid", n.ID).Msg("could not propagate etag change")
		}
	}

	return nil
}

// deleteObsoleteBlob deletes the blob an upload replaced, while the caller holds the node
// lock. It is kept if it is the one the node points to. A failure is only logged: the upload
// is done, and a leaked blob is better than a failed upload.
func (fs *Decomposedfs) deleteObsoleteBlob(ctx context.Context, n *node.Node, blobID string) {
	if blobID == "" || blobID == n.BlobID {
		return
	}
	blobNode := node.New(n.SpaceID, n.ID, "", "", 0, blobID, provider.ResourceType_RESOURCE_TYPE_FILE, nil, fs.lu)
	if err := fs.tp.DeleteBlob(blobNode); err != nil {
		appctx.GetLogger(ctx).Error().Err(err).Str("nodeid", n.ID).Str("blobid", blobID).Msg("could not delete the obsolete blob")
	}
}

// removeRevisions deletes the revisions of n that were kept only for a rollback, with their
// blobs, while the caller holds the node lock: the ones of uploads that were rolled back,
// and the snapshots taken with versioning disabled.
func (fs *Decomposedfs) removeRevisions(ctx context.Context, n *node.Node) {
	revPrefix := fs.lu.VersionPath(n.SpaceID, n.ID, "")
	revisions, err := filepath.Glob(fs.lu.VersionPath(n.SpaceID, n.ID, "*"))
	if err != nil {
		appctx.GetLogger(ctx).Error().Err(err).Str("nodeid", n.ID).Msg("could not list revisions")
		return
	}
	for _, rev := range revisions {
		if strings.HasSuffix(rev, ".mpk") || strings.HasSuffix(rev, ".mlock") {
			continue
		}
		revisionNode := node.NewBaseNode(n.SpaceID, n.ID+node.RevisionIDDelimiter+strings.TrimPrefix(rev, revPrefix), fs.lu)
		if !node.KeptForRollback(ctx, fs.lu.MetadataBackend(), revisionNode) {
			continue
		}
		blobID, err := fs.lu.MetadataBackend().Get(ctx, revisionNode, prefixes.BlobIDAttr)
		if err == nil && len(blobID) > 0 && string(blobID) != n.BlobID {
			blobNode := node.New(n.SpaceID, revisionNode.ID, "", "", 0, string(blobID), provider.ResourceType_RESOURCE_TYPE_FILE, nil, fs.lu)
			if err := fs.tp.DeleteBlob(blobNode); err != nil {
				appctx.GetLogger(ctx).Error().Err(err).Str("revisionid", revisionNode.ID).Msg("could not delete the blob of a superseded revision")
			}
		}
		removeRevision(ctx, fs.lu, revisionNode)
	}
}

// uploadRevision returns the locked revision of n that holds the upload sessionID,
// or nil if there is none.
func (fs *Decomposedfs) uploadRevision(ctx context.Context, n *node.Node, sessionID string) (*node.Node, metadata.UnlockFunc, error) {
	revPrefix := fs.lu.VersionPath(n.SpaceID, n.ID, "")
	revisions, err := filepath.Glob(fs.lu.VersionPath(n.SpaceID, n.ID, "*"))
	if err != nil {
		return nil, nil, err
	}
	for _, rev := range revisions {
		if strings.HasSuffix(rev, ".mpk") || strings.HasSuffix(rev, ".mlock") {
			continue
		}
		revisionID := n.ID + node.RevisionIDDelimiter + strings.TrimPrefix(rev, revPrefix)
		blobID, err := fs.lu.MetadataBackend().Get(ctx, node.NewBaseNode(n.SpaceID, revisionID, fs.lu), prefixes.BlobIDAttr)
		if err != nil || string(blobID) != sessionID {
			continue
		}
		revision, unlock, err := node.LockAndReadNode(ctx, fs.lu, n.SpaceID, revisionID, "", false, n.SpaceRoot, false)
		if err != nil {
			return nil, nil, err
		}
		// ReadNode caches the attributes of the node, not of the revision. The posix
		// blobstore copies them onto the file it writes, so read the revision's own.
		revision.ResetXattrsCache()
		return revision, unlock, nil
	}
	return nil, nil, nil
}
