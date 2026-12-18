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

package node_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	grouppb "github.com/cs3org/go-cs3apis/cs3/identity/group/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	typesv1beta1 "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	ocsconv "github.com/opencloud-eu/opencloud/reva/pkg/conversions"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	helpers "github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/testhelpers"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/utils/ace"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/utils/grants"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/stretchr/testify/mock"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/testing/protocmp"
)

var _ = Describe("Node", func() {
	var (
		env *helpers.DecomposedTestEnv

		id   string
		name string
	)

	BeforeEach(func() {
		var err error
		env, err = helpers.NewTestEnv(nil)
		Expect(err).ToNot(HaveOccurred())

		id = "fooId"
		name = "foo"
	})

	AfterEach(func() {
		if env != nil {
			env.Cleanup()
		}
	})

	Describe("New", func() {
		It("generates unique blob ids if none are given", func() {
			n1 := node.New(env.SpaceRootRes.SpaceId, id, "", name, 10, "", provider.ResourceType_RESOURCE_TYPE_FILE, env.Owner.Id, env.Lookup)
			n2 := node.New(env.SpaceRootRes.SpaceId, id, "", name, 10, "", provider.ResourceType_RESOURCE_TYPE_FILE, env.Owner.Id, env.Lookup)

			Expect(len(n1.BlobID)).To(Equal(36))
			Expect(n1.BlobID).ToNot(Equal(n2.BlobID))
		})
	})

	Describe("ReadNode", func() {
		It("reads the blobID from the xattrs", func() {
			lookupNode, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
				ResourceId: env.SpaceRootRes,
				Path:       "./dir1/file1",
			})
			Expect(err).ToNot(HaveOccurred())

			n, err := node.ReadNode(env.Ctx, env.Lookup, lookupNode.SpaceID, lookupNode.ID, "", false, nil, false)
			Expect(err).ToNot(HaveOccurred())
			Expect(n.BlobID).To(Equal("file1-blobid"))
		})
	})

	Describe("KeptForRollback", func() {
		It("tells revisions kept only for a rollback from versions", func() {
			file, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{ResourceId: env.SpaceRootRes, Path: "./dir1/file1"})
			Expect(err).ToNot(HaveOccurred())
			backend := env.Lookup.MetadataBackend()
			for i, attr := range []string{"", node.UploadSnapshotAttr, node.PurgeOnRestoreAttr} {
				key := fmt.Sprintf("2024-01-0%dT00:00:00Z", i+1)
				_, err := env.Tree.CreateRevision(env.Ctx, file, key)
				Expect(err).ToNot(HaveOccurred())
				revision := node.NewBaseNode(file.SpaceID, file.ID+node.RevisionIDDelimiter+key, env.Lookup)
				if attr == "" {
					Expect(node.KeptForRollback(env.Ctx, backend, revision)).To(BeFalse(), "a version")
					continue
				}
				Expect(backend.Set(env.Ctx, revision, attr, []byte("1"))).To(Succeed())
				Expect(node.KeptForRollback(env.Ctx, backend, revision)).To(BeTrue(), attr)
			}
		})
	})

	Describe("WriteMetadata", func() {
		It("writes all xattrs", func() {
			ref := &provider.Reference{
				ResourceId: env.SpaceRootRes,
				Path:       "/dir1/file1",
			}
			n, err := env.Lookup.NodeFromResource(env.Ctx, ref)
			Expect(err).ToNot(HaveOccurred())

			blobsize := int64(239485734)
			n.Name = "TestName"
			n.BlobID = "TestBlobID"
			n.Blobsize = blobsize

			err = n.SetXattrs(n.NodeMetadata(env.Ctx))
			Expect(err).ToNot(HaveOccurred())
			n2, err := env.Lookup.NodeFromResource(env.Ctx, ref)
			Expect(err).ToNot(HaveOccurred())
			Expect(n2.Name).To(Equal("TestName"))
			Expect(n2.BlobID).To(Equal("TestBlobID"))
			Expect(n2.Blobsize).To(Equal(blobsize))
		})
	})

	Describe("Parent", func() {
		It("returns the parent node", func() {
			child, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
				ResourceId: env.SpaceRootRes,
				Path:       "/dir1/subdir1",
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(child).ToNot(BeNil())

			parent, err := child.Parent(env.Ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(parent).ToNot(BeNil())
			Expect(parent.ID).To(Equal(child.ParentID))
		})
	})
	Describe("Child", func() {
		var (
			parent *node.Node
		)

		JustBeforeEach(func() {
			var err error
			parent, err = env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
				ResourceId: env.SpaceRootRes,
				Path:       "/dir1",
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(parent).ToNot(BeNil())
		})

		It("returns an empty node if the child does not exist", func() {
			child, err := parent.Child(env.Ctx, "does-not-exist")
			Expect(err).ToNot(HaveOccurred())
			Expect(child).ToNot(BeNil())
			Expect(child.Exists).To(BeFalse())
		})

		It("returns a directory node with all metadata", func() {
			child, err := parent.Child(env.Ctx, "subdir1")
			Expect(err).ToNot(HaveOccurred())
			Expect(child).ToNot(BeNil())
			Expect(child.Exists).To(BeTrue())
			Expect(child.ParentID).To(Equal(parent.ID))
			Expect(child.Name).To(Equal("subdir1"))
			Expect(child.Blobsize).To(Equal(int64(0)))
		})

		It("returns a file node with all metadata", func() {
			child, err := parent.Child(env.Ctx, "file1")
			Expect(err).ToNot(HaveOccurred())
			Expect(child).ToNot(BeNil())
			Expect(child.Exists).To(BeTrue())
			Expect(child.ParentID).To(Equal(parent.ID))
			Expect(child.Name).To(Equal("file1"))
			Expect(child.Blobsize).To(Equal(int64(1234)))
		})

		It("handles broken links including file segments by returning an non-existent node", func() {
			child, err := parent.Child(env.Ctx, "file1/broken")
			Expect(err).ToNot(HaveOccurred())
			Expect(child).ToNot(BeNil())
			Expect(child.Exists).To(BeFalse())
		})
	})

	Describe("AsResourceInfo", func() {
		var (
			n *node.Node
		)

		BeforeEach(func() {
			var err error
			n, err = env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
				ResourceId: env.SpaceRootRes,
				Path:       "dir1/file1",
			})
			Expect(err).ToNot(HaveOccurred())
		})

		Describe("the Etag field", func() {
			It("is set", func() {
				perms := node.OwnerPermissions()
				ri, err := n.AsResourceInfo(env.Ctx, perms, []string{}, []string{}, false)
				Expect(err).ToNot(HaveOccurred())
				Expect(len(ri.Etag)).To(Equal(34))
			})

			It("changes when the tmtime is set", func() {
				perms := node.OwnerPermissions()
				ri, err := n.AsResourceInfo(env.Ctx, perms, []string{}, []string{}, false)
				Expect(err).ToNot(HaveOccurred())
				Expect(len(ri.Etag)).To(Equal(34))
				before := ri.Etag

				tmtime := time.Now()
				Expect(n.SetTMTime(env.Ctx, &tmtime)).To(Succeed())

				ri, err = n.AsResourceInfo(env.Ctx, perms, []string{}, []string{}, false)
				Expect(err).ToNot(HaveOccurred())
				Expect(len(ri.Etag)).To(Equal(34))
				Expect(ri.Etag).ToNot(Equal(before))
			})
		})

		It("includes the lock in the Opaque", func() {
			lock := &provider.Lock{
				Type:   provider.LockType_LOCK_TYPE_EXCL,
				User:   env.Owner.Id,
				LockId: "foo",
			}
			err := n.SetLock(env.Ctx, lock)
			Expect(err).ToNot(HaveOccurred())

			perms := node.OwnerPermissions()
			ri, err := n.AsResourceInfo(env.Ctx, perms, []string{}, []string{}, false)
			Expect(err).ToNot(HaveOccurred())
			Expect(ri.Opaque).ToNot(BeNil())
			Expect(ri.Opaque.Map["lock"]).ToNot(BeNil())

			storedLock := &provider.Lock{}
			err = json.Unmarshal(ri.Opaque.Map["lock"].Value, storedLock)
			Expect(err).ToNot(HaveOccurred())
			Expect(storedLock).To(BeComparableTo(lock, protocmp.Transform()))
		})

		It("includes the favorites in the Opaque", func() {
			favoriteUsers := []*userpb.UserId{
				{Idp: "idp", OpaqueId: "user1"},
				{Idp: "idp", OpaqueId: "user2"},
			}
			for _, u := range favoriteUsers {
				Expect(n.SetFavorite(env.Ctx, u)).To(Succeed())
			}
			perms := node.OwnerPermissions()
			ri, err := n.AsResourceInfo(env.Ctx, perms, []string{}, []string{}, false)
			Expect(err).ToNot(HaveOccurred())
			Expect(ri.Opaque).ToNot(BeNil())
			Expect(ri.Opaque.Map["favorites"]).ToNot(BeNil())

			storedFavorites := []string{}
			err = json.Unmarshal(ri.Opaque.Map["favorites"].Value, &storedFavorites)
			Expect(err).ToNot(HaveOccurred())
			slices.Sort(storedFavorites)
			Expect(storedFavorites).To(Equal([]string{"user1", "user2"}))
		})

		Describe("the share-types field", func() {
			userGrant := func(userID *userpb.UserId) *provider.Grant {
				return &provider.Grant{
					Grantee:     &provider.Grantee{Type: provider.GranteeType_GRANTEE_TYPE_USER, Id: &provider.Grantee_UserId{UserId: userID}},
					Permissions: ocsconv.NewViewerRole().CS3ResourcePermissions(),
				}
			}
			setGrant := func(g *provider.Grant) {
				principal, value := ace.FromGrant(g).Marshal()
				Expect(n.SetXattr(env.Ctx, prefixes.GrantPrefix+principal, value)).To(Succeed())
			}
			shareTypes := func() []string {
				ri, err := n.AsResourceInfo(env.Ctx, node.OwnerPermissions(), []string{}, []string{"share-types"}, false)
				Expect(err).ToNot(HaveOccurred())
				return strings.Split(utils.ReadPlainFromOpaque(ri.GetOpaque(), "share-types"), ",")
			}

			It("reports a guest share as guest share type", func() {
				setGrant(userGrant(&userpb.UserId{OpaqueId: "guest@example.com", Type: userpb.UserType_USER_TYPE_GUEST}))
				Expect(shareTypes()).To(ConsistOf("4"))
			})

			It("reports regular user and guest shares", func() {
				setGrant(userGrant(&userpb.UserId{OpaqueId: "user"}))
				setGrant(userGrant(&userpb.UserId{OpaqueId: "guest@example.com", Type: userpb.UserType_USER_TYPE_GUEST}))
				Expect(shareTypes()).To(ConsistOf("1", "4"))
			})
		})

		Describe("the ancestor grants", func() {
			var (
				saCtx context.Context
			)

			userGrant := func(userID *userpb.UserId, perms *provider.ResourcePermissions) *provider.Grant {
				return &provider.Grant{
					Grantee:     &provider.Grantee{Type: provider.GranteeType_GRANTEE_TYPE_USER, Id: &provider.Grantee_UserId{UserId: userID}},
					Permissions: perms,
				}
			}
			setGrant := func(n *node.Node, g *provider.Grant) {
				principal, value := ace.FromGrant(g).Marshal()
				Expect(n.SetXattr(env.Ctx, prefixes.GrantPrefix+principal, value)).To(Succeed())
			}
			granteeIDs := func(ri *provider.ResourceInfo) []string {
				gs, err := utils.ReadGrantsFromOpaque(ri.GetOpaque(), utils.AncestorGrantsKey)
				Expect(err).ToNot(HaveOccurred())
				ids := []string{}
				for _, g := range gs {
					ids = append(ids, g.GetGrantee().GetUserId().GetOpaqueId()+g.GetGrantee().GetGroupId().GetOpaqueId())
				}
				return ids
			}

			BeforeEach(func() {
				saCtx = ctxpkg.ContextSetUser(env.Ctx, &userpb.User{Id: &userpb.UserId{OpaqueId: "service-account", Type: userpb.UserType_USER_TYPE_SERVICE}})

				dir1, err := n.Parent(env.Ctx)
				Expect(err).ToNot(HaveOccurred())
				root, err := env.Lookup.NodeFromSpaceID(env.Ctx, env.SpaceRootRes.SpaceId)
				Expect(err).ToNot(HaveOccurred())

				viewer := ocsconv.NewViewerRole().CS3ResourcePermissions()
				setGrant(n, userGrant(&userpb.UserId{OpaqueId: "file-user"}, viewer))
				setGrant(n, &provider.Grant{
					Grantee:     &provider.Grantee{Type: provider.GranteeType_GRANTEE_TYPE_GROUP, Id: &provider.Grantee_GroupId{GroupId: &grouppb.GroupId{OpaqueId: "file-group"}}},
					Permissions: viewer,
				})
				setGrant(dir1, userGrant(&userpb.UserId{OpaqueId: "guest@example.com", Type: userpb.UserType_USER_TYPE_GUEST}, viewer))
				setGrant(dir1, userGrant(&userpb.UserId{OpaqueId: "denied-user"}, ocsconv.NewDeniedRole().CS3ResourcePermissions()))
				expired := userGrant(&userpb.UserId{OpaqueId: "expired-user"}, viewer)
				expired.Expiration = &typesv1beta1.Timestamp{Seconds: 1}
				setGrant(dir1, expired)
				setGrant(root, userGrant(&userpb.UserId{OpaqueId: "space-member"}, viewer))
			})

			It("returns the active grants of the node and its ancestors, without the space root", func() {
				ri, err := n.AsResourceInfo(saCtx, node.ServiceAccountPermissions(), []string{}, []string{utils.AncestorGrantsKey}, false)
				Expect(err).ToNot(HaveOccurred())
				Expect(granteeIDs(ri)).To(ConsistOf("file-user", "file-group", "guest@example.com", "denied-user"))
			})

			It("keeps denials and guests intact", func() {
				ri, err := n.AsResourceInfo(saCtx, node.ServiceAccountPermissions(), []string{}, []string{utils.AncestorGrantsKey}, false)
				Expect(err).ToNot(HaveOccurred())
				gs, err := utils.ReadGrantsFromOpaque(ri.GetOpaque(), utils.AncestorGrantsKey)
				Expect(err).ToNot(HaveOccurred())
				for _, g := range gs {
					switch g.GetGrantee().GetUserId().GetOpaqueId() {
					case "denied-user":
						Expect(grants.PermissionsEqual(g.GetPermissions(), &provider.ResourcePermissions{})).To(BeTrue())
					case "guest@example.com":
						Expect(g.GetGrantee().GetUserId().GetType()).To(Equal(userpb.UserType_USER_TYPE_GUEST))
					}
				}
			})

			It("returns an empty list for the space root", func() {
				root, err := env.Lookup.NodeFromSpaceID(env.Ctx, env.SpaceRootRes.SpaceId)
				Expect(err).ToNot(HaveOccurred())
				ri, err := root.AsResourceInfo(saCtx, node.ServiceAccountPermissions(), []string{}, []string{utils.AncestorGrantsKey}, false)
				Expect(err).ToNot(HaveOccurred())
				Expect(granteeIDs(ri)).To(BeEmpty())
			})

			It("is only returned when requested", func() {
				ri, err := n.AsResourceInfo(saCtx, node.ServiceAccountPermissions(), []string{}, []string{}, false)
				Expect(err).ToNot(HaveOccurred())
				Expect(utils.ExistsInOpaque(ri.GetOpaque(), utils.AncestorGrantsKey)).To(BeFalse())
			})

			It("is not returned to users", func() {
				ri, err := n.AsResourceInfo(env.Ctx, node.OwnerPermissions(), []string{}, []string{utils.AncestorGrantsKey}, false)
				Expect(err).ToNot(HaveOccurred())
				Expect(utils.ExistsInOpaque(ri.GetOpaque(), utils.AncestorGrantsKey)).To(BeFalse())
			})
		})
	})

	Describe("Permissions", func() {
		It("does not panic and denies access when a grant of the user cannot be read", func() {
			storageSpace, err := env.CreateTestStorageSpace("project", &provider.Quota{QuotaMaxBytes: 2000})
			Expect(err).ToNot(HaveOccurred())
			spaceRoot, err := env.Lookup.NodeFromSpaceID(env.Ctx, storageSpace.SpaceId)
			Expect(err).ToNot(HaveOccurred())
			u := ctxpkg.ContextMustGetUser(env.Ctx)

			// a value with an unknown encoding makes ReadGrant return a nil grant and an error
			err = spaceRoot.SetXattr(env.Ctx, prefixes.GrantPrefix+ace.UserAce(u.Id), []byte{1})
			Expect(err).ToNot(HaveOccurred())

			var perms *provider.ResourcePermissions
			var denied bool
			Expect(func() {
				perms, denied, err = spaceRoot.ReadUserPermissions(env.Ctx, u)
			}).ToNot(Panic())
			Expect(err).ToNot(HaveOccurred())
			Expect(denied).To(BeTrue())
			Expect(grants.PermissionsEqual(perms, &provider.ResourcePermissions{})).To(BeTrue())
		})
		It("does not let a group grant override an unreadable grant of the user", func() {
			storageSpace, err := env.CreateTestStorageSpace("project", &provider.Quota{QuotaMaxBytes: 2000})
			Expect(err).ToNot(HaveOccurred())
			spaceRoot, err := env.Lookup.NodeFromSpaceID(env.Ctx, storageSpace.SpaceId)
			Expect(err).ToNot(HaveOccurred())
			u := proto.Clone(ctxpkg.ContextMustGetUser(env.Ctx)).(*userpb.User)
			u.Groups = []string{"editors"}

			// the group grant alone would give access
			principal, value := ace.FromGrant(&provider.Grant{
				Grantee: &provider.Grantee{
					Type: provider.GranteeType_GRANTEE_TYPE_GROUP,
					Id:   &provider.Grantee_GroupId{GroupId: &grouppb.GroupId{OpaqueId: "editors"}},
				},
				Permissions: ocsconv.NewEditorRole().CS3ResourcePermissions(),
			}).Marshal()
			Expect(spaceRoot.SetXattr(env.Ctx, prefixes.GrantPrefix+principal, value)).To(Succeed())
			// the grant of the user might have been a denial, but it cannot be read
			Expect(spaceRoot.SetXattr(env.Ctx, prefixes.GrantPrefix+ace.UserAce(u.Id), []byte("\x00t=A:f=:p"))).To(Succeed())

			perms, denied, err := spaceRoot.ReadUserPermissions(env.Ctx, u)
			Expect(err).ToNot(HaveOccurred())
			Expect(denied).To(BeTrue())
			Expect(grants.PermissionsEqual(perms, &provider.ResourcePermissions{})).To(BeTrue())
		})
		It("denies access when the grants of a node on the path cannot be listed", func() {
			u0 := &userpb.User{Id: &userpb.UserId{Idp: "idp", OpaqueId: helpers.User0ID, Type: userpb.UserType_USER_TYPE_PRIMARY}}
			u0Ctx := ctxpkg.ContextSetUser(env.Ctx, u0)
			spaceRoot, err := env.Lookup.NodeFromSpaceID(env.Ctx, env.SpaceRootRes.SpaceId)
			Expect(err).ToNot(HaveOccurred())
			dir1, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{ResourceId: env.SpaceRootRes, Path: "./dir1"})
			Expect(err).ToNot(HaveOccurred())
			Expect(dir1.Exists).To(BeTrue())

			// the grant on the space root gives access to dir1
			principal, value := ace.FromGrant(&provider.Grant{
				Grantee:     &provider.Grantee{Type: provider.GranteeType_GRANTEE_TYPE_USER, Id: &provider.Grantee_UserId{UserId: u0.Id}},
				Permissions: ocsconv.NewEditorRole().CS3ResourcePermissions(),
			}).Marshal()
			Expect(spaceRoot.SetXattr(env.Ctx, prefixes.GrantPrefix+principal, value)).To(Succeed())
			perms, err := node.NewPermissions(env.Lookup).AssemblePermissions(u0Ctx, dir1)
			Expect(err).ToNot(HaveOccurred())
			Expect(perms.Stat).To(BeTrue())

			// the metadata of dir1, and with it any denial on it, cannot be read
			backend := env.Lookup.MetadataBackend()
			Expect(os.WriteFile(backend.MetadataPath(dir1), []byte("not messagepack"), 0600)).To(Succeed())
			Expect(backend.InvalidateCache(env.Ctx, dir1)).To(Succeed())
			dir1.ResetXattrsCache()

			perms, err = node.NewPermissions(env.Lookup).AssemblePermissions(u0Ctx, dir1)
			Expect(err).ToNot(HaveOccurred())
			Expect(grants.PermissionsEqual(perms, node.NoPermissions())).To(BeTrue())
		})
		It("Checks the owner permissions on a personal space", func() {
			node1, err := env.Lookup.NodeFromSpaceID(env.Ctx, env.SpaceRootRes.SpaceId)
			Expect(err).ToNot(HaveOccurred())
			perms, _ := node1.PermissionSet(env.Ctx)
			Expect(perms).To(Equal(node.OwnerPermissions()))
		})
		It("Checks the manager permissions on a project space", func() {
			pSpace, err := env.CreateTestStorageSpace("project", &provider.Quota{QuotaMaxBytes: 2000})
			Expect(err).ToNot(HaveOccurred())
			nodePSpace, err := env.Lookup.NodeFromSpaceID(env.Ctx, pSpace.SpaceId)
			Expect(err).ToNot(HaveOccurred())
			u := ctxpkg.ContextMustGetUser(env.Ctx)
			env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything, mock.Anything).Return(&provider.ResourcePermissions{
				UpdateGrant: true,
				Stat:        true,
			}, nil).Times(1)
			err = env.Fs.UpdateGrant(env.Ctx, &provider.Reference{
				ResourceId: &provider.ResourceId{
					SpaceId:  pSpace.SpaceId,
					OpaqueId: pSpace.OpaqueId,
				},
			}, &provider.Grant{
				Grantee: &provider.Grantee{
					Type: provider.GranteeType_GRANTEE_TYPE_USER,
					Id: &provider.Grantee_UserId{
						UserId: u.Id,
					},
				},
				Permissions: ocsconv.NewManagerRole().CS3ResourcePermissions(),
			})
			Expect(err).ToNot(HaveOccurred())
			perms, _ := nodePSpace.PermissionSet(env.Ctx)
			expected := ocsconv.NewManagerRole().CS3ResourcePermissions()
			Expect(grants.PermissionsEqual(perms, expected)).To(BeTrue())
		})
		It("Merges grants with the service account permissions for service accounts", func() {
			pSpace, err := env.CreateTestStorageSpace("project", &provider.Quota{QuotaMaxBytes: 2000})
			Expect(err).ToNot(HaveOccurred())
			sa := &userpb.User{Id: &userpb.UserId{OpaqueId: "service-account", Type: userpb.UserType_USER_TYPE_SERVICE}}
			env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything, mock.Anything).Return(&provider.ResourcePermissions{
				AddGrant: true,
				Stat:     true,
			}, nil).Times(1)
			err = env.Fs.AddGrant(env.Ctx, &provider.Reference{
				ResourceId: &provider.ResourceId{SpaceId: pSpace.SpaceId, OpaqueId: pSpace.OpaqueId},
			}, &provider.Grant{
				Grantee:     &provider.Grantee{Type: provider.GranteeType_GRANTEE_TYPE_USER, Id: &provider.Grantee_UserId{UserId: sa.Id}},
				Permissions: ocsconv.NewEditorRole().CS3ResourcePermissions(),
			})
			Expect(err).ToNot(HaveOccurred())
			// resolve as the service account: grant must be honored (not shadowed by an
			// early return) and merged with, not replaced by, the service account defaults.
			spaceRoot, err := env.Lookup.NodeFromSpaceID(env.Ctx, pSpace.SpaceId)
			Expect(err).ToNot(HaveOccurred())
			saCtx := ctxpkg.ContextSetUser(env.Ctx, sa)
			perms, err := node.NewPermissions(env.Lookup).AssemblePermissions(saCtx, spaceRoot)
			Expect(err).ToNot(HaveOccurred())
			expected := ocsconv.NewEditorRole().CS3ResourcePermissions()
			node.AddPermissions(expected, node.ServiceAccountPermissions())
			Expect(grants.PermissionsEqual(perms, expected)).To(BeTrue())
		})
		It("Checks the Editor permissions on a project space and a denial", func() {
			storageSpace, err := env.CreateTestStorageSpace("project", &provider.Quota{QuotaMaxBytes: 2000})
			Expect(err).ToNot(HaveOccurred())
			u := ctxpkg.ContextMustGetUser(env.Ctx)
			env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything, mock.Anything).Return(&provider.ResourcePermissions{
				UpdateGrant: true,
				Stat:        true,
			}, nil).Times(1)
			err = env.Fs.UpdateGrant(env.Ctx, &provider.Reference{
				ResourceId: &provider.ResourceId{
					SpaceId:  storageSpace.SpaceId,
					OpaqueId: storageSpace.OpaqueId,
				},
			}, &provider.Grant{
				Grantee: &provider.Grantee{
					Type: provider.GranteeType_GRANTEE_TYPE_USER,
					Id: &provider.Grantee_UserId{
						UserId: u.Id,
					},
				},
				Permissions: ocsconv.NewEditorRole().CS3ResourcePermissions(),
			})
			Expect(err).ToNot(HaveOccurred())
			spaceRoot, err := env.Lookup.NodeFromSpaceID(env.Ctx, storageSpace.SpaceId)
			Expect(err).ToNot(HaveOccurred())
			permissionsActual, _ := spaceRoot.PermissionSet(env.Ctx)
			permissionsExpected := ocsconv.NewEditorRole().CS3ResourcePermissions()
			Expect(grants.PermissionsEqual(permissionsActual, permissionsExpected)).To(BeTrue())
			env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything, mock.Anything).Return(&provider.ResourcePermissions{
				Stat:            true,
				CreateContainer: true,
			}, nil).Times(1)
			subfolder, err := env.CreateTestDir("subpath", &provider.Reference{
				ResourceId: &provider.ResourceId{
					SpaceId:  storageSpace.SpaceId,
					OpaqueId: storageSpace.OpaqueId,
				},
				Path: ""},
			)
			Expect(err).ToNot(HaveOccurred())
			// adding a denial on the subpath
			env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything, mock.Anything).Return(&provider.ResourcePermissions{
				DenyGrant: true,
				Stat:      true,
			}, nil).Times(1)
			err = env.Fs.AddGrant(env.Ctx, &provider.Reference{
				ResourceId: &provider.ResourceId{
					SpaceId:  storageSpace.SpaceId,
					OpaqueId: storageSpace.OpaqueId,
				},
				Path: "subpath",
			}, &provider.Grant{
				Grantee: &provider.Grantee{
					Type: provider.GranteeType_GRANTEE_TYPE_USER,
					Id: &provider.Grantee_UserId{
						UserId: u.Id,
					},
				},
				Permissions: ocsconv.NewDeniedRole().CS3ResourcePermissions(),
			})
			Expect(err).ToNot(HaveOccurred())
			// checking that the path "subpath" is denied properly
			subfolder, err = node.ReadNode(env.Ctx, env.Lookup, subfolder.SpaceID, subfolder.ID, "", false, nil, false)
			Expect(err).ToNot(HaveOccurred())
			subfolderActual, denied := subfolder.PermissionSet(env.Ctx)
			subfolderExpected := ocsconv.NewDeniedRole().CS3ResourcePermissions()
			Expect(grants.PermissionsEqual(subfolderActual, subfolderExpected)).To(BeTrue())
			Expect(denied).To(BeTrue())
		})
	})

	Describe("SpaceOwnerOrManager", func() {
		It("returns the space owner", func() {
			n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
				ResourceId: env.SpaceRootRes,
				Path:       "dir1/file1",
			})
			Expect(err).ToNot(HaveOccurred())

			o := n.SpaceOwnerOrManager(env.Ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(o).To(BeComparableTo(env.Owner.Id, protocmp.Transform()))
		})

	})

	Describe("DeleteRevisionUnchecked", func() {
		var fileRef *provider.Reference

		BeforeEach(func() {
			fileRef = &provider.Reference{
				ResourceId: env.SpaceRootRes,
				Path:       "/dir1/file1",
			}
		})

		It("purges the node when there is no revision", func() {
			n, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
			Expect(err).ToNot(HaveOccurred())
			Expect(n.Exists).To(BeTrue())

			_, err = n.DeleteRevisionUnchecked(env.Ctx, "")
			Expect(err).ToNot(HaveOccurred())

			n2, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
			Expect(err).ToNot(HaveOccurred())
			Expect(n2.Exists).To(BeFalse())
		})

		It("deletes the given revision and returns its blob id", func() {
			n, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
			Expect(err).ToNot(HaveOccurred())
			origBlob := n.BlobID
			Expect(origBlob).ToNot(BeEmpty())

			_, err = env.Tree.CreateRevision(env.Ctx, n, "2024-01-01T00:00:00Z")
			Expect(err).ToNot(HaveOccurred())

			// the node gets a new blob
			n.BlobID = "second-blobid"
			n.Blobsize = 1000
			Expect(n.SetXattrs(n.NodeMetadata(env.Ctx))).To(Succeed())

			blobID, err := n.DeleteRevisionUnchecked(env.Ctx, "2024-01-01T00:00:00Z")
			Expect(err).ToNot(HaveOccurred())
			Expect(blobID).To(Equal(origBlob))

			// the node's current content is untouched
			n2, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
			Expect(err).ToNot(HaveOccurred())
			Expect(n2.BlobID).To(Equal("second-blobid"))
			Expect(n2.Blobsize).To(Equal(int64(1000)))

			// the deleted revision is gone
			_, statErr := os.Stat(env.Lookup.VersionPath(n2.SpaceID, n2.ID, "2024-01-01T00:00:00Z"))
			Expect(os.IsNotExist(statErr)).To(BeTrue())
		})

		It("restores the latest revision and removes it", func() {
			n, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
			Expect(err).ToNot(HaveOccurred())
			origBlob, origSize := n.BlobID, n.Blobsize

			_, err = env.Tree.CreateRevision(env.Ctx, n, "2024-01-01T00:00:00Z")
			Expect(err).ToNot(HaveOccurred())

			// simulate a new upload overwriting the node's blob metadata
			n.BlobID = "bad-blobid"
			n.Blobsize = 42
			Expect(n.SetXattrs(n.NodeMetadata(env.Ctx))).To(Succeed())

			_, err = n.DeleteRevisionUnchecked(env.Ctx, "")
			Expect(err).ToNot(HaveOccurred())

			n2, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
			Expect(err).ToNot(HaveOccurred())
			Expect(n2.Exists).To(BeTrue())
			Expect(n2.BlobID).To(Equal(origBlob))
			Expect(n2.Blobsize).To(Equal(origSize))

			// the reverted revision file must be gone
			revPath := env.Lookup.VersionPath(n2.SpaceID, n2.ID, "2024-01-01T00:00:00Z")
			_, statErr := os.Stat(revPath)
			Expect(os.IsNotExist(statErr)).To(BeTrue())
		})

		It("unmarks processing after a successful revert", func() {
			n, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
			Expect(err).ToNot(HaveOccurred())

			_, err = env.Tree.CreateRevision(env.Ctx, n, "2024-01-01T00:00:00Z")
			Expect(err).ToNot(HaveOccurred())

			uploadID := "upload-1"
			Expect(n.SetXattr(env.Ctx, prefixes.StatusPrefix, []byte(node.ProcessingStatus+uploadID))).To(Succeed())
			Expect(n.IsProcessing(env.Ctx)).To(BeTrue())

			_, err = n.DeleteRevisionUnchecked(env.Ctx, "")
			Expect(err).ToNot(HaveOccurred())

			n2, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
			Expect(err).ToNot(HaveOccurred())
			Expect(n2.IsProcessing(env.Ctx)).To(BeFalse())
		})
	})

	Describe("RevertUpload", func() {
		var fileRef *provider.Reference

		BeforeEach(func() {
			fileRef = &provider.Reference{
				ResourceId: env.SpaceRootRes,
				Path:       "/dir1/file1",
			}
		})

		It("restores the exact revision, not the latest", func() {
			n, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
			Expect(err).ToNot(HaveOccurred())
			origBlob, origSize := n.BlobID, n.Blobsize

			// the 2024-01-01 revision captures the original blob
			_, err = env.Tree.CreateRevision(env.Ctx, n, "2024-01-01T00:00:00Z")
			Expect(err).ToNot(HaveOccurred())

			// the node gets a new blob, captured in a later revision
			n.BlobID = "second-blobid"
			n.Blobsize = 1000
			Expect(n.SetXattrs(n.NodeMetadata(env.Ctx))).To(Succeed())
			_, err = env.Tree.CreateRevision(env.Ctx, n, "2024-06-01T00:00:00Z")
			Expect(err).ToNot(HaveOccurred())

			// simulate a failed upload overwriting the node's blob metadata
			n.BlobID = "bad-blobid"
			n.Blobsize = 42
			Expect(n.SetXattrs(n.NodeMetadata(env.Ctx))).To(Succeed())

			Expect(n.RevertUpload(env.Ctx, "2024-01-01T00:00:00Z")).To(Succeed())

			n2, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
			Expect(err).ToNot(HaveOccurred())
			Expect(n2.Exists).To(BeTrue())
			Expect(n2.BlobID).To(Equal(origBlob))
			Expect(n2.Blobsize).To(Equal(origSize))

			// the reverted revision must be gone, the later one must survive
			_, statErr := os.Stat(env.Lookup.VersionPath(n2.SpaceID, n2.ID, "2024-01-01T00:00:00Z"))
			Expect(os.IsNotExist(statErr)).To(BeTrue())
			_, statErr = os.Stat(env.Lookup.VersionPath(n2.SpaceID, n2.ID, "2024-06-01T00:00:00Z"))
			Expect(statErr).ToNot(HaveOccurred())
		})

		It("returns an error when the revision does not exist", func() {
			n, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
			Expect(err).ToNot(HaveOccurred())

			Expect(n.RevertUpload(env.Ctx, "2023-01-01T00:00:00Z")).To(HaveOccurred())

			n2, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
			Expect(err).ToNot(HaveOccurred())
			Expect(n2.Exists).To(BeTrue())
		})

		It("returns an error when the versionID is empty", func() {
			n, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
			Expect(err).ToNot(HaveOccurred())
			Expect(n.Exists).To(BeTrue())

			Expect(n.RevertUpload(env.Ctx, "")).To(HaveOccurred())

			n2, err := env.Lookup.NodeFromResource(env.Ctx, fileRef)
			Expect(err).ToNot(HaveOccurred())
			Expect(n2.Exists).To(BeTrue())
		})
	})

	Describe("getLatestRevision", func() {
		var n *node.Node

		BeforeEach(func() {
			var err error
			n, err = env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
				ResourceId: env.SpaceRootRes,
				Path:       "/dir1/file1",
			})
			Expect(err).ToNot(HaveOccurred())
		})

		It("returns an empty string when there are no revisions", func() {
			Expect(n.GetLatestRevisionForTest(env.Ctx)).To(BeEmpty())
		})

		It("returns the revision with the latest timestamp", func() {
			_, err := env.Tree.CreateRevision(env.Ctx, n, "2024-01-01T00:00:00Z")
			Expect(err).ToNot(HaveOccurred())
			_, err = env.Tree.CreateRevision(env.Ctx, n, "2024-06-01T00:00:00Z")
			Expect(err).ToNot(HaveOccurred())

			latest, err := n.GetLatestRevisionForTest(env.Ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(strings.Contains(latest, "2024-06-01T00:00:00Z")).To(BeTrue())
		})

		It("ignores .mpk metadata files", func() {
			_, err := env.Tree.CreateRevision(env.Ctx, n, "2024-01-01T00:00:00Z")
			Expect(err).ToNot(HaveOccurred())

			// a later .mpk companion must be ignored by the lookup
			mpkPath := env.Lookup.VersionPath(n.SpaceID, n.ID, "2024-12-01T00:00:00Z.mpk")
			Expect(os.MkdirAll(filepath.Dir(mpkPath), 0700)).To(Succeed())
			Expect(os.WriteFile(mpkPath, nil, 0600)).To(Succeed())

			latest, err := n.GetLatestRevisionForTest(env.Ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(strings.Contains(latest, "2024-12-01T00:00:00Z")).To(BeFalse())
			Expect(strings.Contains(latest, "2024-01-01T00:00:00Z")).To(BeTrue())
		})
	})
})
