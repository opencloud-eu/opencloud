package middleware

import (
	"net/http"
	"net/http/httptest"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userv1beta1 "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpcv1beta1 "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/pkg/log"
	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	userRoleMocks "github.com/opencloud-eu/opencloud/services/proxy/pkg/userroles/mocks"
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
					return mockGatewayClientWithUser{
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

			result := authenticator.Authenticate(req)

			Expect(result.State).To(Equal(AuthenticationSucceeded))
			Expect(result.Request).ToNot(BeNil())
			user, ok := revactx.ContextGetUser(result.Request.Context())
			Expect(ok).To(BeTrue())
			Expect(user).To(Equal(gatewayUser))
			token, ok := revactx.ContextGetToken(result.Request.Context())
			Expect(ok).To(BeTrue())
			Expect(token).To(Equal("reva-token"))
		})
	})

	When("the request contains incorrect data", func() {
		It("should not successfully authenticate", func() {
			req := httptest.NewRequest(http.MethodGet, "http://example.com/example/path", http.NoBody)
			req.SetBasicAuth("test-user", "WrongAppPassword")

			result := authenticator.Authenticate(req)

			Expect(result.State).To(Equal(AuthenticationFailed))
		})
	})

	DescribeTable("rejects incomplete successful gateway replies before role assignment",
		func(user *userv1beta1.User, token string) {
			gatewayUser, gatewayToken = user, token
			req := httptest.NewRequest(http.MethodGet, "http://example.com/example/path", http.NoBody)
			req.SetBasicAuth("test-user", "AppPassword")

			result := authenticator.Authenticate(req)

			Expect(result.State).To(Equal(AuthenticationError))
			Expect(result.Err).To(HaveOccurred())
			Expect(result.Request).To(BeNil())
			Expect(result.Terminal).To(BeFalse())
			Expect(roleAssigner.Calls).To(BeEmpty())
		},
		Entry("missing user", (*userv1beta1.User)(nil), "reva-token"),
		Entry("missing user ID", &userv1beta1.User{}, "reva-token"),
		Entry("empty opaque ID", &userv1beta1.User{Id: &userv1beta1.UserId{}}, "reva-token"),
		Entry("missing token", &userv1beta1.User{Id: &userv1beta1.UserId{OpaqueId: "user-id"}}, ""),
	)
})
