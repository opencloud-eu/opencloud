package tree_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/pkg/xattr"
	"github.com/stretchr/testify/mock"

	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/blobstore"
	helpers "github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/testhelpers"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/usermapper"
)

var _ = Describe("Restoring revisions", func() {
	var (
		renv *helpers.TestEnv
	)

	BeforeEach(func() {
		var err error
		renv, err = helpers.NewTestEnv(map[string]any{"watch_fs": false})
		Expect(err).ToNot(HaveOccurred())
	})

	AfterEach(func() {
		if renv != nil {
			renv.Cleanup()
		}
	})

	// createFile creates a file in the space root with the given content
	createFile := func(name string, content []byte) *node.Node {
		n, err := renv.CreateTestFile(name, "blobid-"+name, renv.SpaceRootRes.OpaqueId, renv.SpaceRootRes.SpaceId, int64(len(content)))
		Expect(err).ToNot(HaveOccurred())
		Expect(os.WriteFile(n.InternalPath(), content, 0600)).To(Succeed())
		return n
	}

	// createRevision stores the current content of n as a revision and returns the revision node
	createRevision := func(n *node.Node, version string) metadata.MetadataNode {
		_, err := renv.Tree.CreateRevision(renv.Ctx, n, version)
		Expect(err).ToNot(HaveOccurred())
		return node.NewBaseNode(n.SpaceID, n.ID+node.RevisionIDDelimiter+version, renv.Lookup)
	}

	tmpDirEntries := func() []os.DirEntry {
		entries, _ := os.ReadDir(filepath.Join(renv.Lookup.InternalSpaceRoot(renv.SpaceRootRes.SpaceId), blobstore.TMPDir))
		return entries
	}

	// https://github.com/opencloud-eu/reva/issues/1154
	Describe("CreateRevision", func() {
		It("leaves no revision behind when it fails, also when retried", func() {
			n := createFile("file.txt", []byte("content"))
			// reading the content fails with a directory in place of the file
			Expect(os.Remove(n.InternalPath())).To(Succeed())
			Expect(os.Mkdir(n.InternalPath(), 0700)).To(Succeed())
			version := "2020-01-01T00:00:00Z"
			rev := node.NewBaseNode(n.SpaceID, n.ID+node.RevisionIDDelimiter+version, renv.Lookup)

			for range 2 {
				_, err := renv.Tree.CreateRevision(renv.Ctx, n, version)
				Expect(err).To(HaveOccurred())

				Expect(rev.InternalPath()).ToNot(BeAnExistingFile())
				Expect(renv.Tree.ListRevisions(renv.Ctx, n)).To(BeEmpty())
			}
		})
	})

	Describe("RestoreRevision", func() {
		It("restores the content and the blob metadata of the revision", func() {
			n := createFile("file.txt", []byte("old content"))
			rev := createRevision(n, "2020-01-01T00:00:00Z")
			Expect(os.WriteFile(n.InternalPath(), []byte("new content, longer"), 0600)).To(Succeed())
			Expect(renv.Lookup.MetadataBackend().Set(renv.Ctx, n, prefixes.BlobsizeAttr, []byte("19"))).To(Succeed())

			Expect(renv.Tree.RestoreRevision(renv.Ctx, rev, n, time.Now())).To(Succeed())

			Expect(os.ReadFile(n.InternalPath())).To(Equal([]byte("old content")))
			blobsize, err := renv.Lookup.MetadataBackend().GetInt64(renv.Ctx, n, prefixes.BlobsizeAttr)
			Expect(err).ToNot(HaveOccurred())
			Expect(blobsize).To(Equal(int64(len("old content"))))
			// the node metadata survives the restore
			id, err := renv.Lookup.MetadataBackend().Get(renv.Ctx, n, prefixes.IDAttr)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(id)).To(Equal(n.ID))
			Expect(tmpDirEntries()).To(BeEmpty())
		})

		It("keeps the xattrs and the mode of the target", func() {
			n := createFile("file.txt", []byte("old content"))
			rev := createRevision(n, "2020-01-01T00:00:00Z")
			Expect(os.WriteFile(n.InternalPath(), []byte("new content"), 0600)).To(Succeed())
			Expect(xattr.Set(n.InternalPath(), "user.custom", []byte("value"))).To(Succeed())
			Expect(os.Chmod(n.InternalPath(), 0640|os.ModeSetgid)).To(Succeed())

			Expect(renv.Tree.RestoreRevision(renv.Ctx, rev, n, time.Now())).To(Succeed())

			Expect(os.ReadFile(n.InternalPath())).To(Equal([]byte("old content")))
			Expect(xattr.Get(n.InternalPath(), "user.custom")).To(Equal([]byte("value")))
			fi, err := os.Stat(n.InternalPath())
			Expect(err).ToNot(HaveOccurred())
			Expect(fi.Mode() & (os.ModePerm | os.ModeSetgid)).To(Equal(0640 | os.ModeSetgid))
		})

		// The id cache can still map the node to its path after a symlink was renamed over it.
		It("refuses to restore a target that was replaced by a symlink", func() {
			n := createFile("file.txt", []byte("old content"))
			rev := createRevision(n, "2020-01-01T00:00:00Z")
			outside := filepath.Join(GinkgoT().TempDir(), "outside.txt")
			Expect(os.WriteFile(outside, []byte("outside"), 0600)).To(Succeed())
			Expect(os.Chmod(outside, 0640|os.ModeSetgid)).To(Succeed())
			Expect(xattr.Set(outside, "user.outside", []byte("value"))).To(Succeed())
			link := n.InternalPath() + ".link"
			Expect(os.Symlink(outside, link)).To(Succeed())
			Expect(os.Rename(link, n.InternalPath())).To(Succeed())

			Expect(renv.Tree.RestoreRevision(renv.Ctx, rev, n, time.Now())).To(MatchError(ContainSubstring("symlink")))

			// the symlink is left in place, nothing was written through it
			target, err := os.Readlink(n.InternalPath())
			Expect(err).ToNot(HaveOccurred())
			Expect(target).To(Equal(outside))
			Expect(os.ReadFile(outside)).To(Equal([]byte("outside")))
			Expect(tmpDirEntries()).To(BeEmpty())
		})

		It("refuses to restore a target that is not a regular file", func() {
			n := createFile("file.txt", []byte("old content"))
			rev := createRevision(n, "2020-01-01T00:00:00Z")
			Expect(os.Remove(n.InternalPath())).To(Succeed())
			Expect(syscall.Mkfifo(n.InternalPath(), 0600)).To(Succeed())

			Expect(renv.Tree.RestoreRevision(renv.Ctx, rev, n, time.Now())).To(MatchError(ContainSubstring("not a regular file")))

			fi, err := os.Lstat(n.InternalPath())
			Expect(err).ToNot(HaveOccurred())
			Expect(fi.Mode().Type()).To(Equal(os.ModeNamedPipe))
			Expect(tmpDirEntries()).To(BeEmpty())
		})

		// an ACL in the format of the system.posix_acl_* xattrs (version 2, then tag, permissions
		// and id of each entry): the owner rw, the user 12345 rwx, the owning group nothing, the
		// mask rwx, others nothing. The group bits of the mode are then the mask, rwx.
		posixACL := func() []byte {
			acl := []byte{2, 0, 0, 0}
			for _, e := range []struct {
				tag, perm uint16
				id        uint32
			}{{0x01, 6, 0xffffffff}, {0x02, 7, 12345}, {0x04, 0, 0xffffffff}, {0x10, 7, 0xffffffff}, {0x20, 0, 0xffffffff}} {
				acl = binary.LittleEndian.AppendUint16(acl, e.tag)
				acl = binary.LittleEndian.AppendUint16(acl, e.perm)
				acl = binary.LittleEndian.AppendUint32(acl, e.id)
			}
			return acl
		}
		setACL := func(path, name string) {
			err := xattr.Set(path, name, posixACL())
			if errors.Is(err, syscall.ENOTSUP) {
				Skip("the file system doesn't support POSIX ACLs")
			}
			Expect(err).ToNot(HaveOccurred())
		}

		It("keeps the POSIX ACL of the target", func() {
			n := createFile("file.txt", []byte("old content"))
			rev := createRevision(n, "2020-01-01T00:00:00Z")
			Expect(os.WriteFile(n.InternalPath(), []byte("new content"), 0600)).To(Succeed())
			setACL(n.InternalPath(), "system.posix_acl_access")
			before, err := os.Stat(n.InternalPath())
			Expect(err).ToNot(HaveOccurred())

			Expect(renv.Tree.RestoreRevision(renv.Ctx, rev, n, time.Now())).To(Succeed())

			Expect(os.ReadFile(n.InternalPath())).To(Equal([]byte("old content")))
			Expect(xattr.Get(n.InternalPath(), "system.posix_acl_access")).To(Equal(posixACL()))
			after, err := os.Stat(n.InternalPath())
			Expect(err).ToNot(HaveOccurred())
			Expect(after.Mode()).To(Equal(before.Mode()))
		})

		It("doesn't give the target the default ACL of the tmp dir", func() {
			n := createFile("file.txt", []byte("old content"))
			rev := createRevision(n, "2020-01-01T00:00:00Z")
			Expect(os.WriteFile(n.InternalPath(), []byte("new content"), 0600)).To(Succeed())
			tmpDir := filepath.Join(renv.Lookup.InternalSpaceRoot(renv.SpaceRootRes.SpaceId), blobstore.TMPDir)
			Expect(os.MkdirAll(tmpDir, 0700)).To(Succeed())
			setACL(tmpDir, "system.posix_acl_default")
			// group bits that would let the inherited entry of the user 12345 through
			Expect(os.Chmod(n.InternalPath(), 0750)).To(Succeed())
			before, err := os.Stat(n.InternalPath())
			Expect(err).ToNot(HaveOccurred())

			Expect(renv.Tree.RestoreRevision(renv.Ctx, rev, n, time.Now())).To(Succeed())

			Expect(os.ReadFile(n.InternalPath())).To(Equal([]byte("old content")))
			_, err = xattr.Get(n.InternalPath(), "system.posix_acl_access")
			Expect(metadata.IsAttrUnset(err)).To(BeTrue(), "unexpected ACL or error: %v", err)
			after, err := os.Stat(n.InternalPath())
			Expect(err).ToNot(HaveOccurred())
			Expect(after.Mode()).To(Equal(before.Mode()))
		})

		// fails to set an ACL on the temp file of the restore, as e.g. an NFS server can refuse an
		// ACL with an entry it can't map anymore
		aclRefusedOnTempFile := func(path, name string, value []byte) error {
			if name == "system.posix_acl_access" && strings.Contains(path, string(filepath.Separator)+blobstore.TMPDir+string(filepath.Separator)) {
				return &xattr.Error{Op: "xattr.set", Path: path, Name: name, Err: syscall.EPERM}
			}
			return xattr.Set(path, name, value)
		}
		inode := func(path string) uint64 {
			fi, err := os.Stat(path)
			Expect(err).ToNot(HaveOccurred())
			return fi.Sys().(*syscall.Stat_t).Ino
		}

		It("restores in place where it can't keep the ACL of the target on a new file", func() {
			n := createFile("file.txt", []byte("old content"))
			rev := createRevision(n, "2020-01-01T00:00:00Z")
			Expect(os.WriteFile(n.InternalPath(), []byte("new content, longer"), 0600)).To(Succeed())
			Expect(renv.Lookup.MetadataBackend().Set(renv.Ctx, n, prefixes.BlobsizeAttr, []byte("19"))).To(Succeed())
			setACL(n.InternalPath(), "system.posix_acl_access")
			before, err := os.Stat(n.InternalPath())
			Expect(err).ToNot(HaveOccurred())
			ino := inode(n.InternalPath())
			renv.Tree.SetXattrSetForTest(aclRefusedOnTempFile)
			mtime := time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC)

			Expect(renv.Tree.RestoreRevision(renv.Ctx, rev, n, mtime)).To(Succeed())

			Expect(os.ReadFile(n.InternalPath())).To(Equal([]byte("old content")))
			Expect(inode(n.InternalPath())).To(Equal(ino))
			Expect(xattr.Get(n.InternalPath(), "system.posix_acl_access")).To(Equal(posixACL()))
			after, err := os.Stat(n.InternalPath())
			Expect(err).ToNot(HaveOccurred())
			Expect(after.Mode()).To(Equal(before.Mode()))
			Expect(after.ModTime().Equal(mtime)).To(BeTrue(), "mtime %v", after.ModTime())
			blobsize, err := renv.Lookup.MetadataBackend().GetInt64(renv.Ctx, n, prefixes.BlobsizeAttr)
			Expect(err).ToNot(HaveOccurred())
			Expect(blobsize).To(Equal(int64(len("old content"))))
			Expect(tmpDirEntries()).To(BeEmpty())
		})

		// https://github.com/opencloud-eu/reva/issues/1154: a failed restore in place has already
		// written into the target, so the revision of what it had must stay
		It("keeps the revision of the replaced content when a restore in place fails after writing", func() {
			call := renv.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything, mock.Anything).Return(&provider.ResourcePermissions{
				Stat:               true,
				ListFileVersions:   true,
				RestoreFileVersion: true,
			}, nil)
			DeferCleanup(call.Unset)
			n := createFile("file.txt", []byte("old content"))
			version := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
			rev := createRevision(n, version)
			// the content the restore brings back
			Expect(renv.Lookup.MetadataBackend().Set(renv.Ctx, rev, prefixes.BlobIDAttr, []byte("restored-blobid"))).To(Succeed())
			Expect(os.WriteFile(n.InternalPath(), []byte("new content"), 0600)).To(Succeed())
			setACL(n.InternalPath(), "system.posix_acl_access")
			renv.Tree.SetXattrSetForTest(func(path, name string, value []byte) error {
				err := aclRefusedOnTempFile(path, name, value)
				if err != nil {
					// the restore in place copies the blob metadata of the revision after it wrote its
					// content into the target: with the revision gone, that fails
					_ = os.Remove(rev.InternalPath())
					_ = renv.Lookup.MetadataBackend().InvalidateCache(renv.Ctx, rev)
				}
				return err
			})

			ref := &provider.Reference{ResourceId: &provider.ResourceId{SpaceId: n.SpaceID, OpaqueId: n.ID}}
			_, err := renv.Fs.RestoreRevision(renv.Ctx, ref, n.ID+node.RevisionIDDelimiter+version)
			Expect(err).To(HaveOccurred())

			Expect(os.ReadFile(n.InternalPath())).To(Equal([]byte("old content")))
			revs, err := renv.Tree.ListRevisions(renv.Ctx, n)
			Expect(err).ToNot(HaveOccurred())
			Expect(revs).To(HaveLen(1), "the revision of the replaced content")
			rn := node.NewBaseNode(n.SpaceID, revs[0].Key, renv.Lookup)
			Expect(os.ReadFile(rn.InternalPath())).To(Equal([]byte("new content")))
			// kept by the revision cleanup while the node has the blob id it had: the restore failed
			// before it set the restored one
			keep, err := renv.Lookup.MetadataBackend().Get(renv.Ctx, rn, node.KeepAfterRestoreAttr)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(keep)).To(Equal("blobid-file.txt"))
		})

		It("refuses to restore where it can't keep the ACL of the target, with require_atomic_restore", func() {
			senv, err := helpers.NewTestEnv(map[string]any{"watch_fs": false, "require_atomic_restore": true})
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(senv.Cleanup)
			n, err := senv.CreateTestFile("file.txt", "blobid-file.txt", senv.SpaceRootRes.OpaqueId, senv.SpaceRootRes.SpaceId, 11)
			Expect(err).ToNot(HaveOccurred())
			Expect(os.WriteFile(n.InternalPath(), []byte("old content"), 0600)).To(Succeed())
			_, err = senv.Tree.CreateRevision(senv.Ctx, n, "2020-01-01T00:00:00Z")
			Expect(err).ToNot(HaveOccurred())
			rev := node.NewBaseNode(n.SpaceID, n.ID+node.RevisionIDDelimiter+"2020-01-01T00:00:00Z", senv.Lookup)
			Expect(os.WriteFile(n.InternalPath(), []byte("new content"), 0600)).To(Succeed())
			setACL(n.InternalPath(), "system.posix_acl_access")
			ino := inode(n.InternalPath())
			senv.Tree.SetXattrSetForTest(aclRefusedOnTempFile)

			err = senv.Tree.RestoreRevision(senv.Ctx, rev, n, time.Now())
			Expect(err).To(MatchError(ContainSubstring("require_atomic_restore")))
			Expect(errors.Is(err, syscall.EPERM)).To(BeTrue())

			Expect(os.ReadFile(n.InternalPath())).To(Equal([]byte("new content")))
			Expect(inode(n.InternalPath())).To(Equal(ino))
			Expect(xattr.Get(n.InternalPath(), "system.posix_acl_access")).To(Equal(posixACL()))
			entries, _ := os.ReadDir(filepath.Join(senv.Lookup.InternalSpaceRoot(senv.SpaceRootRes.SpaceId), blobstore.TMPDir))
			Expect(entries).To(BeEmpty())
		})

		It("restores a file whose name is as long as the file system allows", func() {
			n := createFile(strings.Repeat("x", 250), []byte("old content"))
			rev := createRevision(n, "2020-01-01T00:00:00Z")
			Expect(os.WriteFile(n.InternalPath(), []byte("new content"), 0600)).To(Succeed())

			Expect(renv.Tree.RestoreRevision(renv.Ctx, rev, n, time.Now())).To(Succeed())

			Expect(os.ReadFile(n.InternalPath())).To(Equal([]byte("old content")))
			Expect(tmpDirEntries()).To(BeEmpty())
		})

		It("leaves the target untouched when copying the revision fails", func() {
			n := createFile("file.txt", []byte("current content"))
			// a revision that cannot be read: its path is a directory, so reading it fails
			broken := node.NewBaseNode(n.SpaceID, n.ID+node.RevisionIDDelimiter+"2020-01-01T00:00:00Z", renv.Lookup)
			Expect(os.MkdirAll(broken.InternalPath(), 0700)).To(Succeed())

			Expect(renv.Tree.RestoreRevision(renv.Ctx, broken, n, time.Now())).ToNot(Succeed())

			Expect(os.ReadFile(n.InternalPath())).To(Equal([]byte("current content")))
			id, err := renv.Lookup.MetadataBackend().Get(renv.Ctx, n, prefixes.IDAttr)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(id)).To(Equal(n.ID))
			Expect(tmpDirEntries()).To(BeEmpty())
		})

		It("switches to the group of the space, also outside of a request scoped to it", func() {
			// like the rollback of an upload, which runs without the middleware's hooks
			genv, err := helpers.NewTestEnv(map[string]any{"watch_fs": false, "use_space_groups": true})
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(genv.Cleanup)
			um := &recordingMapper{}
			genv.Tree.SetUserMapperForTest(um)

			n, err := genv.CreateTestFile("file.txt", "blobid-file.txt", genv.SpaceRootRes.OpaqueId, genv.SpaceRootRes.SpaceId, 11)
			Expect(err).ToNot(HaveOccurred())
			Expect(os.WriteFile(n.InternalPath(), []byte("old content"), 0600)).To(Succeed())
			_, err = genv.Tree.CreateRevision(genv.Ctx, n, "2020-01-01T00:00:00Z")
			Expect(err).ToNot(HaveOccurred())
			rev := node.NewBaseNode(n.SpaceID, n.ID+node.RevisionIDDelimiter+"2020-01-01T00:00:00Z", genv.Lookup)
			Expect(os.WriteFile(n.InternalPath(), []byte("new content"), 0600)).To(Succeed())

			Expect(genv.Tree.RestoreRevision(genv.Ctx, rev, n, time.Now())).To(Succeed())

			Expect(os.ReadFile(n.InternalPath())).To(Equal([]byte("old content")))
			root, err := os.Stat(genv.Lookup.InternalPath(n.SpaceID, n.SpaceID))
			Expect(err).ToNot(HaveOccurred())
			Expect(um.gids).To(Equal([]int{int(root.Sys().(*syscall.Stat_t).Gid)}))
			Expect(um.unscoped).To(Equal(1))
		})

		It("never lets a concurrent reader see a partially restored file", func() {
			const size = 8 << 20
			contentA := bytes.Repeat([]byte("a"), size)
			contentB := bytes.Repeat([]byte("b"), size)

			n := createFile("big.bin", contentA)
			revA := createRevision(n, "2020-01-01T00:00:00Z")
			Expect(os.WriteFile(n.InternalPath(), contentB, 0600)).To(Succeed())
			revB := createRevision(n, "2020-01-02T00:00:00Z")

			var (
				stop    atomic.Bool
				bad     atomic.Int64
				reads   atomic.Int64
				wg      sync.WaitGroup
				badSize atomic.Int64
			)
			for i := 0; i < 4; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for !stop.Load() {
						f, err := os.Open(n.InternalPath())
						if err != nil {
							continue
						}
						data, err := io.ReadAll(f)
						_ = f.Close()
						if err != nil {
							continue
						}
						reads.Add(1)
						if !bytes.Equal(data, contentA) && !bytes.Equal(data, contentB) {
							bad.Add(1)
							badSize.Store(int64(len(data)))
						}
					}
				}()
			}

			for i := 0; i < 10; i++ {
				rev := revA
				if i%2 == 1 {
					rev = revB
				}
				Expect(renv.Tree.RestoreRevision(renv.Ctx, rev, n, time.Now())).To(Succeed())
			}
			stop.Store(true)
			wg.Wait()

			Expect(reads.Load()).To(BeNumerically(">", 0))
			Expect(bad.Load()).To(BeZero(), "%d of %d reads saw neither the old nor the new content (e.g. %d bytes)", bad.Load(), reads.Load(), badSize.Load())
		})
	})
})

// recordingMapper records the groups the tree switches to, and how often it switches back.
type recordingMapper struct {
	usermapper.NullMapper
	gids     []int
	unscoped int
}

func (m *recordingMapper) ScopeUserByIds(uid, gid int) (func() error, error) {
	m.gids = append(m.gids, gid)
	return func() error { m.unscoped++; return nil }, nil
}
