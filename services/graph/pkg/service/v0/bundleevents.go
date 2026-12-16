package svc

import (
	"context"
	"slices"
	"strconv"

	storageprovider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"google.golang.org/grpc/metadata"
)

// ConsumeBundleEvents keeps bundles in step with the trash: items in the trash are left out of a bundle,
// restored items are back in it and purged items are removed from it.
func (g Graph) ConsumeBundleEvents(ctx context.Context, consumer events.Consumer) error {
	ch, err := events.Consume(consumer, "graph-bundles", events.ItemTrashed{}, events.ItemRestored{}, events.ItemPurged{}, events.TrashbinPurged{})
	if err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case e, ok := <-ch:
			if !ok {
				return nil
			}
			switch ev := e.Event.(type) {
			case events.ItemTrashed:
				g.syncBundles(ctx, ev.NodeGrants, bundleItemsTrashed)
			case events.ItemRestored:
				g.syncBundles(ctx, ev.NodeGrants, bundleItemsRestored)
			case events.ItemPurged:
				g.syncBundles(ctx, ev.NodeGrants, bundleItemsPurged)
			case events.TrashbinPurged:
				g.syncBundles(ctx, ev.NodeGrants, bundleItemsPurged)
			}
		}
	}
}

type bundleItemsChange int

const (
	bundleItemsTrashed bundleItemsChange = iota
	bundleItemsRestored
	bundleItemsPurged
)

func (g Graph) syncBundles(ctx context.Context, grants []events.NodeGrant, change bundleItemsChange) {
	if len(grants) == 0 {
		return
	}
	items := map[string][]*storageprovider.ResourceId{}
	for _, grant := range grants {
		items[grant.Target] = append(items[grant.Target], grant.Item)
	}
	ctx, err := g.serviceUserContext(ctx)
	if err != nil {
		g.logger.Error().Err(err).Msg("could not authenticate the service user to update bundles")
		return
	}
	for bundle, ids := range items {
		if err := g.syncBundle(ctx, bundle, ids, change); err != nil {
			g.logger.Error().Err(err).Str("bundle", bundle).Msg("could not update the bundle")
		}
	}
}

func (g Graph) syncBundle(ctx context.Context, bundle string, ids []*storageprovider.ResourceId, change bundleItemsChange) error {
	bundleID, err := storagespace.ParseID(bundle)
	if err != nil {
		return err
	}
	ref := &storageprovider.Reference{ResourceId: &bundleID}
	content, changed, err := g.updateBundle(ctx, ref, func(c *bundleContent) (bool, error) {
		affected := func(id string) bool {
			rid, err := storagespace.ParseID(id)
			return err == nil && slices.ContainsFunc(ids, func(i *storageprovider.ResourceId) bool {
				return i.GetSpaceId() == rid.GetSpaceId() && i.GetOpaqueId() == rid.GetOpaqueId()
			})
		}
		items, trashed := len(c.Items), len(c.Trashed)
		switch change {
		case bundleItemsTrashed:
			for _, id := range c.Items {
				if affected(id) && !slices.Contains(c.Trashed, id) {
					c.Trashed = append(c.Trashed, id)
				}
			}
		case bundleItemsRestored:
			c.Trashed = slices.DeleteFunc(c.Trashed, affected)
		case bundleItemsPurged:
			c.Items = slices.DeleteFunc(c.Items, affected)
			c.Trashed = slices.DeleteFunc(c.Trashed, affected)
		}
		return len(c.Items) != items || len(c.Trashed) != trashed, nil
	})
	if err != nil || !changed {
		return err
	}
	return g.setBundleMetadata(ctx, ref, map[string]string{_bundleChildCountKey: strconv.Itoa(content.childCount())})
}

func (g Graph) serviceUserContext(ctx context.Context) (context.Context, error) {
	gatewayClient, err := g.gatewaySelector.Next()
	if err != nil {
		return nil, err
	}
	token, err := utils.GetServiceUserToken(ctx, gatewayClient, g.config.ServiceAccount.ServiceAccountID, g.config.ServiceAccount.ServiceAccountSecret)
	if err != nil {
		return nil, err
	}
	ctx = metadata.AppendToOutgoingContext(ctx, revactx.TokenHeader, token)
	ctx = revactx.ContextSetToken(ctx, token)
	return revactx.ContextSetHiddenAccess(ctx), nil
}
