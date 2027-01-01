// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package json

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	typespb "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/share"
)

func TestChangeExpiration(t *testing.T) {
	alice := &userpb.User{Id: &userpb.UserId{OpaqueId: "alice"}}
	repo, err := New(map[string]any{"file": filepath.Join(t.TempDir(), "shares.json")})
	require.NoError(t, err)
	s, err := repo.StoreShare(t.Context(), &ocm.Share{Owner: alice.Id, Token: "secret"})
	require.NoError(t, err)
	byID := &ocm.ShareReference{Spec: &ocm.ShareReference_Id{Id: s.Id}}
	byToken := &ocm.ShareReference{Spec: &ocm.ShareReference_Token{Token: "secret"}}

	_, err = repo.UpdateShare(t.Context(), alice, byID, &ocm.UpdateOCMShareRequest_UpdateField{
		Field: &ocm.UpdateOCMShareRequest_UpdateField_Expiration{Expiration: &typespb.Timestamp{Seconds: 1}}})
	require.NoError(t, err)
	_, err = repo.GetShare(t.Context(), nil, byToken)
	require.ErrorIs(t, err, share.ErrShareNotFound)

	// a removed date arrives empty over gRPC
	updated, err := repo.UpdateShare(t.Context(), alice, byID, &ocm.UpdateOCMShareRequest_UpdateField{
		Field: &ocm.UpdateOCMShareRequest_UpdateField_Expiration{Expiration: &typespb.Timestamp{}}})
	require.NoError(t, err)
	require.Nil(t, updated.GetExpiration())
	_, err = repo.GetShare(t.Context(), nil, byToken)
	require.NoError(t, err)
}

func TestTwoManagersOnOneFile(t *testing.T) {
	conf := map[string]any{"file": filepath.Join(t.TempDir(), "shares.json")}
	var wg sync.WaitGroup
	for m := range 2 {
		repo, err := New(conf)
		require.NoError(t, err)
		wg.Go(func() {
			for i := range 20 {
				_, err := repo.StoreShare(t.Context(), &ocm.Share{ResourceId: &provider.ResourceId{OpaqueId: fmt.Sprint(m, i)}})
				assert.NoError(t, err)
			}
		})
	}
	wg.Wait()

	model, err := loadOrCreate(conf["file"].(string))
	require.NoError(t, err)
	require.Len(t, model.Shares, 40)
}
