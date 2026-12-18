package proxy

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"strings"
	"testing"

	userv1beta1 "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	"github.com/opencloud-eu/opencloud/pkg/log"
	pkgmiddleware "github.com/opencloud-eu/opencloud/pkg/middleware"
	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/middleware"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/router"
	"gotest.tools/v3/assert"
	"gotest.tools/v3/assert/cmp"
)

func rewrite(t *testing.T, in *http.Request, header ...string) *http.Request {
	t.Helper()
	cfg := testConfig(nil)
	if len(header) > 0 {
		cfg.ClientIP.Header = header[0]
	}
	rp := newTestProxy(cfg, func(req *http.Request) *http.Response {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewBufferString("OK")), Header: make(http.Header)}
	})

	// Take the datagateway skip path so Rewrite does not need routing info.
	in = in.WithContext(context.WithValue(in.Context(), middleware.DatagatewaySkipRoutingKey, true))
	pr := &httputil.ProxyRequest{
		In:  in,
		Out: in.Clone(context.Background()),
	}
	rp.Rewrite(pr)
	return pr.Out
}

// TestRewriteForwardsClientIP verifies that the services get the client
// address in X-Forwarded-For, not the reverse proxy in front of us.
func TestRewriteForwardsClientIP(t *testing.T) {
	trusted, err := pkgmiddleware.ParseTrustedProxies([]string{"10.0.0.0/8"})
	assert.NilError(t, err)

	in := httptest.NewRequest(http.MethodGet, "/", nil)
	in.RemoteAddr = "10.0.0.5:443"
	in.Header.Set("X-Forwarded-For", "198.51.100.1, 203.0.113.7")

	var withCtx *http.Request
	pkgmiddleware.ClientIP(trusted, pkgmiddleware.DefaultClientIPHeader)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		withCtx = r
	})).ServeHTTP(httptest.NewRecorder(), in)

	out := rewrite(t, withCtx)

	assert.Equal(t, out.Header.Get("X-Forwarded-For"), "203.0.113.7")
}

// TestRewriteForwardsPeerWithoutClientIP verifies the peer is forwarded when
// the client IP middleware did not run, and a header sent by the client is
// replaced.
func TestRewriteForwardsPeerWithoutClientIP(t *testing.T) {
	in := httptest.NewRequest(http.MethodGet, "/", nil)
	in.RemoteAddr = "192.0.2.1:1234"
	in.Header.Set("X-Forwarded-For", "203.0.113.9")

	out := rewrite(t, in)

	assert.Equal(t, out.Header.Get("X-Forwarded-For"), "192.0.2.1")
}

// TestRewriteReplacesTheClientIPHeader verifies that a custom client IP header
// sent by an untrusted client does not reach the services, they may read it
// too.
func TestRewriteReplacesTheClientIPHeader(t *testing.T) {
	in := httptest.NewRequest(http.MethodGet, "/", nil)
	in.RemoteAddr = "192.0.2.1:1234"
	in.Header.Set("CF-Connecting-IP", "203.0.113.9")

	out := rewrite(t, in, "CF-Connecting-IP")

	assert.Equal(t, out.Header.Get("CF-Connecting-IP"), "192.0.2.1")
	assert.Equal(t, out.Header.Get("X-Forwarded-For"), "192.0.2.1")
}

func TestRewriteRemoteUserHeaderIsRouteLocal(t *testing.T) {
	const header = "X-Remote-User"
	policies := []config.Policy{{
		Name: "default",
		Routes: []config.Route{
			{Endpoint: "/opted-in/", Backend: "http://backend.example.test", RemoteUserHeader: "x-remote-user"},
			{Endpoint: "/other/", Backend: "http://backend.example.test"},
		},
	}}
	selector := &config.PolicySelector{Static: &config.StaticSelectorConf{Policy: "default"}}
	route, err := router.Middleware(nil, selector, policies, func(*http.Request) {
		t.Error("routing failed")
	}, log.NopLogger())
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name      string
		path      string
		user      *userv1beta1.User
		want      []string
		wantAlias []string
	}{
		{name: "no resolved user", path: "/opted-in/"},
		{name: "no opaque ID", path: "/opted-in/", user: &userv1beta1.User{}},
		{
			name: "resolved user", path: "/opted-in/",
			user: &userv1beta1.User{Id: &userv1beta1.UserId{OpaqueId: "resolved-user"}},
			want: []string{"resolved-user"},
		},
		{
			name: "other route preserves both spellings", path: "/other/",
			want: []string{"original", "duplicate"}, wantAlias: []string{"alias"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var forwarded http.Header
			rp := newTestProxy(testConfig(policies), func(req *http.Request) *http.Response {
				forwarded = req.Header.Clone()
				return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody, Header: make(http.Header)}
			})

			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Add(header, "original")
			req.Header.Add(header, "duplicate")
			req.Header.Set("X_Remote_User", "alias")
			req.Header.Set("X_Unrelated", "unchanged")
			if tc.path == "/opted-in/" {
				// Also cover a non-canonical map key added by middleware.
				req.Header["x-remote-user"] = []string{"non-canonical"}
			}
			if tc.user != nil {
				req = req.WithContext(revactx.ContextSetUser(req.Context(), tc.user))
			}
			rr := httptest.NewRecorder()
			route(rp).ServeHTTP(rr, req)

			assert.Equal(t, rr.Code, http.StatusNoContent)
			var values []string
			for k, v := range forwarded {
				if strings.EqualFold(k, header) {
					values = append(values, v...)
				}
			}
			assert.Assert(t, cmp.DeepEqual(values, tc.want))
			assert.Assert(t, cmp.DeepEqual(forwarded.Values("X_Remote_User"), tc.wantAlias))
			assert.Equal(t, forwarded.Get("X_Unrelated"), "unchanged")
		})
	}
}
