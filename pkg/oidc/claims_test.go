package oidc_test

import (
	"testing"

	"github.com/opencloud-eu/opencloud/pkg/oidc"
	"github.com/stretchr/testify/require"
)

func TestReadStringClaim(t *testing.T) {
	claims := map[string]any{
		"sub":                  "user-123",
		"profile":              map[string]any{"username": "alice", "user-name": "hyphen-alice"},
		"identity":             map[string]any{"username": "nested-bob"},
		"identity.username":    "literal-bob",
		"profile.username":     float64(7),
		"li.un":                "dotted-carol",
		"cognito:username":     "colon-dave",
		"https://example.com/": "url-erin",
		"number":               float64(42),
		"empty":                "",
	}
	tests := []struct {
		name      string
		setting   string
		want      string
		wantError string
	}{
		{name: "plain string", setting: "sub", want: "user-123"},
		{name: "nested string", setting: "profile.username", want: "alice"},
		{name: "quoted key", setting: `"li.un"`, want: "dotted-carol"},
		{name: "quoted key with hyphen", setting: `profile."user-name"`, want: "hyphen-alice"},
		{name: "function", setting: "join('-', [sub, profile.username])", want: "user-123-alice"},
		// the claim paths used before JMESPath
		{name: "literal key wins over nested path", setting: "identity.username", want: "literal-bob"},
		{name: "literal key with dot", setting: "li.un", want: "dotted-carol"},
		{name: "escaped dot", setting: `li\.un`, want: "dotted-carol"},
		{name: "unquoted hyphen", setting: "profile.user-name", want: "hyphen-alice"},
		{name: "unquoted colon", setting: "cognito:username", want: "colon-dave"},
		{name: "unquoted URL", setting: "https://example.com/", want: "url-erin"},
		{name: "literal key that is no string does not win", setting: "profile.username", want: "alice"},
		{name: "number", setting: "number", wantError: "not set or empty"},
		{name: "missing claim", setting: "missing", wantError: "not set or empty"},
		{name: "empty string", setting: "empty", wantError: "not set or empty"},
		{name: "neither expression nor path", setting: "profile.[", wantError: "not set or empty"},
		{name: "empty setting", setting: "", wantError: "empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			value, err := oidc.ReadStringClaim(tt.setting, claims)
			if tt.wantError != "" {
				require.ErrorContains(t, err, tt.wantError)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tt.want, value)
		})
	}
}

func TestSearchClaim(t *testing.T) {
	claims := map[string]any{
		"roles":           []any{"a"},
		"resource_access": map[string]any{"opencloud-web": map[string]any{"roles": []any{"web"}}},
		"x-roles":         []any{"x"},
		"tenant":          "school-a",
		"organization": map[string]any{
			"school-a": map[string]any{"resource_access": map[string]any{"opencloud-api": map[string]any{"roles": []any{"admin"}}}},
			"school-b": map[string]any{"resource_access": map[string]any{"opencloud-api": map[string]any{"roles": []any{"user"}}}},
		},
	}
	tests := []struct {
		name    string
		setting string
		want    any
	}{
		{name: "plain", setting: "roles", want: []any{"a"}},
		{name: "legacy path with hyphen", setting: "resource_access.opencloud-web.roles", want: []any{"web"}},
		{name: "quoted path with hyphen", setting: `resource_access."opencloud-web".roles`, want: []any{"web"}},
		{name: "literal key with hyphen", setting: "x-roles", want: []any{"x"}},
		{name: "roles of the tenant", setting: `items(organization)[?[0] == $.tenant] | [0][1].resource_access."opencloud-api".roles`, want: []any{"admin"}},
		{name: "missing", setting: "resource_access.other.roles", want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			value, err := oidc.SearchClaim(tt.setting, claims)
			require.NoError(t, err)
			require.Equal(t, tt.want, value)
		})
	}

	_, err := oidc.SearchClaim("keys(roles)", claims)
	require.Error(t, err, "a runtime error of the expression must be returned")
}

func TestClaimExpression(t *testing.T) {
	tests := []struct {
		setting    string
		expression string
		legacy     bool
	}{
		{setting: "roles", expression: "roles"},
		{setting: "realm_access.roles", expression: "realm_access.roles"},
		{setting: `"sub.roles"`, expression: `"sub.roles"`},
		{setting: `resource_access."opencloud-web".roles`, expression: `resource_access."opencloud-web".roles`},
		{setting: `items(organization)[?[0] == 'school-a'] | [0][1].roles`, expression: `items(organization)[?[0] == 'school-a'] | [0][1].roles`},
		{setting: "roles[-1]", expression: "roles[-1]"},
		{setting: "x-roles", expression: `"x-roles"`, legacy: true},
		{setting: "resource_access.opencloud-web.roles", expression: `"resource_access"."opencloud-web"."roles"`, legacy: true},
		{setting: `sub\.roles`, expression: `"sub.roles"`, legacy: true},
		{setting: "cognito:groups", expression: `"cognito:groups"`, legacy: true},
		{setting: "https://example.com/roles", expression: `"https://example"."com/roles"`, legacy: true},
		{setting: "-value", expression: `"-value"`, legacy: true},
		{setting: `say "hi"`, expression: `"say \"hi\""`, legacy: true},
	}
	for _, tt := range tests {
		t.Run(tt.setting, func(t *testing.T) {
			expression, legacy, err := oidc.ClaimExpression(tt.setting)
			require.NoError(t, err)
			require.Equal(t, tt.expression, expression)
			require.Equal(t, tt.legacy, legacy)
		})
	}

	_, _, err := oidc.ClaimExpression("")
	require.Error(t, err)
}

func TestEvaluateClaimRecoversFromPanics(t *testing.T) {
	// find_first slices the claim value with the offsets without checking them
	_, err := oidc.EvaluateClaim("find_first(sub, 'x', `10`)", map[string]any{"sub": "abc"})
	require.ErrorContains(t, err, "evaluating the claim setting")
}
