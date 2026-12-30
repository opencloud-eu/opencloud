package command

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/test-go/testify/require"

	"github.com/opencloud-eu/opencloud/pkg/config"
	storageusers "github.com/opencloud-eu/opencloud/services/storage-users/pkg/config"
)

func TestIsPosixStorage(t *testing.T) {
	tests := []struct {
		name       string
		dirs       []string
		configured string
		want       bool
	}{
		{"decomposed layout, driver not configured", []string{"spaces/ab/cdef/nodes"}, "posix", false},
		{"decomposed layout, driver configured", []string{"spaces/ab/cdef/nodes"}, "decomposed", false},
		{"posix layout, driver not configured", []string{"users/alice/.oc-nodes"}, "decomposed", true},
		{"posix layout, driver configured", []string{"projects/space/.oc-nodes"}, "posix", true},
		{"empty storage falls back to posix", nil, "posix", true},
		{"empty storage falls back to decomposed", nil, "decomposed", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			for _, d := range tt.dirs {
				require.NoError(t, os.MkdirAll(filepath.Join(root, d), os.ModePerm))
			}
			require.Equal(t, tt.want, isPosixStorage(root, tt.configured))
		})
	}
}

// The backup and revisions commands open the S3 blobstore through
// newDecomposedS3Blobstore, so a wrong SSE-C setup fails there as it does in
// the storage-users service.
func TestNewDecomposedS3BlobstoreSSEC(t *testing.T) {
	validKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32))
	tests := []struct {
		name     string
		endpoint string
		key      string
		wantErr  bool
	}{
		{"no key", "https://s3.example.com", "", false},
		{"no key over http", "http://s3.example.com", "", false},
		{"valid key", "https://s3.example.com", validKey, false},
		{"valid key over http", "http://s3.example.com", validKey, true},
		{"invalid key", "https://s3.example.com", "invalid-secret!", true},
		{"short key", "https://s3.example.com", base64.StdEncoding.EncodeToString([]byte("short")), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{StorageUsers: &storageusers.Config{}}
			cfg.StorageUsers.Drivers.DecomposedS3 = storageusers.DecomposedS3Driver{
				Endpoint:  tt.endpoint,
				Region:    "us-east-1",
				Bucket:    "bucket",
				AccessKey: "ak",
				SecretKey: "sk",
				SSECKey:   tt.key,
			}
			bs, err := newDecomposedS3Blobstore(cfg)
			if !tt.wantErr {
				require.NoError(t, err)
				require.NotNil(t, bs)
				return
			}
			require.Error(t, err)
			require.Contains(t, err.Error(), "SSE-C")
			if tt.key != "" {
				require.NotContains(t, err.Error(), tt.key)
			}
		})
	}
}
