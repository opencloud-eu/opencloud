// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocminvitemanager

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	invitepb "github.com/cs3org/go-cs3apis/cs3/ocm/invite/v1beta1"
	ocmprovider "github.com/cs3org/go-cs3apis/cs3/ocm/provider/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/httpsig"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

type peerGateway struct {
	gateway.GatewayAPIClient
	endpoint string
}

func (g *peerGateway) GetInfoByDomain(ctx context.Context, _ *ocmprovider.GetInfoByDomainRequest, _ ...grpc.CallOption) (*ocmprovider.GetInfoByDomainResponse, error) {
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("this could hang forever")
	}
	return &ocmprovider.GetInfoByDomainResponse{Status: status.NewOK(ctx), ProviderInfo: &ocmprovider.ProviderInfo{Services: []*ocmprovider.Service{
		{Endpoint: &ocmprovider.ServiceEndpoint{Type: &ocmprovider.ServiceType{Name: "OCM"}, Path: g.endpoint}},
	}}}, nil
}

func TestRemovalIsSent(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "key.pem")
	_, err := httpsig.LoadOrCreateKey(keyFile)
	require.NoError(t, err)

	const notification = `{"notificationType":"CONTACT_REMOVED","senderDomain":"cloud.example","shareType":"user",` +
		`"notification":{"user":{"userId":"alice@https://cloud.example@cloud.example","targetUserId":"marie@HOST"}}}`
	for name, tc := range map[string]struct {
		idp, target                  string
		long, missing, noKey, silent bool
		want                         string
	}{
		"announces notifications":   {want: notification},
		"long contact ID":           {long: true, want: strings.Replace(notification, "marie@HOST", "marie@https://HOST@HOST", 1)},
		"users of a login server":   {idp: "https://login.example", want: strings.Replace(notification, "https://cloud", "https://login", 1)},
		"domain as issuer":          {idp: "cloud.example", want: strings.Replace(notification, "https://cloud", "cloud", 1)},
		"announces nothing":         {silent: true},
		"signing is off":            {noKey: true},
		"only the sibling exists":   {missing: true},
		"the other server asked us": {target: "alice"},
	} {
		t.Run(name, func(t *testing.T) {
			arrived, release := make(chan string, 1), make(chan struct{})
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/.well-known/ocm" {
					<-release // the user must not wait for this
					if tc.silent {
						_, _ = w.Write([]byte(`{"enabled":true}`))
						return
					}
					_, _ = w.Write([]byte(`{"enabled":true,"capabilities":["notifications"]}`))
					return
				}
				body, _ := io.ReadAll(r.Body)
				if r.Header.Get("Signature") != "" {
					arrived <- strings.TrimSpace(string(body))
				}
			}))
			defer server.Close()
			host := server.Listener.Addr().String()
			gatewaySvc := "dns:///" + t.Name()
			t.Cleanup(func() { pool.RemoveSelector("GatewaySelector" + gatewaySvc) })
			pool.GetSelector("GatewaySelector", gatewaySvc, func(grpc.ClientConnInterface) gateway.GatewayAPIClient {
				return &peerGateway{endpoint: server.URL + "/ocm/"}
			})
			conf := map[string]any{
				"gatewaysvc": gatewaySvc, "provider_domain": "cloud.example", "signing_key": keyFile, "ocm_insecure": true,
				"drivers": map[string]any{"json": map[string]any{"file": filepath.Join(t.TempDir(), "invites.json")}},
			}
			if tc.noKey {
				conf["signing_key"] = ""
			}
			svc, err := New(conf, nil, nil)
			require.NoError(t, err)
			s := svc.(*service)

			alice := &userpb.User{Id: &userpb.UserId{OpaqueId: "alice", Idp: "https://cloud.example"}}
			if tc.idp != "" {
				alice.Id.Idp = tc.idp
			}
			contact := &userpb.UserId{OpaqueId: "marie", Idp: host}
			sibling := &userpb.UserId{OpaqueId: "marie@https://" + host, Idp: host}
			if tc.long {
				contact, sibling = sibling, contact
			}
			if !tc.missing {
				require.NoError(t, s.repo.AddRemoteUser(t.Context(), alice.Id, &userpb.User{Id: contact}))
			}
			require.NoError(t, s.repo.AddRemoteUser(t.Context(), alice.Id, &userpb.User{Id: sibling}))

			ctx, req := ctxpkg.ContextSetUser(t.Context(), alice), &invitepb.DeleteAcceptedUserRequest{RemoteUserId: contact}
			if tc.target != "" {
				ctx = ctxpkg.ContextSetUser(t.Context(), &userpb.User{Id: &userpb.UserId{Type: userpb.UserType_USER_TYPE_SERVICE}})
				req.Opaque = utils.AppendPlainToOpaque(nil, "target", tc.target)
			}
			ctx, cancel := context.WithCancel(ctx)
			res, err := s.DeleteAcceptedUser(ctx, req)
			cancel() // as when the browser is closed
			close(release)
			require.NoError(t, err)
			require.Equal(t, rpc.Code_CODE_OK, res.GetStatus().GetCode())

			wait := 200 * time.Millisecond
			if tc.want != "" {
				wait = 5 * time.Second
			}
			var got string
			select {
			case got = <-arrived:
			case <-time.After(wait):
			}
			require.Equal(t, strings.ReplaceAll(tc.want, "HOST", host), got)
			left, err := s.repo.FindRemoteUsers(t.Context(), alice.Id, "")
			require.NoError(t, err)
			require.Len(t, left, 1)
			require.Equal(t, sibling, left[0].GetId())
		})
	}
}
