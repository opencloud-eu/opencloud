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

package grpc_test

import (
	"context"
	"os"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/auth/scope"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	jwt "github.com/opencloud-eu/opencloud/reva/pkg/token/manager/jwt"
	"google.golang.org/grpc/metadata"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("user providers", func() {
	var (
		dependencies []RevadConfig
		revads       map[string]*Revad

		existingIdp string

		ctx           context.Context
		serviceClient userpb.UserAPIClient

		user *userpb.User
	)

	BeforeEach(func() {
		user = &userpb.User{
			Id: &userpb.UserId{
				Idp:      existingIdp,
				OpaqueId: "f7fbf8c8-139b-4376-b307-cf0a8c2d0d9c",
				TenantId: "c239389d-c249-499d-ae80-07558429769a",
				Type:     userpb.UserType_USER_TYPE_PRIMARY,
			},
		}
	})

	JustBeforeEach(func() {
		var err error
		ctx = context.Background()

		// Add auth token
		tokenManager, err := jwt.New(map[string]interface{}{"secret": "changemeplease"})
		Expect(err).ToNot(HaveOccurred())
		scope, err := scope.AddOwnerScope(nil)
		Expect(err).ToNot(HaveOccurred())
		t, err := tokenManager.MintToken(ctx, user, scope)
		Expect(err).ToNot(HaveOccurred())
		ctx = ctxpkg.ContextSetToken(ctx, t)
		ctx = metadata.AppendToOutgoingContext(ctx, ctxpkg.TokenHeader, t)
		ctx = ctxpkg.ContextSetUser(ctx, user)

		revads, err = startRevads(dependencies, map[string]string{})
		Expect(err).ToNot(HaveOccurred())
		serviceClient, err = pool.GetUserProviderServiceClient(revads["users"].GrpcAddress)
		Expect(err).ToNot(HaveOccurred())
	})

	AfterEach(func() {
		for _, r := range revads {
			Expect(r.Cleanup(CurrentSpecReport().Failed())).To(Succeed())
		}
	})

	var assertGetUserByClaimResponses = func() {
		It("gets users as expected", func() {
			tests := map[string]string{
				"mail":     "einstein@example.org",
				"username": "einstein",
				"uid":      "123",
			}

			for claim, value := range tests {
				user, err := serviceClient.GetUserByClaim(ctx, &userpb.GetUserByClaimRequest{Claim: claim, Value: value})
				Expect(err).ToNot(HaveOccurred())
				Expect(user.User).ToNot(BeNil())
				Expect(user.User.Mail).To(Equal("einstein@example.org"))
			}
		})
	}

	var assertGetUserResponses = func() {
		It("gets users as expected", func() {
			tests := []struct {
				name   string
				userID *userpb.UserId
				want   *userpb.GetUserResponse
			}{
				{
					name: "simple",
					userID: &userpb.UserId{
						Idp:      existingIdp,
						OpaqueId: "f7fbf8c8-139b-4376-b307-cf0a8c2d0d9c",
						Type:     userpb.UserType_USER_TYPE_PRIMARY,
					},
					want: &userpb.GetUserResponse{
						Status: &rpc.Status{
							Code: 1,
						},
						User: &userpb.User{
							Username:    "marie",
							Mail:        "marie@example.org",
							DisplayName: "Marie Curie",
							Groups: []string{
								"radium-lovers",
								"polonium-lovers",
								"physics-lovers",
							},
						},
					},
				},
				{
					name: "not-existing opaqueId",
					userID: &userpb.UserId{
						Idp:      existingIdp,
						OpaqueId: "doesnote-xist-4376-b307-cf0a8c2d0d9c",
						Type:     userpb.UserType_USER_TYPE_PRIMARY,
					},
					want: &userpb.GetUserResponse{
						Status: &rpc.Status{
							Code: 6,
						},
					},
				},
				{
					name: "no opaqueId",
					userID: &userpb.UserId{
						Idp:      existingIdp,
						OpaqueId: "",
						Type:     userpb.UserType_USER_TYPE_PRIMARY,
					},
					want: &userpb.GetUserResponse{
						Status: &rpc.Status{
							Code: 6,
						},
					},
				},
				{
					name: "not-existing idp",
					userID: &userpb.UserId{
						Idp:      "http://does-not-exist:12345",
						OpaqueId: "f7fbf8c8-139b-4376-b307-cf0a8c2d0d9c",
						Type:     userpb.UserType_USER_TYPE_PRIMARY,
					},
					want: &userpb.GetUserResponse{
						Status: &rpc.Status{
							Code: 6,
						},
					},
				},
				{
					name: "no idp",
					userID: &userpb.UserId{
						OpaqueId: "f7fbf8c8-139b-4376-b307-cf0a8c2d0d9c",
					},
					want: &userpb.GetUserResponse{
						Status: &rpc.Status{
							Code: 1,
						},
						User: &userpb.User{
							Username:    "marie",
							Mail:        "marie@example.org",
							DisplayName: "Marie Curie",
							Groups: []string{
								"radium-lovers",
								"polonium-lovers",
								"physics-lovers",
							},
						},
					},
				},
			}

			for _, t := range tests {
				userResp, err := serviceClient.GetUser(ctx, &userpb.GetUserRequest{
					UserId: t.userID,
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(t.want.Status.Code).To(Equal(userResp.Status.Code))
				if t.want.User == nil {
					Expect(userResp.User).To(BeNil())
				} else {
					// make sure not to run into a nil pointer error
					Expect(userResp.User).ToNot(BeNil())
					Expect(t.want.User.Username).To(Equal(userResp.User.Username))
					Expect(t.want.User.Mail).To(Equal(userResp.User.Mail))
					Expect(t.want.User.DisplayName).To(Equal(userResp.User.DisplayName))
					Expect(t.want.User.Groups).To(Equal(userResp.User.Groups))
				}
			}
		})
	}

	var assertFindUsersResponses = func() {
		It("finds users by email", func() {
			res, err := serviceClient.FindUsers(ctx, &userpb.FindUsersRequest{
				Filters: []*userpb.Filter{
					{
						Type: userpb.Filter_TYPE_QUERY,
						Term: &userpb.Filter_Query{
							Query: "marie@example.org",
						},
					},
				},
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(len(res.Users)).To(Equal(1))
			user := res.Users[0]
			Expect(user.DisplayName).To(Equal("Marie Curie"))
		})

		It("finds users by displayname", func() {
			res, err := serviceClient.FindUsers(ctx, &userpb.FindUsersRequest{
				Filters: []*userpb.Filter{
					{
						Type: userpb.Filter_TYPE_QUERY,
						Term: &userpb.Filter_Query{
							Query: "Marie Curie",
						},
					},
				},
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(len(res.Users)).To(Equal(1))
			user := res.Users[0]
			Expect(user.Mail).To(Equal("marie@example.org"))
		})

		It("finds users by username", func() {
			res, err := serviceClient.FindUsers(ctx, &userpb.FindUsersRequest{
				Filters: []*userpb.Filter{
					{
						Type: userpb.Filter_TYPE_QUERY,
						Term: &userpb.Filter_Query{
							Query: "marie",
						},
					},
				},
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(len(res.Users)).To(Equal(1))
			user := res.Users[0]
			Expect(user.Mail).To(Equal("marie@example.org"))
		})

		It("finds users by id", func() {
			res, err := serviceClient.FindUsers(ctx, &userpb.FindUsersRequest{
				Filters: []*userpb.Filter{
					{
						Type: userpb.Filter_TYPE_QUERY,
						Term: &userpb.Filter_Query{
							Query: "f7fbf8c8-139b-4376-b307-cf0a8c2d0d9c",
						},
					},
				},
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(len(res.Users)).To(Equal(1))
			user := res.Users[0]
			Expect(user.Mail).To(Equal("marie@example.org"))
		})

		Context("in multi-tenancy scenarios", func() {
			Context("in tenant A", func() {
				BeforeEach(func() {
					user.Id.TenantId = "c239389d-c249-499d-ae80-07558429769a"
				})
				It("finds users of tenant A by email", func() {
					res, err := serviceClient.FindUsers(ctx, &userpb.FindUsersRequest{
						Filters: []*userpb.Filter{
							{
								Type: userpb.Filter_TYPE_QUERY,
								Term: &userpb.Filter_Query{
									Query: "marie",
								},
							},
						},
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(len(res.Users)).To(Equal(1))
					user := res.Users[0]
					Expect(user.Mail).To(Equal("marie@example.org"))
				})

				It("doesn't find users from other tenants", func() {
					res, err := serviceClient.FindUsers(ctx, &userpb.FindUsersRequest{
						Filters: []*userpb.Filter{
							{
								Type: userpb.Filter_TYPE_QUERY,
								Term: &userpb.Filter_Query{
									Query: "jen",
								},
							},
						},
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(res.Users).To(BeEmpty())
				})
			})

			Context("in tenant B", func() {
				BeforeEach(func() {
					user = &userpb.User{
						Id: &userpb.UserId{
							Idp:      existingIdp,
							OpaqueId: "79a91ae3-13da-4bab-9f91-63c60295c7cf",
							TenantId: "d375ba5e-1140-472a-b199-ca7d671a9fe1",
							Type:     userpb.UserType_USER_TYPE_PRIMARY,
						},
					}
				})
				It("finds users of tenant B by email", func() {
					res, err := serviceClient.FindUsers(ctx, &userpb.FindUsersRequest{
						Filters: []*userpb.Filter{
							{
								Type: userpb.Filter_TYPE_QUERY,
								Term: &userpb.Filter_Query{
									Query: "jen",
								},
							},
						},
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(len(res.Users)).To(Equal(1))
					user := res.Users[0]
					Expect(user.Mail).To(Equal("jen@example.org"))
				})

				It("doesn't find users from other tenants", func() {
					res, err := serviceClient.FindUsers(ctx, &userpb.FindUsersRequest{
						Filters: []*userpb.Filter{
							{
								Type: userpb.Filter_TYPE_QUERY,
								Term: &userpb.Filter_Query{
									Query: "marie",
								},
							},
						},
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(res.Users).To(BeEmpty())
				})
			})
		})
	}

	Describe("the json userprovider", func() {
		BeforeEach(func() {
			dependencies = []RevadConfig{
				{
					Name:   "users",
					Config: "userprovider-json.toml",
				},
			}
			existingIdp = "http://localhost:20080"
		})

		assertFindUsersResponses()
		assertGetUserResponses()
		assertGetUserByClaimResponses()
	})

	Describe("the demo userprovider", func() {
		BeforeEach(func() {
			dependencies = []RevadConfig{
				{
					Name:   "users",
					Config: "userprovider-demo.toml",
				},
			}
			existingIdp = "http://localhost:9998"
		})

		assertGetUserResponses()
		assertFindUsersResponses()
		assertGetUserByClaimResponses()
	})

	Describe("the ldap userprovider", func() {
		runldap := os.Getenv("RUN_LDAP_TESTS")
		BeforeEach(func() {
			if runldap == "" {
				Skip("Skipping LDAP tests")
			}
			dependencies = []RevadConfig{
				{
					Name:   "users",
					Config: "userprovider-ldap.toml",
				},
			}
			existingIdp = "http://localhost:20080"
		})

		assertGetUserResponses()
		assertFindUsersResponses()
		assertGetUserByClaimResponses()
	})
})
