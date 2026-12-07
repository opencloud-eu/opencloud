package proxy

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	userv1beta1 "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/router"
	revactx "github.com/opencloud-eu/reva/v2/pkg/ctx"
	"gotest.tools/v3/assert"
	"gotest.tools/v3/assert/cmp"
)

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
	route := router.Middleware(nil, selector, policies, log.NopLogger())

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
