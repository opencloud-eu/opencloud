// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package metadata

import (
	"context"
	"reflect"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

const prefix = "autoprop-"

// outgoing returns the metadata a handler would send along with its own calls.
func outgoing(ctx context.Context) metadata.MD {
	md, _ := metadata.FromOutgoingContext(ctx)
	return md
}

func incomingCtx(pairs ...string) context.Context {
	return metadata.NewIncomingContext(context.Background(), metadata.Pairs(pairs...))
}

func TestUnaryForwardsOnlyPrefixedKeys(t *testing.T) {
	ctx := incomingCtx(
		"autoprop-one", "a",
		"autoprop-one", "b",
		"autoprop-two", "c",
		"x-access-token", "secret",
		"other", "d",
	)

	var got metadata.MD
	_, err := NewUnary(prefix)(ctx, nil, &grpc.UnaryServerInfo{}, func(ctx context.Context, _ any) (any, error) {
		got = outgoing(ctx)
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	want := metadata.MD{"autoprop-one": {"a", "b"}, "autoprop-two": {"c"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expected outgoing metadata %v, got %v", want, got)
	}
}

func TestUnaryKeepsExistingOutgoingMetadata(t *testing.T) {
	ctx := metadata.AppendToOutgoingContext(incomingCtx("autoprop-one", "a"), "already", "there")

	var got metadata.MD
	_, _ = NewUnary(prefix)(ctx, nil, &grpc.UnaryServerInfo{}, func(ctx context.Context, _ any) (any, error) {
		got = outgoing(ctx)
		return nil, nil
	})

	want := metadata.MD{"already": {"there"}, "autoprop-one": {"a"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expected outgoing metadata %v, got %v", want, got)
	}
}

func TestUnaryWithoutIncomingMetadata(t *testing.T) {
	called := false
	res, err := NewUnary(prefix)(context.Background(), "req", &grpc.UnaryServerInfo{}, func(ctx context.Context, req any) (any, error) {
		called = true
		if len(outgoing(ctx)) != 0 {
			t.Fatalf("expected no outgoing metadata, got %v", outgoing(ctx))
		}
		return req, nil
	})
	if err != nil || !called || res != "req" {
		t.Fatalf("handler must be called and its result returned, got %v, %v, called=%v", res, err, called)
	}
}

type fakeStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s fakeStream) Context() context.Context { return s.ctx }

func TestStreamForwardsOnlyPrefixedKeys(t *testing.T) {
	ss := fakeStream{ctx: incomingCtx("autoprop-one", "a", "x-access-token", "secret")}

	var got metadata.MD
	err := NewStream(prefix)(nil, ss, &grpc.StreamServerInfo{}, func(_ any, stream grpc.ServerStream) error {
		got = outgoing(stream.Context())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	want := metadata.MD{"autoprop-one": {"a"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expected outgoing metadata %v, got %v", want, got)
	}
}
