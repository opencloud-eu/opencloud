package backend

import (
	"context"
	"testing"

	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
	"github.com/stretchr/testify/require"
)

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
}
