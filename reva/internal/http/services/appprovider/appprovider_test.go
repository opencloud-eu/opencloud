// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package appprovider

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	appproviderpb "github.com/cs3org/go-cs3apis/cs3/app/provider/v1beta1"
	appregistry "github.com/cs3org/go-cs3apis/cs3/app/registry/v1beta1"
	authpb "github.com/cs3org/go-cs3apis/cs3/auth/provider/v1beta1"
	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
)

type gatewayServer struct {
	gateway.UnimplementedGatewayAPIServer

	defaultApp string
	providers  []*appregistry.ProviderInfo
	// processing marks the file as in processing
	processing bool
	// tooEarly makes OpenInApp refuse the file like an app that can't open a file in processing
	tooEarly bool

	mu        sync.Mutex
	openedApp string
	viewMode  gateway.OpenInAppRequest_ViewMode
}

func (g *gatewayServer) Stat(ctx context.Context, _ *provider.StatRequest) (*provider.StatResponse, error) {
	info := &provider.ResourceInfo{
		Type: provider.ResourceType_RESOURCE_TYPE_FILE,
		Path: "/report.odt",
		PermissionSet: &provider.ResourcePermissions{
			InitiateFileDownload: true,
			InitiateFileUpload:   true,
		},
	}
	if g.processing {
		info.Opaque = utils.AppendPlainToOpaque(nil, "status", "processing")
	}
	return &provider.StatResponse{Status: status.NewOK(ctx), Info: info}, nil
}

func (g *gatewayServer) GetDefaultAppProviderForMimeType(ctx context.Context, _ *appregistry.GetDefaultAppProviderForMimeTypeRequest) (*appregistry.GetDefaultAppProviderForMimeTypeResponse, error) {
	if g.defaultApp == "" {
		return &appregistry.GetDefaultAppProviderForMimeTypeResponse{Status: status.NewNotFound(ctx, "no default app")}, nil
	}
	return &appregistry.GetDefaultAppProviderForMimeTypeResponse{
		Status:   status.NewOK(ctx),
		Provider: &appregistry.ProviderInfo{Name: g.defaultApp},
	}, nil
}

func (g *gatewayServer) GetAppProviders(ctx context.Context, _ *appregistry.GetAppProvidersRequest) (*appregistry.GetAppProvidersResponse, error) {
	return &appregistry.GetAppProvidersResponse{Status: status.NewOK(ctx), Providers: g.providers}, nil
}

func (g *gatewayServer) OpenInApp(ctx context.Context, req *gateway.OpenInAppRequest) (*appproviderpb.OpenInAppResponse, error) {
	g.mu.Lock()
	g.openedApp = req.GetApp()
	g.viewMode = req.GetViewMode()
	g.mu.Unlock()

	if g.tooEarly {
		return &appproviderpb.OpenInAppResponse{Status: status.NewTooEarly(ctx, "the file is in processing")}, nil
	}
	return &appproviderpb.OpenInAppResponse{
		Status: status.NewOK(ctx),
		AppUrl: &appproviderpb.OpenInAppURL{AppUrl: "https://app.example.com/edit"},
	}, nil
}

func startGateway(t *testing.T, gw *gatewayServer) string {
	t.Helper()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	srv := grpc.NewServer()
	gateway.RegisterGatewayAPIServer(srv, gw)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	return "dns:///" + lis.Addr().String()
}

func TestOpenWithWebAppFallback(t *testing.T) {
	cases := []struct {
		name       string
		appName    string
		defaultApp string
		providers  []*appregistry.ProviderInfo
		wantStatus int
		wantApp    string
		wantCode   appErrorCode
	}{
		{
			name:       "requested app is used",
			appName:    "OnlyOffice",
			defaultApp: "Collabora",
			providers:  []*appregistry.ProviderInfo{{Name: "Collabora"}},
			wantStatus: http.StatusOK,
			wantApp:    "OnlyOffice",
		},
		{
			name:       "no app takes the default app of the mime type",
			defaultApp: "OnlyOffice",
			providers:  []*appregistry.ProviderInfo{{Name: "Collabora"}, {Name: "OnlyOffice"}},
			wantStatus: http.StatusOK,
			wantApp:    "OnlyOffice",
		},
		{
			name:       "no app and no default sorts the providers by name",
			providers:  []*appregistry.ProviderInfo{{Name: "OnlyOffice"}, {Name: "Collabora"}},
			wantStatus: http.StatusOK,
			wantApp:    "Collabora",
		},
		{
			name: "no app and no default prefers the lower priority over the name",
			providers: []*appregistry.ProviderInfo{
				{Name: "Collabora", Opaque: utils.AppendPlainToOpaque(nil, "priority", "10")},
				{Name: "OnlyOffice", Opaque: utils.AppendPlainToOpaque(nil, "priority", "5")},
			},
			wantStatus: http.StatusOK,
			wantApp:    "OnlyOffice",
		},
		{
			name:       "no app, no default and no provider is not found",
			wantStatus: http.StatusNotFound,
			wantCode:   appErrorProviderNotFound,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gw := &gatewayServer{defaultApp: tc.defaultApp, providers: tc.providers}
			logger := zerolog.Nop()
			s, err := New(map[string]interface{}{
				"gatewaysvc": startGateway(t, gw),
				"webbaseuri": "https://cloud.example.com/external",
				"web": map[string]interface{}{
					"urlparamsmapping": map[string]string{"fileId": "fileid", "app": "appname"},
				},
			}, &logger)
			require.NoError(t, err)

			form := url.Values{"file_id": {"storage$space!node"}}
			if tc.appName != "" {
				form.Set("app_name", tc.appName)
			}
			req := httptest.NewRequest(http.MethodPost, "/open-with-web?"+form.Encode(), nil)
			rec := httptest.NewRecorder()
			s.Handler().ServeHTTP(rec, req)

			require.Equal(t, tc.wantStatus, rec.Code, rec.Body.String())

			if tc.wantCode != "" {
				var appErr appError
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &appErr))
				require.Equal(t, tc.wantCode, appErr.Code)
				return
			}

			gw.mu.Lock()
			require.Equal(t, tc.wantApp, gw.openedApp)
			gw.mu.Unlock()

			require.Contains(t, rec.Body.String(), "&")
			require.NotContains(t, rec.Body.String(), "\\u0026")
			var res openInWebResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &res))
			u, err := url.Parse(res.URI)
			require.NoError(t, err)
			require.Equal(t, tc.wantApp, u.Query().Get("app"))
		})
	}
}

func TestOpenFileInProcessing(t *testing.T) {
	cases := []struct {
		name         string
		processing   bool
		viewMode     string
		publicRole   authpb.Role
		wantViewMode gateway.OpenInAppRequest_ViewMode
	}{
		{
			name:         "a file in processing is opened read-only instead of for editing",
			processing:   true,
			viewMode:     "write",
			wantViewMode: gateway.OpenInAppRequest_VIEW_MODE_READ_ONLY,
		},
		{
			name:         "a file in processing is opened read-only for a user who may edit it",
			processing:   true,
			wantViewMode: gateway.OpenInAppRequest_VIEW_MODE_READ_ONLY,
		},
		{
			name:         "a file in processing keeps the secure view",
			processing:   true,
			viewMode:     "view",
			wantViewMode: gateway.OpenInAppRequest_VIEW_MODE_VIEW_ONLY,
		},
		{
			name:         "a file in processing is opened read-only for the editor of a public link",
			processing:   true,
			publicRole:   authpb.Role_ROLE_EDITOR,
			wantViewMode: gateway.OpenInAppRequest_VIEW_MODE_READ_ONLY,
		},
		{
			name:         "a processed file is opened for editing",
			viewMode:     "write",
			wantViewMode: gateway.OpenInAppRequest_VIEW_MODE_READ_WRITE,
		},
		{
			name:         "a processed file is opened for editing by the editor of a public link",
			publicRole:   authpb.Role_ROLE_EDITOR,
			wantViewMode: gateway.OpenInAppRequest_VIEW_MODE_READ_WRITE,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gw := &gatewayServer{defaultApp: "Collabora", processing: tc.processing}
			logger := zerolog.Nop()
			s, err := New(map[string]interface{}{"gatewaysvc": startGateway(t, gw)}, &logger)
			require.NoError(t, err)

			form := url.Values{"file_id": {"storage$space!node"}}
			if tc.viewMode != "" {
				form.Set("view_mode", tc.viewMode)
			}
			req := httptest.NewRequest(http.MethodPost, "/open?"+form.Encode(), nil)
			if tc.publicRole != authpb.Role_ROLE_INVALID {
				scopes := map[string]*authpb.Scope{"publicshare:link": {Role: tc.publicRole}}
				req = req.WithContext(ctxpkg.ContextSetScopes(req.Context(), scopes))
			}
			rec := httptest.NewRecorder()
			s.Handler().ServeHTTP(rec, req)

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			gw.mu.Lock()
			defer gw.mu.Unlock()
			require.Equal(t, tc.wantViewMode, gw.viewMode)
		})
	}
}

func TestOpenFileInProcessingRefusedByTheApp(t *testing.T) {
	gw := &gatewayServer{defaultApp: "OnlyOffice", processing: true, tooEarly: true}
	logger := zerolog.Nop()
	s, err := New(map[string]interface{}{"gatewaysvc": startGateway(t, gw)}, &logger)
	require.NoError(t, err)

	form := url.Values{"file_id": {"storage$space!node"}}
	req := httptest.NewRequest(http.MethodPost, "/open?"+form.Encode(), nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)

	require.Equal(t, http.StatusTooEarly, rec.Code, rec.Body.String())
	var appErr appError
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &appErr))
	require.Equal(t, appErrorTooEarly, appErr.Code)
	require.Equal(t, "The requested file is not yet available, please try again later", appErr.Message)
}
