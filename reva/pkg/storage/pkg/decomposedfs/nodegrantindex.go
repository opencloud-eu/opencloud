package decomposedfs

import (
	"context"
	"errors"
	"os"
	"path"
	"slices"
	"strings"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
)

// The node grant index of a space maps "<node id>/<target>" to "" while the node is in the space and to
// "<trash key>:<path below the trashed node>" while it is in the trash.

func nodeGrantIndexKey(nodeID, target string) string {
	return nodeID + "/" + target
}

func trashLocation(key, relativePath string) string {
	return key + ":" + cleanRelativePath(relativePath)
}

func cleanRelativePath(p string) string {
	return strings.Trim(path.Clean("/"+p), "/")
}

// inTrashLocation tells whether the trash location of an index entry is the trashed item key/relativePath or below it.
func inTrashLocation(location, key, relativePath string) bool {
	k, p, ok := strings.Cut(location, ":")
	if !ok || k != key {
		return false
	}
	rel := cleanRelativePath(relativePath)
	return rel == "" || p == rel || strings.HasPrefix(p, rel+"/")
}

func (fs *Decomposedfs) indexNodeGrant(ctx context.Context, n *node.Node, target string, add bool) {
	var err error
	if add {
		err = fs.nodeGrantIndex.Add(n.SpaceID, nodeGrantIndexKey(n.ID, target), "")
	} else {
		err = fs.nodeGrantIndex.Remove(n.SpaceID, nodeGrantIndexKey(n.ID, target))
	}
	if err != nil {
		appctx.GetLogger(ctx).Error().Err(err).Str("nodeid", n.ID).Str("target", target).Msg("could not update the node grant index")
	}
}

func (fs *Decomposedfs) loadNodeGrantIndex(ctx context.Context, spaceID string) map[string]string {
	entries, err := fs.nodeGrantIndex.Load(spaceID)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			appctx.GetLogger(ctx).Error().Err(err).Str("spaceid", spaceID).Msg("could not read the node grant index")
		}
		return nil
	}
	return entries
}

// nodeGrantsToTrash returns the index entries of the nodes with node grants that trashing n moves to the trash,
// with their trash location: n itself and the nodes below it.
func (fs *Decomposedfs) nodeGrantsToTrash(ctx context.Context, n *node.Node) map[string]string {
	entries := fs.loadNodeGrantIndex(ctx, n.SpaceID)
	type position struct {
		rel   string
		below bool
	}
	positions := map[string]position{}
	trashed := map[string]string{}
	for key, location := range entries {
		if location != "" {
			continue
		}
		nodeID, _, _ := strings.Cut(key, "/")
		pos, ok := positions[nodeID]
		if !ok {
			pos.rel, pos.below = fs.pathBelow(ctx, n, nodeID)
			positions[nodeID] = pos
		}
		if pos.below {
			trashed[key] = trashLocation(n.ID, pos.rel)
		}
	}
	return trashed
}

// pathBelow returns the path of the node with the id nodeID relative to n, if it is n or below it.
func (fs *Decomposedfs) pathBelow(ctx context.Context, n *node.Node, nodeID string) (string, bool) {
	if nodeID == n.ID {
		return "", true
	}
	if !n.IsDir(ctx) {
		return "", false
	}
	cur, err := fs.lu.NodeFromID(ctx, &provider.ResourceId{SpaceId: n.SpaceID, OpaqueId: nodeID})
	if err != nil || !cur.Exists {
		return "", false
	}
	names := []string{}
	for cur.ParentID != "" && cur.ID != cur.SpaceID {
		names = append(names, cur.Name)
		if cur.ParentID == n.ID {
			slices.Reverse(names)
			return strings.Join(names, "/"), true
		}
		cur, err = cur.Parent(ctx)
		if err != nil {
			return "", false
		}
	}
	return "", false
}

// trashNodeGrants marks the given index entries as trashed and reports their targets.
func (fs *Decomposedfs) trashNodeGrants(ctx context.Context, spaceID string, trashed map[string]string) {
	if len(trashed) == 0 {
		return
	}
	if err := fs.nodeGrantIndex.AddAll(spaceID, trashed); err != nil {
		appctx.GetLogger(ctx).Error().Err(err).Str("spaceid", spaceID).Msg("could not update the node grant index")
	}
	fs.reportNodeGrants(ctx, spaceID, keysOf(trashed))
}

// untrashNodeGrants marks the index entries of a restored trash item as being in the space again, or removes them
// for a purged one. Without a key it applies to everything in the trash of the space.
func (fs *Decomposedfs) untrashNodeGrants(ctx context.Context, spaceID, key, relativePath string, purge bool) {
	var changed []string
	err := fs.nodeGrantIndex.Update(spaceID, func(entries map[string]string) bool {
		for k, location := range entries {
			if location == "" || (key != "" && !inTrashLocation(location, key, relativePath)) {
				continue
			}
			changed = append(changed, k)
			if purge {
				delete(entries, k)
			} else {
				entries[k] = ""
			}
		}
		return len(changed) > 0
	})
	if err != nil {
		appctx.GetLogger(ctx).Error().Err(err).Str("spaceid", spaceID).Msg("could not update the node grant index")
		return
	}
	fs.reportNodeGrants(ctx, spaceID, changed)
}

func (fs *Decomposedfs) reportNodeGrants(ctx context.Context, spaceID string, keys []string) {
	slices.Sort(keys)
	grants := make([]storagespace.NodeGrant, 0, len(keys))
	for _, k := range keys {
		nodeID, target, ok := strings.Cut(k, "/")
		if !ok {
			continue
		}
		grants = append(grants, storagespace.NodeGrant{Item: &provider.ResourceId{SpaceId: spaceID, OpaqueId: nodeID}, Target: target})
	}
	if len(grants) > 0 {
		storagespace.ContextSetNodeGrants(ctx, grants)
	}
}

func keysOf(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
