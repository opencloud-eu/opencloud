package oidc

import (
	"fmt"

	jmespath "github.com/jmespath-community/go-jmespath"
)

const (
	Iss                    = "iss"
	Sub                    = "sub"
	Email                  = "email"
	Name                   = "name"
	PreferredUsername      = "preferred_username"
	UIDNumber              = "uidnumber"
	GIDNumber              = "gidnumber"
	Groups                 = "groups"
	OpenCloudUUID          = "openclouduuid"
	OpenCloudRoutingPolicy = "opencloud.routing.policy"
)

// ReadStringClaim evaluates a JMESPath expression against claims and requires a non-empty string.
func ReadStringClaim(expression string, claims map[string]any) (string, error) {
	result, err := jmespath.Search(expression, claims)
	if err != nil {
		return "", err
	}

	value, ok := result.(string)
	if !ok || value == "" {
		return "", fmt.Errorf("claim path '%s' not set or empty", expression)
	}

	return value, nil
}
