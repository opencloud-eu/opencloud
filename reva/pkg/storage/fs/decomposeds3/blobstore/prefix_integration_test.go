// SPDX-License-Identifier: Apache-2.0

package blobstore

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testS3Blobstore(t *testing.T) *Blobstore {
	t.Helper()
	endpoint := os.Getenv("REVA_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("set REVA_TEST_S3_ENDPOINT, REVA_TEST_S3_ACCESS_KEY and REVA_TEST_S3_SECRET_KEY for S3 integration tests")
	}
	bs, err := New(endpoint, "us-east-1", "oc-prefix-test-"+uuid.NewString(),
		os.Getenv("REVA_TEST_S3_ACCESS_KEY"), os.Getenv("REVA_TEST_S3_SECRET_KEY"),
		Options{Prefix: "opencloud/", SendContentMd5: true, PartSize: 5 * 1024 * 1024})
	require.NoError(t, err)
	require.NoError(t, bs.client.MakeBucket(t.Context(), bs.bucket, minio.MakeBucketOptions{}))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for object := range bs.client.ListObjects(ctx, bs.bucket, minio.ListObjectsOptions{Recursive: true}) {
			if assert.NoError(t, object.Err) {
				assert.NoError(t, bs.client.RemoveObject(ctx, bs.bucket, object.Key, minio.RemoveObjectOptions{}))
			}
		}
		assert.NoError(t, bs.client.RemoveBucket(ctx, bs.bucket))
	})
	return bs
}

func TestS3FileRoundTrip(t *testing.T) {
	bs := testS3Blobstore(t)
	n := &node.Node{BaseNode: node.BaseNode{SpaceID: uuid.NewString()}, BlobID: uuid.NewString(), Blobsize: 4}
	source := t.TempDir() + "/blob"
	require.NoError(t, os.WriteFile(source, []byte("blob"), 0600))
	require.NoError(t, bs.Upload(n, source, ""))
	assertBlobContent(t, bs, n)
	require.NoError(t, bs.Delete(n))
}

func TestS3NamespaceIsolation(t *testing.T) {
	bs := testS3Blobstore(t)
	n := &node.Node{BaseNode: node.BaseNode{SpaceID: uuid.NewString()}, BlobID: uuid.NewString(), Blobsize: 4}
	key := strings.TrimPrefix(bs.Path(n), bs.prefix)
	sentinels := []string{key, "opencloud-other/" + key}
	for _, key := range sentinels {
		_, err := bs.client.PutObject(t.Context(), bs.bucket, key, strings.NewReader("root"), 4, minio.PutObjectOptions{})
		require.NoError(t, err)
	}
	require.NoError(t, bs.UploadFromReader(n, strings.NewReader("blob"), -1))
	assertBlobContent(t, bs, n)
	listed, err := bs.List()
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.Equal(t, n.SpaceID, listed[0].SpaceID)
	require.Equal(t, n.BlobID, listed[0].BlobID)
	require.NoError(t, bs.Delete(listed[0]))
	_, err = bs.Download(n)
	require.Error(t, err, "must not fall back to the root-level blob")
	for _, key := range sentinels {
		_, err := bs.client.StatObject(t.Context(), bs.bucket, key, minio.StatObjectOptions{})
		require.NoError(t, err, key)
	}
}

func TestS3MultipartUpload(t *testing.T) {
	bs := testS3Blobstore(t)
	// More than the 5 MiB part size, so the upload has to be sent in parts.
	payload := bytes.Repeat([]byte("01234567"), 6*1024*1024/8)
	require.Greater(t, int64(len(payload)), int64(bs.defaultPutOptions.PartSize))
	n := &node.Node{BaseNode: node.BaseNode{SpaceID: uuid.NewString()}, BlobID: uuid.NewString(), Blobsize: int64(len(payload))}
	// An unknown size makes the client stream the payload in parts.
	require.NoError(t, bs.UploadFromReader(n, bytes.NewReader(payload), -1))
	rc, err := bs.Download(n)
	require.NoError(t, err)
	actual, readErr := io.ReadAll(rc)
	closeErr := rc.Close()
	require.NoError(t, readErr)
	require.NoError(t, closeErr)
	require.Equal(t, payload, actual)
	require.NoError(t, bs.Delete(n))
}

func TestS3PrefixPagination(t *testing.T) {
	bs := testS3Blobstore(t)
	// More objects than a single S3 listing page (1000), so the listing has to
	// continue with a token, and every page still has to decode the prefix.
	const count = 1001
	spaceID := uuid.NewString()
	payload := []byte("page")
	expected := make(map[string]bool, count)
	for range count {
		n := &node.Node{BaseNode: node.BaseNode{SpaceID: spaceID}, BlobID: uuid.NewString(), Blobsize: int64(len(payload))}
		expected[n.BlobID] = true
		require.NoError(t, bs.UploadFromReader(n, bytes.NewReader(payload), int64(len(payload))))
	}
	listed, err := bs.List()
	require.NoError(t, err)
	require.Len(t, listed, count)
	for _, n := range listed {
		require.Equal(t, spaceID, n.SpaceID)
		require.True(t, expected[n.BlobID], "unexpected or duplicate blob %q", n.BlobID)
		delete(expected, n.BlobID)
		// Deleting the reconstructed node proves its key carries the prefix.
		require.NoError(t, bs.Delete(n))
	}
	require.Empty(t, expected)
	listed, err = bs.List()
	require.NoError(t, err)
	require.Empty(t, listed)
}

func assertBlobContent(t *testing.T, bs *Blobstore, n *node.Node) {
	t.Helper()
	rc, err := bs.Download(n)
	require.NoError(t, err)
	data, err := io.ReadAll(rc)
	require.NoError(t, rc.Close())
	require.NoError(t, err)
	require.Equal(t, "blob", string(data))
}
