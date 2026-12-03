package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	gatewayv1beta1 "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	rpcv1beta1 "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/reva/v3/pkg/auth/manager/publicshares"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/todo/pool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

var _ = Describe("Authenticating requests", Label("PublicShareAuthenticator"), func() {
	var authenticator Authenticator
	BeforeEach(func() {
		pool.RemoveSelector("GatewaySelector" + "eu.opencloud.api.gateway")
		authenticator = PublicShareAuthenticator{
			Logger: log.NewLogger(),
			RevaGatewaySelector: pool.GetSelector[gateway.GatewayAPIClient](
				"GatewaySelector",
				"eu.opencloud.api.gateway",
				func(cc grpc.ClientConnInterface) gateway.GatewayAPIClient {
					return mockGatewayClient{
						AuthenticateFunc: func(authType, clientID, clientSecret string) (string, rpcv1beta1.Code) {
							if authType != "publicshares" {
								return "", rpcv1beta1.Code_CODE_NOT_FOUND
							}

							if clientID == "sharetoken" && (clientSecret == "password|examples3cr3t" || clientSecret == "signature|examplesignature|exampleexpiration") {
								return "exampletoken", rpcv1beta1.Code_CODE_OK
							}

							if clientID == "sharetoken" && clientSecret == "password|" {
								return "otherexampletoken", rpcv1beta1.Code_CODE_OK
							}

							return "", rpcv1beta1.Code_CODE_NOT_FOUND
						},
					}
				},
			),
		}
	})
	When("the request contains correct data", func() {
		Context("using password authentication", func() {
			It("should successfully authenticate", func() {
				req := httptest.NewRequest(http.MethodGet, "http://example.com/dav/public-files/?public-token=sharetoken", http.NoBody)
				req.SetBasicAuth("public", "examples3cr3t")

				result := authenticator.Authenticate(req)

				Expect(result.State).To(Equal(AuthenticationSucceeded))
				Expect(result.Request).ToNot(BeNil())

				h := result.Request.Header
				Expect(h.Get(headerRevaAccessToken)).To(Equal("exampletoken"))
			})
		})
		Context("using signature authentication", func() {
			It("should successfully authenticate", func() {
				req := httptest.NewRequest(http.MethodGet, "http://example.com/dav/public-files/?public-token=sharetoken&signature=examplesignature&expiration=exampleexpiration", http.NoBody)

				result := authenticator.Authenticate(req)

				Expect(result.State).To(Equal(AuthenticationSucceeded))
				Expect(result.Request).ToNot(BeNil())

				h := result.Request.Header
				Expect(h.Get(headerRevaAccessToken)).To(Equal("exampletoken"))
			})
		})
	})
	When("the reguest is for the archiver", func() {
		Context("using a public-token", func() {
			It("should successfully authenticate", func() {
				req := httptest.NewRequest(http.MethodGet, "http://example.com/archiver?public-token=sharetoken", http.NoBody)
				result := authenticator.Authenticate(req)

				Expect(result.State).To(Equal(AuthenticationSucceeded))
				Expect(result.Request).ToNot(BeNil())

				h := result.Request.Header
				Expect(h.Get(headerRevaAccessToken)).To(Equal("otherexampletoken"))
			})
		})
		Context("not using a public-token", func() {
			It("should not be applicable", func() {
				req := httptest.NewRequest(http.MethodGet, "http://example.com/archiver", http.NoBody)
				result := authenticator.Authenticate(req)

				Expect(result.State).To(Equal(AuthenticationNotApplicable))
			})
		})
	})
})

var _ = Describe("Counting failed password attempts", Label("PublicShareAuthenticator"), func() {
	// skipped tells whether the gateway was asked not to count a wrong
	// password of the request as a failed attempt for the share.
	skipped := func(req *http.Request) bool {
		GinkgoHelper()
		var sent context.Context
		pool.RemoveSelector("GatewaySelector" + "eu.opencloud.api.gateway")
		authenticator := PublicShareAuthenticator{
			Logger: log.NewLogger(),
			RevaGatewaySelector: pool.GetSelector[gateway.GatewayAPIClient](
				"GatewaySelector",
				"eu.opencloud.api.gateway",
				func(cc grpc.ClientConnInterface) gateway.GatewayAPIClient {
					return mockGatewayClient{
						OnAuthenticate: func(ctx context.Context) { sent = ctx },
						AuthenticateFunc: func(authType, clientID, clientSecret string) (string, rpcv1beta1.Code) {
							return "", rpcv1beta1.Code_CODE_PERMISSION_DENIED
						},
					}
				},
			),
		}

		authenticator.Authenticate(req)

		Expect(sent).ToNot(BeNil(), "the gateway should have been asked to authenticate")
		// what the proxy sends is what the gateway receives
		md, _ := metadata.FromOutgoingContext(sent)
		received := metadata.NewIncomingContext(context.Background(), md)
		Expect(publicshares.CheckSkipAttempt(received, "othertoken")).To(BeFalse())
		return publicshares.CheckSkipAttempt(received, "sharetoken")
	}

	// The WebDAV service authenticates the requests for public files again, and
	// counts a wrong password there. For all other requests nobody else looks at
	// the password, so it has to be counted here.
	DescribeTable("with a password",
		func(method, url string, expected bool) {
			req := httptest.NewRequest(method, url, http.NoBody)
			req.SetBasicAuth("public", "wrong")

			Expect(skipped(req)).To(Equal(expected))
		},
		Entry("public files are authenticated again", http.MethodGet, "http://example.com/dav/public-files/sharetoken/file.txt?public-token=sharetoken", true),
		Entry("public files via remote.php are authenticated again", "PROPFIND", "http://example.com/remote.php/dav/public-files/sharetoken?public-token=sharetoken", true),
		Entry("the archiver relies on the proxy", http.MethodGet, "http://example.com/archiver?public-token=sharetoken", false),
		Entry("opening a file in an app relies on the proxy", http.MethodPost, "http://example.com/app/open?public-token=sharetoken", false),
		Entry("creating a file in an app relies on the proxy", http.MethodPost, "http://example.com/app/new?public-token=sharetoken", false),
		Entry("other public paths rely on the proxy", http.MethodGet, "http://example.com/ocm/shares?public-token=sharetoken", false),
	)

	It("takes the share token from the header as well", func() {
		req := httptest.NewRequest(http.MethodGet, "http://example.com/dav/public-files/sharetoken/file.txt", http.NoBody)
		req.Header.Set(headerShareToken, "sharetoken")
		req.SetBasicAuth("public", "wrong")

		Expect(skipped(req)).To(BeTrue())
	})

	// a signature is no password guess
	DescribeTable("with a signature",
		func(url string) {
			req := httptest.NewRequest(http.MethodGet, url, http.NoBody)

			Expect(skipped(req)).To(BeTrue())
		},
		Entry("for public files", "http://example.com/dav/public-files/sharetoken/file.txt?public-token=sharetoken&signature=sig&expiration=exp"),
		Entry("for the archiver", "http://example.com/archiver?public-token=sharetoken&signature=sig&expiration=exp"),
	)
})

type mockGatewayClient struct {
	gatewayv1beta1.GatewayAPIClient
	AuthenticateFunc func(authType, clientID, clientSecret string) (string, rpcv1beta1.Code)
	// OnAuthenticate, if set, gets the context of the call.
	OnAuthenticate func(ctx context.Context)
}

func (c mockGatewayClient) Authenticate(ctx context.Context, in *gatewayv1beta1.AuthenticateRequest, opts ...grpc.CallOption) (*gatewayv1beta1.AuthenticateResponse, error) {
	if c.OnAuthenticate != nil {
		c.OnAuthenticate(ctx)
	}
	token, code := c.AuthenticateFunc(in.GetType(), in.GetClientId(), in.GetClientSecret())
	return &gatewayv1beta1.AuthenticateResponse{
		Status: &rpcv1beta1.Status{Code: code},
		Token:  token,
	}, nil
}
