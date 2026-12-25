// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmd

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	ocmcore "github.com/cs3org/go-cs3apis/cs3/ocm/core/v1beta1"
	ocmprovider "github.com/cs3org/go-cs3apis/cs3/ocm/provider/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
)

// Nextcloud offers a folder as "file" and takes the secret only as the user name of Basic.
func TestCreateShareAsksIfAFileIsAFolder(t *testing.T) {
	const collection = "<d:collection/>"
	for name, tc := range map[string]struct {
		sender, uri  string
		requirements string
		resourcetype string
		asked        int32
		folder       bool
	}{
		"folder":         {"localhost:PORT", "https://localhost:PORT/public.php/webdav/", "", collection, 1, true},
		"file":           {"localhost:PORT", "https://localhost:PORT/public.php/webdav/", "", "", 1, false},
		"refused":        {"localhost:PORT", "https://localhost:PORT/refused/public.php/webdav/", "", collection, 1, false},
		"redirect":       {"localhost:PORT", "https://localhost:PORT/redirect/public.php/webdav/", "", collection, 1, false},
		"another server": {"127.0.0.1:1", "https://localhost:PORT/public.php/webdav/", "", collection, 0, false},
		"requirement":    {"localhost:PORT", "https://localhost:PORT/public.php/webdav/", `"must-exchange-token"`, collection, 0, false},
		"not Nextcloud":  {"localhost:PORT", "https://localhost:PORT/dav/ocm/42", "", collection, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			var asked atomic.Int32
			owner := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/.well-known/ocm" {
					_, _ = io.WriteString(w, `{"enabled": true}`)
					return
				}
				asked.Add(1)
				user, _, _ := r.BasicAuth()
				switch {
				case strings.HasPrefix(r.URL.Path, "/redirect/"):
					http.Redirect(w, r, "/public.php/webdav/", http.StatusTemporaryRedirect)
				case strings.HasPrefix(r.URL.Path, "/refused/") || user != "secret":
					w.WriteHeader(http.StatusUnauthorized)
				default:
					w.WriteHeader(http.StatusMultiStatus)
					_, _ = io.WriteString(w, `<d:multistatus xmlns:d="DAV:"><d:response><d:href>/</d:href><d:propstat><d:prop><d:resourcetype>`+tc.resourcetype+`</d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`)
				}
			}))
			defer owner.Close()
			ok := status.NewOK(t.Context())
			gw := &cs3mocks.GatewayAPIClient{}
			gw.On("IsProviderAllowed", mock.Anything, mock.Anything).Return(&ocmprovider.IsProviderAllowedResponse{Status: ok}, nil)
			gw.On("GetUser", mock.Anything, mock.Anything).Return(&userpb.GetUserResponse{Status: ok, User: &userpb.User{}}, nil)
			var stored *ocmcore.CreateOCMCoreShareRequest
			gw.On("CreateOCMCoreShare", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
				stored = args.Get(1).(*ocmcore.CreateOCMCoreShareRequest)
			}).Return(&ocmcore.CreateOCMCoreShareResponse{Status: ok}, nil)
			const gatewaySVC = "dns:///ocmd-share-folder-test"
			pool.RemoveSelector("GatewaySelector" + gatewaySVC)
			pool.GetSelector("GatewaySelector", gatewaySVC, func(grpc.ClientConnInterface) gateway.GatewayAPIClient { return gw })
			h := &sharesHandler{}
			require.NoError(t, h.init(&config{GatewaySvc: gatewaySVC, WebDAVInsecure: true}))
			address := owner.Listener.Addr().String()
			_, port, _ := strings.Cut(address, ":")
			if tc.requirements != "" {
				var err error
				h.signatures, err = newSignatures(&config{
					HTTPSig: true, Endpoint: receiver, Insecure: true, HTTPSigPrivatePeers: map[string][]string{"localhost:" + port: {address}},
				})
				require.NoError(t, err)
			}
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(strings.ReplaceAll(`{
				"shareWith": "einstein@here.example", "owner": "marie@`+tc.sender+`", "sender": "marie@`+tc.sender+`",
				"name": "docs", "providerId": "42", "shareType": "user", "resourceType": "file",
				"protocol": {"name": "multi", "webdav": {"sharedSecret": "secret", "permissions": ["read", "write"], "requirements": [`+tc.requirements+`], "uri": "`+tc.uri+`"}}}`, "PORT", port)))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()

			h.CreateShare(rec, req)

			require.NotNil(t, stored, rec.Body.String())
			require.Equal(t, http.StatusCreated, rec.Code)
			require.Equal(t, tc.folder, stored.GetResourceType() == provider.ResourceType_RESOURCE_TYPE_CONTAINER)
			// a folder may be changed inside, a file not
			require.Equal(t, tc.folder, stored.GetProtocols()[0].GetWebdavOptions().GetPermissions().GetPermissions().GetDelete())
			require.Equal(t, tc.asked, asked.Load())
		})
	}
}
