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

package gateway

import (
	"context"
	"encoding/json"
	"errors"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpcv1beta1 "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	collaborationv1beta1 "github.com/cs3org/go-cs3apis/cs3/sharing/collaboration/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	registryv1beta1 "github.com/cs3org/go-cs3apis/cs3/storage/registry/v1beta1"
	typesv1beta1 "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	gstatus "google.golang.org/grpc/status"

	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/cache"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
)

// providerAddr is the fake address used for all mock pool selectors.
const providerAddr = "storage-provider:9999"

// newTestSvc builds a minimal svc suitable for unit tests, injecting
// mock pool clients via named selectors so no real gRPC connections are made.
func newTestSvc(
	registryMock *cs3mocks.StorageRegistryAPIClient,
	spacesMock *cs3mocks.SpacesAPIClient,
	collaborationMock *cs3mocks.CollaborationAPIClient,
) *svc {
	// Register mocks into the pool using the same selector names that the
	// production code resolves through pool.GetStorageRegistryClient,
	// pool.GetSpacesProviderServiceClient, and pool.GetUserShareProviderClient.
	pool.RemoveSelector("StorageRegistrySelector" + providerAddr)
	pool.GetSelector[registryv1beta1.RegistryAPIClient](
		"StorageRegistrySelector",
		providerAddr,
		func(_ grpc.ClientConnInterface) registryv1beta1.RegistryAPIClient {
			return registryMock
		},
	)

	pool.RemoveSelector("SpacesProviderSelector" + providerAddr)
	pool.GetSelector[provider.SpacesAPIClient](
		"SpacesProviderSelector",
		providerAddr,
		func(_ grpc.ClientConnInterface) provider.SpacesAPIClient {
			return spacesMock
		},
	)

	pool.RemoveSelector("SharingCollaborationSelector" + providerAddr)
	pool.GetSelector[collaborationv1beta1.CollaborationAPIClient](
		"SharingCollaborationSelector",
		providerAddr,
		func(_ grpc.ClientConnInterface) collaborationv1beta1.CollaborationAPIClient {
			return collaborationMock
		},
	)

	return &svc{
		c: &config{
			StorageRegistryEndpoint:   providerAddr,
			UserShareProviderEndpoint: providerAddr,
		},
		providerCache: cache.GetProviderCache(cache.Config{Store: "noop"}),
	}
}

// providerInfoWithAddress returns a ProviderInfo whose Address field is set to
// providerAddr so that the gateway will look up the right pool selector.
func providerInfoWithAddress() *registryv1beta1.ProviderInfo {
	spacesJSON, _ := json.Marshal([]*provider.StorageSpace{{
		Root: &provider.ResourceId{
			StorageId: "storageid",
			SpaceId:   "spaceid",
			OpaqueId:  "spaceid",
		},
	}})
	return &registryv1beta1.ProviderInfo{
		Address: providerAddr,
		Opaque: &typesv1beta1.Opaque{
			Map: map[string]*typesv1beta1.OpaqueEntry{
				"spaces": {
					Decoder: "json",
					Value:   spacesJSON,
				},
			},
		},
	}
}

var _ = Describe("CreateStorageSpace", func() {
	var (
		ctx               context.Context
		registryMock      *cs3mocks.StorageRegistryAPIClient
		spacesMock        *cs3mocks.SpacesAPIClient
		collaborationMock *cs3mocks.CollaborationAPIClient
		s                 *svc

		creatorUser = &userpb.User{
			Id: &userpb.UserId{OpaqueId: "alice", Idp: "idp"},
		}

		// A CreateStorageSpace response representing a freshly created project space.
		createdSpaceID = &provider.StorageSpaceId{
			OpaqueId: storagespace.FormatStorageID("storageid", "spaceid"),
		}
		createdSpaceRoot = &provider.ResourceId{
			StorageId: "storageid",
			SpaceId:   "spaceid",
			OpaqueId:  "spaceid",
		}
		successfulCreateSpaceResp = &provider.CreateStorageSpaceResponse{
			Status: status.NewOK(context.Background()),
			StorageSpace: &provider.StorageSpace{
				Id:   createdSpaceID,
				Root: createdSpaceRoot,
			},
		}
	)

	BeforeEach(func() {
		registryMock = cs3mocks.NewStorageRegistryAPIClient(GinkgoT())
		spacesMock = cs3mocks.NewSpacesAPIClient(GinkgoT())
		collaborationMock = cs3mocks.NewCollaborationAPIClient(GinkgoT())
		s = newTestSvc(registryMock, spacesMock, collaborationMock)
		ctx = ctxpkg.ContextSetUser(context.Background(), creatorUser)

		// Default: registry resolves to our mock provider for both GetStorageProviders
		// (used in CreateStorageSpace) and ListStorageProviders (used in DeleteStorageSpace
		// during rollback).
		registryMock.EXPECT().
			GetStorageProviders(mock.Anything, mock.Anything, mock.Anything).
			Return(&registryv1beta1.GetStorageProvidersResponse{
				Status:    status.NewOK(ctx),
				Providers: []*registryv1beta1.ProviderInfo{providerInfoWithAddress()},
			}, nil).Maybe()

		registryMock.EXPECT().
			ListStorageProviders(mock.Anything, mock.Anything, mock.Anything).
			Return(&registryv1beta1.ListStorageProvidersResponse{
				Status:    status.NewOK(ctx),
				Providers: []*registryv1beta1.ProviderInfo{providerInfoWithAddress()},
			}, nil).Maybe()

		// Default: the storage provider creates the space successfully.
		spacesMock.EXPECT().
			CreateStorageSpace(mock.Anything, mock.Anything, mock.Anything).
			Return(successfulCreateSpaceResp, nil).Maybe()
	})

	Context("personal space", func() {
		It("skips the initial share and returns success", func() {
			resp, err := s.CreateStorageSpace(ctx, &provider.CreateStorageSpaceRequest{
				Type: "personal",
			})

			Expect(err).ToNot(HaveOccurred())
			Expect(resp.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK))
			// No share must be created for personal spaces.
			collaborationMock.AssertNotCalled(GinkgoT(), "CreateShare")
		})
	})

	Context("requested space id", func() {
		// registrySpace returns the space the gateway asked the registry to find a provider for
		registrySpace := func() *provider.StorageSpace {
			for _, call := range registryMock.Calls {
				if call.Method != "GetStorageProviders" {
					continue
				}
				req := call.Arguments.Get(1).(*registryv1beta1.GetStorageProvidersRequest)
				space := &provider.StorageSpace{}
				Expect(utils.ReadJSONFromOpaque(req.GetOpaque(), "space", space)).To(Succeed())
				return space
			}
			Fail("GetStorageProviders was not called")
			return nil
		}

		It("passes the spaceid from the opaque on to the registry", func() {
			resp, err := s.CreateStorageSpace(ctx, &provider.CreateStorageSpaceRequest{
				Opaque: utils.AppendPlainToOpaque(nil, "spaceid", "requested-id"),
				Type:   "personal",
			})

			Expect(err).ToNot(HaveOccurred())
			Expect(resp.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK))
			Expect(registrySpace().GetId().GetOpaqueId()).To(Equal("requested-id"))
		})

		It("requests the user id as the space id when creating a home", func() {
			resp, err := s.CreateHome(ctx, &provider.CreateHomeRequest{})

			Expect(err).ToNot(HaveOccurred())
			Expect(resp.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK))
			Expect(registrySpace().GetId().GetOpaqueId()).To(Equal("alice"))
			spacesMock.AssertCalled(GinkgoT(), "CreateStorageSpace", mock.Anything, mock.MatchedBy(func(req *provider.CreateStorageSpaceRequest) bool {
				return utils.ReadPlainFromOpaque(req.GetOpaque(), "spaceid") == "alice"
			}))
		})

		It("does not panic on an opaque that only carries an id", func() {
			resp, err := s.CreateStorageSpace(ctx, &provider.CreateStorageSpaceRequest{
				Opaque: utils.AppendPlainToOpaque(nil, "id", "requested-id"),
				Type:   "personal",
			})

			Expect(err).ToNot(HaveOccurred())
			Expect(resp.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK))
			Expect(registrySpace().GetId()).To(BeNil())
		})
	})

	Context("non-personal space", func() {
		var req *provider.CreateStorageSpaceRequest

		BeforeEach(func() {
			req = &provider.CreateStorageSpaceRequest{Type: "project", Name: "My Project"}
		})

		It("creates the initial share and returns the space on success", func() {
			collaborationMock.EXPECT().
				CreateShare(mock.Anything, mock.Anything, mock.Anything).
				Return(&collaborationv1beta1.CreateShareResponse{
					Status: status.NewOK(ctx),
				}, nil).Once()

			resp, err := s.CreateStorageSpace(ctx, req)

			Expect(err).ToNot(HaveOccurred())
			Expect(resp.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK))
			Expect(resp.GetStorageSpace().GetId().GetOpaqueId()).To(Equal(createdSpaceID.OpaqueId))
			collaborationMock.AssertNumberOfCalls(GinkgoT(), "CreateShare", 1)
		})

		It("rolls back the space and returns an error when CreateShare returns a gRPC error", func() {
			collaborationMock.EXPECT().
				CreateShare(mock.Anything, mock.Anything, mock.Anything).
				Return(nil, errors.New("share service unavailable")).Once()

			spacesMock.EXPECT().
				DeleteStorageSpace(mock.Anything, mock.Anything, mock.Anything).
				Return(&provider.DeleteStorageSpaceResponse{
					Status: status.NewOK(ctx),
				}, nil).Twice()

			collaborationMock.EXPECT().
				ListShares(mock.Anything, mock.Anything).
				Return(&collaborationv1beta1.ListSharesResponse{
					Status: status.NewOK(ctx),
				}, nil).Once()

			resp, err := s.CreateStorageSpace(ctx, req)

			Expect(err).ToNot(HaveOccurred())
			Expect(resp.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_INTERNAL))
		})

		It("rolls back the space and returns an error when CreateShare returns a non-OK status", func() {
			collaborationMock.EXPECT().
				CreateShare(mock.Anything, mock.Anything, mock.Anything).
				Return(&collaborationv1beta1.CreateShareResponse{
					Status: status.NewInternal(ctx, "share store full"),
				}, nil).Once()

			spacesMock.EXPECT().
				DeleteStorageSpace(mock.Anything, mock.Anything, mock.Anything).
				Return(&provider.DeleteStorageSpaceResponse{
					Status: status.NewOK(ctx),
				}, nil).Twice()

			collaborationMock.EXPECT().
				ListShares(mock.Anything, mock.Anything).
				Return(&collaborationv1beta1.ListSharesResponse{
					Status: status.NewOK(ctx),
				}, nil).Once()

			resp, err := s.CreateStorageSpace(ctx, req)

			Expect(err).ToNot(HaveOccurred())
			Expect(resp.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_INTERNAL))
			// The status message should be propagated from the share response.
			Expect(resp.GetStatus().GetMessage()).To(ContainSubstring("share store full"))
		})

		It("still returns an error even if the rollback DeleteStorageSpace also fails", func() {
			collaborationMock.EXPECT().
				CreateShare(mock.Anything, mock.Anything, mock.Anything).
				Return(nil, errors.New("share service unavailable")).Once()

			spacesMock.EXPECT().
				DeleteStorageSpace(mock.Anything, mock.Anything, mock.Anything).
				Return(nil, errors.New("storage provider unavailable")).Once()

			resp, err := s.CreateStorageSpace(ctx, req)

			Expect(err).ToNot(HaveOccurred())
			Expect(resp.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_INTERNAL))
		})

		It("does not create an initial share when the storage provider fails to create the space", func() {
			spacesMock.EXPECT().
				CreateStorageSpace(mock.Anything, mock.Anything, mock.Anything).
				Unset()
			spacesMock.EXPECT().
				CreateStorageSpace(mock.Anything, mock.Anything, mock.Anything).
				Return(&provider.CreateStorageSpaceResponse{
					Status: status.NewInternal(ctx, "disk full"),
				}, nil).Once()

			resp, err := s.CreateStorageSpace(ctx, req)

			Expect(err).ToNot(HaveOccurred())
			Expect(resp.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_INTERNAL))
			collaborationMock.AssertNotCalled(GinkgoT(), "CreateShare")
		})
	})
})

// failingStorage answers a move with a gRPC error, as the auth interceptor does.
type failingStorage struct {
	provider.ProviderAPIClient
	err error
}

func (f failingStorage) Move(context.Context, *provider.MoveRequest, ...grpc.CallOption) (*provider.MoveResponse, error) {
	return nil, f.err
}

var _ = DescribeTable("Move when the storage answers with a gRPC error",
	func(code codes.Code, want rpcv1beta1.Code, wantErr codes.Code) {
		registryMock := cs3mocks.NewStorageRegistryAPIClient(GinkgoT())
		registryMock.EXPECT().ListStorageProviders(mock.Anything, mock.Anything, mock.Anything).
			Return(&registryv1beta1.ListStorageProvidersResponse{
				Status:    status.NewOK(context.Background()),
				Providers: []*registryv1beta1.ProviderInfo{providerInfoWithAddress()},
			}, nil)
		s := newTestSvc(registryMock, nil, nil)
		pool.RemoveSelector("StorageProviderSelector" + providerAddr)
		DeferCleanup(pool.RemoveSelector, "StorageProviderSelector"+providerAddr)
		pool.GetSelector[provider.ProviderAPIClient]("StorageProviderSelector", providerAddr, func(grpc.ClientConnInterface) provider.ProviderAPIClient {
			return failingStorage{err: gstatus.Error(code, "")}
		})

		res, err := s.Move(context.Background(), &provider.MoveRequest{
			Source: &provider.Reference{Path: "/a"}, Destination: &provider.Reference{Path: "/b"},
		})
		Expect(res.GetStatus().GetCode()).To(Equal(want))
		Expect(gstatus.Code(err)).To(Equal(wantErr))
	},
	Entry("a refusal becomes a status", codes.PermissionDenied, rpcv1beta1.Code_CODE_PERMISSION_DENIED, codes.OK),
	Entry("another error stays an error", codes.Unavailable, rpcv1beta1.Code_CODE_INVALID, codes.Unavailable),
)
