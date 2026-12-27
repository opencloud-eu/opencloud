// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package decomposedfs_test

import (
	"os"
	"path/filepath"

	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/decomposed/blobstore"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/lookup"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/movetx/movetest"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/movetx/movetest/decomposedenv"

	. "github.com/onsi/gomega"
)

var _ = movetest.DescribeMoves("Moves in decomposedfs", func() movetest.Env {
	return decomposedenv.New(func(root string) decomposedenv.Blobs {
		bs, err := blobstore.New(root)
		Expect(err).ToNot(HaveOccurred())
		return decomposedenv.Blobs{
			Blobstore: bs,
			Files: func(spaceID, blobID string) []string {
				p := filepath.Join(root, "spaces", lookup.Pathify(spaceID, 1, 2), "blobs", lookup.Pathify(blobID, 4, 2))
				if _, err := os.Stat(p); err != nil {
					return nil
				}
				return []string{p}
			},
		}
	})
})
