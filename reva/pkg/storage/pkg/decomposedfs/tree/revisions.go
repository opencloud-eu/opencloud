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
	"time"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/pkg/errors"

	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

// Revision entries are stored inside the node folder and start with the same uuid as the current version.
// The `.REV.` indicates it is a revision and what follows is a timestamp, so multiple versions
// can be kept in the same location as the current file content. This prevents new fileuploads
// to trigger cross storage moves when revisions accidentally are stored on another partition,
// because the admin mounted a different partition there.
// We can add a background process to move old revisions to a slower storage
// and replace the revision file with a symbolic link in the future, if necessary.

// CreateRevision creates a new version of the node. The caller MUST already hold the
// metadata lock of n, as the node's metadata is read (without re-locking) to copy the
// blob metadata onto the new revision.
func (tp *Tree) CreateRevision(ctx context.Context, n *node.Node, version string) (_ string, err error) {
	versionNode := node.NewBaseNode(n.SpaceID, n.ID+node.RevisionIDDelimiter+version, tp.lookup)
	versionPath := versionNode.InternalPath()
	// the revision renamed below to make room for the new one, if one has its name
	var displaced *node.BaseNode

	err = os.MkdirAll(filepath.Dir(versionPath), 0700)
	if err != nil {
		return "", err
	}

	// create version node
	vf, err := os.OpenFile(versionPath, os.O_CREATE|os.O_EXCL, 0600)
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
				if !strings.HasPrefix(name, base) || strings.HasSuffix(name, ".mpk") {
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
			err = tp.lookup.MetadataBackend().Rename(versionNode, oldNode)
			if err != nil {
				return "", err
			}
			newPath := versionPath + "." + strconv.Itoa(highest+1)
			err = os.Rename(versionPath, newPath)
			if err != nil {
				// the metadata was renamed already
				if rerr := tp.lookup.MetadataBackend().Rename(oldNode, versionNode); rerr != nil {
					appctx.GetLogger(ctx).Error().Err(rerr).Str("revision", oldNode.ID).Msg("could not give the metadata of a revision its name back")
				}
				return "", err
			}

			vf, err = os.OpenFile(versionPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
			if err != nil {
				tp.renameRevisionBack(ctx, oldNode, versionNode)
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
			tp.removeIncompleteRevision(ctx, versionNode)
			if displaced != nil {
				tp.renameRevisionBack(ctx, displaced, versionNode)
			}
		}
	}()
	defer vf.Close()

	// copy blob metadata to version node
	if err := tp.lookup.CopyMetadata(ctx, n, versionNode, func(attributeName string, value []byte) (newValue []byte, copy bool) {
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
	if err := node.SetRevisionCreated(ctx, tp.lookup.MetadataBackend(), versionNode, time.Now()); err != nil {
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
	np := n.InternalPath()
	if items, err := filepath.Glob(np + node.RevisionIDDelimiter + "*"); err == nil {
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
				baseNode := node.NewBaseNode(n.SpaceID, n.ID+node.RevisionIDDelimiter+parts[1], tp.lookup)
				_, blobSize, err := tp.lookup.ReadBlobIDAndSizeAttr(ctx, baseNode, nil)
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

	baseNode := node.NewBaseNode(spaceID, revisionKey, tp.lookup)
	// the revision's metadata may come from a stale cache entry, after another process
	// deleted the revision (see Decomposedfs.RestoreRevision)
	if _, err := os.Stat(baseNode.InternalPath()); err != nil {
		if os.IsNotExist(err) {
			return nil, nil, errtypes.NotFound(revisionKey)
		}
		return nil, nil, err
	}
	// a revision PrepareUpload kept of an upload that is still processing has no content yet:
	// the upload writes its blob only once it finished processing, see CommitUpload
	status, err := tp.lookup.MetadataBackend().Get(ctx, baseNode, prefixes.StatusPrefix)
	switch {
	case err == nil && strings.HasPrefix(string(status), node.ProcessingStatus):
		return nil, nil, errtypes.TooEarly(revisionKey)
	case err != nil && !metadata.IsAttrUnset(err):
		return nil, nil, errors.Wrapf(err, "Decomposedfs: could not read the status of revision '%s' of node '%s'", kp[1], n.ID)
	}
	blobid, blobsize, err := tp.lookup.ReadBlobIDAndSizeAttr(ctx, baseNode, nil)
	if err != nil {
		return nil, nil, errors.Wrapf(err, "Decomposedfs: could not read blob id and size for revision '%s' of node '%s'", kp[1], n.ID)
	}

	revisionNode := node.Node{
		BaseNode: node.BaseNode{SpaceID: spaceID},
		BlobID:   blobid,
		Blobsize: blobsize,
	} // blobsize is needed for the decomposeds3 blobstore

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
		reader, err = tp.ReadBlob(&revisionNode)
		if err != nil {
			return nil, nil, errors.Wrapf(err, "Decomposedfs: could not download blob of revision '%s' for node '%s'", n.ID, revisionKey)
		}
	}
	return ri, reader, nil
}

func (tp *Tree) RestoreRevision(ctx context.Context, sourceNode, targetNode metadata.MetadataNode, mtime time.Time) error {
	err := tp.lookup.CopyMetadata(ctx, sourceNode, targetNode, func(attributeName string, value []byte) (newValue []byte, copy bool) {
		return value, strings.HasPrefix(attributeName, prefixes.ChecksumPrefix) ||
			attributeName == prefixes.TypeAttr ||
			attributeName == prefixes.BlobIDAttr ||
			attributeName == prefixes.BlobsizeAttr
	})
	if err != nil {
		return errtypes.InternalError("failed to copy blob xattrs to old revision to node: " + err.Error())
	}
	// set the node mtime to the current time if no mtime was provided
	if mtime.IsZero() {
		mtime = time.Now()
	}
	err = tp.lookup.MetadataBackend().SetMultiple(ctx, targetNode,
		map[string][]byte{
			prefixes.MTimeAttr: []byte(mtime.UTC().Format(time.RFC3339Nano)),
		})
	if err != nil {
		return errtypes.InternalError("failed to set mtime attribute on node: " + err.Error())
	}

	return nil
}
