// Package claimsmapper maps the values of an OIDC claim to spaces and roles
package claimsmapper

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/opencloud-eu/opencloud/reva/pkg/conversions"
)

// captureGroups is the number of groups in the regexp: the spaceID and the role
const captureGroups = 2

// ClaimsMapper is a configurable mapper to map oidc claims to opencloud spaceIDs and roles
type ClaimsMapper struct {
	claimRegexp *regexp.Regexp
	roleMapping map[string]string
}

// NewClaimsMapper validates the config and creates a new ClaimsMapper. It expects
//   - a regexp with exactly two capture groups that extract the spaceID and the (unmapped) role from the claim.
//   - a roleMapping with entries of the form "oidcRole:role". The second part must be a valid opencloud role.
//     It can be omitted if the roles in the claim already match opencloud roles.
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
		if conversions.RoleFromName(role).Name == conversions.RoleUnknown {
			return ClaimsMapper{}, fmt.Errorf("PROXY_CLAIM_MANAGED_SPACES_MAPPING entry '%s' maps to the unknown role '%s'", m, role)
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
	if em.roleMapping == nil {
		match = true
		return
	}

	role = em.roleMapping[role]
	if role != "" {
		match = true
		return
	}
	return false, "", ""
}
