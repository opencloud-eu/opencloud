package ctx

import "context"

type nodeGrantKey struct{}

// ContextSetNodeGrant marks a grant request as a node grant. The target is the formatted resource id of the node whose permissions the granted resource inherits.
func ContextSetNodeGrant(ctx context.Context, target string) context.Context {
	return context.WithValue(ctx, nodeGrantKey{}, target)
}

// ContextGetNodeGrant returns the node grant target set by ContextSetNodeGrant, or an empty string.
func ContextGetNodeGrant(ctx context.Context) string {
	t, _ := ctx.Value(nodeGrantKey{}).(string)
	return t
}
