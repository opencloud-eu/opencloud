package ctx

import (
	"context"

	"google.golang.org/grpc/metadata"
)

type hiddenKey struct{}

// ContextSetHidden marks a container created with this context as hidden from listings.
func ContextSetHidden(ctx context.Context) context.Context {
	return context.WithValue(ctx, hiddenKey{}, true)
}

// ContextGetHidden reports whether ContextSetHidden was called on the context.
func ContextGetHidden(ctx context.Context) bool {
	h, _ := ctx.Value(hiddenKey{}).(bool)
	return h
}

// HiddenContentKey requests the "hiddencontent" opaque on stat, set when the resource is a direct child of a hidden container.
const HiddenContentKey = "oc.hiddencontent"

// HiddenAccessHeader is the grpc metadata key that grants access to the content of hidden containers.
// It is only read from grpc metadata, so only internal services can set it.
var HiddenAccessHeader = "hidden-access"

type hiddenAccessKey struct{}

// ContextSetHiddenAccess allows the request to reach the content of hidden containers
// and forwards that permission to outgoing grpc calls.
func ContextSetHiddenAccess(ctx context.Context) context.Context {
	ctx = context.WithValue(ctx, hiddenAccessKey{}, true)
	return metadata.AppendToOutgoingContext(ctx, HiddenAccessHeader, "1")
}

// ContextGetHiddenAccess reports whether the request may reach the content of hidden containers.
func ContextGetHiddenAccess(ctx context.Context) bool {
	a, _ := ctx.Value(hiddenAccessKey{}).(bool)
	return a
}

// ContextAllowHidden lets storage internal operations, which were authorized before, reach the content of hidden containers.
func ContextAllowHidden(ctx context.Context) context.Context {
	return context.WithValue(ctx, hiddenAccessKey{}, true)
}
