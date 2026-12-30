// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmshareprovider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	ocmcore "github.com/cs3org/go-cs3apis/cs3/ocm/core/v1beta1"
	ocmprovider "github.com/cs3org/go-cs3apis/cs3/ocm/provider/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/opencloud-eu/opencloud/reva/internal/http/services/ocmd"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/httpsig"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/share"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

// peerGateway is the gateway of the sharing server, and of the receiving one.
type peerGateway struct {
	gateway.GatewayAPIClient
	peer      *ocmprovider.ProviderInfo
	gone      bool // the shared resource was removed
	statCalls int
	applied   []string
}

func (g *peerGateway) GetInfoByDomain(ctx context.Context, _ *ocmprovider.GetInfoByDomainRequest, _ ...grpc.CallOption) (*ocmprovider.GetInfoByDomainResponse, error) {
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("this could hang forever")
	}
	return &ocmprovider.GetInfoByDomainResponse{Status: status.NewOK(ctx), ProviderInfo: g.peer}, nil
}

func (g *peerGateway) Stat(ctx context.Context, _ *provider.StatRequest, _ ...grpc.CallOption) (*provider.StatResponse, error) {
	g.statCalls++
	if g.gone {
		return &provider.StatResponse{Status: status.NewNotFound(ctx, "gone")}, nil
	}
	return &provider.StatResponse{Status: status.NewOK(ctx), Info: &provider.ResourceInfo{
		Type: provider.ResourceType_RESOURCE_TYPE_CONTAINER, Owner: ctxpkg.ContextMustGetUser(ctx).Id, Path: "/docs",
	}}, nil
}

func (g *peerGateway) IsProviderAllowed(ctx context.Context, _ *ocmprovider.IsProviderAllowedRequest, _ ...grpc.CallOption) (*ocmprovider.IsProviderAllowedResponse, error) {
	return &ocmprovider.IsProviderAllowedResponse{Status: status.NewOK(ctx)}, nil
}

func (g *peerGateway) Authenticate(ctx context.Context, _ *gateway.AuthenticateRequest, _ ...grpc.CallOption) (*gateway.AuthenticateResponse, error) {
	return &gateway.AuthenticateResponse{Status: status.NewOK(ctx), Token: "token"}, nil
}

func (g *peerGateway) UpdateOCMCoreShare(ctx context.Context, req *ocmcore.UpdateOCMCoreShareRequest, _ ...grpc.CallOption) (*ocmcore.UpdateOCMCoreShareResponse, error) {
	g.applied = append(g.applied, fmt.Sprintf("%s of %s: %s", req.GetOcmShareId(), utils.ReadPlainFromOpaque(req.GetOpaque(), "sender"), req.GetOpaque().GetMap()["permissions"].GetValue()))
	return &ocmcore.UpdateOCMCoreShareResponse{Status: status.NewOK(ctx)}, nil
}

func (g *peerGateway) DeleteOCMCoreShare(ctx context.Context, req *ocmcore.DeleteOCMCoreShareRequest, _ ...grpc.CallOption) (*ocmcore.DeleteOCMCoreShareResponse, error) {
	g.applied = append(g.applied, req.GetId()+" removed")
	return &ocmcore.DeleteOCMCoreShareResponse{Status: status.NewOK(ctx)}, nil
}

// Changes a share and removes it again, with another server that receives the notifications.
func TestNotifications(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "key.pem")
	key, err := httpsig.LoadOrCreateKey(keyFile)
	require.NoError(t, err)

	const oldChange = `{"notificationType":"SHARE_CHANGE_PERMISSION","resourceType":"file","providerId":"ID","notification":{"grantee":"marie","protocol":{"name":"multi","options":{},` +
		`"webdav":{"sharedSecret":"TOKEN","permissions":["read","write"],"uri":"https://cloud.example/dav/ocm/ID"}}}}`
	for name, tc := range map[string]struct {
		capabilities, key     string
		older, gone, noRights bool
		sent, applied         []string
	}{
		"folder removed after sharing": {
			capabilities: `"notifications"`, key: keyFile, gone: true,
			sent: []string{
				`{"notificationType":"SHARE_CHANGE_PERMISSION","senderDomain":"HOST","resourceType":"folder","notification":{"file":{"providerId":"ID","permissions":["read","write"]}}}`,
				`{"notificationType":"SHARE_UNSHARED","senderDomain":"HOST","resourceType":"folder","notification":{"file":{"providerId":"ID"}}}`,
			},
			applied: []string{`ID of HOST: ["read","write"]`, "ID removed"},
		},
		"older share, resource gone": {
			capabilities: `"notifications"`, key: keyFile, older: true, gone: true,
		},
		"older share, no rights are left": {
			capabilities: `"notifications"`, key: keyFile, older: true, noRights: true,
			sent: []string{
				`{"notificationType":"SHARE_CHANGE_PERMISSION","senderDomain":"HOST","resourceType":"folder","notification":{"file":{"providerId":"ID","permissions":[]}}}`,
				`{"notificationType":"SHARE_UNSHARED","senderDomain":"HOST","resourceType":"folder","notification":{"file":{"providerId":"ID"}}}`,
			},
			applied: []string{`ID of HOST: []`, "ID removed"},
		},
		"announces notifications, signing is off": {
			capabilities: `"notifications"`,
			sent:         []string{oldChange, `{"notificationType":"SHARE_UNSHARED","resourceType":"file","providerId":"ID","notification":{"grantee":"marie"}}`},
		},
		"announces nothing": {
			key:  keyFile,
			sent: []string{oldChange, `{"notificationType":"SHARE_UNSHARED","resourceType":"file","providerId":"ID","notification":{"grantee":"marie"}}`},
		},
	} {
		t.Run(name, func(t *testing.T) {
			var sent []string
			var receiver http.Handler
			var server *httptest.Server
			// one server for both sides: the receiver looks up the keys of the sender here as well
			server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/.well-known/ocm":
					_, _ = fmt.Fprintf(w, `{"enabled":true,"capabilities":[%s],"jwksUri":"%s/keys"}`, tc.capabilities, server.URL)
				case "/keys":
					jwks, _ := key.JWKS()
					_, _ = w.Write(jwks)
				case "/ocm/shares":
					body, _ := io.ReadAll(r.Body)
					if !strings.Contains(string(body), `"resourceType":"folder"`) {
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					_, _ = io.WriteString(w, "{}")
				case "/ocm/notifications":
					body, _ := io.ReadAll(r.Body)
					sent = append(sent, strings.TrimSpace(string(body)))
					if tc.applied != nil {
						r.Body = io.NopCloser(strings.NewReader(string(body)))
						r.URL.Path = "/notifications"
						receiver.ServeHTTP(w, r)
					}
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			host := server.Listener.Addr().String()

			g := &peerGateway{peer: &ocmprovider.ProviderInfo{Services: []*ocmprovider.Service{
				{Endpoint: &ocmprovider.ServiceEndpoint{Type: &ocmprovider.ServiceType{Name: "OCM"}, Path: server.URL + "/ocm/"}},
			}}}
			gatewaySvc := "dns:///" + t.Name()
			t.Cleanup(func() { pool.RemoveSelector("GatewaySelector" + gatewaySvc) })
			pool.GetSelector("GatewaySelector", gatewaySvc, func(grpc.ClientConnInterface) gateway.GatewayAPIClient { return g })
			log := zerolog.Nop()
			receiving, err := ocmd.New(map[string]any{
				"gatewaysvc": gatewaySvc, "endpoint": server.URL, "insecure": true, "http_sig": true, "http_sig_private_peers": map[string][]string{host: {host}},
			}, &log)
			require.NoError(t, err)
			receiver = receiving.Handler()
			svc, err := New(map[string]any{
				"gatewaysvc": gatewaySvc, "provider_domain": host, "signing_key": tc.key, "webdav_endpoint": "https://cloud.example", "client_insecure": true,
				"drivers": map[string]any{"json": map[string]any{"file": filepath.Join(t.TempDir(), "shares.json")}},
			}, nil, nil)
			require.NoError(t, err)
			s := svc.(*service)

			alice := &userpb.User{Id: &userpb.UserId{OpaqueId: "alice"}}
			ctx := ctxpkg.ContextSetUser(t.Context(), alice)
			req := &ocm.CreateOCMShareRequest{
				ResourceId:            &provider.ResourceId{OpaqueId: "folder"},
				RecipientMeshProvider: g.peer,
				Grantee:               &provider.Grantee{Id: &provider.Grantee_UserId{UserId: &userpb.UserId{OpaqueId: "marie", Idp: host}}},
				AccessMethods:         []*ocm.AccessMethod{share.NewWebDavAccessMethod(&provider.ResourcePermissions{InitiateFileDownload: true})},
			}
			var stored *ocm.Share
			if tc.older {
				stored, err = s.repo.StoreShare(ctx, &ocm.Share{
					Owner: alice.Id, Creator: alice.Id, ResourceId: req.ResourceId, Token: "s3cret",
					Grantee: req.Grantee, AccessMethods: req.AccessMethods,
				})
				require.NoError(t, err)
			} else {
				created, err := s.CreateOCMShare(ctx, req)
				require.NoError(t, err)
				require.Equal(t, rpc.Code_CODE_OK, created.GetStatus().GetCode())
				stored = created.GetShare()
			}
			g.gone = tc.gone
			s.repo, err = getShareRepository(s.conf)
			require.NoError(t, err)
			ref := &ocm.ShareReference{Spec: &ocm.ShareReference_Id{Id: stored.Id}}
			rights := &provider.ResourcePermissions{InitiateFileDownload: !tc.noRights, InitiateFileUpload: !tc.noRights}
			updated, err := s.UpdateOCMShare(ctx, &ocm.UpdateOCMShareRequest{Ref: ref, Field: []*ocm.UpdateOCMShareRequest_UpdateField{
				{Field: &ocm.UpdateOCMShareRequest_UpdateField_AccessMethods{AccessMethods: share.NewWebDavAccessMethod(rights)}},
			}})
			require.NoError(t, err)
			require.Equal(t, rpc.Code_CODE_OK, updated.GetStatus().GetCode())
			got, err := s.repo.GetShare(ctx, alice, ref)
			require.NoError(t, err)
			require.Equal(t, rights.InitiateFileUpload, got.GetAccessMethods()[0].GetWebdavOptions().GetPermissions().GetInitiateFileUpload())
			removed, err := s.RemoveOCMShare(ctx, &ocm.RemoveOCMShareRequest{Ref: ref})
			require.NoError(t, err)
			require.Equal(t, rpc.Code_CODE_OK, removed.GetStatus().GetCode())

			fill := func(lines []string) (res []string) {
				for _, l := range lines {
					res = append(res, strings.NewReplacer("ID", stored.Id.OpaqueId, "HOST", host, "TOKEN", stored.Token).Replace(l))
				}
				return res
			}
			require.Equal(t, fill(tc.sent), sent)
			require.Equal(t, fill(tc.applied), g.applied)
			if !tc.older {
				require.Equal(t, "folder", utils.ReadPlainFromOpaque(got.GetOpaque(), "resourceType"))
				require.Equal(t, 1, g.statCalls, "only at creation")
			}
		})
	}
}
