// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package decomposedfs

import (
	"context"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"

	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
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
	for id := target.ParentID; id != "" && id != n.SpaceID; {
		if id == n.ID {
			return errtypes.BadRequest("cannot move a node into itself")
		}
		parent, err := node.ReadNode(ctx, fs.lu, n.SpaceID, id, "", true, nil, true)
		if err != nil {
			return err
		}
		if !parent.Exists || parent.ParentID == id {
			return nil
		}
		id = parent.ParentID
	}
	return nil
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
	if err := oldNode.CheckLock(ctx); err != nil {
		return err
	}
	if oldNode.IsProcessing(ctx) {
		return errtypes.ResourceProcessing(oldRef.String())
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
		if err := n.CheckLock(ctx); err != nil {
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

	var size uint64
	if n.IsDir(ctx) {
		treeSize, err := n.GetTreeSize(ctx)
		if err != nil {
			return err
		}
		size = treeSize
	} else {
		size = uint64(n.Blobsize)
	}
	if target.SpaceRoot == nil {
		if err := target.FindStorageSpaceRoot(ctx); err != nil {
			return err
		}
	}
	_, err := node.CheckQuota(ctx, target.SpaceRoot, false, 0, size)
	return err
}
