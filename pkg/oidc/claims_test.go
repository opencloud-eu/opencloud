package oidc_test

import (
	"testing"

	"github.com/opencloud-eu/opencloud/pkg/oidc"
	"github.com/stretchr/testify/require"
)

func TestReadStringClaim(t *testing.T) {
	claims := map[string]any{
		"sub":              "user-123",
		"profile":          map[string]any{"username": "alice"},
		"profile.username": "literal-alice",
		"number":           float64(42),
		"empty":            "",
	}
	tests := []struct {
		name       string
		expression string
		want       string
		wantError  string
	}{
		{name: "plain string", expression: "sub", want: "user-123"},
		{name: "nested string", expression: "profile.username", want: "alice"},
		{name: "quoted literal key", expression: `"profile.username"`, want: "literal-alice"},
		{name: "number", expression: "number", wantError: "not set or empty"},
		{name: "missing claim", expression: "missing", wantError: "not set or empty"},
		{name: "empty string", expression: "empty", wantError: "not set or empty"},
		{name: "invalid expression", expression: "profile.[", wantError: "SyntaxError"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			value, err := oidc.ReadStringClaim(tt.expression, claims)
			if tt.wantError != "" {
				require.ErrorContains(t, err, tt.wantError)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tt.want, value)
		})
	}
}
