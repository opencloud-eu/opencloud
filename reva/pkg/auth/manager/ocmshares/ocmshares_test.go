// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmshares_test

import (
	"context"
	"testing"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	invitepb "github.com/cs3org/go-cs3apis/cs3/ocm/invite/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	memr "github.com/go-micro/plugins/v4/registry/memory"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mreg "go-micro.dev/v4/registry"
	"google.golang.org/grpc"

	"github.com/opencloud-eu/opencloud/reva/pkg/auth/manager/ocmshares"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/share"
	"github.com/opencloud-eu/opencloud/reva/pkg/registry"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
)

func TestAuthenticateFollowsGatewayToNewAddress(t *testing.T) {
	const (
		gatewaySVC = "ocmshares-test-gateway"
		oldAddr    = "192.0.2.1:9142"
		newAddr    = "192.0.2.2:9142"
	)
	ctx := context.Background()

	reg := memr.NewRegistry()
	require.NoError(t, registry.Init(reg))
	node := func(addr string) *mreg.Service {
		return &mreg.Service{Name: gatewaySVC, Nodes: []*mreg.Node{{Id: addr, Address: addr}}}
	}
	require.NoError(t, reg.Register(node(oldAddr)))

	oldGateway := &cs3mocks.GatewayAPIClient{}
	oldGateway.On("GetOCMShareByToken", mock.Anything, mock.Anything).
		Return(&ocm.GetOCMShareByTokenResponse{Status: status.NewInternal(ctx, "gateway is gone")}, nil)
	newGateway := &cs3mocks.GatewayAPIClient{}
	newGateway.On("GetOCMShareByToken", mock.Anything, mock.Anything).
		Return(&ocm.GetOCMShareByTokenResponse{Status: status.NewNotFound(ctx, "no such share")}, nil)
	gateways := map[string]gateway.GatewayAPIClient{oldAddr: oldGateway, newAddr: newGateway}

	pool.RemoveSelector("GatewaySelector" + gatewaySVC)
	pool.GetSelector("GatewaySelector", gatewaySVC, func(cc grpc.ClientConnInterface) gateway.GatewayAPIClient {
		return gateways[cc.(*grpc.ClientConn).Target()]
	})

	mgr, err := ocmshares.New(map[string]any{"gatewaysvc": gatewaySVC}, nil)
	require.NoError(t, err)

	// the gateway restarts on another address after the manager was built
	require.NoError(t, reg.Deregister(node(oldAddr)))
	require.NoError(t, reg.Register(node(newAddr)))

	_, _, err = mgr.Authenticate(ctx, "share-id", "secret")
	require.ErrorAs(t, err, new(errtypes.NotFound))
	newGateway.AssertExpectations(t)
}

func TestAuthenticateWithoutContact(t *testing.T) {
	marie := &userpb.UserId{Idp: "peer.example", OpaqueId: "marie", Type: userpb.UserType_USER_TYPE_FEDERATED}
	gw := &cs3mocks.GatewayAPIClient{}
	gw.On("GetOCMShareByToken", mock.Anything, mock.Anything).Return(&ocm.GetOCMShareByTokenResponse{Status: status.NewOK(t.Context()), Share: &ocm.Share{
		Id: &ocm.ShareId{OpaqueId: "share-1"}, Token: "secret", Creator: &userpb.UserId{OpaqueId: "alice"},
		AccessMethods: []*ocm.AccessMethod{share.NewWebDavAccessMethod(&provider.ResourcePermissions{InitiateFileDownload: true})},
		Grantee:       &provider.Grantee{Id: &provider.Grantee_UserId{UserId: marie}},
	}}, nil)
	gw.On("GetAcceptedUser", mock.Anything, mock.Anything).Return(&invitepb.GetAcceptedUserResponse{Status: status.NewNotFound(t.Context(), "")}, nil)
	const svc = "dns:///ocmshares-without-contact-test"
	pool.RemoveSelector("GatewaySelector" + svc)
	pool.GetSelector("GatewaySelector", svc, func(grpc.ClientConnInterface) gateway.GatewayAPIClient { return gw })
	mgr, err := ocmshares.New(map[string]any{"gatewaysvc": svc}, nil)
	require.NoError(t, err)

	user, _, err := mgr.Authenticate(t.Context(), "share-1", "secret")

	require.NoError(t, err)
	require.Equal(t, marie.String(), user.GetId().String())
}
