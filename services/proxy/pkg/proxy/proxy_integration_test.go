package proxy

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/pkg/registry"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/middleware"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/router"
	"go-micro.dev/v4/selector"
)

func TestProxyIntegration(t *testing.T) {
	var tests = []testCase{
		// Simple prefix route
		test("simple_prefix", withPolicy("opencloud", withRoutes{{
			Type:     config.PrefixRoute,
			Endpoint: "/api",
			Backend:  "http://api.example.com"},
		})).withRequest("GET", "https://example.com/api", nil).
			expectProxyTo("http://api.example.com/api"),

		// Complex prefix route, different method
		test("complex_prefix_post", withPolicy("opencloud", withRoutes{{
			Type:     config.PrefixRoute,
			Endpoint: "/api",
			Backend:  "http://api.example.com/service1/"},
		})).withRequest("POST", "https://example.com/api", nil).
			expectProxyTo("http://api.example.com/service1/api"),

		// Query route
		test("query_route", withPolicy("opencloud", withRoutes{{
			Type:     config.QueryRoute,
			Endpoint: "/api?format=json",
			Backend:  "http://backend/"},
		})).withRequest("GET", "https://example.com/api?format=json", nil).
			expectProxyTo("http://backend/api?format=json"),

		// Regex route
		test("regex_route", withPolicy("opencloud", withRoutes{{
			Type:     config.RegexRoute,
			Endpoint: `\/user\/(\d+)`,
			Backend:  "http://backend/"},
		})).withRequest("POST", "https://example.com/user/1234", nil).
			expectProxyTo("http://backend/user/1234"),

		// Multiple prefix routes 1
		test("multiple_prefix", withPolicy("opencloud", withRoutes{
			{
				Type:     config.PrefixRoute,
				Endpoint: "/api",
				Backend:  "http://api.example.com",
			},
			{
				Type:     config.PrefixRoute,
				Endpoint: "/payment",
				Backend:  "http://payment.example.com",
			},
		})).withRequest("GET", "https://example.com/payment", nil).
			expectProxyTo("http://payment.example.com/payment"),

		// Multiple prefix routes 2
		test("multiple_prefix", withPolicy("opencloud", withRoutes{
			{
				Type:     config.PrefixRoute,
				Endpoint: "/api",
				Backend:  "http://api.example.com",
			},
			{
				Type:     config.PrefixRoute,
				Endpoint: "/payment",
				Backend:  "http://payment.example.com",
			},
		})).withRequest("GET", "https://example.com/api", nil).
			expectProxyTo("http://api.example.com/api"),

		// Mixed route types
		test("mixed_types", withPolicy("opencloud", withRoutes{
			{
				Type:     config.PrefixRoute,
				Endpoint: "/api",
				Backend:  "http://api.example.com",
			},
			{
				Type:        config.RegexRoute,
				Endpoint:    `\/user\/(\d+)`,
				Backend:     "http://users.example.com",
				ApacheVHost: false,
			},
		})).withRequest("GET", "https://example.com/api", nil).
			expectProxyTo("http://api.example.com/api"),

		// Mixed route types
		test("mixed_types", withPolicy("opencloud", withRoutes{
			{
				Type:     config.PrefixRoute,
				Endpoint: "/api",
				Backend:  "http://api.example.com",
			},
			{
				Type:        config.RegexRoute,
				Endpoint:    `\/user\/(\d+)`,
				Backend:     "http://users.example.com",
				ApacheVHost: false,
			},
		})).withRequest("GET", "https://example.com/user/1234", nil).
			expectProxyTo("http://users.example.com/user/1234"),
	}

	reg := registry.GetRegistry()
	sel := selector.NewSelector(selector.Registry(reg))

	for k := range tests {
		t.Run(tests[k].id, func(t *testing.T) {
			t.Parallel()
			tc := tests[k]

			rt, err := router.Middleware(sel, nil, tc.conf, func(_ *http.Request) {}, log.NewLogger())
			if err != nil {
				t.Fatal(err)
			}
			rp := newTestProxy(testConfig(tc.conf), func(req *http.Request) *http.Response {
				if got, want := req.URL.String(), tc.expect.String(); got != want {
					t.Errorf("Proxied url should be %v got %v", want, got)
				}

				if got, want := req.Method, tc.input.Method; got != want {
					t.Errorf("Proxied request method should be %v got %v", want, got)
				}

				if got, want := req.Proto, tc.input.Proto; got != want {
					t.Errorf("Proxied request proto should be %v got %v", want, got)
				}

				return &http.Response{
					StatusCode: 200,
					Body:       io.NopCloser(bytes.NewBufferString(`OK`)),
					Header:     make(http.Header),
				}
			})

			rr := httptest.NewRecorder()
			rt(rp).ServeHTTP(rr, tc.input)
			rsp := rr.Result()

			if rsp.StatusCode != 200 {
				t.Errorf("Expected status 200 from proxy-response got %v", rsp.StatusCode)
			}

			resultBody, err := io.ReadAll(rsp.Body)
			if err != nil {
				t.Fatal("Error reading result body")
			}
			if err = rsp.Body.Close(); err != nil {
				t.Fatal("Error closing result body")
			}

			bodyString := string(resultBody)
			if bodyString != `OK` {
				t.Errorf("Result body of proxied response should be OK, got %v", bodyString)
			}

		})
	}
}

func newTestProxy(cfg *config.Config, fn RoundTripFunc) *MultiHostReverseProxy {
	rp, _ := NewMultiHostReverseProxy(Config(cfg))
	rp.Transport = fn
	return rp
}

type RoundTripFunc func(req *http.Request) *http.Response

// RoundTrip .
func (f RoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req), nil
}

type withRoutes []config.Route

type testCase struct {
	id     string
	input  *http.Request
	expect *url.URL
	conf   []config.Policy
}

func test(id string, policies ...config.Policy) *testCase {
	tc := &testCase{
		id: id,
	}
	for k := range policies {
		tc.conf = append(tc.conf, policies[k])
	}

	return tc
}

func withPolicy(name string, r withRoutes) config.Policy {
	return config.Policy{Name: name, Routes: r}
}

func (tc *testCase) withRequest(method string, target string, body io.Reader) *testCase {
	tc.input = httptest.NewRequest(method, target, body)
	return tc
}

func (tc *testCase) expectProxyTo(strURL string) testCase {
	pu, err := url.Parse(strURL)
	if err != nil {
		panic(fmt.Sprintf("Error parsing %v", strURL))
	}

	tc.expect = pu
	return *tc
}

func testConfig(policy []config.Policy) *config.Config {
	return &config.Config{
		Debug:          config.Debug{},
		HTTP:           config.HTTP{},
		Policies:       policy,
		OIDC:           config.OIDC{},
		PolicySelector: nil,
	}
}

func TestProxyLeavesSecurityHeadersToTheSecurityMiddleware(t *testing.T) {
	conf := []config.Policy{withPolicy("opencloud", withRoutes{{
		Type:     config.PrefixRoute,
		Endpoint: "/idp",
		Backend:  "http://idp.example.com"},
	})}
	sel := selector.NewSelector(selector.Registry(registry.GetRegistry()))
	rt, err := router.Middleware(sel, nil, conf, func(_ *http.Request) {}, log.NewLogger())
	if err != nil {
		t.Fatal(err)
	}
	rp := newTestProxy(testConfig(conf), func(_ *http.Request) *http.Response {
		// the built-in IDP sets the first four itself, with values of its own;
		// the others complete the list of headers the Security middleware sets
		header := make(http.Header)
		header.Set("X-XSS-Protection", "1; mode=block")
		header.Set("X-Frame-Options", "DENY")
		header.Set("Referrer-Policy", "origin")
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("X-Permitted-Cross-Domain-Policies", "all")
		header.Set("X-Robots-Tag", "all")
		header.Set("Content-Security-Policy", "frame-ancestors 'none'")
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewBufferString(`OK`)),
			Header:     header,
		}
	})
	cspConfig := &config.CSP{Directives: map[string][]string{"default-src": {"'none'"}}}
	handler := middleware.Security(cspConfig, middleware.SecurityOptions{})(rt(rp))

	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "https://example.com/idp/page", nil))
	res := rr.Result()

	// Values, not Get: a second value from the backend must not be added
	for name, want := range map[string]string{
		"X-XSS-Protection":                  "0",
		"X-Frame-Options":                   "SAMEORIGIN",
		"Referrer-Policy":                   "strict-origin-when-cross-origin",
		"X-Content-Type-Options":            "nosniff",
		"X-Permitted-Cross-Domain-Policies": "none",
		"X-Robots-Tag":                      "none",
	} {
		if got := res.Header.Values(name); len(got) != 1 || got[0] != want {
			t.Errorf("%s should be exactly [%s], got %v", name, want, got)
		}
	}
	// a browser enforces both policies, so the backend's is kept
	if got := res.Header.Values("Content-Security-Policy"); len(got) != 2 {
		t.Errorf("expected the CSP of the proxy and of the backend, got %v", got)
	}
}

func TestSecurityHeadersAreTheOnesOfTheSecurityMiddleware(t *testing.T) {
	cspConfig := &config.CSP{Directives: map[string][]string{"default-src": {"'none'"}}}
	handler := middleware.Security(cspConfig, middleware.SecurityOptions{})(
		http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {}))

	// plain HTTP, so without Strict-Transport-Security
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "http://example.com/", nil))

	var set []string
	for name := range rr.Result().Header {
		if name != "Content-Security-Policy" {
			set = append(set, name)
		}
	}
	var listed []string
	for _, name := range securityHeaders {
		listed = append(listed, http.CanonicalHeaderKey(name))
	}
	slices.Sort(set)
	slices.Sort(listed)
	if !slices.Equal(set, listed) {
		t.Errorf("securityHeaders should list the headers the Security middleware sets, %v, but lists %v", set, listed)
	}
}
