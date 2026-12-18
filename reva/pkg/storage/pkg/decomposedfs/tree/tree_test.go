// Copyright 2018-2021 CERN
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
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
// granted to it by virtue of its status as an Intergovernmental Organization
// or submit itself to any jurisdiction.

package tree_test

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/google/uuid"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/timemanager"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/lookup"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/permissions"
	helpers "github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/testhelpers"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/tree"
	"github.com/opencloud-eu/opencloud/reva/pkg/store"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/mock"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// renameFailBackend wraps a metadata.Backend and injects a failure on Rename
type renameFailBackend struct{ metadata.Backend }

func (b renameFailBackend) Rename(_, _ metadata.MetadataNode) error {
	return errors.New("injected rename error")
}

var _ = Describe("Tree", func() {
	var (
		env *helpers.DecomposedTestEnv

		t *tree.Tree
	)

	JustBeforeEach(func() {
		var err error
		env, err = helpers.NewTestEnv(nil)
		Expect(err).ToNot(HaveOccurred())
		t = env.Tree
	})

	AfterEach(func() {
		if env != nil {
			env.Cleanup()
		}
	})

	Context("with an existingfile", func() {
		var (
			n            *node.Node
			originalPath = "dir1/file1"
		)

		JustBeforeEach(func() {
			var err error
			n, err = env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
				ResourceId: env.SpaceRootRes,
				Path:       originalPath,
			})
			Expect(err).ToNot(HaveOccurred())
		})

		Describe("Delete", func() {
			Context("when the file was locked", func() {
				JustBeforeEach(func() {
					_, err := os.Stat(n.InternalPath())
					Expect(err).ToNot(HaveOccurred())

					lock := &provider.Lock{
						Type:   provider.LockType_LOCK_TYPE_EXCL,
						User:   env.Owner.Id,
						LockId: uuid.New().String(),
					}
					Expect(n.SetLock(env.Ctx, lock)).To(Succeed())
					Expect(t.Delete(env.Ctx, n)).To(Succeed())

					_, err = os.Stat(n.InternalPath())
					Expect(err).To(HaveOccurred())
				})

				It("also removes the lock file", func() {
					_, err := os.Stat(n.LockFilePaths()[0])
					Expect(err).To(HaveOccurred())
				})
			})

			Context("when the file was not locked", func() {
				JustBeforeEach(func() {
					_, err := os.Stat(n.InternalPath())
					Expect(err).ToNot(HaveOccurred())

					Expect(t.Delete(env.Ctx, n)).To(Succeed())

					_, err = os.Stat(n.InternalPath())
					Expect(err).To(HaveOccurred())
				})

				It("moves the file to the trash", func() {
					trashPath := path.Join(env.Root, "spaces", lookup.Pathify(n.SpaceRoot.ID, 1, 2), "trash", lookup.Pathify(n.ID, 4, 2))
					_, err := os.Stat(trashPath)
					Expect(err).ToNot(HaveOccurred())
				})

				It("removes the file from its original location", func() {
					_, err := os.Stat(n.InternalPath())
					Expect(err).To(HaveOccurred())
				})

				It("sets the trash origin xattr", func() {
					trashPath := path.Join(env.Root, "spaces", lookup.Pathify(n.SpaceRoot.ID, 1, 2), "trash", lookup.Pathify(n.ID, 4, 2))
					resolveTrashPath, err := filepath.EvalSymlinks(trashPath)
					Expect(err).ToNot(HaveOccurred())

					parts := strings.SplitN(resolveTrashPath, "/nodes/", 2)
					trashID := strings.ReplaceAll(parts[1], "/", "")
					trashNode := node.NewBaseNode(n.SpaceID, trashID, env.Lookup)

					attr, err := env.Lookup.MetadataBackend().Get(env.Ctx, trashNode, prefixes.TrashOriginAttr)
					Expect(err).ToNot(HaveOccurred())
					Expect(string(attr)).To(Equal("/dir1/file1"))
				})

				It("does not delete the blob from the blobstore", func() {
					env.Blobstore.AssertNotCalled(GinkgoT(), "Delete", mock.AnythingOfType("*node.Node"))
				})
			})

			Context("when MetadataBackend.Rename fails", func() {
				It("rolls back the trash symlink", func() {
					lu := lookup.New(renameFailBackend{env.Lookup.MetadataBackend()}, env.Options, &timemanager.Manager{})
					failTree := tree.New(lu, env.Blobstore, env.Options, permissions.Permissions{}, store.Create(), &zerolog.Logger{})

					file, err := lu.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       "dir1/file1",
					})
					Expect(err).ToNot(HaveOccurred())

					Expect(failTree.Delete(env.Ctx, file)).To(HaveOccurred())

					trashLink := path.Join(env.Root, "spaces", lookup.Pathify(file.SpaceRoot.ID, 1, 2), "trash", lookup.Pathify(file.ID, 4, 2))
					_, statErr := os.Lstat(trashLink)
					Expect(os.IsNotExist(statErr)).To(BeTrue())

					_, err = os.Stat(file.InternalPath())
					Expect(err).ToNot(HaveOccurred())
				})
			})

			Context("when os.Rename fails", func() {
				It("rolls back the trash symlink", func() {
					oldNode := node.NewBaseNode(n.SpaceID, n.ID, env.Lookup)
					// Pathify moves the first 8 characters into directories, leaving a 231 character
					// name. The messagepack temp file (".<name>.mpk<int64>", at most 255 characters)
					// still fits within NAME_MAX, the trash name ("<name>.T.<RFC3339Nano>") does not.
					n.ID = strings.Repeat("a", 239)
					Expect(os.MkdirAll(filepath.Dir(n.InternalPath()), 0o700)).To(Succeed())
					Expect(os.Rename(oldNode.InternalPath(), n.InternalPath())).To(Succeed())
					Expect(env.Lookup.MetadataBackend().Rename(oldNode, n)).To(Succeed())
					entryPath := filepath.Join(n.ParentPath(), n.Name)
					Expect(os.Remove(entryPath)).To(Succeed())
					Expect(os.Symlink(n.InternalPath(), entryPath)).To(Succeed())

					err := t.Delete(env.Ctx, n)
					var renameErr *os.LinkError
					Expect(errors.As(err, &renameErr)).To(BeTrue())
					Expect(renameErr.Op).To(Equal("rename"))
					Expect(renameErr.Old).To(Equal(n.InternalPath()))
					Expect(errors.Is(err, syscall.ENAMETOOLONG)).To(BeTrue())

					trashLink := path.Join(env.Root, "spaces", lookup.Pathify(n.SpaceRoot.ID, 1, 2), "trash", lookup.Pathify(n.ID, 4, 2))
					_, statErr := os.Lstat(trashLink)
					Expect(os.IsNotExist(statErr)).To(BeTrue())

					_, err = os.Stat(n.InternalPath())
					Expect(err).ToNot(HaveOccurred())
				})
			})

			Context("when os.Remove of the parent entry fails", func() {
				It("rolls back the trash symlink and the node rename", func() {
					entryPath := filepath.Join(n.ParentPath(), n.Name)
					Expect(os.Remove(entryPath)).To(Succeed())
					Expect(os.Mkdir(entryPath, 0o700)).To(Succeed())
					blockerPath := filepath.Join(entryPath, "blocker")
					Expect(os.WriteFile(blockerPath, nil, 0o600)).To(Succeed())

					err := t.Delete(env.Ctx, n)
					var removeErr *os.PathError
					Expect(errors.As(err, &removeErr)).To(BeTrue())
					Expect(removeErr.Op).To(Equal("remove"))
					Expect(removeErr.Path).To(Equal(entryPath))

					trashLink := path.Join(env.Root, "spaces", lookup.Pathify(n.SpaceRoot.ID, 1, 2), "trash", lookup.Pathify(n.ID, 4, 2))
					_, statErr := os.Lstat(trashLink)
					Expect(os.IsNotExist(statErr)).To(BeTrue())

					_, err = os.Stat(n.InternalPath())
					Expect(err).ToNot(HaveOccurred())

					Expect(os.Remove(blockerPath)).To(Succeed())
					Expect(os.Remove(entryPath)).To(Succeed())
					Expect(os.Symlink(n.InternalPath(), entryPath)).To(Succeed())
					Expect(t.Delete(env.Ctx, n)).To(Succeed())
				})
			})
		})

		Context("that was deleted", func() {
			var (
				trashPath string
			)

			JustBeforeEach(func() {
				env.Blobstore.On("Delete", mock.AnythingOfType("*node.Node")).Return(nil)
				trashPath = path.Join(env.Root, "spaces", lookup.Pathify(n.SpaceRoot.ID, 1, 2), "trash", lookup.Pathify(n.ID, 4, 2))
				Expect(t.Delete(env.Ctx, n)).To(Succeed())
			})

			Describe("PurgeRecycleItemFunc", func() {
				JustBeforeEach(func() {
					_, err := os.Stat(trashPath)
					Expect(err).ToNot(HaveOccurred())

					_, purgeFunc, err := t.PurgeRecycleItemFunc(env.Ctx, n.SpaceRoot.ID, n.ID, "")
					Expect(err).ToNot(HaveOccurred())
					Expect(purgeFunc()).To(Succeed())
				})

				It("removes the file from the trash", func() {
					_, err := os.Stat(trashPath)
					Expect(err).To(HaveOccurred())
				})

				It("deletes the blob from the blobstore", func() {
					env.Blobstore.AssertCalled(GinkgoT(), "Delete", mock.AnythingOfType("*node.Node"))
				})
			})

			Describe("RestoreRecycleItemFunc", func() {
				JustBeforeEach(func() {
					_, err := os.Stat(trashPath)
					Expect(err).ToNot(HaveOccurred())
					_, err = os.Stat(n.InternalPath())
					Expect(err).To(HaveOccurred())
				})

				It("restores the file to its original location if the targetPath is empty", func() {
					_, _, restoreFunc, err := t.RestoreRecycleItemFunc(env.Ctx, n.SpaceRoot.ID, n.ID, "", nil)
					Expect(err).ToNot(HaveOccurred())

					restoredNode, err := restoreFunc()
					Expect(err).ToNot(HaveOccurred())
					Expect(restoredNode).ToNot(BeNil())
					Expect(restoredNode.Exists).To(BeTrue())
					Expect(restoredNode.SpaceID).To(Equal(n.SpaceID))
					Expect(restoredNode.ID).To(Equal(n.ID))
					Expect(restoredNode.ParentID).To(Equal(n.ParentID))

					originalNode, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       originalPath,
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(originalNode.Exists).To(BeTrue())
				})

				It("restores files to different locations", func() {
					ref := &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       "dir1/newLocation",
					}
					dest, err := env.Lookup.NodeFromResource(env.Ctx, ref)
					Expect(err).ToNot(HaveOccurred())

					_, _, restoreFunc, err := t.RestoreRecycleItemFunc(env.Ctx, n.SpaceRoot.ID, n.ID, "", dest)
					Expect(err).ToNot(HaveOccurred())

					restoredNode, err := restoreFunc()
					Expect(err).ToNot(HaveOccurred())
					Expect(restoredNode).ToNot(BeNil())
					Expect(restoredNode.Exists).To(BeTrue())
					Expect(restoredNode.SpaceID).To(Equal(dest.SpaceID))
					Expect(restoredNode.ID).To(Equal(n.ID))
					Expect(restoredNode.ParentID).To(Equal(dest.ParentID))

					newNode, err := env.Lookup.NodeFromResource(env.Ctx, ref)
					Expect(err).ToNot(HaveOccurred())
					Expect(newNode.Exists).To(BeTrue())

					ref.Path = originalPath
					originalNode, err := env.Lookup.NodeFromResource(env.Ctx, ref)
					Expect(err).ToNot(HaveOccurred())
					Expect(originalNode.Exists).To(BeFalse())
				})

				It("removes the file from the trash", func() {
					_, _, restoreFunc, err := t.RestoreRecycleItemFunc(env.Ctx, n.SpaceRoot.ID, n.ID, "", nil)
					Expect(err).ToNot(HaveOccurred())

					restoredNode, err := restoreFunc()
					Expect(err).ToNot(HaveOccurred())
					Expect(restoredNode).ToNot(BeNil())
					Expect(restoredNode.Exists).To(BeTrue())
					Expect(restoredNode.SpaceID).To(Equal(n.SpaceID))
					Expect(restoredNode.ID).To(Equal(n.ID))
					Expect(restoredNode.ParentID).To(Equal(n.ParentID))

					_, err = os.Stat(trashPath)
					Expect(err).To(HaveOccurred())
				})
			})
		})
	})

	Context("with an empty directory", func() {
		var (
			n *node.Node
		)

		JustBeforeEach(func() {
			var err error
			n, err = env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
				ResourceId: env.SpaceRootRes,
				Path:       "emptydir",
			})
			Expect(err).ToNot(HaveOccurred())
		})

		Describe("InitNewNode", func() {
			newNode := func() *node.Node {
				nn, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
					ResourceId: env.SpaceRootRes,
					Path:       "emptydir/newFile",
				})
				Expect(err).ToNot(HaveOccurred())
				nn.ID = uuid.New().String()
				return nn
			}
			nameLink := func(nn *node.Node) string { return filepath.Join(nn.ParentPath(), nn.Name) }
			// the lock files stay on disk (https://github.com/opencloud-eu/opencloud/issues/1793),
			// so check that the lock can be taken again instead
			lockReleased := func(nn *node.Node) {
				locked := make(chan error, 1)
				go func() {
					unlock, err := env.Lookup.MetadataBackend().Lock(node.NewBaseNode(nn.SpaceID, nn.ID, env.Lookup))
					if err == nil {
						err = unlock()
					}
					locked <- err
				}()
				Eventually(locked).Should(Receive(BeNil()))
			}

			It("creates the node file and links the name to it", func() {
				nn := newNode()

				unlock, err := t.InitNewNode(env.Ctx, nn, 0)
				Expect(err).ToNot(HaveOccurred())
				Expect(unlock()).To(Succeed())

				Expect(nn.InternalPath()).To(BeAnExistingFile())
				target, err := os.Readlink(nameLink(nn))
				Expect(err).ToNot(HaveOccurred())
				Expect(target).To(HaveSuffix(lookup.Pathify(nn.ID, 4, 2)))
			})

			Context("when another upload took the name", func() {
				It("removes its own node file, keeps the other's link and releases the lock", func() {
					winner := newNode()
					unlock, err := t.InitNewNode(env.Ctx, winner, 0)
					Expect(err).ToNot(HaveOccurred())
					Expect(unlock()).To(Succeed())

					// resolving the name now finds the winner, so race it with the same parent and name
					loser := node.New(winner.SpaceID, uuid.New().String(), winner.ParentID, winner.Name, 0, "", provider.ResourceType_RESOURCE_TYPE_FILE, nil, env.Lookup)
					loser.SpaceRoot = winner.SpaceRoot
					unlock, err = t.InitNewNode(env.Ctx, loser, 0)
					Expect(err).To(BeAssignableToTypeOf(errtypes.AlreadyExists("")))
					Expect(unlock).To(BeNil())

					Expect(loser.InternalPath()).ToNot(BeAnExistingFile())
					lockReleased(loser)
					Expect(winner.InternalPath()).To(BeAnExistingFile())
					target, err := os.Readlink(nameLink(winner))
					Expect(err).ToNot(HaveOccurred())
					Expect(target).To(HaveSuffix(lookup.Pathify(winner.ID, 4, 2)))
				})
			})

			Context("when the quota is exceeded", func() {
				originalCheckQuota := node.CheckQuota

				BeforeEach(func() {
					node.CheckQuota = func(context.Context, *node.Node, bool, uint64, uint64) (bool, error) {
						return false, errtypes.InsufficientStorage("quota exceeded")
					}
				})
				AfterEach(func() {
					node.CheckQuota = originalCheckQuota
				})

				It("removes its node file, links nothing and releases the lock", func() {
					nn := newNode()

					unlock, err := t.InitNewNode(env.Ctx, nn, 1)
					Expect(err).To(BeAssignableToTypeOf(errtypes.InsufficientStorage("")))
					Expect(unlock).To(BeNil())

					Expect(nn.InternalPath()).ToNot(BeAnExistingFile())
					lockReleased(nn)
					_, err = os.Lstat(nameLink(nn))
					Expect(os.IsNotExist(err)).To(BeTrue())
				})
			})
		})

		Describe("TouchFile", func() {
			It("creates a file inside", func() {
				ref := &provider.Reference{
					ResourceId: env.SpaceRootRes,
					Path:       "emptydir/newFile",
				}
				fileToBeCreated, err := env.Lookup.NodeFromResource(env.Ctx, ref)
				Expect(err).ToNot(HaveOccurred())
				Expect(fileToBeCreated.Exists).To(BeFalse())

				err = t.TouchFile(env.Ctx, fileToBeCreated, false, "")
				Expect(err).ToNot(HaveOccurred())

				existingFile, err := env.Lookup.NodeFromResource(env.Ctx, ref)
				Expect(err).ToNot(HaveOccurred())
				Expect(existingFile.Exists).To(BeTrue())
			})

			// not the etag: it also follows the dir's own mtime, which the child link changes
			parentTMTime := func() string {
				dir, err := env.Lookup.NodeFromID(env.Ctx, &provider.ResourceId{SpaceId: n.SpaceID, OpaqueId: n.ID})
				Expect(err).ToNot(HaveOccurred())
				tmtime, _ := dir.XattrString(env.Ctx, prefixes.TreeMTimeAttr)
				return tmtime
			}

			touch := func(ctx context.Context) {
				fileToBeCreated, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
					ResourceId: env.SpaceRootRes,
					Path:       "emptydir/newFile",
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(t.TouchFile(ctx, fileToBeCreated, false, "")).Error().To(Succeed())
			}

			It("propagates the new file to its parent", func() {
				before := parentTMTime()

				touch(env.Ctx)

				Expect(parentTMTime()).ToNot(Equal(before))
			})

			It("does not propagate when the context asks it not to", func() {
				before := parentTMTime()

				touch(storage.ContextSkipTouchPropagation(env.Ctx))

				Expect(parentTMTime()).To(Equal(before))
			})
		})

		Context("that was deleted", func() {
			var (
				trashPath string
			)

			JustBeforeEach(func() {
				trashPath = path.Join(env.Root, "spaces", lookup.Pathify(n.SpaceRoot.ID, 1, 2), "trash", lookup.Pathify(n.ID, 4, 2))
				Expect(t.Delete(env.Ctx, n)).To(Succeed())

				env.Blobstore.On("Delete", mock.Anything).Return(nil)
			})

			Describe("PurgeRecycleItemFunc", func() {
				JustBeforeEach(func() {
					_, err := os.Stat(trashPath)
					Expect(err).ToNot(HaveOccurred())

					_, purgeFunc, err := t.PurgeRecycleItemFunc(env.Ctx, n.SpaceRoot.ID, n.ID, "")
					Expect(err).ToNot(HaveOccurred())
					Expect(purgeFunc()).To(Succeed())
				})

				It("removes the file from the trash", func() {
					_, err := os.Stat(trashPath)
					Expect(err).To(HaveOccurred())
				})
			})
		})
	})

	Describe("Propagate", func() {
		var dir *node.Node

		JustBeforeEach(func() {
			env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything, mock.Anything).Return(&provider.ResourcePermissions{
				CreateContainer: true,
				Stat:            true,
			}, nil)

			// Create test dir
			var err error
			dir, err = env.CreateTestDir("testdir", &provider.Reference{ResourceId: env.SpaceRootRes})
			Expect(err).ToNot(HaveOccurred())
		})

		Describe("with TreeTimeAccounting enabled", func() {
			It("sets the tmtime of the parent", func() {
				file, err := env.CreateTestFile("file1", "", dir.ID, dir.SpaceID, 1)
				Expect(err).ToNot(HaveOccurred())

				perms := node.OwnerPermissions()
				riBefore, err := dir.AsResourceInfo(env.Ctx, perms, []string{}, []string{}, false)
				Expect(err).ToNot(HaveOccurred())

				err = env.Tree.Propagate(env.Ctx, file, 0)
				Expect(err).ToNot(HaveOccurred())

				dir, err := env.Lookup.NodeFromID(env.Ctx, &provider.ResourceId{
					StorageId: dir.SpaceID,
					SpaceId:   dir.SpaceID,
					OpaqueId:  dir.ID,
				})
				Expect(err).ToNot(HaveOccurred())
				riAfter, err := dir.AsResourceInfo(env.Ctx, perms, []string{}, []string{}, false)
				Expect(err).ToNot(HaveOccurred())
				Expect(riAfter.Etag).ToNot(Equal(riBefore.Etag))
			})
		})

		Describe("with TreeSizeAccounting enabled", func() {
			It("calculates the size", func() {
				_, err := env.CreateTestFile("file1", "", dir.ID, dir.SpaceID, 1)
				Expect(err).ToNot(HaveOccurred())

				dir, err := env.Lookup.NodeFromID(env.Ctx, &provider.ResourceId{
					StorageId: dir.SpaceID,
					SpaceId:   dir.SpaceID,
					OpaqueId:  dir.ID,
				})
				Expect(err).ToNot(HaveOccurred())
				size, err := dir.GetTreeSize(env.Ctx)
				Expect(err).ToNot(HaveOccurred())
				Expect(size).To(Equal(uint64(1)))
			})

			It("considers all files", func() {
				_, err := env.CreateTestFile("file1", "", dir.ID, dir.SpaceID, 1)
				Expect(err).ToNot(HaveOccurred())
				_, err = env.CreateTestFile("file2", "", dir.ID, dir.SpaceID, 100)
				Expect(err).ToNot(HaveOccurred())

				dir, err := env.Lookup.NodeFromID(env.Ctx, &provider.ResourceId{
					StorageId: dir.SpaceID,
					SpaceId:   dir.SpaceID,
					OpaqueId:  dir.ID,
				})
				Expect(err).ToNot(HaveOccurred())
				size, err := dir.GetTreeSize(env.Ctx)
				Expect(err).ToNot(HaveOccurred())
				Expect(size).To(Equal(uint64(101)))
			})

			It("adds the size of child directories", func() {
				subdir, err := env.CreateTestDir("testdir/200bytes", &provider.Reference{ResourceId: env.SpaceRootRes})
				Expect(err).ToNot(HaveOccurred())
				err = subdir.SetTreeSize(env.Ctx, uint64(200))
				Expect(err).ToNot(HaveOccurred())
				err = env.Tree.Propagate(env.Ctx, subdir, 200)
				Expect(err).ToNot(HaveOccurred())

				_, err = env.CreateTestFile("file1", "", dir.ID, dir.SpaceID, 1)
				Expect(err).ToNot(HaveOccurred())

				dir, err := env.Lookup.NodeFromID(env.Ctx, &provider.ResourceId{
					StorageId: dir.SpaceID,
					SpaceId:   dir.SpaceID,
					OpaqueId:  dir.ID,
				})
				Expect(err).ToNot(HaveOccurred())
				size, err := dir.GetTreeSize(env.Ctx)
				Expect(err).ToNot(HaveOccurred())
				Expect(size).To(Equal(uint64(201)))
			})

			It("stops at nodes with no propagation flag", func() {
				subdir, err := env.CreateTestDir("testdir/200bytes", &provider.Reference{ResourceId: env.SpaceRootRes})
				Expect(err).ToNot(HaveOccurred())
				err = subdir.SetTreeSize(env.Ctx, uint64(200))
				Expect(err).ToNot(HaveOccurred())
				err = env.Tree.Propagate(env.Ctx, subdir, 200)
				Expect(err).ToNot(HaveOccurred())

				dir, err := env.Lookup.NodeFromID(env.Ctx, &provider.ResourceId{
					StorageId: dir.SpaceID,
					SpaceId:   dir.SpaceID,
					OpaqueId:  dir.ID,
				})
				Expect(err).ToNot(HaveOccurred())
				size, err := dir.GetTreeSize(env.Ctx)
				Expect(size).To(Equal(uint64(200)))
				Expect(err).ToNot(HaveOccurred())

				stopdir, err := env.CreateTestDir("testdir/stophere", &provider.Reference{ResourceId: env.SpaceRootRes})
				Expect(err).ToNot(HaveOccurred())
				err = stopdir.SetXattrString(env.Ctx, prefixes.PropagationAttr, "0")
				Expect(err).ToNot(HaveOccurred())
				otherdir, err := env.CreateTestDir("testdir/stophere/lotsofbytes", &provider.Reference{ResourceId: env.SpaceRootRes})
				Expect(err).ToNot(HaveOccurred())
				err = otherdir.SetTreeSize(env.Ctx, uint64(100000))
				Expect(err).ToNot(HaveOccurred())
				err = env.Tree.Propagate(env.Ctx, otherdir, 100000)
				Expect(err).ToNot(HaveOccurred())

				dir, err = env.Lookup.NodeFromID(env.Ctx, &provider.ResourceId{
					StorageId: dir.SpaceID,
					SpaceId:   dir.SpaceID,
					OpaqueId:  dir.ID,
				})
				Expect(err).ToNot(HaveOccurred())
				size, err = dir.GetTreeSize(env.Ctx)
				Expect(err).ToNot(HaveOccurred())
				Expect(size).To(Equal(uint64(200)))
			})
		})

		Describe("metrics", func() {
			metric := func(name string) float64 {
				v, err := helpers.MetricValue(name, "root", env.Lookup.InternalRoot())
				Expect(err).ToNot(HaveOccurred())
				return v
			}

			It("counts the changes and the directory updates", func() {
				file, err := env.CreateTestFile("file1", "", dir.ID, dir.SpaceID, 1)
				Expect(err).ToNot(HaveOccurred())
				changes := metric("reva_propagation_changes_total")
				updates := metric("reva_propagation_directory_updates_total")

				err = env.Tree.Propagate(env.Ctx, file, 1)
				Expect(err).ToNot(HaveOccurred())

				Expect(metric("reva_propagation_changes_total")).To(Equal(changes + 1))
				// testdir and the space root
				Expect(metric("reva_propagation_directory_updates_total")).To(Equal(updates + 2))
			})

			It("counts the failures", func() {
				file, err := env.CreateTestFile("file1", "", dir.ID, dir.SpaceID, 1)
				Expect(err).ToNot(HaveOccurred())
				failures := metric("reva_propagation_failures_total")
				updates := metric("reva_propagation_directory_updates_total")

				file.ParentID = uuid.New().String()
				err = env.Tree.Propagate(env.Ctx, file, 1)
				Expect(err).To(HaveOccurred())

				Expect(metric("reva_propagation_failures_total")).To(Equal(failures + 1))
				Expect(metric("reva_propagation_directory_updates_total")).To(Equal(updates))
			})
		})
	})

	DescribeTable("ReadSpaceAndNodeFromIndexLink",
		func(link string, expectSpace string, expectedNode string, shouldErr bool) {
			space, node, err := tree.ReadSpaceAndNodeFromIndexLink(link)
			if shouldErr {
				Expect(err).To(HaveOccurred())
			} else {
				Expect(err).ToNot(HaveOccurred())
			}
			Expect(space).To(Equal(expectSpace))
			Expect(node).To(Equal(expectedNode))
		},

		Entry("invalid number of slashes", "../../../spaces/sp_ace-id/nodes/sh/or/tn/od/eid", "", "", true),
		Entry("does not contain spaces", "../../../spac_s/sp/ace-id/nodes/sh/or/tn/od/eid", "", "", true),
		Entry("does not contain nodes", "../../../spaces/sp/ace-id/nod_s/sh/or/tn/od/eid", "", "", true),
		Entry("does not start with ..", "_./../../spaces/sp/ace-id/nodes/sh/or/tn/od/eid", "", "", true),
		Entry("does not start with ../..", "../_./../spaces/sp/ace-id/nodes/sh/or/tn/od/eid", "", "", true),
		Entry("does not start with ../../..", "../_./../spaces/sp/ace-id/nodes/sh/or/tn/od/eid", "", "", true),
		Entry("invalid", "../../../spaces/space-id/nodes/sh/or/tn/od/eid", "", "", true),
		Entry("uuid", "../../../spaces/4c/510ada-c86b-4815-8820-42cdf82c3d51/nodes/4c/51/0a/da/-c86b-4815-8820-42cdf82c3d51", "4c510ada-c86b-4815-8820-42cdf82c3d51", "4c510ada-c86b-4815-8820-42cdf82c3d51", false),
		Entry("uuid", "../../../spaces/4c/510ada-c86b-4815-8820-42cdf82c3d51/nodes/4c/51/0a/da/-c86b-4815-8820-42cdf82c3d51.T.2022-02-24T12:35:18.196484592Z", "4c510ada-c86b-4815-8820-42cdf82c3d51", "4c510ada-c86b-4815-8820-42cdf82c3d51.T.2022-02-24T12:35:18.196484592Z", false),
		Entry("short", "../../../spaces/sp/ace-id/nodes/sh/or/tn/od/eid", "space-id", "shortnodeid", false),
	)
})
