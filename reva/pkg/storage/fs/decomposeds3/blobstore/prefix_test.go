// SPDX-License-Identifier: Apache-2.0

package blobstore

import (
	"testing"

	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/stretchr/testify/require"
)

func TestNormalizePrefix(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"", ""},
		{"opencloud", "opencloud/"},
		{"services/opencloud/", "services/opencloud/"},
	} {
		got, err := normalizePrefix(tc.input)
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}
}

func TestInvalidPrefix(t *testing.T) {
	for _, input := range []string{"/cloud", "cloud//sub", "cloud/.", "cloud/..", `cloud\sub`, "cloud\x00"} {
		_, err := normalizePrefix(input)
		require.Error(t, err, input)
	}
}

func TestBlobKeyRoundTrip(t *testing.T) {
	n := &node.Node{BaseNode: node.BaseNode{SpaceID: "space"}, BlobID: "01234567blob"}
	for _, prefix := range []string{"", "services/opencloud/"} {
		bs := &Blobstore{prefix: prefix}
		key := prefix + "space/01/23/45/67/blob"
		require.Equal(t, key, bs.Path(n))
		require.Equal(t, n, parseBlobKey(key, prefix))
	}
}

func TestIgnoredBlobKeys(t *testing.T) {
	for _, key := range []string{
		"space/blob", "opencloud-other/space/blob", // other namespaces
		"opencloud/", "opencloud/space/", // directory markers
		"opencloud/blob", "opencloud//blob", // missing IDs
	} {
		require.Nil(t, parseBlobKey(key, "opencloud/"), key)
	}
}
