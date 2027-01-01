package storageprovider

import (
	"context"
	"testing"

	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/stretchr/testify/require"
)

type createSpaceStorage struct {
	storage.FS
	err error
}

func (s createSpaceStorage) CreateStorageSpace(context.Context, *provider.CreateStorageSpaceRequest) (*provider.CreateStorageSpaceResponse, error) {
	return nil, s.err
}

func TestCreateStorageSpaceErrorCodes(t *testing.T) {
	for err, code := range map[error]rpc.Code{
		errtypes.AlreadyExists("own space"):     rpc.Code_CODE_ALREADY_EXISTS,
		errtypes.PreconditionFailed("id taken"): rpc.Code_CODE_FAILED_PRECONDITION,
	} {
		s := &Service{Storage: createSpaceStorage{err: err}}
		res, rerr := s.CreateStorageSpace(context.Background(), &provider.CreateStorageSpaceRequest{Type: "personal"})
		require.NoError(t, rerr)
		require.Equal(t, code, res.GetStatus().GetCode(), err)
	}
}
