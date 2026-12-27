// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package propagator

import (
	"context"

	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
)

// ListFunc lists the children of a folder
type ListFunc func(ctx context.Context, n *node.Node) ([]*node.Node, error)

type recalculationKey struct{}

// WithRecalculation returns a context with which Propagate calculates the tree sizes from the
// children list returns, instead of adding the difference to them. The result is the same however
// often it runs, for a change whose propagation may have run before, completely or in part.
func WithRecalculation(ctx context.Context, list ListFunc) context.Context {
	return context.WithValue(ctx, recalculationKey{}, list)
}

func recalculation(ctx context.Context) ListFunc {
	list, _ := ctx.Value(recalculationKey{}).(ListFunc)
	return list
}

func recalculateTreeSize(ctx context.Context, list ListFunc, n *node.Node) (uint64, error) {
	children, err := list(ctx, n)
	if err != nil {
		return 0, err
	}
	var size uint64
	for _, c := range children {
		if !c.IsDir(ctx) {
			size += uint64(c.Blobsize)
			continue
		}
		treeSize, err := c.GetTreeSize(ctx)
		if metadata.IsAttrUnset(err) {
			treeSize, err = recalculateTreeSize(ctx, list, c)
		}
		if err != nil {
			return 0, err
		}
		size += treeSize
	}
	return size, nil
}
