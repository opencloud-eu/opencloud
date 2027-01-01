// SPDX-License-Identifier: Apache-2.0

package scope

import (
	"testing"

	user "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/stretchr/testify/require"
)

func TestWOPIUnlockScope(t *testing.T) {
	ref := &provider.Reference{ResourceId: scopedID, Path: "."}
	lock := &provider.Lock{LockId: "id", AppName: "office", Opaque: WOPILockOpaque("session")}
	req := &provider.UnlockRequest{Ref: ref, Lock: lock}
	scopes, err := WOPIUnlockScope(req)
	require.NoError(t, err)
	lookup := listStorageProvidersRequest(map[string]string{
		"unique": "true", "mask": "root", "path": ".", "storage_id": scopedID.StorageId, "space_id": scopedID.SpaceId, "opaque_id": scopedID.OpaqueId,
	})
	for _, tt := range []struct {
		name    string
		request any
		allow   bool
	}{
		{"unlock", req, true},
		{"provider lookup", lookup, true},
		{"unrestricted lookup", listStorageProvidersRequest(nil), false},
		{"other file", &provider.UnlockRequest{Ref: &provider.Reference{ResourceId: otherID, Path: "."}, Lock: lock}, false},
		{"other path", &provider.UnlockRequest{Ref: &provider.Reference{ResourceId: scopedID, Path: "./other"}, Lock: lock}, false},
		{"other app", &provider.UnlockRequest{Ref: ref, Lock: &provider.Lock{Opaque: WOPILockOpaque("session"), LockId: "id", AppName: "other"}}, false},
		{"other lock", &provider.UnlockRequest{Ref: ref, Lock: &provider.Lock{Opaque: WOPILockOpaque("session"), LockId: "other", AppName: "office"}}, false},
		{"stat", &provider.StatRequest{Ref: ref}, false},
		{"download", &provider.InitiateFileDownloadRequest{Ref: ref}, false},
		{"upload", &provider.InitiateFileUploadRequest{Ref: ref}, false},
		{"set", &provider.SetLockRequest{Ref: ref, Lock: lock}, false},
		{"refresh", &provider.RefreshLockRequest{Ref: ref, Lock: lock}, false},
		{"get", &provider.GetLockRequest{Ref: ref}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ok, err := VerifyScope(t.Context(), scopes, tt.request)
			require.NoError(t, err)
			require.Equal(t, tt.allow, ok)
		})
	}
	_, err = WOPIUnlockScope(&provider.UnlockRequest{})
	require.Error(t, err)
}

func TestIsWOPILock(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*provider.Lock)
	}{
		{"legacy", func(l *provider.Lock) { l.Opaque = nil }},
		{"user", func(l *provider.Lock) { l.User = &user.UserId{OpaqueId: "user"} }},
		{"no app", func(l *provider.Lock) { l.AppName = "" }},
		{"no ID", func(l *provider.Lock) { l.LockId = "" }},
		{"shared", func(l *provider.Lock) { l.Type = provider.LockType_LOCK_TYPE_SHARED }},
		{"exclusive", func(l *provider.Lock) { l.Type = provider.LockType_LOCK_TYPE_EXCL }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			lock := &provider.Lock{Type: provider.LockType_LOCK_TYPE_WRITE, AppName: "office", LockId: "id", Opaque: WOPILockOpaque("session")}
			require.True(t, IsWOPILock(lock))
			tt.change(lock)
			require.False(t, IsWOPILock(lock))
		})
	}
}
