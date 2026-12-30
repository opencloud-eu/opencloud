package kql

import (
	"github.com/opencloud-eu/opencloud/pkg/ast"
)

// validateNodes checks the nodes of one level, groupKey is the key of the
// group they stand in.
func validateNodes(groupKey string, nodes []ast.Node) error {
	if err := validateOperators(nodes); err != nil {
		return err
	}

	if groupKey != "" {
		for _, node := range nodes {
			if ast.NodeKey(node) != "" {
				return &NamedGroupInvalidNodesError{Node: node}
			}
		}
	}

	return nil
}

func validateOperators(nodes []ast.Node) error {
	for i, node := range nodes {
		op, ok := node.(*ast.OperatorNode)
		if !ok {
			continue
		}

		switch op.Value {
		case BoolAND, BoolOR:
			if i == 0 {
				return &DanglingOperatorError{Node: op}
			}
			if _, prevIsOperator := nodes[i-1].(*ast.OperatorNode); prevIsOperator {
				return &DanglingOperatorError{Node: op}
			}
		}

		if i == len(nodes)-1 {
			return &DanglingOperatorError{Node: op}
		}
	}

	return nil
}
