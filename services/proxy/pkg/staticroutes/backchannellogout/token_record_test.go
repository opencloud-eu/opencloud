package backchannellogout

import (
	"encoding/json"
	"testing"

	"github.com/opencloud-eu/opencloud/pkg/oidc"
	"github.com/stretchr/testify/require"
	"github.com/vmihailenco/msgpack/v5"
)

// The proxy caches the claims of a token as a msgpack encoded TokenRecord. The claim settings must
// select the same values from the cached claims as from the token, which needs nested objects to
// come back as map[string]any: JMESPath does not look into map[any]any.
func TestClaimSettingsOnCachedClaims(t *testing.T) {
	claims := map[string]any{}
	require.NoError(t, json.Unmarshal([]byte(`{
		"sub": "user-123",
		"identity": {"username": "alice"},
		"resource_access": {"opencloud-web": {"roles": ["web"]}},
		"tenant": "school-a",
		"organization": {
			"school-a": {
				"groups": ["/staff", "/research"],
				"resource_access": {"opencloud-api": {"roles": ["admin"]}}
			}
		}
	}`), &claims))

	data, err := msgpack.Marshal(TokenRecord{Claims: claims, Subject: "user-123"})
	require.NoError(t, err)
	var cached TokenRecord
	require.NoError(t, msgpack.Unmarshal(data, &cached))

	require.IsType(t, map[string]any{}, cached.Claims["identity"])

	stringClaims := map[string]string{
		"sub":               "user-123",
		"identity.username": "alice",
		"tenant":            "school-a",
	}
	for setting, want := range stringClaims {
		value, err := oidc.ReadStringClaim(setting, cached.Claims)
		require.NoError(t, err, setting)
		require.Equal(t, want, value, setting)
	}

	values := map[string]any{
		`resource_access."opencloud-web".roles`:                                                []any{"web"},
		"resource_access.opencloud-web.roles":                                                  []any{"web"},
		`items(organization)[?[0] == $.tenant] | [0][1].resource_access."opencloud-api".roles`: []any{"admin"},
		"organization.*.groups[]":                                                              []any{"/staff", "/research"},
	}
	for setting, want := range values {
		value, err := oidc.SearchClaim(setting, cached.Claims)
		require.NoError(t, err, setting)
		require.Equal(t, want, value, setting)
	}
}
