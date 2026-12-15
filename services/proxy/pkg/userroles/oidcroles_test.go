package userroles

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	cs3 "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config/defaults"
)

func TestExtractRolesArray(t *testing.T) {
	byt := []byte(`{"roles":["a","b"]}`)

	claims := map[string]any{}
	err := json.Unmarshal(byt, &claims)
	if err != nil {
		t.Fatal(err)
	}

	roles, err := extractRoles("roles", claims)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := roles["a"]; !ok {
		t.Fatal("must contain 'a'")
	}
	if _, ok := roles["b"]; !ok {
		t.Fatal("must contain 'b'")
	}
}

func TestExtractRolesString(t *testing.T) {
	byt := []byte(`{"roles":"a"}`)

	claims := map[string]any{}
	err := json.Unmarshal(byt, &claims)
	if err != nil {
		t.Fatal(err)
	}

	roles, err := extractRoles("roles", claims)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := roles["a"]; !ok {
		t.Fatal("must contain 'a'")
	}
}

func TestExtractRolesPathArray(t *testing.T) {
	byt := []byte(`{"sub":{"roles":["a","b"]}}`)

	claims := map[string]any{}
	err := json.Unmarshal(byt, &claims)
	if err != nil {
		t.Fatal(err)
	}

	roles, err := extractRoles("sub.roles", claims)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := roles["a"]; !ok {
		t.Fatal("must contain 'a'")
	}
	if _, ok := roles["b"]; !ok {
		t.Fatal("must contain 'b'")
	}
}

func TestExtractRolesPathString(t *testing.T) {
	byt := []byte(`{"sub":{"roles":"a"}}`)

	claims := map[string]any{}
	err := json.Unmarshal(byt, &claims)
	if err != nil {
		t.Fatal(err)
	}

	roles, err := extractRoles("sub.roles", claims)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := roles["a"]; !ok {
		t.Fatal("must contain 'a'")
	}
}

func TestExtractEscapedRolesPathString(t *testing.T) {
	byt := []byte(`{"sub.roles":"a"}`)

	claims := map[string]any{}
	err := json.Unmarshal(byt, &claims)
	if err != nil {
		t.Fatal(err)
	}

	roles, err := extractRoles("sub\\.roles", claims)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := roles["a"]; !ok {
		t.Fatal("must contain 'a'")
	}
}

func TestNoRoles(t *testing.T) {
	byt := []byte(`{"sub":{"foo":"a"}}`)

	claims := map[string]any{}
	err := json.Unmarshal(byt, &claims)
	if err != nil {
		t.Fatal(err)
	}

	roles, err := extractRoles("sub.roles", claims)
	if err == nil {
		t.Fatal("must not find a role")
	}
	if len(roles) != 0 {
		t.Fatal("length of roles mut be 0")
	}
}

func TestRoleIDForClaims(t *testing.T) {
	mappings := []config.RoleMapping{
		{RoleName: "admin", ClaimValue: "oc-admin"},
		{RoleName: "user-e2ee", ClaimValue: "oc-user-e2ee"},
		{RoleName: "user", ClaimValue: "oc-user"},
	}
	all := map[string]string{"admin": "admin-id", "user-e2ee": "user-e2ee-id", "user": "user-id"}
	withoutE2EE := map[string]string{"admin": "admin-id", "user": "user-id"}
	claims := func(values ...string) map[string]struct{} {
		c := make(map[string]struct{}, len(values))
		for _, v := range values {
			c[v] = struct{}{}
		}
		return c
	}

	tests := []struct {
		name        string
		claims      map[string]struct{}
		roles       map[string]string
		wantID      string
		wantName    string
		wantMissing []string
	}{
		{"the highest privileged role wins", claims("oc-user", "oc-admin"), all, "admin-id", "admin", nil},
		{"the role before the user role wins", claims("oc-user", "oc-user-e2ee"), all, "user-e2ee-id", "user-e2ee", nil},
		{"a mapping to a role that does not exist does not apply", claims("oc-user", "oc-user-e2ee"), withoutE2EE, "user-id", "user", []string{"user-e2ee"}},
		{"no role when only a missing role matches", claims("oc-user-e2ee"), withoutE2EE, "", "", []string{"user-e2ee"}},
		{"a missing role that does not match is not reported", claims("oc-user"), withoutE2EE, "user-id", "user", nil},
		{"no role when no claim value matches", claims("other"), all, "", "", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id, name, missing := roleIDForClaims(mappings, tc.claims, tc.roles)
			if id != tc.wantID || name != tc.wantName {
				t.Fatalf("want %q (%q), got %q (%q)", tc.wantID, tc.wantName, id, name)
			}
			if !slices.Equal(missing, tc.wantMissing) {
				t.Fatalf("want missing roles %v, got %v", tc.wantMissing, missing)
			}
		})
	}
}

func TestDefaultRoleMappingForE2EE(t *testing.T) {
	mappings := defaults.DefaultConfig().RoleAssignment.OIDCRoleMapper.RolesMap
	withE2EERoles := map[string]string{"user-e2ee": "user-e2ee-id", "user-e2ee-personal": "user-e2ee-personal-id", "user": "user-id"}
	withoutE2EERoles := map[string]string{"user": "user-id"}
	claims := func(values ...string) map[string]struct{} {
		c := make(map[string]struct{}, len(values))
		for _, v := range values {
			c[v] = struct{}{}
		}
		return c
	}

	tests := []struct {
		name   string
		claims map[string]struct{}
		roles  map[string]string
		wantID string
	}{
		{"end-to-end encryption in the personal space", claims("opencloudUser", "opencloudUserE2EEPersonal"), withE2EERoles, "user-e2ee-personal-id"},
		{"end-to-end encryption everywhere wins", claims("opencloudUser", "opencloudUserE2EEPersonal", "opencloudUserE2EE"), withE2EERoles, "user-e2ee-id"},
		{"the user role while end-to-end encryption is on for all users", claims("opencloudUser", "opencloudUserE2EEPersonal"), withoutE2EERoles, "user-id"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if id, _, _ := roleIDForClaims(mappings, tc.claims, tc.roles); id != tc.wantID {
				t.Fatalf("want %q, got %q", tc.wantID, id)
			}
		})
	}
}

func TestUpdateUserRoleAssignmentClaimErrors(t *testing.T) {
	// pre-fill the role name cache so no settings service is needed
	roleNameToID.lock.Lock()
	roleNameToID.roleNameToID = map[string]string{"admin": "admin-id", "user": "user-id"}
	roleNameToID.lastRead = time.Now()
	roleNameToID.lock.Unlock()
	t.Cleanup(func() {
		roleNameToID.lock.Lock()
		roleNameToID.roleNameToID = nil
		roleNameToID.lastRead = time.Time{}
		roleNameToID.lock.Unlock()
	})

	ra := NewOIDCRoleAssigner(
		WithLogger(log.NewLogger()),
		WithRolesClaim("organization.roles"),
		WithRoleMapping([]config.RoleMapping{{RoleName: "admin", ClaimValue: "oc-admin"}}),
	)
	user := &cs3.User{Id: &cs3.UserId{OpaqueId: "user-id"}}

	tests := []struct {
		name   string
		claims map[string]any
	}{
		{"claim missing", map[string]any{"sub": "x"}},
		{"claim is null", map[string]any{"organization": map[string]any{"roles": nil}}},
		{"claim is empty", map[string]any{"organization": map[string]any{"roles": []any{}}}},
		{"claim has a non-string role", map[string]any{"organization": map[string]any{"roles": []any{1}}}},
		{"claim maps to no role", map[string]any{"organization": map[string]any{"roles": []any{"other"}}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ra.UpdateUserRoleAssignment(context.Background(), user, tc.claims)
			if got != nil {
				t.Fatal("must not return a user")
			}
			if !errors.Is(err, ErrRoleClaim) {
				t.Fatalf("want ErrRoleClaim, got %v", err)
			}
		})
	}
}
