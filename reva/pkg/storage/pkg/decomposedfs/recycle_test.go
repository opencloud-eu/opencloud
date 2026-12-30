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

package decomposedfs_test

import (
	"path"

	"context"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	posixhelpers "github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/testhelpers"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/permissions/mocks"
	helpers "github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/testhelpers"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/stretchr/testify/mock"
)

var _ = Describe("Recycle", func() {
	var (
		env       helpers.TestEnv
		projectID *provider.ResourceId
	)

	AfterEach(func() {
		if env != nil {
			env.Cleanup()
		}
	})

	AssertBehavior := func() {
		Context("with sufficient permissions", func() {
			When("a user deletes files from the same space", func() {

				BeforeEach(func() {
					// in this scenario user "25b69780-5f39-43be-a7ac-a9b9e9fe4230" has this permissions:
					registerPermissions(env.GetPermissions(), "25b69780-5f39-43be-a7ac-a9b9e9fe4230", &provider.ResourcePermissions{
						InitiateFileUpload: true,
						Delete:             true,
						ListRecycle:        true,
						PurgeRecycle:       true,
						RestoreRecycleItem: true,
						GetQuota:           true,
					})
				})

				JustBeforeEach(func() {
					_, err := env.GetFs().Delete(env.GetCtx(), &provider.Reference{
						ResourceId: env.GetSpaceRootRes(),
						Path:       "/dir1/file1",
					})
					Expect(err).ToNot(HaveOccurred())

					_, err = env.GetFs().Delete(env.GetCtx(), &provider.Reference{
						ResourceId: env.GetSpaceRootRes(),
						Path:       "/dir1/subdir1",
					})
					Expect(err).ToNot(HaveOccurred())
				})

				It("they are stored in the same trashbin", func() {
					items, err := env.GetFs().ListRecycle(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(2))
				})

				It("they do not count towards the quota anymore", func() {
					_, used, _, err := env.GetFs().GetQuota(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()})
					Expect(err).ToNot(HaveOccurred())
					Expect(used).To(Equal(uint64(0)))
				})

				It("they can be permanently deleted by this user", func() {
					// mock call to blobstore
					env.GetBlobstore().On("Delete", mock.Anything).Return(nil).Times(2)

					items, err := env.GetFs().ListRecycle(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(2))

					// the audit log learns whether a file or a folder was purged
					for _, item := range items {
						slot := &storagespace.ItemSlot{}
						err = env.GetFs().PurgeRecycleItem(storagespace.ContextRegisterItemSlot(env.GetCtx(), slot), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, item.Key, "")
						Expect(err).ToNot(HaveOccurred())
						Expect(slot.Type).To(Equal(item.Type))
						Expect(slot.Path).To(Equal(path.Join("/", item.GetRef().GetPath())), "the path before the deletion")
					}

					items, err = env.GetFs().ListRecycle(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(0))
				})

				It("the trashbin can be emptied by this user", func() {
					// mock call to blobstore
					env.GetBlobstore().On("Delete", mock.Anything).Return(nil).Maybe()

					items, err := env.GetFs().ListRecycle(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(2))

					err = env.GetFs().EmptyRecycle(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()})
					Expect(err).ToNot(HaveOccurred())

					items, err = env.GetFs().ListRecycle(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(0))
				})

				It("they can be restored", func() {
					env.GetBlobstore().On("Delete", mock.Anything).Return(nil).Times(2)

					items, err := env.GetFs().ListRecycle(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(2))

					slot := &storagespace.ItemSlot{}
					_, err = env.GetFs().RestoreRecycleItem(storagespace.ContextRegisterItemSlot(env.GetCtx(), slot), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, items[0].Key, "", nil)
					Expect(err).ToNot(HaveOccurred())
					Expect(slot.Type).To(Equal(items[0].Type))
					Expect(slot.Path).To(Equal(path.Join("/", items[0].GetRef().GetPath())), "the path before the deletion")

					items, err = env.GetFs().ListRecycle(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(1))
				})

				It("restoring an already restored item returns not found", func() {
					env.GetBlobstore().On("Delete", mock.Anything).Return(nil).Times(2)

					items, err := env.GetFs().ListRecycle(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(2))

					_, err = env.GetFs().RestoreRecycleItem(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, items[0].Key, "", nil)
					Expect(err).ToNot(HaveOccurred())

					_, err = env.GetFs().RestoreRecycleItem(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, items[0].Key, "", nil)
					Expect(err).To(HaveOccurred())
					_, ok := err.(errtypes.IsNotFound)
					Expect(ok).To(BeTrue(), "expected errtypes.NotFound, got %T: %v", err, err)
				})
			})

			When("two users delete files from the same space", func() {
				var ctx context.Context

				BeforeEach(func() {
					ctx = ctxpkg.ContextSetUser(context.Background(), &userpb.User{
						Id: &userpb.UserId{
							Idp:      "anotheridp",
							OpaqueId: "anotheruserid",
							Type:     userpb.UserType_USER_TYPE_PRIMARY,
						},
						Username: "anotherusername",
					})

					// Clear the initial mock setup
					env.GetPermissions().On("AssemblePermissions", mock.Anything, mock.Anything).Unset()
					env.GetPermissions().On("AssembleTrashPermissions", mock.Anything, mock.Anything).Unset()

					// in this scenario user "25b69780-5f39-43be-a7ac-a9b9e9fe4230" has this permissions:
					registerPermissions(env.GetPermissions(), "25b69780-5f39-43be-a7ac-a9b9e9fe4230", &provider.ResourcePermissions{
						Stat:               true,
						InitiateFileUpload: true,
						Delete:             true,
						ListRecycle:        true,
						PurgeRecycle:       true,
						RestoreRecycleItem: true,
					})

					// and user "anotheruserid" has the same permissions:
					registerPermissions(env.GetPermissions(), "anotheruserid", &provider.ResourcePermissions{
						Stat:               true,
						InitiateFileUpload: true,
						Delete:             true,
						ListRecycle:        true,
						PurgeRecycle:       true,
						RestoreRecycleItem: true,
					})
				})

				JustBeforeEach(func() {
					_, err := env.GetFs().Delete(env.GetCtx(), &provider.Reference{
						ResourceId: env.GetSpaceRootRes(),
						Path:       "/dir1/file1",
					})
					Expect(err).ToNot(HaveOccurred())

					_, err = env.GetFs().Delete(ctx, &provider.Reference{
						ResourceId: env.GetSpaceRootRes(),
						Path:       "/dir1/subdir1",
					})
					Expect(err).ToNot(HaveOccurred())

				})

				It("they are stored in the same trashbin (for both users)", func() {
					itemsA, err := env.GetFs().ListRecycle(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(itemsA)).To(Equal(2))
					itemsB, err := env.GetFs().ListRecycle(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(itemsB)).To(Equal(2))
					Expect(itemsA).To(ConsistOf(itemsB))
				})

				It("they can be permanently deleted by the other user", func() {
					env.GetBlobstore().On("Delete", mock.Anything).Return(nil).Times(2)

					items, err := env.GetFs().ListRecycle(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(2))

					// pick correct ctx
					var ctx1, ctx2 context.Context
					switch items[0].Type {
					case provider.ResourceType_RESOURCE_TYPE_FILE:
						ctx1 = env.GetCtx()
						ctx2 = ctx
					case provider.ResourceType_RESOURCE_TYPE_CONTAINER:
						ctx1 = ctx
						ctx2 = env.GetCtx()
					}

					err = env.GetFs().PurgeRecycleItem(ctx1, &provider.Reference{ResourceId: env.GetSpaceRootRes()}, items[0].Key, "")
					Expect(err).ToNot(HaveOccurred())

					err = env.GetFs().PurgeRecycleItem(ctx2, &provider.Reference{ResourceId: env.GetSpaceRootRes()}, items[1].Key, "")
					Expect(err).ToNot(HaveOccurred())

					items, err = env.GetFs().ListRecycle(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(0))
				})

				It("they can be restored by the other user", func() {
					env.GetBlobstore().On("Delete", mock.Anything).Return(nil).Times(2)

					items, err := env.GetFs().ListRecycle(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(2))

					// pick correct ctx
					var ctx1, ctx2 context.Context
					switch items[0].Type {
					case provider.ResourceType_RESOURCE_TYPE_FILE:
						ctx1 = env.GetCtx()
						ctx2 = ctx
					case provider.ResourceType_RESOURCE_TYPE_CONTAINER:
						ctx1 = ctx
						ctx2 = env.GetCtx()
					}

					_, err = env.GetFs().RestoreRecycleItem(ctx1, &provider.Reference{ResourceId: env.GetSpaceRootRes()}, items[0].Key, "", nil)
					Expect(err).ToNot(HaveOccurred())

					_, err = env.GetFs().RestoreRecycleItem(ctx2, &provider.Reference{ResourceId: env.GetSpaceRootRes()}, items[1].Key, "", nil)
					Expect(err).ToNot(HaveOccurred())

					items, err = env.GetFs().ListRecycle(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(0))
				})
			})

			When("a user deletes files from different spaces", func() {
				BeforeEach(func() {
					var err error
					projectID, err = env.CreateTestStorageSpace("project", &provider.Quota{QuotaMaxBytes: 2000})
					Expect(err).ToNot(HaveOccurred())
					Expect(projectID).ToNot(BeNil())

					// in this scenario user "25b69780-5f39-43be-a7ac-a9b9e9fe4230" has this permissions:
					registerPermissions(env.GetPermissions(), "25b69780-5f39-43be-a7ac-a9b9e9fe4230", &provider.ResourcePermissions{
						Stat:               true,
						InitiateFileUpload: true,
						Delete:             true,
						ListRecycle:        true,
						PurgeRecycle:       true,
						RestoreRecycleItem: true,
						GetQuota:           true,
					})
				})

				JustBeforeEach(func() {
					_, err := env.GetFs().Delete(env.GetCtx(), &provider.Reference{
						ResourceId: env.GetSpaceRootRes(),
						Path:       "/dir1/file1",
					})
					Expect(err).ToNot(HaveOccurred())

					_, err = env.GetFs().Delete(env.GetCtx(), &provider.Reference{
						ResourceId: projectID,
						Path:       "/dir1/file1",
					})
					Expect(err).ToNot(HaveOccurred())
				})

				It("they are stored in different trashbins", func() {
					items, err := env.GetFs().ListRecycle(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(1))
					recycled1 := items[0]

					items, err = env.GetFs().ListRecycle(env.GetCtx(), &provider.Reference{ResourceId: projectID}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(1))
					recycled2 := items[0]

					Expect(recycled1).ToNot(Equal(recycled2))
				})

				It("they can excess the spaces quota if restored", func() {
					items, err := env.GetFs().ListRecycle(env.GetCtx(), &provider.Reference{ResourceId: projectID}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(1))

					// use up 2000 byte quota
					_, err = env.CreateTestFile("largefile", "largefile-blobid", projectID.OpaqueId, projectID.SpaceId, 2000)
					Expect(err).ToNot(HaveOccurred())

					_, err = env.GetFs().RestoreRecycleItem(env.GetCtx(), &provider.Reference{ResourceId: projectID}, items[0].Key, "", nil)
					Expect(err).ToNot(HaveOccurred())

					max, used, remaining, err := env.GetFs().GetQuota(env.GetCtx(), &provider.Reference{ResourceId: projectID})
					Expect(err).ToNot(HaveOccurred())
					Expect(max).To(Equal(uint64(2000)))
					Expect(used).To(Equal(uint64(3234)))
					Expect(remaining).To(Equal(uint64(0)))
				})

			})
		})
		Context("with insufficient permissions", func() {
			When("a user who can only read from a drive", func() {
				var ctx context.Context
				BeforeEach(func() {
					ctx = ctxpkg.ContextSetUser(context.Background(), &userpb.User{
						Id: &userpb.UserId{
							Idp:      "readidp",
							OpaqueId: "readuserid",
							Type:     userpb.UserType_USER_TYPE_PRIMARY,
						},
						Username: "readusername",
					})

					// Clear the initial mock setup
					env.GetPermissions().On("AssemblePermissions", mock.Anything, mock.Anything).Unset()
					env.GetPermissions().On("AssembleTrashPermissions", mock.Anything, mock.Anything).Unset()

					// in this scenario user "25b69780-5f39-43be-a7ac-a9b9e9fe4230" has this permissions:
					registerPermissions(env.GetPermissions(), "25b69780-5f39-43be-a7ac-a9b9e9fe4230", &provider.ResourcePermissions{
						Stat:               true,
						Delete:             true,
						ListRecycle:        true,
						PurgeRecycle:       true,
						RestoreRecycleItem: true,
						InitiateFileUpload: true,
					})

					// and user "readuserid" has this permissions:
					registerPermissions(env.GetPermissions(), "readuserid", &provider.ResourcePermissions{
						Stat:        true,
						ListRecycle: true,
					})
				})

				It("can list the trashbin", func() {
					_, err := env.GetFs().Delete(env.GetCtx(), &provider.Reference{
						ResourceId: env.GetSpaceRootRes(),
						Path:       "/dir1/file1",
					})
					Expect(err).ToNot(HaveOccurred())

					items, err := env.GetFs().ListRecycle(ctx, &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(1))
				})

				It("cannot delete files", func() {
					_, err := env.GetFs().Delete(ctx, &provider.Reference{
						ResourceId: env.GetSpaceRootRes(),
						Path:       "/dir1/file1",
					})
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("permission denied"))

					items, err := env.GetFs().ListRecycle(ctx, &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(0))
				})

				It("cannot purge files from trashbin", func() {
					_, err := env.GetFs().Delete(env.GetCtx(), &provider.Reference{
						ResourceId: env.GetSpaceRootRes(),
						Path:       "/dir1/file1",
					})
					Expect(err).ToNot(HaveOccurred())

					items, err := env.GetFs().ListRecycle(ctx, &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(1))

					err = env.GetFs().PurgeRecycleItem(ctx, &provider.Reference{ResourceId: env.GetSpaceRootRes()}, items[0].Key, "")
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("permission denied"))
				})

				It("cannot empty the trashbin", func() {
					_, err := env.GetFs().Delete(env.GetCtx(), &provider.Reference{
						ResourceId: env.GetSpaceRootRes(),
						Path:       "/dir1/file1",
					})
					Expect(err).ToNot(HaveOccurred())

					items, err := env.GetFs().ListRecycle(ctx, &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(1))

					err = env.GetFs().EmptyRecycle(ctx, &provider.Reference{ResourceId: env.GetSpaceRootRes()})
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("permission denied"))

					// the item must still be in the trashbin
					items, err = env.GetFs().ListRecycle(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(1))
				})

				It("cannot restore files from trashbin", func() {
					_, err := env.GetFs().Delete(env.GetCtx(), &provider.Reference{
						ResourceId: env.GetSpaceRootRes(),
						Path:       "/dir1/file1",
					})
					Expect(err).ToNot(HaveOccurred())

					items, err := env.GetFs().ListRecycle(ctx, &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
					Expect(err).ToNot(HaveOccurred())
					Expect(len(items)).To(Equal(1))

					_, err = env.GetFs().RestoreRecycleItem(ctx, &provider.Reference{ResourceId: env.GetSpaceRootRes()}, items[0].Key, "", nil)
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("permission denied"))
				})
			})
		})

		When("a user who cannot read from a drive", func() {
			var ctx context.Context
			BeforeEach(func() {
				ctx = ctxpkg.ContextSetUser(context.Background(), &userpb.User{
					Id: &userpb.UserId{
						Idp:      "maliciousidp",
						OpaqueId: "h-a-c-k-er",
						Type:     userpb.UserType_USER_TYPE_PRIMARY,
					},
					Username: "mrhacker",
				})

				// in this scenario user "userid" has this permissions:
				registerPermissions(env.GetPermissions(), "25b69780-5f39-43be-a7ac-a9b9e9fe4230", &provider.ResourcePermissions{
					Stat:               true,
					Delete:             true,
					ListRecycle:        true,
					PurgeRecycle:       true,
					RestoreRecycleItem: true,
					InitiateFileUpload: true,
				})

				// and user "hacker" has no permissions:
				registerPermissions(env.GetPermissions(), "h-a-c-k-er", &provider.ResourcePermissions{})
			})

			It("cannot delete, list, purge or restore", func() {
				_, err := env.GetFs().Delete(ctx, &provider.Reference{
					ResourceId: env.GetSpaceRootRes(),
					Path:       "/dir1/file1",
				})
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("not found"))

				_, err = env.GetFs().Delete(env.GetCtx(), &provider.Reference{
					ResourceId: env.GetSpaceRootRes(),
					Path:       "/dir1/file1",
				})
				Expect(err).ToNot(HaveOccurred())

				_, err = env.GetFs().ListRecycle(ctx, &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("not found"))

				items, err := env.GetFs().ListRecycle(env.GetCtx(), &provider.Reference{ResourceId: env.GetSpaceRootRes()}, "", "")
				Expect(err).ToNot(HaveOccurred())
				Expect(len(items)).To(Equal(1))

				err = env.GetFs().PurgeRecycleItem(ctx, &provider.Reference{ResourceId: env.GetSpaceRootRes()}, items[0].Key, "")
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("not found"))

				_, err = env.GetFs().RestoreRecycleItem(ctx, &provider.Reference{ResourceId: env.GetSpaceRootRes()}, items[0].Key, "", nil)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("not found"))
			})
		})
	}

	Context("with a decomposed env", func() {
		BeforeEach(func() {
			var err error
			env, err = helpers.NewTestEnv(nil)
			Expect(err).ToNot(HaveOccurred())
		})

		AssertBehavior()
	})

	Context("with a posix env", func() {
		BeforeEach(func() {
			var err error
			env, err = posixhelpers.NewTestEnv(nil)
			Expect(err).ToNot(HaveOccurred())
		})

		AssertBehavior()
	})
})

func registerPermissions(m *mocks.PermissionsChecker, uid string, exp *provider.ResourcePermissions) {
	p := &provider.ResourcePermissions{}
	if exp != nil {
		p = exp
	}
	m.On("AssemblePermissions",
		mock.MatchedBy(func(ctx context.Context) bool {
			return uid == "" || ctxpkg.ContextMustGetUser(ctx).Id.OpaqueId == uid
		}),
		mock.Anything,
	).Return(p, nil)
	m.On("AssembleTrashPermissions",
		mock.MatchedBy(func(ctx context.Context) bool {
			return uid == "" || ctxpkg.ContextMustGetUser(ctx).Id.OpaqueId == uid
		}),
		mock.Anything,
	).Return(p, nil)
}
