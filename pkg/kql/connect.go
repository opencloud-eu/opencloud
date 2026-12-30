package kql

import (
	"strings"

	"github.com/opencloud-eu/opencloud/pkg/ast"
)

// connectValidNodes validates the nodes of one level as they were written and
// joins them afterwards: joined, the restrictions on one property sit in a
// group of their own, out of sight of the validation.
func connectValidNodes(groupKey string, nodes []ast.Node) ([]ast.Node, error) {
	if err := validateNodes(groupKey, nodes); err != nil {
		return nil, err
	}

	return connectNodes(nodes...), nil
}

// connectNodes joins the nodes of one level that have no operator between
// them. The implicit operator ranks below AND and OR: it joins its operands
// with AND, and those that are a single restriction on the same property with
// OR, wherever they stand.
//
//	author:"John Smith" filetype:docx author:"Jane Smith"
//	(author:"John Smith" OR author:"Jane Smith") AND filetype:docx
func connectNodes(nodes ...ast.Node) []ast.Node {
	operands := implicitOperands(nodes)
	if len(operands) <= 1 {
		return nodes
	}

	var conjuncts [][]ast.Node
	sameProperty := map[string]int{}
	for _, operand := range operands {
		property := restrictedProperty(operand)
		if i, ok := sameProperty[property]; ok {
			conjuncts[i] = append(append(conjuncts[i], implicitOperator(BoolOR)), operand...)
			continue
		}
		if property != "" {
			sameProperty[property] = len(conjuncts)
		}
		conjuncts = append(conjuncts, operand)
	}
	if len(conjuncts) == 1 {
		return conjuncts[0]
	}

	var connected []ast.Node
	for i, conjunct := range conjuncts {
		if i > 0 {
			connected = append(connected, implicitOperator(BoolAND))
		}
		if containsOR(conjunct) {
			connected = append(connected, &ast.GroupNode{Base: implicitBase("implicit group"), Nodes: conjunct})
			continue
		}
		connected = append(connected, conjunct...)
	}

	return connected
}

// implicitOperands splits the nodes wherever two operands follow each other
// without AND or OR. A NOT belongs to the operand behind it.
func implicitOperands(nodes []ast.Node) [][]ast.Node {
	var operands [][]ast.Node
	for _, node := range nodes {
		operator, isOperator := node.(*ast.OperatorNode)
		binary := isOperator && operator.Value != BoolNOT
		last := len(operands) - 1
		if last < 0 || (!binary && !endsWithOperator(operands[last])) {
			operands = append(operands, nil)
			last++
		}
		operands[last] = append(operands[last], node)
	}

	return operands
}

// restrictedProperty returns the property of an operand that is a single
// restriction, brackets around it included.
func restrictedProperty(operand []ast.Node) string {
	if len(operand) != 1 {
		return ""
	}
	if group, ok := operand[0].(*ast.GroupNode); ok && group.Key == "" {
		return restrictedProperty(group.Nodes)
	}

	return strings.ToLower(ast.NodeKey(operand[0]))
}

func endsWithOperator(nodes []ast.Node) bool {
	_, ok := nodes[len(nodes)-1].(*ast.OperatorNode)
	return ok
}

func containsOR(nodes []ast.Node) bool {
	for _, node := range nodes {
		if operator, ok := node.(*ast.OperatorNode); ok && operator.Value == BoolOR {
			return true
		}
	}

	return false
}

func implicitOperator(value string) *ast.OperatorNode {
	return &ast.OperatorNode{Base: implicitBase("implicitly operator"), Value: value}
}

func implicitBase(source string) *ast.Base {
	return &ast.Base{Loc: &ast.Location{Source: &source}}
}
