// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package movetx

import (
	"context"
	"encoding/json"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"

	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

// OpPublishUnshared is the kind of the operation NewPublishUnshared returns
const OpPublishUnshared = "publish-unshared"

const (
	unsharedNodes     = "nodes"
	unsharedExecutant = "executant"
)

// NewPublishUnshared returns the operation after the commit that publishes that the nodes lost
// their shares with a move out of the space, see PublishUnshared. As a part of the journal, it
// runs even if the process stops right after the commit, or the event stream is unavailable.
func NewPublishUnshared(ctx context.Context, storageID, spaceID string, nodeIDs []string) (Op, error) {
	nodes, err := json.Marshal(nodeIDs)
	if err != nil {
		return Op{}, err
	}
	op := Op{Kind: OpPublishUnshared, From: storageID, Space: spaceID, Set: map[string][]byte{unsharedNodes: nodes}}
	if u, ok := ctxpkg.ContextGetUser(ctx); ok {
		if op.Set[unsharedExecutant], err = json.Marshal(u.GetId()); err != nil {
			return Op{}, err
		}
	}
	return op, nil
}

// PublishUnshared runs the operation of NewPublishUnshared. The events may be published more than
// once.
func PublishUnshared(ctx context.Context, p events.Publisher, op Op) error {
	var nodeIDs []string
	if err := json.Unmarshal(op.Set[unsharedNodes], &nodeIDs); err != nil {
		return err
	}
	var executant *userpb.UserId
	if b, ok := op.Set[unsharedExecutant]; ok {
		if err := json.Unmarshal(b, &executant); err != nil {
			return err
		}
	}
	ids := make([]*provider.ResourceId, 0, len(nodeIDs))
	for _, id := range nodeIDs {
		ids = append(ids, &provider.ResourceId{StorageId: op.From, SpaceId: op.Space, OpaqueId: id})
	}
	for _, ev := range events.NewResourcesUnshared(executant, ids, utils.TimeToTS(CommittedAt(ctx))) {
		if err := events.Publish(ctx, p, ev); err != nil {
			return err
		}
	}
	return nil
}
