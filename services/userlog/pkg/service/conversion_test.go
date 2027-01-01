package service_test

import (
	"context"
	"errors"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	user "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	invitepb "github.com/cs3org/go-cs3apis/cs3/ocm/invite/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	types "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	ocEvents "github.com/opencloud-eu/opencloud/pkg/events"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/userlog/pkg/service"
)

var _ = Describe("Converter", func() {
	var (
		gatewayClient *cs3mocks.GatewayAPIClient
		selector      pool.Selectable[gateway.GatewayAPIClient]
		converter     *service.Converter

		// what ocmd makes of the sender "<uuid>@<issuer>@<provider domain>" of an incoming share
		sharer = &user.UserId{
			Type:     user.UserType_USER_TYPE_FEDERATED,
			OpaqueId: "4c510ada-c86b-4815-8820-42cdf82c3d51@https://remote.example.org",
			Idp:      "remote.example.org",
		}
		grantee = &user.UserId{OpaqueId: "f7fbf8c8-139b-4376-b307-cf0a8c2d0d9c", Idp: "https://local.example.org"}
		ctime   = &types.Timestamp{Seconds: 1700000000}
	)

	BeforeEach(func() {
		pool.RemoveSelector("GatewaySelector" + "eu.opencloud.api.gateway")
		gatewayClient = &cs3mocks.GatewayAPIClient{}
		selector = pool.GetSelector[gateway.GatewayAPIClient](
			"GatewaySelector",
			"eu.opencloud.api.gateway",
			func(cc grpc.ClientConnInterface) gateway.GatewayAPIClient {
				return gatewayClient
			},
		)
		converter = service.NewConverter(context.Background(), "en", selector, "userlog", "", "en", log.NopLogger())
	})

	Describe("ocm shares", func() {
		It("converts a received share and resolves the sharer for the grantee", func() {
			gatewayClient.On("GetAcceptedUser", mock.Anything, mock.MatchedBy(func(req *invitepb.GetAcceptedUserRequest) bool {
				var filter user.UserId
				if err := utils.UnmarshalJSONToProtoV1(req.GetOpaque().GetMap()["user-filter"].GetValue(), &filter); err != nil {
					return false
				}
				return req.GetRemoteUserId().GetOpaqueId() == sharer.GetOpaqueId() && filter.GetOpaqueId() == grantee.GetOpaqueId()
			})).Return(&invitepb.GetAcceptedUserResponse{
				Status:     &rpc.Status{Code: rpc.Code_CODE_OK},
				RemoteUser: &user.User{Id: sharer, Username: "einstein", DisplayName: "Albert Einstein"},
			}, nil)

			n, err := converter.ConvertEvent("eventid", events.OCMCoreShareCreated{
				ShareID:       "shareid",
				Executant:     sharer,
				GranteeUserID: grantee,
				ItemID:        "remote-item-id",
				ResourceName:  "relativity",
				CTime:         ctime,
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(n.Subject).To(Equal("Resource shared"))
			Expect(n.Message).To(Equal("Albert Einstein shared relativity with you"))
			Expect(n.UserName).To(Equal("einstein"))
			Expect(n.ResourceID).To(Equal("shareid"))
			Expect(n.ResourceType).To(Equal("share"))
			Expect(n.MessageDetails["share"]).To(Equal(map[string]string{"id": "shareid"}))
			Expect(n.MessageDetails["resource"]).To(Equal(map[string]string{"name": "relativity"}))
		})

		It("names the provider domain when the sharer cannot be resolved", func() {
			gatewayClient.On("GetAcceptedUser", mock.Anything, mock.Anything).Return(&invitepb.GetAcceptedUserResponse{
				Status: &rpc.Status{Code: rpc.Code_CODE_NOT_FOUND},
			}, nil)

			n, err := converter.ConvertEvent("eventid", events.OCMCoreShareDelete{
				ShareID:      "shareid",
				Executant:    sharer,
				Grantee:      grantee,
				ResourceName: "relativity",
				CTime:        ctime,
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(n.Subject).To(Equal("Resource unshared"))
			Expect(n.Message).To(Equal("Someone at remote.example.org unshared relativity with you"))
			Expect(n.MessageRaw).To(Equal("Someone at remote.example.org unshared {resource} with you"))
			Expect(n.ResourceID).To(Equal("shareid"))
			Expect(n.MessageDetails).ToNot(HaveKey("user"))
			Expect(n.MessageDetails["resource"]).To(Equal(map[string]string{"name": "relativity"}))
		})

		It("names the creator of the share, not the owner, when the share is removed", func() {
			// e.g. a share from a project space, which is owned by the space owner
			owner := &user.UserId{
				Type:     user.UserType_USER_TYPE_FEDERATED,
				OpaqueId: "0b4ea7ac-07e2-4bd4-9cd5-bd8bf3e4b6a1@https://remote.example.org",
				Idp:      "remote.example.org",
			}
			gatewayClient.On("GetAcceptedUser", mock.Anything, mock.MatchedBy(func(req *invitepb.GetAcceptedUserRequest) bool {
				return req.GetRemoteUserId().GetOpaqueId() == sharer.GetOpaqueId()
			})).Return(&invitepb.GetAcceptedUserResponse{
				Status:     &rpc.Status{Code: rpc.Code_CODE_OK},
				RemoteUser: &user.User{Id: sharer, Username: "einstein", DisplayName: "Albert Einstein"},
			}, nil)

			n, err := converter.ConvertEvent("eventid", events.OCMCoreShareDelete{
				ShareID:      "shareid",
				Executant:    sharer,
				Sharer:       owner,
				Grantee:      grantee,
				ResourceName: "relativity",
				CTime:        ctime,
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(n.Message).To(Equal("Albert Einstein unshared relativity with you"))
			Expect(n.UserName).To(Equal("einstein"))
		})

		It("does not name a provider that is no hostname", func() {
			gatewayClient.On("GetAcceptedUser", mock.Anything, mock.Anything).Return(&invitepb.GetAcceptedUserResponse{
				Status: &rpc.Status{Code: rpc.Code_CODE_NOT_FOUND},
			}, nil)

			n, err := converter.ConvertEvent("eventid", events.OCMCoreShareCreated{
				ShareID: "shareid",
				Executant: &user.UserId{
					Type:     user.UserType_USER_TYPE_FEDERATED,
					OpaqueId: "4c510ada-c86b-4815-8820-42cdf82c3d51@https://remote.example.org",
					Idp:      `<img src=x onerror="alert(1)">`,
				},
				GranteeUserID: grantee,
				ResourceName:  "relativity",
				CTime:         ctime,
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(n.Message).To(Equal("Someone shared relativity with you"))
			Expect(n.MessageRaw).To(Equal("Someone shared {resource} with you"))
		})

		It("looks up a sharer that cannot be resolved only once", func() {
			gatewayClient.On("GetAcceptedUser", mock.Anything, mock.Anything).Return(nil, context.DeadlineExceeded).Once()

			for range 2 {
				n, err := converter.ConvertEvent("eventid", events.OCMCoreShareDelete{
					ShareID:      "shareid",
					Executant:    sharer,
					Grantee:      grantee,
					ResourceName: "relativity",
					CTime:        ctime,
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(n.Message).To(Equal("Someone at remote.example.org unshared relativity with you"))
			}
			gatewayClient.AssertNumberOfCalls(GinkgoT(), "GetAcceptedUser", 1)
		})

		DescribeTable("names the provider domain when the lookup fails",
			func(granteeID string, res *invitepb.GetAcceptedUserResponse, lookupErr error, lookups int) {
				gatewayClient.On("GetAcceptedUser", mock.Anything, mock.Anything).Return(res, lookupErr)

				n, err := converter.ConvertEvent("eventid", events.OCMCoreShareDelete{
					ShareID:      "shareid",
					Executant:    sharer,
					Grantee:      &user.UserId{OpaqueId: granteeID},
					ResourceName: "relativity",
					CTime:        ctime,
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(n.Message).To(Equal("Someone at remote.example.org unshared relativity with you"))
				gatewayClient.AssertNumberOfCalls(GinkgoT(), "GetAcceptedUser", lookups)
			},
			Entry("the request fails", "grantee", nil, errors.New("unavailable"), 1),
			Entry("the invite manager does not answer in time", "grantee", nil, context.DeadlineExceeded, 1),
			Entry("the invite manager answers with an error", "grantee", &invitepb.GetAcceptedUserResponse{
				Status: &rpc.Status{Code: rpc.Code_CODE_INTERNAL},
			}, nil, 1),
			Entry("the grantee cannot be marshalled", "\xff", nil, nil, 0),
		)

		It("names the provider domain when there is no gateway", func() {
			converter = service.NewConverter(context.Background(), "en", noGateway{}, "userlog", "", "en", log.NopLogger())

			n, err := converter.ConvertEvent("eventid", events.OCMCoreShareDelete{
				ShareID:      "shareid",
				Executant:    sharer,
				Grantee:      grantee,
				ResourceName: "relativity",
				CTime:        ctime,
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(n.Message).To(Equal("Someone at remote.example.org unshared relativity with you"))
		})
	})

	Describe("context", func() {
		var (
			ctx    context.Context
			cancel context.CancelFunc

			// expectLookup checks the context of a lookup: it has no token and ends with the request
			expectLookup = func(args mock.Arguments) {
				defer GinkgoRecover()
				lookupCtx := args.Get(0).(context.Context)
				md, _ := metadata.FromOutgoingContext(lookupCtx)
				Expect(md.Get(revactx.TokenHeader)).To(BeEmpty())
				Expect(lookupCtx.Err()).ToNot(HaveOccurred())
				cancel()
				Expect(lookupCtx.Err()).To(MatchError(context.Canceled))
			}
		)

		BeforeEach(func() {
			ctx, cancel = context.WithCancel(context.Background())
			DeferCleanup(cancel)
			ctx = metadata.AppendToOutgoingContext(ctx, revactx.TokenHeader, "service-account-token")
			converter = service.NewConverter(ctx, "en", selector, "userlog", "", "en", log.NopLogger())
		})

		It("looks up a federated sharer without the token until the request ends", func() {
			gatewayClient.On("GetAcceptedUser", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
				_, hasDeadline := args.Get(0).(context.Context).Deadline()
				Expect(hasDeadline).To(BeTrue())
				expectLookup(args)
			}).Return(nil, context.Canceled)

			_, err := converter.ConvertEvent("eventid", events.OCMCoreShareCreated{
				ShareID:       "shareid",
				Executant:     sharer,
				GranteeUserID: grantee,
				ResourceName:  "relativity",
				CTime:         ctime,
			})
			Expect(err).ToNot(HaveOccurred())
			gatewayClient.AssertNumberOfCalls(GinkgoT(), "GetAcceptedUser", 1)
		})

		DescribeTable("looks up the executant without the token until the request ends", func(event any) {
			gatewayClient.On("GetUser", mock.Anything, mock.Anything).Run(expectLookup).Return(nil, context.Canceled)

			_, err := converter.ConvertEvent("eventid", event)
			Expect(err).To(MatchError(context.Canceled))
			gatewayClient.AssertNumberOfCalls(GinkgoT(), "GetUser", 1)
		},
			Entry("space deleted", events.SpaceDeleted{Executant: grantee}),
			Entry("space shared", events.SpaceShared{Executant: grantee}),
			Entry("share created", events.ShareCreated{Executant: grantee}),
			Entry("mention", ocEvents.ResourceMention{Executant: grantee, Ref: &provider.Reference{}}),
		)
	})
})

// noGateway is a selector that has no gateway to offer
type noGateway struct{}

func (noGateway) Next(...pool.Option) (gateway.GatewayAPIClient, error) {
	return nil, errors.New("no gateway available")
}
