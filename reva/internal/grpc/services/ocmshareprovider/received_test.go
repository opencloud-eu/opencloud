// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmshareprovider

import (
	"path/filepath"
	"testing"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	"github.com/stretchr/testify/require"

	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/share/repository/json"
)

func TestWithdrawnReceivedShareIsNotFound(t *testing.T) {
	repo, err := json.New(map[string]any{"file": filepath.Join(t.TempDir(), "shares.json")})
	require.NoError(t, err)
	ctx := ctxpkg.ContextSetUser(t.Context(), &userpb.User{Id: &userpb.UserId{OpaqueId: "marie"}})

	res, err := (&service{repo: repo}).GetReceivedOCMShare(ctx, &ocm.GetReceivedOCMShareRequest{
		Ref: &ocm.ShareReference{Spec: &ocm.ShareReference_Id{Id: &ocm.ShareId{OpaqueId: "withdrawn"}}},
	})

	require.NoError(t, err)
	require.Equal(t, rpc.Code_CODE_NOT_FOUND, res.GetStatus().GetCode())
}
