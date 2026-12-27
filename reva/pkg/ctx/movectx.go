// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ctx

import "context"

type overwriteKey struct{}

// MoveOverwriteOpaqueKey is the key of the opaque entry of a MoveRequest that asks the storage
// to replace an existing destination, with the value "true"
const MoveOverwriteOpaqueKey = "overwrite"

// ContextSetMoveOverwrite returns a context that asks a move to replace an existing destination
func ContextSetMoveOverwrite(ctx context.Context) context.Context {
	return context.WithValue(ctx, overwriteKey{}, true)
}

// ContextGetMoveOverwrite returns whether a move may replace an existing destination
func ContextGetMoveOverwrite(ctx context.Context) bool {
	v, _ := ctx.Value(overwriteKey{}).(bool)
	return v
}
