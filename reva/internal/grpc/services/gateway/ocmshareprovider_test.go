// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"testing"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	registry "github.com/cs3org/go-cs3apis/cs3/storage/registry/v1beta1"
	typesv1beta1 "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/share"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
)

// grantlessStorage has dropped the grant of an expired share.
type grantlessStorage struct {
	provider.ProviderAPIClient
	added *provider.Grant
}

func (*grantlessStorage) UpdateGrant(ctx context.Context, _ *provider.UpdateGrantRequest, _ ...grpc.CallOption) (*provider.UpdateGrantResponse, error) {
	return &provider.UpdateGrantResponse{Status: status.NewNotFound(ctx, "")}, nil
}

func (*grantlessStorage) RemoveGrant(ctx context.Context, _ *provider.RemoveGrantRequest, _ ...grpc.CallOption) (*provider.RemoveGrantResponse, error) {
	return &provider.RemoveGrantResponse{Status: status.NewNotFound(ctx, "")}, nil
}

func (s *grantlessStorage) AddGrant(ctx context.Context, req *provider.AddGrantRequest, _ ...grpc.CallOption) (*provider.AddGrantResponse, error) {
	s.added = req.GetGrant()
	return &provider.AddGrantResponse{Status: status.NewOK(ctx)}, nil
}

func TestChangeAndRemoveExpiredOCMShare(t *testing.T) {
	ctx := ctxpkg.ContextSetUser(t.Context(), &userpb.User{Id: &userpb.UserId{OpaqueId: "einstein"}})
	passed := &typesv1beta1.Timestamp{Seconds: 1}
	reg := &cs3mocks.StorageRegistryAPIClient{}
	reg.EXPECT().ListStorageProviders(mock.Anything, mock.Anything, mock.Anything).Return(&registry.ListStorageProvidersResponse{
		Status: status.NewOK(ctx), Providers: []*registry.ProviderInfo{providerInfoWithAddress()},
	}, nil)
	storage, shares := &grantlessStorage{}, cs3mocks.NewGatewayAPIClient(t)
	shares.EXPECT().GetOCMShare(mock.Anything, mock.Anything).Return(&ocm.GetOCMShareResponse{Status: status.NewOK(ctx), Share: &ocm.Share{
		ResourceId: &provider.ResourceId{SpaceId: "space", OpaqueId: "file"}, Expiration: passed,
		AccessMethods: []*ocm.AccessMethod{share.NewWebDavAccessMethod(&provider.ResourcePermissions{Stat: true})},
	}}, nil)
	shares.EXPECT().UpdateOCMShare(mock.Anything, mock.Anything).Return(&ocm.UpdateOCMShareResponse{Status: status.NewOK(ctx)}, nil)
	shares.EXPECT().RemoveOCMShare(mock.Anything, mock.Anything).Return(&ocm.RemoveOCMShareResponse{Status: status.NewOK(ctx)}, nil)

	s := newTestSvc(reg, &cs3mocks.SpacesAPIClient{}, &cs3mocks.CollaborationAPIClient{})
	s.c.OCMShareProviderEndpoint = providerAddr
	t.Cleanup(func() {
		pool.RemoveSelector("SharingOCMSelector" + providerAddr)
		pool.RemoveSelector("StorageProviderSelector" + providerAddr)
	})
	pool.GetSelector("SharingOCMSelector", providerAddr, func(grpc.ClientConnInterface) ocm.OcmAPIClient { return shares })
	pool.GetSelector("StorageProviderSelector", providerAddr, func(grpc.ClientConnInterface) provider.ProviderAPIClient { return storage })

	updated, err := s.UpdateOCMShare(ctx, &ocm.UpdateOCMShareRequest{})
	require.NoError(t, err)
	require.Equal(t, rpc.Code_CODE_OK, updated.GetStatus().GetCode())
	require.True(t, storage.added.GetPermissions().GetStat())
	require.Equal(t, passed, storage.added.GetExpiration(), "a new role alone must not open the share again")

	removed, err := s.RemoveOCMShare(ctx, &ocm.RemoveOCMShareRequest{})
	require.NoError(t, err)
	require.Equal(t, rpc.Code_CODE_OK, removed.GetStatus().GetCode())
}
