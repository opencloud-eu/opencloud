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
	"time"

	"github.com/google/uuid"

	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/lookup"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/movetx"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/tree/propagator"
)

const (
	opCopyNode     = "copy-node"
	opCopyMetadata = "copy-metadata"
	opCopyBlob     = "copy-blob"
	opRename       = "rename"
	opSetAttrs     = "set-attrs"
	opRemoveNode   = "remove-node"
	opRemoveBlob   = "remove-blob"
	opPropagate    = "propagate"
	opUncache      = "uncache"
	opSetAside     = "set-aside"
	opTrash        = "trash"
)

type movedNode struct {
	id        string
	dir       bool
	revisions []string
	blobs     []string
}

// Move replaces the target with the source, as a transaction, see package movetx
func (t *Tree) Move(ctx context.Context, oldNode *node.Node, newNode *node.Node) error {
	ctx, span := tracer.Start(ctx, "Move")
	defer span.End()

	var (
		j   *movetx.Journal
		err error
	)
	st := movetx.StageFromContext(ctx)
	if t.moves.HoldsBesides(st, oldNode.ID, newNode.ID) {
		st.Discard(ctx)
		return errtypes.Unavailable("the node is changed by a move that is not finished yet")
	}
	if oldNode.SpaceID == newNode.SpaceID {
		j, err = t.planMoveWithinSpace(ctx, oldNode, newNode)
	} else {
		j, err = t.planMoveAcrossSpaces(ctx, oldNode, newNode, st)
	}
	if err == nil && newNode.Exists {
		err = t.planReplacement(ctx, j, newNode)
	}
	if err != nil {
		st.Discard(ctx)
		return err
	}
	return t.moves.RunStaged(ctx, j, st)
}

// StageMove copies the blobs of the nodes a move into another space takes along before the
// move locks the spaces, see movetx.Engine.Stage. The move continues the stage it finds in its
// context, see movetx.ContextWithStage. It returns no stage if there is nothing to copy.
func (t *Tree) StageMove(ctx context.Context, oldNode, newNode *node.Node) (*movetx.Stage, error) {
	if oldNode.SpaceID == newNode.SpaceID {
		return nil, nil
	}
	if _, ok := t.blobstore.(node.SpaceBlobstore); !ok {
		return nil, nil
	}
	if t.moves.Holds(oldNode.ID) {
		return nil, errtypes.Unavailable("the node is changed by a move that is not finished yet")
	}
	return t.moves.Stage(ctx, oldNode.SpaceID, func() ([]movetx.Op, error) {
		nodes, err := t.collectMovedNodes(ctx, oldNode.SpaceID, oldNode.ID)
		if err != nil {
			t.log.Debug().Err(err).Str("node", oldNode.ID).Msg("could not stage a move, copying the blobs while the spaces are locked")
			return nil, nil
		}
		return t.copyBlobOps(nodes, oldNode.SpaceID, newNode.SpaceID, oldNode.ID), nil
	})
}

func (t *Tree) copyBlobOps(nodes []movedNode, src, dst, moved string) []movetx.Op {
	seen := map[string]bool{}
	var ops []movetx.Op
	for _, mn := range nodes {
		for _, b := range mn.blobs {
			if !seen[b] {
				seen[b] = true
				ops = append(ops, movetx.Op{Kind: opCopyBlob, Space: src, To: dst, Node: moved, Blob: b})
			}
		}
	}
	return ops
}

func (t *Tree) planReplacement(ctx context.Context, j *movetx.Journal, replaced *node.Node) error {
	size, err := t.movedSize(ctx, replaced)
	if err != nil {
		return err
	}
	origin, err := t.lookup.Path(ctx, replaced, node.NoCheck)
	if err != nil {
		return err
	}
	if j.ID == "" {
		j.ID = uuid.New().String()
	}
	entry := filepath.Join(replaced.ParentPath(), replaced.Name)
	aside := filepath.Join(t.options.Root, "spaces", lookup.Pathify(replaced.SpaceID, 1, 2), "tmp", "replaced-"+j.ID)
	j.Before = append(j.Before, movetx.Op{Kind: opSetAside, From: entry, To: aside, Set: t.missingDirs(aside)})
	j.After = append([]movetx.Op{
		{Kind: opUncache, From: entry},
		{Kind: opTrash, Space: replaced.SpaceID, Node: replaced.ID, From: aside, To: origin, Set: map[string][]byte{
			"time": []byte(time.Now().UTC().Format(time.RFC3339Nano)),
		}},
		{Kind: opPropagate, Space: replaced.SpaceID, Node: replaced.ID, To: replaced.ParentID, Size: -size},
	}, j.After...)
	return nil
}

func (t *Tree) trashReplaced(ctx context.Context, op movetx.Op) error {
	if _, err := os.Lstat(op.From); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	backend := t.lookup.MetadataBackend()
	deletionTime := string(op.Set["time"])
	n := node.NewBaseNode(op.Space, op.Node, t.lookup)
	trashed := node.NewBaseNode(op.Space, op.Node+node.TrashIDDelimiter+deletionTime, t.lookup)
	nodePath, trashPath := n.InternalPath(), trashed.InternalPath()

	if _, err := os.Lstat(nodePath); err == nil {
		if err := backend.Set(ctx, n, prefixes.TrashOriginAttr, []byte(op.To)); err != nil {
			return err
		}
	}
	trashLink := filepath.Join(t.options.Root, "spaces", lookup.Pathify(op.Space, 1, 2), "trash", lookup.Pathify(op.Node, 4, 2))
	if err := os.MkdirAll(filepath.Dir(trashLink), 0700); err != nil {
		return err
	}
	target := "../../../../../nodes/" + lookup.Pathify(op.Node, 4, 2) + node.TrashIDDelimiter + deletionTime
	if err := os.Symlink(target, trashLink); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if _, err := os.Lstat(nodePath); err == nil {
		if err := os.Rename(nodePath, trashPath); err != nil {
			return err
		}
	}
	if _, err := os.Lstat(backend.MetadataPath(n)); err == nil {
		if err := backend.Rename(n, trashed); err != nil {
			return err
		}
	}
	_ = os.Remove(nodePath + ".lock")
	_ = os.Remove(backend.LockfilePath(n))
	return ignoreNotExist(os.Remove(op.From))
}

func (t *Tree) movedSize(ctx context.Context, n *node.Node) (int64, error) {
	if n.IsDir(ctx) {
		treeSize, err := n.GetTreeSize(ctx)
		if err != nil {
			return 0, err
		}
		return int64(treeSize), nil
	}
	return n.Blobsize, nil
}

func (t *Tree) planMoveWithinSpace(ctx context.Context, oldNode, newNode *node.Node) (*movetx.Journal, error) {
	from := filepath.Join(oldNode.ParentPath(), oldNode.Name)
	j := &movetx.Journal{
		Spaces: []string{oldNode.SpaceID},
		Commit: movetx.Op{Kind: opRename, From: from, To: filepath.Join(newNode.ParentPath(), newNode.Name)},
	}
	j.After = append(j.After, movetx.Op{Kind: opSetAttrs, Space: oldNode.SpaceID, Node: oldNode.ID, Set: map[string][]byte{
		prefixes.ParentidAttr: []byte(newNode.ParentID),
		prefixes.NameAttr:     []byte(newNode.Name),
	}})
	if oldNode.ParentID == newNode.ParentID {
		j.After = append(j.After, movetx.Op{Kind: opPropagate, Space: newNode.SpaceID, Node: oldNode.ID, To: newNode.ParentID})
	} else {
		size, err := t.movedSize(ctx, oldNode)
		if err != nil {
			return nil, err
		}
		j.After = append(j.After,
			movetx.Op{Kind: opPropagate, Space: oldNode.SpaceID, Node: oldNode.ID, To: oldNode.ParentID, Size: -size},
			movetx.Op{Kind: opPropagate, Space: newNode.SpaceID, Node: oldNode.ID, To: newNode.ParentID, Size: size},
		)
	}
	j.After = append(j.After, movetx.Op{Kind: opUncache, From: from})
	return j, nil
}

func (t *Tree) planMoveAcrossSpaces(ctx context.Context, oldNode, newNode *node.Node, st *movetx.Stage) (*movetx.Journal, error) {
	if _, ok := t.blobstore.(node.SpaceBlobstore); !ok {
		return nil, errtypes.NotSupported("cannot move across spaces with this blobstore")
	}
	size, err := t.movedSize(ctx, oldNode)
	if err != nil {
		return nil, err
	}
	nodes, err := t.collectMovedNodes(ctx, oldNode.SpaceID, oldNode.ID)
	if err != nil {
		return nil, err
	}

	src, dst := oldNode.SpaceID, newNode.SpaceID
	from := filepath.Join(oldNode.ParentPath(), oldNode.Name)
	j := &movetx.Journal{
		Spaces: []string{src, dst},
		Commit: movetx.Op{Kind: opRename, From: from, To: filepath.Join(newNode.ParentPath(), newNode.Name)},
	}
	if st != nil {
		j.ID = st.ID()
	}
	blobs := map[string]bool{}
	for _, mn := range nodes {
		set := map[string][]byte{}
		if mn.id == oldNode.ID {
			set[prefixes.ParentidAttr] = []byte(newNode.ParentID)
			set[prefixes.NameAttr] = []byte(newNode.Name)
		}
		if mn.dir {
			set[prefixes.SpaceIDAttr] = []byte(dst)
		}
		j.Before = append(j.Before,
			movetx.Op{Kind: opCopyNode, Space: src, To: dst, Node: mn.id, Set: t.missingDirs(t.lookup.InternalPath(dst, mn.id))},
			movetx.Op{Kind: opCopyMetadata, Space: src, To: dst, Node: mn.id, Set: set},
		)
		for _, rev := range mn.revisions {
			j.Before = append(j.Before,
				movetx.Op{Kind: opCopyNode, Space: src, To: dst, Node: rev},
				movetx.Op{Kind: opCopyMetadata, Space: src, To: dst, Node: rev},
			)
		}
		for _, b := range mn.blobs {
			if !blobs[b] {
				blobs[b] = true
				op := movetx.Op{Kind: opCopyBlob, Space: src, To: dst, Node: oldNode.ID, Blob: b}
				if st != nil && st.Has(op) {
					j.Staged = append(j.Staged, op)
				} else {
					j.Before = append(j.Before, op)
				}
			}
		}
		j.After = append(j.After, movetx.Op{Kind: opRemoveNode, Space: src, Node: mn.id})
		for _, rev := range mn.revisions {
			j.After = append(j.After, movetx.Op{Kind: opRemoveNode, Space: src, Node: rev})
		}
	}
	for b := range blobs {
		j.After = append(j.After, movetx.Op{Kind: opRemoveBlob, Space: src, Blob: b})
	}
	j.After = append(j.After,
		movetx.Op{Kind: opPropagate, Space: src, Node: oldNode.ID, To: oldNode.ParentID, Size: -size},
		movetx.Op{Kind: opPropagate, Space: dst, Node: oldNode.ID, To: newNode.ParentID, Size: size},
		movetx.Op{Kind: opUncache, From: from},
	)
	if t.publisher != nil {
		ids := make([]string, 0, len(nodes))
		for _, mn := range nodes {
			ids = append(ids, mn.id)
		}
		publish, err := movetx.NewPublishUnshared(ctx, t.options.MountID, src, ids)
		if err != nil {
			return nil, err
		}
		j.After = append(j.After, publish)
	}
	return j, nil
}

func (t *Tree) missingDirs(p string) map[string][]byte {
	dirs := map[string][]byte{}
	for dir := filepath.Dir(p); dir != t.options.Root && dir != "." && dir != "/"; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(dir); err == nil {
			break
		}
		dirs[dir] = nil
	}
	return dirs
}

func (t *Tree) collectMovedNodes(ctx context.Context, spaceID, id string) ([]movedNode, error) {
	p := t.lookup.InternalPath(spaceID, id)
	fi, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	mn := movedNode{id: id, dir: fi.IsDir()}

	matches, err := filepath.Glob(p + node.RevisionIDDelimiter + "*")
	if err != nil {
		return nil, err
	}
	backend := t.lookup.MetadataBackend()
	blobOf := func(nodeID string) error {
		attrs, err := backend.All(ctx, node.NewBaseNode(spaceID, nodeID, t.lookup))
		if err != nil {
			return err
		}
		if b := string(attrs[prefixes.BlobIDAttr]); b != "" {
			mn.blobs = append(mn.blobs, b)
		}
		return nil
	}
	for _, m := range matches {
		if backend.IsMetaFile(m) || strings.HasSuffix(m, ".mlock") || strings.HasSuffix(m, ".lock") {
			continue
		}
		rev := id + strings.TrimPrefix(m, p)
		mn.revisions = append(mn.revisions, rev)
		if err := blobOf(rev); err != nil {
			return nil, err
		}
	}
	if !mn.dir {
		if err := blobOf(id); err != nil {
			return nil, err
		}
		return []movedNode{mn}, nil
	}

	nodes := []movedNode{mn}
	entries, err := os.ReadDir(p)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.Type()&os.ModeSymlink == 0 {
			continue
		}
		childID, err := childIDFromLink(filepath.Join(p, e.Name()))
		if err != nil {
			return nil, err
		}
		children, err := t.collectMovedNodes(ctx, spaceID, childID)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, children...)
	}
	return nodes, nil
}

func copyLockfile(from, to string) error {
	b, err := os.ReadFile(from + ".lock")
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return os.WriteFile(to+".lock", b, 0600)
}

func childIDFromLink(link string) (string, error) {
	target, err := os.Readlink(link)
	if err != nil {
		return "", err
	}
	rel, ok := strings.CutPrefix(target, "../../../../../")
	if !ok {
		return "", errtypes.InternalError("malformed link to a child: " + link)
	}
	return strings.ReplaceAll(rel, "/", ""), nil
}

func removeDirs(dirs map[string][]byte) {
	sorted := make([]string, 0, len(dirs))
	for dir := range dirs {
		sorted = append(sorted, dir)
	}
	sort.Slice(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })
	for _, dir := range sorted {
		_ = os.Remove(dir)
	}
}

func ignoreNotExist(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func removeEmptyParents(p string) {
	for dir := filepath.Dir(p); ; dir = filepath.Dir(dir) {
		base := filepath.Base(dir)
		if base == "nodes" || base == "blobs" || base == "." || base == "/" {
			return
		}
		if os.Remove(dir) != nil {
			return
		}
	}
}

// Do runs an operation of a move, see movetx.Executor
func (t *Tree) Do(ctx context.Context, op movetx.Op) error {
	backend := t.lookup.MetadataBackend()
	switch op.Kind {
	case opCopyNode:
		from, to := t.lookup.InternalPath(op.Space, op.Node), t.lookup.InternalPath(op.To, op.Node)
		fi, err := os.Lstat(from)
		if err != nil {
			return err
		}
		if _, err := os.Lstat(to); err == nil {
			return fmt.Errorf("node %s: %w", op.Node, movetx.ErrTargetExists)
		}
		if mp := backend.MetadataPath(node.NewBaseNode(op.To, op.Node, t.lookup)); mp != to {
			if _, err := os.Lstat(mp); err == nil {
				return fmt.Errorf("metadata of node %s: %w", op.Node, movetx.ErrTargetExists)
			}
		}
		if err := os.MkdirAll(filepath.Dir(to), 0700); err != nil {
			return err
		}
		if err := copyLockfile(from, to); err != nil {
			return err
		}
		if !fi.IsDir() {
			f, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
			return os.Chtimes(to, fi.ModTime(), fi.ModTime())
		}
		if err := os.Mkdir(to, 0700); err != nil {
			return err
		}
		entries, err := os.ReadDir(from)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if e.Type()&os.ModeSymlink == 0 {
				continue
			}
			target, err := os.Readlink(filepath.Join(from, e.Name()))
			if err != nil {
				return err
			}
			if err := os.Symlink(target, filepath.Join(to, e.Name())); err != nil {
				return err
			}
		}
		return os.Chtimes(to, fi.ModTime(), fi.ModTime())

	case opCopyMetadata:
		attrs, err := backend.All(ctx, node.NewBaseNode(op.Space, op.Node, t.lookup))
		if err != nil {
			return err
		}
		copied := make(map[string][]byte, len(attrs))
		for k, v := range attrs {
			if !strings.HasPrefix(k, prefixes.GrantPrefix) {
				copied[k] = v
			}
		}
		for k, v := range op.Set {
			copied[k] = v
		}
		return backend.SetMultiple(ctx, node.NewBaseNode(op.To, op.Node, t.lookup), copied)

	case opCopyBlob:
		bs := t.blobstore.(node.SpaceBlobstore)
		err := bs.CopyToSpace(&node.Node{BaseNode: node.BaseNode{SpaceID: op.Space}, BlobID: op.Blob}, op.To)
		var exists errtypes.IsAlreadyExists
		if errors.As(err, &exists) {
			return fmt.Errorf("blob %s: %w", op.Blob, movetx.ErrTargetExists)
		}
		return err

	case opRename:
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
		_ = t.idCache.Delete(op.To)
		return nil

	case opSetAttrs:
		return backend.SetMultiple(ctx, node.NewBaseNode(op.Space, op.Node, t.lookup), op.Set)

	case opRemoveNode:
		n := node.NewBaseNode(op.Space, op.Node, t.lookup)
		p := n.InternalPath()
		if err := ignoreNotExist(backend.Purge(ctx, n)); err != nil {
			return err
		}
		for _, f := range []string{p, p + ".lock", backend.LockfilePath(n)} {
			if err := ignoreNotExist(os.RemoveAll(f)); err != nil {
				return err
			}
		}
		removeEmptyParents(p)
		return nil

	case opRemoveBlob:
		return ignoreNotExist(t.blobstore.Delete(&node.Node{BaseNode: node.BaseNode{SpaceID: op.Space}, BlobID: op.Blob}))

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

	case opUncache:
		_ = t.idCache.Delete(op.From)
		return nil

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
		return t.trashReplaced(ctx, op)

	case movetx.OpPublishUnshared:
		if t.publisher == nil {
			return errors.New("no event stream to publish the unshared nodes of a move")
		}
		return movetx.PublishUnshared(ctx, t.publisher, op)
	}
	return fmt.Errorf("unknown move operation %q", op.Kind)
}

// Undo reverts an operation before the commit, see movetx.Executor
func (t *Tree) Undo(ctx context.Context, op movetx.Op) error {
	backend := t.lookup.MetadataBackend()
	switch op.Kind {
	case opCopyNode:
		to := t.lookup.InternalPath(op.To, op.Node)
		if err := ignoreNotExist(os.RemoveAll(to)); err != nil {
			return err
		}
		if err := ignoreNotExist(os.Remove(to + ".lock")); err != nil {
			return err
		}
		removeDirs(op.Set)
		return nil
	case opCopyMetadata:
		n := node.NewBaseNode(op.To, op.Node, t.lookup)
		if err := ignoreNotExist(backend.Purge(ctx, n)); err != nil {
			return err
		}
		return ignoreNotExist(os.Remove(backend.LockfilePath(n)))
	case opCopyBlob:
		b := &node.Node{BaseNode: node.BaseNode{SpaceID: op.To}, BlobID: op.Blob}
		return ignoreNotExist(t.blobstore.Delete(b))
	case opSetAside:
		if _, err := os.Lstat(op.To); err == nil {
			if err := movetx.RenameNoReplace(op.To, op.From); err != nil {
				return err
			}
		}
		removeDirs(op.Set)
		return nil
	}
	return fmt.Errorf("cannot undo move operation %q", op.Kind)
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

func (t *Tree) recoverMoves() error {
	return t.moves.Recover(context.Background())
}

func movesDir(root string) string { return filepath.Join(root, "moves") }
