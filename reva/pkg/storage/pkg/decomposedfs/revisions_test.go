// Copyright 2018-2021 CERN
// Copyright 2025 OpenCloud GmbH <mail@opencloud.eu>
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may obtain a copy of this license at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// In applying this license, CERN does not waive the privileges and immunities
// granted to it by virtue of its status as an Intergovernmental Organization.

package decomposedfs_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	helpers "github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/testhelpers"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/tree"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/mock"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("DeleteRevision", func() {
	var (
		env     *helpers.DecomposedTestEnv
		file    *node.Node
		fileRef *provider.Reference
	)

	// the 2024-01-01 revision captures "orig-blobid", the 2024-06-01 revision
	// captures "second-blobid" and the node is left with "bad-blobid",
	// simulating a stuck upload
	const (
		rev1 = "2024-01-01T00:00:00Z"
		rev2 = "2024-06-01T00:00:00Z"
	)

	BeforeEach(func() {
		var err error
		env, err = helpers.NewTestEnv(nil)
		Expect(err).ToNot(HaveOccurred())

		dir1, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
			ResourceId: env.SpaceRootRes,
			Path:       "/dir1",
		})
		Expect(err).ToNot(HaveOccurred())

		file, err = env.CreateTestFile("delrev-file", "orig-blobid", dir1.ID, dir1.SpaceID, 1234)
		Expect(err).ToNot(HaveOccurred())
		fileRef = &provider.Reference{
			ResourceId: env.SpaceRootRes,
			Path:       "/dir1/delrev-file",
		}

		_, err = env.Tree.CreateRevision(env.Ctx, file, rev1)
		Expect(err).ToNot(HaveOccurred())

		file.BlobID = "second-blobid"
		file.Blobsize = 2000
		Expect(file.SetXattrs(file.NodeMetadata(env.Ctx))).To(Succeed())

		_, err = env.Tree.CreateRevision(env.Ctx, file, rev2)
		Expect(err).ToNot(HaveOccurred())

		file.BlobID = "bad-blobid"
		file.Blobsize = 42
		Expect(file.SetXattrs(file.NodeMetadata(env.Ctx))).To(Succeed())
	})

	AfterEach(func() {
		if env != nil {
			env.Cleanup()
		}
	})

	allowDeletePermissions := func() {
		env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything).Unset()
		env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything).Return(&provider.ResourcePermissions{
			Stat:               true,
			RestoreFileVersion: true,
		}, nil)
	}

	It("deletes the revision's own blob, not the node's current blob", func() {
		allowDeletePermissions()
		var deleted []string
		env.Blobstore.On("Delete", mock.Anything).Run(func(args mock.Arguments) {
			deleted = append(deleted, args.Get(0).(*node.Node).BlobID)
		}).Return(nil)

		err := env.Fs.DeleteRevision(env.Ctx, fileRef, file.ID+node.RevisionIDDelimiter+rev1)
		Expect(err).ToNot(HaveOccurred())

		// the deleted revision file is gone, the later revision survives
		_, statErr := os.Stat(env.Lookup.VersionPath(file.SpaceID, file.ID, rev1))
		Expect(os.IsNotExist(statErr)).To(BeTrue())
		_, statErr = os.Stat(env.Lookup.VersionPath(file.SpaceID, file.ID, rev2))
		Expect(statErr).ToNot(HaveOccurred())

		// the node's current content is untouched
		restored, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
		Expect(err).ToNot(HaveOccurred())
		Expect(restored.BlobID).To(Equal("bad-blobid"))
		Expect(restored.Blobsize).To(Equal(int64(42)))

		// only the revision's own blob was deleted
		Expect(deleted).To(Equal([]string{"orig-blobid"}))
	})

	It("is a no-op when the revision does not exist", func() {
		allowDeletePermissions()

		err := env.Fs.DeleteRevision(env.Ctx, fileRef, file.ID+node.RevisionIDDelimiter+"2023-01-01T00:00:00Z")
		Expect(err).ToNot(HaveOccurred())

		restored, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
		Expect(err).ToNot(HaveOccurred())
		Expect(restored.BlobID).To(Equal("bad-blobid"))
		_, statErr := os.Stat(env.Lookup.VersionPath(file.SpaceID, file.ID, rev1))
		Expect(statErr).ToNot(HaveOccurred())
		_, statErr = os.Stat(env.Lookup.VersionPath(file.SpaceID, file.ID, rev2))
		Expect(statErr).ToNot(HaveOccurred())
	})

	It("does not unmark a stuck node when deleting an older revision", func() {
		allowDeletePermissions()
		env.Blobstore.On("Delete", mock.Anything).Return(nil)

		Expect(file.SetXattr(env.Ctx, prefixes.StatusPrefix, []byte(node.ProcessingStatus+"upload-1"))).To(Succeed())
		Expect(file.IsProcessing(env.Ctx)).To(BeTrue())

		err := env.Fs.DeleteRevision(env.Ctx, fileRef, file.ID+node.RevisionIDDelimiter+rev1)
		Expect(err).ToNot(HaveOccurred())

		restored, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
		Expect(err).ToNot(HaveOccurred())
		Expect(restored.BlobID).To(Equal("bad-blobid"))
		Expect(restored.IsProcessing(env.Ctx)).To(BeTrue())
		_, statErr := os.Stat(env.Lookup.VersionPath(file.SpaceID, file.ID, rev2))
		Expect(statErr).ToNot(HaveOccurred())
	})
})

var _ = Describe("a revision deleted by another process", func() {
	var (
		env     *helpers.DecomposedTestEnv
		file    *node.Node
		fileRef *provider.Reference
	)

	// the 2024-01-01 revision captures "orig-blobid", the 2024-06-01 revision
	// captures "second-blobid", and the node holds "current-blobid"
	const (
		rev1 = "2024-01-01T00:00:00Z"
		rev2 = "2024-06-01T00:00:00Z"
	)

	BeforeEach(func() {
		var err error
		env, err = helpers.NewTestEnv(nil)
		Expect(err).ToNot(HaveOccurred())

		dir1, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
			ResourceId: env.SpaceRootRes,
			Path:       "/dir1",
		})
		Expect(err).ToNot(HaveOccurred())

		file, err = env.CreateTestFile("stalerev-file", "orig-blobid", dir1.ID, dir1.SpaceID, 1234)
		Expect(err).ToNot(HaveOccurred())
		fileRef = &provider.Reference{
			ResourceId: env.SpaceRootRes,
			Path:       "/dir1/stalerev-file",
		}

		_, err = env.Tree.CreateRevision(env.Ctx, file, rev1)
		Expect(err).ToNot(HaveOccurred())

		file.BlobID = "second-blobid"
		file.Blobsize = 2000
		Expect(file.SetXattrs(file.NodeMetadata(env.Ctx))).To(Succeed())

		_, err = env.Tree.CreateRevision(env.Ctx, file, rev2)
		Expect(err).ToNot(HaveOccurred())

		file.BlobID = "current-blobid"
		file.Blobsize = 3000
		Expect(file.SetXattrs(file.NodeMetadata(env.Ctx))).To(Succeed())

		env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything).Unset()
		env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything).Return(&provider.ResourcePermissions{
			Stat:                 true,
			ListFileVersions:     true,
			InitiateFileDownload: true,
			RestoreFileVersion:   true,
		}, nil)

		// Delete rev1 the way another process does, e.g. `opencloud storage-users
		// revisions cleanup`: its files are gone, but this process's metadata cache
		// still has its entry, from reading it before (as listing the versions does).
		revNode := node.NewBaseNode(file.SpaceID, file.ID+node.RevisionIDDelimiter+rev1, env.Lookup)
		_, err = env.Lookup.MetadataBackend().All(env.Ctx, revNode)
		Expect(err).ToNot(HaveOccurred())
		Expect(os.Remove(revNode.InternalPath())).To(Succeed())
		Expect(os.Remove(env.Lookup.MetadataBackend().MetadataPath(revNode))).To(Succeed())
	})

	AfterEach(func() {
		if env != nil {
			env.Cleanup()
		}
	})

	revisionFiles := func() []string {
		paths, err := filepath.Glob(env.Lookup.VersionPath(file.SpaceID, file.ID, "*"))
		Expect(err).ToNot(HaveOccurred())
		var revisions []string
		for _, p := range paths {
			if !strings.HasSuffix(p, ".mpk") && !strings.HasSuffix(p, ".mlock") {
				revisions = append(revisions, filepath.Base(p))
			}
		}
		return revisions
	}

	It("is not restored, and the node keeps its content", func() {
		_, err := env.Fs.RestoreRevision(env.Ctx, fileRef, file.ID+node.RevisionIDDelimiter+rev1)
		_, notFound := err.(errtypes.IsNotFound)
		Expect(notFound).To(BeTrue(), "expected a not found error, got %v", err)

		// the node still points to its own blob, not to the deleted revision's
		restored, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
		Expect(err).ToNot(HaveOccurred())
		Expect(restored.BlobID).To(Equal("current-blobid"))
		Expect(restored.Blobsize).To(Equal(int64(3000)))

		// and the failed restore left no revision of the current content behind
		Expect(revisionFiles()).To(ConsistOf(filepath.Base(env.Lookup.VersionPath(file.SpaceID, file.ID, rev2))))
	})

	It("is not downloaded", func() {
		env.Blobstore.On("Download", mock.Anything).Return(nil, errors.New("the blob was deleted")).Maybe()

		_, _, err := env.Fs.DownloadRevision(env.Ctx, fileRef, file.ID+node.RevisionIDDelimiter+rev1,
			func(*provider.ResourceInfo) bool { return true })
		_, notFound := err.(errtypes.IsNotFound)
		Expect(notFound).To(BeTrue(), "expected a not found error, got %v", err)
	})
})

var _ = Describe("RestoreRevision", func() {
	var env *helpers.DecomposedTestEnv

	BeforeEach(func() {
		var err error
		env, err = helpers.NewTestEnv(nil)
		Expect(err).ToNot(HaveOccurred())
	})

	AfterEach(func() {
		if env != nil {
			env.Cleanup()
		}
	})

	// Removing it would let the next writer lock a new lock file, while whoever waited for
	// the lock of the restore locks the removed one: both would change the node at once,
	// see https://github.com/opencloud-eu/opencloud/issues/1793
	It("keeps the lock file of the node", func() {
		fileRef := &provider.Reference{ResourceId: env.SpaceRootRes, Path: "/dir1/file1"}
		n, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
		Expect(err).ToNot(HaveOccurred())
		_, err = env.Tree.CreateRevision(env.Ctx, n, "2024-01-01T00:00:00Z")
		Expect(err).ToNot(HaveOccurred())
		env.Blobstore.On("Delete", mock.Anything).Return(nil).Maybe()

		_, err = env.Fs.RestoreRevision(env.Ctx, fileRef, n.ID+node.RevisionIDDelimiter+"2024-01-01T00:00:00Z")
		Expect(err).ToNot(HaveOccurred())

		Expect(env.Lookup.MetadataBackend().LockfilePath(n)).To(BeAnExistingFile())
	})

	// https://github.com/opencloud-eu/reva/issues/1154
	It("leaves no revision of the current content behind when the size of the revision can't be read", func() {
		fileRef := &provider.Reference{ResourceId: env.SpaceRootRes, Path: "/dir1/file1"}
		n, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
		Expect(err).ToNot(HaveOccurred())
		const rev = "2024-01-01T00:00:00Z"
		_, err = env.Tree.CreateRevision(env.Ctx, n, rev)
		Expect(err).ToNot(HaveOccurred())
		revNode := node.NewBaseNode(n.SpaceID, n.ID+node.RevisionIDDelimiter+rev, env.Lookup)
		Expect(env.Lookup.MetadataBackend().Remove(env.Ctx, revNode, prefixes.BlobsizeAttr)).To(Succeed())

		_, err = env.Fs.RestoreRevision(env.Ctx, fileRef, revNode.ID)
		Expect(err).To(HaveOccurred())

		paths, err := filepath.Glob(env.Lookup.VersionPath(n.SpaceID, n.ID, "*"))
		Expect(err).ToNot(HaveOccurred())
		var revisions []string
		for _, p := range paths {
			if !strings.HasSuffix(p, ".mpk") && !strings.HasSuffix(p, ".mlock") {
				revisions = append(revisions, filepath.Base(p))
			}
		}
		Expect(revisions).To(ConsistOf(filepath.Base(revNode.InternalPath())))
	})

	Context("when the tree fails to restore the revision", func() {
		const rev = "2024-01-01T00:00:00Z"
		var (
			fileRef *provider.Reference
			n       *node.Node
			revNode *node.BaseNode
			logs    *bytes.Buffer
			ctx     context.Context
		)

		BeforeEach(func() {
			fileRef = &provider.Reference{ResourceId: env.SpaceRootRes, Path: "/dir1/file1"}
			var err error
			n, err = env.Lookup.NodeFromResource(env.Ctx, fileRef)
			Expect(err).ToNot(HaveOccurred())
			_, err = env.Tree.CreateRevision(env.Ctx, n, rev)
			Expect(err).ToNot(HaveOccurred())
			revNode = node.NewBaseNode(n.SpaceID, n.ID+node.RevisionIDDelimiter+rev, env.Lookup)
			// the content the restore brings back
			Expect(env.Lookup.MetadataBackend().Set(env.Ctx, revNode, prefixes.BlobIDAttr, []byte("restored-blobid"))).To(Succeed())

			logs = &bytes.Buffer{}
			logger := zerolog.New(logs)
			ctx = appctx.WithLogger(env.Ctx, &logger)
		})

		// the revision of the current content, named after the mtime of the content
		newRevision := func() *node.BaseNode {
			mtime, err := n.GetMTime(env.Ctx)
			Expect(err).ToNot(HaveOccurred())
			return node.NewBaseNode(n.SpaceID, n.ID+node.RevisionIDDelimiter+mtime.UTC().Format(time.RFC3339Nano), env.Lookup)
		}

		It("removes the revision of the current content when the content wasn't replaced", func() {
			DeferCleanup(env.Fs.SetTreeForTest(&failingRestoreTree{Tree: env.Tree}))
			created := newRevision()

			_, err := env.Fs.RestoreRevision(ctx, fileRef, revNode.ID)
			Expect(err).To(MatchError(errRestoreFailed))

			Expect(created.InternalPath()).ToNot(BeAnExistingFile())
			Expect(env.Lookup.MetadataBackend().MetadataPath(created)).ToNot(BeAnExistingFile())
			Expect(revNode.InternalPath()).To(BeAnExistingFile())
			Expect(logs.String()).ToNot(ContainSubstring(`"level":"error"`))
		})

		It("gives a revision with the name of the one of the current content its name back", func() {
			DeferCleanup(env.Fs.SetTreeForTest(&failingRestoreTree{Tree: env.Tree}))
			created := newRevision()
			// e.g. from an upload with the same mtime as the content before it
			mtime, err := n.GetMTime(env.Ctx)
			Expect(err).ToNot(HaveOccurred())
			_, err = env.Tree.CreateRevision(env.Ctx, n, mtime.UTC().Format(time.RFC3339Nano))
			Expect(err).ToNot(HaveOccurred())
			Expect(env.Lookup.MetadataBackend().Set(env.Ctx, created, prefixes.BlobIDAttr, []byte("same-mtime-blobid"))).To(Succeed())

			_, err = env.Fs.RestoreRevision(ctx, fileRef, revNode.ID)
			Expect(err).To(MatchError(errRestoreFailed))

			blobID, err := env.Lookup.MetadataBackend().Get(env.Ctx, created, prefixes.BlobIDAttr)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(blobID)).To(Equal("same-mtime-blobid"))
			renamed := node.NewBaseNode(n.SpaceID, created.ID+".1", env.Lookup)
			Expect(renamed.InternalPath()).ToNot(BeAnExistingFile())
			Expect(env.Lookup.MetadataBackend().MetadataPath(renamed)).ToNot(BeAnExistingFile())
			Expect(logs.String()).ToNot(ContainSubstring(`"level":"error"`))
		})

		It("keeps the revision of the replaced content, marked for the revision cleanup, when the content was replaced", func() {
			DeferCleanup(env.Fs.SetTreeForTest(&failingRestoreTree{Tree: env.Tree, afterRestore: true}))
			created := newRevision()

			_, err := env.Fs.RestoreRevision(ctx, fileRef, revNode.ID)
			Expect(err).To(MatchError(errRestoreFailed))

			Expect(created.InternalPath()).To(BeAnExistingFile())
			keep, err := env.Lookup.MetadataBackend().Get(env.Ctx, created, node.KeepAfterRestoreAttr)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(keep)).To(Equal("restored-blobid"))
			Expect(logs.String()).ToNot(ContainSubstring(`"level":"error"`))
		})
	})

	// e.g. after an upload with the same mtime as the content before it
	Describe("a revision named after the mtime of the current content", func() {
		var (
			fileRef *provider.Reference
			n       *node.Node
			revNode *node.BaseNode
		)
		// a revision CreateRevision renamed to make room for one with the name of revNode
		numbered := func(i int) *node.BaseNode {
			return node.NewBaseNode(n.SpaceID, revNode.ID+"."+strconv.Itoa(i), env.Lookup)
		}
		setBlobID := func(rn *node.BaseNode, id string) {
			Expect(env.Lookup.MetadataBackend().Set(env.Ctx, rn, prefixes.BlobIDAttr, []byte(id))).To(Succeed())
		}
		blobID := func(rn *node.BaseNode) string {
			id, err := env.Lookup.MetadataBackend().Get(env.Ctx, rn, prefixes.BlobIDAttr)
			Expect(err).ToNot(HaveOccurred())
			return string(id)
		}
		// the names of the files of the revisions of n, including their metadata
		revisionFiles := func() []string {
			paths, err := filepath.Glob(env.Lookup.VersionPath(n.SpaceID, n.ID, "*"))
			Expect(err).ToNot(HaveOccurred())
			var names []string
			for _, p := range paths {
				if !strings.HasSuffix(p, ".mlock") {
					names = append(names, filepath.Base(p))
				}
			}
			return names
		}
		filesOf := func(rns ...*node.BaseNode) []string {
			var names []string
			for _, rn := range rns {
				names = append(names, filepath.Base(rn.InternalPath()), filepath.Base(env.Lookup.MetadataBackend().MetadataPath(rn)))
			}
			return names
		}

		// earlier is the number of revisions with the same name before it, which CreateRevision
		// renamed to make room
		setUp := func(earlier int) {
			fileRef = &provider.Reference{ResourceId: env.SpaceRootRes, Path: "/dir1/file1"}
			var err error
			n, err = env.Lookup.NodeFromResource(env.Ctx, fileRef)
			Expect(err).ToNot(HaveOccurred())
			mtime, err := n.GetMTime(env.Ctx)
			Expect(err).ToNot(HaveOccurred())
			rev := mtime.UTC().Format(time.RFC3339Nano)
			revNode = node.NewBaseNode(n.SpaceID, n.ID+node.RevisionIDDelimiter+rev, env.Lookup)
			for i := 0; i <= earlier; i++ {
				_, err = env.Tree.CreateRevision(env.Ctx, n, rev)
				Expect(err).ToNot(HaveOccurred())
			}
			for i := 1; i <= earlier; i++ {
				setBlobID(numbered(i), "earlier-blob-"+strconv.Itoa(i))
			}
			// other content with the same mtime
			setBlobID(revNode, "chosen-blob")
			Expect(env.Lookup.MetadataBackend().Set(env.Ctx, revNode, prefixes.BlobsizeAttr, []byte(strconv.FormatInt(n.Blobsize+100000, 10)))).To(Succeed())
		}

		DescribeTable("is restored",
			func(earlier int) {
				setUp(earlier)
				currentBlobID := n.BlobID
				parent, err := n.Parent(env.Ctx)
				Expect(err).ToNot(HaveOccurred())
				treeSize, err := parent.GetTreeSize(env.Ctx)
				Expect(err).ToNot(HaveOccurred())

				_, err = env.Fs.RestoreRevision(env.Ctx, fileRef, revNode.ID)
				Expect(err).ToNot(HaveOccurred())

				n, err = env.Lookup.NodeFromResource(env.Ctx, fileRef)
				Expect(err).ToNot(HaveOccurred())
				Expect(n.BlobID).To(Equal("chosen-blob"))
				// the revision of the replaced content has the name of the restored one, the
				// earlier ones keep theirs
				Expect(blobID(revNode)).To(Equal(currentBlobID))
				kept := []*node.BaseNode{revNode}
				for i := 1; i <= earlier; i++ {
					Expect(blobID(numbered(i))).To(Equal("earlier-blob-" + strconv.Itoa(i)))
					kept = append(kept, numbered(i))
				}
				Expect(revisionFiles()).To(ConsistOf(filesOf(kept...)))
				parent, err = n.Parent(env.Ctx)
				Expect(err).ToNot(HaveOccurred())
				Expect(parent.GetTreeSize(env.Ctx)).To(Equal(treeSize + 100000))
			},
			Entry("as the only one with that name", 0),
			Entry("after earlier ones with that name", 2),
		)

		It("keeps its name when the restore fails", func() {
			setUp(1)
			DeferCleanup(env.Fs.SetTreeForTest(&failingRestoreTree{Tree: env.Tree}))

			_, err := env.Fs.RestoreRevision(env.Ctx, fileRef, revNode.ID)
			Expect(err).To(MatchError(errRestoreFailed))

			Expect(blobID(revNode)).To(Equal("chosen-blob"))
			Expect(blobID(numbered(1))).To(Equal("earlier-blob-1"))
			Expect(revisionFiles()).To(ConsistOf(filesOf(revNode, numbered(1))))
		})
	})
})

var errRestoreFailed = errors.New("the restore failed")

// failingRestoreTree fails to restore a revision, before it replaced the content of the node, or
// after it, with afterRestore.
type failingRestoreTree struct {
	*tree.Tree
	afterRestore bool
}

func (t *failingRestoreTree) RestoreRevision(ctx context.Context, source, target metadata.MetadataNode, mtime time.Time) error {
	if t.afterRestore {
		if err := t.Tree.RestoreRevision(ctx, source, target, mtime); err != nil {
			return err
		}
	}
	return errRestoreFailed
}

var _ = Describe("a revision of an upload that is still processing", func() {
	var (
		env *helpers.DecomposedTestEnv
		ref *provider.Reference
		key string
	)

	BeforeEach(func() {
		var err error
		env, err = helpers.NewTestEnv(nil)
		Expect(err).ToNot(HaveOccurred())
		env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything).Unset()
		env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything).Return(&provider.ResourcePermissions{
			Stat:                 true,
			InitiateFileUpload:   true,
			InitiateFileDownload: true,
			ListFileVersions:     true,
			RestoreFileVersion:   true,
		}, nil)

		ref = &provider.Reference{ResourceId: env.SpaceRootRes, Path: "/dir1/processing-file"}
		_, err = env.Fs.TouchFile(env.Ctx, ref, false, "")
		Expect(err).ToNot(HaveOccurred())

		// upload-2 overwrites the file while upload-1 is still processing: the revision
		// it keeps of upload-1 points to the blob upload-1 writes once it finished
		_, err = env.Fs.PrepareUpload(env.Ctx, ref, "upload-1", storage.UploadInfo{NodeExisted: false, Size: 10})
		Expect(err).ToNot(HaveOccurred())
		_, err = env.Fs.PrepareUpload(env.Ctx, ref, "upload-2", storage.UploadInfo{NodeExisted: true, Size: 20})
		Expect(err).ToNot(HaveOccurred())

		n, err := env.Lookup.NodeFromResource(env.Ctx, ref)
		Expect(err).ToNot(HaveOccurred())
		revisions, err := env.Tree.ListRevisions(env.Ctx, n)
		Expect(err).ToNot(HaveOccurred())
		Expect(revisions).To(HaveLen(1))
		key = revisions[0].Key
	})

	AfterEach(func() {
		if env != nil {
			env.Cleanup()
		}
	})

	It("is not downloaded before the upload finished processing", func() {
		_, _, err := env.Fs.DownloadRevision(env.Ctx, ref, key, func(*provider.ResourceInfo) bool { return true })
		Expect(err).To(BeAssignableToTypeOf(errtypes.TooEarly("")))
		env.Blobstore.AssertNotCalled(GinkgoT(), "Download", mock.Anything)
	})

	It("is downloaded once the upload finished processing", func() {
		env.Blobstore.On("Upload", mock.Anything, "/staged/upload-1", "").Return(nil)
		Expect(env.Fs.CommitUpload(env.Ctx, ref, "upload-1", storage.UploadSource{Path: "/staged/upload-1"})).To(Succeed())
		env.Blobstore.On("Download", mock.MatchedBy(func(n *node.Node) bool { return n.BlobID == "upload-1" })).
			Return(io.NopCloser(strings.NewReader("content of upload-1")), nil)

		_, reader, err := env.Fs.DownloadRevision(env.Ctx, ref, key, func(*provider.ResourceInfo) bool { return true })
		Expect(err).ToNot(HaveOccurred())
		defer reader.Close()
		Expect(io.ReadAll(reader)).To(Equal([]byte("content of upload-1")))
	})

	// upload-2 finishes first, so the file is no longer in processing, but the revision is
	finishUpload2 := func() {
		env.Blobstore.On("Upload", mock.Anything, "/staged/upload-2", "").Return(nil)
		env.Blobstore.On("Delete", mock.Anything).Return(nil).Maybe()
		Expect(env.Fs.CommitUpload(env.Ctx, ref, "upload-2", storage.UploadSource{Path: "/staged/upload-2"})).To(Succeed())
		Expect(env.Fs.MarkProcessing(env.Ctx, ref, false, "upload-2")).To(Succeed())
	}

	It("is not restored before the upload finished processing", func() {
		finishUpload2()

		_, err := env.Fs.RestoreRevision(env.Ctx, ref, key)
		Expect(err).To(BeAssignableToTypeOf(errtypes.TooEarly("")))

		// the file keeps the content of upload-2, the revision stays for upload-1
		n, err := env.Lookup.NodeFromResource(env.Ctx, ref)
		Expect(err).ToNot(HaveOccurred())
		Expect(n.BlobID).To(Equal("upload-2"))
		revisions, err := env.Tree.ListRevisions(env.Ctx, n)
		Expect(err).ToNot(HaveOccurred())
		Expect(revisions).To(HaveLen(1))
		Expect(revisions[0].Key).To(Equal(key))
	})

	It("is restored once the upload finished processing", func() {
		finishUpload2()
		env.Blobstore.On("Upload", mock.Anything, "/staged/upload-1", "").Return(nil)
		Expect(env.Fs.CommitUpload(env.Ctx, ref, "upload-1", storage.UploadSource{Path: "/staged/upload-1"})).To(Succeed())

		_, err := env.Fs.RestoreRevision(env.Ctx, ref, key)
		Expect(err).ToNot(HaveOccurred())

		n, err := env.Lookup.NodeFromResource(env.Ctx, ref)
		Expect(err).ToNot(HaveOccurred())
		Expect(n.BlobID).To(Equal("upload-1"))
	})
})
