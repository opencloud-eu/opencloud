package oidc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	jmespath "github.com/jmespath-community/go-jmespath"
	"github.com/jmespath-community/go-jmespath/pkg/parsing"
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

// claimExpressions caches the expressions of the claim settings, see ClaimExpression.
var claimExpressions sync.Map

// ClaimExpression returns the JMESPath expression for a claim setting.
//
// A claim setting is a JMESPath expression. Settings written for the claim
// paths used before JMESPath keep working: a setting that is no valid JMESPath,
// or that contains arithmetic, is read as claim names separated by dots, with
// `\.` for a literal dot. ClaimExpression quotes every name and reports the
// setting as legacy, e.g. resource_access.opencloud-web.roles becomes
// "resource_access"."opencloud-web"."roles". The legacy syntax is deprecated.
func ClaimExpression(setting string) (expression string, legacy bool, err error) {
	if setting == "" {
		return "", false, errors.New("the claim setting is empty")
	}
	if ast, err := parsing.NewParser().Parse(setting); err == nil && !hasArithmetic(ast) {
		return setting, false, nil
	}

	segments := ClaimPath(setting)
	for i, segment := range segments {
		quoted, err := quoteIdentifier(segment)
		if err != nil {
			return "", false, err
		}
		segments[i] = quoted
	}
	expression = strings.Join(segments, ".")
	if _, err := parsing.NewParser().Parse(expression); err != nil {
		return "", false, fmt.Errorf("claim setting '%s' is neither a JMESPath expression nor a claim path: %w", setting, err)
	}
	return expression, true, nil
}

// SearchClaim returns the value that a claim setting selects from the claims.
//
// A claim whose name equals the setting wins, whatever its type, as it did for
// the autoprovisioning claims before JMESPath. Otherwise SearchClaim returns
// the result of EvaluateClaim.
func SearchClaim(setting string, claims map[string]any) (any, error) {
	if value, ok := claims[setting]; ok && value != nil && value != "" {
		return value, nil
	}
	return EvaluateClaim(setting, claims)
}

// EvaluateClaim evaluates the expression of a claim setting, see ClaimExpression, against the claims.
func EvaluateClaim(setting string, claims map[string]any) (result any, err error) {
	expression, err := cachedClaimExpression(setting)
	if err != nil {
		return nil, err
	}

	// Some functions of the library panic on unexpected arguments, e.g. find_first with an offset beyond
	// the end of the claim value. A claim value must not crash the request.
	defer func() {
		if r := recover(); r != nil {
			result, err = nil, fmt.Errorf("evaluating the claim setting '%s' failed: %v", setting, r)
		}
	}()
	return jmespath.Search(expression, claims)
}

// ReadStringClaim returns the non-empty string that a claim setting selects from the claims.
//
// A claim whose name equals the setting wins if its value is a non-empty string, as it did before
// JMESPath, so that e.g. a claim named "identity.username" is still found by the setting
// identity.username. Otherwise ReadStringClaim returns the result of EvaluateClaim.
func ReadStringClaim(setting string, claims map[string]any) (string, error) {
	if value, ok := claims[setting].(string); ok && value != "" {
		return value, nil
	}

	result, err := EvaluateClaim(setting, claims)
	if err != nil {
		return "", err
	}

	value, ok := result.(string)
	if !ok || value == "" {
		return "", fmt.Errorf("claim path '%s' not set or empty", setting)
	}

	return value, nil
}

func cachedClaimExpression(setting string) (string, error) {
	if expression, ok := claimExpressions.Load(setting); ok {
		return expression.(string), nil
	}
	expression, _, err := ClaimExpression(setting)
	if err != nil {
		return "", err
	}
	claimExpressions.Store(setting, expression)
	return expression, nil
}

// hasArithmetic reports whether the expression contains arithmetic. Nobody needs arithmetic in a claim
// setting, but JMESPath reads an unquoted hyphen as a subtraction, e.g. opencloud-web as opencloud - web.
func hasArithmetic(node parsing.ASTNode) bool {
	if node.NodeType == parsing.ASTArithmeticExpression || node.NodeType == parsing.ASTArithmeticUnaryExpression {
		return true
	}
	for _, child := range node.Children {
		if hasArithmetic(child) {
			return true
		}
	}
	return false
}

// ClaimPath returns the claim names of a setting in the deprecated claim path syntax: the setting split
// at the dots that are not escaped with a backslash.
func ClaimPath(setting string) []string {
	return splitWithEscaping(setting, ".", `\`)
}

// ClaimNameExpression returns the JMESPath expression that selects the claim named exactly like name.
func ClaimNameExpression(name string) (string, error) {
	return quoteIdentifier(name)
}

// quoteIdentifier returns name as a JMESPath quoted identifier, which is a JSON string.
func quoteIdentifier(name string) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(name); err != nil {
		return "", err
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

// splitWithEscaping splits s at separator, except where the separator is escaped with escapeString.
// See https://codereview.stackexchange.com/a/280193
func splitWithEscaping(s string, separator string, escapeString string) []string {
	a := strings.Split(s, separator)

	for i := len(a) - 2; i >= 0; i-- {
		if strings.HasSuffix(a[i], escapeString) {
			a[i] = a[i][:len(a[i])-len(escapeString)] + separator + a[i+1]
			a = append(a[:i+1], a[i+2:]...)
		}
	}
	return a
}
