// Package query provides functions to work with the different search query flavours.
package query

import (
	"strconv"
	"strings"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"reflect"

	"github.com/opencloud-eu/opencloud/pkg/ast"
	"github.com/opencloud-eu/opencloud/pkg/kql"
	"github.com/opencloud-eu/opencloud/services/search/pkg/query/mimetype"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

// Normalize is the shared KQL lowering pass between parse and compile: it
// resolves keys to real field names (via resolve), expands media-type
// restrictions and ranks the operators, so the backends compile a plain
// field:value AST that holds AND or OR at a level, never both.
func Normalize(a *ast.Ast, resolve func(string) string) *ast.Ast {
	a.Nodes = normalizeNodes(a.Nodes, resolve, "")
	return a
}

// normalizeNodes rewrites nodes in place. defaultKey is what a bare restriction
// inherits: its enclosing group's key, or "" at the top level.
func normalizeNodes(nodes []ast.Node, resolve func(string) string, defaultKey string) []ast.Node {
	resolveKey := func(key string) string {
		if key == "" && defaultKey != "" {
			return defaultKey // bare child inherits the group key
		}
		return resolve(key)
	}

	out := make([]ast.Node, 0, len(nodes))
	for _, n := range nodes {
		n = toPointer(n) // ensure a pointer so in-place key rewrites persist
		switch node := n.(type) {
		case *ast.StringNode:
			node.Key = resolveKey(node.Key)
			if FieldIsPath(node.Key) {
				if strings.IndexAny(node.Value, "*?") == 0 {
					// a leading wildcard stands in for the "./" prefix, anchoring would break it
					node.Value = strings.TrimSuffix(node.Value, "/")
				} else {
					node.Value = utils.MakeRelativePath(node.Value)
				}
			}
			if FieldValueIsNormalized(node.Key) {
				node.Value = strings.ToLower(node.Value)
			}
			if node.Key == "Type" {
				node.Value = resourceType(node.Value)
			}
			if node.Key == "RootID" {
				node.Value = search.CompleteRootID(node.Value)
			}
			if exp := mimetype.Expand(node.Key, node.Value); exp != nil {
				out = append(out, normalizeNodes(exp, resolve, defaultKey)...)
				continue
			}
			node.CaseInsensitive = FieldIsCaseInsensitive(node.Key)
			out = append(out, node)
		case *ast.DateTimeNode:
			node.Key = resolveKey(node.Key)
			out = append(out, node)
		case *ast.BooleanNode:
			node.Key = resolveKey(node.Key)
			out = append(out, node)
		case *ast.NumberNode:
			node.Key = resolveKey(node.Key)
			out = append(out, node)
		case *ast.GeoDistanceNode:
			node.Key = resolveKey(node.Key)
			out = append(out, node)
		case *ast.GeoBoundingBoxNode:
			node.Key = resolveKey(node.Key)
			out = append(out, node)
		case *ast.GeoPolygonNode:
			node.Key = resolveKey(node.Key)
			out = append(out, node)
		case *ast.GroupNode:
			groupKey := defaultKey
			if node.Key != "" {
				node.Key = resolve(node.Key)
				groupKey = node.Key
			}
			node.Nodes = normalizeNodes(node.Nodes, resolve, groupKey)
			out = append(out, node)
		default:
			out = append(out, n)
		}
	}
	return rankOperators(out)
}

// rankOperators gives a level the rank of its operators ([MS-KQL] 2.1.13): NOT
// binds to its operand and AND joins the operands between two ORs. Next to an
// OR, everything but a plain operand becomes a group. Two NOTs in a row cancel
// each other.
func rankOperators(nodes []ast.Node) []ast.Node {
	alternatives := [][]ast.Node{nil}
	var ors []ast.Node
	var not ast.Node
	for _, n := range nodes {
		last := len(alternatives) - 1
		operator, isOperator := n.(*ast.OperatorNode)
		switch {
		case isOperator && operator.Value == kql.BoolOR:
			ors = append(ors, n)
			alternatives = append(alternatives, nil)
		case isOperator && operator.Value == kql.BoolNOT && not == nil:
			not = n
		case isOperator && operator.Value == kql.BoolNOT:
			not = nil
		case isOperator || not == nil:
			alternatives[last] = append(alternatives[last], n)
		default:
			alternatives[last] = append(alternatives[last], not, n)
			not = nil
		}
	}
	if not != nil {
		alternatives[len(alternatives)-1] = append(alternatives[len(alternatives)-1], not)
	}

	if len(alternatives) == 1 {
		return alternatives[0]
	}

	ranked := make([]ast.Node, 0, len(nodes))
	for i, alternative := range alternatives {
		if i > 0 {
			ranked = append(ranked, ors[i-1])
		}
		switch len(alternative) {
		case 0:
		case 1:
			ranked = append(ranked, alternative[0])
		default:
			ranked = append(ranked, &ast.GroupNode{Nodes: alternative})
		}
	}
	return ranked
}

// toPointer returns n as a pointer; the parser emits some nodes by value and the
// in-place key rewrites would be lost on those.
func toPointer(n ast.Node) ast.Node {
	rv := reflect.ValueOf(n)
	if rv.Kind() == reflect.Ptr {
		return n
	}
	ptr := reflect.New(rv.Type())
	ptr.Elem().Set(rv)
	if pn, ok := ptr.Interface().(ast.Node); ok {
		return pn
	}
	return n
}

// resourceType maps the type categories to the stored resource type value;
// unknown values pass through and become dead term queries.
func resourceType(value string) string {
	switch strings.ToLower(value) {
	case "file":
		return strconv.FormatUint(uint64(provider.ResourceType_RESOURCE_TYPE_FILE), 10)
	case "folder":
		return strconv.FormatUint(uint64(provider.ResourceType_RESOURCE_TYPE_CONTAINER), 10)
	default:
		return value
	}
}
