package storageprovider

import (
	"context"
	"errors"
	"testing"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/stretchr/testify/require"
)

type metadataStorage struct {
	storage.FS
	result *storage.MetadataResult
	err    error
}

func (s metadataStorage) SetArbitraryMetadata(context.Context, *provider.Reference, *provider.ArbitraryMetadata, map[string]string) (*storage.MetadataResult, error) {
	return s.result, s.err
}

func (s metadataStorage) UnsetArbitraryMetadata(context.Context, *provider.Reference, []string) (*storage.MetadataResult, error) {
	return s.result, s.err
}

func TestMetadataResultPropagation(t *testing.T) {
	owner := &userpb.UserId{OpaqueId: "owner-1"}
	result := &storage.MetadataResult{SpaceOwner: owner, ChangedKeys: []string{"foo"}, RemovedKeys: []string{"bar"}}
	for _, tt := range []struct {
		name   string
		result *storage.MetadataResult
		err    error
		code   rpc.Code
		want   *storage.MetadataResult
		owner  *userpb.UserId
	}{
		{name: "reported keys", result: result, code: rpc.Code_CODE_OK, want: result, owner: owner},
		{name: "driver without result", code: rpc.Code_CODE_OK},
		{name: "failed call", result: result, err: errtypes.NotFound("resource"), code: rpc.Code_CODE_NOT_FOUND},
		{name: "internal error", err: errors.New("write failed"), code: rpc.Code_CODE_INTERNAL},
	} {
		t.Run(tt.name+" on set", func(t *testing.T) {
			ctx := storagespace.ContextRegisterSpaceOwnerSlot(storagespace.ContextRegisterMetadataResultSlot(context.Background()))
			s := &Service{Storage: metadataStorage{result: tt.result, err: tt.err}}

			response, err := s.SetArbitraryMetadata(ctx, &provider.SetArbitraryMetadataRequest{})

			require.NoError(t, err)
			require.Equal(t, tt.code, response.Status.Code)
			require.Same(t, tt.want, storagespace.ContextGetMetadataResult(ctx))
			require.Same(t, tt.owner, storagespace.ContextGetSpaceOwner(ctx))
		})
		t.Run(tt.name+" on unset", func(t *testing.T) {
			ctx := storagespace.ContextRegisterSpaceOwnerSlot(storagespace.ContextRegisterMetadataResultSlot(context.Background()))
			s := &Service{Storage: metadataStorage{result: tt.result, err: tt.err}}

			response, err := s.UnsetArbitraryMetadata(ctx, &provider.UnsetArbitraryMetadataRequest{})

			require.NoError(t, err)
			require.Equal(t, tt.code, response.Status.Code)
			require.Same(t, tt.want, storagespace.ContextGetMetadataResult(ctx))
			require.Same(t, tt.owner, storagespace.ContextGetSpaceOwner(ctx))
		})
	}
}
