package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/opencloud-eu/opencloud/reva/pkg/signedurl"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/router"
)

func TestRejectNonCanonicalPath(t *testing.T) {
	tests := []struct {
		name   string
		target string
		status int
	}{
		{"root", "/", http.StatusNoContent},
		{"path", "/dav/files", http.StatusNoContent},
		{"trailing slash", "/dav/files/", http.StatusNoContent},
		{"dot in filename", "/dav/file.name", http.StatusNoContent},
		{"escaped dot in filename", "/dav/file%2ename", http.StatusNoContent},
		{"escaped space", "/dav/file%20name", http.StatusNoContent},
		{"escaped slash", "/dav%2ffiles", http.StatusNoContent},
		{"double encoded traversal", "/dav/%252e%252e%252fprotected", http.StatusNoContent},
		{"dot segment", "/dav/./files", http.StatusBadRequest},
		{"trailing dot segment", "/dav/files/.", http.StatusBadRequest},
		{"parent segment", "/dav/public-files/../../protected", http.StatusBadRequest},
		{"traversal into public", "/protected/../dav/public-files/", http.StatusBadRequest},
		{"escaped parent segment", "/api/items/%2e%2e", http.StatusBadRequest},
		{"uppercase escaped parent segment", "/api/items/%2E%2E/x", http.StatusBadRequest},
		{"mixed escaped parent segment", "/api/items/.%2e/x", http.StatusBadRequest},
		{"escaped dot segment", "/api/%2e/items", http.StatusBadRequest},
		{"escaped trailing parent segment", "/api/items/%2e%2e/", http.StatusBadRequest},
		{"escaped separators around dots inside an ID", "/api/items/group%2f..%2ftest", http.StatusNoContent},
		{"escaped separators around escaped dots inside an ID", "/api/items/var%2F%2E%2E%2Fetc", http.StatusNoContent},
		{"escaped separator before parent segment", "/archiver/..%2fcaldav/alice/", http.StatusNoContent},
		{"escaped parent segment after repeated slash", "//status.php//%2e%2e/remote.php", http.StatusBadRequest},
		{"dots inside an escaped segment", "/api/items/group%2f...%2ftest", http.StatusNoContent},
		{"escaped dots inside a name", "/api/items/%2e%2ehidden", http.StatusNoContent},
		{"repeated slash does not allow dot segment", "/dav//./files", http.StatusBadRequest},
		{"repeated slash does not allow parent segment", "/dav//files/..", http.StatusBadRequest},
		{"escaped repeated slash", "/dav/%2ffiles", http.StatusNoContent},
		{"escaped separators inside an ID", "/api/items/a%2F%2fb", http.StatusNoContent},
		{"empty path", "", http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://example.test"+tt.target+"?value=unchanged", nil)
			beforeURL, beforeURI := req.URL.String(), req.RequestURI
			called := false
			handler := RejectNonCanonicalPath(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				if r.URL.String() != beforeURL || r.RequestURI != beforeURI {
					t.Errorf("request URL changed: URL=%q RequestURI=%q", r.URL.String(), r.RequestURI)
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)
			if rr.Code != tt.status {
				t.Errorf("status = %d, want %d", rr.Code, tt.status)
			}
			if called != (tt.status == http.StatusNoContent) {
				t.Errorf("next handler called = %t", called)
			}
		})
	}
}

func TestNormalizeRepeatedSlashes(t *testing.T) {
	for _, tt := range []struct {
		target      string
		wantEscaped string
		wantPath    string
	}{
		{"//", "/", "/"},
		{"/graph//v1.0/me", "/graph/v1.0/me", "/graph/v1.0/me"},
		{"//webdav//file.txt", "/webdav/file.txt", "/webdav/file.txt"},
		{"/dav///files/alice//", "/dav/files/alice/", "/dav/files/alice/"},
		{"////webdav/////file.txt", "/webdav/file.txt", "/webdav/file.txt"},
		{"//remote.php//dav//spaces/a%2Fb", "/remote.php/dav/spaces/a%2Fb", "/remote.php/dav/spaces/a/b"},
		{"/remote.php/webdav//file%20name", "/remote.php/webdav/file%20name", "/remote.php/webdav/file name"},
	} {
		t.Run(tt.target, func(t *testing.T) {
			const query = "?destination=%2Fa//b"
			req := httptest.NewRequest(http.MethodDelete, "http://example.test"+tt.target+query, nil)
			handler := RejectNonCanonicalPath(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodDelete || r.URL.Path != tt.wantPath || r.URL.EscapedPath() != tt.wantEscaped || r.RequestURI != tt.wantEscaped+query || "?"+r.URL.RawQuery != query {
					t.Errorf("unexpected normalized request: method=%q path=%q escaped=%q URI=%q query=%q", r.Method, r.URL.Path, r.URL.EscapedPath(), r.RequestURI, r.URL.RawQuery)
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)
			if rr.Code != http.StatusNoContent {
				t.Errorf("status = %d, want %d", rr.Code, http.StatusNoContent)
			}
		})
	}
}

func TestRejectNonCanonicalPathAroundDataGateway(t *testing.T) {
	const secret = "test-transfer-secret"
	tests := []struct {
		name        string
		target      string
		requestPath string
		headerToken bool
		status      int
		wantPath    string
		wantEscaped string
	}{
		{"canonical target in path token", "http://storage.test/dav/files/", "", false, http.StatusNoContent, "/dav/files/", "/dav/files/"},
		{"canonical target in header token", "http://storage.test/dav/files", "/data/download", true, http.StatusNoContent, "/dav/files", "/dav/files"},
		{"normalized incoming path", "http://storage.test/dav/files", "//data//download", true, http.StatusNoContent, "/dav/files", "/dav/files"},
		{"target traversal", "http://storage.test/dav/public-files/../../protected", "", false, http.StatusBadRequest, "", ""},
		{"encoded target traversal", "http://storage.test/dav/..%2fprotected", "", false, http.StatusBadRequest, "", ""},
		{"target repeated slash", "http://storage.test/dav//files", "", false, http.StatusBadRequest, "", ""},
		{"target escaped repeated slash", "http://storage.test/dav/a%2F%2Fb", "", false, http.StatusBadRequest, "", ""},
		{"empty target path", "http://storage.test", "", false, http.StatusBadRequest, "", ""},
		{"noncanonical incoming path", "http://storage.test/dav/files", "/data/../download", true, http.StatusBadRequest, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			token := signURL(tt.target, secret)
			requestPath := tt.requestPath
			if requestPath == "" {
				requestPath = "/data/" + token
			}
			req := httptest.NewRequest(http.MethodGet, "http://example.test"+requestPath, nil)
			if tt.headerToken {
				req.Header.Set(TokenTransportHeader, token)
			}
			called := false
			var gotPath, gotEscaped string
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				gotPath, gotEscaped = r.URL.Path, r.URL.EscapedPath()
				w.WriteHeader(http.StatusNoContent)
			})
			gateway := NewDataGatewayMiddleware("/data", secret, time.Second)
			handler := RejectNonCanonicalPath(gateway.Handler(next))
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)
			if rr.Code != tt.status || called != (tt.status == http.StatusNoContent) {
				t.Errorf("status = %d, next called = %t; want %d", rr.Code, called, tt.status)
			}
			if gotPath != tt.wantPath || gotEscaped != tt.wantEscaped {
				t.Errorf("path = %q, escaped = %q; want %q, %q", gotPath, gotEscaped, tt.wantPath, tt.wantEscaped)
			}
		})
	}
}

func TestRejectNonCanonicalPathPreservesSignedURL(t *testing.T) {
	signer, err := signedurl.NewJWTSignedURL(signedurl.WithSecret("test-signing-secret"))
	if err != nil {
		t.Fatal(err)
	}
	u, err := signer.Sign("https://example.test/dav/file%20name?key=value", "user", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	called := false
	handler := RejectNonCanonicalPath(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		subject, err := signer.Verify(r.URL.String())
		if err != nil || subject != "user" {
			t.Errorf("signature verification: subject = %q, error = %v", subject, err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, u, nil))
	if rr.Code != http.StatusNoContent || !called {
		t.Errorf("status = %d, next called = %t", rr.Code, called)
	}
}

type succeedingAuthenticator struct{ called *bool }

func (a succeedingAuthenticator) Authenticate(r *http.Request) AuthenticationResult {
	*a.called = true
	return Succeeded(r)
}

// Escaped separators that form dot segments or repeated slashes once decoded
// are only rejected where the request would reach a backend without a user.
func TestAuthenticationRejectsAmbiguousPathsWithoutUser(t *testing.T) {
	for _, tt := range []struct {
		name          string
		method        string
		target        string
		status        int
		authenticated bool
	}{
		{"public path traversing out", http.MethodGet, "/dav/public-files/x%2f..%2f..%2f..%2fremote.php/dav/files/alice", http.StatusBadRequest, false},
		{"public path with token traversing inside", http.MethodGet, "/dav/public-files/share/a%2f..%2fb?public-token=share", http.StatusBadRequest, false},
		{"public path with repeated escaped slash", http.MethodGet, "/dav/public-files/share/a%2f%2fb", http.StatusBadRequest, false},
		{"public path with escaped separator", http.MethodGet, "/dav/public-files/share/dir%2Ffile.txt", http.StatusNoContent, true},
		{"public OCM path", http.MethodGet, "/ocm/..%2fcaldav/admin", http.StatusBadRequest, false},
		{"public archiver", http.MethodGet, "/archiver/x%2f..%2fy?public-token=share", http.StatusBadRequest, false},
		{"public app open", http.MethodPost, "/app/open%2f..%2fx?public-token=share", http.StatusBadRequest, false},
		{"OIDC token endpoint is exact", http.MethodPost, "/konnect/v1/token%2f..%2fx", http.StatusNoContent, true},
		{"OPTIONS", http.MethodOptions, "/dav/files/alice%2f..%2fbob", http.StatusBadRequest, false},
		{"OPTIONS with escaped separator", http.MethodOptions, "/graph/v1.0/groups/a%2Fb", http.StatusNoContent, false},
		{"authenticated parent segment in ID", http.MethodGet, "/graph/v1.0/groups/var%2F..%2Fetc", http.StatusNoContent, true},
		{"authenticated repeated slash in ID", http.MethodGet, "/graph/v1.0/groups/Mgmt%2F%2FNSW%2FSydney", http.StatusNoContent, true},
		{"authenticated archiver", http.MethodGet, "/archiver/x%2f..%2fy", http.StatusNoContent, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			authenticated := false
			handler := Authentication([]Authenticator{succeedingAuthenticator{&authenticated}})(
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusNoContent)
				}))
			rr := httptest.NewRecorder()
			req := httptest.NewRequest(tt.method, "http://example.test"+tt.target, nil)
			req = req.WithContext(router.SetRoutingInfo(req.Context(), router.RoutingInfo{}))
			handler.ServeHTTP(rr, req)
			if rr.Code != tt.status || authenticated != tt.authenticated {
				t.Errorf("status = %d, authenticated = %t; want %d, %t", rr.Code, authenticated, tt.status, tt.authenticated)
			}
		})
	}
}
