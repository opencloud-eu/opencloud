package search

import (
	"errors"
	"strings"

	"github.com/opencloud-eu/opencloud/pkg/ast"
	"github.com/opencloud-eu/opencloud/pkg/kql"
)

// A scope narrows the whole search to one folder, so it cannot take part in a
// boolean expression and cannot be given twice.
var (
	ErrNestedScope   = errors.New("scope: must be a top-level restriction")
	ErrRepeatedScope = errors.New("scope: must be given once")
	ErrScopeOperator = errors.New("scope: cannot be negated or joined with OR")
)

// ExtractScope takes the scope restriction out of the query, together with
// the operator that joined it, and returns the remaining nodes and the scope.
func ExtractScope(nodes []ast.Node) ([]ast.Node, string, error) {
	for _, n := range nodes {
		switch node := n.(type) {
		case *ast.GroupNode:
			if node.Key == "" && countScopes(node.Nodes) > 1 {
				return nil, "", ErrRepeatedScope
			}
			if strings.EqualFold(node.Key, "scope") || hasKey(node.Nodes, "scope") {
				return nil, "", ErrNestedScope
			}
		}
	}
	if countScopes(nodes) > 1 {
		return nil, "", ErrRepeatedScope
	}

	for i, n := range nodes {
		node, ok := n.(*ast.StringNode)
		if !ok || !strings.EqualFold(node.Key, "scope") {
			continue
		}

		if i > 0 && (isOperator(nodes[i-1], kql.BoolNOT) || isOperator(nodes[i-1], kql.BoolOR)) {
			return nil, "", ErrScopeOperator
		}
		if i+1 < len(nodes) && isOperator(nodes[i+1], kql.BoolOR) {
			return nil, "", ErrScopeOperator
		}

		rest := append(append([]ast.Node{}, nodes[:i]...), nodes[i+1:]...)
		switch {
		case i < len(rest) && isBooleanOperator(rest[i]):
			rest = append(rest[:i], rest[i+1:]...)
		case i > 0 && isBooleanOperator(rest[i-1]):
			rest = append(rest[:i-1], rest[i:]...)
		}
		return rest, strings.TrimSpace(node.Value), nil
	}
	return nodes, "", nil
}

// ExpandFavorites turns every is:favorite into the restriction on the user's
// favorites field, wherever it sits in the query.
func ExpandFavorites(nodes []ast.Node, userID string) {
	for _, n := range nodes {
		switch node := n.(type) {
		case *ast.StringNode:
			if strings.EqualFold(node.Key, "is") && strings.EqualFold(node.Value, "favorite") {
				node.Key = "Favorites"
				node.Value = userID
			}
		case *ast.GroupNode:
			ExpandFavorites(node.Nodes, userID)
		}
	}
}

func countScopes(nodes []ast.Node) int {
	scopes := 0
	for _, n := range nodes {
		if node, ok := n.(*ast.StringNode); ok && strings.EqualFold(node.Key, "scope") {
			scopes++
		}
	}
	return scopes
}

func hasKey(nodes []ast.Node, key string) bool {
	for _, n := range nodes {
		switch node := n.(type) {
		case *ast.StringNode:
			if strings.EqualFold(node.Key, key) {
				return true
			}
		case *ast.GroupNode:
			if strings.EqualFold(node.Key, key) || hasKey(node.Nodes, key) {
				return true
			}
		}
	}
	return false
}

func isOperator(n ast.Node, value string) bool {
	op, ok := n.(*ast.OperatorNode)
	return ok && op.Value == value
}

func isBooleanOperator(n ast.Node) bool {
	return isOperator(n, kql.BoolAND) || isOperator(n, kql.BoolOR)
}
