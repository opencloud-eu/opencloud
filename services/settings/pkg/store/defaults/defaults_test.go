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

// defaultRoles returns the default roles by id, without the bundles that are no roles.
func defaultRoles(e2eeForUsers bool) map[string]*settingsmsg.Bundle {
	roles := make(map[string]*settingsmsg.Bundle)
	for _, r := range GenerateBundlesDefaultRoles(e2eeForUsers) {
		if r.GetType() == settingsmsg.Bundle_TYPE_ROLE {
			roles[r.GetId()] = r
		}
	}
	return roles
}

func TestDefaultRolesCreateVaultsPermission(t *testing.T) {
	roles := defaultRoles(true)
	permissionID := CreateVaultsPermission(All).GetId()

	// end-to-end encryption stays available by default, admins can turn it off for users
	for _, id := range []string{BundleUUIDRoleAdmin, BundleUUIDRoleSpaceAdmin, BundleUUIDRoleUser, BundleUUIDRoleUserLight} {
		require.Contains(t, roles, id)
		constraint, ok := permissionConstraint(roles[id], permissionID)
		assert.True(t, ok, "the %s role must be allowed to create vaults", roles[id].GetName())
		assert.Equal(t, All, constraint, "the %s role must be allowed to create vaults in all spaces", roles[id].GetName())
	}
	assert.Len(t, roles, 4, "a new default role has to decide about creating vaults")

	// the service account acts for services, which create no vaults
	_, ok := permissionConstraint(ServiceAccountBundle(), permissionID)
	assert.False(t, ok, "the service account must not be allowed to create vaults")
}

func TestDefaultRolesWithoutVaultsForUsers(t *testing.T) {
	roles := defaultRoles(false)
	permissionID := CreateVaultsPermission(All).GetId()

	for _, id := range []string{BundleUUIDRoleAdmin, BundleUUIDRoleSpaceAdmin, BundleUUIDRoleUserE2EE} {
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
	assert.Len(t, roles, 5)

	// the additional role is the user role with the permission, so it can replace the user role
	userE2EE, user := roles[BundleUUIDRoleUserE2EE], roles[BundleUUIDRoleUser]
	assert.Equal(t, "user-e2ee", userE2EE.GetName())
	assert.Equal(t, "User (E2EE)", userE2EE.GetDisplayName())
	assert.Equal(t, user.GetType(), userE2EE.GetType())
	assert.Equal(t, user.GetExtension(), userE2EE.GetExtension())
	others := make([]string, 0, len(userE2EE.GetSettings()))
	for _, s := range userE2EE.GetSettings() {
		if s.GetId() != permissionID {
			others = append(others, s.GetId())
		}
	}
	userSettings := make([]string, 0, len(user.GetSettings()))
	for _, s := range user.GetSettings() {
		userSettings = append(userSettings, s.GetId())
	}
	assert.Equal(t, userSettings, others, "the additional role must hold the permissions of the user role")

	// the role does not exist while users may create vaults anyway
	assert.NotContains(t, defaultRoles(true), BundleUUIDRoleUserE2EE)
}
