// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package json_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/share/repository/json"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/stretchr/testify/require"
)

func TestDeleteSharesOf(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "shares.json")
	repo, err := json.New(map[string]interface{}{"file": file})
	require.NoError(t, err)

	owner := &userpb.User{Id: &userpb.UserId{Idp: "local", OpaqueId: "owner"}}
	resource := func(space, id string) *provider.ResourceId {
		return &provider.ResourceId{StorageId: "storage", SpaceId: space, OpaqueId: id}
	}
	store := func(id string, rid *provider.ResourceId) *ocm.Share {
		s, err := repo.StoreShare(ctx, &ocm.Share{
			Id:         &ocm.ShareId{OpaqueId: id},
			ResourceId: rid,
			Owner:      owner.GetId(),
			Creator:    owner.GetId(),
			Grantee: &provider.Grantee{
				Type: provider.GranteeType_GRANTEE_TYPE_USER,
				Id:   &provider.Grantee_UserId{UserId: &userpb.UserId{Idp: "remote", OpaqueId: "einstein"}},
			},
		})
		require.NoError(t, err)
		return s
	}
	moved := store("moved", resource("space", "moved"))
	child := store("child", resource("space", "child"))
	other := store("other", resource("space", "other"))
	otherSpace := store("other-space", resource("space2", "moved"))

	removed, err := repo.DeleteSharesOf(ctx, []*provider.ResourceId{
		resource("space", "moved"), resource("space", "child"), resource("space", "unknown"),
	}, nil)
	require.NoError(t, err)
	ids := []string{}
	for _, s := range removed {
		ids = append(ids, s.GetId().GetOpaqueId())
	}
	require.ElementsMatch(t, []string{moved.GetId().GetOpaqueId(), child.GetId().GetOpaqueId()}, ids)

	reloaded, err := json.New(map[string]interface{}{"file": file})
	require.NoError(t, err)
	left, err := reloaded.ListShares(ctx, owner, nil)
	require.NoError(t, err)
	ids = []string{}
	for _, s := range left {
		ids = append(ids, s.GetId().GetOpaqueId())
	}
	require.ElementsMatch(t, []string{other.GetId().GetOpaqueId(), otherSpace.GetId().GetOpaqueId()}, ids)
}

func TestDeleteSharesOfKeepsLaterShares(t *testing.T) {
	ctx := context.Background()
	repo, err := json.New(map[string]interface{}{"file": filepath.Join(t.TempDir(), "shares.json")})
	require.NoError(t, err)

	owner := &userpb.UserId{Idp: "local", OpaqueId: "owner"}
	rid := &provider.ResourceId{StorageId: "storage", SpaceId: "space", OpaqueId: "moved"}
	now := time.Now()
	_, err = repo.StoreShare(ctx, &ocm.Share{
		Id:         &ocm.ShareId{OpaqueId: "later"},
		ResourceId: rid,
		Owner:      owner,
		Creator:    owner,
		Ctime:      utils.TimeToTS(now),
		Grantee: &provider.Grantee{
			Type: provider.GranteeType_GRANTEE_TYPE_USER,
			Id:   &provider.Grantee_UserId{UserId: &userpb.UserId{Idp: "remote", OpaqueId: "einstein"}},
		},
	})
	require.NoError(t, err)

	removed, err := repo.DeleteSharesOf(ctx, []*provider.ResourceId{rid}, utils.TimeToTS(now.Add(-time.Second)))
	require.NoError(t, err)
	require.Empty(t, removed)
}
