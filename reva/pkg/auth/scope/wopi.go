// SPDX-License-Identifier: Apache-2.0

package scope

import (
	"context"

	auth "github.com/cs3org/go-cs3apis/cs3/auth/provider/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	registry "github.com/cs3org/go-cs3apis/cs3/storage/registry/v1beta1"
	types "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/rs/zerolog"
	"google.golang.org/protobuf/proto"
)

const (
	wopiUnlock  = "wopi-unlock"
	lockSession = "wopi-lock-session"
)

// WOPILockOpaque records the session that last acquired or renewed the lock.
func WOPILockOpaque(session string) *types.Opaque {
	if session == "" {
		return nil
	}
	return utils.AppendPlainToOpaque(nil, lockSession, session)
}

// WOPILockSession returns the ID of the last session that set or renewed the lock.
func WOPILockSession(lock *provider.Lock) string {
	return utils.ReadPlainFromOpaque(lock.GetOpaque(), lockSession)
}

// IsWOPILock identifies application locks that support cleanup after a share change.
// The marker alone does not grant permission to remove the lock.
func IsWOPILock(lock *provider.Lock) bool {
	return lock.GetType() == provider.LockType_LOCK_TYPE_WRITE && lock.GetUser() == nil &&
		lock.GetAppName() != "" && lock.GetLockId() != "" &&
		WOPILockSession(lock) != ""
}

// WOPIUnlockScope restricts a token to one unlock request and its provider lookup.
func WOPIUnlockScope(req *provider.UnlockRequest) (map[string]*auth.Scope, error) {
	id := req.GetRef().GetResourceId()
	if id.GetStorageId() == "" || id.GetSpaceId() == "" || id.GetOpaqueId() == "" ||
		(req.GetRef().GetPath() != "." && req.GetRef().GetPath() != "") || WOPILockSession(req.GetLock()) == "" ||
		req.GetLock().GetAppName() == "" || req.GetLock().GetLockId() == "" {
		return nil, errtypes.BadRequest("incomplete WOPI unlock request")
	}
	value, err := proto.Marshal(req)
	if err != nil {
		return nil, err
	}
	return map[string]*auth.Scope{wopiUnlock: {
		Resource: &types.OpaqueEntry{Decoder: "protobuf", Value: value},
	}}, nil
}

func verifyWOPIUnlock(_ context.Context, s *auth.Scope, resource any, _ *zerolog.Logger) (bool, error) {
	var req provider.UnlockRequest
	if err := proto.Unmarshal(s.GetResource().GetValue(), &req); err != nil {
		return false, err
	}
	id := req.GetRef().GetResourceId()
	if id == nil || req.GetLock() == nil {
		return false, nil
	}
	switch v := resource.(type) {
	case *provider.UnlockRequest:
		return proto.Equal(&req, v), nil
	case *registry.ListStorageProvidersRequest:
		// The gateway routes the request by the full file ID.
		o := v.GetOpaque()
		return len(o.GetMap()) == 6 && utils.ReadPlainFromOpaque(o, "unique") == "true" &&
			utils.ReadPlainFromOpaque(o, "mask") == "root" &&
			utils.ReadPlainFromOpaque(o, "storage_id") == id.GetStorageId() &&
			utils.ReadPlainFromOpaque(o, "space_id") == id.GetSpaceId() &&
			utils.ReadPlainFromOpaque(o, "opaque_id") == id.GetOpaqueId() &&
			utils.ReadPlainFromOpaque(o, "path") == req.GetRef().GetPath(), nil
	}
	return false, nil
}

// HasWOPIUnlockScope identifies a token that permits only WOPI lock cleanup.
func HasWOPIUnlockScope(ctx context.Context) bool {
	scopes, _ := ctxpkg.ContextGetScopes(ctx)
	return len(scopes) == 1 && scopes[wopiUnlock] != nil
}

// AllowsWOPIUnlock also checks the request for callers that use the storage interface directly.
func AllowsWOPIUnlock(ctx context.Context, ref *provider.Reference, lock *provider.Lock) bool {
	if !HasWOPIUnlockScope(ctx) {
		return false
	}
	scopes, _ := ctxpkg.ContextGetScopes(ctx)
	allowed, err := VerifyScope(ctx, scopes, &provider.UnlockRequest{Ref: ref, Lock: lock})
	return err == nil && allowed
}
