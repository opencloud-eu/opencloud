// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocm_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	ocmpb "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/httpsig"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/peer"
	ocm "github.com/opencloud-eu/opencloud/reva/pkg/ocm/storage/received"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
)

func TestTokenExchange(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "key.pem")
	key, err := httpsig.LoadOrCreateKey(keyFile)
	require.NoError(t, err)

	const secret = "Bearer owner-secret"
	type exchange struct {
		unsupported bool // the discovery offers no exchange
		noTLS       bool // the discovery names a plain http endpoint
		answer      string
		status      int
	}
	good := exchange{answer: `{"access_token": "at-%d", "token_type": "Bearer", "expires_in": 3600}`}
	for name, tc := range map[string]struct {
		noKey, required bool
		idp             string
		exchange        exchange
		after           *exchange // for the second request, after a restart
		signingOff      bool      // for the second request, after a restart
		dav             int       // status of the first WebDAV request
		want            []string  // the credentials of the WebDAV requests
		asked           int
		denied          bool // the second request ends as a refusal, not as an internal error
	}{
		"token for all requests":      {exchange: good, want: []string{"Bearer at-1", "Bearer at-1"}, asked: 1},
		"short token":                 {exchange: exchange{answer: `{"access_token": "at-%d", "token_type": "bearer"}`}, want: []string{"Bearer at-1", "Bearer at-2"}, asked: 2},
		"token is refused":            {exchange: good, dav: 401, want: []string{"Bearer at-1", "Bearer at-2"}, asked: 2, denied: true},
		"exchange fails":              {exchange: exchange{status: 500}, asked: 2},
		"share is gone":               {exchange: exchange{status: 400}, asked: 2, denied: true},
		"not offered":                 {exchange: exchange{unsupported: true}, want: []string{secret, secret}},
		"not offered, required":       {required: true, exchange: exchange{unsupported: true}},
		"plain http":                  {exchange: exchange{noTLS: true}, want: []string{secret, secret}},
		"plain http, required":        {required: true, exchange: exchange{noTLS: true}},
		"not a bearer token":          {exchange: exchange{answer: `{"access_token": "at-%d", "token_type": "mac"}`}, asked: 2},
		"not offered after a restart": {exchange: exchange{status: 500}, after: &exchange{unsupported: true}, asked: 1},
		"refused, then not offered":   {exchange: good, dav: 401, after: &exchange{unsupported: true}, want: []string{"Bearer at-1"}, asked: 1},
		"signing off after a restart": {exchange: exchange{status: 500}, signingOff: true, asked: 1},
		"no signing key":              {noKey: true, exchange: good, want: []string{secret, secret}},
		"no signing key, required":    {noKey: true, required: true, exchange: good},
		"server unknown":              {idp: "https://old.example", exchange: good, want: []string{secret, secret}},
		"server does not answer":      {idp: "127.0.0.1:1", exchange: good, want: []string{secret, secret}},
	} {
		t.Run(name, func(t *testing.T) {
			now, asked := tc.exchange, 0
			var seen []string
			var server *httptest.Server
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/.well-known/ocm" {
					doc := map[string]any{"enabled": true, "capabilities": []string{"exchange-token"}, "tokenEndPoint": server.URL + "/ocm/token"}
					if now.noTLS {
						doc["tokenEndPoint"] = "http://" + r.Host + "/ocm/token"
					}
					if now.unsupported {
						doc = map[string]any{"enabled": true}
					}
					_ = json.NewEncoder(w).Encode(doc)
					return
				}
				if r.Method == "PROPFIND" {
					seen = append(seen, r.Header.Get("Authorization"))
					if tc.dav != 0 {
						w.WriteHeader(tc.dav)
						return
					}
					w.WriteHeader(http.StatusMultiStatus)
					_, _ = io.WriteString(w, propfindResponse("d", ""))
					return
				}
				asked++
				body, _ := io.ReadAll(r.Body)
				if err := httpsig.Verify(r, body, server.URL, key.JWKS); err != nil || string(body) != "client_id=receiver.example%3A9200&code=owner-secret&grant_type=authorization_code" {
					t.Errorf("token request %q: %v", body, err)
				}
				if now.status != 0 {
					w.WriteHeader(now.status)
					return
				}
				_, _ = fmt.Fprintf(w, now.answer, asked)
			})
			server = httptest.NewTLSServer(handler)
			defer server.Close()
			host := server.Listener.Addr().String()

			idp, dav := host, &ocmpb.WebDAVProtocol{
				Uri: server.URL + "/dav/ocm/share-1", SharedSecret: "owner-secret",
				Permissions: &ocmpb.SharePermissions{Permissions: &provider.ResourcePermissions{}},
			}
			if tc.idp != "" {
				idp = tc.idp
			}
			if tc.required {
				dav.Requirements = []string{peer.MustExchangeToken}
			}
			const gatewaySVC = "dns:///ocmreceived-exchange-test-gateway"
			gw := &cs3mocks.GatewayAPIClient{}
			gw.On("GetReceivedOCMShare", mock.Anything, mock.Anything).Return(&ocmpb.GetReceivedOCMShareResponse{
				Status: status.NewOK(t.Context()),
				Share: &ocmpb.ReceivedShare{
					Id: &ocmpb.ShareId{OpaqueId: "share-1"}, Creator: &userpb.UserId{Idp: idp},
					Protocols: []*ocmpb.Protocol{{Term: &ocmpb.Protocol_WebdavOptions{WebdavOptions: dav}}},
				},
			}, nil)
			pool.RemoveSelector("GatewaySelector" + gatewaySVC)
			pool.GetSelector("GatewaySelector", gatewaySVC, func(grpc.ClientConnInterface) gateway.GatewayAPIClient { return gw })

			conf := map[string]any{
				"gatewaysvc": gatewaySVC, "insecure": true, "signing_key": keyFile, "provider_domain": "receiver.example:9200",
				"storage_root": t.TempDir(), "http_sig_private_peers": map[string][]string{host: {host}},
			}
			if tc.noKey {
				conf["signing_key"] = ""
			}
			fs, err := ocm.New(conf, nil, nil)
			require.NoError(t, err)
			ctx := ctxpkg.ContextSetUser(t.Context(), &userpb.User{Id: &userpb.UserId{OpaqueId: "marie"}})
			ctx = ctxpkg.ContextSetToken(ctx, "user-token")
			_, _ = fs.GetMD(ctx, &provider.Reference{Path: "/share-1/a.txt"}, nil, nil)
			if tc.after != nil {
				now = *tc.after
			}
			if tc.signingOff {
				conf["signing_key"] = ""
			}
			if tc.after != nil || tc.signingOff {
				fs, err = ocm.New(conf, nil, nil)
				require.NoError(t, err)
			}
			_, err = fs.GetMD(ctx, &provider.Reference{Path: "/share-1/a.txt"}, nil, nil)

			require.Equal(t, len(tc.want) == 2 && !tc.denied, err == nil, "%v", err)
			require.Equal(t, tc.denied, errors.As(err, new(errtypes.PermissionDenied)), "%v", err)
			require.Equal(t, tc.want, seen)
			require.Equal(t, tc.asked, asked)
		})
	}
}
