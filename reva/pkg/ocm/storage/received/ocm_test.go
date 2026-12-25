// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocm_test

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	ocmpb "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	memr "github.com/go-micro/plugins/v4/registry/memory"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mreg "go-micro.dev/v4/registry"
	"google.golang.org/grpc"

	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	ocm "github.com/opencloud-eu/opencloud/reva/pkg/ocm/storage/received"
	"github.com/opencloud-eu/opencloud/reva/pkg/registry"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
)

func TestListStorageSpacesFollowsGatewayToNewAddress(t *testing.T) {
	const (
		gatewaySVC = "ocmreceived-test-gateway"
		oldAddr    = "192.0.2.1:9142"
		newAddr    = "192.0.2.2:9142"
	)
	ctx := context.Background()

	// the registry is global, and the first one to be initialized stays
	require.NoError(t, registry.Init(memr.NewRegistry()))
	reg := registry.GetRegistry()
	node := func(addr string) *mreg.Service {
		return &mreg.Service{Name: gatewaySVC, Nodes: []*mreg.Node{{Id: addr, Address: addr}}}
	}
	require.NoError(t, reg.Register(node(oldAddr)))

	oldGateway := &cs3mocks.GatewayAPIClient{}
	oldGateway.On("ListReceivedOCMShares", mock.Anything, mock.Anything).
		Return(nil, errors.New("gateway is gone"))
	newGateway := &cs3mocks.GatewayAPIClient{}
	newGateway.On("ListReceivedOCMShares", mock.Anything, mock.Anything).
		Return(&ocmpb.ListReceivedOCMSharesResponse{Status: status.NewOK(ctx)}, nil)
	newGateway.On("ListOCMShares", mock.Anything, mock.Anything).
		Return(&ocmpb.ListOCMSharesResponse{Status: status.NewOK(ctx)}, nil)
	gateways := map[string]gateway.GatewayAPIClient{oldAddr: oldGateway, newAddr: newGateway}

	pool.RemoveSelector("GatewaySelector" + gatewaySVC)
	pool.GetSelector("GatewaySelector", gatewaySVC, func(cc grpc.ClientConnInterface) gateway.GatewayAPIClient {
		return gateways[cc.(*grpc.ClientConn).Target()]
	})

	fs, err := ocm.New(map[string]any{"gatewaysvc": gatewaySVC}, nil, nil)
	require.NoError(t, err)

	// the gateway restarts on another address after the driver was built
	require.NoError(t, reg.Deregister(node(oldAddr)))
	require.NoError(t, reg.Register(node(newAddr)))

	spaces, err := fs.ListStorageSpaces(ctx, nil, false)
	require.NoError(t, err)
	require.Empty(t, spaces)
	newGateway.AssertExpectations(t)
}

// mountShare returns a driver whose only received share is served by owner, and the context of its user.
func mountShare(t *testing.T, kind provider.ResourceType, owner http.HandlerFunc) (storage.FS, context.Context) {
	t.Helper()
	srv := httptest.NewServer(owner)
	t.Cleanup(srv.Close)
	gw := &cs3mocks.GatewayAPIClient{}
	gw.On("Authenticate", mock.Anything, mock.Anything).Return(&gateway.AuthenticateResponse{Status: status.NewOK(t.Context())}, nil)
	gw.On("GetReceivedOCMShare", mock.Anything, mock.Anything).Return(&ocmpb.GetReceivedOCMShareResponse{
		Status: status.NewOK(t.Context()),
		Share: &ocmpb.ReceivedShare{Id: &ocmpb.ShareId{OpaqueId: "share-1"}, Name: "docs.pdf", ResourceType: kind, Protocols: []*ocmpb.Protocol{{
			Term: &ocmpb.Protocol_WebdavOptions{WebdavOptions: &ocmpb.WebDAVProtocol{
				Uri: srv.URL, SharedSecret: "secret", Permissions: &ocmpb.SharePermissions{Permissions: &provider.ResourcePermissions{}},
			}},
		}}},
	}, nil)
	const gatewaySVC = "dns:///ocmreceived-mount-share-test"
	pool.RemoveSelector("GatewaySelector" + gatewaySVC)
	pool.GetSelector("GatewaySelector", gatewaySVC, func(grpc.ClientConnInterface) gateway.GatewayAPIClient { return gw })
	fs, err := ocm.New(map[string]any{"gatewaysvc": gatewaySVC}, nil, nil)
	require.NoError(t, err)
	ctx := ctxpkg.ContextSetUser(t.Context(), &userpb.User{Id: &userpb.UserId{OpaqueId: "marie"}})
	return fs, ctxpkg.ContextSetToken(ctx, "token")
}

func TestOwnerRefusal(t *testing.T) {
	ref := &provider.Reference{Path: "/share-1/file.txt"}
	del := func(ctx context.Context, fs storage.FS) error { _, err := fs.Delete(ctx, ref); return err }
	stat := func(ctx context.Context, fs storage.FS) error { _, err := fs.GetMD(ctx, ref, nil, nil); return err }
	download := func(ctx context.Context, fs storage.FS) error {
		_, _, err := fs.Download(ctx, ref, func(*provider.ResourceInfo) bool { return true })
		return err
	}
	lock := func(ctx context.Context, fs storage.FS) error {
		_, err := fs.SetLock(ctx, ref, &provider.Lock{LockId: "lock"})
		return err
	}
	for name, tc := range map[string]struct {
		op      func(context.Context, storage.FS) error
		answers map[string]int
		want    rpc.Code
	}{
		"delete refused":   {del, map[string]int{"DELETE": 403}, rpc.Code_CODE_PERMISSION_DENIED},
		"secret refused":   {stat, map[string]int{"PROPFIND": 401}, rpc.Code_CODE_PERMISSION_DENIED},
		"download refused": {download, map[string]int{"PROPFIND": 207, "GET": 403}, rpc.Code_CODE_PERMISSION_DENIED},
		"download gone":    {download, map[string]int{"PROPFIND": 207, "GET": 404}, rpc.Code_CODE_NOT_FOUND},
		"lock refused":     {lock, map[string]int{"LOCK": 403}, rpc.Code_CODE_PERMISSION_DENIED},
	} {
		t.Run(name, func(t *testing.T) {
			fs, ctx := mountShare(t, provider.ResourceType_RESOURCE_TYPE_CONTAINER, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.answers[r.Method])
				if r.Method == "PROPFIND" {
					_, _ = io.WriteString(w, propfindResponse("d", ""))
				}
			})

			err := tc.op(ctx, fs)

			require.Equal(t, tc.want, status.NewStatusFromErrType(ctx, "", err).GetCode(), "%v", err)
		})
	}
}

// The address of a file share is the file itself. The web UI asks for it by the name of the share.
func TestFileShareAddress(t *testing.T) {
	const file, folder = provider.ResourceType_RESOURCE_TYPE_FILE, provider.ResourceType_RESOURCE_TYPE_CONTAINER
	for name, tc := range map[string]struct {
		kind        provider.ResourceType
		path, asked string // asked is empty when nothing is sent
	}{
		"file by its name":     {file, "/docs.pdf", "/"},
		"file by its root":     {file, "", "/"},
		"other name at a file": {file, "/.~lock.docs.pdf#", ""},
		"below a file":         {file, "/docs.pdf/docs.pdf", ""},
		"own name in a folder": {folder, "/docs.pdf", "/docs.pdf"},
	} {
		t.Run(name, func(t *testing.T) {
			asked := ""
			fs, ctx := mountShare(t, tc.kind, func(w http.ResponseWriter, r *http.Request) {
				asked = r.URL.Path
				w.WriteHeader(http.StatusMultiStatus)
				_, _ = io.WriteString(w, propfindResponse("d", ""))
			})

			info, err := fs.GetMD(ctx, &provider.Reference{Path: "/share-1" + tc.path}, nil, nil)

			require.Equal(t, tc.asked, asked)
			if tc.asked == "" {
				require.ErrorAs(t, err, new(errtypes.NotFound))
				return
			}
			require.NoError(t, err)
			// the list of shares gives the same id and type
			require.Equal(t, base64.StdEncoding.EncodeToString([]byte("/docs.pdf")), info.GetId().GetOpaqueId())
			require.Equal(t, "application/pdf", info.GetMimeType())
		})
	}
	t.Run("move to another name", func(t *testing.T) {
		fs, ctx := mountShare(t, file, func(http.ResponseWriter, *http.Request) { t.Error("nothing should be sent") })

		_, err := fs.Move(ctx, &provider.Reference{Path: "/share-1"}, &provider.Reference{Path: "/share-1/new.pdf"})

		require.ErrorAs(t, err, new(errtypes.NotFound))
	})
}
