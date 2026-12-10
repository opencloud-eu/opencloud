package convert

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/opencloud-eu/opencloud/pkg/ast"
	"github.com/opencloud-eu/opencloud/pkg/kql"
	"github.com/opencloud-eu/opencloud/services/search/pkg/mapping"
	"github.com/opencloud-eu/opencloud/services/search/pkg/opensearch/internal/osu"
	"github.com/opencloud-eu/opencloud/services/search/pkg/query"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

func TranspileKQLToOpenSearch(nodes []ast.Node) (osu.Builder, error) {
	return kqlOpensearchTranspiler{}.Transpile(nodes)
}

type kqlOpensearchTranspiler struct{}

func (t kqlOpensearchTranspiler) Transpile(nodes []ast.Node) (osu.Builder, error) {
	q, err := t.transpile(nodes)
	if err != nil {
		return nil, err
	}

	return q, nil
}

func (t kqlOpensearchTranspiler) transpile(nodes []ast.Node) (osu.Builder, error) {
	if len(nodes) == 0 {
		return nil, fmt.Errorf("no nodes to compile")
	}

	if len(nodes) == 1 {
		builder, err := t.toBuilder(nodes[0])
		if err != nil {
			return nil, fmt.Errorf("failed to get builder for single node: %w", err)
		}
		return builder, nil
	}

	boolQueryParams := &osu.BoolQueryParams{}
	boolQuery := osu.NewBoolQuery().Params(boolQueryParams)
	boolQueryAdd := boolQuery.Must
	for i, node := range nodes {
		nextOp := t.getOperatorValueAt(nodes, i+1)
		prevOp := t.getOperatorValueAt(nodes, i-1)

		// A preceding NOT negates this node regardless of what follows (NOT x AND y
		// is (NOT x) AND y), so it must win over nextOp. The prevOp AND/OR cases
		// give the right operand its own bucket instead of inheriting the previous
		// one, which matters right after a NOT (its MustNot must not carry over).
		switch {
		case prevOp == kql.BoolNOT:
			boolQueryAdd = boolQuery.MustNot
		case nextOp == kql.BoolOR:
			boolQueryAdd = boolQuery.Should
		case nextOp == kql.BoolAND:
			boolQueryAdd = boolQuery.Must
		case prevOp == kql.BoolOR:
			boolQueryAdd = boolQuery.Should
		case prevOp == kql.BoolAND:
			boolQueryAdd = boolQuery.Must
		}

		builder, err := t.toBuilder(node)
		switch {
		// if the node is not known, we skip it, such as an operator node
		case errors.Is(err, ErrUnsupportedNodeType):
			continue
		case err != nil:
			return nil, fmt.Errorf("failed to get builder for node %T: %w", node, err)
		}

		if _, ok := node.(*ast.OperatorNode); ok {
			// operatorNodes are not builders, so we skip them
			continue
		}

		if nextOp == kql.BoolOR || prevOp == kql.BoolOR {
			// if there are should clauses, we set the minimum should match to 1
			boolQueryParams.MinimumShouldMatch = 1
		}

		boolQueryAdd(builder)
	}

	return boolQuery, nil
}

func (t kqlOpensearchTranspiler) getOperatorValueAt(nodes []ast.Node, i int) string {
	if i < 0 || i >= len(nodes) {
		return ""
	}

	if opn, ok := nodes[i].(*ast.OperatorNode); ok {
		return opn.Value
	}

	return ""
}

func (t kqlOpensearchTranspiler) toBuilder(node ast.Node) (osu.Builder, error) {
	switch node := node.(type) {
	case *ast.BooleanNode:
		if search.IsExtensionKey(node.Key) {
			return extensionBoolQuery(node), nil
		}
		return osu.NewTermQuery[bool](node.Key).Value(node.Value), nil
	case *ast.StringNode:
		if search.IsExtensionKey(node.Key) {
			return extensionTextQuery(node), nil
		}

		// hidden takes bool words only; anything else matches nothing
		if node.Key == "Hidden" {
			b, err := strconv.ParseBool(node.Value)
			if err != nil {
				return osu.NewMatchNoneQuery(), nil
			}
			return osu.NewTermQuery[bool](node.Key).Value(b), nil
		}

		// a numeric field takes a number, which : and = both match as a whole.
		// Anything else matches nothing instead of failing the search:
		// size:>100 is the value ">100" and not the range size>100
		if query.FieldIsNumeric(node.Key) {
			v, ok := query.ParseNumber(node.Value)
			if !ok {
				return osu.NewMatchNoneQuery(), nil
			}
			return osu.NewTermQuery[float64](node.Key).Value(v), nil
		}

		// a date arrives as a date node, text on a date field is none
		if query.FieldIsDatetime(node.Key) {
			return osu.NewMatchNoneQuery(), nil
		}

		field, value := node.Key, node.Value
		if node.CaseInsensitive {
			field += mapping.LowercaseSuffix
			value = strings.ToLower(value)
		}

		if isWildcard := strings.ContainsAny(value, "*?"); isWildcard {
			// a backslash escapes the next character in a wildcard pattern, the
			// value means a plain one
			pattern := strings.ReplaceAll(value, `\`, `\\`)

			// a wildcard on a word-broken field forgives a missing extension:
			// *report also matches Report.txt
			if query.FieldIsWordBroken(node.Key) && !strings.HasSuffix(value, "*") {
				return osu.NewBoolQuery().
					Params(&osu.BoolQueryParams{MinimumShouldMatch: 1}).
					Should(
						osu.NewWildcardQuery(field).Value(pattern),
						osu.NewWildcardQuery(field).Value(pattern+".*"),
					), nil
			}
			return osu.NewWildcardQuery(field).Value(pattern), nil
		}

		// = matches the whole value, on the lowercased sibling for
		// case-insensitive fields
		if node.Exact {
			return osu.NewTermQuery[string](field).Value(value), nil
		}

		// a word-broken field matches the value as a phrase of its words on the
		// _words sibling, whose analyzer lowercases; wildcards stay on _lowercase
		if query.FieldIsWordBroken(node.Key) {
			return osu.NewMatchPhraseQuery(node.Key + mapping.WordsSuffix).Query(node.Value), nil
		}

		if query.FieldIsFulltext(node.Key) {
			return osu.NewMatchPhraseQuery(field).Query(value), nil
		}

		// a path value is a single term in the path_hierarchy token stream; a
		// phrase match would analyze the query into its path prefixes and match
		// everything under the root, so paths with spaces must stay term queries.
		if query.FieldIsPath(node.Key) {
			return osu.NewTermQuery[string](field).Value(value), nil
		}

		totalTerms := strings.Split(value, " ")
		isSingleTerm := len(totalTerms) == 1
		isMultiTerm := len(totalTerms) >= 1
		switch {
		case isSingleTerm:
			return osu.NewTermQuery[string](field).Value(value), nil
		case isMultiTerm:
			return osu.NewMatchPhraseQuery(field).Query(value), nil
		}

		return nil, fmt.Errorf("unsupported string node value: %s", value)
	case *ast.DateTimeNode:
		if search.IsExtensionKey(node.Key) {
			stem, ok := search.ExtensionProperty(node.Key)
			if !ok {
				return osu.NewMatchNoneQuery(), nil
			}
			typed := *node
			typed.Key = search.ExtensionDateField(stem)
			return dateTimeNodeQuery(&typed)
		}
		return dateTimeNodeQuery(node)
	case *ast.NumberNode:
		return numberNodeQuery(node)
	case *ast.GroupNode:
		group, err := t.transpile(node.Nodes)
		if err != nil {
			return nil, fmt.Errorf("failed to build group: %w", err)
		}

		return group, nil
	case *ast.GeoDistanceNode:
		field, err := query.GeopointField(node.Key)
		if err != nil {
			return nil, err
		}
		q := osu.NewGeoDistanceQuery(field).
			Distance(strconv.FormatFloat(node.Radius, 'f', -1, 64)+"m").
			Point(node.Lat, node.Lon)
		if search.IsExtensionKey(node.Key) {
			q.IgnoreUnmapped()
		}
		return q, nil
	case *ast.GeoBoundingBoxNode:
		field, err := query.GeopointField(node.Key)
		if err != nil {
			return nil, err
		}
		q := osu.NewGeoBoundingBoxQuery(field).
			Box(node.MinLat, node.MinLon, node.MaxLat, node.MaxLon)
		if search.IsExtensionKey(node.Key) {
			q.IgnoreUnmapped()
		}
		return q, nil
	case *ast.GeoPolygonNode:
		field, err := query.GeopointField(node.Key)
		if err != nil {
			return nil, err
		}
		q := osu.NewGeoPolygonQuery(field)
		for _, p := range node.Points {
			q.Point(p.Lat, p.Lon)
		}
		if search.IsExtensionKey(node.Key) {
			q.IgnoreUnmapped()
		}
		return q, nil
	}

	return nil, fmt.Errorf("%w: %T", ErrUnsupportedNodeType, node)
}

// dateTimeNodeQuery turns a date time node into a range query.
func dateTimeNodeQuery(node *ast.DateTimeNode) (osu.Builder, error) {
	if node.Operator == nil {
		return nil, fmt.Errorf("date time node without operator: %w", ErrUnsupportedNodeType)
	}

	query := osu.NewRangeQuery[time.Time](node.Key)

	switch node.Operator.Value {
	case ">":
		return query.Gt(node.Value), nil
	case ">=":
		return query.Gte(node.Value), nil
	case "<":
		return query.Lt(node.Value), nil
	case "<=":
		return query.Lte(node.Value), nil
	}

	return nil, fmt.Errorf("unsupported operator %s for date time node: %w", node.Operator.Value, ErrUnsupportedNodeType)
}

func numberNodeQuery(node *ast.NumberNode) (osu.Builder, error) {
	if node.Operator == nil {
		return nil, fmt.Errorf("number node without operator: %w", ErrUnsupportedNodeType)
	}

	field := node.Key
	if stem, ok := search.ExtensionProperty(node.Key); ok {
		field = search.ExtensionNumberField(stem)
	} else if !query.FieldIsNumeric(node.Key) {
		return osu.NewMatchNoneQuery(), nil
	}

	query := osu.NewRangeQuery[float64](field)

	switch node.Operator.Value {
	case ">":
		return query.Gt(node.Value), nil
	case ">=":
		return query.Gte(node.Value), nil
	case "<":
		return query.Lt(node.Value), nil
	case "<=":
		return query.Lte(node.Value), nil
	}

	return nil, fmt.Errorf("unsupported operator %s for number node: %w", node.Operator.Value, ErrUnsupportedNodeType)
}

// extensionTextQuery answers a text restriction on an extension property. The
// index does not know which type a property has, so the value is looked up as
// text and, when it reads as a number, as a number too: priority:3 finds the
// number 3 and the string "3".
func extensionTextQuery(node *ast.StringNode) osu.Builder {
	stem, ok := search.ExtensionProperty(node.Key)
	if !ok {
		return osu.NewMatchNoneQuery()
	}

	field, value := search.ExtensionLowercaseField(stem), strings.ToLower(node.Value)
	var text osu.Builder = osu.NewTermQuery[string](field).Value(value)
	if strings.ContainsAny(value, "*?") {
		// a backslash escapes the next character in a wildcard pattern, the
		// value means a plain one
		text = osu.NewWildcardQuery(field).Value(strings.ReplaceAll(value, `\`, `\\`))
	}

	v, isNumber := query.ParseNumber(node.Value)
	if !isNumber {
		return text
	}
	return osu.NewBoolQuery().
		Params(&osu.BoolQueryParams{MinimumShouldMatch: 1}).
		Should(text, osu.NewTermQuery[float64](search.ExtensionNumberField(stem)).Value(v))
}

// extensionBoolQuery matches the boolean and the string that spells it
func extensionBoolQuery(node *ast.BooleanNode) osu.Builder {
	stem, ok := search.ExtensionProperty(node.Key)
	if !ok {
		return osu.NewMatchNoneQuery()
	}
	return osu.NewBoolQuery().
		Params(&osu.BoolQueryParams{MinimumShouldMatch: 1}).
		Should(
			osu.NewTermQuery[bool](search.ExtensionBoolField(stem)).Value(node.Value),
			osu.NewTermQuery[string](search.ExtensionLowercaseField(stem)).Value(strconv.FormatBool(node.Value)),
		)
}
