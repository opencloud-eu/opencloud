package middleware

import (
	"context"
	"encoding/xml"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	gatewayv1beta1 "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	rpcv1beta1 "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/router"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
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

func TestPublicShareDAVAuthenticationFailure(t *testing.T) {
	const challenge = `Basic realm="example.com", charset="UTF-8"`
	reply := func(code rpcv1beta1.Code) *gateway.AuthenticateResponse {
		return &gateway.AuthenticateResponse{Status: &rpcv1beta1.Status{Code: code}}
	}
	for _, path := range []string{"/dav/public-files/share/file", "/remote.php/dav/public-files/share/file"} {
		for _, tc := range []struct {
			name, query, challenge, errorCode, message string
			basic, xhr                                 bool
			response                                   *gateway.AuthenticateResponse
			err                                        error
			status                                     int
		}{
			{name: "missing password", response: reply(rpcv1beta1.Code_CODE_UNAUTHENTICATED), status: 401,
				challenge: challenge, errorCode: "ERR_MISSING_BASIC_AUTH", message: "No 'Authorization: Basic' header found"},
			{name: "wrong password", basic: true, response: reply(rpcv1beta1.Code_CODE_PERMISSION_DENIED), status: 401,
				challenge: challenge, errorCode: "ERR_INVALID_CREDENTIALS", message: "Username or password was incorrect"},
			{name: "XHR", xhr: true, basic: true, response: reply(rpcv1beta1.Code_CODE_UNAUTHENTICATED), status: 401,
				errorCode: "ERR_INVALID_CREDENTIALS", message: "Username or password was incorrect"},
			{name: "signature", query: "&signature=sig&expiration=expiry", response: reply(rpcv1beta1.Code_CODE_UNAUTHENTICATED), status: 401,
				errorCode: "ERR_MISSING_BASIC_AUTH", message: "No 'Authorization: Basic' header found"},
			// Rejected before Reva is called; the nil reply would otherwise yield 500.
			{name: "signature without expiration", query: "&signature=sig", status: 401,
				errorCode: "ERR_MISSING_BASIC_AUTH", message: "No 'Authorization: Basic' header found"},
			{name: "unknown share", response: reply(rpcv1beta1.Code_CODE_NOT_FOUND), status: 404},
			// too many wrong passwords: no challenge, a new password would not help
			{name: "blocked share", basic: true, response: reply(rpcv1beta1.Code_CODE_RESOURCE_EXHAUSTED), status: 429},
			{name: "unavailable", response: reply(rpcv1beta1.Code_CODE_UNAVAILABLE), status: 500},
			{name: "internal", response: reply(rpcv1beta1.Code_CODE_INTERNAL), status: 500},
			{name: "transport", err: errors.New("gateway call failed"), status: 500},
			{name: "missing response", status: 500},
			{name: "missing status", response: &gateway.AuthenticateResponse{}, status: 500},
			{name: "missing token", response: reply(rpcv1beta1.Code_CODE_OK), status: 500},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				authenticator := newPublicShareTestAuthenticator(t, publicShareGatewayReply{response: tc.response, err: tc.err})
				req := httptest.NewRequest(http.MethodGet, "http://example.com"+path+"?public-token=share"+tc.query, nil)
				req = req.WithContext(router.SetRoutingInfo(req.Context(), router.RoutingInfo{}))
				if tc.basic {
					req.SetBasicAuth("public", "test-password")
				}
				if tc.xhr {
					req.Header.Set("X-Requested-With", "XMLHttpRequest")
				}

				rec := httptest.NewRecorder()
				Authentication([]Authenticator{authenticator})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
					t.Fatal("rejected DAV request reached the downstream handler")
				})).ServeHTTP(rec, req)

				require.Equal(t, tc.status, rec.Code)
				require.Equal(t, tc.challenge, rec.Header().Get(WwwAuthenticate))
				require.Empty(t, req.Header.Values(headerRevaAccessToken))
				if tc.errorCode == "" {
					require.Empty(t, rec.Body.String())
					return
				}
				require.Equal(t, "application/xml; charset=utf-8", rec.Header().Get("Content-Type"))
				require.Contains(t, rec.Body.String(), `<s:exception>Sabre\DAV\Exception\NotAuthenticated</s:exception>`)
				require.Contains(t, rec.Body.String(), "<s:errorcode>"+tc.errorCode+"</s:errorcode>")
				var body struct {
					Message string `xml:"message"`
				}
				require.NoError(t, xml.Unmarshal(rec.Body.Bytes(), &body))
				require.Equal(t, tc.message, body.Message)
			})
		}
	}
}

func TestPublicShareDAVPathTokenPassThrough(t *testing.T) {
	// An unset selector also verifies that pass-through does not call Reva at the proxy.
	authenticator := PublicShareAuthenticator{Logger: log.NewLogger()}
	req := httptest.NewRequest(http.MethodGet, "/dav/public-files/share/file", nil)
	req = req.WithContext(router.SetRoutingInfo(req.Context(), router.RoutingInfo{}))
	rec := httptest.NewRecorder()
	Authentication([]Authenticator{authenticator})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/dav/public-files/share/file", r.URL.Path)
		require.Empty(t, r.Header.Values(headerRevaAccessToken))
		w.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(rec, req)
	require.Equal(t, http.StatusNoContent, rec.Code)
}

func TestPublicShareNonDAVAuthenticationFailure(t *testing.T) {
	reply := func(code rpcv1beta1.Code) *gateway.AuthenticateResponse {
		// A token on a non-OK reply must not be forwarded either.
		return &gateway.AuthenticateResponse{Status: &rpcv1beta1.Status{Code: code}, Token: "unexpected-token"}
	}
	// Register Basic and Bearer challenges to verify none is sent.
	t.Cleanup(func(prev []string) func() {
		return func() { SupportedAuthStrategies = prev }
	}(SupportedAuthStrategies))
	SupportedAuthStrategies = []string{"bearer", "basic"}

	for _, path := range []string{"/archiver", "/app/open", "/app/new"} {
		for _, tc := range []struct {
			name     string
			query    string
			response *gateway.AuthenticateResponse
			err      error
			status   int
		}{
			{name: "wrong password", response: reply(rpcv1beta1.Code_CODE_PERMISSION_DENIED), status: http.StatusUnauthorized},
			{name: "expired signature", query: "&signature=sig&expiration=expiry", response: reply(rpcv1beta1.Code_CODE_UNAUTHENTICATED), status: http.StatusUnauthorized},
			{name: "signature without expiration", query: "&signature=sig", status: http.StatusUnauthorized},
			{name: "unknown share", response: reply(rpcv1beta1.Code_CODE_NOT_FOUND), status: http.StatusNotFound},
			{name: "blocked share", response: reply(rpcv1beta1.Code_CODE_RESOURCE_EXHAUSTED), status: http.StatusTooManyRequests},
			{name: "unavailable", response: reply(rpcv1beta1.Code_CODE_UNAVAILABLE), status: http.StatusInternalServerError},
			{name: "transport", err: errors.New("gateway call failed"), status: http.StatusInternalServerError},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				authenticator := newPublicShareTestAuthenticator(t, publicShareGatewayReply{response: tc.response, err: tc.err})
				req := httptest.NewRequest(http.MethodGet, "http://example.com"+path+"?public-token=share"+tc.query, nil)
				req = req.WithContext(router.SetRoutingInfo(req.Context(), router.RoutingInfo{}))

				result := authenticator.Authenticate(req)
				require.NotEqual(t, AuthenticationSucceeded, result.State)
				require.True(t, result.Terminal)
				require.Nil(t, result.Request)

				rec := httptest.NewRecorder()
				Authentication([]Authenticator{authenticator})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
					t.Fatal("rejected public-share request reached the downstream handler")
				})).ServeHTTP(rec, req)

				require.Equal(t, tc.status, rec.Code)
				require.Empty(t, rec.Header().Values(WwwAuthenticate))
				require.Empty(t, rec.Body.String())
				require.Empty(t, req.Header.Values(headerRevaAccessToken))
			})
		}
	}
}

func newPublicShareTestAuthenticator(t *testing.T, client gateway.GatewayAPIClient) PublicShareAuthenticator {
	t.Helper()
	const service = "eu.opencloud.api.gateway"
	selectorName := t.Name()
	t.Cleanup(func() { pool.RemoveSelector(selectorName + service) })
	return PublicShareAuthenticator{
		Logger: log.NewLogger(),
		RevaGatewaySelector: pool.GetSelector(selectorName, service, func(grpc.ClientConnInterface) gateway.GatewayAPIClient {
			return client
		}),
	}
}

type publicShareGatewayReply struct {
	gateway.GatewayAPIClient
	response *gateway.AuthenticateResponse
	err      error
}

func (c publicShareGatewayReply) Authenticate(context.Context, *gateway.AuthenticateRequest, ...grpc.CallOption) (*gateway.AuthenticateResponse, error) {
	return c.response, c.err
}

type mockGatewayClient struct {
	gatewayv1beta1.GatewayAPIClient
	AuthenticateFunc func(authType, clientID, clientSecret string) (string, rpcv1beta1.Code)
}

func (c mockGatewayClient) Authenticate(ctx context.Context, in *gatewayv1beta1.AuthenticateRequest, opts ...grpc.CallOption) (*gatewayv1beta1.AuthenticateResponse, error) {
	token, code := c.AuthenticateFunc(in.GetType(), in.GetClientId(), in.GetClientSecret())
	return &gatewayv1beta1.AuthenticateResponse{
		Status: &rpcv1beta1.Status{Code: code},
		Token:  token,
	}, nil
}
