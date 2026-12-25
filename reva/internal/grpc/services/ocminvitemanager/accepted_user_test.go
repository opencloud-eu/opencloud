// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocminvitemanager

import (
	"path/filepath"
	"testing"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	invitepb "github.com/cs3org/go-cs3apis/cs3/ocm/invite/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	"github.com/stretchr/testify/require"

	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/invite/repository/json"
)

func TestGetAcceptedUserWithoutContact(t *testing.T) {
	repo, err := json.New(map[string]any{"file": filepath.Join(t.TempDir(), "invites.json")})
	require.NoError(t, err)
	ctx := ctxpkg.ContextSetUser(t.Context(), &userpb.User{Id: &userpb.UserId{OpaqueId: "alice"}})

	res, err := (&service{repo: repo}).GetAcceptedUser(ctx, &invitepb.GetAcceptedUserRequest{RemoteUserId: &userpb.UserId{OpaqueId: "marie"}})

	require.NoError(t, err)
	require.Equal(t, rpc.Code_CODE_NOT_FOUND, res.GetStatus().GetCode())
}
