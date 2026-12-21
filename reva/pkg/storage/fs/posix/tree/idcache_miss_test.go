// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package tree_test

import (
	"io"
	"os"
	"path/filepath"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	helpers "github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/testhelpers"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/stretchr/testify/mock"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A failed id cache write (cancelled request, NATS outage) leaves a node
// without a path. Requests by id must still find the file on disk.
var _ = Describe("a node that is missing from the id cache", func() {
	var (
		env   *helpers.TestEnv
		file  *node.Node
		path  string
		byID  *provider.Reference
		bytes = []byte("hello world")
	)

	BeforeEach(func() {
		var err error
		env, err = helpers.NewTestEnv(map[string]any{"watch_fs": false})
		Expect(err).ToNot(HaveOccurred())

		dir1, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
			ResourceId: env.SpaceRootRes,
			Path:       "/dir1",
		})
		Expect(err).ToNot(HaveOccurred())
		file, err = env.CreateTestFile("file.txt", "", dir1.ID, dir1.SpaceID, int64(len(bytes)))
		Expect(err).ToNot(HaveOccurred())
		path = file.InternalPath()
		Expect(os.WriteFile(path, bytes, 0600)).To(Succeed())

		byID = &provider.Reference{ResourceId: &provider.ResourceId{
			StorageId: env.SpaceRootRes.StorageId,
			SpaceId:   file.SpaceID,
			OpaqueId:  file.ID,
		}}

		env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything).Unset()
		env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything).Return(&provider.ResourcePermissions{
			Stat:                 true,
			InitiateFileDownload: true,
		}, nil)

		env.Blobstore.On("Download", mock.Anything).Return(func(n *node.Node) (io.ReadCloser, error) {
			return os.Open(n.InternalPath())
		}, nil)

		Expect(env.Lookup.IDCache.Delete(env.Ctx, file.SpaceID, file.ID)).To(Succeed())
	})

	AfterEach(func() {
		if env != nil {
			env.Cleanup()
		}
	})

	It("downloads the content", func() {
		ri, rc, err := env.Fs.Download(env.Ctx, byID, func(*provider.ResourceInfo) bool { return true })
		Expect(err).ToNot(HaveOccurred())
		defer rc.Close()
		Expect(ri.Size).To(Equal(uint64(len(bytes))))
		content, err := io.ReadAll(rc)
		Expect(err).ToNot(HaveOccurred())
		Expect(content).To(Equal(bytes))
	})

	It("caches the path again", func() {
		_, err := env.Fs.GetMD(env.Ctx, byID, nil, nil)
		Expect(err).ToNot(HaveOccurred())
		cached, err := env.Lookup.IDCache.Get(env.Ctx, file.SpaceID, file.ID)
		Expect(err).ToNot(HaveOccurred())
		Expect(cached).To(Equal(path))
	})

	It("finds the file when the parent is missing too", func() {
		Expect(env.Lookup.IDCache.Delete(env.Ctx, file.SpaceID, file.ParentID)).To(Succeed())
		ri, err := env.Fs.GetMD(env.Ctx, byID, nil, nil)
		Expect(err).ToNot(HaveOccurred())
		Expect(ri.Size).To(Equal(uint64(len(bytes))))
	})

	It("returns not found when the file is gone from disk", func() {
		Expect(os.Remove(path)).To(Succeed())
		_, _, err := env.Fs.Download(env.Ctx, byID, func(*provider.ResourceInfo) bool { return true })
		Expect(err).To(BeAssignableToTypeOf(errtypes.NotFound("")))
	})

	It("stops at a cycle in the parent ids", func() {
		Expect(env.Lookup.CacheID(env.Ctx, file.SpaceID, file.ID, path)).To(Succeed())
		Expect(env.Lookup.MetadataBackend().Set(env.Ctx, file, prefixes.ParentidAttr, []byte(file.ID))).To(Succeed())
		Expect(env.Lookup.IDCache.Delete(env.Ctx, file.SpaceID, file.ID)).To(Succeed())
		_, err := env.Fs.GetMD(env.Ctx, byID, nil, nil)
		Expect(err).To(HaveOccurred())
	})

	It("does not follow a symlink", func() {
		target := filepath.Join(env.Root, "outside.txt")
		Expect(os.Rename(path, target)).To(Succeed())
		Expect(os.Symlink(target, path)).To(Succeed())
		_, err := env.Fs.GetMD(env.Ctx, byID, nil, nil)
		Expect(err).To(BeAssignableToTypeOf(errtypes.NotFound("")))
	})
})
