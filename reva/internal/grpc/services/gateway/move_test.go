// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpcv1beta1 "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	registryv1beta1 "github.com/cs3org/go-cs3apis/cs3/storage/registry/v1beta1"
	typesv1beta1 "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc"

	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	sdk "github.com/opencloud-eu/opencloud/reva/pkg/sdk/common"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
)

// moveProvider is a storage provider that only answers Move, and records the requests
type moveProvider struct {
	provider.ProviderAPIClient
	moves []*provider.MoveRequest
}

func (p *moveProvider) Move(_ context.Context, req *provider.MoveRequest, _ ...grpc.CallOption) (*provider.MoveResponse, error) {
	p.moves = append(p.moves, req)
	return &provider.MoveResponse{Status: status.NewOK(context.Background())}, nil
}

func registerMoveProvider(addr string, p *moveProvider) {
	pool.RemoveSelector("StorageProviderSelector" + addr)
	pool.GetSelector[provider.ProviderAPIClient](
		"StorageProviderSelector",
		addr,
		func(_ grpc.ClientConnInterface) provider.ProviderAPIClient { return p },
	)
}

func providerInfoFor(addr, spaceID string) *registryv1beta1.ProviderInfo {
	spacesJSON, _ := json.Marshal([]*provider.StorageSpace{{
		Root: &provider.ResourceId{StorageId: "storageid", SpaceId: spaceID, OpaqueId: spaceID},
	}})
	return &registryv1beta1.ProviderInfo{
		Address: addr,
		Opaque: &typesv1beta1.Opaque{Map: map[string]*typesv1beta1.OpaqueEntry{
			"spaces": {Decoder: "json", Value: spacesJSON},
		}},
	}
}

var _ = Describe("Move", func() {
	var (
		ctx          context.Context
		registryMock *cs3mocks.StorageRegistryAPIClient
		s            *svc
		users        *moveProvider
		other        *moveProvider
		// the address of the provider of each space
		addresses map[string]string
	)

	const (
		usersAddr = "storage-users:9157"
		otherAddr = "storage-other:9157"
	)

	ref := func(spaceID, p string) *provider.Reference {
		return &provider.Reference{ResourceId: &provider.ResourceId{StorageId: "storageid", SpaceId: spaceID, OpaqueId: spaceID}, Path: p}
	}

	BeforeEach(func() {
		registryMock = cs3mocks.NewStorageRegistryAPIClient(GinkgoT())
		s = newTestSvc(registryMock, cs3mocks.NewSpacesAPIClient(GinkgoT()), cs3mocks.NewCollaborationAPIClient(GinkgoT()))
		ctx = ctxpkg.ContextSetUser(context.Background(), &userpb.User{Id: &userpb.UserId{OpaqueId: "alice", Idp: "idp"}})
		users, other = &moveProvider{}, &moveProvider{}
		registerMoveProvider(usersAddr, users)
		registerMoveProvider(otherAddr, other)
		addresses = map[string]string{"personal": usersAddr, "project": usersAddr, "elsewhere": otherAddr}

		registryMock.EXPECT().
			ListStorageProviders(mock.Anything, mock.Anything, mock.Anything).
			RunAndReturn(func(_ context.Context, req *registryv1beta1.ListStorageProvidersRequest, _ ...grpc.CallOption) (*registryv1beta1.ListStorageProvidersResponse, error) {
				spaceID := sdk.DecodeOpaqueMap(req.GetOpaque())["space_id"]
				return &registryv1beta1.ListStorageProvidersResponse{
					Status:    status.NewOK(ctx),
					Providers: []*registryv1beta1.ProviderInfo{providerInfoFor(addresses[spaceID], spaceID)},
				}, nil
			}).Maybe()
	})

	It("passes a move between two spaces of the same provider on to that provider", func() {
		res, err := s.Move(ctx, &provider.MoveRequest{Source: ref("personal", "./a.txt"), Destination: ref("project", "./b.txt")})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK))
		Expect(users.moves).To(HaveLen(1))
		Expect(users.moves[0].GetSource().GetResourceId().GetSpaceId()).To(Equal("personal"))
		Expect(users.moves[0].GetDestination().GetResourceId().GetSpaceId()).To(Equal("project"))
		Expect(other.moves).To(BeEmpty())
	})

	It("refuses a move between spaces of different providers without calling either", func() {
		res, err := s.Move(ctx, &provider.MoveRequest{Source: ref("personal", "./a.txt"), Destination: ref("elsewhere", "./b.txt")})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_UNIMPLEMENTED))
		Expect(users.moves).To(BeEmpty())
		Expect(other.moves).To(BeEmpty())
	})
})
