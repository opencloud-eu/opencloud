// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"context"
	"os"
	"path/filepath"
	"strconv"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/pkg/xattr"

	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/lookup"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/spaceidindex"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

type pathIdentity struct {
	spaceID, id, parentID string
}

func (t *Tree) repairMoveAcrossSpaces(ctx context.Context, path string, ident pathIdentity, newSpace, newParentID string) (bool, error) {
	spaceID, id, parentID := ident.spaceID, ident.id, ident.parentID
	if id == "" || id == spaceID {
		return false, nil
	}
	dir := filepath.Dir(path)
	var err error
	if newSpace == "" {
		if newSpace, err = t.findSpaceId(dir); err != nil {
			return false, nil
		}
	}
	if spaceID == newSpace {
		return false, nil
	}
	if newParentID == "" {
		if _, newParentID, _, _, err = t.lookup.MetadataBackend().IdentifyPath(ctx, dir); err != nil || newParentID == "" {
			return false, nil
		}
	}

	oldSpace := spaceID
	if oldSpace == "" {
		if parentID == newParentID {
			return false, nil
		}
		if p, err := t.lookup.GetCachedID(ctx, newSpace, id); err == nil && p != "" {
			return false, nil
		}
		oldSpace = t.findPreviousSpace(ctx, id, path, newSpace)
	}
	if oldSpace == "" || oldSpace == newSpace || t.moves.Holds(id) {
		return false, nil
	}

	oldPath, _ := t.lookup.GetCachedID(ctx, oldSpace, id)
	if oldPath == path {
		oldPath = ""
	}
	if oldPath != "" {
		if _, err := os.Lstat(oldPath); err == nil {
			return false, nil
		}
	}

	fi, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	size := fi.Size()
	if fi.IsDir() {
		size = 0
		if v, err := xattr.LGet(path, prefixes.TreesizeAttr); err == nil {
			size, _ = strconv.ParseInt(string(v), 10, 64)
		}
	}

	t.log.Info().Str("path", path).Str("from", oldSpace).Str("to", newSpace).Msg("finishing a move into another space on disk")
	j, moved, err := t.moveJournal(ctx, movedItem{
		from: oldPath, to: path,
		srcSpace: oldSpace, dstSpace: newSpace,
		id:          id,
		oldParentID: parentID, newParentID: newParentID, newName: filepath.Base(path),
		size: size,
	}, path, true)
	if err != nil {
		return false, err
	}
	if err := t.moves.Finish(ctx, j); err != nil {
		return false, err
	}
	unshared := make([]*provider.ResourceId, 0, len(moved))
	for _, mn := range moved {
		unshared = append(unshared, &provider.ResourceId{StorageId: t.options.MountID, SpaceId: oldSpace, OpaqueId: mn.id})
	}
	for _, ev := range events.NewResourcesUnshared(nil, unshared, utils.TSNow()) {
		t.PublishEvent(ev)
	}
	return true, nil
}

func (t *Tree) findPreviousSpace(ctx context.Context, id, path, except string) string {
	index := spaceidindex.New(filepath.Join(t.options.Root, lookup.IndexesDir), "by-type")
	types, err := index.Indexes()
	if err != nil {
		return ""
	}
	for _, typ := range types {
		spaces, err := index.Load(typ)
		if err != nil {
			continue
		}
		for spaceID := range spaces {
			if spaceID == except {
				continue
			}
			if p, err := t.lookup.GetCachedID(ctx, spaceID, id); err == nil && p != "" && p != path {
				return spaceID
			}
		}
	}
	return ""
}
