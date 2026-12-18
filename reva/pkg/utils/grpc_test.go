// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package utils_test

import (
	"context"
	"errors"
	"testing"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	permissions "github.com/cs3org/go-cs3apis/cs3/permissions/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
	"github.com/stretchr/testify/mock"
)

func TestCheckPermission(t *testing.T) {
	tests := []struct {
		name        string
		status      *rpc.Status
		err         error
		wantGranted bool
		wantErr     bool
	}{
		{name: "granted", status: &rpc.Status{Code: rpc.Code_CODE_OK}, wantGranted: true},
		{name: "denied", status: &rpc.Status{Code: rpc.Code_CODE_PERMISSION_DENIED}},
		{name: "error of the permission service", status: &rpc.Status{Code: rpc.Code_CODE_INTERNAL, Message: "store unavailable"}, wantErr: true},
		{name: "unexpected status", status: &rpc.Status{Code: rpc.Code_CODE_NOT_FOUND}, wantErr: true},
		{name: "no status", status: nil, wantErr: true},
		{name: "transport error", err: errors.New("connection refused"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := ctxpkg.ContextSetUser(context.Background(), &userpb.User{Id: &userpb.UserId{OpaqueId: "alice"}})
			gwc := cs3mocks.NewGatewayAPIClient(t)
			var res *permissions.CheckPermissionResponse
			if tt.err == nil {
				res = &permissions.CheckPermissionResponse{Status: tt.status}
			}
			gwc.EXPECT().CheckPermission(mock.Anything, mock.MatchedBy(func(req *permissions.CheckPermissionRequest) bool {
				return req.GetPermission() == "Some.Permission" && req.GetSubjectRef().GetUserId().GetOpaqueId() == "alice"
			})).Return(res, tt.err)

			granted, err := utils.CheckPermission(ctx, "Some.Permission", gwc)
			if granted != tt.wantGranted {
				t.Errorf("granted: got %v, want %v", granted, tt.wantGranted)
			}
			if (err != nil) != tt.wantErr {
				t.Errorf("error: got %v, want an error: %v", err, tt.wantErr)
			}
		})
	}
}
