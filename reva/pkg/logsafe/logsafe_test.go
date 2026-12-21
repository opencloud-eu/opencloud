// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package logsafe_test

import (
	"strings"
	"testing"

	"github.com/opencloud-eu/opencloud/reva/pkg/logsafe"
)

// jwt has the form of a JWT, for the tests only: its payload is {"exp":1700000000}
// and its signature is the word "signature", so it is no credential.
const jwt = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJleHAiOjE3MDAwMDAwMDB9.c2lnbmF0dXJl" // nosemgrep

func TestURL(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"no secrets", "/remote.php/dav/spaces/abc/file.txt?x=1&y=2", "/remote.php/dav/spaces/abc/file.txt?x=1&y=2"},
		{"public link", "/s/aBcDeF", "/s/***"},
		{"public link with trailing slash", "/s/aBcDeF/", "/s/***/"},
		{"public link prefix only", "/s/", "/s/"},
		{"not a public link", "/settings/s/aBcDeF", "/settings/s/aBcDeF"},
		{"public files", "/dav/public-files/aBcDeF/dir/file.txt", "/dav/public-files/***/dir/file.txt"},
		{"public files under remote.php", "/remote.php/dav/public-files/aBcDeF/file.txt", "/remote.php/dav/public-files/***/file.txt"},
		{"token info", "/ocs/v2.php/apps/files_sharing/api/v1/tokeninfo/unprotected/aBcDeF", "/ocs/v2.php/apps/files_sharing/api/v1/tokeninfo/unprotected/***"},
		{"protected token info", "/ocs/v1.php/apps/files_sharing/api/v1/tokeninfo/protected/aBcDeF?format=json", "/ocs/v1.php/apps/files_sharing/api/v1/tokeninfo/protected/***?format=json"},
		{"transfer token", "/data/" + jwt, "/data/***"},
		{"jwt in the middle", "/foo/" + jwt + "/bar", "/foo/***/bar"},
		{"escaped public link prefix", "/%73/aBcDeF/file.txt", "/s/***/file.txt"},
		{"escaped separator after the public link prefix", "/dav/public-files%2FaBcDeF/file.txt", "/dav/public-files/***/file.txt"},
		{"escaped jwt", "/data/" + strings.Replace(jwt, ".", "%2E", 1), "/data/***"},
		{"escaped path is kept", "/dav/public-files/aBcDeF/a%20b%2Fc.txt", "/dav/public-files/***/a%20b%2Fc.txt"},
		{"public link signature", "/dav/public-files/aBcDeF/file.txt?signature=s3cr3t&expiration=2026-12-08T00%3A00%3A00Z", "/dav/public-files/***/file.txt?signature=***&expiration=2026-12-08T00%3A00%3A00Z"},
		{"signed url", "/remote.php/dav/spaces/abc/file.txt?OC-Credential=alice&OC-Date=2026-12-08T00%3A00%3A00Z&OC-Expires=1200&OC-Verb=GET&OC-Algo=PBKDF2%2F10000-SHA512&OC-Signature=s3cr3t", "/remote.php/dav/spaces/abc/file.txt?OC-Credential=alice&OC-Date=2026-12-08T00%3A00%3A00Z&OC-Expires=1200&OC-Verb=GET&OC-Algo=PBKDF2%2F10000-SHA512&OC-Signature=***"},
		{"query keys are case-insensitive", "/x?oc-signature=a&ACCESS_TOKEN=b", "/x?oc-signature=***&ACCESS_TOKEN=***"},
		{"wopi access token", "/wopi/files/abc?access_token=s3cr3t&access_token_ttl=0", "/wopi/files/abc?access_token=***&access_token_ttl=0"},
		{"app token", "/auth-app/tokens?token=s3cr3t", "/auth-app/tokens?token=***"},
		{"public link token in the query", "/archiver?public-token=aBcDeF&id=abc", "/archiver?public-token=***&id=abc"},
		{"public link token in the query and the path", "/dav/public-files/aBcDeF/file.txt?public-token=aBcDeF", "/dav/public-files/***/file.txt?public-token=***"},
		{"guest link signature", "/dav/files/alice/file.txt?oc-jwt-sig=" + jwt, "/dav/files/alice/file.txt?oc-jwt-sig=***"},
		{"secret without a value", "/x?token&a=b", "/x?token=***&a=b"},
		{"whole url", "https://cloud.example.com/s/aBcDeF?signature=s3cr3t#frag", "https://cloud.example.com/s/***?signature=***#frag"},
		{"unparseable", "/s/aBcDeF/%zz?signature=s3cr3t", "/s/***/%zz"},
		{"host and port", "cloud.example.com:443", "cloud.example.com:443"},
		{"cs3 public namespace", "/public/aBcDeF/file.txt?signature=s3cr3t", "/public/***/file.txt?signature=***"},
		{"double slash after the public files prefix", "/dav/public-files//aBcDeF/f", "/dav/public-files/***/f"},
		{"double slash in the public files prefix", "/remote.php//dav/public-files/aBcDeF/x", "/remote.php/dav/public-files/***/x"},
		{"leading double slash", "//dav/public-files/aBcDeF/f?signature=s3cr3t", "/dav/public-files/***/f?signature=***"},
		{"dot segment in the public link prefix", "/./s/aBcDeF", "/s/***"},
		{"double slash without secrets is kept", "/remote.php//dav/spaces/abc/f", "/remote.php//dav/spaces/abc/f"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := logsafe.URL(tt.in); got != tt.want {
				t.Errorf("URL(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestQuery(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"no secrets", "a=1&b=2", "a=1&b=2"},
		{"signed url", "OC-Signature=s3cr3t&OC-Expires=1200", "OC-Signature=***&OC-Expires=1200"},
		{"several secrets", "access_token=a&x=1&signature=b", "access_token=***&x=1&signature=***"},
		{"escaped key", "OC%2DSignature=s3cr3t", "OC-Signature=***"},
		{"repeated secret", "token=a&x=1&token=b", "token=***&x=1&token=***"},
		{"link secrets are case-insensitive", "Public-Token=a&OC-JWT-SIG=b", "Public-Token=***&OC-JWT-SIG=***"},
		{"other parameters are kept as they are", "a=%2F&token=s3cr3t&b&c=", "a=%2F&token=***&b&c="},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := logsafe.Query(tt.in); got != tt.want {
				t.Errorf("Query(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestPath(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"no secrets", "/users/alice/a?b#c.txt", "/users/alice/a?b#c.txt"},
		{"cs3 public namespace", "/public/aBcDeF/dir/a?b#c%20d.txt", "/public/***/dir/a?b#c%20d.txt"},
		{"cs3 public namespace root", "/public/aBcDeF", "/public/***"},
		{"not the public namespace", "/users/alice/public/aBcDeF", "/users/alice/public/aBcDeF"},
		{"public files", "/dav/public-files/aBcDeF/file.txt", "/dav/public-files/***/file.txt"},
		{"jwt", "/data/" + jwt, "/data/***"},
		{"double slash in the cs3 public namespace", "/public//aBcDeF/file.txt", "/public/***/file.txt"},
		{"dot dot segment before the public namespace", "/users/../public/aBcDeF", "/public/***"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := logsafe.Path(tt.in); got != tt.want {
				t.Errorf("Path(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
