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

package usershareprovider_test

import (
	"context"
	"path/filepath"
	"time"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	permissions "github.com/cs3org/go-cs3apis/cs3/permissions/v1beta1"
	rpcpb "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	collaborationpb "github.com/cs3org/go-cs3apis/cs3/sharing/collaboration/v1beta1"
	providerpb "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/pkg/errors"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/opencloud-eu/opencloud/reva/internal/grpc/services/usershareprovider"
	"github.com/opencloud-eu/opencloud/reva/pkg/conversions"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/permission"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/share"
	_ "github.com/opencloud-eu/opencloud/reva/pkg/share/manager/loader"
	"github.com/opencloud-eu/opencloud/reva/pkg/share/manager/registry"
	"github.com/opencloud-eu/opencloud/reva/pkg/share/mocks"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
)

var _ = Describe("user share provider service", func() {
	var (
		ctx                      context.Context
		provider                 collaborationpb.CollaborationAPIServer
		manager                  *mocks.Manager
		gatewayClient            *cs3mocks.GatewayAPIClient
		gatewaySelector          pool.Selectable[gateway.GatewayAPIClient]
		checkPermissionResponse  *permissions.CheckPermissionResponse
		guestMailWriteResponse   *permissions.CheckPermissionResponse
		statResourceResponse     *providerpb.StatResponse
		cs3permissionsNoAddGrant *providerpb.ResourcePermissions
		getShareResponse         *collaborationpb.Share

		alice = &userpb.User{
			Id: &userpb.UserId{
				OpaqueId: "alice",
				TenantId: "tenant1",
			},
			Username: "alice",
		}

		bob = &userpb.User{
			Id: &userpb.UserId{
				OpaqueId: "bob",
				TenantId: "tenant1",
			},
			Username: "bob",
		}

		carol = &userpb.User{
			Id: &userpb.UserId{
				OpaqueId: "carol",
				TenantId: "tenant2",
			},
			Username: "carol",
		}
	)
	cs3permissionsNoAddGrant = conversions.RoleFromName("manager").CS3ResourcePermissions()
	cs3permissionsNoAddGrant.AddGrant = false

	BeforeEach(func() {
		manager = &mocks.Manager{}

		registry.Register("mockManager", func(m map[string]interface{}, l *zerolog.Logger) (share.Manager, error) {
			return manager, nil
		})
		manager.On("UpdateShare", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(&collaborationpb.Share{}, nil)

		gatewayClient = &cs3mocks.GatewayAPIClient{}
		pool.RemoveSelector("GatewaySelector" + "any")
		gatewaySelector = pool.GetSelector[gateway.GatewayAPIClient](
			"GatewaySelector",
			"any",
			func(cc grpc.ClientConnInterface) gateway.GatewayAPIClient {
				return gatewayClient
			},
		)
		checkPermissionResponse = &permissions.CheckPermissionResponse{
			Status: status.NewOK(ctx),
		}
		guestMailWriteResponse = &permissions.CheckPermissionResponse{
			Status: status.NewOK(ctx),
		}
		gatewayClient.On("CheckPermission", mock.Anything, mock.MatchedBy(func(req *permissions.CheckPermissionRequest) bool {
			return req.GetPermission() == permission.GuestMailWrite
		})).Return(guestMailWriteResponse, nil)
		gatewayClient.On("CheckPermission", mock.Anything, mock.Anything).
			Return(checkPermissionResponse, nil)
		statResourceResponse = &providerpb.StatResponse{
			Status: status.NewOK(ctx),
			Info: &providerpb.ResourceInfo{
				Id: &providerpb.ResourceId{
					StorageId: "1",
					SpaceId:   "2",
					OpaqueId:  "3",
				},
				PermissionSet: &providerpb.ResourcePermissions{},
			},
		}
		gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(statResourceResponse, nil)

		getShareResponse = &collaborationpb.Share{
			Id: &collaborationpb.ShareId{
				OpaqueId: "shareid",
			},
			ResourceId: &providerpb.ResourceId{
				StorageId: "storageid",
				SpaceId:   "spaceid",
				OpaqueId:  "opaqueid",
			},
			Owner:   alice.Id,
			Creator: alice.Id,
		}
		manager.On("GetShare", mock.Anything, mock.Anything).Return(getShareResponse, nil)

		rgrpcService := usershareprovider.New(gatewaySelector, manager, false)

		provider = rgrpcService.(collaborationpb.CollaborationAPIServer)
		Expect(provider).ToNot(BeNil())

		ctx = ctxpkg.ContextSetUser(context.Background(), alice)
	})

	Describe("UpdateReceivedShare", func() {
		DescribeTable("validates the share update request",
			func(
				req *collaborationpb.UpdateReceivedShareRequest,
				expectedStatus *rpcpb.Status,
				expectedError error,
			) {

				res, err := provider.UpdateReceivedShare(ctx, req)

				switch expectedError {
				case nil:
					Expect(err).To(BeNil())
				}

				Expect(res.GetStatus().GetCode()).To(Equal(expectedStatus.GetCode()))
				Expect(res.GetStatus().GetMessage()).To(ContainSubstring(expectedStatus.GetMessage()))
			},
			Entry(
				"no share opaque id",
				&collaborationpb.UpdateReceivedShareRequest{
					Share: &collaborationpb.ReceivedShare{
						Share: &collaborationpb.Share{
							Id: &collaborationpb.ShareId{},
						},
					},
				},
				status.NewInvalid(ctx, "share id empty"),
				nil,
			),
		)

		DescribeTable("fails if getting the share fails",
			func(
				req *collaborationpb.UpdateReceivedShareRequest,
				expectedStatus *rpcpb.Status,
				expectedError error,
			) {
				gatewayClient.EXPECT().
					GetReceivedShare(mock.Anything, mock.Anything, mock.Anything).
					RunAndReturn(func(ctx context.Context, request *collaborationpb.GetReceivedShareRequest, option ...grpc.CallOption) (*collaborationpb.GetReceivedShareResponse, error) {
						return &collaborationpb.GetReceivedShareResponse{
							Status: expectedStatus,
						}, expectedError
					})

				res, err := provider.UpdateReceivedShare(ctx, req)

				switch expectedError {
				case nil:
					Expect(err).To(BeNil())
				default:
					Expect(err).To(MatchError(expectedError))
				}

				switch expectedStatus {
				case nil:
					Expect(expectedStatus).To(BeNil())
				default:
					Expect(res.GetStatus().GetCode()).To(Equal(expectedStatus.GetCode()))
					Expect(res.GetStatus().GetMessage()).To(ContainSubstring(expectedStatus.GetMessage()))
				}
			},
			Entry(
				"requesting the share errors",
				&collaborationpb.UpdateReceivedShareRequest{
					UpdateMask: &fieldmaskpb.FieldMask{
						Paths: []string{"state"},
					},
					Share: &collaborationpb.ReceivedShare{
						State: collaborationpb.ShareState_SHARE_STATE_ACCEPTED,
						Share: &collaborationpb.Share{
							Id: &collaborationpb.ShareId{
								OpaqueId: "1",
							},
						},
					},
				},
				nil,
				errors.New("some"),
			),
			Entry(
				"requesting the share fails",
				&collaborationpb.UpdateReceivedShareRequest{
					UpdateMask: &fieldmaskpb.FieldMask{
						Paths: []string{"state"},
					},
					Share: &collaborationpb.ReceivedShare{
						State: collaborationpb.ShareState_SHARE_STATE_ACCEPTED,
						Share: &collaborationpb.Share{
							Id: &collaborationpb.ShareId{
								OpaqueId: "1",
							},
						},
					},
				},
				status.NewInvalid(ctx, "something"),
				nil,
			),
		)

		DescribeTable("fails if the resource stat fails",
			func(
				req *collaborationpb.UpdateReceivedShareRequest,
				expectedStatus *rpcpb.Status,
				expectedError error,
			) {
				gatewayClient.EXPECT().
					GetReceivedShare(mock.Anything, mock.Anything, mock.Anything).
					RunAndReturn(func(ctx context.Context, request *collaborationpb.GetReceivedShareRequest, option ...grpc.CallOption) (*collaborationpb.GetReceivedShareResponse, error) {
						return &collaborationpb.GetReceivedShareResponse{
							Status: status.NewOK(ctx),
						}, nil
					})
				gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything, mock.Anything).Unset()
				gatewayClient.EXPECT().
					Stat(mock.Anything, mock.Anything, mock.Anything).
					RunAndReturn(func(ctx context.Context, request *providerpb.StatRequest, option ...grpc.CallOption) (*providerpb.StatResponse, error) {
						return &providerpb.StatResponse{
							Status: expectedStatus,
						}, expectedError
					})

				res, err := provider.UpdateReceivedShare(ctx, req)

				switch expectedError {
				case nil:
					Expect(err).To(BeNil())
				default:
					Expect(err).To(MatchError(expectedError))
				}

				switch expectedStatus {
				case nil:
					Expect(expectedStatus).To(BeNil())
				default:
					Expect(res.GetStatus().GetCode()).To(Equal(expectedStatus.GetCode()))
					Expect(res.GetStatus().GetMessage()).To(ContainSubstring(expectedStatus.GetMessage()))
				}
			},
			Entry(
				"stat the resource errors",
				&collaborationpb.UpdateReceivedShareRequest{
					UpdateMask: &fieldmaskpb.FieldMask{
						Paths: []string{"state"},
					},
					Share: &collaborationpb.ReceivedShare{
						State: collaborationpb.ShareState_SHARE_STATE_ACCEPTED,
						Share: &collaborationpb.Share{
							Id: &collaborationpb.ShareId{
								OpaqueId: "1",
							},
						},
					},
				},
				nil,
				errors.New("some"),
			),
			Entry(
				"stat the resource fails",
				&collaborationpb.UpdateReceivedShareRequest{
					UpdateMask: &fieldmaskpb.FieldMask{
						Paths: []string{"state"},
					},
					Share: &collaborationpb.ReceivedShare{
						State: collaborationpb.ShareState_SHARE_STATE_ACCEPTED,
						Share: &collaborationpb.Share{
							Id: &collaborationpb.ShareId{
								OpaqueId: "1",
							},
						},
					},
				},
				status.NewInvalid(ctx, "something"),
				nil,
			),
		)

		Context("with audit on", func() {
			// renaming the mount point of an accepted share sends its state along
			rename := &collaborationpb.UpdateReceivedShareRequest{
				UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"state", "mount_point"}},
				Share: &collaborationpb.ReceivedShare{
					State:      collaborationpb.ShareState_SHARE_STATE_ACCEPTED,
					MountPoint: &providerpb.Reference{Path: "renamed"},
					Share:      &collaborationpb.Share{Id: &collaborationpb.ShareId{OpaqueId: "1"}},
				},
			}

			It("adds the state before the update", func() {
				manager.EXPECT().GetReceivedShare(mock.Anything, mock.Anything).
					Return(&collaborationpb.ReceivedShare{State: collaborationpb.ShareState_SHARE_STATE_ACCEPTED}, nil)
				manager.EXPECT().UpdateReceivedShare(mock.Anything, mock.Anything, mock.Anything, mock.Anything).
					Return(&collaborationpb.ReceivedShare{State: collaborationpb.ShareState_SHARE_STATE_ACCEPTED}, nil)

				auditCtx := storagespace.ContextRegisterItemSlot(ctx, &storagespace.ItemSlot{})
				res, err := provider.UpdateReceivedShare(auditCtx, rename)
				Expect(err).ToNot(HaveOccurred())
				Expect(utils.ReadPlainFromOpaque(res.GetOpaque(), "previousstate")).To(Equal("SHARE_STATE_ACCEPTED"))
			})

			It("looks nothing up with audit off", func() {
				manager.EXPECT().UpdateReceivedShare(mock.Anything, mock.Anything, mock.Anything, mock.Anything).
					Return(&collaborationpb.ReceivedShare{State: collaborationpb.ShareState_SHARE_STATE_ACCEPTED}, nil)

				res, err := provider.UpdateReceivedShare(ctx, rename)
				Expect(err).ToNot(HaveOccurred())
				Expect(res.GetOpaque()).To(BeNil())
				manager.AssertNotCalled(GinkgoT(), "GetReceivedShare", mock.Anything, mock.Anything)
			})
		})
	})

	Describe("CreateShare", func() {
		BeforeEach(func() {
			manager.On("Share", mock.Anything, mock.Anything, mock.Anything).Return(&collaborationpb.Share{}, nil)
		})

		DescribeTable("only requests with sufficient permissions get passed to the manager",
			func(
				resourceInfoPermissions *providerpb.ResourcePermissions,
				grantPermissions *providerpb.ResourcePermissions,
				checkPermissionStatusCode rpcpb.Code,
				expectedCode rpcpb.Code,
				expectedCalls int,
			) {
				checkPermissionResponse.Status.Code = checkPermissionStatusCode

				statResourceResponse.Info.PermissionSet = resourceInfoPermissions

				createShareResponse, err := provider.CreateShare(ctx, &collaborationpb.CreateShareRequest{
					ResourceInfo: &providerpb.ResourceInfo{
						PermissionSet: resourceInfoPermissions,
					},
					Grant: &collaborationpb.ShareGrant{
						Permissions: &collaborationpb.SharePermissions{
							Permissions: grantPermissions,
						},
					},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(createShareResponse.Status.Code).To(Equal(expectedCode))

				manager.AssertNumberOfCalls(GinkgoT(), "Share", expectedCalls)
			},
			Entry(
				"insufficient permissions",
				conversions.RoleFromName("spaceeditor").CS3ResourcePermissions(),
				conversions.RoleFromName("manager").CS3ResourcePermissions(),
				rpcpb.Code_CODE_OK,
				rpcpb.Code_CODE_PERMISSION_DENIED,
				0,
			),
			Entry(
				"sufficient permissions",
				conversions.RoleFromName("manager").CS3ResourcePermissions(),
				conversions.RoleFromName("spaceeditor").CS3ResourcePermissions(),
				rpcpb.Code_CODE_OK,
				rpcpb.Code_CODE_OK,
				1,
			),
			Entry(
				"no AddGrant permission on resource",
				cs3permissionsNoAddGrant,
				conversions.RoleFromName("spaceeditor").CS3ResourcePermissions(),
				rpcpb.Code_CODE_OK,
				rpcpb.Code_CODE_PERMISSION_DENIED,
				0,
			),
			Entry(
				"no WriteShare permission on user role",
				conversions.RoleFromName("manager").CS3ResourcePermissions(),
				conversions.RoleFromName("mspaceeditor").CS3ResourcePermissions(),
				rpcpb.Code_CODE_PERMISSION_DENIED,
				rpcpb.Code_CODE_PERMISSION_DENIED,
				0,
			),
			// an error would make gRPC drop the response with its status
			Entry(
				"the permission check of the user role fails",
				conversions.RoleFromName("manager").CS3ResourcePermissions(),
				conversions.RoleFromName("spaceeditor").CS3ResourcePermissions(),
				rpcpb.Code_CODE_INTERNAL,
				rpcpb.Code_CODE_INTERNAL,
				0,
			),
		)
		Context("guest shares (mail invites)", func() {
			guestGrant := func() *collaborationpb.ShareGrant {
				return &collaborationpb.ShareGrant{
					Grantee: &providerpb.Grantee{
						Type: providerpb.GranteeType_GRANTEE_TYPE_USER,
						Id: &providerpb.Grantee_UserId{UserId: &userpb.UserId{
							Type:     userpb.UserType_USER_TYPE_GUEST,
							OpaqueId: "guest@example.com",
							TenantId: "tenant1",
						}},
					},
					Permissions: &collaborationpb.SharePermissions{
						Permissions: conversions.RoleFromName("viewer").CS3ResourcePermissions(),
					},
				}
			}

			BeforeEach(func() {
				statResourceResponse.Info.PermissionSet = conversions.RoleFromName("manager").CS3ResourcePermissions()
			})

			It("rejects guest shares without the permission to invite guests", func() {
				guestMailWriteResponse.Status.Code = rpcpb.Code_CODE_PERMISSION_DENIED

				createShareResponse, err := provider.CreateShare(ctx, &collaborationpb.CreateShareRequest{
					ResourceInfo: &providerpb.ResourceInfo{
						PermissionSet: conversions.RoleFromName("manager").CS3ResourcePermissions(),
					},
					Grant: guestGrant(),
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(createShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_PERMISSION_DENIED))
				manager.AssertNumberOfCalls(GinkgoT(), "Share", 0)
			})

			It("fails with an internal error when the permission check for inviting guests fails", func() {
				guestMailWriteResponse.Status.Code = rpcpb.Code_CODE_INTERNAL

				createShareResponse, err := provider.CreateShare(ctx, &collaborationpb.CreateShareRequest{
					ResourceInfo: &providerpb.ResourceInfo{
						PermissionSet: conversions.RoleFromName("manager").CS3ResourcePermissions(),
					},
					Grant: guestGrant(),
				})

				// an error would make gRPC drop the response with its status
				Expect(err).ToNot(HaveOccurred())
				Expect(createShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_INTERNAL))
				manager.AssertNumberOfCalls(GinkgoT(), "Share", 0)
			})

			It("creates guest shares when the user has the permission to invite guests", func() {
				createShareResponse, err := provider.CreateShare(ctx, &collaborationpb.CreateShareRequest{
					ResourceInfo: &providerpb.ResourceInfo{
						PermissionSet: conversions.RoleFromName("manager").CS3ResourcePermissions(),
					},
					Grant: guestGrant(),
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(createShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_OK))
				manager.AssertNumberOfCalls(GinkgoT(), "Share", 1)
			})
		})
		Context("resharing is not allowed", func() {
			JustBeforeEach(func() {
				rgrpcService := usershareprovider.New(gatewaySelector, manager, false)

				provider = rgrpcService.(collaborationpb.CollaborationAPIServer)
				Expect(provider).ToNot(BeNil())

				// user has list grants access
				statResourceResponse.Info.PermissionSet = &providerpb.ResourcePermissions{
					AddGrant:   true,
					ListGrants: true,
				}
			})
			DescribeTable("rejects shares with any grant changing permissions",
				func(
					resourceInfoPermissions *providerpb.ResourcePermissions,
					grantPermissions *providerpb.ResourcePermissions,
					responseCode rpcpb.Code,
					expectedCalls int,
				) {
					manager.On("Share", mock.Anything, mock.Anything, mock.Anything).Return(&collaborationpb.Share{}, nil)

					createShareResponse, err := provider.CreateShare(ctx, &collaborationpb.CreateShareRequest{
						ResourceInfo: &providerpb.ResourceInfo{
							PermissionSet: resourceInfoPermissions,
						},
						Grant: &collaborationpb.ShareGrant{
							Permissions: &collaborationpb.SharePermissions{
								Permissions: grantPermissions,
							},
						},
					})

					Expect(err).ToNot(HaveOccurred())
					Expect(createShareResponse.Status.Code).To(Equal(responseCode))

					manager.AssertNumberOfCalls(GinkgoT(), "Share", expectedCalls)
				},
				Entry("AddGrant", conversions.RoleFromName("manager").CS3ResourcePermissions(), &providerpb.ResourcePermissions{AddGrant: true}, rpcpb.Code_CODE_INVALID_ARGUMENT, 0),
				Entry("UpdateGrant", conversions.RoleFromName("manager").CS3ResourcePermissions(), &providerpb.ResourcePermissions{UpdateGrant: true}, rpcpb.Code_CODE_INVALID_ARGUMENT, 0),
				Entry("RemoveGrant", conversions.RoleFromName("manager").CS3ResourcePermissions(), &providerpb.ResourcePermissions{RemoveGrant: true}, rpcpb.Code_CODE_INVALID_ARGUMENT, 0),
				Entry("DenyGrant", conversions.RoleFromName("manager").CS3ResourcePermissions(), &providerpb.ResourcePermissions{DenyGrant: true}, rpcpb.Code_CODE_INVALID_ARGUMENT, 0),
				Entry("ListGrants", conversions.RoleFromName("manager").CS3ResourcePermissions(), &providerpb.ResourcePermissions{ListGrants: true}, rpcpb.Code_CODE_OK, 1),
			)
		})

		Context("partial grant management on space roots", func() {
			BeforeEach(func() {
				spaceRoot := &providerpb.ResourceId{StorageId: "storage1", SpaceId: "space1", OpaqueId: "space1"}
				statResourceResponse.Info = &providerpb.ResourceInfo{
					Id:            spaceRoot,
					Space:         &providerpb.StorageSpace{Root: spaceRoot, SpaceType: "project"},
					PermissionSet: conversions.RoleFromName("manager").CS3ResourcePermissions(),
				}
			})

			DescribeTable("only accepts grant management permissions as part of the manager role",
				func(grantPermissions *providerpb.ResourcePermissions, expectedCode rpcpb.Code, expectedCalls int) {
					createShareResponse, err := provider.CreateShare(ctx, &collaborationpb.CreateShareRequest{
						ResourceInfo: statResourceResponse.Info,
						Grant: &collaborationpb.ShareGrant{
							Permissions: &collaborationpb.SharePermissions{Permissions: grantPermissions},
						},
					})

					Expect(err).ToNot(HaveOccurred())
					Expect(createShareResponse.Status.Code).To(Equal(expectedCode))
					manager.AssertNumberOfCalls(GinkgoT(), "Share", expectedCalls)
				},
				Entry("RemoveGrant only", &providerpb.ResourcePermissions{RemoveGrant: true}, rpcpb.Code_CODE_INVALID_ARGUMENT, 0),
				Entry("viewer plus RemoveGrant", &providerpb.ResourcePermissions{Stat: true, GetPath: true, ListGrants: true, RemoveGrant: true}, rpcpb.Code_CODE_INVALID_ARGUMENT, 0),
				Entry("space viewer", conversions.NewSpaceViewerRole().CS3ResourcePermissions(), rpcpb.Code_CODE_OK, 1),
				Entry("space editor", conversions.NewSpaceEditorRole().CS3ResourcePermissions(), rpcpb.Code_CODE_OK, 1),
				Entry("manager", conversions.NewManagerRole().CS3ResourcePermissions(), rpcpb.Code_CODE_OK, 1),
			)
		})

		Context("new user shares disabled", func() {
			BeforeEach(func() {
				rgrpcService := usershareprovider.New(gatewaySelector, manager, true)
				provider = rgrpcService.(collaborationpb.CollaborationAPIServer)
			})

			It("rejects shares on files and folders", func() {
				statResourceResponse.Info.PermissionSet = conversions.RoleFromName("manager").CS3ResourcePermissions()

				createShareResponse, err := provider.CreateShare(ctx, &collaborationpb.CreateShareRequest{
					ResourceInfo: statResourceResponse.Info,
					Grant: &collaborationpb.ShareGrant{
						Permissions: &collaborationpb.SharePermissions{Permissions: conversions.NewViewerRole().CS3ResourcePermissions()},
					},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(createShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_PERMISSION_DENIED))
				manager.AssertNumberOfCalls(GinkgoT(), "Share", 0)
			})

			It("still adds space members", func() {
				spaceRoot := &providerpb.ResourceId{StorageId: "storage1", SpaceId: "space1", OpaqueId: "space1"}
				statResourceResponse.Info = &providerpb.ResourceInfo{
					Id:            spaceRoot,
					Space:         &providerpb.StorageSpace{Root: spaceRoot, SpaceType: "project"},
					PermissionSet: conversions.RoleFromName("manager").CS3ResourcePermissions(),
				}

				createShareResponse, err := provider.CreateShare(ctx, &collaborationpb.CreateShareRequest{
					ResourceInfo: statResourceResponse.Info,
					Grant: &collaborationpb.ShareGrant{
						Permissions: &collaborationpb.SharePermissions{Permissions: conversions.NewSpaceViewerRole().CS3ResourcePermissions()},
					},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(createShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_OK))
				manager.AssertNumberOfCalls(GinkgoT(), "Share", 1)
			})
		})

		Context("create share with tenant awareness", func() {
			JustBeforeEach(func() {
				rgrpcService := usershareprovider.New(gatewaySelector, manager, false)

				provider = rgrpcService.(collaborationpb.CollaborationAPIServer)
				Expect(provider).ToNot(BeNil())

				// user has list grants access
				statResourceResponse.Info.PermissionSet = conversions.RoleFromName(conversions.RoleCoowner).CS3ResourcePermissions()
			})

			It("fails when the tenantId of the user does not match the tenantId of the target user", func() {
				createShareResponse, err := provider.CreateShare(ctx, &collaborationpb.CreateShareRequest{
					ResourceInfo: &providerpb.ResourceInfo{
						PermissionSet: conversions.RoleFromName("manager").CS3ResourcePermissions(),
					},
					Grant: &collaborationpb.ShareGrant{
						Grantee: &providerpb.Grantee{
							Type: providerpb.GranteeType_GRANTEE_TYPE_USER,
							Id:   &providerpb.Grantee_UserId{UserId: carol.GetId()},
						},
						Permissions: &collaborationpb.SharePermissions{
							Permissions: conversions.RoleFromName("spaceeditor").CS3ResourcePermissions(),
						},
					},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(createShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_PERMISSION_DENIED))

				manager.AssertNumberOfCalls(GinkgoT(), "Share", 0)
			})

			It("succeeds when the tenantId of the user matches the tenantId of the target user", func() {

				createShareResponse, err := provider.CreateShare(ctx, &collaborationpb.CreateShareRequest{
					ResourceInfo: &providerpb.ResourceInfo{
						PermissionSet: conversions.RoleFromName("manager").CS3ResourcePermissions(),
					},
					Grant: &collaborationpb.ShareGrant{
						Grantee: &providerpb.Grantee{
							Type: providerpb.GranteeType_GRANTEE_TYPE_USER,
							Id:   &providerpb.Grantee_UserId{UserId: bob.GetId()},
						},
						Permissions: &collaborationpb.SharePermissions{
							Permissions: conversions.RoleFromName("viewer").CS3ResourcePermissions(),
						},
					},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(createShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_OK))

				manager.AssertNumberOfCalls(GinkgoT(), "Share", 1)
			})

			It("succeeds when sharing with a guest using an email address", func() {
				createShareResponse, err := provider.CreateShare(ctx, &collaborationpb.CreateShareRequest{
					ResourceInfo: &providerpb.ResourceInfo{
						PermissionSet: conversions.RoleFromName("manager").CS3ResourcePermissions(),
					},
					Grant: &collaborationpb.ShareGrant{
						Grantee: &providerpb.Grantee{
							Type: providerpb.GranteeType_GRANTEE_TYPE_USER,
							Id:   &providerpb.Grantee_UserId{UserId: &userpb.UserId{OpaqueId: "GUEST@example.com", TenantId: "tenant1", Type: userpb.UserType_USER_TYPE_GUEST}},
						},
						Permissions: &collaborationpb.SharePermissions{
							Permissions: conversions.RoleFromName("viewer").CS3ResourcePermissions(),
						},
					},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(createShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_OK))

				manager.AssertNumberOfCalls(GinkgoT(), "Share", 1)
				grant := manager.Calls[0].Arguments.Get(2).(*collaborationpb.ShareGrant)
				Expect(grant.GetGrantee().GetUserId().GetOpaqueId()).To(Equal("guest@example.com"))
			})

			It("stores guests with an international domain in punycode", func() {
				createShareResponse, err := provider.CreateShare(ctx, &collaborationpb.CreateShareRequest{
					ResourceInfo: &providerpb.ResourceInfo{
						PermissionSet: conversions.RoleFromName("manager").CS3ResourcePermissions(),
					},
					Grant: &collaborationpb.ShareGrant{
						Grantee: &providerpb.Grantee{
							Type: providerpb.GranteeType_GRANTEE_TYPE_USER,
							Id:   &providerpb.Grantee_UserId{UserId: &userpb.UserId{OpaqueId: "Guest@\u0130nfocorp.com", TenantId: "tenant1", Type: userpb.UserType_USER_TYPE_GUEST}},
						},
						Permissions: &collaborationpb.SharePermissions{
							Permissions: conversions.RoleFromName("viewer").CS3ResourcePermissions(),
						},
					},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(createShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_OK))

				manager.AssertNumberOfCalls(GinkgoT(), "Share", 1)
				grant := manager.Calls[0].Arguments.Get(2).(*collaborationpb.ShareGrant)
				Expect(grant.GetGrantee().GetUserId().GetOpaqueId()).To(Equal("guest@xn--infocorp-o0e.com"))
			})

			It("fails when sharing with a guest using a mail address with a non-ASCII local part", func() {
				createShareResponse, err := provider.CreateShare(ctx, &collaborationpb.CreateShareRequest{
					ResourceInfo: &providerpb.ResourceInfo{
						PermissionSet: conversions.RoleFromName("manager").CS3ResourcePermissions(),
					},
					Grant: &collaborationpb.ShareGrant{
						Grantee: &providerpb.Grantee{
							Type: providerpb.GranteeType_GRANTEE_TYPE_USER,
							Id:   &providerpb.Grantee_UserId{UserId: &userpb.UserId{OpaqueId: "b\u043eb@example.com", TenantId: "tenant1", Type: userpb.UserType_USER_TYPE_GUEST}},
						},
						Permissions: &collaborationpb.SharePermissions{
							Permissions: conversions.RoleFromName("viewer").CS3ResourcePermissions(),
						},
					},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(createShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_INVALID_ARGUMENT))

				manager.AssertNumberOfCalls(GinkgoT(), "Share", 0)
			})

			It("fails when sharing with a guest using a mail address with a quoted localpart", func() {
				createShareResponse, err := provider.CreateShare(ctx, &collaborationpb.CreateShareRequest{
					ResourceInfo: &providerpb.ResourceInfo{
						PermissionSet: conversions.RoleFromName("manager").CS3ResourcePermissions(),
					},
					Grant: &collaborationpb.ShareGrant{
						Grantee: &providerpb.Grantee{
							Type: providerpb.GranteeType_GRANTEE_TYPE_USER,
							Id:   &providerpb.Grantee_UserId{UserId: &userpb.UserId{OpaqueId: "\"my/../email\"@email.com", TenantId: "tenant1", Type: userpb.UserType_USER_TYPE_GUEST}},
						},
						Permissions: &collaborationpb.SharePermissions{
							Permissions: conversions.RoleFromName("viewer").CS3ResourcePermissions(),
						},
					},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(createShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_INVALID_ARGUMENT))

				manager.AssertNumberOfCalls(GinkgoT(), "Share", 0)
			})

			It("fails when sharing with a guest using an invalid mail address", func() {
				createShareResponse, err := provider.CreateShare(ctx, &collaborationpb.CreateShareRequest{
					ResourceInfo: &providerpb.ResourceInfo{
						PermissionSet: conversions.RoleFromName("manager").CS3ResourcePermissions(),
					},
					Grant: &collaborationpb.ShareGrant{
						Grantee: &providerpb.Grantee{
							Type: providerpb.GranteeType_GRANTEE_TYPE_USER,
							Id:   &providerpb.Grantee_UserId{UserId: &userpb.UserId{OpaqueId: "not-a-mail", TenantId: "tenant1", Type: userpb.UserType_USER_TYPE_GUEST}},
						},
						Permissions: &collaborationpb.SharePermissions{
							Permissions: conversions.RoleFromName("viewer").CS3ResourcePermissions(),
						},
					},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(createShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_INVALID_ARGUMENT))

				manager.AssertNumberOfCalls(GinkgoT(), "Share", 0)
			})

			It("fails when sharing with a guest using a mail address including a Mailbox name", func() {
				createShareResponse, err := provider.CreateShare(ctx, &collaborationpb.CreateShareRequest{
					ResourceInfo: &providerpb.ResourceInfo{
						PermissionSet: conversions.RoleFromName("manager").CS3ResourcePermissions(),
					},
					Grant: &collaborationpb.ShareGrant{
						Grantee: &providerpb.Grantee{
							Type: providerpb.GranteeType_GRANTEE_TYPE_USER,
							Id:   &providerpb.Grantee_UserId{UserId: &userpb.UserId{OpaqueId: "Test Useer <email@email.com>", TenantId: "tenant1", Type: userpb.UserType_USER_TYPE_GUEST}},
						},
						Permissions: &collaborationpb.SharePermissions{
							Permissions: conversions.RoleFromName("viewer").CS3ResourcePermissions(),
						},
					},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(createShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_INVALID_ARGUMENT))

				manager.AssertNumberOfCalls(GinkgoT(), "Share", 0)
			})
		})
	})

	Describe("UpdateShare", func() {
		It("fails without WriteShare permission in user role", func() {
			checkPermissionResponse.Status.Code = rpcpb.Code_CODE_PERMISSION_DENIED

			updateShareResponse, err := provider.UpdateShare(ctx, &collaborationpb.UpdateShareRequest{
				Ref: &collaborationpb.ShareReference{
					Spec: &collaborationpb.ShareReference_Id{
						Id: &collaborationpb.ShareId{
							OpaqueId: "shareid",
						},
					},
				},
				Share: &collaborationpb.Share{},
				UpdateMask: &fieldmaskpb.FieldMask{
					Paths: []string{"permissions"},
				},
			})

			Expect(err).ToNot(HaveOccurred())
			Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_PERMISSION_DENIED))

			manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 0)
		})
		It("fails when the user tries to share with elevated permissions", func() {
			// user has only read access
			statResourceResponse.Info.PermissionSet = &providerpb.ResourcePermissions{
				InitiateFileDownload: true,
				Stat:                 true,
			}

			// user tries to update a share to give write permissions
			updateShareResponse, err := provider.UpdateShare(ctx, &collaborationpb.UpdateShareRequest{
				Ref: &collaborationpb.ShareReference{
					Spec: &collaborationpb.ShareReference_Id{
						Id: &collaborationpb.ShareId{
							OpaqueId: "shareid",
						},
					},
				},
				Share: &collaborationpb.Share{
					Permissions: &collaborationpb.SharePermissions{
						Permissions: &providerpb.ResourcePermissions{
							Stat:                 true,
							InitiateFileDownload: true,
							InitiateFileUpload:   true,
						},
					},
				},
				UpdateMask: &fieldmaskpb.FieldMask{
					Paths: []string{"permissions"},
				},
			})

			Expect(err).ToNot(HaveOccurred())
			Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_PERMISSION_DENIED))

			manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 0)
		})
		It("fails when the user is not the owner/creator and does not have the UpdateGrant permissions", func() {
			// user has only read access
			statResourceResponse.Info.PermissionSet = &providerpb.ResourcePermissions{
				InitiateFileDownload: true,
				Stat:                 true,
			}
			getShareResponse.Owner = bob.GetId()
			getShareResponse.Creator = bob.GetId()

			// user tries to update a share to give write permissions
			updateShareResponse, err := provider.UpdateShare(ctx, &collaborationpb.UpdateShareRequest{
				Ref: &collaborationpb.ShareReference{
					Spec: &collaborationpb.ShareReference_Id{
						Id: &collaborationpb.ShareId{
							OpaqueId: "shareid",
						},
					},
				},
				Share: &collaborationpb.Share{
					Permissions: &collaborationpb.SharePermissions{
						Permissions: &providerpb.ResourcePermissions{
							Stat:                 true,
							InitiateFileDownload: true,
						},
					},
				},
				UpdateMask: &fieldmaskpb.FieldMask{
					Paths: []string{"permissions"},
				},
			})

			Expect(err).ToNot(HaveOccurred())
			Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_PERMISSION_DENIED))

			manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 0)
		})
		It("succeeds when the user is the owner/creator", func() {
			// user has only read access
			statResourceResponse.Info.PermissionSet = &providerpb.ResourcePermissions{
				InitiateFileDownload: true,
				Stat:                 true,
			}

			// user tries to update a share to give write permissions
			updateShareResponse, err := provider.UpdateShare(ctx, &collaborationpb.UpdateShareRequest{
				Ref: &collaborationpb.ShareReference{
					Spec: &collaborationpb.ShareReference_Id{
						Id: &collaborationpb.ShareId{
							OpaqueId: "shareid",
						},
					},
				},
				Share: &collaborationpb.Share{
					Permissions: &collaborationpb.SharePermissions{
						Permissions: &providerpb.ResourcePermissions{
							Stat:                 true,
							InitiateFileDownload: true,
						},
					},
				},
				UpdateMask: &fieldmaskpb.FieldMask{
					Paths: []string{"permissions"},
				},
			})

			Expect(err).ToNot(HaveOccurred())
			Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_OK))

			manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 1)
		})
		It("succeeds when the user is not the owner/creator but has the UpdateGrant permissions", func() {
			// user has only read access
			statResourceResponse.Info.PermissionSet = &providerpb.ResourcePermissions{
				UpdateGrant:          true,
				InitiateFileDownload: true,
				Stat:                 true,
			}
			getShareResponse.Owner = bob.GetId()
			getShareResponse.Creator = bob.GetId()

			// user tries to update a share to give write permissions
			updateShareResponse, err := provider.UpdateShare(ctx, &collaborationpb.UpdateShareRequest{
				Ref: &collaborationpb.ShareReference{
					Spec: &collaborationpb.ShareReference_Id{
						Id: &collaborationpb.ShareId{
							OpaqueId: "shareid",
						},
					},
				},
				Share: &collaborationpb.Share{
					Permissions: &collaborationpb.SharePermissions{
						Permissions: &providerpb.ResourcePermissions{
							Stat:                 true,
							InitiateFileDownload: true,
						},
					},
				},
				UpdateMask: &fieldmaskpb.FieldMask{
					Paths: []string{"permissions"},
				},
			})

			Expect(err).ToNot(HaveOccurred())
			Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_OK))

			manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 1)
		})

		Context("guest shares (mail invites)", func() {
			updateReq := func() *collaborationpb.UpdateShareRequest {
				return &collaborationpb.UpdateShareRequest{
					Ref: &collaborationpb.ShareReference{
						Spec: &collaborationpb.ShareReference_Id{
							Id: &collaborationpb.ShareId{
								OpaqueId: "shareid",
							},
						},
					},
					Share: &collaborationpb.Share{
						Permissions: &collaborationpb.SharePermissions{
							Permissions: &providerpb.ResourcePermissions{
								Stat:                 true,
								InitiateFileDownload: true,
							},
						},
					},
					UpdateMask: &fieldmaskpb.FieldMask{
						Paths: []string{"permissions"},
					},
				}
			}

			BeforeEach(func() {
				// the user is the owner/creator of the share and has read access on the resource
				statResourceResponse.Info.PermissionSet = &providerpb.ResourcePermissions{
					InitiateFileDownload: true,
					Stat:                 true,
				}
			})

			It("rejects updating a guest share without the permission to invite guests", func() {
				getShareResponse.Grantee = &providerpb.Grantee{
					Type: providerpb.GranteeType_GRANTEE_TYPE_USER,
					Id: &providerpb.Grantee_UserId{UserId: &userpb.UserId{
						Type:     userpb.UserType_USER_TYPE_GUEST,
						OpaqueId: "guest@example.com",
						TenantId: "tenant1",
					}},
				}
				guestMailWriteResponse.Status.Code = rpcpb.Code_CODE_PERMISSION_DENIED

				updateShareResponse, err := provider.UpdateShare(ctx, updateReq())

				Expect(err).ToNot(HaveOccurred())
				Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_PERMISSION_DENIED))
				manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 0)
			})

			It("fails with an internal error when the permission check for inviting guests fails", func() {
				getShareResponse.Grantee = &providerpb.Grantee{
					Type: providerpb.GranteeType_GRANTEE_TYPE_USER,
					Id: &providerpb.Grantee_UserId{UserId: &userpb.UserId{
						Type:     userpb.UserType_USER_TYPE_GUEST,
						OpaqueId: "guest@example.com",
						TenantId: "tenant1",
					}},
				}
				guestMailWriteResponse.Status.Code = rpcpb.Code_CODE_INTERNAL

				updateShareResponse, err := provider.UpdateShare(ctx, updateReq())

				// an error would make gRPC drop the response with its status
				Expect(err).ToNot(HaveOccurred())
				Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_INTERNAL))
				manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 0)
			})

			It("updates guest shares when the user has the permission to invite guests", func() {
				getShareResponse.Grantee = &providerpb.Grantee{
					Type: providerpb.GranteeType_GRANTEE_TYPE_USER,
					Id: &providerpb.Grantee_UserId{UserId: &userpb.UserId{
						Type:     userpb.UserType_USER_TYPE_GUEST,
						OpaqueId: "guest@example.com",
						TenantId: "tenant1",
					}},
				}

				updateShareResponse, err := provider.UpdateShare(ctx, updateReq())

				Expect(err).ToNot(HaveOccurred())
				Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_OK))
				manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 1)
			})

			It("does not require the guest permission for regular shares", func() {
				getShareResponse.Grantee = &providerpb.Grantee{
					Type: providerpb.GranteeType_GRANTEE_TYPE_USER,
					Id: &providerpb.Grantee_UserId{UserId: &userpb.UserId{
						Type:     userpb.UserType_USER_TYPE_PRIMARY,
						OpaqueId: "bob",
						TenantId: "tenant1",
					}},
				}
				guestMailWriteResponse.Status.Code = rpcpb.Code_CODE_PERMISSION_DENIED

				updateShareResponse, err := provider.UpdateShare(ctx, updateReq())

				Expect(err).ToNot(HaveOccurred())
				Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_OK))
				manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 1)
			})
		})

		Context("last manager check on space root", func() {
			var (
				spaceRootStatResponse *providerpb.StatResponse
				managerPerms          *providerpb.ResourcePermissions
				updateShareRef        *collaborationpb.ShareReference
			)

			BeforeEach(func() {
				managerPerms = conversions.RoleFromName("manager").CS3ResourcePermissions()

				spaceRootStatResponse = &providerpb.StatResponse{
					Status: status.NewOK(ctx),
					Info: &providerpb.ResourceInfo{
						Id: &providerpb.ResourceId{
							StorageId: "storage1",
							SpaceId:   "space1",
							OpaqueId:  "space1",
						},
						Space: &providerpb.StorageSpace{
							Root: &providerpb.ResourceId{
								StorageId: "storage1",
								SpaceId:   "space1",
								OpaqueId:  "space1",
							},
						},
						PermissionSet: managerPerms,
					},
				}
				gatewayClient.On("Stat", mock.Anything, mock.Anything).Unset()
				gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(spaceRootStatResponse, nil)

				getShareResponse.Id = &collaborationpb.ShareId{OpaqueId: "share-to-update"}
				getShareResponse.Permissions = &collaborationpb.SharePermissions{Permissions: managerPerms}
				getShareResponse.ResourceId = spaceRootStatResponse.Info.Id

				updateShareRef = &collaborationpb.ShareReference{
					Spec: &collaborationpb.ShareReference_Id{
						Id: &collaborationpb.ShareId{OpaqueId: "share-to-update"},
					},
				}
			})

			It("does not check when new permissions still have both AddGrant and RemoveGrant", func() {
				updateShareResponse, err := provider.UpdateShare(ctx, &collaborationpb.UpdateShareRequest{
					Ref:        updateShareRef,
					Share:      &collaborationpb.Share{Permissions: &collaborationpb.SharePermissions{Permissions: managerPerms}},
					UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"permissions"}},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_OK))
				manager.AssertNumberOfCalls(GinkgoT(), "ListShares", 0)
				manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 1)
			})

			It("does not check when the update mask does not include permissions", func() {
				updateShareResponse, err := provider.UpdateShare(ctx, &collaborationpb.UpdateShareRequest{
					Ref:        updateShareRef,
					Share:      &collaborationpb.Share{},
					UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"mount_point"}},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_OK))
				manager.AssertNumberOfCalls(GinkgoT(), "ListShares", 0)
				manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 1)
			})

			It("denies downgrade when it would strip the last manager share", func() {
				manager.On("ListShares", mock.Anything, mock.Anything).Return([]*collaborationpb.Share{
					getShareResponse, // only this share, which is being downgraded
				}, nil)

				updateShareResponse, err := provider.UpdateShare(ctx, &collaborationpb.UpdateShareRequest{
					Ref: updateShareRef,
					Share: &collaborationpb.Share{Permissions: &collaborationpb.SharePermissions{
						Permissions: &providerpb.ResourcePermissions{Stat: true},
					}},
					UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"permissions"}},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_PERMISSION_DENIED))
				manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 0)
			})

			It("allows downgrade when another manager share remains", func() {
				manager.On("ListShares", mock.Anything, mock.Anything).Return([]*collaborationpb.Share{
					getShareResponse,
					{
						Id:          &collaborationpb.ShareId{OpaqueId: "other-manager"},
						Permissions: &collaborationpb.SharePermissions{Permissions: managerPerms},
					},
				}, nil)

				updateShareResponse, err := provider.UpdateShare(ctx, &collaborationpb.UpdateShareRequest{
					Ref: updateShareRef,
					Share: &collaborationpb.Share{Permissions: &collaborationpb.SharePermissions{
						Permissions: &providerpb.ResourcePermissions{Stat: true},
					}},
					UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"permissions"}},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_OK))
				manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 1)
			})

			It("denies downgrade when the only other manager share expires", func() {
				manager.On("ListShares", mock.Anything, mock.Anything).Return([]*collaborationpb.Share{
					getShareResponse,
					{
						Id:          &collaborationpb.ShareId{OpaqueId: "temporary-manager"},
						Permissions: &collaborationpb.SharePermissions{Permissions: managerPerms},
						Expiration:  utils.TimeToTS(time.Now().Add(24 * time.Hour)),
					},
				}, nil)

				updateShareResponse, err := provider.UpdateShare(ctx, &collaborationpb.UpdateShareRequest{
					Ref: updateShareRef,
					Share: &collaborationpb.Share{Permissions: &collaborationpb.SharePermissions{
						Permissions: &providerpb.ResourcePermissions{Stat: true},
					}},
					UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"permissions"}},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_PERMISSION_DENIED))
				manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 0)
			})

			It("allows downgrade when a permanent manager share remains next to an expiring one", func() {
				manager.On("ListShares", mock.Anything, mock.Anything).Return([]*collaborationpb.Share{
					getShareResponse,
					{
						Id:          &collaborationpb.ShareId{OpaqueId: "temporary-manager"},
						Permissions: &collaborationpb.SharePermissions{Permissions: managerPerms},
						Expiration:  utils.TimeToTS(time.Now().Add(24 * time.Hour)),
					},
					{
						Id:          &collaborationpb.ShareId{OpaqueId: "permanent-manager"},
						Permissions: &collaborationpb.SharePermissions{Permissions: managerPerms},
					},
				}, nil)

				updateShareResponse, err := provider.UpdateShare(ctx, &collaborationpb.UpdateShareRequest{
					Ref: updateShareRef,
					Share: &collaborationpb.Share{Permissions: &collaborationpb.SharePermissions{
						Permissions: &providerpb.ResourcePermissions{Stat: true},
					}},
					UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"permissions"}},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_OK))
				manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 1)
			})

			It("rejects partial grant management permissions", func() {
				updateShareResponse, err := provider.UpdateShare(ctx, &collaborationpb.UpdateShareRequest{
					Ref: updateShareRef,
					Share: &collaborationpb.Share{Permissions: &collaborationpb.SharePermissions{
						Permissions: &providerpb.ResourcePermissions{Stat: true, GetPath: true, ListGrants: true, AddGrant: true, RemoveGrant: true},
					}},
					UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"permissions"}},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_INVALID_ARGUMENT))
				manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 0)
			})

			It("denies setting an expiration on the last permanent manager share", func() {
				manager.On("ListShares", mock.Anything, mock.Anything).Return([]*collaborationpb.Share{
					getShareResponse,
				}, nil)

				updateShareResponse, err := provider.UpdateShare(ctx, &collaborationpb.UpdateShareRequest{
					Ref:        updateShareRef,
					Share:      &collaborationpb.Share{Expiration: utils.TimeToTS(time.Now().Add(24 * time.Hour))},
					UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"expiration"}},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_PERMISSION_DENIED))
				manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 0)
			})

			It("denies setting manager permissions with an expiration when only an expiring manager share remains", func() {
				manager.On("ListShares", mock.Anything, mock.Anything).Return([]*collaborationpb.Share{
					getShareResponse,
					{
						Id:          &collaborationpb.ShareId{OpaqueId: "temporary-manager"},
						Permissions: &collaborationpb.SharePermissions{Permissions: managerPerms},
						Expiration:  utils.TimeToTS(time.Now().Add(24 * time.Hour)),
					},
				}, nil)

				updateShareResponse, err := provider.UpdateShare(ctx, &collaborationpb.UpdateShareRequest{
					Ref: updateShareRef,
					Share: &collaborationpb.Share{
						Permissions: &collaborationpb.SharePermissions{Permissions: managerPerms},
						Expiration:  utils.TimeToTS(time.Now().Add(24 * time.Hour)),
					},
					UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"permissions", "expiration"}},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_PERMISSION_DENIED))
				manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 0)
			})

			It("allows setting an expiration on a manager share when another permanent manager share remains", func() {
				manager.On("ListShares", mock.Anything, mock.Anything).Return([]*collaborationpb.Share{
					getShareResponse,
					{
						Id:          &collaborationpb.ShareId{OpaqueId: "permanent-manager"},
						Permissions: &collaborationpb.SharePermissions{Permissions: managerPerms},
					},
				}, nil)

				updateShareResponse, err := provider.UpdateShare(ctx, &collaborationpb.UpdateShareRequest{
					Ref:        updateShareRef,
					Share:      &collaborationpb.Share{Expiration: utils.TimeToTS(time.Now().Add(24 * time.Hour))},
					UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"expiration"}},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_OK))
				manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 1)
			})

			It("does not check when the expiration of a manager share is removed", func() {
				getShareResponse.Expiration = utils.TimeToTS(time.Now().Add(24 * time.Hour))

				updateShareResponse, err := provider.UpdateShare(ctx, &collaborationpb.UpdateShareRequest{
					Ref:        updateShareRef,
					Share:      &collaborationpb.Share{},
					UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"expiration"}},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_OK))
				manager.AssertNumberOfCalls(GinkgoT(), "ListShares", 0)
				manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 1)
			})

			It("does not check when the update mask does not include the expiration", func() {
				updateShareResponse, err := provider.UpdateShare(ctx, &collaborationpb.UpdateShareRequest{
					Ref: updateShareRef,
					Share: &collaborationpb.Share{
						Permissions: &collaborationpb.SharePermissions{Permissions: managerPerms},
						Expiration:  utils.TimeToTS(time.Now().Add(24 * time.Hour)),
					},
					UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"permissions"}},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_OK))
				manager.AssertNumberOfCalls(GinkgoT(), "ListShares", 0)
				manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 1)
			})

			It("returns internal error when listing shares fails", func() {
				manager.On("ListShares", mock.Anything, mock.Anything).Return(nil, errors.New("storage error"))

				updateShareResponse, err := provider.UpdateShare(ctx, &collaborationpb.UpdateShareRequest{
					Ref: updateShareRef,
					Share: &collaborationpb.Share{Permissions: &collaborationpb.SharePermissions{
						Permissions: &providerpb.ResourcePermissions{Stat: true},
					}},
					UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"permissions"}},
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(updateShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_INTERNAL))
				manager.AssertNumberOfCalls(GinkgoT(), "UpdateShare", 0)
			})
		})
	})

	Describe("RemoveShare", func() {
		var (
			spaceRootStatResponse *providerpb.StatResponse
			managerPerms          *providerpb.ResourcePermissions
			removeShareRef        *collaborationpb.ShareReference
		)

		BeforeEach(func() {
			managerPerms = conversions.RoleFromName("manager").CS3ResourcePermissions()

			// statResourceResponse that represents a space root
			spaceRootStatResponse = &providerpb.StatResponse{
				Status: status.NewOK(ctx),
				Info: &providerpb.ResourceInfo{
					Id: &providerpb.ResourceId{
						StorageId: "storage1",
						SpaceId:   "space1",
						OpaqueId:  "space1",
					},
					Space: &providerpb.StorageSpace{
						Root: &providerpb.ResourceId{
							StorageId: "storage1",
							SpaceId:   "space1",
							OpaqueId:  "space1",
						},
					},
					PermissionSet: managerPerms,
				},
			}
			getShareResponse.Id = &collaborationpb.ShareId{OpaqueId: "share-to-remove"}
			getShareResponse.Permissions = &collaborationpb.SharePermissions{Permissions: managerPerms}
			getShareResponse.ResourceId = spaceRootStatResponse.Info.Id

			removeShareRef = &collaborationpb.ShareReference{
				Spec: &collaborationpb.ShareReference_Id{
					Id: &collaborationpb.ShareId{OpaqueId: "share-to-remove"},
				},
			}

			manager.On("Unshare", mock.Anything, mock.Anything).Return(nil)
		})

		It("returns not found for a share that does not exist", func() {
			manager.On("GetShare", mock.Anything, mock.Anything).Unset()
			manager.On("GetShare", mock.Anything, mock.Anything).Return(nil, errtypes.NotFound("share-to-remove"))

			removeShareResponse, err := provider.RemoveShare(ctx, &collaborationpb.RemoveShareRequest{
				Ref: removeShareRef,
			})

			Expect(err).ToNot(HaveOccurred())
			Expect(removeShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_NOT_FOUND))
			manager.AssertNumberOfCalls(GinkgoT(), "Unshare", 0)
		})

		// When removing a Space Member, we want to ensure that at least one Grantee remains that has Permission
		// to invite new members to the space.
		Context("when removing a share on a space root", func() {
			BeforeEach(func() {
				gatewayClient.On("Stat", mock.Anything, mock.Anything).Unset()
				gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(spaceRootStatResponse, nil)
			})

			It("denies removal when it would be the last manager share", func() {
				manager.On("ListShares", mock.Anything, mock.Anything).Return([]*collaborationpb.Share{
					getShareResponse, // only the share being removed
				}, nil)

				removeShareResponse, err := provider.RemoveShare(ctx, &collaborationpb.RemoveShareRequest{
					Ref: removeShareRef,
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(removeShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_PERMISSION_DENIED))
				manager.AssertNumberOfCalls(GinkgoT(), "Unshare", 0)
			})

			It("denies removal when remaining shares only have AddGrant but not RemoveGrant", func() {
				manager.On("ListShares", mock.Anything, mock.Anything).Return([]*collaborationpb.Share{
					getShareResponse,
					{
						Id: &collaborationpb.ShareId{OpaqueId: "other-share"},
						Permissions: &collaborationpb.SharePermissions{
							Permissions: &providerpb.ResourcePermissions{AddGrant: true, RemoveGrant: false},
						},
					},
				}, nil)

				removeShareResponse, err := provider.RemoveShare(ctx, &collaborationpb.RemoveShareRequest{
					Ref: removeShareRef,
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(removeShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_PERMISSION_DENIED))
				manager.AssertNumberOfCalls(GinkgoT(), "Unshare", 0)
			})

			It("denies removal when remaining shares only have RemoveGrant but not AddGrant", func() {
				manager.On("ListShares", mock.Anything, mock.Anything).Return([]*collaborationpb.Share{
					getShareResponse,
					{
						Id: &collaborationpb.ShareId{OpaqueId: "other-share"},
						Permissions: &collaborationpb.SharePermissions{
							Permissions: &providerpb.ResourcePermissions{AddGrant: false, RemoveGrant: true},
						},
					},
				}, nil)

				removeShareResponse, err := provider.RemoveShare(ctx, &collaborationpb.RemoveShareRequest{
					Ref: removeShareRef,
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(removeShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_PERMISSION_DENIED))
				manager.AssertNumberOfCalls(GinkgoT(), "Unshare", 0)
			})

			It("allows removal when another share with both AddGrant and RemoveGrant remains", func() {
				manager.On("ListShares", mock.Anything, mock.Anything).Return([]*collaborationpb.Share{
					getShareResponse,
					{
						Id:          &collaborationpb.ShareId{OpaqueId: "manager-share"},
						Permissions: &collaborationpb.SharePermissions{Permissions: managerPerms},
					},
				}, nil)

				removeShareResponse, err := provider.RemoveShare(ctx, &collaborationpb.RemoveShareRequest{
					Ref: removeShareRef,
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(removeShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_OK))
				manager.AssertNumberOfCalls(GinkgoT(), "Unshare", 1)
			})

			It("denies removal when the only other manager share expires", func() {
				manager.On("ListShares", mock.Anything, mock.Anything).Return([]*collaborationpb.Share{
					getShareResponse,
					{
						Id:          &collaborationpb.ShareId{OpaqueId: "temporary-manager"},
						Permissions: &collaborationpb.SharePermissions{Permissions: managerPerms},
						Expiration:  utils.TimeToTS(time.Now().Add(24 * time.Hour)),
					},
				}, nil)

				removeShareResponse, err := provider.RemoveShare(ctx, &collaborationpb.RemoveShareRequest{
					Ref: removeShareRef,
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(removeShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_PERMISSION_DENIED))
				manager.AssertNumberOfCalls(GinkgoT(), "Unshare", 0)
			})

			It("allows removal when a permanent manager share remains next to an expiring one", func() {
				manager.On("ListShares", mock.Anything, mock.Anything).Return([]*collaborationpb.Share{
					getShareResponse,
					{
						Id:          &collaborationpb.ShareId{OpaqueId: "temporary-manager"},
						Permissions: &collaborationpb.SharePermissions{Permissions: managerPerms},
						Expiration:  utils.TimeToTS(time.Now().Add(24 * time.Hour)),
					},
					{
						Id:          &collaborationpb.ShareId{OpaqueId: "permanent-manager"},
						Permissions: &collaborationpb.SharePermissions{Permissions: managerPerms},
					},
				}, nil)

				removeShareResponse, err := provider.RemoveShare(ctx, &collaborationpb.RemoveShareRequest{
					Ref: removeShareRef,
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(removeShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_OK))
				manager.AssertNumberOfCalls(GinkgoT(), "Unshare", 1)
			})

			It("returns internal error when listing shares fails", func() {
				manager.On("ListShares", mock.Anything, mock.Anything).Return(nil, errors.New("storage error"))

				removeShareResponse, err := provider.RemoveShare(ctx, &collaborationpb.RemoveShareRequest{
					Ref: removeShareRef,
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(removeShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_INTERNAL))
				manager.AssertNumberOfCalls(GinkgoT(), "Unshare", 0)
			})
		})
		Context("when removing a share on a non-space-root resource", func() {
			It("does not check for remaining manager shares and succeeds", func() {
				// statResourceResponse (default) is not a space root
				removeShareResponse, err := provider.RemoveShare(ctx, &collaborationpb.RemoveShareRequest{
					Ref: removeShareRef,
				})

				Expect(err).ToNot(HaveOccurred())
				Expect(removeShareResponse.Status.Code).To(Equal(rpcpb.Code_CODE_OK))
				manager.AssertNumberOfCalls(GinkgoT(), "ListShares", 0)
				manager.AssertNumberOfCalls(GinkgoT(), "Unshare", 1)
			})

			DescribeTable("only the share creator, owner, or a user with RemoveGrant permission may delete the share",
				func(
					resourcePermissions *providerpb.ResourcePermissions,
					shareCreator *userpb.UserId,
					shareOwner *userpb.UserId,
					expectedCode rpcpb.Code,
					expectedUnshareCalls int,
				) {
					statResourceResponse.Info.PermissionSet = resourcePermissions
					getShareResponse.Creator = shareCreator
					getShareResponse.Owner = shareOwner

					removeShareResponse, err := provider.RemoveShare(ctx, &collaborationpb.RemoveShareRequest{
						Ref: removeShareRef,
					})

					Expect(err).ToNot(HaveOccurred())
					Expect(removeShareResponse.Status.Code).To(Equal(expectedCode))
					manager.AssertNumberOfCalls(GinkgoT(), "Unshare", expectedUnshareCalls)
				},
				Entry(
					"denies deletion when user is neither the owner/creator nor has RemoveGrant",
					&providerpb.ResourcePermissions{Stat: true, InitiateFileDownload: true},
					bob.GetId(), // creator = bob
					bob.GetId(), // owner = bob
					rpcpb.Code_CODE_PERMISSION_DENIED,
					0,
				),
				Entry(
					"allows deletion when user is the creator of the share",
					&providerpb.ResourcePermissions{Stat: true, InitiateFileDownload: true},
					alice.GetId(), // creator = alice (the logged-in user)
					bob.GetId(),   // owner = bob
					rpcpb.Code_CODE_OK,
					1,
				),
				Entry(
					"allows deletion when user is the owner of the share",
					&providerpb.ResourcePermissions{Stat: true, InitiateFileDownload: true},
					bob.GetId(),   // creator = bob
					alice.GetId(), // owner = alice (the logged-in user)
					rpcpb.Code_CODE_OK,
					1,
				),
				Entry(
					"allows deletion when user has RemoveGrant permission on the resource",
					&providerpb.ResourcePermissions{Stat: true, InitiateFileDownload: true, RemoveGrant: true},
					bob.GetId(), // creator = bob
					bob.GetId(), // owner = bob
					rpcpb.Code_CODE_OK,
					1,
				),
			)
		})

	})
})

var _ = Describe("helpers", func() {
	type GetMountpointAndUnmountedSharesArgs struct {
		withName                   string
		withResourceId             *providerpb.ResourceId
		listReceivedSharesResponse *collaborationpb.ListReceivedSharesResponse
		listReceivedSharesError    error
		expectedName               string
	}
	DescribeTable("GetMountpointAndUnmountedShares",
		func(args GetMountpointAndUnmountedSharesArgs) {
			gatewayClient := cs3mocks.NewGatewayAPIClient(GinkgoT())

			gatewayClient.EXPECT().
				ListReceivedShares(mock.Anything, mock.Anything).
				RunAndReturn(func(ctx context.Context, request *collaborationpb.ListReceivedSharesRequest, option ...grpc.CallOption) (*collaborationpb.ListReceivedSharesResponse, error) {
					return args.listReceivedSharesResponse, args.listReceivedSharesError
				})

			statCallCount := 0

			for _, s := range args.listReceivedSharesResponse.GetShares() {
				if s.GetState() != collaborationpb.ShareState_SHARE_STATE_ACCEPTED {
					continue
				}

				// add one for every accepted share where the resource id matches
				if utils.ResourceIDEqual(s.GetShare().GetResourceId(), args.withResourceId) {
					statCallCount++
				}

				// add one for every accepted share where the mountpoint patch matches
				if s.GetMountPoint().GetPath() == filepath.Clean(args.withName) {
					statCallCount++
				}
			}

			if statCallCount > 0 {
				gatewayClient.EXPECT().
					Stat(mock.Anything, mock.Anything, mock.Anything).
					RunAndReturn(func(ctx context.Context, request *providerpb.StatRequest, option ...grpc.CallOption) (*providerpb.StatResponse, error) {
						return &providerpb.StatResponse{
							Status: status.NewOK(ctx),
						}, nil
					}).Times(statCallCount)
			}

			availableMountpoint, _, err := usershareprovider.GetMountpointAndUnmountedShares(context.Background(), gatewayClient, args.withResourceId, args.withName, nil)

			if args.listReceivedSharesError != nil {
				Expect(err).To(HaveOccurred(), "expected error, got none")
				return
			}

			Expect(availableMountpoint).To(Equal(args.expectedName), "expected mountpoint %s, got %s", args.expectedName, availableMountpoint)

			gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything, mock.Anything).Unset()
		},
		Entry(
			"listing received shares errors",
			GetMountpointAndUnmountedSharesArgs{
				listReceivedSharesError: errors.New("some error"),
			},
		),
		Entry(
			"returns the given name if no shares are found",
			GetMountpointAndUnmountedSharesArgs{
				withName: "name1",
				listReceivedSharesResponse: &collaborationpb.ListReceivedSharesResponse{
					Status: status.NewOK(context.Background()),
				},
				expectedName: "name1",
			},
		),
		Entry(
			"returns the path as name if a share with the same resourceId is found",
			GetMountpointAndUnmountedSharesArgs{
				withName: "name",
				withResourceId: &providerpb.ResourceId{
					StorageId: "1",
					OpaqueId:  "2",
					SpaceId:   "3",
				},
				listReceivedSharesResponse: &collaborationpb.ListReceivedSharesResponse{
					Status: status.NewOK(context.Background()),
					Shares: []*collaborationpb.ReceivedShare{
						{
							State: collaborationpb.ShareState_SHARE_STATE_ACCEPTED,
							MountPoint: &providerpb.Reference{
								Path: "path",
							},
							Share: &collaborationpb.Share{
								ResourceId: &providerpb.ResourceId{
									StorageId: "1",
									OpaqueId:  "2",
									SpaceId:   "3",
								},
							},
						},
					},
				},
				expectedName: "path",
			},
		),
		Entry(
			"enumerates the name if a share with the same path already exists",
			GetMountpointAndUnmountedSharesArgs{
				withName: "some name",
				listReceivedSharesResponse: &collaborationpb.ListReceivedSharesResponse{
					Status: status.NewOK(context.Background()),
					Shares: []*collaborationpb.ReceivedShare{
						{
							State: collaborationpb.ShareState_SHARE_STATE_ACCEPTED,
							MountPoint: &providerpb.Reference{
								Path: "some name",
							},
							Share: &collaborationpb.Share{
								ResourceId: &providerpb.ResourceId{
									StorageId: "1",
									OpaqueId:  "2",
									SpaceId:   "3",
								},
							},
						},
					},
				},
				expectedName: "some name (1)",
			},
		),
	)
})
