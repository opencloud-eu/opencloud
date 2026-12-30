// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmshareprovider

import (
	"errors"
	"path/filepath"
	"testing"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/opencloud-eu/opencloud/reva/internal/http/services/ocmd"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/share"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/share/repository/json"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
)

func TestUpdateOCMShareWhenThePeerIsNotTold(t *testing.T) {
	gw := &cs3mocks.GatewayAPIClient{}
	gw.On("GetInfoByDomain", mock.Anything, mock.Anything).Return(nil, errors.New("down"))
	const gatewaySVC = "dns:///ocmshareprovider-update-test"
	selector := pool.GetSelector("GatewaySelector", gatewaySVC, func(grpc.ClientConnInterface) gateway.GatewayAPIClient { return gw })
	repo, err := json.New(map[string]any{"file": filepath.Join(t.TempDir(), "shares.json")})
	require.NoError(t, err)
	alice := &userpb.User{Id: &userpb.UserId{OpaqueId: "alice"}}
	ctx := ctxpkg.ContextSetUser(t.Context(), alice)
	stored, err := repo.StoreShare(ctx, &ocm.Share{
		Owner:         alice.Id,
		AccessMethods: []*ocm.AccessMethod{share.NewWebDavAccessMethod(&provider.ResourcePermissions{Stat: true, InitiateFileUpload: true})},
	})
	require.NoError(t, err)
	ref := &ocm.ShareReference{Spec: &ocm.ShareReference_Id{Id: stored.Id}}

	res, err := (&service{conf: &config{}, repo: repo, discovery: &ocmd.NotificationDiscovery{GatewaySelector: selector}}).UpdateOCMShare(ctx, &ocm.UpdateOCMShareRequest{Ref: ref, Field: []*ocm.UpdateOCMShareRequest_UpdateField{{
		Field: &ocm.UpdateOCMShareRequest_UpdateField_AccessMethods{AccessMethods: share.NewWebDavAccessMethod(&provider.ResourcePermissions{Stat: true})},
	}}})

	require.NoError(t, err)
	require.Equal(t, rpc.Code_CODE_OK, res.GetStatus().GetCode())
	got, err := repo.GetShare(ctx, alice, ref)
	require.NoError(t, err)
	require.False(t, got.GetAccessMethods()[0].GetWebdavOptions().GetPermissions().GetInitiateFileUpload())
}
