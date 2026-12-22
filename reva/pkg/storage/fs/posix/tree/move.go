// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/google/uuid"
	"github.com/pkg/xattr"

	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/blobstore"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/lookup"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/movetx"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/tree/propagator"
)

const (
	opLink           = "link"
	opRename         = "rename"
	opRecache        = "recache"
	opSetAttrs       = "set-attrs"
	opStripGrants    = "strip-grants"
	opUnlink         = "unlink"
	opForgetMetadata = "forget-metadata"
	opPropagate      = "propagate"
	opSetAside       = "set-aside"
	opTrash          = "trash"
	opSetGroup       = "set-group"
)

type movedNode struct {
	id  string
	dir bool
}

// Move replaces the target with the source, as a transaction, see package movetx
func (t *Tree) Move(ctx context.Context, oldNode *node.Node, newNode *node.Node) error {
	ctx, span := tracer.Start(ctx, "Move")
	defer span.End()

	if newNode.ID == "" {
		newNode.ID = oldNode.ID
	}
	from := filepath.Join(oldNode.ParentPath(), oldNode.Name)
	to := filepath.Join(newNode.ParentPath(), newNode.Name)
	crossSpace := oldNode.SpaceID != newNode.SpaceID
	if crossSpace {
		if err := sameDevice(t.lookup.InternalSpaceRoot(oldNode.SpaceID), t.lookup.InternalSpaceRoot(newNode.SpaceID)); err != nil {
			return err
		}
	}

	var size int64
	if oldNode.IsDir(ctx) {
		treeSize, err := oldNode.GetTreeSize(ctx)
		if err != nil {
			return err
		}
		size = int64(treeSize)
	} else {
		size = oldNode.Blobsize
	}
	if t.moves.Holds(oldNode.ID, newNode.ID) {
		return errtypes.Unavailable("the node is changed by a move that is not finished yet")
	}
	j, err := t.moveJournal(ctx, movedItem{
		from: from, to: to,
		srcSpace: oldNode.SpaceID, dstSpace: newNode.SpaceID,
		id:          oldNode.ID,
		oldParentID: oldNode.ParentID, newParentID: newNode.ParentID, newName: newNode.Name,
		size: size,
	}, from, false)
	if err != nil {
		return err
	}
	if newNode.Exists && newNode.ID != oldNode.ID {
		if err := t.planReplacement(ctx, j, newNode); err != nil {
			return err
		}
	}

	ctx = context.WithValue(ctx, renamedNodeKey{}, renamedNode{
		spaceID: newNode.SpaceID, id: oldNode.ID, parentID: newNode.ParentID, name: newNode.Name,
	})
	return t.moves.Run(ctx, j)
}

type renamedNodeKey struct{}

type renamedNode struct {
	spaceID, id, parentID, name string
}

// rename commits a move. The watcher assimilates the moved item under its metadata lock: the
// rename holds that lock until the id cache and the attributes know the new path, so that the
// assimilation finds the move done instead of taking it for a change outside of OpenCloud. The
// operations after the commit repeat these updates, for a move the recovery completes.
func (t *Tree) rename(ctx context.Context, op movetx.Op) error {
	rn, ok := ctx.Value(renamedNodeKey{}).(renamedNode)
	if !ok {
		return t.renameNoReplace(ctx, op)
	}
	n := node.NewBaseNode(rn.spaceID, rn.id, t.lookup)
	unlock, err := t.lookup.MetadataBackend().Lock(n)
	if err != nil {
		return errors.Join(errors.New("posixfs: could not lock the node to move"), err)
	}
	defer func() {
		if err := unlock(); err != nil {
			t.log.Error().Err(err).Str("path", op.To).Msg("could not unlock the moved node")
		}
	}()
	if err := t.renameNoReplace(ctx, op); err != nil {
		return err
	}
	if err := t.lookup.IDCache.DeleteByPath(ctx, op.From); err != nil {
		t.log.Error().Err(err).Str("path", op.From).Msg("could not remove the old path of a moved node from the id cache")
	}
	if err := t.lookup.CacheID(ctx, rn.spaceID, rn.id, op.To); err != nil {
		t.log.Error().Err(err).Str("path", op.To).Msg("could not cache the id of a moved node")
	}
	if err := t.lookup.MetadataBackend().SetMultiple(ctx, n, map[string][]byte{
		prefixes.ParentidAttr: []byte(rn.parentID),
		prefixes.NameAttr:     []byte(rn.name),
	}); err != nil {
		t.log.Error().Err(err).Str("path", op.To).Msg("could not update the attributes of a moved node")
	}
	return nil
}

func (t *Tree) renameNoReplace(ctx context.Context, op movetx.Op) error {
	err := movetx.RenameNoReplace(op.From, op.To)
	if errors.Is(err, movetx.ErrExists) {
		return errtypes.AlreadyExists(filepath.Base(op.To))
	}
	if errors.Is(err, fs.ErrNotExist) {
		return errtypes.NotFound(filepath.Base(op.From))
	}
	if err != nil {
		return err
	}
	_ = t.lookup.IDCache.DeleteByPath(ctx, op.To)
	return nil
}

func (t *Tree) planReplacement(ctx context.Context, j *movetx.Journal, replaced *node.Node) error {
	var size int64
	if replaced.IsDir(ctx) {
		treeSize, err := replaced.GetTreeSize(ctx)
		if err != nil {
			return err
		}
		size = int64(treeSize)
	} else {
		size = replaced.Blobsize
	}
	j.ID = uuid.New().String()
	spaceRoot := t.lookup.InternalSpaceRoot(replaced.SpaceID)
	entry := filepath.Join(replaced.ParentPath(), replaced.Name)
	aside := filepath.Join(spaceRoot, blobstore.TMPDir, "replaced-"+j.ID)
	origin := strings.TrimPrefix(strings.TrimPrefix(entry, spaceRoot), string(filepath.Separator))
	j.Before = append(j.Before, movetx.Op{Kind: opSetAside, From: entry, To: aside, Set: missingDirs(aside, spaceRoot)})
	j.After = append([]movetx.Op{
		{Kind: opTrash, Space: replaced.SpaceID, Node: replaced.ID, From: aside, To: entry, Blob: origin},
		{Kind: opPropagate, Space: replaced.SpaceID, Node: replaced.ID, To: replaced.ParentID, Size: -size},
	}, j.After...)
	return nil
}

func (t *Tree) grantsOf(ctx context.Context, spaceID, id string) (map[string][]byte, error) {
	attrs, err := t.lookup.MetadataBackend().All(ctx, node.NewBaseNode(spaceID, id, t.lookup))
	if err != nil {
		return nil, err
	}
	grants := map[string][]byte{}
	for k, v := range attrs {
		if strings.HasPrefix(k, prefixes.GrantPrefix) {
			grants[k] = v
		}
	}
	return grants, nil
}

type movedItem struct {
	from, to             string
	srcSpace, dstSpace   string
	id                   string
	oldParentID          string
	newParentID, newName string
	size                 int64
}

func (t *Tree) moveJournal(ctx context.Context, m movedItem, tree string, committed bool) (*movetx.Journal, error) {
	crossSpace := m.srcSpace != m.dstSpace
	j := &movetx.Journal{Commit: movetx.Op{Kind: opRename, From: m.from, To: m.to}, Spaces: []string{m.dstSpace}}
	if crossSpace {
		j.Spaces = append(j.Spaces, m.srcSpace)
	}
	recache := movetx.Op{Kind: opRecache, Space: m.dstSpace, From: m.from, To: m.to}
	if crossSpace {
		recache.Set = map[string][]byte{prefixes.SpaceIDAttr: []byte(m.dstSpace)}
	}
	j.After = append(j.After,
		recache,
		movetx.Op{Kind: opSetAttrs, Space: m.dstSpace, Node: m.id, Set: map[string][]byte{
			prefixes.ParentidAttr: []byte(m.newParentID),
			prefixes.NameAttr:     []byte(m.newName),
		}},
	)

	var nodes []movedNode
	if crossSpace {
		var err error
		nodes, err = collectMovedNodes(tree, xattr.LGet)
		if err != nil {
			return nil, err
		}
		srcMeta := filepath.Join(t.lookup.InternalSpaceRoot(m.srcSpace), lookup.MetadataDir)
		dstMeta := filepath.Join(t.lookup.InternalSpaceRoot(m.dstSpace), lookup.MetadataDir)
		setGroup := movetx.Op{Kind: opSetGroup, Space: m.dstSpace, From: m.to, Set: map[string][]byte{}}
		for _, mn := range nodes {
			if committed {
				j.After = append(j.After, movetx.Op{Kind: opStripGrants, Space: m.dstSpace, Node: mn.id})
			} else {
				grants, err := t.grantsOf(ctx, m.srcSpace, mn.id)
				if err != nil {
					return nil, err
				}
				if len(grants) > 0 {
					j.Before = append(j.Before, movetx.Op{Kind: opStripGrants, Space: m.srcSpace, Node: mn.id, Set: grants})
				}
			}
			files, err := metadataFiles(srcMeta, mn.id)
			if err != nil {
				return nil, err
			}
			for _, f := range files {
				rel, _ := filepath.Rel(srcMeta, f)
				target := filepath.Join(dstMeta, rel)
				link := movetx.Op{Kind: opLink, From: f, To: target, Set: missingDirs(target, dstMeta)}
				setGroup.Set[target] = nil
				if committed {
					j.After = append(j.After, link)
				} else {
					j.Before = append(j.Before, link)
				}
				j.After = append(j.After, movetx.Op{Kind: opUnlink, From: f})
				if revID, ok := revisionID(rel); ok {
					j.After = append(j.After, movetx.Op{Kind: opForgetMetadata, Space: m.srcSpace, Node: revID})
				}
			}
			j.After = append(j.After, movetx.Op{Kind: opForgetMetadata, Space: m.srcSpace, Node: mn.id})
		}
		if t.options.UseSpaceGroups {
			j.After = append(j.After, setGroup)
		}
	}

	if m.oldParentID == m.newParentID && !crossSpace {
		j.After = append(j.After, movetx.Op{Kind: opPropagate, Space: m.dstSpace, Node: m.id, To: m.newParentID})
	} else {
		j.After = append(j.After,
			movetx.Op{Kind: opPropagate, Space: m.srcSpace, Node: m.id, To: m.oldParentID, Size: -m.size},
			movetx.Op{Kind: opPropagate, Space: m.dstSpace, Node: m.id, To: m.newParentID, Size: m.size},
		)
	}
	if len(nodes) > 0 && t.es != nil {
		ids := make([]string, 0, len(nodes))
		for _, mn := range nodes {
			ids = append(ids, mn.id)
		}
		publish, err := movetx.NewPublishUnshared(ctx, t.options.MountID, m.srcSpace, ids)
		if err != nil {
			return nil, err
		}
		j.After = append(j.After, publish)
	}
	return j, nil
}

func (t *Tree) setGroup(op movetx.Op) error {
	fi, err := os.Stat(t.lookup.InternalSpaceRoot(op.Space))
	if err != nil {
		return err
	}
	gid := int(fi.Sys().(*syscall.Stat_t).Gid)
	unscope, err := t.userMapper.ScopeUserByIds(-1, gid)
	if err != nil {
		return err
	}
	defer func() { _ = unscope() }()

	chgrp := func(p string) error {
		err := ignoreNotExist(os.Lchown(p, -1, gid))
		if errors.Is(err, fs.ErrPermission) {
			t.log.Warn().Err(err).Str("path", p).Int("gid", gid).Msg("could not give a moved file the group of its space")
			return nil
		}
		return err
	}
	err = filepath.WalkDir(op.From, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return ignoreNotExist(err)
		}
		return chgrp(p)
	})
	if err != nil {
		return err
	}
	for f := range op.Set {
		if err := chgrp(f); err != nil {
			return err
		}
	}
	return nil
}

func sameFile(a, b string) (bool, error) {
	fa, err := os.Lstat(a)
	if err != nil {
		return false, err
	}
	fb, err := os.Lstat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(fa, fb), nil
}

func sameDevice(a, b string) error {
	da, err := device(a)
	if err != nil {
		return err
	}
	db, err := device(b)
	if err != nil {
		return err
	}
	if da != db {
		return errtypes.NotSupported("cannot move between spaces on different file systems")
	}
	return nil
}

func collectMovedNodes(p string, getXattr func(path, name string) ([]byte, error)) ([]movedNode, error) {
	var nodes []movedNode
	err := filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		id, err := getXattr(path, prefixes.IDAttr)
		if err != nil && !metadata.IsAttrUnset(err) && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if len(id) == 0 {
			if d.IsDir() && path != p {
				return filepath.SkipDir
			}
			return nil
		}
		nodes = append(nodes, movedNode{id: string(id), dir: d.IsDir()})
		return nil
	})
	return nodes, err
}

func metadataFiles(metaDir, id string) ([]string, error) {
	prefix := filepath.Join(metaDir, lookup.Pathify(id, 4, 2))
	matches, err := filepath.Glob(prefix + "*")
	if err != nil {
		return nil, err
	}
	files := make([]string, 0, len(matches))
	for _, m := range matches {
		rest := strings.TrimPrefix(m, prefix)
		if rest != "" && !strings.HasPrefix(rest, ".") {
			continue
		}
		files = append(files, m)
	}
	return files, nil
}

func revisionID(rel string) (string, bool) {
	if !strings.Contains(rel, node.RevisionIDDelimiter) || strings.HasSuffix(rel, ".mpk") {
		return "", false
	}
	return strings.ReplaceAll(rel, string(filepath.Separator), ""), true
}

func missingDirs(p, stop string) map[string][]byte {
	dirs := map[string][]byte{}
	for dir := filepath.Dir(p); strings.HasPrefix(dir, stop); dir = filepath.Dir(dir) {
		if _, err := os.Lstat(dir); err == nil {
			break
		}
		dirs[dir] = nil
		if dir == stop {
			break
		}
	}
	return dirs
}

func ignoreNotExist(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (t *Tree) recache(ctx context.Context, op movetx.Op) error {
	if op.From != "" {
		if err := t.lookup.IDCache.DeleteByPath(ctx, op.From); err != nil {
			return err
		}
	}
	newSpace := op.Set[prefixes.SpaceIDAttr]
	return filepath.WalkDir(op.To, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		id, err := xattr.LGet(path, prefixes.IDAttr)
		if err != nil && !metadata.IsAttrUnset(err) && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if len(id) == 0 {
			if d.IsDir() && path != op.To {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() && newSpace != nil {
			if err := xattr.LSet(path, prefixes.SpaceIDAttr, newSpace); err != nil {
				return err
			}
		}
		if err := t.lookup.CacheID(ctx, op.Space, string(id), path); err != nil {
			return err
		}
		return t.lookup.MetadataBackend().InvalidateCache(ctx, node.NewBaseNode(op.Space, string(id), t.lookup))
	})
}

// Do runs an operation of a move, see movetx.Executor
func (t *Tree) Do(ctx context.Context, op movetx.Op) error {
	backend := t.lookup.MetadataBackend()
	switch op.Kind {
	case opLink:
		if err := os.MkdirAll(filepath.Dir(op.To), 0700); err != nil {
			return err
		}
		err := os.Link(op.From, op.To)
		if errors.Is(err, fs.ErrExist) {
			if same, _ := sameFile(op.From, op.To); same {
				return nil
			}
			return fmt.Errorf("%s: %w", op.To, movetx.ErrTargetExists)
		}
		return err

	case opRename:
		return t.rename(ctx, op)

	case opRecache:
		return t.recache(ctx, op)

	case opSetAttrs:
		return backend.SetMultiple(ctx, node.NewBaseNode(op.Space, op.Node, t.lookup), op.Set)

	case opStripGrants:
		n := node.NewBaseNode(op.Space, op.Node, t.lookup)
		attrs, err := backend.All(ctx, n)
		if err != nil {
			return ignoreNotExist(err)
		}
		for k := range attrs {
			if strings.HasPrefix(k, prefixes.GrantPrefix) {
				if err := backend.Remove(ctx, n, k); err != nil {
					return err
				}
			}
		}
		return nil

	case opUnlink:
		return ignoreNotExist(os.Remove(op.From))

	case opForgetMetadata:
		return backend.InvalidateCache(ctx, node.NewBaseNode(op.Space, op.Node, t.lookup))

	case opSetAside:
		if err := os.MkdirAll(filepath.Dir(op.To), 0700); err != nil {
			return err
		}
		err := movetx.RenameNoReplace(op.From, op.To)
		if errors.Is(err, fs.ErrNotExist) {
			return errtypes.NotFound(filepath.Base(op.From))
		}
		return err

	case opTrash:
		if err := t.lookup.IDCache.DeleteByPath(ctx, op.To); err != nil {
			return err
		}
		if err := backend.InvalidateCache(ctx, node.NewBaseNode(op.Space, op.Node, t.lookup)); err != nil {
			return err
		}
		return t.trashbin.MoveAsideToTrash(t.lookup.InternalSpaceRoot(op.Space), op.Node, op.Blob, op.From)

	case opSetGroup:
		return t.setGroup(op)

	case movetx.OpPublishUnshared:
		if t.es == nil {
			return errors.New("no event stream to publish the unshared nodes of a move")
		}
		return movetx.PublishUnshared(ctx, t.es, op)

	case opPropagate:
		root, err := t.lookup.NodeFromSpaceID(ctx, op.Space)
		if err != nil {
			return err
		}
		n := node.New(op.Space, op.Node, op.To, "", 0, "", 0, nil, t.lookup)
		n.SpaceRoot = root
		if movetx.IsDeferred(ctx) {
			ctx = propagator.WithRecalculation(ctx, t.ListFolderKnownUnchecked)
		}
		return t.Propagate(ctx, n, op.Size)
	}
	return fmt.Errorf("unknown move operation %q", op.Kind)
}

// Undo reverts an operation before the commit, see movetx.Executor
func (t *Tree) Undo(ctx context.Context, op movetx.Op) error {
	switch op.Kind {
	case opLink:
		if err := ignoreNotExist(os.Remove(op.To)); err != nil {
			return err
		}
	case opStripGrants:
		if movetx.IsDeferred(ctx) {
			t.log.Warn().Str("space", op.Space).Str("node", op.Node).Msg("not restoring the grants of a node whose move was undone later, its shares may have changed in the meantime")
			return nil
		}
		n := node.NewBaseNode(op.Space, op.Node, t.lookup)
		if err := t.lookup.MetadataBackend().SetMultiple(ctx, n, op.Set); err != nil {
			return ignoreNotExist(err)
		}
		return nil
	case opSetAside:
		if _, err := os.Lstat(op.To); err == nil {
			if err := movetx.RenameNoReplace(op.To, op.From); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("cannot undo move operation %q", op.Kind)
	}
	dirs := make([]string, 0, len(op.Set))
	for dir := range op.Set {
		dirs = append(dirs, dir)
	}
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, dir := range dirs {
		_ = os.Remove(dir)
	}
	return nil
}

// Committed tells whether the rename that commits a move ran, see movetx.Executor
func (t *Tree) Committed(_ context.Context, op movetx.Op) (bool, error) {
	if _, err := os.Lstat(op.To); err != nil {
		return false, ignoreNotExist(err)
	}
	_, err := os.Lstat(op.From)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	return false, err
}

var _ movetx.Executor = (*Tree)(nil)
