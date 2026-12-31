// Package claimsmapper maps the values of an OIDC claim to spaces and roles
package claimsmapper

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/opencloud-eu/opencloud/reva/pkg/conversions"
)

// captureGroups is the number of groups in the regexp: the spaceID and the role
const captureGroups = 2

// spaceRoles are the roles that members of a project space can have
var spaceRoles = []string{
	conversions.RoleSpaceViewer,
	conversions.RoleSpaceViewerWithVersions,
	conversions.RoleSpaceEditor,
	conversions.RoleSpaceEditorWithoutVersions,
	conversions.RoleSpaceEditorWithoutTrashbin,
	conversions.RoleSpaceEditorWithoutVersionsWithoutTrashbin,
	conversions.RoleManager,
}

// ClaimsMapper is a configurable mapper to map oidc claims to opencloud spaceIDs and roles
type ClaimsMapper struct {
	claimRegexp *regexp.Regexp
	roleMapping map[string]string
}

// NewClaimsMapper validates the config and creates a new ClaimsMapper. It expects
//   - a regexp with exactly two capture groups that extract the spaceID and the (unmapped) role from the claim.
//   - a roleMapping with entries of the form "oidcRole:role". The second part must be one of the spaceRoles.
//     It can be omitted if the claim already contains spaceRoles.
func NewClaimsMapper(reg string, roleMapping []string) (ClaimsMapper, error) {
	re, err := regexp.Compile(reg)
	if err != nil {
		return ClaimsMapper{}, fmt.Errorf("PROXY_CLAIM_MANAGED_SPACES_REGEXP does not compile: %w", err)
	}
	if re.NumSubexp() != captureGroups {
		return ClaimsMapper{}, fmt.Errorf("PROXY_CLAIM_MANAGED_SPACES_REGEXP must have exactly %d capture groups (space id and role), it has %d", captureGroups, re.NumSubexp())
	}

	em := ClaimsMapper{claimRegexp: re}
	if len(roleMapping) == 0 {
		return em, nil
	}

	em.roleMapping = make(map[string]string, len(roleMapping))
	for _, m := range roleMapping {
		oidcRole, role, ok := strings.Cut(m, ":")
		if !ok || oidcRole == "" || strings.Contains(role, ":") {
			return ClaimsMapper{}, fmt.Errorf("PROXY_CLAIM_MANAGED_SPACES_MAPPING entry '%s' must have the form 'oidcrole:role'", m)
		}
		if !slices.Contains(spaceRoles, role) {
			return ClaimsMapper{}, fmt.Errorf("PROXY_CLAIM_MANAGED_SPACES_MAPPING entry '%s' maps to '%s', which is not a space role (%s)", m, role, strings.Join(spaceRoles, ", "))
		}
		em.roleMapping[oidcRole] = role
	}
	return em, nil
}

// Exec extracts the spaceID and the role from a entitlement
func (em ClaimsMapper) Exec(e string) (match bool, spaceID string, role string) {
	s := em.claimRegexp.FindStringSubmatch(e)
	if s == nil {
		return
	}

	spaceID = s[1]
	if spaceID == "" {
		return
	}

	role = s[2]
	if em.roleMapping != nil {
		role = em.roleMapping[role]
	}
	if !slices.Contains(spaceRoles, role) {
		return false, "", ""
	}
	return true, spaceID, role
}
