package svc_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	storageprovider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/go-chi/chi/v5"
	libregraph "github.com/opencloud-eu/libre-graph-api-go"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/graph/mocks"
	svc "github.com/opencloud-eu/opencloud/services/graph/pkg/service/v0"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/status"
	"github.com/opencloud-eu/reva/v3/pkg/storagespace"
	"github.com/opencloud-eu/reva/v3/pkg/utils"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
)

type ocmMountGateway struct {
	gateway.GatewayAPIClient
	shares  []*ocm.ReceivedShare
	updates []string
}

func (g *ocmMountGateway) ListReceivedOCMShares(ctx context.Context, _ *ocm.ListReceivedOCMSharesRequest, _ ...grpc.CallOption) (*ocm.ListReceivedOCMSharesResponse, error) {
	return &ocm.ListReceivedOCMSharesResponse{Status: status.NewOK(ctx), Shares: g.shares}, nil
}

func (g *ocmMountGateway) UpdateReceivedOCMShare(ctx context.Context, req *ocm.UpdateReceivedOCMShareRequest, _ ...grpc.CallOption) (*ocm.UpdateReceivedOCMShareResponse, error) {
	id := req.GetShare().GetId().GetOpaqueId()
	g.updates = append(g.updates, id)
	for _, received := range g.shares {
		if received.GetId().GetOpaqueId() == id {
			received.State = req.GetShare().GetState()
		}
	}
	return &ocm.UpdateReceivedOCMShareResponse{Status: status.NewOK(ctx)}, nil
}

type mountedOCMDriveItem struct {
	svc.BaseGraphProvider
}

func (mountedOCMDriveItem) CS3ReceivedOCMSharesToDriveItems(_ context.Context, received []*ocm.ReceivedShare) ([]libregraph.DriveItem, error) {
	items := make([]libregraph.DriveItem, 0, len(received))
	for _, share := range received {
		item := libregraph.NewDriveItem()
		item.SetId(share.GetId().GetOpaqueId())
		items = append(items, *item)
	}
	return items, nil
}

func TestCreateDriveItemMountsOnlySelectedOCMGrant(t *testing.T) {
	const remoteID = "same-remote-id"
	local := func(space, opaque string) *storageprovider.ResourceId {
		return &storageprovider.ResourceId{StorageId: utils.OCMStorageProviderID, SpaceId: space, OpaqueId: opaque}
	}
	pathID := func(path string) string { return base64.StdEncoding.EncodeToString([]byte(path)) }

	for _, tc := range []struct {
		name      string
		resource  *storageprovider.ResourceId
		file      bool
		duplicate bool
		initial   ocm.ShareState
		wantCode  int
		wantID    string
	}{
		{name: "folder from Stat", resource: local("selected", pathID("/")), wantCode: http.StatusCreated, wantID: "selected"},
		{name: "file from Stat", resource: local("selected", pathID("/report.txt")), file: true, wantCode: http.StatusCreated, wantID: "selected"},
		{name: "historical OCS item source root", resource: local("selected", pathID("/")), file: true, wantCode: http.StatusCreated, wantID: "selected"},
		{name: "historical local mountpoint root", resource: local("selected", "selected"), wantCode: http.StatusCreated, wantID: "selected"},
		{name: "unrelated folder child", resource: local("selected", pathID("/child")), wantCode: http.StatusNotFound},
		{name: "missing target", resource: local("missing", pathID("/")), wantCode: http.StatusNotFound},
		{name: "historical issuerless remote id", resource: local(utils.OCMStorageSpaceID, remoteID), wantCode: http.StatusNotFound},
		{name: "already accepted gets no update", resource: local("selected", pathID("/")), initial: ocm.ShareState_SHARE_STATE_ACCEPTED, wantCode: http.StatusConflict},
		{name: "rejected can be accepted", resource: local("selected", pathID("/")), initial: ocm.ShareState_SHARE_STATE_REJECTED, wantCode: http.StatusCreated, wantID: "selected"},
		{name: "ambiguous local id", resource: local("selected", pathID("/")), duplicate: true, wantCode: http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pending := ocm.ShareState_SHARE_STATE_PENDING
			a := &ocm.ReceivedShare{
				Id: &ocm.ShareId{OpaqueId: "selected"}, RemoteShareId: remoteID,
				Creator: &userpb.UserId{Idp: "first.example"}, State: pending,
				ResourceType: storageprovider.ResourceType_RESOURCE_TYPE_CONTAINER,
			}
			b := &ocm.ReceivedShare{
				Id: &ocm.ShareId{OpaqueId: "other"}, RemoteShareId: "other-remote-id",
				Creator: &userpb.UserId{Idp: "first.example"}, State: pending,
				ResourceType: storageprovider.ResourceType_RESOURCE_TYPE_CONTAINER,
			}
			c := &ocm.ReceivedShare{
				Id: &ocm.ShareId{OpaqueId: "other-file"}, RemoteShareId: "other-file-remote-id",
				Creator: &userpb.UserId{Idp: "first.example"}, State: pending,
				ResourceType: storageprovider.ResourceType_RESOURCE_TYPE_FILE,
			}
			issuerless := tc.resource.GetSpaceId() == utils.OCMStorageSpaceID
			if issuerless || tc.duplicate {
				b.Creator.Idp = "second.example"
				b.RemoteShareId = remoteID
			}
			if tc.file {
				a.Name = "report.txt"
				a.ResourceType = storageprovider.ResourceType_RESOURCE_TYPE_FILE
			}
			initial := pending
			if tc.initial != ocm.ShareState_SHARE_STATE_INVALID {
				initial = tc.initial
			}
			a.State = initial
			if tc.duplicate {
				b.Id.OpaqueId = a.GetId().GetOpaqueId()
			}
			client := &ocmMountGateway{shares: []*ocm.ReceivedShare{a, b, c}}
			selector := mocks.NewSelectable[gateway.GatewayAPIClient](t)
			if !issuerless {
				selector.EXPECT().Next().Return(client, nil)
			}
			logger := log.NewLogger()
			service, err := svc.NewDrivesDriveItemService(logger, selector)
			require.NoError(t, err)
			api, err := svc.NewDrivesDriveItemApi(service, mountedOCMDriveItem{}, logger)
			require.NoError(t, err)

			item := libregraph.NewDriveItem()
			item.RemoteItem = libregraph.NewRemoteItem()
			item.RemoteItem.SetId(storagespace.FormatResourceID(tc.resource))
			body, err := json.Marshal(item)
			require.NoError(t, err)
			route := chi.NewRouteContext()
			route.URLParams.Add("driveID", storagespace.FormatStorageID(utils.ShareStorageProviderID, utils.ShareStorageSpaceID))
			req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
			req = req.WithContext(context.WithValue(t.Context(), chi.RouteCtxKey, route))
			out := httptest.NewRecorder()
			api.CreateDriveItem(out, req)

			if tc.wantID != "" {
				require.Equal(t, []string{tc.wantID}, client.updates)
				require.Equal(t, ocm.ShareState_SHARE_STATE_ACCEPTED, a.GetState())
			} else {
				require.Empty(t, client.updates)
				require.Equal(t, initial, a.GetState())
			}
			require.Equal(t, pending, b.GetState())
			require.Equal(t, pending, c.GetState())
			require.Equal(t, tc.wantCode, out.Code, out.Body.String())
		})
	}
}
