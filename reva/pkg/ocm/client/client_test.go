// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/reva/internal/http/services/ocmd"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/httpsig"
)

func TestRequestsAreSigned(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key.pem")
	key, err := httpsig.LoadOrCreateKey(path)
	require.NoError(t, err)

	var redirect bool
	var discovery string
	var server *httptest.Server
	var verified []error
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/ocm" {
			_, _ = io.WriteString(w, discovery)
			return
		}
		if r.URL.Path == "/ocm-provider" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if redirect && r.URL.Path == "/ocm/shares" {
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
			return
		}
		body, _ := io.ReadAll(r.Body)
		verified = append(verified, httpsig.Verify(r, body, server.URL, key.JWKS))
		_, _ = io.WriteString(w, "{}")
	}))
	defer server.Close()
	send := func(signingKey string) error {
		c, err := New(&Config{SigningKey: signingKey})
		require.NoError(t, err)
		_, err = c.NewShare(t.Context(), server.URL+"/ocm", &NewShareRequest{Protocols: ocmd.Protocols{&ocmd.WebDAV{SharedSecret: "s3cret"}}})
		return err
	}

	for _, tc := range []struct {
		discovery, key string
		want           error
	}{
		{`{"capabilities": ["http-sig"]}`, "", httpsig.ErrUnsigned},
		{`{"capabilities": ["http-sig"]}`, path, nil},
		{`{"capabilities": []}`, path, nil},
		{`{"publicKey": {"keyId": "k"}, "capabilities": ["http-sig"]}`, path, nil},
		{`{"publicKey": {"keyId": "k"}, "capabilities": []}`, path, httpsig.ErrUnsigned}, // Nextcloud 32
		{"", path, nil}, // no discovery
	} {
		discovery, verified = tc.discovery, nil
		require.NoError(t, send(tc.key))
		require.Len(t, verified, 1)
		require.ErrorIs(t, verified[0], tc.want, tc)
	}
	redirect = true
	require.Error(t, send(path))
	require.Len(t, verified, 1, "a signed request followed a redirect")
}
