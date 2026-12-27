// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package decomposeds3_test

import (
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/decomposeds3/blobstore"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/movetx/movetest"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/movetx/movetest/decomposedenv"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/tests/helpers/fakes3"

	. "github.com/onsi/gomega"
)

const bucket = "blobs"

var _ = movetest.DescribeMoves("Moves in decomposeds3", func() movetest.Env {
	return decomposedenv.New(func(root string) decomposedenv.Blobs {
		s3 := fakes3.New()
		bs, err := blobstore.New(s3.URL, "us-east-1", bucket, "access", "secret", blobstore.Options{})
		Expect(err).ToNot(HaveOccurred())
		return decomposedenv.Blobs{
			Blobstore: bs,
			Files: func(spaceID, blobID string) []string {
				key := bs.Path(&node.Node{BaseNode: node.BaseNode{SpaceID: spaceID}, BlobID: blobID})
				if _, ok := s3.Object(bucket, key); !ok {
					return nil
				}
				return []string{"s3://" + bucket + "/" + key}
			},
			Cleanup: s3.Close,
		}
	})
})
