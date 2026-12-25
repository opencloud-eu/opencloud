// SPDX-License-Identifier: Apache-2.0

package decomposedfs_test

import (
	"testing"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/auth/scope"
	"github.com/opencloud-eu/opencloud/reva/pkg/conversions"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	helpers "github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/testhelpers"
	"github.com/stretchr/testify/require"
)

func TestWOPIUnlockAfterShareChange(t *testing.T) {
	for _, tt := range []struct {
		name              string
		downgrade, legacy bool
	}{
		{name: "remove editor"},
		{name: "change editor to viewer", downgrade: true},
		{name: "keep unmarked application lock", legacy: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			env, err := helpers.NewTestEnv(nil, withRealPermissions)
			require.NoError(t, err)
			t.Cleanup(env.Cleanup)
			file, err := env.CreateTestFile("document.odt", "blob", env.SpaceRootRes.OpaqueId, env.SpaceRootRes.SpaceId, 16)
			require.NoError(t, err)
			ref := &provider.Reference{ResourceId: &provider.ResourceId{StorageId: "storage", SpaceId: file.SpaceID, OpaqueId: file.ID}, Path: "."}
			editor := env.Users[0]
			ctx := ctxpkg.ContextSetUser(t.Context(), editor)
			grant := &provider.Grant{
				Grantee:     &provider.Grantee{Type: provider.GranteeType_GRANTEE_TYPE_USER, Id: &provider.Grantee_UserId{UserId: editor.Id}},
				Permissions: conversions.NewFileEditorRole().CS3ResourcePermissions(),
			}
			require.NoError(t, env.Fs.AddGrant(env.Ctx, ref, grant))
			lock := &provider.Lock{Type: provider.LockType_LOCK_TYPE_WRITE, AppName: "office", LockId: "lock"}
			if !tt.legacy {
				lock.Opaque = scope.WOPILockOpaque("session")
			}
			_, err = env.Fs.SetLock(ctx, ref, lock)
			require.NoError(t, err)
			if tt.downgrade {
				grant.Permissions = conversions.NewViewerRole().CS3ResourcePermissions()
				require.NoError(t, env.Fs.UpdateGrant(env.Ctx, ref, grant))
			} else {
				require.NoError(t, env.Fs.RemoveGrant(env.Ctx, ref, grant))
			}
			release := &provider.Lock{LockId: lock.LockId, AppName: lock.AppName}
			_, err = env.Fs.Unlock(ctx, ref, release)
			require.Error(t, err)
			require.Error(t, env.Fs.RefreshLock(ctx, ref, lock, ""))
			release.Opaque = scope.WOPILockOpaque("other-session")
			other, err := scope.WOPIUnlockScope(&provider.UnlockRequest{Ref: ref, Lock: release})
			require.NoError(t, err)
			_, err = env.Fs.Unlock(ctxpkg.ContextSetScopes(ctx, other), ref, release)
			require.Error(t, err)

			release.Opaque = scope.WOPILockOpaque("session")
			scopes, err := scope.WOPIUnlockScope(&provider.UnlockRequest{Ref: ref, Lock: release})
			require.NoError(t, err)
			// A token for another session must not authorize the matching session ID either.
			_, err = env.Fs.Unlock(ctxpkg.ContextSetScopes(ctx, other), ref, release)
			require.Error(t, err)
			cleanup := ctxpkg.ContextSetScopes(ctx, scopes)
			_, err = env.Fs.Unlock(cleanup, ref, release)
			if tt.legacy {
				require.Error(t, err)
				_, err = env.Fs.GetLock(env.Ctx, ref)
				require.NoError(t, err)
				return
			}
			require.NoError(t, err)
			_, err = env.Fs.SetLock(env.Ctx, ref, lock)
			require.NoError(t, err)
		})
	}
}
