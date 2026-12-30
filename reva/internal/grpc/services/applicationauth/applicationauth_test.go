// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package applicationauth

import (
	"context"
	"testing"

	appauthpb "github.com/cs3org/go-cs3apis/cs3/auth/applications/v1beta1"
	authpb "github.com/cs3org/go-cs3apis/cs3/auth/provider/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	typespb "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/appauth"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/pkg/errors"
)

// failingManagerForTest fails to generate or invalidate any app password with err.
type failingManagerForTest struct {
	appauth.Manager
	err error
}

func (m failingManagerForTest) GenerateAppPassword(context.Context, map[string]*authpb.Scope, string, *typespb.Timestamp) (*appauthpb.AppPassword, error) {
	return nil, m.err
}

func (m failingManagerForTest) InvalidateAppPassword(context.Context, string) error {
	return m.err
}

func TestGenerateAppPasswordStatus(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code rpc.Code
	}{
		{"bad request", errtypes.BadRequest("the expiration of an app password must be in the future"), rpc.Code_CODE_INVALID_ARGUMENT},
		{"wrapped bad request", errors.Wrap(errtypes.BadRequest("invalid"), "generating"), rpc.Code_CODE_INVALID_ARGUMENT},
		{"other error", errors.New("the storage is down"), rpc.Code_CODE_INTERNAL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &service{am: failingManagerForTest{err: tc.err}}
			res, err := s.GenerateAppPassword(context.Background(), &appauthpb.GenerateAppPasswordRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if got := res.GetStatus().GetCode(); got != tc.code {
				t.Errorf("expected %v, got %v", tc.code, got)
			}
		})
	}
}

func TestInvalidateAppPasswordStatus(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code rpc.Code
	}{
		{"invalidated", nil, rpc.Code_CODE_OK},
		{"not found", errtypes.NotFound("password not found"), rpc.Code_CODE_NOT_FOUND},
		{"wrapped not found", errors.Wrap(errtypes.NotFound("password not found"), "invalidating"), rpc.Code_CODE_NOT_FOUND},
		{"other error", errors.New("the storage is down"), rpc.Code_CODE_INTERNAL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &service{am: failingManagerForTest{err: tc.err}}
			res, err := s.InvalidateAppPassword(context.Background(), &appauthpb.InvalidateAppPasswordRequest{Password: "secret"})
			if err != nil {
				t.Fatal(err)
			}
			if got := res.GetStatus().GetCode(); got != tc.code {
				t.Errorf("expected %v, got %v", tc.code, got)
			}
		})
	}
}
