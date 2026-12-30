package userroles

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	cs3 "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	"github.com/opencloud-eu/opencloud/pkg/log"
	settingsmsg "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/messages/settings/v0"
	settingssvc "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/services/settings/v0"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
	"go-micro.dev/v4/client"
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

func TestExtractRolesEmptyString(t *testing.T) {
	claims := map[string]any{"roles": ""}
	roles, err := extractRoles("roles", claims)
	if err == nil {
		t.Fatal("expected an error for an empty role claim")
	}
	if len(roles) != 0 {
		t.Fatalf("expected no roles for an empty role claim, got %v", roles)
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

	// JMESPath uses quoted identifiers to access keys containing dots
	roles, err := extractRoles(`"sub.roles"`, claims)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := roles["a"]; !ok {
		t.Fatal("must contain 'a'")
	}
}

func TestExtractRolesLegacyPaths(t *testing.T) {
	claims := map[string]any{
		"sub.roles":       "a",
		"resource_access": map[string]any{"opencloud-web": map[string]any{"roles": []any{"b"}}},
	}
	// the claim path syntax used before JMESPath
	for setting, want := range map[string]string{
		`sub\.roles`:                          "a",
		"sub.roles":                           "a",
		"resource_access.opencloud-web.roles": "b",
	} {
		roles, err := extractRoles(setting, claims)
		if err != nil {
			t.Fatalf("%s: %v", setting, err)
		}
		if _, ok := roles[want]; !ok {
			t.Fatalf("%s: must contain '%s', got %v", setting, want, roles)
		}
	}
}

func TestExtractRolesLiteralClaimPrecedence(t *testing.T) {
	// as before JMESPath, a claim named like the setting only wins if it holds a single role
	nested := map[string]any{"roles": []any{"nested"}}
	tests := []struct {
		name   string
		claims map[string]any
		want   string
	}{
		{name: "literal string wins", claims: map[string]any{"sub.roles": "literal", "sub": nested}, want: "literal"},
		{name: "nested path wins over a literal array", claims: map[string]any{"sub.roles": []any{"literal"}, "sub": nested}, want: "nested"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			roles, err := extractRoles("sub.roles", tt.claims)
			if err != nil {
				t.Fatal(err)
			}
			if len(roles) != 1 {
				t.Fatalf("expected one role, got %v", roles)
			}
			if _, ok := roles[tt.want]; !ok {
				t.Fatalf("must contain '%s', got %v", tt.want, roles)
			}
		})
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

func prefillRoleNames(t *testing.T) {
	t.Helper()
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
}

func TestUpdateUserRoleAssignmentClaimErrors(t *testing.T) {
	prefillRoleNames(t)

	ra, err := NewOIDCRoleAssigner(
		WithLogger(log.NewLogger()),
		WithRolesClaim("organization.roles"),
		WithRoleMapping([]config.RoleMapping{{RoleName: "admin", ClaimValue: "oc-admin"}}),
	)
	if err != nil {
		t.Fatal(err)
	}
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

// assignedRole is a role service where every user has the given role
type assignedRole struct {
	settingssvc.RoleService
	id string
}

func (r assignedRole) ListRoleAssignments(context.Context, *settingssvc.ListRoleAssignmentsRequest, ...client.CallOption) (*settingssvc.ListRoleAssignmentsResponse, error) {
	return &settingssvc.ListRoleAssignmentsResponse{Assignments: []*settingsmsg.UserRoleAssignment{{RoleId: r.id}}}, nil
}

// noGateway fails the attempt to change a role assignment
type noGateway struct{}

func (noGateway) Next(...pool.Option) (gateway.GatewayAPIClient, error) {
	return nil, errors.New("unexpected change of the role assignment")
}

func TestUpdateUserRoleAssignmentMapping(t *testing.T) {
	prefillRoleNames(t)

	tests := []struct {
		name    string
		regexp  bool
		mapping []config.RoleMapping
		claim   []any
		wantID  string // empty: no mapping matches
	}{
		{"literal matches exactly", false, []config.RoleMapping{{RoleName: "admin", ClaimValue: "admin.prod"}}, []any{"admin.prod"}, "admin-id"},
		{"literal is no pattern", false, []config.RoleMapping{{RoleName: "admin", ClaimValue: "admin.prod"}}, []any{"adminXprod"}, ""},
		{"pattern matches", true, []config.RoleMapping{{RoleName: "user", ClaimValue: "staff-.*"}}, []any{"other", "staff-42"}, "user-id"},
		{"pattern must match the whole value", true, []config.RoleMapping{{RoleName: "user", ClaimValue: "staff|guest"}}, []any{"staff-42", "a-guest"}, ""},
		{"specific value before broad pattern", true, []config.RoleMapping{{RoleName: "admin", ClaimValue: "staff-admin"}, {RoleName: "user", ClaimValue: "staff-.*"}}, []any{"staff-42", "staff-admin"}, "admin-id"},
		{"broad pattern first hides the specific value", true, []config.RoleMapping{{RoleName: "user", ClaimValue: "staff-.*"}, {RoleName: "admin", ClaimValue: "staff-admin"}}, []any{"staff-admin"}, "user-id"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ra, err := NewOIDCRoleAssigner(
				WithLogger(log.NopLogger()),
				WithRolesClaim("roles"),
				WithRoleMapping(tc.mapping),
				WithClaimValueRegexp(tc.regexp),
				WithRoleService(assignedRole{id: tc.wantID}),
				WithRevaGatewaySelector(noGateway{}),
			)
			if err != nil {
				t.Fatal(err)
			}
			_, err = ra.UpdateUserRoleAssignment(context.Background(), &cs3.User{Id: &cs3.UserId{OpaqueId: "alice"}}, map[string]any{"roles": tc.claim})
			if tc.wantID == "" {
				if !errors.Is(err, ErrRoleClaim) {
					t.Fatalf("want ErrRoleClaim, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNewOIDCRoleAssignerInvalidPattern(t *testing.T) {
	for _, value := range []string{"staff[", "a)|(?:b"} {
		mapping := WithRoleMapping([]config.RoleMapping{{RoleName: "user", ClaimValue: value}})
		if _, err := NewOIDCRoleAssigner(mapping, WithClaimValueRegexp(true)); err == nil {
			t.Errorf("want an error for the pattern %q", value)
		}
		if _, err := NewOIDCRoleAssigner(mapping); err != nil {
			t.Errorf("want no error for the literal %q, got %v", value, err)
		}
	}
}
