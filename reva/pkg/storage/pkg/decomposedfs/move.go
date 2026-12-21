// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package decomposedfs

import (
	"context"
	"path/filepath"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"

	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/movetx"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/revisioncleanup"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
)

// moveStager is implemented by the trees that do the first part of a move into another space
// before the spaces are locked, see tree.Tree.StageMove
type moveStager interface {
	StageMove(ctx context.Context, oldNode, newNode *node.Node) (*movetx.Stage, error)
}

// ReplacesOnMove reports that Move replaces an existing destination when the context asks for it.
func (fs *Decomposedfs) ReplacesOnMove() bool {
	return true
}

func (fs *Decomposedfs) lockSpaces(refs ...*provider.Reference) (func(), error) {
	ids := make([]string, 0, len(refs))
	for _, ref := range refs {
		ids = append(ids, ref.GetResourceId().GetSpaceId())
	}
	return fs.lockSpaceIDs(ids...)
}

func (fs *Decomposedfs) lockSpace(id string) (func(), error) {
	return fs.lockSpaceIDs(id)
}

func (fs *Decomposedfs) lockSpaceIDs(ids ...string) (func(), error) {
	unlock, err := fs.spaceLocks.Lock(nil, ids)
	if err != nil {
		return nil, err
	}
	return func() { _ = unlock() }, nil
}

func (fs *Decomposedfs) checkNotBelow(ctx context.Context, target, n *node.Node) error {
	if target.SpaceID != n.SpaceID {
		return nil
	}
	if target.ID == n.ID {
		return errtypes.BadRequest("cannot move a node onto itself")
	}
	below, err := fs.isBelow(ctx, n.SpaceID, target.ParentID, n.ID)
	if err != nil {
		return err
	}
	if below {
		return errtypes.BadRequest("cannot move a node into itself")
	}
	return nil
}

func (fs *Decomposedfs) checkNotAncestor(ctx context.Context, replaced, n *node.Node) error {
	if replaced.SpaceID != n.SpaceID {
		return nil
	}
	below, err := fs.isBelow(ctx, n.SpaceID, n.ParentID, replaced.ID)
	if err != nil {
		return err
	}
	if below {
		return errtypes.BadRequest("cannot replace a folder the moved node is in")
	}
	return nil
}

func (fs *Decomposedfs) isBelow(ctx context.Context, spaceID, parentID, ancestorID string) (bool, error) {
	for id := parentID; id != "" && id != spaceID; {
		if id == ancestorID {
			return true, nil
		}
		parent, err := node.ReadNode(ctx, fs.lu, spaceID, id, "", true, nil, true)
		if err != nil {
			return false, err
		}
		if !parent.Exists || parent.ParentID == id {
			return false, nil
		}
		id = parent.ParentID
	}
	return false, nil
}

func (fs *Decomposedfs) checkDestination(ctx context.Context, oldNode, newNode *node.Node, newRef *provider.Reference) error {
	if newNode.Exists {
		if !ctxpkg.ContextGetMoveOverwrite(ctx) {
			return errtypes.AlreadyExists(filepath.Join(newNode.ParentID, newNode.Name))
		}
		if err := fs.checkReplaceable(ctx, newNode, newRef); err != nil {
			return err
		}
		if err := fs.checkNotAncestor(ctx, newNode, oldNode); err != nil {
			return err
		}
	}
	return fs.checkNotBelow(ctx, newNode, oldNode)
}

func (fs *Decomposedfs) relookup(ctx context.Context, ref *provider.Reference, n *node.Node) (*node.Node, error) {
	current, err := fs.lu.NodeFromResource(ctx, ref)
	if err != nil {
		return nil, err
	}
	if !current.Exists || current.ID != n.ID {
		f, _ := storagespace.FormatReference(ref)
		return nil, errtypes.NotFound(f)
	}
	return current, nil
}

func (fs *Decomposedfs) checkSource(ctx context.Context, oldNode *node.Node, oldRef *provider.Reference) error {
	check := oldNode.CheckLock
	if oldNode.IsDir(ctx) {
		check = func(ctx context.Context) error { return checkLockInTree(ctx, oldNode) }
	}
	if err := check(ctx); err != nil {
		return err
	}
	if oldNode.IsProcessing(ctx) {
		return errtypes.ResourceProcessing(oldRef.String())
	}
	return nil
}

func (fs *Decomposedfs) checkReplaceable(ctx context.Context, n *node.Node, ref *provider.Reference) error {
	if n.IsSpaceRoot(ctx) {
		return errtypes.BadRequest("cannot replace the root of a space")
	}
	rp, err := fs.p.AssemblePermissions(ctx, n)
	switch {
	case err != nil:
		return err
	case !rp.Delete:
		f, _ := storagespace.FormatReference(ref)
		if rp.Stat {
			return errtypes.PermissionDenied(f)
		}
		return errtypes.NotFound(f)
	}
	if err := n.CheckLock(ctx); err != nil {
		return err
	}
	if n.IsProcessing(ctx) {
		return errtypes.ResourceProcessing(n.ID)
	}
	return nil
}

// checkMovableAcrossSpaces refuses to move n into the space of target if a node below n is
// locked or still processed, or the quota of the target space does not allow it. Only while
// the space of n is locked, nothing below n changes afterwards.
func (fs *Decomposedfs) checkMovableAcrossSpaces(ctx context.Context, n, target *node.Node) error {
	walker, ok := fs.tp.(revisioncleanup.Walker)
	if !ok {
		return errtypes.NotSupported("cannot move across spaces in this storage")
	}
	var check func(n *node.Node) error
	check = func(n *node.Node) error {
		if n.IsProcessing(ctx) {
			return errtypes.ResourceProcessing(n.ID)
		}
		if err := checkLockInTree(ctx, n); err != nil {
			return err
		}
		if !n.IsDir(ctx) {
			return nil
		}
		children, err := walker.ListFolderKnownUnchecked(ctx, n)
		if err != nil {
			return err
		}
		for _, c := range children {
			if err := check(c); err != nil {
				return err
			}
		}
		return nil
	}
	if err := check(n); err != nil {
		return err
	}
	if err := fs.checkNoOpenUploads(ctx, n); err != nil {
		return err
	}

	size, err := nodeSize(ctx, n)
	if err != nil {
		return err
	}
	var replacedSize uint64
	if target.Exists {
		if replacedSize, err = nodeSize(ctx, target); err != nil {
			return err
		}
	}
	if target.SpaceRoot == nil {
		if err := target.FindStorageSpaceRoot(ctx); err != nil {
			return err
		}
	}
	_, err = node.CheckSpaceQuota(ctx, target.SpaceRoot, target.Exists, replacedSize, size)
	return err
}

func (fs *Decomposedfs) checkNoOpenUploads(ctx context.Context, n *node.Node) error {
	list := storage.ContextGetOpenUploads(ctx)
	if list == nil {
		return nil
	}
	uploads, err := list(ctx)
	if err != nil {
		return err
	}
	for _, u := range uploads {
		if u.SpaceID != n.SpaceID {
			continue
		}
		below := u.NodeID == n.ID
		if !below {
			below, _ = fs.isBelow(ctx, n.SpaceID, u.ParentID, n.ID)
		}
		if below {
			return errtypes.TooEarly("an upload into " + n.ID + " is in progress")
		}
	}
	return nil
}

func checkLockInTree(ctx context.Context, n *node.Node) error {
	if lock, _ := n.ReadLock(ctx, false); lock == nil {
		return nil
	}
	return n.CheckLock(ctx)
}

func nodeSize(ctx context.Context, n *node.Node) (uint64, error) {
	if n.IsDir(ctx) {
		return n.GetTreeSize(ctx)
	}
	return uint64(n.Blobsize), nil
}
