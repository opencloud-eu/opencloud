// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

// Package metadata passes selected gRPC metadata of a request on to the calls
// that are made while the request is handled.
package metadata

import (
	"context"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

// NewUnary returns a server interceptor that adds the incoming metadata whose
// keys start with the given prefix to the outgoing metadata.
func NewUnary(prefix string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		return handler(propagate(ctx, prefix), req)
	}
}

// NewStream returns a server interceptor that adds the incoming metadata whose
// keys start with the given prefix to the outgoing metadata.
func NewStream(prefix string) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		return handler(srv, &wrappedServerStream{ServerStream: ss, ctx: propagate(ss.Context(), prefix)})
	}
}

func propagate(ctx context.Context, prefix string) context.Context {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return ctx
	}

	var pairs []string
	for key, values := range md {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		for _, value := range values {
			pairs = append(pairs, key, value)
		}
	}
	if len(pairs) == 0 {
		return ctx
	}
	return metadata.AppendToOutgoingContext(ctx, pairs...)
}

// wrappedServerStream is a server stream with a context of its own.
type wrappedServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

// Context returns the context of the server stream.
func (ss *wrappedServerStream) Context() context.Context {
	return ss.ctx
}
