package backend

import (
	"context"
	"errors"
	"testing"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	cs3 "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
)

func TestSyncGroupMemberships(t *testing.T) {
	errAuthenticate := errors.New("gateway reached")

	tests := []struct {
		name          string
		claimName     string
		claims        map[string]any
		expectSyncing bool
	}{
		{name: "claim name not configured", claimName: "", claims: map[string]any{"groups": []any{"admins"}}},
		{name: "claim absent", claimName: "groups", claims: map[string]any{"sub": "alice"}, expectSyncing: true},
		{name: "claim empty", claimName: "groups", claims: map[string]any{"groups": []any{}}, expectSyncing: true},
		{name: "claim with groups", claimName: "groups", claims: map[string]any{"groups": []any{"admins"}}, expectSyncing: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gatewayClient := cs3mocks.NewGatewayAPIClient(t)
			if tt.expectSyncing {
				// the sync starts by fetching a service user token, failing it ends the sync before any membership change
				gatewayClient.On("Authenticate", mock.Anything, mock.Anything).Return(nil, errAuthenticate).Once()
			}

			pool.RemoveSelector("GatewaySelector" + "eu.opencloud.api.gateway")
			b := NewCS3UserBackend(
				WithLogger(log.NopLogger()),
				WithRevaGatewaySelector(pool.GetSelector[gateway.GatewayAPIClient](
					"GatewaySelector",
					"eu.opencloud.api.gateway",
					func(cc grpc.ClientConnInterface) gateway.GatewayAPIClient {
						return gatewayClient
					},
				)),
				WithAutoProvisionClaims(config.AutoProvisionClaims{Groups: tt.claimName}),
			)

			err := b.SyncGroupMemberships(context.Background(), &cs3.User{Id: &cs3.UserId{OpaqueId: "alice-id"}}, tt.claims)
			switch {
			case tt.expectSyncing && !errors.Is(err, errAuthenticate):
				t.Fatalf("expected the sync to reach the gateway, got %v", err)
			case !tt.expectSyncing && err != nil:
				t.Fatalf("expected the sync to be skipped, got %v", err)
			}
		})
	}
}

func TestLibregraphUserFromClaimExpressions(t *testing.T) {
	backend := cs3backend{Options: Options{autoProvisionClaims: config.AutoProvisionClaims{
		Username:    `profile."user-name"`,
		DisplayName: `join(' ', [profile.first, profile.last])`,
		Email:       `"profile.email"`,
	}}}
	claims := map[string]any{
		"profile":       map[string]any{"user-name": "alovelace", "first": "Ada", "last": "Lovelace"},
		"profile.email": "ada@example.test",
		"iss":           "https://idp.example.test",
		"sub":           "user-123",
	}

	user, err := backend.libregraphUserFromClaims(claims)
	require.NoError(t, err)
	require.Equal(t, "alovelace", user.GetOnPremisesSamAccountName())
	require.Equal(t, "Ada Lovelace", user.GetDisplayName())
	require.Equal(t, "ada@example.test", user.GetMail())
	require.Len(t, user.Identities, 1)
	require.Equal(t, "user-123", user.Identities[0].GetIssuerAssignedId())

	delete(claims, "profile.email")
	user, err = backend.libregraphUserFromClaims(claims)
	require.NoError(t, err)
	require.False(t, user.HasMail())

	backend.autoProvisionClaims.Username = "profile.missing"
	_, err = backend.libregraphUserFromClaims(claims)
	require.ErrorContains(t, err, "username")
}

func TestGroupsFromClaimExpression(t *testing.T) {
	backend := cs3backend{Options: Options{autoProvisionClaims: config.AutoProvisionClaims{
		Groups: `organization."user-groups"[].name`,
	}}}
	claims := map[string]any{
		"organization": map[string]any{"user-groups": []any{
			map[string]any{"name": "staff"},
			map[string]any{"name": "research"},
			map[string]any{"name": "staff"},
			map[string]any{"name": false},
		}},
	}

	groups, err := backend.groupsFromClaims(claims)
	require.NoError(t, err)
	require.Equal(t, map[string]struct{}{"staff": {}, "research": {}}, groups)

	groups, err = backend.groupsFromClaims(nil)
	require.NoError(t, err)
	require.Empty(t, groups)

	// An evaluation error must end the sync before it uses the gateway.
	backend.autoProvisionClaims.Groups = `keys(organization."user-groups")`
	require.ErrorContains(t, backend.SyncGroupMemberships(context.Background(), nil, claims), "evaluating autoprovisioning claim expression")

	// The groups setting used to be a claim name. A claim with a dot in its name must still be found,
	// otherwise the sync would remove the user from all groups.
	backend.autoProvisionClaims.Groups = "org.groups"
	groups, err = backend.groupsFromClaims(map[string]any{"org.groups": []any{"staff"}})
	require.NoError(t, err)
	require.Equal(t, map[string]struct{}{"staff": {}}, groups)
}
