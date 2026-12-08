package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userv1beta1 "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpcv1beta1 "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/pkg/log"
	userRoleMocks "github.com/opencloud-eu/opencloud/services/proxy/pkg/userroles/mocks"
	revactx "github.com/opencloud-eu/reva/v2/pkg/ctx"
	"github.com/opencloud-eu/reva/v2/pkg/rgrpc/todo/pool"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc"
)

var _ = Describe("Authenticating requests", Label("AppAuthAuthenticator"), func() {
	var authenticator Authenticator
	var roleAssigner *userRoleMocks.UserRoleAssigner
	var gatewayUser *userv1beta1.User
	var gatewayToken string
	BeforeEach(func() {
		pool.RemoveSelector("GatewaySelector" + "eu.opencloud.api.gateway")
		gatewayUser = &userv1beta1.User{Id: &userv1beta1.UserId{OpaqueId: "user-id"}, Username: "test-user"}
		gatewayToken = "reva-token"
		roleAssigner = &userRoleMocks.UserRoleAssigner{}
		authenticator = AppAuthAuthenticator{
			Logger: log.NewLogger(),
			RevaGatewaySelector: pool.GetSelector[gateway.GatewayAPIClient](
				"GatewaySelector",
				"eu.opencloud.api.gateway",
				func(cc grpc.ClientConnInterface) gateway.GatewayAPIClient {
					return appAuthGatewayClient{
						AuthenticateFunc: func(authType, clientID, clientSecret string) (string, *userv1beta1.User, rpcv1beta1.Code) {
							if authType != "appauth" {
								return "", nil, rpcv1beta1.Code_CODE_NOT_FOUND
							}

							if clientID == "test-user" && clientSecret == "AppPassword" {
								return gatewayToken, gatewayUser, rpcv1beta1.Code_CODE_OK
							}

							return "", nil, rpcv1beta1.Code_CODE_NOT_FOUND
						},
					}
				},
			),
			UserRoleAssigner: roleAssigner,
		}
	})

	When("the request contains correct data", func() {
		It("should successfully authenticate", func() {
			roleAssigner.On("ApplyUserRole", mock.Anything, gatewayUser).Return(gatewayUser, nil).Once()
			req := httptest.NewRequest(http.MethodGet, "http://example.com/example/path", http.NoBody)
			req.SetBasicAuth("test-user", "AppPassword")

			req2, valid := authenticator.Authenticate(req)

			Expect(valid).To(Equal(true))
			Expect(req2).ToNot(BeNil())
			user, ok := revactx.ContextGetUser(req2.Context())
			Expect(ok).To(BeTrue())
			Expect(user).To(Equal(gatewayUser))
			token, ok := revactx.ContextGetToken(req2.Context())
			Expect(ok).To(BeTrue())
			Expect(token).To(Equal("reva-token"))
		})
	})

	When("the request contains incorrect data", func() {
		It("should not successfully authenticate", func() {
			req := httptest.NewRequest(http.MethodGet, "http://example.com/example/path", http.NoBody)
			req.SetBasicAuth("test-user", "WrongAppPassword")

			req2, valid := authenticator.Authenticate(req)

			Expect(valid).To(Equal(false))
			Expect(req2).To(BeNil())
		})
	})

	DescribeTable("rejects incomplete successful gateway replies before role assignment",
		func(user *userv1beta1.User, token string) {
			gatewayUser, gatewayToken = user, token
			req := httptest.NewRequest(http.MethodGet, "http://example.com/example/path", http.NoBody)
			req.SetBasicAuth("test-user", "AppPassword")

			authenticated, ok := authenticator.Authenticate(req)

			Expect(ok).To(BeFalse())
			Expect(authenticated).To(BeNil())
			Expect(roleAssigner.Calls).To(BeEmpty())
		},
		Entry("missing user", (*userv1beta1.User)(nil), "reva-token"),
		Entry("missing user ID", &userv1beta1.User{}, "reva-token"),
		Entry("empty opaque ID", &userv1beta1.User{Id: &userv1beta1.UserId{}}, "reva-token"),
		Entry("missing token", &userv1beta1.User{Id: &userv1beta1.UserId{OpaqueId: "user-id"}}, ""),
	)
})

type appAuthGatewayClient struct {
	gateway.GatewayAPIClient
	AuthenticateFunc func(authType, clientID, clientSecret string) (string, *userv1beta1.User, rpcv1beta1.Code)
}

func (c appAuthGatewayClient) Authenticate(_ context.Context, in *gateway.AuthenticateRequest, _ ...grpc.CallOption) (*gateway.AuthenticateResponse, error) {
	token, user, code := c.AuthenticateFunc(in.GetType(), in.GetClientId(), in.GetClientSecret())
	return &gateway.AuthenticateResponse{Token: token, User: user, Status: &rpcv1beta1.Status{Code: code}}, nil
}
