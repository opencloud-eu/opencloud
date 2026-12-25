package storageprovider

import (
	"context"
	"errors"
	"testing"

	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/stretchr/testify/require"
)

type moveStorage struct {
	storage.FS
	result *storage.MoveResult
	err    error
}

func (s moveStorage) Move(context.Context, *provider.Reference, *provider.Reference) (*storage.MoveResult, error) {
	return s.result, s.err
}

func TestMoveResultPropagation(t *testing.T) {
	result := &storage.MoveResult{
		OldReference: &provider.Reference{Path: "/old"},
		NewReference: &provider.Reference{Path: "/new"},
	}
	for _, tt := range []struct {
		name   string
		result *storage.MoveResult
		err    error
		code   rpc.Code
		want   *storage.MoveResult
	}{
		{name: "resolved move", result: result, code: rpc.Code_CODE_OK, want: result},
		{name: "driver without metadata", code: rpc.Code_CODE_OK},
		{name: "failed move", result: result, err: errtypes.NotFound("source"), code: rpc.Code_CODE_NOT_FOUND},
		{name: "internal error", err: errors.New("move failed"), code: rpc.Code_CODE_INTERNAL},
		{name: "quota exceeded", err: errtypes.InsufficientStorage("quota exceeded"), code: rpc.Code_CODE_INSUFFICIENT_STORAGE},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := storagespace.ContextRegisterMoveResultSlot(context.Background())
			s := &Service{Storage: moveStorage{result: tt.result, err: tt.err}}

			response, err := s.Move(ctx, &provider.MoveRequest{})

			require.NoError(t, err)
			require.Equal(t, tt.code, response.Status.Code)
			require.Same(t, tt.want, storagespace.ContextGetMoveResult(ctx))
		})
	}
}

type overwriteStorage struct {
	storage.FS
	exists    bool
	statErr   error
	moved     bool
	overwrite bool
}

func (s *overwriteStorage) GetMD(context.Context, *provider.Reference, []string, []string) (*provider.ResourceInfo, error) {
	if s.statErr != nil {
		return nil, s.statErr
	}
	if !s.exists {
		return nil, errtypes.NotFound("destination")
	}
	return &provider.ResourceInfo{}, nil
}

func (s *overwriteStorage) Move(ctx context.Context, _, _ *provider.Reference) (*storage.MoveResult, error) {
	s.moved = true
	s.overwrite = ctxpkg.ContextGetMoveOverwrite(ctx)
	return &storage.MoveResult{}, nil
}

type replacingStorage struct {
	*overwriteStorage
}

func (s replacingStorage) ReplacesOnMove() bool { return true }

func TestMoveOverwrite(t *testing.T) {
	overwrite := utils.AppendPlainToOpaque(nil, ctxpkg.MoveOverwriteOpaqueKey, "true")
	for _, tt := range []struct {
		name          string
		replacing     bool
		exists        bool
		statErr       error
		code          rpc.Code
		wantMoved     bool
		wantOverwrite bool
	}{
		{name: "storage that replaces", replacing: true, exists: true, code: rpc.Code_CODE_OK, wantMoved: true, wantOverwrite: true},
		{name: "storage that does not replace, existing destination", exists: true, code: rpc.Code_CODE_ALREADY_EXISTS},
		{name: "storage that does not replace, free destination", code: rpc.Code_CODE_OK, wantMoved: true},
		{name: "storage that does not replace, failing stat", statErr: errors.New("stat failed"), code: rpc.Code_CODE_INTERNAL},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fs := &overwriteStorage{exists: tt.exists, statErr: tt.statErr}
			var st storage.FS = fs
			if tt.replacing {
				st = replacingStorage{fs}
			}
			s := &Service{Storage: st}

			response, err := s.Move(storagespace.ContextRegisterMoveResultSlot(context.Background()), &provider.MoveRequest{Opaque: overwrite})

			require.NoError(t, err)
			require.Equal(t, tt.code, response.Status.Code)
			require.Equal(t, tt.wantMoved, fs.moved)
			require.Equal(t, tt.wantOverwrite, fs.overwrite)
		})
	}
}
