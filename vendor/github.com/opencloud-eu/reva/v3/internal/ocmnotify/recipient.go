// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmnotify

import (
	"context"
	"strings"
	"time"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/reva/v3/pkg/sharedconf"
	"google.golang.org/protobuf/proto"
)

// VerifiedLocalRecipient resolves the exact stored recipient, including its
// tenant, with a single bounded directory lookup.
func VerifiedLocalRecipient(ctx context.Context, directory pool.Selectable[gateway.GatewayAPIClient], id *userpb.UserId) *userpb.UserId {
	if directory == nil || id.GetType() != userpb.UserType_USER_TYPE_PRIMARY ||
		strings.TrimSpace(id.GetOpaqueId()) == "" || strings.TrimSpace(id.GetIdp()) == "" ||
		(sharedconf.MultiTenantEnabled() && id.GetTenantId() == "") {
		return nil
	}
	client, err := directory.Next()
	if err != nil {
		return nil
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	res, err := client.GetUser(lookupCtx, &userpb.GetUserRequest{UserId: proto.CloneOf(id), SkipFetchingUserGroups: true})
	if err != nil || res.GetStatus().GetCode() != rpc.Code_CODE_OK || !proto.Equal(id, res.GetUser().GetId()) {
		return nil
	}
	return id
}
