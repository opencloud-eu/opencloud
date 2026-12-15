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
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/pkg/errors"
	"github.com/pkg/xattr"

	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/blobstore"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

// Revision entries are stored inside the revisions directory in .oc-nodes, sharded by the node ids.
// The `.REV.` indicates it is a revision and what follows is a timestamp, so multiple versions
// can be kept in the same location.

// CreateRevision creates a new version of the node
func (tp *Tree) CreateRevision(ctx context.Context, n *node.Node, version string) (_ string, err error) {
	revNode := node.NewBaseNode(n.SpaceID, n.ID+node.RevisionIDDelimiter+version, tp.lookup)
	versionPath := revNode.InternalPath()
	// the revision renamed below to make room for the new one, if one has its name
	var displaced *node.BaseNode

	err = os.MkdirAll(filepath.Dir(versionPath), 0700)
	if err != nil {
		return "", err
	}

	// copy file content to version node
	sf, err := os.OpenFile(n.InternalPath(), os.O_RDONLY, 0)
	if err != nil {
		return "", err
	}
	defer sf.Close()
	vf, err := os.OpenFile(versionPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		if os.IsExist(err) {
			dir := filepath.Dir(versionPath)
			base := filepath.Base(versionPath)
			files, err := os.ReadDir(dir)
			if err != nil {
				return "", err
			}

			// find revision with highest number
			highest := 0
			for _, file := range files {
				if file.IsDir() {
					continue
				}
				name := file.Name()
				if !strings.HasPrefix(name, base) {
					continue
				}
				ext := strings.TrimPrefix(name, base+".")
				if ext == "" || ext == base {
					continue
				}
				num, err := strconv.Atoi(ext)
				if err != nil {
					continue
				}
				if num > highest {
					highest = num
				}
			}

			// rename existing revision
			oldNode := node.NewBaseNode(n.SpaceID, n.ID+node.RevisionIDDelimiter+version+"."+strconv.Itoa(highest+1), tp.lookup)
			err = tp.lookup.MetadataBackend().Rename(revNode, oldNode)
			if err != nil {
				return "", err
			}
			newPath := versionPath + "." + strconv.Itoa(highest+1)
			err = os.Rename(versionPath, newPath)
			if err != nil {
				// the metadata was renamed already
				if rerr := tp.lookup.MetadataBackend().Rename(oldNode, revNode); rerr != nil {
					appctx.GetLogger(ctx).Error().Err(rerr).Str("revision", oldNode.ID).Msg("could not give the metadata of a revision its name back")
				}
				return "", err
			}
			vf, err = os.OpenFile(versionPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
			if err != nil {
				tp.renameRevisionBack(ctx, oldNode, revNode)
				return "", err
			}
			displaced = oldNode
		} else {
			return "", err
		}
	}

	// A revision that couldn't be completed holds part of the content, or none of its metadata:
	// remove it, or every failed attempt would leave one behind, and the next one would rename it to
	// make room (https://github.com/opencloud-eu/reva/issues/1154). A revision that was renamed above
	// to make room gets its name back, under which it was listed and can be restored.
	defer func() {
		if err != nil {
			tp.removeIncompleteRevision(ctx, revNode)
			if displaced != nil {
				tp.renameRevisionBack(ctx, displaced, revNode)
			}
		}
	}()
	defer vf.Close()
	if _, err := io.Copy(vf, sf); err != nil {
		return "", err
	}

	// copy blob metadata to version node
	if err := tp.lookup.CopyMetadata(ctx, n, revNode, func(attributeName string, value []byte) (newValue []byte, copy bool) {
		return value, strings.HasPrefix(attributeName, prefixes.ChecksumPrefix) ||
			attributeName == prefixes.TypeAttr ||
			attributeName == prefixes.BlobIDAttr ||
			attributeName == prefixes.BlobsizeAttr ||
			attributeName == prefixes.MTimeAttr
	}); err != nil {
		return "", err
	}
	// the time the revision was created, which the revision cleanup goes by, see
	// node.RevisionCreatedAttr
	if err := node.SetRevisionCreated(ctx, tp.lookup.MetadataBackend(), revNode, time.Now()); err != nil {
		return "", err
	}

	return versionPath, nil
}

// renameRevisionBack gives a revision that CreateRevision renamed to make room for a new one,
// displaced, its name back, the one of revisionNode, after creating the new one failed. Its metadata
// first, as CreateRevision renames them. It only logs what it can't rename: the error of
// CreateRevision is the one to return.
func (tp *Tree) renameRevisionBack(ctx context.Context, displaced, revisionNode *node.BaseNode) {
	log := appctx.GetLogger(ctx)
	if err := tp.lookup.MetadataBackend().Rename(displaced, revisionNode); err != nil {
		log.Error().Err(err).Str("revision", displaced.ID).Msg("could not give the metadata of a revision its name back")
		return
	}
	if err := os.Rename(displaced.InternalPath(), revisionNode.InternalPath()); err != nil {
		log.Error().Err(err).Str("revision", displaced.ID).Msg("could not give a revision its name back")
	}
}

// removeIncompleteRevision removes the files of a revision CreateRevision couldn't complete. It
// only logs what it can't remove: the error of CreateRevision is the one to return.
func (tp *Tree) removeIncompleteRevision(ctx context.Context, revisionNode *node.BaseNode) {
	log := appctx.GetLogger(ctx)
	for _, path := range []string{
		revisionNode.InternalPath(),
		tp.lookup.MetadataBackend().MetadataPath(revisionNode),
		tp.lookup.MetadataBackend().LockfilePath(revisionNode),
	} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			log.Error().Err(err).Str("path", path).Msg("could not remove an incomplete revision")
		}
	}
	if err := tp.lookup.MetadataBackend().Purge(ctx, revisionNode); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Error().Err(err).Str("revision", revisionNode.ID).Msg("could not remove the metadata of an incomplete revision")
	}
}

// ListRevisions lists all revisions of n. It checks no permissions, see node.Tree.
func (tp *Tree) ListRevisions(ctx context.Context, n *node.Node) (revisions []*provider.FileVersion, err error) {
	revisions = []*provider.FileVersion{}
	versionGlob := tp.lookup.VersionPath(n.SpaceID, n.ID, "*")
	if items, err := filepath.Glob(versionGlob); err == nil {
		for i := range items {
			if tp.lookup.MetadataBackend().IsMetaFile(items[i]) || strings.HasSuffix(items[i], ".mlock") {
				continue
			}

			if fi, err := os.Stat(items[i]); err == nil {
				parts := strings.SplitN(fi.Name(), node.RevisionIDDelimiter, 2)
				if len(parts) != 2 {
					appctx.GetLogger(ctx).Error().Err(err).Str("name", fi.Name()).Msg("invalid revision name, skipping")
					continue
				}
				mtime := fi.ModTime()
				rev := &provider.FileVersion{
					Key:   n.ID + node.RevisionIDDelimiter + parts[1],
					Mtime: uint64(mtime.Unix()),
				}
				_, blobSize, err := tp.lookup.ReadBlobIDAndSizeAttr(ctx, node.NewBaseNode(n.SpaceID, rev.Key, tp.lookup), nil)
				if err != nil {
					appctx.GetLogger(ctx).Error().Err(err).Str("name", fi.Name()).Msg("error reading blobsize xattr, using 0")
				}
				rev.Size = uint64(blobSize)
				etag, err := node.CalculateEtag(n.ID, mtime)
				if err != nil {
					return nil, errors.Wrapf(err, "error calculating etag")
				}
				rev.Etag = etag
				revisions = append(revisions, rev)
			}
		}
	}
	// maybe we need to sort the list by key
	/*
		sort.Slice(revisions, func(i, j int) bool {
			return revisions[i].Key > revisions[j].Key
		})
	*/

	return
}

// DownloadRevision returns the resource info of the revision revisionKey of n and, if
// openReaderFunc wants it, a reader for its content. It checks no permissions, see node.Tree:
// rp are the permissions of the user on n, for the resource info.
func (tp *Tree) DownloadRevision(ctx context.Context, n *node.Node, revisionKey string, rp *provider.ResourcePermissions, openReaderFunc func(md *provider.ResourceInfo) bool) (*provider.ResourceInfo, io.ReadCloser, error) {
	_, span := tracer.Start(ctx, "DownloadRevision")
	defer span.End()

	kp := strings.SplitN(revisionKey, node.RevisionIDDelimiter, 2)
	if len(kp) != 2 || kp[0] != n.ID {
		return nil, nil, errtypes.NotFound(revisionKey)
	}
	spaceID := n.SpaceID

	revNode := node.NewBaseNode(spaceID, revisionKey, tp.lookup)
	// the revision's metadata may come from a stale cache entry, after another process
	// deleted the revision (see Decomposedfs.RestoreRevision)
	if _, err := os.Stat(revNode.InternalPath()); err != nil {
		if os.IsNotExist(err) {
			return nil, nil, errtypes.NotFound(revisionKey)
		}
		return nil, nil, err
	}
	// a revision PrepareUpload kept of an upload that is still processing holds the content
	// from before that upload: the upload writes its own only once it finished processing,
	// see CommitUpload
	status, err := tp.lookup.MetadataBackend().Get(ctx, revNode, prefixes.StatusPrefix)
	switch {
	case err == nil && strings.HasPrefix(string(status), node.ProcessingStatus):
		return nil, nil, errtypes.TooEarly(revisionKey)
	case err != nil && !metadata.IsAttrUnset(err):
		return nil, nil, errors.Wrapf(err, "Decomposedfs: could not read the status of revision '%s' of node '%s'", kp[1], n.ID)
	}
	_, blobsize, err := tp.lookup.ReadBlobIDAndSizeAttr(ctx, revNode, nil)
	if err != nil {
		return nil, nil, errors.Wrapf(err, "Decomposedfs: could not read blob id and size for revision '%s' of node '%s'", kp[1], n.ID)
	}

	revisionNode := node.New(spaceID, revisionKey, n.ParentID, n.Name, blobsize, "", provider.ResourceType_RESOURCE_TYPE_FILE, n.Owner(), tp.lookup)

	ri, err := n.AsResourceInfo(ctx, rp, nil, []string{"size", "mimetype", "etag"}, true)
	if err != nil {
		return nil, nil, err
	}

	// update resource info with revision data
	mtime, err := time.Parse(time.RFC3339Nano, kp[1])
	if err != nil {
		return nil, nil, errors.Wrapf(err, "Decomposedfs: could not parse mtime for revision '%s' of node '%s'", kp[1], n.ID)
	}
	ri.Size = uint64(blobsize)
	ri.Mtime = utils.TimeToTS(mtime)
	ri.Etag, err = node.CalculateEtag(n.ID, mtime)
	if err != nil {
		return nil, nil, errors.Wrapf(err, "error calculating etag for revision '%s' of node '%s'", kp[1], n.ID)
	}

	var reader io.ReadCloser
	if openReaderFunc(ri) {
		reader, err = tp.ReadBlob(revisionNode)
		if err != nil {
			return nil, nil, errors.Wrapf(err, "Decomposedfs: could not download blob of revision '%s' for node '%s'", n.ID, revisionKey)
		}
	}
	return ri, reader, nil
}

const (
	// posixACLAccessAttr is the xattr that holds the POSIX ACL of a file, as set by setfacl
	posixACLAccessAttr = "system.posix_acl_access"
	// nfs4ACLAttr is the xattr in which the Linux NFS client shows the NFSv4 ACL of a file on an
	// NFSv4 mount (the acl attribute of NFSv4.0), as read and set by nfs4_getfacl and
	// nfs4_setfacl. It is only listed when the server supports ACLs.
	nfs4ACLAttr = "system.nfs4_acl"
	// nfs4DACLAttr is the xattr in which the Linux NFS client shows the discretionary ACL of a
	// file, the dacl attribute of NFSv4.1: the same access rules as in nfs4ACLAttr, plus the
	// flags of automatic inheritance. It is only listed when the server supports that attribute.
	nfs4DACLAttr = "system.nfs4_dacl"
)

// isACLAttr tells whether the xattr holds the ACL of a file, i.e. who may access it. The SACL of
// NFSv4.1 (system.nfs4_sacl) only controls auditing, so it isn't one of them.
func isACLAttr(name string) bool {
	switch name {
	case posixACLAccessAttr, nfs4ACLAttr, nfs4DACLAttr:
		return true
	}
	return false
}

// setXattr sets an xattr like xattr.Set, or with the function a test set with SetXattrSetForTest.
func (tp *Tree) setXattr(path, name string, value []byte) error {
	if tp.xattrSet != nil {
		return tp.xattrSet(path, name, value)
	}
	return xattr.Set(path, name, value)
}

func (tp *Tree) RestoreRevision(ctx context.Context, srcNode, targetNode metadata.MetadataNode, mtime time.Time) error {
	source := srcNode.InternalPath()
	target := targetNode.InternalPath()
	// set the node mtime to the current time if no mtime was provided
	if mtime.IsZero() {
		mtime = time.Now()
	}

	// Run with the group of the space from here on: the restored file is created with it, as
	// uploads create theirs. A restore by a user runs with it already, but the rollback of an
	// upload doesn't, and the chown below can only keep the target's group where the service may
	// set it. The revision is read in the scope as well, so that every file access of the restore
	// runs with the same group.
	_, unscope, err := tp.ScopeToSpace(ctx, targetNode.GetSpaceID())
	if err != nil {
		return err
	}
	defer func() { _ = unscope() }()

	rf, err := os.Open(source)
	if err != nil {
		return err
	}
	defer rf.Close()

	// The owner, the mode and the xattrs to keep are read from the target through this handle,
	// all from the same file. The target can have been replaced on disk by a symlink (renamed
	// over it) while the id cache still maps the node to its path: following it would copy the
	// owner, the mode (setuid and setgid bits included), the ACL and the node metadata of
	// whatever it points to, possibly a file outside of the storage, onto the restored file.
	// O_NOFOLLOW refuses a symlink, O_NONBLOCK keeps a FIFO in its place from blocking the open
	// (it doesn't change anything for a regular file).
	tf, err := os.OpenFile(target, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ELOOP) {
		return errors.Wrapf(err, "the restore of %s was aborted, it is a symlink", target)
	}
	if err != nil {
		return err
	}
	defer tf.Close()
	fi, err := tf.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return errors.Errorf("the restore of %s was aborted, it is not a regular file but %s", target, fi.Mode().Type())
	}

	// Write the revision to a temp file and rename it over the target, like the blobstore does for
	// uploads. Readers then see either the old or the restored content, never a mix, and a failed
	// copy leaves the target untouched. The restored file is a new inode: hard links to the target
	// keep the replaced content.
	tmpDir := filepath.Join(tp.lookup.InternalSpaceRoot(targetNode.GetSpaceID()), blobstore.TMPDir)
	if err := os.MkdirAll(tmpDir, 0700); err != nil {
		return err
	}
	// named after the node id, not the file name: a name close to the limit of the file system
	// would get too long with a suffix
	wf, err := os.CreateTemp(tmpDir, ".restore-"+targetNode.GetID()+"-*")
	if err != nil {
		return err
	}
	tempName := wf.Name()
	renamed := false
	defer func() {
		_ = wf.Close()
		if !renamed {
			_ = os.Remove(tempName)
		}
	}()
	// The temp file got the default ACL of the tmp dir, if it has one. Drop it: a target without
	// an ACL must not get one by the restore, and the ACL of a target that has one is copied below.
	if err := xattr.Remove(tempName, posixACLAccessAttr); err != nil &&
		!metadata.IsAttrUnset(err) && !errors.Is(err, syscall.ENOTSUP) {
		return err
	}

	if _, err := io.Copy(wf, rf); err != nil {
		return err
	}
	if err := wf.Sync(); err != nil {
		return err
	}

	// keep the owner and mode of the target, the in-place write did not change them. Chown first,
	// it clears the setuid and setgid bits.
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		if err := wf.Chown(int(st.Uid), int(st.Gid)); err != nil {
			tp.log.Warn().Err(err).Str("target", target).Msg("could not keep the owner of the restored file")
		}
	}
	if err := wf.Chmod(fi.Mode() & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky)); err != nil {
		return err
	}
	if err := wf.Close(); err != nil {
		return err
	}

	// Copy all xattrs of the target to the temp file before the rename replaces it: the node
	// metadata lives in xattrs on the file itself, and other tools sharing the file keep theirs
	// there too (e.g. Samba's user.DOSATTRIB, ACLs in system.posix_acl_access or system.nfs4_acl). Set after the
	// chmod, an ACL updates the group bits of the mode the same way it did on the target.
	names, err := xattr.FList(tf)
	if err != nil {
		return err
	}
	var aclErr error
	for _, name := range names {
		value, err := xattr.FGet(tf, name)
		if metadata.IsAttrUnset(err) {
			// removed since the list was read, e.g. by a concurrent setfacl -b: nothing to keep
			continue
		}
		if err == nil {
			err = tp.setXattr(tempName, name, value)
		}
		if err == nil {
			continue
		}
		if strings.HasPrefix(name, prefixes.OcPrefix) {
			return err
		}
		// Without its ACL, the restored file would have the mode of the target, and on NFS the
		// ACL it inherited from the tmp dir, which can grant more than the ACL of the target did
		// (for a POSIX ACL, the group bits of the mode hold its mask): never rename it over the
		// target then.
		if isACLAttr(name) {
			aclErr = errors.Wrapf(err, "could not keep the ACL %s of %s", name, target)
			break
		}
		// e.g. security.*, trusted.* or system.nfs4_sacl can need privileges we don't have
		tp.log.Warn().Err(err).Str("target", target).Str("xattr", name).Msg("could not keep an xattr of the restored file")
	}
	if aclErr != nil {
		if tp.options.RequireAtomicRestore {
			return errors.Wrap(aclErr, "the restore was aborted so that it doesn't change who may access the file, as require_atomic_restore is set")
		}
		// Writing into the target keeps its ACL, as the restore always did before it was made
		// atomic.
		tp.log.Warn().Err(aclErr).Str("target", target).Msg("restoring the version in place instead, as require_atomic_restore isn't set: readers can see a partially restored file meanwhile")
		return tp.restoreInPlace(ctx, srcNode, targetNode, rf, fi, mtime)
	}

	revisionAttrs, err := tp.lookup.MetadataBackend().All(ctx, srcNode)
	if err != nil {
		return errtypes.InternalError("failed to read blob xattrs of old revision: " + err.Error())
	}
	for name, value := range revisionAttrs {
		if strings.HasPrefix(name, prefixes.ChecksumPrefix) ||
			name == prefixes.TypeAttr ||
			name == prefixes.BlobIDAttr ||
			name == prefixes.BlobsizeAttr {
			if err := xattr.Set(tempName, name, value); err != nil {
				return errtypes.InternalError("failed to copy blob xattrs to old revision to node: " + err.Error())
			}
		}
	}

	if err := xattr.Set(tempName, prefixes.MTimeAttr, []byte(mtime.UTC().Format(time.RFC3339Nano))); err != nil {
		return errtypes.InternalError("failed to set mtime attribute on node: " + err.Error())
	}
	err = os.Chtimes(tempName, mtime, mtime)
	if err != nil {
		return errtypes.InternalError("failed to update times:" + err.Error())
	}

	if err := os.Rename(tempName, target); err != nil {
		return err
	}
	renamed = true

	return tp.finishRestore(ctx, srcNode, targetNode, mtime)
}

// restoreInPlace writes the revision into the target itself, as the restore did before it was made
// atomic (see RestoreRevision). The target keeps its inode, and with it its owner, mode, ACL and
// other xattrs, but readers can see a partially written file, and a failed copy leaves the
// target partially written.
//
// rf is the open revision, fi what the target was when RestoreRevision opened it.
func (tp *Tree) restoreInPlace(ctx context.Context, srcNode, targetNode metadata.MetadataNode, rf *os.File, fi os.FileInfo, mtime time.Time) error {
	target := targetNode.InternalPath()
	if _, err := rf.Seek(0, io.SeekStart); err != nil {
		return err
	}
	wf, err := os.OpenFile(target, os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer wf.Close()
	// the target can have been replaced since RestoreRevision checked it: only write into the
	// file that was checked
	wfi, err := wf.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(fi, wfi) {
		return errors.Errorf("the restore of %s was aborted, the file was replaced meanwhile", target)
	}
	// Set the new mtime before touching the content: if the restore fails from here on, the target
	// can be truncated or partially written, and its new mtime tells the caller that the content
	// was replaced, so that it keeps the revision of what the target had
	// (https://github.com/opencloud-eu/reva/issues/1154).
	err = tp.lookup.MetadataBackend().SetMultiple(ctx, targetNode,
		map[string][]byte{
			prefixes.MTimeAttr: []byte(mtime.UTC().Format(time.RFC3339Nano)),
		})
	if err != nil {
		return errtypes.InternalError("failed to set mtime attribute on node: " + err.Error())
	}
	if err := wf.Truncate(0); err != nil {
		return err
	}
	if _, err := io.Copy(wf, rf); err != nil {
		return err
	}
	if err := wf.Sync(); err != nil {
		return err
	}

	err = tp.lookup.CopyMetadata(ctx, srcNode, targetNode, func(attributeName string, value []byte) (newValue []byte, copy bool) {
		return value, strings.HasPrefix(attributeName, prefixes.ChecksumPrefix) ||
			attributeName == prefixes.TypeAttr ||
			attributeName == prefixes.BlobIDAttr ||
			attributeName == prefixes.BlobsizeAttr
	})
	if err != nil {
		return errtypes.InternalError("failed to copy blob xattrs to old revision to node: " + err.Error())
	}
	if err := os.Chtimes(target, mtime, mtime); err != nil {
		return errtypes.InternalError("failed to update times:" + err.Error())
	}

	return tp.finishRestore(ctx, srcNode, targetNode, mtime)
}

// finishRestore sets the mtime of the restored node through the metadata backend, and with
// enable_fs_revisions, updates the copy of the current version.
func (tp *Tree) finishRestore(ctx context.Context, srcNode, targetNode metadata.MetadataNode, mtime time.Time) error {
	source := srcNode.InternalPath()

	// set the mtime again through the metadata backend so that it updates its cache
	err := tp.lookup.MetadataBackend().SetMultiple(ctx, targetNode,
		map[string][]byte{
			prefixes.MTimeAttr: []byte(mtime.UTC().Format(time.RFC3339Nano)),
		})
	if err != nil {
		// the cache may still have the blob metadata of the replaced content
		_ = tp.lookup.MetadataBackend().InvalidateCache(ctx, targetNode)
		return errtypes.InternalError("failed to set mtime attribute on node: " + err.Error())
	}

	// update "current" revision
	if tp.options.EnableFSRevisions {
		currenNode := node.NewBaseNode(targetNode.GetSpaceID(), targetNode.GetID()+node.CurrentIDDelimiter, tp.lookup)
		currentPath := currenNode.InternalPath()
		w, err := os.OpenFile(currentPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
		if err != nil {
			tp.log.Error().Err(err).Str("currentPath", currentPath).Str("source", source).Msg("could not open current path for writing")
			return err
		}
		defer w.Close()
		r, err := os.OpenFile(source, os.O_RDONLY, 0600)
		if err != nil {
			tp.log.Error().Err(err).Str("currentPath", currentPath).Str("source", source).Msg("could not open file for reading")
			return err
		}
		defer r.Close()

		_, err = io.Copy(w, r)
		if err != nil {
			tp.log.Error().Err(err).Str("currentPath", currentPath).Str("source", source).Msg("could not copy new version to current version")
			return err
		}
		err = tp.lookup.CopyMetadata(ctx, srcNode, currenNode, func(attributeName string, value []byte) (newValue []byte, copy bool) {
			return value, strings.HasPrefix(attributeName, prefixes.ChecksumPrefix) ||
				attributeName == prefixes.TypeAttr ||
				attributeName == prefixes.BlobIDAttr ||
				attributeName == prefixes.BlobsizeAttr
		})
		if err != nil {
			return errtypes.InternalError("failed to copy xattrs to 'current' file: " + err.Error())
		}
	}

	return nil
}
