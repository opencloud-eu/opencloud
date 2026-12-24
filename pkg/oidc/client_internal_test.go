package oidc

import (
	"encoding/json"
	"testing"
)

func TestStringAsBoolUnmarshalJSON(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    bool
		wantErr bool
	}{
		{name: "json true", input: `{"email_verified":true}`, want: true},
		{name: "json false", input: `{"email_verified":false}`, want: false},
		{name: "string true", input: `{"email_verified":"true"}`, want: true},
		{name: "string false", input: `{"email_verified":"false"}`, want: false},
		{name: "invalid string", input: `{"email_verified":"yes-please"}`, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got userInfoRaw
			err := json.Unmarshal([]byte(tc.input), &got)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Unmarshal(%s) error = %v, wantErr %v", tc.input, err, tc.wantErr)
			}
			if !tc.wantErr && bool(got.EmailVerified) != tc.want {
				t.Fatalf("Unmarshal(%s) got %v, want %v", tc.input, got.EmailVerified, tc.want)
			}
		})
	}
}
