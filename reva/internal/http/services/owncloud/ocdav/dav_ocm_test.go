// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocdav

import (
	"bytes"
	"context"
	"net/http/httptest"
	"testing"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/opencloud-eu/opencloud/reva/internal/http/interceptors/log"
	"github.com/opencloud-eu/opencloud/reva/internal/http/services/owncloud/ocdav/config"
	"github.com/opencloud-eu/opencloud/reva/internal/http/services/owncloud/ocdav/net"
	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/accesstoken"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/sharedconf"
	"github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
)

// The fake storage only finds the source of a MOVE, so the lookups show who got
// in and which paths were asked for.
func TestOCMLoginWithSecret(t *testing.T) {
	const secret, src = "the-shared-secret", "/ocm/share-1/a.txt"
	require.NoError(t, sharedconf.Decode(map[string]any{"jwt_secret": "x"}))
	token, err := accesstoken.New("share-1", secret)
	require.NoError(t, err)
	oldToken, err := accesstoken.New("share-1", "wrong")
	require.NoError(t, err)
	for name, tc := range map[string]struct {
		method, path, destination string
		user, bearer              string
		want                      int
		lookups                   []string
	}{
		"folder":       {path: "/ocm/sub/a.txt", user: secret, want: 404, lookups: []string{"/ocm/share-1/sub/a.txt"}},
		"wrong secret": {path: "/ocm/a.txt", user: "wrong", want: 404},
		"lookup fails": {path: "/ocm/a.txt", user: "broken", want: 500},

		"rename":             {"MOVE", "/ocm/a.txt", "https://host/dav/ocm/sub/a%20b.txt", secret, "", 404, []string{src, "/ocm/share-1/sub/a b.txt"}},
		"rename with bearer": {"MOVE", src, "https://host/dav/ocm/share-1/b.txt", "", secret, 404, []string{src, "/ocm/share-1/b.txt"}},
		"dot dot after hash": {"MOVE", "/ocm/a.txt", "/dav/ocm/x#/../../share-2/b.txt", secret, "", 404, []string{src, "/ocm/share-1/share-2/b.txt"}},

		"token":                       {"MOVE", src, "https://host/dav/ocm/share-1/b.txt", "", token, 404, []string{src, "/ocm/share-1/b.txt"}},
		"token, no share id":          {"MOVE", "/ocm/a.txt", "https://host/dav/ocm/b.txt", "", token, 404, []string{src, "/ocm/share-1/b.txt"}},
		"token, id of another share":  {path: "/ocm/share-2/a.txt", bearer: token, want: 404, lookups: []string{"/ocm/share-1/share-2/a.txt"}},
		"token, secret not valid now": {path: src, bearer: oldToken, want: 401},
		"token, changed":              {path: src, bearer: token[:20] + "AAAA" + token[24:], want: 401},
	} {
		t.Run(name, func(t *testing.T) {
			client := &mocks.GatewayAPIClient{}
			client.On("GetOCMShareByToken", mock.Anything, mock.Anything).Return(func(ctx context.Context, req *ocm.GetOCMShareByTokenRequest, _ ...grpc.CallOption) (*ocm.GetOCMShareByTokenResponse, error) {
				switch req.GetToken() {
				case secret:
					return &ocm.GetOCMShareByTokenResponse{Status: status.NewOK(ctx), Share: &ocm.Share{Id: &ocm.ShareId{OpaqueId: "share-1"}}}, nil
				case "broken":
					return &ocm.GetOCMShareByTokenResponse{Status: status.NewInternal(ctx, "")}, nil
				}
				return &ocm.GetOCMShareByTokenResponse{Status: status.NewNotFound(ctx, "")}, nil
			})
			client.On("Authenticate", mock.Anything, mock.Anything).Return(func(ctx context.Context, req *gateway.AuthenticateRequest, _ ...grpc.CallOption) (*gateway.AuthenticateResponse, error) {
				if req.GetClientId() != "share-1" || req.GetClientSecret() != secret {
					return &gateway.AuthenticateResponse{Status: status.NewUnauthenticated(ctx, nil, "")}, nil
				}
				return &gateway.AuthenticateResponse{Status: status.NewOK(ctx), User: &userpb.User{Id: &userpb.UserId{OpaqueId: "marie"}}}, nil
			})
			var lookups []string
			client.On("ListStorageSpaces", mock.Anything, mock.Anything).Return(func(ctx context.Context, req *provider.ListStorageSpacesRequest, _ ...grpc.CallOption) (*provider.ListStorageSpacesResponse, error) {
				lookups = append(lookups, string(req.GetOpaque().GetMap()["path"].GetValue()))
				if tc.destination == "" || len(lookups) > 1 {
					return &provider.ListStorageSpacesResponse{Status: status.NewNotFound(ctx, "")}, nil
				}
				return &provider.ListStorageSpacesResponse{Status: status.NewOK(ctx), StorageSpaces: []*provider.StorageSpace{{
					Id: &provider.StorageSpaceId{OpaqueId: "space"}, Root: &provider.ResourceId{StorageId: "space", OpaqueId: "space"},
				}}}, nil
			})
			conf := &config.Config{OCMNamespace: "/ocm"}
			conf.Init()
			h := new(DavHandler)
			require.NoError(t, h.init(conf))
			var logs bytes.Buffer
			logger := zerolog.New(&logs)
			ctx := context.WithValue(appctx.WithLogger(t.Context(), &logger), net.CtxKeyBaseURI, "/dav")
			r := httptest.NewRequestWithContext(ctx, tc.method, tc.path, nil)
			r.Header.Set("Destination", tc.destination)
			if tc.user != "" {
				r.SetBasicAuth(tc.user, "")
			} else {
				r.Header.Set("Authorization", "Bearer "+tc.bearer)
			}
			w := httptest.NewRecorder()

			log.New()(h.Handler(&svc{c: conf, gatewaySelector: gatewayStub{client: client}, nameValidators: ValidatorsFromConfig(conf)})).ServeHTTP(w, r)

			require.Equal(t, tc.want, w.Code)
			require.Equal(t, tc.lookups, lookups)
			require.Contains(t, logs.String(), `"message":"http"`)
			require.NotContains(t, logs.String(), secret)
			if tc.bearer != "" {
				require.NotContains(t, logs.String(), tc.bearer)
			}
		})
	}
}
