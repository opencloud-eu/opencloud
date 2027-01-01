// SPDX-License-Identifier: Apache-2.0

package grpc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	app "github.com/cs3org/go-cs3apis/cs3/app/provider/v1beta1"
	user "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	collaboration "github.com/cs3org/go-cs3apis/cs3/sharing/collaboration/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/auth/scope"
	"github.com/opencloud-eu/opencloud/reva/pkg/conversions"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	jwtmgr "github.com/opencloud-eu/opencloud/reva/pkg/token/manager/jwt"
	"github.com/opencloud-eu/opencloud/services/collaboration/pkg/config"
	"github.com/opencloud-eu/opencloud/services/collaboration/pkg/connector"
	"github.com/opencloud-eu/opencloud/services/collaboration/pkg/helpers"
	"github.com/opencloud-eu/opencloud/services/collaboration/pkg/middleware"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

func wopiEditorContext(t *testing.T, cfg *config.Config, ref *provider.Reference, token string) context.Context {
	t.Helper()
	session := middleware.WopiContext{
		AccessToken:   token,
		FileReference: ref,
		ViewMode:      app.ViewMode_VIEW_MODE_READ_WRITE,
	}
	accessToken, _, err := middleware.GenerateWopiToken(session, cfg, nil)
	require.NoError(t, err)
	var ctx context.Context
	handler := middleware.WopiContextAuthMiddleware(cfg, nil, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		ctx = r.Context()
	}))
	target := "/wopi/files/" + helpers.HashResourceId(ref.GetResourceId()) + "?access_token=" + accessToken
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, target, nil))
	require.NotNil(t, ctx)
	return ctx
}

func TestWOPIShareChange(t *testing.T) {
	revads, err := startRevads([]RevadConfig{
		{Name: "gateway", Config: "gateway-wopi.toml"},
		{Name: "users", Config: "userprovider-json.toml"},
		{Name: "permissions", Config: "permissions-opencloud-ci.toml"},
		{Name: "storage", Config: "storageprovider-decomposed-guestlinks.toml"},
		{Name: "shares", Config: "shares.toml"},
	}, nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		for _, r := range revads {
			if err := r.Cleanup(t.Failed()); err != nil {
				t.Error(err)
			}
		}
	})
	selector, err := pool.GatewaySelector(revads["gateway"].GrpcAddress)
	require.NoError(t, err)
	gw, err := selector.Next()
	require.NoError(t, err)
	const secret = "changemeplease"
	manager, err := jwtmgr.New(map[string]any{"secret": secret})
	require.NoError(t, err)
	scopes, err := scope.AddOwnerScope(nil)
	require.NoError(t, err)
	owner := &user.User{Id: &user.UserId{Idp: "idp", OpaqueId: "owner", Type: user.UserType_USER_TYPE_PRIMARY}, Username: "owner"}
	editor := &user.User{Id: &user.UserId{Idp: "idp", OpaqueId: "editor", Type: user.UserType_USER_TYPE_PRIMARY}, Username: "editor"}
	ownerToken, err := manager.MintToken(t.Context(), owner, scopes)
	require.NoError(t, err)
	ctx := metadata.AppendToOutgoingContext(t.Context(), ctxpkg.TokenHeader, ownerToken)
	editorToken, err := manager.MintToken(t.Context(), editor, scopes)
	require.NoError(t, err)
	home, err := gw.CreateHome(ctx, &provider.CreateHomeRequest{})
	require.NoError(t, err)
	require.Equal(t, rpc.Code_CODE_OK, home.GetStatus().GetCode(), home.GetStatus().GetMessage())
	root := &provider.ResourceId{StorageId: "guestlinks-storage", SpaceId: owner.GetId().GetOpaqueId(), OpaqueId: owner.GetId().GetOpaqueId()}
	path := &provider.Reference{ResourceId: root, Path: "./test.odt"}
	touch, err := gw.TouchFile(ctx, &provider.TouchFileRequest{Ref: path})
	require.NoError(t, err)
	require.Equal(t, rpc.Code_CODE_OK, touch.GetStatus().GetCode(), touch.GetStatus().GetMessage())
	stat, err := gw.Stat(ctx, &provider.StatRequest{Ref: path})
	require.NoError(t, err)
	require.Equal(t, rpc.Code_CODE_OK, stat.GetStatus().GetCode(), stat.GetStatus().GetMessage())
	ref := &provider.Reference{ResourceId: stat.GetInfo().GetId(), Path: "."}
	cfg := &config.Config{
		TokenManager: &config.TokenManager{JWTSecret: secret},
		App:          config.App{Name: "Collabora"},
		Wopi:         config.Wopi{Secret: "wopi-secret", WopiSrc: "https://office.example.test"},
	}
	fc := connector.NewFileConnector(selector, cfg, nil, nil)
	for _, change := range []string{"downgrade", "remove", "WebDAV"} {
		t.Run(change, func(t *testing.T) {
			share, err := gw.CreateShare(ctx, &collaboration.CreateShareRequest{ResourceInfo: stat.GetInfo(), Grant: &collaboration.ShareGrant{
				Grantee:     &provider.Grantee{Type: provider.GranteeType_GRANTEE_TYPE_USER, Id: &provider.Grantee_UserId{UserId: editor.GetId()}},
				Permissions: &collaboration.SharePermissions{Permissions: conversions.NewFileEditorRole().CS3ResourcePermissions()},
			}})
			require.NoError(t, err)
			require.Equal(t, rpc.Code_CODE_OK, share.GetStatus().GetCode(), share.GetStatus().GetMessage())
			remove := &collaboration.RemoveShareRequest{
				Ref: &collaboration.ShareReference{Spec: &collaboration.ShareReference_Id{Id: share.GetShare().GetId()}},
			}
			if change == "WebDAV" {
				lock := &provider.Lock{Type: provider.LockType_LOCK_TYPE_EXCL, User: owner.GetId(), LockId: "dav"}
				locked, err := gw.SetLock(ctx, &provider.SetLockRequest{Ref: ref, Lock: lock})
				require.NoError(t, err)
				require.Equal(t, rpc.Code_CODE_OK, locked.GetStatus().GetCode())
				removed, err := gw.RemoveShare(ctx, remove)
				require.NoError(t, err)
				require.Equal(t, rpc.Code_CODE_LOCKED, removed.GetStatus().GetCode())
				return
			}

			editorCtx := wopiEditorContext(t, cfg, ref, editorToken)
			otherCtx := wopiEditorContext(t, cfg, ref, editorToken)
			lock, err := fc.Lock(editorCtx, "lock", "")
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, lock.Status)
			refresh, err := fc.RefreshLock(editorCtx, "lock")
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, refresh.Status)

			if change == "downgrade" {
				share.GetShare().GetPermissions().Permissions = conversions.NewViewerRole().CS3ResourcePermissions()
				updated, err := gw.UpdateShare(ctx, &collaboration.UpdateShareRequest{
					Share:      share.GetShare(),
					UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"permissions"}},
				})
				require.NoError(t, err)
				require.Equal(t, rpc.Code_CODE_OK, updated.GetStatus().GetCode(), updated.GetStatus().GetMessage())
			} else {
				removed, err := gw.RemoveShare(ctx, remove)
				require.NoError(t, err)
				require.Equal(t, rpc.Code_CODE_OK, removed.GetStatus().GetCode(), removed.GetStatus().GetMessage())
			}
			denied, err := gw.Unlock(editorCtx, &provider.UnlockRequest{Ref: ref, Lock: &provider.Lock{AppName: cfg.App.Name, LockId: "lock"}})
			require.NoError(t, err)
			require.Contains(t, []rpc.Code{rpc.Code_CODE_PERMISSION_DENIED, rpc.Code_CODE_NOT_FOUND}, denied.GetStatus().GetCode())
			// Even another write session of the same former editor cannot release this lock.
			other, err := fc.UnLock(otherCtx, "lock")
			require.NoError(t, err)
			require.Equal(t, http.StatusForbidden, other.Status)
			released, err := fc.UnLock(editorCtx, "lock")
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, released.Status)
			check, err := gw.GetLock(ctx, &provider.GetLockRequest{Ref: ref})
			require.NoError(t, err)
			require.Equal(t, rpc.Code_CODE_NOT_FOUND, check.GetStatus().GetCode())
			if change == "downgrade" {
				removed, err := gw.RemoveShare(ctx, remove)
				require.NoError(t, err)
				require.Equal(t, rpc.Code_CODE_OK, removed.GetStatus().GetCode(), removed.GetStatus().GetMessage())
			}
		})
	}
}
