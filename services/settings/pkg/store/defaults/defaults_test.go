package defaults

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	settingsmsg "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/messages/settings/v0"
)

// permissionConstraint returns the constraint of the permission with the given id in the role,
// and whether the role holds the permission at all.
func permissionConstraint(role *settingsmsg.Bundle, permissionID string) (settingsmsg.Permission_Constraint, bool) {
	for _, s := range role.GetSettings() {
		if s.GetId() == permissionID {
			return s.GetPermissionValue().GetConstraint(), true
		}
	}
	return settingsmsg.Permission_CONSTRAINT_UNKNOWN, false
}

func TestDefaultRolesCreateVaultsPermission(t *testing.T) {
	roles := make(map[string]*settingsmsg.Bundle)
	for _, r := range GenerateBundlesDefaultRoles() {
		roles[r.GetId()] = r
	}
	permissionID := CreateVaultsPermission(All).GetId()

	// the server cannot scan end-to-end encrypted content, so only the admin roles may create vaults by default
	for _, id := range []string{BundleUUIDRoleAdmin, BundleUUIDRoleSpaceAdmin} {
		require.Contains(t, roles, id)
		constraint, ok := permissionConstraint(roles[id], permissionID)
		assert.True(t, ok, "the %s role must be allowed to create vaults", roles[id].GetName())
		assert.Equal(t, All, constraint, "the %s role must be allowed to create vaults in all spaces", roles[id].GetName())
	}
	for _, id := range []string{BundleUUIDRoleUser, BundleUUIDRoleUserLight} {
		require.Contains(t, roles, id)
		_, ok := permissionConstraint(roles[id], permissionID)
		assert.False(t, ok, "the %s role must not be allowed to create vaults", roles[id].GetName())
	}
}
