// Copyright 2018-2022 CERN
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

package jsoncs3_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	gatewayv1beta1 "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	groupv1beta1 "github.com/cs3org/go-cs3apis/cs3/identity/group/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	collaboration "github.com/cs3org/go-cs3apis/cs3/sharing/collaboration/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	providerv1beta1 "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/conversions"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	sharespkg "github.com/opencloud-eu/opencloud/reva/pkg/share"
	"github.com/opencloud-eu/opencloud/reva/pkg/share/manager/jsoncs3"
	"github.com/opencloud-eu/opencloud/reva/pkg/share/manager/jsoncs3/sharecache"
	"github.com/opencloud-eu/opencloud/reva/pkg/share/manager/jsoncs3/shareid"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/utils/metadata"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/testing/protocmp"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Jsoncs3", func() {
	var (
		user1 = &userpb.User{
			Id: &userpb.UserId{
				Idp:      "https://localhost:9200",
				OpaqueId: "admin",
			},
		}
		user2 = &userpb.User{
			Id: &userpb.UserId{
				Idp:      "https://localhost:9200",
				OpaqueId: "einstein",
			},
			Groups: []string{"group1"},
		}

		sharedResource = &providerv1beta1.ResourceInfo{
			Id: &providerv1beta1.ResourceId{
				StorageId: "storageid",
				SpaceId:   "spaceid",
				OpaqueId:  "opaqueid",
			},
		}

		sharedResource2 = &providerv1beta1.ResourceInfo{
			Id: &providerv1beta1.ResourceId{
				StorageId: "storageid2",
				SpaceId:   "spaceid2",
				OpaqueId:  "opaqueid2",
			},
		}

		grantee = &userpb.User{
			Id:     user2.Id,
			Groups: []string{"users"},
		}
		grant *collaboration.ShareGrant

		groupGrant = &collaboration.ShareGrant{
			Grantee: &provider.Grantee{
				Type: provider.GranteeType_GRANTEE_TYPE_GROUP,
				Id: &provider.Grantee_GroupId{GroupId: &groupv1beta1.GroupId{
					OpaqueId: "group1",
				}},
			},
			Permissions: &collaboration.SharePermissions{
				Permissions: &providerv1beta1.ResourcePermissions{
					InitiateFileUpload: false,
				},
			},
		}
		storage metadata.Storage
		client  *mocks.GatewayAPIClient
		tmpdir  string
		m       *jsoncs3.Manager

		ctx        = ctxpkg.ContextSetUser(context.Background(), user1)
		granteeCtx = ctxpkg.ContextSetUser(context.Background(), user2)
		otherCtx   = ctxpkg.ContextSetUser(context.Background(), &userpb.User{Id: &userpb.UserId{OpaqueId: "otheruser"}})

		// helper functions
		shareBykey = func(key *collaboration.ShareKey) *collaboration.Share {
			s, err := m.GetShare(ctx, &collaboration.ShareReference{
				Spec: &collaboration.ShareReference_Key{
					Key: key,
				},
			})
			ExpectWithOffset(1, err).ToNot(HaveOccurred())
			ExpectWithOffset(1, s).ToNot(BeNil())
			return s
		}

		mockStat = func(ref *provider.Reference, info *provider.ResourceInfo) {
			client.On("Stat", mock.Anything, mock.MatchedBy(func(req *provider.StatRequest) bool {
				return utils.ResourceIDEqual(req.Ref.ResourceId, ref.ResourceId) &&
					(ref.Path == "" || req.Ref.Path == ref.Path)
			})).Return(&provider.StatResponse{
				Status: status.NewOK(ctx),
				Info:   info,
			}, nil)
		}
	)

	BeforeEach(func() {
		grant = &collaboration.ShareGrant{
			Grantee: &provider.Grantee{
				Type: provider.GranteeType_GRANTEE_TYPE_USER,
				Id:   &provider.Grantee_UserId{UserId: grantee.GetId()},
			},
			Permissions: &collaboration.SharePermissions{
				Permissions: &providerv1beta1.ResourcePermissions{
					InitiateFileUpload: false,
				},
			},
		}

		var err error
		tmpdir, err = os.MkdirTemp("", "jsoncs3-test")
		Expect(err).ToNot(HaveOccurred())

		err = os.MkdirAll(tmpdir, 0755)
		Expect(err).ToNot(HaveOccurred())

		storage, err = metadata.NewDiskStorage(tmpdir)
		Expect(err).ToNot(HaveOccurred())

		pool.RemoveSelector("GatewaySelector" + "eu.opencloud.api.gateway")
		client = &mocks.GatewayAPIClient{}
		gatewaySelector := pool.GetSelector[gatewayv1beta1.GatewayAPIClient](
			"GatewaySelector",
			"eu.opencloud.api.gateway",
			func(cc grpc.ClientConnInterface) gatewayv1beta1.GatewayAPIClient {
				return client
			},
		)
		m, err = jsoncs3.New(storage, nil, gatewaySelector, 0, nil, 0)
		Expect(err).ToNot(HaveOccurred())
		m.SkipMigrations()
	})

	AfterEach(func() {
		if tmpdir != "" {
			os.RemoveAll(tmpdir)
		}
	})

	Describe("Load", func() {
		It("loads shares including state and mountpoint information", func() {

			sharesChan := make(chan *collaboration.Share)
			receivedChan := make(chan sharespkg.ReceivedShareWithUser)

			share := &collaboration.Share{
				Id:         &collaboration.ShareId{OpaqueId: "1iaeiae$vlcvlcvlc!pzbpzbpzb"},
				ResourceId: &provider.ResourceId{StorageId: "1iaeiae", SpaceId: "vlcvlcvlc", OpaqueId: "abcd"},
				Creator:    user1.GetId(),
				Grantee: &provider.Grantee{
					Type: provider.GranteeType_GRANTEE_TYPE_USER,
					Id:   &provider.Grantee_UserId{UserId: grantee.GetId()},
				},
				Permissions: &collaboration.SharePermissions{
					Permissions: &provider.ResourcePermissions{
						GetPath:              true,
						InitiateFileDownload: true,
						ListFileVersions:     true,
						ListContainer:        true,
						Stat:                 true,
					},
				},
			}

			wg := sync.WaitGroup{}
			wg.Add(2)
			go func() {
				err := m.Load(ctx, sharesChan, receivedChan)
				Expect(err).ToNot(HaveOccurred())
				wg.Done()
			}()
			go func() {
				sharesChan <- share
				close(sharesChan)
				close(receivedChan)
				wg.Done()
			}()
			wg.Wait()
			Eventually(sharesChan).Should(BeClosed())
			Eventually(receivedChan).Should(BeClosed())

			s, err := m.GetShare(ctx, &collaboration.ShareReference{Spec: &collaboration.ShareReference_Id{
				Id: share.Id,
			}})

			Expect(err).ToNot(HaveOccurred())
			Expect(s.ResourceId.OpaqueId).To(Equal(share.ResourceId.OpaqueId))
		})
	})

	Describe("Share", func() {
		It("fails if the share already exists", func() {
			_, err := m.Share(ctx, sharedResource, grant)
			Expect(err).ToNot(HaveOccurred())
			_, err = m.Share(ctx, sharedResource, grant)
			Expect(err).To(HaveOccurred())
		})

		It("creates a user share", func() {
			share, err := m.Share(ctx, sharedResource, grant)
			Expect(err).ToNot(HaveOccurred())

			Expect(share).ToNot(BeNil())
			Expect(share.ResourceId).To(Equal(sharedResource.Id))
		})

		It("creates a group share", func() {
			share, err := m.Share(ctx, sharedResource, groupGrant)
			Expect(err).ToNot(HaveOccurred())

			Expect(share).ToNot(BeNil())
			Expect(share.ResourceId).To(Equal(sharedResource.Id))
		})

		It("persists the share", func() {
			_, err := m.Share(ctx, sharedResource, grant)
			Expect(err).ToNot(HaveOccurred())

			s := shareBykey(&collaboration.ShareKey{
				ResourceId: sharedResource.Id,
				Grantee:    grant.Grantee,
			})
			Expect(s).ToNot(BeNil())

			m, err = jsoncs3.New(storage, nil, nil, 0, nil, 0) // Reset in-memory cache
			Expect(err).ToNot(HaveOccurred())
			m.SkipMigrations()

			s = shareBykey(&collaboration.ShareKey{
				ResourceId: sharedResource.Id,
				Grantee:    grant.Grantee,
			})
			Expect(s).ToNot(BeNil())
		})
	})

	Context("with a space manager", func() {
		var (
			share *collaboration.Share

			manager = &userpb.User{
				Id: &userpb.UserId{
					Idp:      "https://localhost:9200",
					OpaqueId: "spacemanager",
				},
			}
			managerCtx context.Context
		)

		BeforeEach(func() {
			managerCtx = ctxpkg.ContextSetUser(context.Background(), manager)

			var err error
			share, err = m.Share(ctx, sharedResource, grant)
			Expect(err).ToNot(HaveOccurred())

			_, err = m.Share(ctx, &providerv1beta1.ResourceInfo{
				Id: &providerv1beta1.ResourceId{
					StorageId: "storageid",
					SpaceId:   "spaceid",
					OpaqueId:  "spaceid",
				},
			}, &collaboration.ShareGrant{
				Grantee: &providerv1beta1.Grantee{
					Type: provider.GranteeType_GRANTEE_TYPE_USER,
					Id:   &providerv1beta1.Grantee_UserId{UserId: manager.Id},
				},
				Permissions: &collaboration.SharePermissions{
					Permissions: conversions.NewManagerRole().CS3ResourcePermissions(),
				},
			})
			Expect(err).ToNot(HaveOccurred())
		})

		Describe("ListShares", func() {
			BeforeEach(func() {
				mockStat(
					&provider.Reference{ResourceId: sharedResource.Id},
					&providerv1beta1.ResourceInfo{PermissionSet: &providerv1beta1.ResourcePermissions{ListGrants: true}},
				)
			})
			It("returns the share requested by id even though it's not owned or created by the manager", func() {

				shares, err := m.ListShares(managerCtx, []*collaboration.Filter{
					{
						Type: collaboration.Filter_TYPE_RESOURCE_ID,
						Term: &collaboration.Filter_ResourceId{
							ResourceId: sharedResource.Id,
						},
					},
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(shares).To(HaveLen(1))
				Expect(shares[0].Id).To(Equal(share.Id))
			})
		})

		Describe("Unshare", func() {
			It("removes a share created by another user when the manager has RemoveGrant permission", func() {
				mockStat(
					&provider.Reference{ResourceId: sharedResource.Id},
					&providerv1beta1.ResourceInfo{PermissionSet: &providerv1beta1.ResourcePermissions{RemoveGrant: true}},
				)

				err := m.Unshare(managerCtx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Id{
						Id: &collaboration.ShareId{
							OpaqueId: share.Id.OpaqueId,
						},
					},
				})
				Expect(err).ToNot(HaveOccurred())
			})

			It("does not remove a share created by another user when the manager lacks RemoveGrant permission", func() {
				mockStat(
					&provider.Reference{ResourceId: sharedResource.Id},
					&providerv1beta1.ResourceInfo{PermissionSet: &providerv1beta1.ResourcePermissions{RemoveGrant: false}},
				)

				err := m.Unshare(managerCtx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Id{
						Id: &collaboration.ShareId{
							OpaqueId: share.Id.OpaqueId,
						},
					},
				})
				Expect(err).To(HaveOccurred())
			})
		})
	})

	Context("with an existing share", func() {
		var (
			share    *collaboration.Share
			shareRef *collaboration.ShareReference
		)

		BeforeEach(func() {
			var err error
			share, err = m.Share(ctx, sharedResource, grant)
			Expect(err).ToNot(HaveOccurred())

			shareRef = &collaboration.ShareReference{
				Spec: &collaboration.ShareReference_Id{
					Id: &collaboration.ShareId{
						OpaqueId: share.Id.OpaqueId,
					},
				},
			}

		})

		Describe("GetShare", func() {
			BeforeEach(func() {
				mockStat(
					&provider.Reference{ResourceId: sharedResource.Id},
					&providerv1beta1.ResourceInfo{PermissionSet: &providerv1beta1.ResourcePermissions{ListGrants: false}},
				)
			})
			It("handles unknown ids", func() {
				s, err := m.GetShare(ctx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Id{
						Id: &collaboration.ShareId{
							OpaqueId: "unknown-id",
						},
					},
				})
				Expect(s).To(BeNil())
				Expect(err).To(HaveOccurred())
			})

			It("returns not found for ids that are no share ids", func() {
				s, err := m.GetShare(ctx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Id{
						Id: &collaboration.ShareId{
							OpaqueId: "public-link-id",
						},
					},
				})
				Expect(s).To(BeNil())
				Expect(err).To(BeAssignableToTypeOf(errtypes.NotFound("")))
			})

			It("handles unknown keys", func() {
				s, err := m.GetShare(ctx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Key{
						Key: &collaboration.ShareKey{
							ResourceId: &providerv1beta1.ResourceId{
								OpaqueId: "unknown",
							},
							Grantee: grant.Grantee,
						},
					},
				})
				Expect(s).To(BeNil())
				Expect(err).To(HaveOccurred())
			})

			It("considers the resource id part of the key", func() {
				s, err := m.GetShare(ctx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Key{
						Key: &collaboration.ShareKey{
							ResourceId: &providerv1beta1.ResourceId{
								StorageId: "storageid",
								SpaceId:   "spaceid",
								OpaqueId:  "unknown",
							},
							Grantee: grant.Grantee,
						},
					},
				})
				Expect(s).To(BeNil())
				Expect(err).To(HaveOccurred())
			})

			It("retrieves an existing share by id", func() {
				s, err := m.GetShare(ctx, shareRef)
				Expect(err).ToNot(HaveOccurred())
				Expect(s).ToNot(BeNil())
				Expect(share.ResourceId).To(Equal(sharedResource.Id))
			})

			It("retrieves an existing share by key", func() {
				s := shareBykey(&collaboration.ShareKey{
					ResourceId: sharedResource.Id,
					Grantee:    grant.Grantee,
				})
				Expect(s.ResourceId).To(BeComparableTo(sharedResource.Id, protocmp.Transform()))
				Expect(s.Id.OpaqueId).To(Equal(share.Id.OpaqueId))
			})

			It("reloads the provider cache when it is outdated", func() {
				s, err := m.GetShare(ctx, shareRef)
				Expect(err).ToNot(HaveOccurred())
				Expect(s).ToNot(BeNil())
				Expect(s.Permissions.Permissions.InitiateFileUpload).To(BeFalse())

				// Change providercache on disk
				spaces, ok := m.Cache.Providers.Load("storageid")
				Expect(ok).To(BeTrue())
				cache, ok := spaces.Spaces.Load("spaceid")
				Expect(ok).To(BeTrue())
				cache.Shares[share.Id.OpaqueId].Permissions.Permissions.InitiateFileUpload = true
				bytes, err := json.Marshal(cache)
				Expect(err).ToNot(HaveOccurred())
				Expect(storage.SimpleUpload(context.Background(), "storages/storageid/spaceid.json", bytes)).To(Succeed())
				Expect(err).ToNot(HaveOccurred())

				// Reset providercache in memory
				cache.Shares[share.Id.OpaqueId].Permissions.Permissions.InitiateFileUpload = false

				// Set local cache etag to something other then on disk
				cache.Etag = "reset1" // trigger reload
				s, err = m.GetShare(ctx, shareRef)
				Expect(err).ToNot(HaveOccurred())
				Expect(s).ToNot(BeNil())
				Expect(s.Permissions.Permissions.InitiateFileUpload).To(BeTrue())
			})

			It("loads the cache when it doesn't have an entry", func() {
				m, err := jsoncs3.New(storage, nil, nil, 0, nil, 0) // Reset in-memory cache
				Expect(err).ToNot(HaveOccurred())
				m.SkipMigrations()

				s, err := m.GetShare(ctx, shareRef)
				Expect(err).ToNot(HaveOccurred())
				Expect(s).ToNot(BeNil())
			})

			It("does not return other users' shares", func() {
				s, err := m.GetShare(otherCtx, shareRef)
				Expect(err).To(HaveOccurred())
				Expect(s).To(BeNil())
			})
		})

		Describe("UnShare", func() {
			BeforeEach(func() {
				mockStat(
					&provider.Reference{ResourceId: sharedResource.Id},
					&providerv1beta1.ResourceInfo{PermissionSet: &providerv1beta1.ResourcePermissions{RemoveGrant: false}},
				)
			})
			It("removes an existing share", func() {
				err := m.Unshare(ctx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Id{
						Id: &collaboration.ShareId{
							OpaqueId: share.Id.OpaqueId,
						},
					},
				})
				Expect(err).ToNot(HaveOccurred())

				s, err := m.GetShare(ctx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Key{
						Key: &collaboration.ShareKey{
							ResourceId: sharedResource.Id,
							Grantee:    grant.Grantee,
						},
					},
				})
				Expect(err).To(HaveOccurred())
				Expect(s).To(BeNil())
			})

			It("removes an existing share from the storage", func() {
				err := m.Unshare(ctx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Id{
						Id: &collaboration.ShareId{
							OpaqueId: share.Id.OpaqueId,
						},
					},
				})
				Expect(err).ToNot(HaveOccurred())

				m, err = jsoncs3.New(storage, nil, nil, 0, nil, 0) // Reset in-memory cache
				Expect(err).ToNot(HaveOccurred())
				m.SkipMigrations()

				s, err := m.GetShare(ctx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Key{
						Key: &collaboration.ShareKey{
							ResourceId: sharedResource.Id,
							Grantee:    grant.Grantee,
						},
					},
				})
				Expect(err).To(HaveOccurred())
				Expect(s).To(BeNil())
			})
		})

		Describe("UpdateShare", func() {
			BeforeEach(func() {
				mockStat(
					&provider.Reference{ResourceId: sharedResource.Id},
					&providerv1beta1.ResourceInfo{PermissionSet: &providerv1beta1.ResourcePermissions{ListGrants: false}},
				)
			})
			It("does not update shares of other users", func() {
				_, err := m.UpdateShare(otherCtx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Id{
						Id: &collaboration.ShareId{
							OpaqueId: share.Id.OpaqueId,
						},
					},
				}, &collaboration.SharePermissions{
					Permissions: &providerv1beta1.ResourcePermissions{
						InitiateFileUpload: true,
					},
				}, nil, nil)
				Expect(err).To(HaveOccurred())
			})

			It("updates an existing share", func() {
				s := shareBykey(&collaboration.ShareKey{
					ResourceId: sharedResource.Id,
					Grantee:    grant.Grantee,
				})
				Expect(s.GetPermissions().GetPermissions().InitiateFileUpload).To(BeFalse())

				// enhance privileges
				us, err := m.UpdateShare(ctx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Id{
						Id: &collaboration.ShareId{
							OpaqueId: share.Id.OpaqueId,
						},
					},
				}, &collaboration.SharePermissions{
					Permissions: &providerv1beta1.ResourcePermissions{
						InitiateFileUpload: true,
					},
				}, nil, nil)
				Expect(err).ToNot(HaveOccurred())
				Expect(us).ToNot(BeNil())
				Expect(us.GetPermissions().GetPermissions().InitiateFileUpload).To(BeTrue())

				s = shareBykey(&collaboration.ShareKey{
					ResourceId: sharedResource.Id,
					Grantee:    grant.Grantee,
				})
				Expect(s.GetPermissions().GetPermissions().InitiateFileUpload).To(BeTrue())

				// reduce privileges
				us, err = m.UpdateShare(ctx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Id{
						Id: &collaboration.ShareId{
							OpaqueId: share.Id.OpaqueId,
						},
					},
				}, &collaboration.SharePermissions{
					Permissions: &providerv1beta1.ResourcePermissions{
						InitiateFileUpload: false,
					},
				}, nil, nil)
				Expect(err).ToNot(HaveOccurred())
				Expect(us).ToNot(BeNil())
				Expect(us.GetPermissions().GetPermissions().InitiateFileUpload).To(BeFalse())

				s = shareBykey(&collaboration.ShareKey{
					ResourceId: sharedResource.Id,
					Grantee:    grant.Grantee,
				})
				Expect(s.GetPermissions().GetPermissions().InitiateFileUpload).To(BeFalse())
			})

			It("persists the change", func() {
				s := shareBykey(&collaboration.ShareKey{
					ResourceId: sharedResource.Id,
					Grantee:    grant.Grantee,
				})
				Expect(s.GetPermissions().GetPermissions().InitiateFileUpload).To(BeFalse())

				// enhance privileges
				us, err := m.UpdateShare(ctx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Id{
						Id: &collaboration.ShareId{
							OpaqueId: share.Id.OpaqueId,
						},
					},
				}, &collaboration.SharePermissions{
					Permissions: &providerv1beta1.ResourcePermissions{
						InitiateFileUpload: true,
					},
				}, nil, nil)
				Expect(err).ToNot(HaveOccurred())
				Expect(us).ToNot(BeNil())
				Expect(us.GetPermissions().GetPermissions().InitiateFileUpload).To(BeTrue())

				m, err = jsoncs3.New(storage, nil, nil, 0, nil, 0) // Reset in-memory cache
				Expect(err).ToNot(HaveOccurred())
				m.SkipMigrations()

				s = shareBykey(&collaboration.ShareKey{
					ResourceId: sharedResource.Id,
					Grantee:    grant.Grantee,
				})
				Expect(s.GetPermissions().GetPermissions().InitiateFileUpload).To(BeTrue())
			})
		})

		Describe("ListShares", func() {
			It("lists an existing share", func() {
				shares, err := m.ListShares(ctx, nil)
				Expect(err).ToNot(HaveOccurred())
				Expect(shares).To(HaveLen(1))

				Expect(shares[0].Id).To(Equal(share.Id))
			})

			It("syncronizes the provider cache before listing", func() {
				shares, err := m.ListShares(ctx, nil)
				Expect(err).ToNot(HaveOccurred())
				Expect(len(shares)).To(Equal(1))
				Expect(shares[0].Id.OpaqueId).To(Equal(share.Id.OpaqueId))
				Expect(shares[0].Permissions.Permissions.InitiateFileUpload).To(BeFalse())

				// Change providercache on disk
				spaces, ok := m.Cache.Providers.Load("storageid")
				Expect(ok).To(BeTrue())
				cache, ok := spaces.Spaces.Load("spaceid")
				Expect(ok).To(BeTrue())
				cache.Shares[share.Id.OpaqueId].Permissions.Permissions.InitiateFileUpload = true
				bytes, err := json.Marshal(cache)
				Expect(err).ToNot(HaveOccurred())
				Expect(storage.SimpleUpload(context.Background(), "storages/storageid/spaceid.json", bytes)).To(Succeed())
				Expect(err).ToNot(HaveOccurred())

				// Reset providercache in memory
				cache.Shares[share.Id.OpaqueId].Permissions.Permissions.InitiateFileUpload = false

				cache.Etag = "reset1" // trigger reload
				shares, err = m.ListShares(ctx, nil)
				Expect(err).ToNot(HaveOccurred())
				Expect(len(shares)).To(Equal(1))
				Expect(shares[0].Id.OpaqueId).To(Equal(share.Id.OpaqueId))
				Expect(shares[0].Permissions.Permissions.InitiateFileUpload).To(BeTrue())
			})

			It("syncronizes the share cache before listing", func() {
				shares, err := m.ListShares(ctx, nil)
				Expect(err).ToNot(HaveOccurred())
				Expect(len(shares)).To(Equal(1))

				// Add a second cache to the provider cache so it can be referenced
				secondShareID := "storageid" + shareid.IDDelimiter + "spaceid" + shareid.IDDelimiter + "secondshare"
				Expect(m.Cache.Add(ctx, "storageid", "spaceid", secondShareID, &collaboration.Share{
					Id:      &collaboration.ShareId{OpaqueId: secondShareID},
					Creator: user1.Id,
				})).To(Succeed())

				cache := sharecache.UserShareCache{
					Etag: "etag1",
					UserShares: map[string]*sharecache.SpaceShareIDs{
						"storageid" + shareid.IDDelimiter + "spaceid": {
							IDs: map[string]struct{}{
								shares[0].Id.OpaqueId: {},
								"storageid" + shareid.IDDelimiter + "spaceid" + shareid.IDDelimiter + "secondshare": {},
							},
						},
					},
				}
				bytes, err := json.Marshal(cache)
				Expect(err).ToNot(HaveOccurred())
				err = os.WriteFile(filepath.Join(tmpdir, "users/admin/created.json"), bytes, 0x755)
				Expect(err).ToNot(HaveOccurred())

				cc, _ := m.CreatedCache.UserShares.Load("admin")
				cc.Etag = "reset1" // trigger reload
				shares, err = m.ListShares(ctx, nil)
				Expect(err).ToNot(HaveOccurred())
				Expect(len(shares)).To(Equal(2))
			})

			It("filters by resource id", func() {
				shares, err := m.ListShares(ctx, []*collaboration.Filter{
					{
						Type: collaboration.Filter_TYPE_RESOURCE_ID,
						Term: &collaboration.Filter_ResourceId{
							ResourceId: &providerv1beta1.ResourceId{
								StorageId: "storageid",
								SpaceId:   "spaceid",
								OpaqueId:  "somethingelse",
							},
						},
					},
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(shares).To(HaveLen(0))
			})
		})

		Describe("ListReceivedShares", func() {
			It("lists the received shares", func() {
				received, err := m.ListReceivedShares(granteeCtx, []*collaboration.Filter{}, nil)
				Expect(err).ToNot(HaveOccurred())
				Expect(len(received)).To(Equal(1))
				Expect(received[0].Share.ResourceId).To(BeComparableTo(sharedResource.Id, protocmp.Transform()))
				Expect(received[0].State).To(Equal(collaboration.ShareState_SHARE_STATE_PENDING))
			})

			It("syncronizes the provider cache before listing", func() {
				received, err := m.ListReceivedShares(granteeCtx, []*collaboration.Filter{}, nil)
				Expect(err).ToNot(HaveOccurred())
				Expect(len(received)).To(Equal(1))
				Expect(received[0].Share.Permissions.Permissions.InitiateFileUpload).To(BeFalse())

				// Change providercache on disk
				spaces, ok := m.Cache.Providers.Load("storageid")
				Expect(ok).To(BeTrue())
				cache, ok := spaces.Spaces.Load("spaceid")
				Expect(ok).To(BeTrue())
				cache.Shares[share.Id.OpaqueId].Permissions.Permissions.InitiateFileUpload = true
				bytes, err := json.Marshal(cache)
				Expect(err).ToNot(HaveOccurred())
				Expect(storage.SimpleUpload(context.Background(), "storages/storageid/spaceid.json", bytes)).To(Succeed())
				Expect(err).ToNot(HaveOccurred())

				// Reset providercache in memory
				cache.Shares[share.Id.OpaqueId].Permissions.Permissions.InitiateFileUpload = false

				cache.Etag = "reset1" // trigger reload
				received, err = m.ListReceivedShares(granteeCtx, []*collaboration.Filter{}, nil)
				Expect(err).ToNot(HaveOccurred())
				Expect(len(received)).To(Equal(1))
				Expect(received[0].Share.Permissions.Permissions.InitiateFileUpload).To(BeTrue())
			})

			It("syncronizes the user received cache before listing", func() {
				m, err := jsoncs3.New(storage, nil, nil, 0, nil, 0) // Reset in-memory cache
				Expect(err).ToNot(HaveOccurred())
				m.SkipMigrations()

				received, err := m.ListReceivedShares(granteeCtx, []*collaboration.Filter{}, nil)
				Expect(err).ToNot(HaveOccurred())
				Expect(len(received)).To(Equal(1))
			})

			It("filters by resource id", func() {
				share2, err := m.Share(ctx, sharedResource2, grant)
				Expect(err).ToNot(HaveOccurred())

				received, err := m.ListReceivedShares(granteeCtx, []*collaboration.Filter{}, nil)
				Expect(err).ToNot(HaveOccurred())
				Expect(len(received)).To(Equal(2))

				received, err = m.ListReceivedShares(granteeCtx, []*collaboration.Filter{
					{
						Type: collaboration.Filter_TYPE_RESOURCE_ID,
						Term: &collaboration.Filter_ResourceId{
							ResourceId: sharedResource.Id,
						},
					},
				}, nil)
				Expect(err).ToNot(HaveOccurred())
				Expect(len(received)).To(Equal(1))
				Expect(received[0].Share.ResourceId).To(BeComparableTo(sharedResource.Id, protocmp.Transform()))
				Expect(received[0].State).To(Equal(collaboration.ShareState_SHARE_STATE_PENDING))
				Expect(received[0].Share.Id).To(Equal(share.Id))

				received, err = m.ListReceivedShares(granteeCtx, []*collaboration.Filter{
					{
						Type: collaboration.Filter_TYPE_RESOURCE_ID,
						Term: &collaboration.Filter_ResourceId{
							ResourceId: sharedResource2.Id,
						},
					},
				}, nil)
				Expect(err).ToNot(HaveOccurred())
				Expect(len(received)).To(Equal(1))
				Expect(received[0].Share.ResourceId).To(BeComparableTo(sharedResource2.Id, protocmp.Transform()))
				Expect(received[0].State).To(Equal(collaboration.ShareState_SHARE_STATE_PENDING))
				Expect(received[0].Share.Id).To(Equal(share2.Id))
			})

			Context("with a group share", func() {
				var (
					gshare *collaboration.Share
				)

				BeforeEach(func() {
					var err error
					gshare, err = m.Share(ctx, sharedResource, groupGrant)
					Expect(err).ToNot(HaveOccurred())
				})

				It("lists the group share", func() {
					received, err := m.ListReceivedShares(granteeCtx, []*collaboration.Filter{}, nil)
					Expect(err).ToNot(HaveOccurred())
					Expect(len(received)).To(Equal(2))
					ids := []string{}
					for _, s := range received {
						ids = append(ids, s.Share.Id.OpaqueId)
					}
					Expect(ids).To(ConsistOf(share.Id.OpaqueId, gshare.Id.OpaqueId))
				})

				It("syncronizes the group received cache before listing", func() {
					m, err := jsoncs3.New(storage, nil, nil, 0, nil, 0) // Reset in-memory cache
					Expect(err).ToNot(HaveOccurred())
					m.SkipMigrations()

					received, err := m.ListReceivedShares(granteeCtx, []*collaboration.Filter{}, nil)
					Expect(err).ToNot(HaveOccurred())
					Expect(len(received)).To(Equal(2))
					ids := []string{}
					for _, s := range received {
						ids = append(ids, s.Share.Id.OpaqueId)
					}
					Expect(ids).To(ConsistOf(share.Id.OpaqueId, gshare.Id.OpaqueId))
				})

				It("merges the user state with the group share", func() {
					rs, err := m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
						Spec: &collaboration.ShareReference_Id{
							Id: gshare.Id,
						},
					})
					Expect(err).ToNot(HaveOccurred())

					rs.State = collaboration.ShareState_SHARE_STATE_ACCEPTED
					_, err = m.UpdateReceivedShare(granteeCtx, rs, &fieldmaskpb.FieldMask{Paths: []string{"state"}}, nil)
					Expect(err).ToNot(HaveOccurred())

					received, err := m.ListReceivedShares(granteeCtx, []*collaboration.Filter{}, nil)
					Expect(err).ToNot(HaveOccurred())
					Expect(len(received)).To(Equal(2))
				})
			})
		})

		Describe("GetReceivedShare", func() {
			It("gets the state", func() {
				rs, err := m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Id{
						Id: share.Id,
					},
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(rs.State).To(Equal(collaboration.ShareState_SHARE_STATE_PENDING))
			})

			It("syncs the cache", func() {
				m, err := jsoncs3.New(storage, nil, nil, 0, nil, 0) // Reset in-memory cache
				Expect(err).ToNot(HaveOccurred())
				m.SkipMigrations()

				rs, err := m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Id{
						Id: share.Id,
					},
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(rs.State).To(Equal(collaboration.ShareState_SHARE_STATE_PENDING))
			})

			Context("with a group share", func() {
				var (
					gshare *collaboration.Share
				)

				BeforeEach(func() {
					var err error
					gshare, err = m.Share(ctx, sharedResource, groupGrant)
					Expect(err).ToNot(HaveOccurred())
				})

				It("gets the group share", func() {
					rs, err := m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
						Spec: &collaboration.ShareReference_Id{
							Id: gshare.Id,
						},
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(rs).ToNot(BeNil())
				})

				It("syncs the cache", func() {
					m, err := jsoncs3.New(storage, nil, nil, 0, nil, 0) // Reset in-memory cache
					Expect(err).ToNot(HaveOccurred())
					m.SkipMigrations()

					rs, err := m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
						Spec: &collaboration.ShareReference_Id{
							Id: gshare.Id,
						},
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(rs).ToNot(BeNil())
				})
			})
		})

		Describe("UpdateReceivedShare", func() {
			It("updates the state", func() {
				rs, err := m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Id{
						Id: share.Id,
					},
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(rs.State).To(Equal(collaboration.ShareState_SHARE_STATE_PENDING))

				rs.State = collaboration.ShareState_SHARE_STATE_ACCEPTED
				rs, err = m.UpdateReceivedShare(granteeCtx, rs, &fieldmaskpb.FieldMask{Paths: []string{"state"}}, nil)
				Expect(err).ToNot(HaveOccurred())
				Expect(rs.State).To(Equal(collaboration.ShareState_SHARE_STATE_ACCEPTED))

				rs, err = m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Id{
						Id: share.Id,
					},
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(rs.State).To(Equal(collaboration.ShareState_SHARE_STATE_ACCEPTED))
			})

			It("updates the mountpoint", func() {
				rs, err := m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Id{
						Id: share.Id,
					},
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(rs.MountPoint).To(BeNil())

				rs.MountPoint = &providerv1beta1.Reference{
					Path: "newMP",
				}
				rs, err = m.UpdateReceivedShare(granteeCtx, rs, &fieldmaskpb.FieldMask{Paths: []string{"mount_point"}}, nil)
				Expect(err).ToNot(HaveOccurred())
				Expect(rs.MountPoint.Path).To(Equal("newMP"))

				rs, err = m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Id{
						Id: share.Id,
					},
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(rs.MountPoint.Path).To(Equal("newMP"))
				Expect(rs.Hidden).To(Equal(false))
			})

			It("hides the share", func() {
				rs, err := m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Id{
						Id: share.Id,
					},
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(rs.MountPoint).To(BeNil())

				rs.MountPoint = &providerv1beta1.Reference{
					Path: "newMP",
				}
				rs.Hidden = true

				rs, err = m.UpdateReceivedShare(granteeCtx, rs, &fieldmaskpb.FieldMask{Paths: []string{"hidden", "mount_point"}}, nil)
				Expect(err).ToNot(HaveOccurred())
				Expect(rs.MountPoint.Path).To(Equal("newMP"))
				Expect(rs.Hidden).To(Equal(true))

				rs, err = m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Id{
						Id: share.Id,
					},
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(rs.MountPoint.Path).To(Equal("newMP"))
				Expect(rs.Hidden).To(Equal(true))
			})

			It("handles invalid field masks", func() {
				rs, err := m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
					Spec: &collaboration.ShareReference_Id{
						Id: share.Id,
					},
				})
				Expect(err).ToNot(HaveOccurred())

				_, err = m.UpdateReceivedShare(granteeCtx, rs, &fieldmaskpb.FieldMask{Paths: []string{"invalid"}}, nil)
				Expect(err).To(HaveOccurred())
			})

			Context("with a group share", func() {
				var (
					gshare *collaboration.Share
				)

				BeforeEach(func() {
					var err error
					gshare, err = m.Share(ctx, sharedResource, groupGrant)
					Expect(err).ToNot(HaveOccurred())
				})

				It("updates the received group share", func() {
					rs, err := m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
						Spec: &collaboration.ShareReference_Id{
							Id: gshare.Id,
						},
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(rs.State).To(Equal(collaboration.ShareState_SHARE_STATE_PENDING))

					rs.State = collaboration.ShareState_SHARE_STATE_ACCEPTED
					rs, err = m.UpdateReceivedShare(granteeCtx, rs, &fieldmaskpb.FieldMask{Paths: []string{"state"}}, nil)
					Expect(err).ToNot(HaveOccurred())
					Expect(rs.State).To(Equal(collaboration.ShareState_SHARE_STATE_ACCEPTED))

					rs, err = m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
						Spec: &collaboration.ShareReference_Id{
							Id: gshare.Id,
						},
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(rs.State).To(Equal(collaboration.ShareState_SHARE_STATE_ACCEPTED))
				})

				It("persists the change", func() {
					rs, err := m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
						Spec: &collaboration.ShareReference_Id{
							Id: gshare.Id,
						},
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(rs.State).To(Equal(collaboration.ShareState_SHARE_STATE_PENDING))

					rs.State = collaboration.ShareState_SHARE_STATE_ACCEPTED
					rs, err = m.UpdateReceivedShare(granteeCtx, rs, &fieldmaskpb.FieldMask{Paths: []string{"state"}}, nil)
					Expect(err).ToNot(HaveOccurred())
					Expect(rs.State).To(Equal(collaboration.ShareState_SHARE_STATE_ACCEPTED))

					m, err := jsoncs3.New(storage, nil, nil, 0, nil, 0) // Reset in-memory cache
					Expect(err).ToNot(HaveOccurred())
					m.SkipMigrations()

					rs, err = m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
						Spec: &collaboration.ShareReference_Id{
							Id: gshare.Id,
						},
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(rs.State).To(Equal(collaboration.ShareState_SHARE_STATE_ACCEPTED))
				})

				It("hides share and persists the change", func() {
					rs, err := m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
						Spec: &collaboration.ShareReference_Id{
							Id: gshare.Id,
						},
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(rs.State).To(Equal(collaboration.ShareState_SHARE_STATE_PENDING))

					rs.State = collaboration.ShareState_SHARE_STATE_ACCEPTED
					rs.Hidden = true
					rs, err = m.UpdateReceivedShare(granteeCtx, rs, &fieldmaskpb.FieldMask{Paths: []string{"state", "hidden"}}, nil)
					Expect(err).ToNot(HaveOccurred())
					Expect(rs.State).To(Equal(collaboration.ShareState_SHARE_STATE_ACCEPTED))
					Expect(rs.Hidden).To(Equal(true))

					m, err := jsoncs3.New(storage, nil, nil, 0, nil, 0) // Reset in-memory cache
					Expect(err).ToNot(HaveOccurred())
					m.SkipMigrations()

					rs, err = m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
						Spec: &collaboration.ShareReference_Id{
							Id: gshare.Id,
						},
					})
					Expect(rs.Hidden).To(Equal(true))
					Expect(err).ToNot(HaveOccurred())
					Expect(rs.State).To(Equal(collaboration.ShareState_SHARE_STATE_ACCEPTED))
				})

				It("hides and unhides the share and persists the change", func() {
					rs, err := m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
						Spec: &collaboration.ShareReference_Id{
							Id: gshare.Id,
						},
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(rs.State).To(Equal(collaboration.ShareState_SHARE_STATE_PENDING))

					rs.State = collaboration.ShareState_SHARE_STATE_ACCEPTED
					rs.Hidden = true
					rs, err = m.UpdateReceivedShare(granteeCtx, rs, &fieldmaskpb.FieldMask{Paths: []string{"state", "hidden"}}, nil)
					Expect(err).ToNot(HaveOccurred())
					Expect(rs.State).To(Equal(collaboration.ShareState_SHARE_STATE_ACCEPTED))
					Expect(rs.Hidden).To(Equal(true))

					m, err := jsoncs3.New(storage, nil, nil, 0, nil, 0) // Reset in-memory cache
					Expect(err).ToNot(HaveOccurred())
					m.SkipMigrations()

					rs, err = m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
						Spec: &collaboration.ShareReference_Id{
							Id: gshare.Id,
						},
					})
					Expect(rs.Hidden).To(Equal(true))
					Expect(err).ToNot(HaveOccurred())
					Expect(rs.State).To(Equal(collaboration.ShareState_SHARE_STATE_ACCEPTED))

					rs.Hidden = false
					rs, err = m.UpdateReceivedShare(granteeCtx, rs, &fieldmaskpb.FieldMask{Paths: []string{"state", "hidden"}}, nil)
					Expect(err).ToNot(HaveOccurred())
					Expect(rs.State).To(Equal(collaboration.ShareState_SHARE_STATE_ACCEPTED))
					Expect(rs.Hidden).To(Equal(false))

					rs, err = m.GetReceivedShare(granteeCtx, &collaboration.ShareReference{
						Spec: &collaboration.ShareReference_Id{
							Id: gshare.Id,
						},
					})
					Expect(rs.Hidden).To(Equal(false))
					Expect(err).ToNot(HaveOccurred())
					Expect(rs.State).To(Equal(collaboration.ShareState_SHARE_STATE_ACCEPTED))
				})
			})
		})
	})

	Describe("RemoveSharesOf", func() {
		var (
			userShare, groupShare, otherShare, otherSpaceShare *collaboration.Share
			child                                              = &providerv1beta1.ResourceInfo{
				Id: &providerv1beta1.ResourceId{StorageId: "storageid", SpaceId: "spaceid", OpaqueId: "child"},
			}
			other = &providerv1beta1.ResourceInfo{
				Id: &providerv1beta1.ResourceId{StorageId: "storageid", SpaceId: "spaceid", OpaqueId: "other"},
			}
		)

		BeforeEach(func() {
			var err error
			userShare, err = m.Share(ctx, sharedResource, grant)
			Expect(err).ToNot(HaveOccurred())
			groupShare, err = m.Share(ctx, child, groupGrant)
			Expect(err).ToNot(HaveOccurred())
			otherShare, err = m.Share(ctx, other, grant)
			Expect(err).ToNot(HaveOccurred())
			otherSpaceShare, err = m.Share(ctx, sharedResource2, grant)
			Expect(err).ToNot(HaveOccurred())
		})

		byID := func(s *collaboration.Share) *collaboration.ShareReference {
			return &collaboration.ShareReference{Spec: &collaboration.ShareReference_Id{Id: s.GetId()}}
		}

		It("removes the user and group shares of the resources and keeps the others", func() {
			Expect(m.RemoveSharesOf(context.Background(), events.ResourcesUnshared{IDs: []*provider.ResourceId{sharedResource.GetId(), child.GetId(), {StorageId: "storageid", SpaceId: "spaceid", OpaqueId: "unknown"}}})).To(Succeed())

			for _, gone := range []*collaboration.Share{userShare, groupShare} {
				_, err := m.GetShare(ctx, byID(gone))
				Expect(err).To(HaveOccurred())
			}
			for _, kept := range []*collaboration.Share{otherShare, otherSpaceShare} {
				_, err := m.GetShare(ctx, byID(kept))
				Expect(err).ToNot(HaveOccurred())
			}

			created, err := m.ListShares(ctx, nil)
			Expect(err).ToNot(HaveOccurred())
			Expect(created).To(HaveLen(2))

			received, err := m.ListReceivedShares(granteeCtx, []*collaboration.Filter{}, nil)
			Expect(err).ToNot(HaveOccurred())
			ids := []string{}
			for _, rs := range received {
				ids = append(ids, rs.GetShare().GetId().GetOpaqueId())
			}
			Expect(ids).To(ConsistOf(otherShare.GetId().GetOpaqueId(), otherSpaceShare.GetId().GetOpaqueId()))
		})

		It("keeps the shares created after the event", func() {
			Expect(m.RemoveSharesOf(context.Background(), events.ResourcesUnshared{
				IDs:       []*provider.ResourceId{sharedResource.GetId(), child.GetId()},
				Timestamp: utils.TimeToTS(utils.TSToTime(userShare.GetCtime()).Add(-time.Second)),
			})).To(Succeed())

			for _, kept := range []*collaboration.Share{userShare, groupShare} {
				_, err := m.GetShare(ctx, byID(kept))
				Expect(err).ToNot(HaveOccurred())
			}
		})

		It("reports shares it could not remove", func() {
			canceled, cancel := context.WithCancel(context.Background())
			cancel()
			var err error
			m, err = jsoncs3.New(&canceledStorage{Storage: storage}, nil, nil, 0, nil, 0)
			Expect(err).ToNot(HaveOccurred())
			m.SkipMigrations()
			Expect(m.RemoveSharesOf(canceled, events.ResourcesUnshared{IDs: []*provider.ResourceId{sharedResource.GetId()}})).To(MatchError(context.Canceled))
		})

		It("survives a cold cache", func() {
			Expect(m.RemoveSharesOf(context.Background(), events.ResourcesUnshared{IDs: []*provider.ResourceId{sharedResource.GetId()}})).To(Succeed())

			var err error
			m, err = jsoncs3.New(storage, nil, nil, 0, nil, 0)
			Expect(err).ToNot(HaveOccurred())
			m.SkipMigrations()

			_, err = m.GetShare(ctx, byID(userShare))
			Expect(err).To(HaveOccurred())
			_, err = m.GetShare(ctx, byID(otherShare))
			Expect(err).ToNot(HaveOccurred())
		})
	})
})

var _ = Describe("CleanupStaleShares", func() {
	It("returns a migration timeout", func() {
		tmpdir, err := os.MkdirTemp("", "jsoncs3-cleanup-test")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(os.RemoveAll, tmpdir)

		storage, err := metadata.NewDiskStorage(tmpdir)
		Expect(err).ToNot(HaveOccurred())
		m, err := jsoncs3.New(storage, nil, nil, 0, nil, 0)
		Expect(err).ToNot(HaveOccurred())

		// New initializes the metadata storage in the background. Wait for that
		// to finish, otherwise the context below can expire while the manager is
		// still initializing and CleanupStaleShares reports that instead of the
		// migration timeout.
		Eventually(m.Ready(), 10*time.Second).Should(BeClosed())

		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()

		err = m.CleanupStaleShares(ctx)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("share manager migrations did not complete"))
	})
})

type canceledStorage struct {
	metadata.Storage
}

func (s *canceledStorage) Download(ctx context.Context, req metadata.DownloadRequest) (*metadata.DownloadResponse, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return s.Storage.Download(ctx, req)
}
