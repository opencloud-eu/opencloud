package decomposedfs

import (
	"context"
	"path/filepath"
	"strings"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/utils/ace"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

const listNodeGrants = "*"

func (fs *Decomposedfs) addNodeGrant(ctx context.Context, ref *provider.Reference, target string, g *provider.Grant) error {
	grantNode, err := fs.lu.NodeFromResource(ctx, ref)
	if err != nil {
		return err
	}
	if !grantNode.Exists {
		return errtypes.NotFound(filepath.Join(grantNode.ParentID, grantNode.Name))
	}
	if err := fs.requirePermission(ctx, ref, grantNode, func(rp *provider.ResourcePermissions) bool { return rp.AddGrant }); err != nil {
		return err
	}

	targetID, err := storagespace.ParseID(target)
	if err != nil {
		return errtypes.BadRequest("invalid node grant target: " + err.Error())
	}
	targetNode, err := fs.lu.NodeFromID(ctx, &targetID)
	if err != nil || !targetNode.Exists {
		return errtypes.BadRequest("node grant target not found in this storage: " + target)
	}
	if tp, err := fs.p.AssemblePermissions(ctx, targetNode); err != nil || !tp.Stat {
		return errtypes.BadRequest("node grant target not found in this storage: " + target)
	}
	target = storagespace.FormatResourceID(&targetID)

	unlock, err := fs.lu.MetadataBackend().Lock(grantNode)
	if err != nil {
		return err
	}
	defer func() { _ = unlock() }()

	if _, err := grantNode.Xattr(ctx, prefixes.GrantNodeAcePrefix+target); err == nil {
		return errtypes.AlreadyExists(target)
	}

	e := ace.NodeAce(target, node.CapNodeGrantPermissions(g.GetPermissions()), ctxpkg.ContextMustGetUser(ctx).GetId())
	principal, value := e.Marshal()
	if err := grantNode.SetXattrsWithContext(ctx, node.Attributes{prefixes.GrantPrefix + principal: value}); err != nil {
		return err
	}
	fs.indexNodeGrant(ctx, grantNode, target, true)
	return nil
}

func (fs *Decomposedfs) removeNodeGrant(ctx context.Context, ref *provider.Reference, target string) error {
	grantNode, err := fs.lu.NodeFromResource(ctx, ref)
	if err != nil {
		return err
	}
	if !grantNode.Exists {
		return errtypes.NotFound(filepath.Join(grantNode.ParentID, grantNode.Name))
	}
	if targetID, err := storagespace.ParseID(target); err == nil {
		target = storagespace.FormatResourceID(&targetID)
	}

	unlock, err := fs.lu.MetadataBackend().Lock(grantNode)
	if err != nil {
		return err
	}
	defer func() { _ = unlock() }()

	attr := prefixes.GrantNodeAcePrefix + target
	v, err := grantNode.Xattr(ctx, attr)
	if err != nil {
		return errtypes.NotFound("node grant not found")
	}
	e, err := ace.Unmarshal(strings.TrimPrefix(attr, prefixes.GrantPrefix), v)
	if err != nil {
		return err
	}
	if !utils.UserIDEqual(e.Creator(), ctxpkg.ContextMustGetUser(ctx).GetId()) {
		if err := fs.requirePermission(ctx, ref, grantNode, func(rp *provider.ResourcePermissions) bool { return rp.RemoveGrant }); err != nil {
			return err
		}
	}
	if err := grantNode.RemoveXattr(ctx, attr); err != nil {
		return err
	}
	fs.indexNodeGrant(ctx, grantNode, target, false)
	return nil
}

func (fs *Decomposedfs) listNodeGrants(ctx context.Context, n *node.Node) ([]*provider.Grant, error) {
	attrs, err := n.Xattrs(ctx)
	if err != nil {
		return nil, err
	}
	grants := []*provider.Grant{}
	for k, v := range attrs {
		if !strings.HasPrefix(k, prefixes.GrantNodeAcePrefix) {
			continue
		}
		e, err := ace.Unmarshal(strings.TrimPrefix(k, prefixes.GrantPrefix), v)
		if err != nil {
			continue
		}
		grants = append(grants, e.Grant())
	}
	return grants, nil
}

func (fs *Decomposedfs) requirePermission(ctx context.Context, ref *provider.Reference, n *node.Node, check func(*provider.ResourcePermissions) bool) error {
	rp, err := fs.p.AssemblePermissions(ctx, n)
	switch {
	case err != nil:
		return err
	case !check(rp):
		f, _ := storagespace.FormatReference(ref)
		if rp.Stat {
			return errtypes.PermissionDenied(f)
		}
		return errtypes.NotFound(f)
	}
	return nil
}

func checkHiddenContent(ctx context.Context, n *node.Node) error {
	return node.CheckHiddenContent(ctx, n)
}
