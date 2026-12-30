package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userv1beta1 "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	collaboration "github.com/cs3org/go-cs3apis/cs3/sharing/collaboration/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/pkg/oidc"
	"github.com/opencloud-eu/opencloud/reva/pkg/conversions"
	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
)

const (
	smUserID    = "user-1"
	smClaimName = "entitlements"
)

var smConfig = config.ClaimSpaceManagement{
	Enabled: true,
	Claim:   smClaimName,
	Regexp:  "^spaces:([a-z0-9-]+):([a-z]+)$",
}

var smOK = &rpc.Status{Code: rpc.Code_CODE_OK}

func smPerms(role string) *provider.ResourcePermissions {
	return conversions.RoleFromName(role).CS3ResourcePermissions()
}

func smSpace(id string, grants map[string]*provider.ResourcePermissions) *provider.StorageSpace {
	root := &provider.ResourceId{StorageId: "storage", SpaceId: id, OpaqueId: id}
	return &provider.StorageSpace{
		Id:        &provider.StorageSpaceId{OpaqueId: id},
		Root:      root,
		RootInfo:  &provider.ResourceInfo{Id: root},
		SpaceType: "project",
		Opaque:    utils.AppendJSONToOpaque(nil, "grants", grants),
	}
}

func smClaims(entitlements ...string) map[string]any {
	values := make([]any, 0, len(entitlements))
	for _, e := range entitlements {
		values = append(values, e)
	}
	return map[string]any{smClaimName: values}
}

func smRequest(userID string, claims map[string]any) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	ctx := r.Context()
	if userID != "" {
		ctx = revactx.ContextSetUser(ctx, &userv1beta1.User{Id: &userv1beta1.UserId{OpaqueId: userID}})
	}
	if claims != nil {
		ctx = oidc.NewContext(ctx, claims)
	}
	return r.WithContext(ctx)
}

func smGateway(t *testing.T) *cs3mocks.GatewayAPIClient {
	t.Helper()
	gwc := cs3mocks.NewGatewayAPIClient(t)
	selectorName := "SpaceManagerSelector" + t.Name()
	_ = pool.GetSelector[gateway.GatewayAPIClient](
		selectorName,
		"eu.opencloud.api.gateway",
		func(cc grpc.ClientConnInterface) gateway.GatewayAPIClient {
			return gwc
		},
	)
	t.Cleanup(func() { pool.RemoveSelector(selectorName + "eu.opencloud.api.gateway") })
	return gwc
}

func smExpectAuthenticate(gwc *cs3mocks.GatewayAPIClient) {
	gwc.On("Authenticate", mock.Anything, mock.Anything).
		Return(&gateway.AuthenticateResponse{Status: smOK, Token: "service-token"}, nil)
}

func smExpectListSpaces(gwc *cs3mocks.GatewayAPIClient, spaces ...*provider.StorageSpace) *mock.Call {
	return gwc.On("ListStorageSpaces", mock.Anything, mock.Anything).
		Return(&provider.ListStorageSpacesResponse{Status: smOK, StorageSpaces: spaces}, nil)
}

func smHandler(t *testing.T, cfg config.ClaimSpaceManagement) (http.Handler, *atomic.Int32) {
	t.Helper()
	selectorName := "SpaceManagerSelector" + t.Name()
	calls := &atomic.Int32{}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) })
	mw, err := SpaceManager(
		cfg,
		Logger(log.NopLogger()),
		WithRevaGatewaySelector(pool.GetSelector[gateway.GatewayAPIClient](selectorName, "eu.opencloud.api.gateway", nil)),
		ServiceAccount(config.ServiceAccount{ServiceAccountID: "service-account", ServiceAccountSecret: "secret"}),
	)
	require.NoError(t, err)
	return mw(next), calls
}

func TestSpaceManagerSkipsReconciliation(t *testing.T) {
	for _, tt := range []struct {
		name      string
		cfg       config.ClaimSpaceManagement
		userID    string
		claims    map[string]any
		basicAuth bool
	}{
		{name: "disabled", cfg: config.ClaimSpaceManagement{}, userID: smUserID, claims: smClaims("spaces:a:manager")},
		{name: "no user", cfg: smConfig, claims: smClaims("spaces:a:manager")},
		{name: "no OIDC claims", cfg: smConfig, userID: smUserID},
		{name: "basic auth", cfg: smConfig, userID: smUserID, claims: map[string]any{oidc.PreferredUsername: "einstein"}, basicAuth: true},
		{name: "claim is a number", cfg: smConfig, userID: smUserID, claims: map[string]any{smClaimName: 42.0}},
		{name: "claim is an object", cfg: smConfig, userID: smUserID, claims: map[string]any{smClaimName: map[string]any{"a": "manager"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			smGateway(t)
			h, calls := smHandler(t, tt.cfg)
			req := smRequest(tt.userID, tt.claims)
			if tt.basicAuth {
				req = req.WithContext(context.WithValue(req.Context(), basicAuthKey{}, true))
			}
			h.ServeHTTP(httptest.NewRecorder(), req)
			assert.EqualValues(t, 1, calls.Load())
		})
	}
}

func TestSpaceManagerReconciles(t *testing.T) {
	isCreate := func(spaceID, role string) any {
		return mock.MatchedBy(func(r *collaboration.CreateShareRequest) bool {
			return r.GetResourceInfo().GetId().GetOpaqueId() == spaceID &&
				r.GetGrant().GetGrantee().GetUserId().GetOpaqueId() == smUserID &&
				permissionsEqual(r.GetGrant().GetPermissions().GetPermissions(), smPerms(role))
		})
	}
	isRemove := func(spaceID string) any {
		return mock.MatchedBy(func(r *collaboration.RemoveShareRequest) bool {
			return r.GetRef().GetKey().GetResourceId().GetOpaqueId() == spaceID &&
				r.GetRef().GetKey().GetGrantee().GetUserId().GetOpaqueId() == smUserID
		})
	}
	isUpdate := func(spaceID, role string) any {
		return mock.MatchedBy(func(r *collaboration.UpdateShareRequest) bool {
			return r.GetShare().GetResourceId().GetOpaqueId() == spaceID &&
				r.GetShare().GetGrantee().GetUserId().GetOpaqueId() == smUserID &&
				permissionsEqual(r.GetShare().GetPermissions().GetPermissions(), smPerms(role))
		})
	}

	for _, tt := range []struct {
		name   string
		spaces []*provider.StorageSpace
		claims map[string]any
		expect func(gwc *cs3mocks.GatewayAPIClient)
	}{
		{
			name:   "adds the user to a claimed space",
			spaces: []*provider.StorageSpace{smSpace("a", map[string]*provider.ResourcePermissions{})},
			claims: smClaims("spaces:a:spaceeditor"),
			expect: func(gwc *cs3mocks.GatewayAPIClient) {
				gwc.On("CreateShare", mock.Anything, isCreate("a", conversions.RoleSpaceEditor)).
					Return(&collaboration.CreateShareResponse{Status: smOK}, nil).Once()
			},
		},
		{
			name:   "removes the user from a space without claim",
			spaces: []*provider.StorageSpace{smSpace("a", map[string]*provider.ResourcePermissions{smUserID: smPerms(conversions.RoleSpaceViewer)})},
			claims: smClaims(),
			expect: func(gwc *cs3mocks.GatewayAPIClient) {
				gwc.On("RemoveShare", mock.Anything, isRemove("a")).
					Return(&collaboration.RemoveShareResponse{Status: smOK}, nil).Once()
			},
		},
		{
			name:   "updates the role of the user",
			spaces: []*provider.StorageSpace{smSpace("a", map[string]*provider.ResourcePermissions{smUserID: smPerms(conversions.RoleSpaceViewer)})},
			claims: smClaims("spaces:a:manager"),
			expect: func(gwc *cs3mocks.GatewayAPIClient) {
				gwc.On("UpdateShare", mock.Anything, isUpdate("a", conversions.RoleManager)).
					Return(&collaboration.UpdateShareResponse{Status: smOK}, nil).Once()
			},
		},
		{
			name:   "leaves a matching membership alone",
			spaces: []*provider.StorageSpace{smSpace("a", map[string]*provider.ResourcePermissions{smUserID: smPerms(conversions.RoleSpaceEditor)})},
			claims: smClaims("spaces:a:spaceeditor"),
		},
		{
			name:   "leaves memberships of other users alone",
			spaces: []*provider.StorageSpace{smSpace("a", map[string]*provider.ResourcePermissions{"other-user": smPerms(conversions.RoleManager)})},
			claims: smClaims(),
		},
		{
			name:   "chooses the highest role for several claims on one space",
			spaces: []*provider.StorageSpace{smSpace("a", map[string]*provider.ResourcePermissions{})},
			claims: smClaims("spaces:a:spaceviewer", "spaces:a:manager", "spaces:a:spaceeditor"),
			expect: func(gwc *cs3mocks.GatewayAPIClient) {
				gwc.On("CreateShare", mock.Anything, isCreate("a", conversions.RoleManager)).
					Return(&collaboration.CreateShareResponse{Status: smOK}, nil).Once()
			},
		},
		{
			name:   "ignores entitlements that do not match the regexp",
			spaces: []*provider.StorageSpace{smSpace("a", map[string]*provider.ResourcePermissions{})},
			claims: smClaims("something:else", "spaces:a"),
		},
		{
			name: "a missing claim removes the user",
			spaces: []*provider.StorageSpace{
				smSpace("a", map[string]*provider.ResourcePermissions{smUserID: smPerms(conversions.RoleSpaceViewer)}),
				smSpace("b", map[string]*provider.ResourcePermissions{}),
			},
			claims: map[string]any{oidc.Iss: "https://idp.example.com", "preferred_username": "einstein"},
			expect: func(gwc *cs3mocks.GatewayAPIClient) {
				gwc.On("RemoveShare", mock.Anything, isRemove("a")).
					Return(&collaboration.RemoveShareResponse{Status: smOK}, nil).Once()
			},
		},
		{
			name:   "accepts a single string as claim",
			spaces: []*provider.StorageSpace{smSpace("a", map[string]*provider.ResourcePermissions{})},
			claims: map[string]any{smClaimName: "spaces:a:spaceeditor"},
			expect: func(gwc *cs3mocks.GatewayAPIClient) {
				gwc.On("CreateShare", mock.Anything, isCreate("a", conversions.RoleSpaceEditor)).
					Return(&collaboration.CreateShareResponse{Status: smOK}, nil).Once()
			},
		},
		{
			name: "handles several spaces at once",
			spaces: []*provider.StorageSpace{
				smSpace("a", map[string]*provider.ResourcePermissions{}),
				smSpace("b", map[string]*provider.ResourcePermissions{smUserID: smPerms(conversions.RoleSpaceViewer)}),
				smSpace("c", map[string]*provider.ResourcePermissions{smUserID: smPerms(conversions.RoleSpaceViewer)}),
			},
			claims: smClaims("spaces:a:spaceviewer", "spaces:c:spaceeditor"),
			expect: func(gwc *cs3mocks.GatewayAPIClient) {
				gwc.On("CreateShare", mock.Anything, isCreate("a", conversions.RoleSpaceViewer)).
					Return(&collaboration.CreateShareResponse{Status: smOK}, nil).Once()
				gwc.On("RemoveShare", mock.Anything, isRemove("b")).
					Return(&collaboration.RemoveShareResponse{Status: smOK}, nil).Once()
				gwc.On("UpdateShare", mock.Anything, isUpdate("c", conversions.RoleSpaceEditor)).
					Return(&collaboration.UpdateShareResponse{Status: smOK}, nil).Once()
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gwc := smGateway(t)
			smExpectAuthenticate(gwc)
			smExpectListSpaces(gwc, tt.spaces...).Once()
			if tt.expect != nil {
				tt.expect(gwc)
			}
			h, calls := smHandler(t, smConfig)
			h.ServeHTTP(httptest.NewRecorder(), smRequest(smUserID, tt.claims))
			assert.EqualValues(t, 1, calls.Load())
		})
	}
}

func TestSpaceManagerCachesReconciliation(t *testing.T) {
	gwc := smGateway(t)
	smExpectAuthenticate(gwc)
	smExpectListSpaces(gwc, smSpace("a", map[string]*provider.ResourcePermissions{smUserID: smPerms(conversions.RoleSpaceViewer)})).Twice()
	gwc.On("UpdateShare", mock.Anything, mock.Anything).
		Return(&collaboration.UpdateShareResponse{Status: smOK}, nil).Once()

	h, calls := smHandler(t, smConfig)
	h.ServeHTTP(httptest.NewRecorder(), smRequest(smUserID, smClaims("spaces:a:spaceviewer")))
	h.ServeHTTP(httptest.NewRecorder(), smRequest(smUserID, smClaims("spaces:a:spaceviewer")))
	h.ServeHTTP(httptest.NewRecorder(), smRequest(smUserID, smClaims("spaces:a:manager")))
	assert.EqualValues(t, 3, calls.Load())
}

func TestSpaceManagerRetriesAfterFailure(t *testing.T) {
	for _, tt := range []struct {
		name string
		fail func(gwc *cs3mocks.GatewayAPIClient)
	}{
		{
			name: "grpc error",
			fail: func(gwc *cs3mocks.GatewayAPIClient) {
				gwc.On("CreateShare", mock.Anything, mock.Anything).Return(nil, errors.New("unavailable")).Once()
			},
		},
		{
			name: "status code",
			fail: func(gwc *cs3mocks.GatewayAPIClient) {
				gwc.On("CreateShare", mock.Anything, mock.Anything).
					Return(&collaboration.CreateShareResponse{Status: &rpc.Status{Code: rpc.Code_CODE_INTERNAL}}, nil).Once()
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gwc := smGateway(t)
			smExpectAuthenticate(gwc)
			smExpectListSpaces(gwc, smSpace("a", map[string]*provider.ResourcePermissions{})).Twice()
			tt.fail(gwc)
			gwc.On("CreateShare", mock.Anything, mock.Anything).
				Return(&collaboration.CreateShareResponse{Status: smOK}, nil).Once()

			h, calls := smHandler(t, smConfig)
			for range 3 {
				h.ServeHTTP(httptest.NewRecorder(), smRequest(smUserID, smClaims("spaces:a:spaceeditor")))
			}
			assert.EqualValues(t, 3, calls.Load())
		})
	}
}

func TestSpaceManagerRetriesUnreadableGrants(t *testing.T) {
	broken := smSpace("a", nil)
	broken.Opaque.Map["grants"].Value = []byte("{")

	gwc := smGateway(t)
	smExpectAuthenticate(gwc)
	smExpectListSpaces(gwc, broken).Twice()

	h, calls := smHandler(t, smConfig)
	for range 2 {
		h.ServeHTTP(httptest.NewRecorder(), smRequest(smUserID, smClaims("spaces:a:spaceeditor")))
	}
	assert.EqualValues(t, 2, calls.Load())
}

func TestChooseRole(t *testing.T) {
	for _, tt := range []struct{ name, a, b, want string }{
		{"superset wins", conversions.RoleManager, conversions.RoleSpaceViewer, conversions.RoleManager},
		{"only one role", "", conversions.RoleSpaceViewer, conversions.RoleSpaceViewer},
		{"unknown role loses", "nope", conversions.RoleSpaceViewer, conversions.RoleSpaceViewer},
		{"neither contains the other", conversions.RoleUploader, conversions.RoleSpaceViewer, conversions.RoleSpaceViewer},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, chooseRole(tt.a, tt.b))
			assert.Equal(t, tt.want, chooseRole(tt.b, tt.a))
		})
	}
}

func TestSpaceManagerCoalescesConcurrentRequests(t *testing.T) {
	gwc := smGateway(t)
	smExpectAuthenticate(gwc)
	release := make(chan struct{})
	smExpectListSpaces(gwc, smSpace("a", map[string]*provider.ResourcePermissions{})).
		Run(func(mock.Arguments) { <-release }).Once()
	gwc.On("CreateShare", mock.Anything, mock.Anything).
		Return(&collaboration.CreateShareResponse{Status: smOK}, nil).Once()

	h, calls := smHandler(t, smConfig)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			h.ServeHTTP(httptest.NewRecorder(), smRequest(smUserID, smClaims("spaces:a:spaceeditor")))
		})
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	assert.EqualValues(t, 10, calls.Load())
}

func TestAssignmentsState(t *testing.T) {
	a := assignmentsState(map[string]string{"b": "manager", "a": "spaceviewer"})
	b := assignmentsState(map[string]string{"a": "spaceviewer", "b": "manager"})
	assert.Equal(t, a, b)
	assert.NotEqual(t, a, assignmentsState(map[string]string{"a": "spaceviewer", "b": "spaceeditor"}))
	assert.Empty(t, assignmentsState(map[string]string{}))
}

func TestSpaceManagerClaimExpression(t *testing.T) {
	nested := map[string]any{"org": map[string]any{"space-roles": []any{"spaces:a:spaceeditor"}}}
	for _, tt := range []struct {
		name  string
		claim string
	}{
		{name: "JMESPath expression", claim: `org."space-roles"`},
		{name: "claim path of earlier releases", claim: "org.space-roles"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gwc := smGateway(t)
			smExpectAuthenticate(gwc)
			smExpectListSpaces(gwc, smSpace("a", map[string]*provider.ResourcePermissions{smUserID: smPerms(conversions.RoleSpaceEditor)})).Once()

			cfg := smConfig
			cfg.Claim = tt.claim
			h, calls := smHandler(t, cfg)
			h.ServeHTTP(httptest.NewRecorder(), smRequest(smUserID, nested))
			assert.EqualValues(t, 1, calls.Load())
		})
	}
}

func TestSpaceManagerSkipsFailingClaimExpression(t *testing.T) {
	// any call to the gateway fails the test
	smGateway(t)
	cfg := smConfig
	cfg.Claim = "keys(" + smClaimName + ")"
	h, calls := smHandler(t, cfg)
	h.ServeHTTP(httptest.NewRecorder(), smRequest(smUserID, smClaims("spaces:a:manager")))
	assert.EqualValues(t, 1, calls.Load())
}
