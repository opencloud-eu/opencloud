package node

import (
	"context"
	"strings"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/utils/ace"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
)

type resolvingNodeGrantsKey struct{}

// CapNodeGrantPermissions limits the permissions a node grant can carry to reading.
func CapNodeGrantPermissions(p *provider.ResourcePermissions) *provider.ResourcePermissions {
	return &provider.ResourcePermissions{
		Stat:                 p.GetStat(),
		InitiateFileDownload: p.GetInitiateFileDownload(),
		ListContainer:        p.GetListContainer(),
	}
}

// nodeGrantPermissions returns the permissions n gets from node grants whose target the current user may stat.
// Node grants on the target itself are not followed.
func (p *Permissions) nodeGrantPermissions(ctx context.Context, n *Node) *provider.ResourcePermissions {
	ap := &provider.ResourcePermissions{}
	if ctx.Value(resolvingNodeGrantsKey{}) != nil {
		return ap
	}
	grantees, err := n.ListGrantees(ctx)
	if err != nil {
		return ap
	}
	rctx := context.WithValue(ctx, resolvingNodeGrantsKey{}, true)
	for _, g := range grantees {
		if !strings.HasPrefix(g, prefixes.GrantNodeAcePrefix) {
			continue
		}
		v, err := n.Xattr(ctx, g)
		if err != nil {
			continue
		}
		e, err := ace.Unmarshal(strings.TrimPrefix(g, prefixes.GrantPrefix), v)
		if err != nil {
			continue
		}
		id, err := storagespace.ParseID(e.NodeTarget())
		if err != nil {
			continue
		}
		target, err := p.lu.NodeFromID(rctx, &id)
		if err != nil || !target.Exists {
			continue
		}
		tp, err := p.assemblePermissions(rctx, target, true)
		if err != nil || !tp.GetStat() {
			continue
		}
		appctx.GetLogger(ctx).Debug().Str("nodeid", n.ID).Str("target", e.NodeTarget()).Msg("permissions from node grant")
		AddPermissions(ap, CapNodeGrantPermissions(e.Permissions()))
	}
	return ap
}

// IsHidden reports whether the node was created as hidden and is left out of listings.
func (n *Node) IsHidden(ctx context.Context) bool {
	v, err := n.XattrString(ctx, prefixes.HiddenAttr)
	return err == nil && v == "1"
}

// CheckHiddenAccess hides hidden containers from requests that were not granted hidden access.
// Their direct children can only be looked up by id.
func CheckHiddenAccess(ctx context.Context, n *Node, byID bool) error {
	if ctxpkg.ContextGetHiddenAccess(ctx) {
		return nil
	}
	if n.Exists && n.IsHidden(ctx) {
		return errtypes.NotFound(n.ID)
	}
	if !byID && n.InHiddenContainer(ctx) {
		return errtypes.NotFound(n.ID)
	}
	return nil
}

// CheckHiddenContent keeps requests without hidden access from the content and location of
// the direct children of hidden containers.
func CheckHiddenContent(ctx context.Context, n *Node) error {
	if !ctxpkg.ContextGetHiddenAccess(ctx) && n.InHiddenContainer(ctx) {
		return errtypes.PermissionDenied(n.ID)
	}
	return nil
}

// InHiddenContainer reports whether the node is a direct child of a hidden container.
func (n *Node) InHiddenContainer(ctx context.Context) bool {
	if n.ParentID == "" || n.ParentID == n.ID {
		return false
	}
	p, err := n.Parent(ctx)
	return err == nil && p.Exists && p.IsHidden(ctx)
}
