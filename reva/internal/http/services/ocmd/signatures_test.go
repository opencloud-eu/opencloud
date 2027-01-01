// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	ocmcore "github.com/cs3org/go-cs3apis/cs3/ocm/core/v1beta1"
	invitepb "github.com/cs3org/go-cs3apis/cs3/ocm/invite/v1beta1"
	ocmprovider "github.com/cs3org/go-cs3apis/cs3/ocm/provider/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	types "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/httpsig"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

const receiver = "https://receiver.example"

// ocmGateway counts the calls that must only happen for a request that was let through.
type ocmGateway struct {
	gateway.GatewayAPIClient
	providerChecks, applied int
	denied                  bool

	received *ocm.ReceivedShare

	// the last notification
	answer  rpc.Code // OK if not set
	token   []string
	shareID string
	opaque  *types.Opaque
	contact *userpb.UserId
}

func (g *ocmGateway) IsProviderAllowed(ctx context.Context, _ *ocmprovider.IsProviderAllowedRequest, _ ...grpc.CallOption) (*ocmprovider.IsProviderAllowedResponse, error) {
	g.providerChecks++
	if g.denied {
		return &ocmprovider.IsProviderAllowedResponse{Status: status.NewNotFound(ctx, "")}, nil
	}
	return &ocmprovider.IsProviderAllowedResponse{Status: status.NewOK(ctx)}, nil
}

func (g *ocmGateway) GetUser(ctx context.Context, _ *userpb.GetUserRequest, _ ...grpc.CallOption) (*userpb.GetUserResponse, error) {
	return &userpb.GetUserResponse{Status: status.NewOK(ctx), User: &userpb.User{Id: &userpb.UserId{OpaqueId: "einstein"}}}, nil
}

func (g *ocmGateway) CreateOCMCoreShare(ctx context.Context, _ *ocmcore.CreateOCMCoreShareRequest, _ ...grpc.CallOption) (*ocmcore.CreateOCMCoreShareResponse, error) {
	g.applied++
	return &ocmcore.CreateOCMCoreShareResponse{Status: status.NewOK(ctx)}, nil
}

func (g *ocmGateway) AcceptInvite(ctx context.Context, _ *invitepb.AcceptInviteRequest, _ ...grpc.CallOption) (*invitepb.AcceptInviteResponse, error) {
	g.applied++
	return &invitepb.AcceptInviteResponse{Status: status.NewOK(ctx), UserId: &userpb.UserId{OpaqueId: "einstein"}}, nil
}

func (g *ocmGateway) DeleteOCMCoreShare(ctx context.Context, req *ocmcore.DeleteOCMCoreShareRequest, _ ...grpc.CallOption) (*ocmcore.DeleteOCMCoreShareResponse, error) {
	g.shareID, g.opaque = req.GetId(), req.GetOpaque()
	return &ocmcore.DeleteOCMCoreShareResponse{Status: g.apply(ctx)}, nil
}

func (g *ocmGateway) UpdateOCMCoreShare(ctx context.Context, req *ocmcore.UpdateOCMCoreShareRequest, _ ...grpc.CallOption) (*ocmcore.UpdateOCMCoreShareResponse, error) {
	g.shareID, g.opaque = req.GetOcmShareId(), req.GetOpaque()
	return &ocmcore.UpdateOCMCoreShareResponse{Status: g.apply(ctx)}, nil
}

func (g *ocmGateway) GetReceivedOCMShare(ctx context.Context, req *ocm.GetReceivedOCMShareRequest, _ ...grpc.CallOption) (*ocm.GetReceivedOCMShareResponse, error) {
	var user userpb.UserId
	_ = utils.ReadJSONFromOpaque(req.GetOpaque(), "userid", &user)
	md, _ := metadata.FromOutgoingContext(ctx)
	if g.received == nil || req.GetRef().GetId().GetOpaqueId() != "42" || user.GetOpaqueId() != "einstein" || user.GetIdp() != "idp.example" || len(md.Get(ctxpkg.TokenHeader)) != 1 {
		return &ocm.GetReceivedOCMShareResponse{Status: status.NewNotFound(ctx, "")}, nil
	}
	return &ocm.GetReceivedOCMShareResponse{Status: status.NewOK(ctx), Share: g.received}, nil
}

func (g *ocmGateway) DeleteAcceptedUser(ctx context.Context, req *invitepb.DeleteAcceptedUserRequest, _ ...grpc.CallOption) (*invitepb.DeleteAcceptedUserResponse, error) {
	g.contact, g.opaque = req.GetRemoteUserId(), req.GetOpaque()
	return &invitepb.DeleteAcceptedUserResponse{Status: g.apply(ctx)}, nil
}

func (g *ocmGateway) apply(ctx context.Context) *rpc.Status {
	g.applied++
	md, _ := metadata.FromOutgoingContext(ctx)
	g.token = md.Get(ctxpkg.TokenHeader)
	if g.answer != rpc.Code_CODE_INVALID {
		return &rpc.Status{Code: g.answer}
	}
	return status.NewOK(ctx)
}

func (g *ocmGateway) Authenticate(ctx context.Context, req *gateway.AuthenticateRequest, _ ...grpc.CallOption) (*gateway.AuthenticateResponse, error) {
	return &gateway.AuthenticateResponse{Status: status.NewOK(ctx), Token: "token of " + req.GetClientId()}, nil
}

func newKey(t *testing.T) *httpsig.Key {
	t.Helper()
	key, err := httpsig.LoadOrCreateKey(filepath.Join(t.TempDir(), "key.pem"))
	require.NoError(t, err)
	return key
}

// sender is another OCM server.
type sender struct {
	host       string
	key        *httpsig.Key
	announces  bool // lists http-sig
	down       atomic.Bool
	keyFetches atomic.Int32
}

func newSender(t *testing.T, announces bool) *sender {
	t.Helper()
	s := &sender{key: newKey(t), announces: announces}
	mux := http.NewServeMux()
	server := httptest.NewTLSServer(mux)
	t.Cleanup(server.Close)
	s.host = server.Listener.Addr().String()
	mux.HandleFunc("/.well-known/ocm", func(w http.ResponseWriter, _ *http.Request) {
		if s.down.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		discovery := map[string]any{"enabled": true, "jwksUri": server.URL + "/keys"}
		if s.announces {
			discovery["capabilities"] = []string{"http-sig"}
		}
		_ = json.NewEncoder(w).Encode(discovery)
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		s.keyFetches.Add(1)
		jwks, _ := s.key.JWKS()
		_, _ = w.Write(jwks)
	})
	return s
}

func newService(t *testing.T, g *ocmGateway, conf map[string]any, peers ...*sender) http.Handler {
	t.Helper()
	svc := "dns:///" + t.Name()
	pool.GetSelector("GatewaySelector", svc, func(grpc.ClientConnInterface) gateway.GatewayAPIClient { return g })
	t.Cleanup(func() { pool.RemoveSelector("GatewaySelector" + svc) })
	private := map[string][]string{}
	for _, p := range peers {
		private[p.host] = []string{p.host}
	}
	m := map[string]any{"gatewaysvc": svc, "endpoint": receiver, "insecure": true, "http_sig": true, "http_sig_private_peers": private}
	for k, v := range conf {
		m[k] = v
	}
	log := zerolog.Nop()
	s, err := New(m, &log)
	require.NoError(t, err)
	return s.Handler()
}

func shareFrom(host string) string {
	return `{"shareWith": "einstein@receiver.example", "name": "report.txt", "providerId": "42", "owner": "marie@` + host + `", "sender": "marie@` + host +
		`", "shareType": "user", "resourceType": "file", "protocol": {"name": "multi", "webdav": {"sharedSecret": "s3cret", "permissions": ["read"], "uri": "https://sender.example/dav/ocm/42"}}}`
}

func inviteFrom(host string) string {
	return `{"token": "t", "userID": "marie", "recipientProvider": "` + host + `"}`
}

// send posts body the way it arrives behind the proxy and rhttp, which takes the prefix off the path.
func send(t *testing.T, h http.Handler, route, body string, key *httpsig.Key) int {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, receiver+"/ocm/"+route, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if key != nil {
		require.NoError(t, key.Sign(r, []byte(body)))
	}
	r.RequestURI, r.Host, r.URL.Path = "/ocm/"+route, "10.0.0.1:9280", "/"+route
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

func TestIncomingSignatures(t *testing.T) {
	signs, silent := newSender(t, true), newSender(t, false)
	stranger := newKey(t)
	off, strict := map[string]any{"http_sig": false}, map[string]any{"http_sig_mode": "strict"}
	for _, tc := range []struct {
		name   string
		conf   map[string]any
		from   *sender
		key    *httpsig.Key
		denied bool
		want   int // for shares, invites get 200 instead of 201 and 403 instead of 401
	}{
		{name: "off, signature ignored", conf: off, from: signs, key: stranger, want: 201},
		{name: "signed", from: signs, key: signs.key, want: 201},
		{name: "signed, not announced", from: silent, key: silent.key, want: 201},
		{name: "unsigned, not announced", from: silent, want: 201},
		{name: "unsigned, announced", from: signs, want: 401},
		{name: "strict, signed", conf: strict, from: signs, key: signs.key, want: 201},
		{name: "strict, unsigned, not announced", conf: strict, from: silent, want: 401},
		{name: "signed by another server", from: signs, key: silent.key, want: 401},
		{name: "signed by another server, not announced", from: silent, key: signs.key, want: 401},
		{name: "provider not allowed", from: signs, key: signs.key, denied: true, want: 401},
	} {
		for route, body := range map[string]string{"shares": shareFrom(tc.from.host), "invite-accepted": inviteFrom(tc.from.host)} {
			t.Run(route+"/"+tc.name, func(t *testing.T) {
				g := &ocmGateway{denied: tc.denied}
				h := newService(t, g, tc.conf, signs, silent)
				want := tc.want
				if route == "invite-accepted" {
					want = map[int]int{201: 200, 401: 403}[want]
				}
				require.Equal(t, want, send(t, h, route, body, tc.key))
				require.Equal(t, want < 300, g.applied == 1)
			})
		}
	}
}

func TestSignaturesNeedTheMetadataOfTheSender(t *testing.T) {
	s := newSender(t, true)
	s.down.Store(true)
	g := &ocmGateway{}
	h := newService(t, g, nil, s)
	require.Equal(t, 401, send(t, h, "shares", shareFrom(s.host), nil), "we can't know if this server signs")
	require.Equal(t, 401, send(t, h, "shares", shareFrom(s.host), s.key))
	require.Zero(t, g.applied)
}

func TestKeysAreCached(t *testing.T) {
	s := newSender(t, true)
	h := newService(t, &ocmGateway{}, nil, s)
	require.Equal(t, 201, send(t, h, "shares", shareFrom(s.host), s.key))
	require.Equal(t, 201, send(t, h, "shares", shareFrom(s.host), s.key))
	require.Equal(t, 401, send(t, h, "shares", shareFrom(s.host), newKey(t)), "an unknown key")
	require.EqualValues(t, 1, s.keyFetches.Load())
}

// This also counts with signing off.
func TestShareAddresses(t *testing.T) {
	const good = "marie@https://idp.example@sender.example:9443"
	for name, tc := range map[string]struct {
		sender, owner, shareWith string
		want                     int
	}{
		"issuer inside the id":  {good, good, "einstein@receiver.example", 201},
		"sender with scheme":    {"marie@https://sender.example", good, "einstein@receiver.example", 400},
		"owner with path":       {good, "marie@sender.example/cloud", "einstein@receiver.example", 400},
		"shareWith with scheme": {good, good, "einstein@https://receiver.example", 400},
	} {
		t.Run(name, func(t *testing.T) {
			g := &ocmGateway{}
			h := newService(t, g, map[string]any{"http_sig": false})
			body := strings.NewReplacer("einstein@receiver.example", tc.shareWith, `"owner": "marie@x"`, `"owner": "`+tc.owner+`"`,
				`"sender": "marie@x"`, `"sender": "`+tc.sender+`"`).Replace(shareFrom("x"))
			require.Equal(t, tc.want, send(t, h, "shares", body, nil))
			require.Equal(t, tc.want == 201, g.providerChecks == 1, "looked up the provider first")
		})
	}
}

func TestInviteProvider(t *testing.T) {
	for _, tc := range []struct {
		provider string
		signing  bool
		want     int
	}{
		{"sender.example:9443", false, 200},
		{"sender.example/cloud", false, 400},
		{"https://sender.example", false, 200},
		{"https://sender.example", true, 400},
	} {
		h := newService(t, &ocmGateway{}, map[string]any{"http_sig": tc.signing})
		require.Equal(t, tc.want, send(t, h, "invite-accepted", inviteFrom(tc.provider), nil), tc)
		pool.RemoveSelector("GatewaySelectordns:///" + t.Name())
	}
}
