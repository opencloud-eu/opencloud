package kql_test

import (
	"strings"
	"testing"
	"time"

	"github.com/jinzhu/now"
	"github.com/opencloud-eu/opencloud/pkg/ast"
	"github.com/opencloud-eu/opencloud/pkg/ast/test"
	"github.com/opencloud-eu/opencloud/pkg/kql"
	tAssert "github.com/stretchr/testify/assert"
)

func TestParse_Spec(t *testing.T) {
	// SPEC //////////////////////////////////////////////////////////////////////////////
	//
	// https://msopenspecs.azureedge.net/files/MS-KQL/%5bMS-KQL%5d.pdf
	// https://learn.microsoft.com/en-us/openspecs/sharepoint_protocols/ms-kql/3bbf06cd-8fc1-4277-bd92-8661ccd3c9b0
	// https://learn.microsoft.com/en-us/sharepoint/dev/general-development/keyword-query-language-kql-syntax-reference
	tests := []testCase{
		// 2.1.2 AND Operator
		// 3.1.2 AND Operator
		{
			name: `cat AND dog`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "dog"},
				},
			},
		},
		{
			name: `AND`,
			error: kql.DanglingOperatorError{
				Node: &ast.OperatorNode{Value: kql.BoolAND},
			},
		},
		{
			name: `AND cat AND dog`,
			error: kql.DanglingOperatorError{
				Node: &ast.OperatorNode{Value: kql.BoolAND},
			},
		},
		// 2.1.6 NOT Operator
		// 3.1.6 NOT Operator
		{
			name: `cat NOT dog`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.OperatorNode{Value: kql.BoolNOT},
					&ast.StringNode{Value: "dog"},
				},
			},
		},
		{
			name: `NOT dog`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.OperatorNode{Value: kql.BoolNOT},
					&ast.StringNode{Value: "dog"},
				},
			},
		},
		// 2.1.8 OR Operator
		// 3.1.8 OR Operator
		{
			name: `cat OR dog`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.StringNode{Value: "dog"},
				},
			},
		},
		{
			name: `OR`,
			error: kql.DanglingOperatorError{
				Node: &ast.OperatorNode{Value: kql.BoolOR},
			},
		},
		{
			name: `OR cat AND dog`,
			error: kql.DanglingOperatorError{
				Node: &ast.OperatorNode{Value: kql.BoolOR},
			},
		},
		// 3.1.11 Implicit Operator
		{
			name: `cat dog`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "dog"},
				},
			},
		},
		{
			name: `cat AND (dog OR fox)`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.GroupNode{Nodes: []ast.Node{
						&ast.StringNode{Value: "dog"},
						&ast.OperatorNode{Value: kql.BoolOR},
						&ast.StringNode{Value: "fox"},
					}},
				},
			},
		},
		{
			name: `cat (dog OR fox)`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.GroupNode{Nodes: []ast.Node{
						&ast.StringNode{Value: "dog"},
						&ast.OperatorNode{Value: kql.BoolOR},
						&ast.StringNode{Value: "fox"},
					}},
				},
			},
		},
		// a word directly in front of a group is a word, only "key:(" and "key=(" name the group
		{
			name: `cat(dog OR fox)`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.GroupNode{Nodes: []ast.Node{
						&ast.StringNode{Value: "dog"},
						&ast.OperatorNode{Value: kql.BoolOR},
						&ast.StringNode{Value: "fox"},
					}},
				},
			},
		},
		{
			name: `name:cat(dog)`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "name", Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.GroupNode{Nodes: []ast.Node{
						&ast.StringNode{Value: "dog"},
					}},
				},
			},
		},
		{
			name: `NOT(dog)`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.OperatorNode{Value: kql.BoolNOT},
					&ast.GroupNode{Nodes: []ast.Node{
						&ast.StringNode{Value: "dog"},
					}},
				},
			},
		},
		{
			name: `cat AND(dog)`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.GroupNode{Nodes: []ast.Node{
						&ast.StringNode{Value: "dog"},
					}},
				},
			},
		},
		{
			name: `cat OR(dog)`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.GroupNode{Nodes: []ast.Node{
						&ast.StringNode{Value: "dog"},
					}},
				},
			},
		},
		// a keyword is only an operator when the word ends there
		{
			name: `NOTHING`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "NOTHING"},
				},
			},
		},
		{
			name: `cat ORANGE`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "ORANGE"},
				},
			},
		},
		{
			name: `ANDROID(dog)`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "ANDROID"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.GroupNode{Nodes: []ast.Node{
						&ast.StringNode{Value: "dog"},
					}},
				},
			},
		},
		{
			name: `cat NOT"dog"`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.OperatorNode{Value: kql.BoolNOT},
					&ast.StringNode{Value: "dog"},
				},
			},
		},
		{
			name: `name=(cat OR dog)`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.GroupNode{Key: "name", Nodes: []ast.Node{
						&ast.StringNode{Value: "cat"},
						&ast.OperatorNode{Value: kql.BoolOR},
						&ast.StringNode{Value: "dog"},
					}},
				},
			},
		},
		// 2.1.12 Parentheses
		// 3.1.12 Parentheses
		{
			name: `(cat OR dog) AND fox`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.GroupNode{Nodes: []ast.Node{
						&ast.StringNode{Value: "cat"},
						&ast.OperatorNode{Value: kql.BoolOR},
						&ast.StringNode{Value: "dog"},
					}},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "fox"},
				},
			},
		},
		{
			name: `author="John Smith"`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "author", Value: "John Smith", Exact: true},
				},
			},
		},
		{
			name: `filename=budget.xlsx`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "filename", Value: "budget.xlsx", Exact: true},
				},
			},
		},
		// 3.2.3 Implicit Operator for Property Restriction
		{
			name: `author:"John Smith" filetype:docx`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "author", Value: "John Smith"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Key: "filetype", Value: "docx"},
				},
			},
		},
		{
			name: `author:"John Smith" AND filetype:docx`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "author", Value: "John Smith"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Key: "filetype", Value: "docx"},
				},
			},
		},
		{
			name: `author:"John Smith" author:"Jane Smith"`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "author", Value: "John Smith"},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.StringNode{Key: "author", Value: "Jane Smith"},
				},
			},
		},
		{
			name: `author:"John Smith" OR author:"Jane Smith"`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "author", Value: "John Smith"},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.StringNode{Key: "author", Value: "Jane Smith"},
				},
			},
		},
		{
			name: `cat filetype:docx`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Key: "filetype", Value: "docx"},
				},
			},
		},
		{
			name: `cat AND filetype:docx`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Key: "filetype", Value: "docx"},
				},
			},
		},
		// 3.3.1.1.1 Implicit AND Operator
		{
			name: `cat +dog`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "dog"},
				},
			},
		},
		{
			name: `cat AND dog`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "dog"},
				},
			},
		},
		{
			name: `cat -dog`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.OperatorNode{Value: kql.BoolNOT},
					&ast.StringNode{Value: "dog"},
				},
			},
		},
		{
			name: `cat AND NOT dog`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.OperatorNode{Value: kql.BoolNOT},
					&ast.StringNode{Value: "dog"},
				},
			},
		},
		{
			name: `cat +dog -fox`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "dog"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.OperatorNode{Value: kql.BoolNOT},
					&ast.StringNode{Value: "fox"},
				},
			},
		},
		{
			name: `cat AND dog AND NOT fox`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "dog"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.OperatorNode{Value: kql.BoolNOT},
					&ast.StringNode{Value: "fox"},
				},
			},
		},
		{
			name: `cat dog +fox`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "dog"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "fox"},
				},
			},
		},
		{
			name: `fox OR (fox AND (cat OR dog))`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "fox"},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.GroupNode{Nodes: []ast.Node{
						&ast.StringNode{Value: "fox"},
						&ast.OperatorNode{Value: kql.BoolAND},
						&ast.GroupNode{Nodes: []ast.Node{
							&ast.StringNode{Value: "cat"},
							&ast.OperatorNode{Value: kql.BoolOR},
							&ast.StringNode{Value: "dog"},
						}},
					}},
				},
			},
		},
		{
			name: `cat dog -fox`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "dog"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.OperatorNode{Value: kql.BoolNOT},
					&ast.StringNode{Value: "fox"},
				},
			},
		},
		{
			name: `(NOT fox) AND (cat OR dog)`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.GroupNode{Nodes: []ast.Node{
						&ast.OperatorNode{Value: kql.BoolNOT},
						&ast.StringNode{Value: "fox"},
					}},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.GroupNode{Nodes: []ast.Node{
						&ast.StringNode{Value: "cat"},
						&ast.OperatorNode{Value: kql.BoolOR},
						&ast.StringNode{Value: "dog"},
					}},
				},
			},
		},
		{
			name: `cat +dog -fox`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "dog"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.OperatorNode{Value: kql.BoolNOT},
					&ast.StringNode{Value: "fox"},
				},
			},
		},
		{
			name: `(NOT fox) AND (dog OR (dog AND cat))`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.GroupNode{Nodes: []ast.Node{
						&ast.OperatorNode{Value: kql.BoolNOT},
						&ast.StringNode{Value: "fox"},
					}},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.GroupNode{Nodes: []ast.Node{
						&ast.StringNode{Value: "dog"},
						&ast.OperatorNode{Value: kql.BoolOR},
						&ast.GroupNode{Nodes: []ast.Node{
							&ast.StringNode{Value: "dog"},
							&ast.OperatorNode{Value: kql.BoolAND},
							&ast.StringNode{Value: "cat"},
						}},
					}},
				},
			},
		},
		// 2.3.5 Date Tokens
		// 3.3.5 Date Tokens
		{
			name: `Modified:2023-09-05`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Modified",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-09-05"),
						Until:    mustParseTime(t, "2023-09-05 23:59:59.999999999"),
					},
				},
			},
		},
		{
			name: `Modified:"2008-01-29"`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Modified",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2008-01-29"),
						Until:    mustParseTime(t, "2008-01-29 23:59:59.999999999"),
					},
				},
			},
		},
		{
			name:  `Modified:today`,
			patch: patchNow(t, "2023-09-10"),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Modified",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-09-10"),
						Until:    mustParseTime(t, "2023-09-10 23:59:59.999999999"),
					},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			testKQL(t, tc)
		})
	}
}

func TestParse_NumberRestrictionNode(t *testing.T) {
	tests := []testCase{
		{
			name: "format",
			query: join([]string{
				`size>100`,
				`size>"100"`,
				`size>=15.5`,
				`size<100`,
				`size<=100`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.NumberNode{
						Key:      "size",
						Operator: &ast.OperatorNode{Value: ">"},
						Value:    100,
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.NumberNode{
						Key:      "size",
						Operator: &ast.OperatorNode{Value: ">"},
						Value:    100,
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.NumberNode{
						Key:      "size",
						Operator: &ast.OperatorNode{Value: ">="},
						Value:    15.5,
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.NumberNode{
						Key:      "size",
						Operator: &ast.OperatorNode{Value: "<"},
						Value:    100,
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.NumberNode{
						Key:      "size",
						Operator: &ast.OperatorNode{Value: "<="},
						Value:    100,
					},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			testKQL(t, tc)
		})
	}
}

func TestParse_DateTimeRestrictionNode(t *testing.T) {
	tests := []testCase{
		{
			name: "format",
			query: join([]string{
				`Mtime:"2023-09-05T08:42:11.23554+02:00"`,
				`Mtime:2023-09-05T08:42:11.23554+02:00`,
				`Mtime="2023-09-05T08:42:11.23554+02:00"`,
				`Mtime=2023-09-05T08:42:11.23554+02:00`,
				`Mtime<"2023-09-05T08:42:11.23554+02:00"`,
				`Mtime<2023-09-05T08:42:11.23554+02:00`,
				`Mtime<="2023-09-05T08:42:11.23554+02:00"`,
				`Mtime<=2023-09-05T08:42:11.23554+02:00`,
				`Mtime>"2023-09-05T08:42:11.23554+02:00"`,
				`Mtime>2023-09-05T08:42:11.23554+02:00`,
				`Mtime>="2023-09-05T08:42:11.23554+02:00"`,
				`Mtime>=2023-09-05T08:42:11.23554+02:00`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-09-05T08:42:11.23554+02:00"),
						Until:    mustParseTime(t, "2023-09-05T08:42:11.235549999+02:00"),
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-09-05T08:42:11.23554+02:00"),
						Until:    mustParseTime(t, "2023-09-05T08:42:11.235549999+02:00"),
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: "="},
						Value:    mustParseTime(t, "2023-09-05T08:42:11.23554+02:00"),
						Until:    mustParseTime(t, "2023-09-05T08:42:11.235549999+02:00"),
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: "="},
						Value:    mustParseTime(t, "2023-09-05T08:42:11.23554+02:00"),
						Until:    mustParseTime(t, "2023-09-05T08:42:11.235549999+02:00"),
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: "<"},
						Value:    mustParseTime(t, "2023-09-05T08:42:11.23554+02:00"),
						Until:    mustParseTime(t, "2023-09-05T08:42:11.235549999+02:00"),
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: "<"},
						Value:    mustParseTime(t, "2023-09-05T08:42:11.23554+02:00"),
						Until:    mustParseTime(t, "2023-09-05T08:42:11.235549999+02:00"),
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: "<="},
						Value:    mustParseTime(t, "2023-09-05T08:42:11.23554+02:00"),
						Until:    mustParseTime(t, "2023-09-05T08:42:11.235549999+02:00"),
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: "<="},
						Value:    mustParseTime(t, "2023-09-05T08:42:11.23554+02:00"),
						Until:    mustParseTime(t, "2023-09-05T08:42:11.235549999+02:00"),
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ">"},
						Value:    mustParseTime(t, "2023-09-05T08:42:11.23554+02:00"),
						Until:    mustParseTime(t, "2023-09-05T08:42:11.235549999+02:00"),
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ">"},
						Value:    mustParseTime(t, "2023-09-05T08:42:11.23554+02:00"),
						Until:    mustParseTime(t, "2023-09-05T08:42:11.235549999+02:00"),
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ">="},
						Value:    mustParseTime(t, "2023-09-05T08:42:11.23554+02:00"),
						Until:    mustParseTime(t, "2023-09-05T08:42:11.235549999+02:00"),
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ">="},
						Value:    mustParseTime(t, "2023-09-05T08:42:11.23554+02:00"),
						Until:    mustParseTime(t, "2023-09-05T08:42:11.235549999+02:00"),
					},
				},
			},
		},
		{
			name: "equality spans the written precision",
			query: join([]string{
				`Mtime:2023-09-05T08:42:11+02:00`,
				`Mtime:2023-09-05T08:42:11.235+02:00`,
				`Mtime:2023-09-05T08:42:11.235541234+02:00`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-09-05T08:42:11+02:00"),
						Until:    mustParseTime(t, "2023-09-05T08:42:11.999999999+02:00"),
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-09-05T08:42:11.235+02:00"),
						Until:    mustParseTime(t, "2023-09-05T08:42:11.235999999+02:00"),
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-09-05T08:42:11.235541234+02:00"),
						Until:    mustParseTime(t, "2023-09-05T08:42:11.235541234+02:00"),
					},
				},
			},
		},
		{
			name:  "a fraction of any length keeps the minute and second as written",
			query: `Mtime:2023-09-05T08:00:00.5+02:00`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    time.Date(2023, 9, 5, 6, 0, 0, 500000000, time.UTC),
						Until:    time.Date(2023, 9, 5, 6, 0, 0, 599999999, time.UTC),
					},
				},
			},
		},
		{
			name: "a date and time without a zone is UTC",
			query: join([]string{
				`Mtime:2023-09-05T08:42:11`,
				`Mtime="2023-09-05T08:42:11.5"`,
				`Mtime>=2023-09-05T08:42:11`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    time.Date(2023, 9, 5, 8, 42, 11, 0, time.UTC),
						Until:    time.Date(2023, 9, 5, 8, 42, 11, 999999999, time.UTC),
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: "="},
						Value:    time.Date(2023, 9, 5, 8, 42, 11, 500000000, time.UTC),
						Until:    time.Date(2023, 9, 5, 8, 42, 11, 599999999, time.UTC),
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ">="},
						Value:    time.Date(2023, 9, 5, 8, 42, 11, 0, time.UTC),
						Until:    time.Date(2023, 9, 5, 8, 42, 11, 999999999, time.UTC),
					},
				},
			},
		},
		{
			name:  "a date and time followed by more is text",
			query: `Mtime:2023-09-05T08:42:11x`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "Mtime", Value: "2023-09-05T08:42:11x"},
				},
			},
		},
		{
			name: "a comparison gets the span of its value too",
			query: join([]string{
				`Mtime<=2023-09-05`,
				`Mtime>2023-09-05T08:42:11+02:00`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: "<="},
						Value:    time.Date(2023, 9, 5, 0, 0, 0, 0, time.Local),
						Until:    time.Date(2023, 9, 5, 23, 59, 59, 999999999, time.Local),
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ">"},
						Value:    mustParseTime(t, "2023-09-05T08:42:11+02:00"),
						Until:    mustParseTime(t, "2023-09-05T08:42:11.999999999+02:00"),
					},
				},
			},
		},
		{
			name:  "NaturalLanguage DateTimeNode - today",
			patch: setWorldClock(t, "2023-09-10"),
			query: join([]string{
				`Mtime:today`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-09-10"),
						Until:    mustParseTime(t, "2023-09-10 23:59:59.999999999"),
					},
				},
			},
		},
		{
			name:  "NaturalLanguage DateTimeNode - yesterday",
			patch: setWorldClock(t, "2023-09-10"),
			query: join([]string{
				`Mtime:yesterday`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-09-09"),
						Until:    mustParseTime(t, "2023-09-09 23:59:59.999999999"),
					},
				},
			},
		},
		{
			name:  "NaturalLanguage DateTimeNode - yesterday - the beginning of the month",
			patch: setWorldClock(t, "2023-09-01"),
			query: join([]string{
				`Mtime:yesterday`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-08-31"),
						Until:    mustParseTime(t, "2023-08-31 23:59:59.999999999"),
					},
				},
			},
		},
		{
			name:  "NaturalLanguage DateTimeNode - this week",
			patch: setWorldClock(t, "2023-09-06"),
			query: join([]string{
				`Mtime:"this week"`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-09-04"),
						Until:    mustParseTime(t, "2023-09-10 23:59:59.999999999"),
					},
				},
			},
		},
		{
			name:  "NaturalLanguage DateTimeNode - last week",
			patch: setWorldClock(t, "2023-09-06"),
			query: join([]string{
				`Mtime:"last week"`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-08-28"),
						Until:    mustParseTime(t, "2023-09-03 23:59:59.999999999"),
					},
				},
			},
		},
		{
			name:  "NaturalLanguage DateTimeNode - last 7 days",
			patch: setWorldClock(t, "2023-09-06"),
			query: join([]string{
				`Mtime:"last 7 days"`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-08-31"),
						Until:    mustParseTime(t, "2023-09-06 23:59:59.999999999"),
					},
				},
			},
		},
		{
			name:  "NaturalLanguage DateTimeNode - this month",
			patch: setWorldClock(t, "2023-09-02"),
			query: join([]string{
				`Mtime:"this month"`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-09-01"),
						Until:    mustParseTime(t, "2023-09-30 23:59:59.999999999"),
					},
				},
			},
		},
		{
			name:  "NaturalLanguage DateTimeNode - last month",
			patch: setWorldClock(t, "2023-09-02"),
			query: join([]string{
				`Mtime:"last month"`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-08-01"),
						Until:    mustParseTime(t, "2023-08-31 23:59:59.999999999"),
					},
				},
			},
		},
		{
			name:  "NaturalLanguage DateTimeNode - last month - edge case when last day of the month",
			patch: setWorldClock(t, "2023-10-31"),
			query: join([]string{
				`Mtime:"last month"`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-09-01"),
						Until:    mustParseTime(t, "2023-09-30 23:59:59.999999999"),
					},
				},
			},
		},
		{
			name:  "NaturalLanguage DateTimeNode - last month - edge case when last day of the month",
			patch: setWorldClock(t, "2023-03-31"),
			query: join([]string{
				`Mtime:"last month"`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-02-01"),
						Until:    mustParseTime(t, "2023-02-28 23:59:59.999999999"),
					},
				},
			},
		},
		{
			name:  "NaturalLanguage DateTimeNode - last month - edge case when last day of the month",
			patch: setWorldClock(t, "2024-03-31"),
			query: join([]string{
				`Mtime:"last month"`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2024-02-01"),
						Until:    mustParseTime(t, "2024-02-29 23:59:59.999999999"),
					},
				},
			},
		},
		{
			name:  "NaturalLanguage DateTimeNode - last month - the beginning of the year",
			patch: setWorldClock(t, "2023-01-01"),
			query: join([]string{
				`Mtime:"last month"`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2022-12-01"),
						Until:    mustParseTime(t, "2022-12-31 23:59:59.999999999"),
					},
				},
			},
		},
		{
			name:  "NaturalLanguage DateTimeNode - last 30 days",
			patch: setWorldClock(t, "2023-09-06"),
			query: join([]string{
				`Mtime:"last 30 days"`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-08-08"),
						Until:    mustParseTime(t, "2023-09-06 23:59:59.999999999"),
					},
				},
			},
		},
		{
			name:  "NaturalLanguage DateTimeNode - this year",
			patch: setWorldClock(t, "2023-06-18"),
			query: join([]string{
				`Mtime:"this year"`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-01-01"),
						Until:    mustParseTime(t, "2023-12-31 23:59:59.999999999"),
					},
				},
			},
		},
		{
			name:  "NaturalLanguage DateTimeNode - last year",
			patch: setWorldClock(t, "2023-01-01"),
			query: join([]string{
				`Mtime:"last year"`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Mtime",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2022-01-01"),
						Until:    mustParseTime(t, "2022-12-31 23:59:59.999999999"),
					},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			testKQL(t, tc)
		})
	}
}

func TestParse_Errors(t *testing.T) {
	tests := []testCase{
		{
			query: "animal:(mammal:cat mammal:dog reptile:turtle)",
			error: kql.NamedGroupInvalidNodesError{
				Node: &ast.StringNode{Key: "mammal", Value: "cat"},
			},
		},
		{
			query: "animal:(cat mammal:dog turtle)",
			error: kql.NamedGroupInvalidNodesError{
				Node: &ast.StringNode{Key: "mammal", Value: "dog"},
			},
		},
		{
			query: "animal:(size>5)",
			error: kql.NamedGroupInvalidNodesError{
				Node: &ast.NumberNode{Key: "size", Operator: &ast.OperatorNode{Value: ">"}, Value: 5},
			},
		},
		{
			query: "animal:(AND cat)",
			error: kql.DanglingOperatorError{
				Node: &ast.OperatorNode{Value: kql.BoolAND},
			},
		},
		{
			query: "animal:(OR cat)",
			error: kql.DanglingOperatorError{
				Node: &ast.OperatorNode{Value: kql.BoolOR},
			},
		},
		{
			query: "(AND cat)",
			error: kql.DanglingOperatorError{
				Node: &ast.OperatorNode{Value: kql.BoolAND},
			},
		},
		{
			query: "(OR cat)",
			error: kql.DanglingOperatorError{
				Node: &ast.OperatorNode{Value: kql.BoolOR},
			},
		},
		{
			query: `cat AND`,
			error: kql.DanglingOperatorError{
				Node: &ast.OperatorNode{Value: kql.BoolAND},
			},
		},
		{
			query: `cat NOT`,
			error: kql.DanglingOperatorError{
				Node: &ast.OperatorNode{Value: kql.BoolNOT},
			},
		},
		{
			query: `cat AND OR dog`,
			error: kql.DanglingOperatorError{
				Node: &ast.OperatorNode{Value: kql.BoolOR},
			},
		},
		{
			query: `cat NOT AND dog`,
			error: kql.DanglingOperatorError{
				Node: &ast.OperatorNode{Value: kql.BoolAND},
			},
		},
		{
			query: `cat AND (dog NOT)`,
			error: kql.DanglingOperatorError{
				Node: &ast.OperatorNode{Value: kql.BoolNOT},
			},
		},
		{
			query: `cat dog`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "dog"},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			testKQL(t, tc)
		})
	}
}

func TestParse_DottedKey(t *testing.T) {
	tests := []testCase{
		// TextPropertyRestrictionNode with a dotted key.
		{
			name: `audio.artist:Motörhead`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "audio.artist", Value: "Motörhead"},
				},
			},
		},
		// Multi-level key exercises the ("." Char+)* Kleene in the Key rule.
		{
			name: `foo.bar.baz:qux`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "foo.bar.baz", Value: "qux"},
				},
			},
		},
		// GroupNode also uses the Key rule.
		{
			name: `audio.artist:("Motörhead" OR Beatles)`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.GroupNode{
						Key: "audio.artist",
						Nodes: []ast.Node{
							&ast.StringNode{Value: "Motörhead"},
							&ast.OperatorNode{Value: kql.BoolOR},
							&ast.StringNode{Value: "Beatles"},
						},
					},
				},
			},
		},
		// A dot on the value side is still a literal character.
		{
			name: `name:foo.bar`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "name", Value: "foo.bar"},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			testKQL(t, tc)
		})
	}
}

func TestParse_Quoting(t *testing.T) {
	tests := []testCase{
		// 2.3.1 String Tokens: a double quote inside the quotes is written as two
		{
			name: `name:"*""Quote""*"`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "name", Value: `*"Quote"*`},
				},
			},
		},
		{
			name: `content:"""Quotewort"""`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "content", Value: `"Quotewort"`},
				},
			},
		},
		{
			name: `name=""""`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "name", Value: `"`, Exact: true},
				},
			},
		},
		{
			name: `"say ""hi"" twice"`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: `say "hi" twice`},
				},
			},
		},
		// two quotes right after each other are one value, not two phrases
		{
			name: `"a""b"`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: `a"b`},
				},
			},
		},
		{
			name: `"a" "b"`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "a"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "b"},
				},
			},
		},
		{
			name: `name:""`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "name", Value: ""},
				},
			},
		},
		// a backslash is a plain character, it escapes nothing
		{
			name: `content:"foo\"`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "content", Value: `foo\`},
				},
			},
		},
		{
			name: `name:"C:\temp\new"`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "name", Value: `C:\temp\new`},
				},
			},
		},
		{
			name: `name:back\slash`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "name", Value: `back\slash`},
				},
			},
		},
		// so is a slash
		{
			name: `mediatype:image/png`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "mediatype", Value: "image/png"},
				},
			},
		},
		{
			name: `path:"./a/b c"`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "path", Value: "./a/b c"},
				},
			},
		},
		// quotes keep spaces, parentheses, colons and operator words in the value
		{
			name: `name:"a (b) c:d OR e"`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "name", Value: "a (b) c:d OR e"},
				},
			},
		},
		// a date, number or boolean has to be the whole value, otherwise it's text
		{
			name: `name:"2024-01-01""foo"""`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "name", Value: `2024-01-01"foo"`},
				},
			},
		},
		{
			name: `name:"today""s"""`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "name", Value: `today"s"`},
				},
			},
		},
		{
			name: `name:2024-01-01foo`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "name", Value: "2024-01-01foo"},
				},
			},
		},
		{
			name: `name:todays_report`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "name", Value: "todays_report"},
				},
			},
		},
		{
			name: `name:trueish`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Key: "name", Value: "trueish"},
				},
			},
		},
		{
			name: `size>100abc`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "size>100abc"},
				},
			},
		},
		{
			name: `Modified:"2023-09-05"foo`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.DateTimeNode{
						Key:      "Modified",
						Operator: &ast.OperatorNode{Value: ":"},
						Value:    mustParseTime(t, "2023-09-05"),
						Until:    mustParseTime(t, "2023-09-05 23:59:59.999999999"),
					},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "foo"},
				},
			},
		},
		// a quote inside an unquoted value is an error, see TestBuild_ValidationErrors
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			testKQL(t, tc)
		})
	}
}

func TestParse_ImplicitOperator(t *testing.T) {
	tagA := &ast.StringNode{Key: "tag", Value: "a"}
	tagB := &ast.StringNode{Key: "tag", Value: "b"}
	tagC := &ast.StringNode{Key: "tag", Value: "c"}
	nameX := &ast.StringNode{Key: "name", Value: "x"}
	and := &ast.OperatorNode{Value: kql.BoolAND}
	or := &ast.OperatorNode{Value: kql.BoolOR}
	not := &ast.OperatorNode{Value: kql.BoolNOT}
	group := func(nodes ...ast.Node) *ast.GroupNode { return &ast.GroupNode{Nodes: nodes} }

	sizeAbove := &ast.NumberNode{Key: "size", Operator: &ast.OperatorNode{Value: ">"}, Value: 100}
	sizeBelow := &ast.NumberNode{Key: "size", Operator: &ast.OperatorNode{Value: "<"}, Value: 50}

	day := func(date string) *ast.DateTimeNode {
		return &ast.DateTimeNode{
			Key:      "mtime",
			Operator: &ast.OperatorNode{Value: ":"},
			Value:    mustParseTime(t, date),
			Until:    mustParseTime(t, date+" 23:59:59.999999999"),
		}
	}

	tests := []testCase{
		{
			name:  `mtime:today mtime:yesterday`,
			patch: patchNow(t, "2023-09-10"),
			ast:   &ast.Ast{Nodes: []ast.Node{day("2023-09-10"), or, day("2023-09-09")}},
		},
		{
			name:  `mtime:today name:x mtime:2020-01-01`,
			patch: patchNow(t, "2023-09-10"),
			ast:   &ast.Ast{Nodes: []ast.Node{group(day("2023-09-10"), or, day("2020-01-01")), and, nameX}},
		},
		{
			name: `tag:a tag:b`,
			ast:  &ast.Ast{Nodes: []ast.Node{tagA, or, tagB}},
		},
		{
			name: `size>100 size<50`,
			ast:  &ast.Ast{Nodes: []ast.Node{sizeAbove, or, sizeBelow}},
		},
		{
			name: `size>100 name:x size<50`,
			ast:  &ast.Ast{Nodes: []ast.Node{group(sizeAbove, or, sizeBelow), and, nameX}},
		},
		{
			name: `size>100 AND size<50`,
			ast:  &ast.Ast{Nodes: []ast.Node{sizeAbove, and, sizeBelow}},
		},
		{
			name: `tag:a name:x`,
			ast:  &ast.Ast{Nodes: []ast.Node{tagA, and, nameX}},
		},
		{
			name: `tag:a tag:b name:x`,
			ast:  &ast.Ast{Nodes: []ast.Node{group(tagA, or, tagB), and, nameX}},
		},
		{
			name: `name:x tag:a tag:b`,
			ast:  &ast.Ast{Nodes: []ast.Node{nameX, and, group(tagA, or, tagB)}},
		},
		{
			name: `tag:a name:x tag:b`,
			ast:  &ast.Ast{Nodes: []ast.Node{group(tagA, or, tagB), and, nameX}},
		},
		{
			name: `tag:a OR tag:b name:x`,
			ast:  &ast.Ast{Nodes: []ast.Node{group(tagA, or, tagB), and, nameX}},
		},
		{
			name: `name:x tag:a OR tag:b`,
			ast:  &ast.Ast{Nodes: []ast.Node{nameX, and, group(tagA, or, tagB)}},
		},
		{
			name: `tag:a tag:b AND name:x`,
			ast:  &ast.Ast{Nodes: []ast.Node{tagA, and, tagB, and, nameX}},
		},
		{
			name: `tag:a OR tag:c tag:b`,
			ast:  &ast.Ast{Nodes: []ast.Node{group(tagA, or, tagC), and, tagB}},
		},
		{
			name: `tag:a tag:b -tag:a`,
			ast:  &ast.Ast{Nodes: []ast.Node{group(tagA, or, tagB), and, not, tagA}},
		},
		{
			name: `tag:a -name:x tag:b`,
			ast:  &ast.Ast{Nodes: []ast.Node{group(tagA, or, tagB), and, not, nameX}},
		},
		{
			name: `(tag:a) tag:b name:x`,
			ast:  &ast.Ast{Nodes: []ast.Node{group(group(tagA), or, tagB), and, nameX}},
		},
		{
			name: `(tag:a OR tag:c) tag:b`,
			ast:  &ast.Ast{Nodes: []ast.Node{group(tagA, or, tagC), and, tagB}},
		},
		{
			name: `tag:(a) tag:b name:x`,
			ast: &ast.Ast{Nodes: []ast.Node{
				group(&ast.GroupNode{Key: "tag", Nodes: []ast.Node{&ast.StringNode{Value: "a"}}}, or, tagB),
				and,
				nameX,
			}},
		},
		{
			name: `tag:(a OR b c)`,
			ast: &ast.Ast{Nodes: []ast.Node{
				&ast.GroupNode{Key: "tag", Nodes: []ast.Node{
					group(&ast.StringNode{Value: "a"}, or, &ast.StringNode{Value: "b"}),
					and,
					&ast.StringNode{Value: "c"},
				}},
			}},
		},
		{
			name: `cat tag:a dog tag:b`,
			ast: &ast.Ast{Nodes: []ast.Node{
				&ast.StringNode{Value: "cat"},
				and,
				group(tagA, or, tagB),
				and,
				&ast.StringNode{Value: "dog"},
			}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			testKQL(t, tc)
		})
	}
}

func TestParse_Stress(t *testing.T) {
	tests := []testCase{
		{
			name:  "FullDictionary",
			query: join(FullDictionary),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "federated"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "search"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "federat*"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "search"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "search"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "fed*"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.GroupNode{
						Nodes: []ast.Node{
							&ast.StringNode{Key: "author", Value: "John Smith"},
							&ast.OperatorNode{Value: kql.BoolOR},
							&ast.StringNode{Key: "author", Value: "Shakespear"},
							&ast.OperatorNode{Value: kql.BoolOR},
							&ast.StringNode{Key: "author", Value: "Paul"},
							&ast.OperatorNode{Value: kql.BoolOR},
							&ast.StringNode{Key: "author", Value: "Shakesp*"},
							&ast.OperatorNode{Value: kql.BoolOR},
							&ast.GroupNode{
								Key: "author",
								Nodes: []ast.Node{
									&ast.StringNode{Value: "John Smith"},
									&ast.OperatorNode{Value: kql.BoolAND},
									&ast.StringNode{Value: "Jane Smith"},
								},
							},
							&ast.OperatorNode{Value: kql.BoolOR},
							&ast.GroupNode{
								Key: "author",
								Nodes: []ast.Node{
									&ast.StringNode{Value: "John Smith"},
									&ast.OperatorNode{Value: kql.BoolOR},
									&ast.StringNode{Value: "Jane Smith"},
								},
							},
							&ast.OperatorNode{Value: kql.BoolOR},
							&ast.StringNode{Key: "author", Value: "John Smith"},
						},
					},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Key: "filetype", Value: "docx"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Key: "filename", Value: "budget.xlsx"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "author"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "John Smith"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "author"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "John Smith"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "author"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "John Smith"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "author"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "John Smith"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "author"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "John Smith"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.GroupNode{
						Nodes: []ast.Node{
							&ast.StringNode{Key: "title", Value: "Advanced Search"},
							&ast.OperatorNode{Value: kql.BoolOR},
							&ast.StringNode{Key: "title", Value: "Advanced Sear*"},
							&ast.OperatorNode{Value: kql.BoolOR},
							&ast.StringNode{Key: "title", Value: "Advan* Search"},
							&ast.OperatorNode{Value: kql.BoolOR},
							&ast.StringNode{Key: "title", Value: "*anced Search"},
						},
					},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.GroupNode{
						Nodes: []ast.Node{
							&ast.StringNode{Key: "author", Value: "John Smith"},
							&ast.OperatorNode{Value: kql.BoolOR},
							&ast.StringNode{Key: "author", Value: "Jane Smith"},
						},
					},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Key: "author", Value: "John Smith"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Key: "filetype", Value: "docx"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.GroupNode{
						Nodes: []ast.Node{
							&ast.StringNode{Key: "DepartmentId", Value: "*"},
							&ast.OperatorNode{Value: kql.BoolOR},
							&ast.StringNode{Key: "RelatedHubSites", Value: "*"},
						},
					},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Key: "contentclass", Value: "sts_site"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.OperatorNode{Value: kql.BoolNOT},
					&ast.BooleanNode{Key: "IsHubSite", Value: false},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.GroupNode{
						Nodes: []ast.Node{
							&ast.StringNode{Key: "filetype", Value: "docx"},
							&ast.OperatorNode{Value: kql.BoolAND},
							&ast.StringNode{Key: "title", Value: "Advanced Search"},
						},
					},
				},
			},
		},
		{
			name: "complex",
			query: join([]string{
				`(name:"moby di*" OR tag:bestseller) AND tag:book NOT tag:read`,
				`author:("John Smith" Jane)`,
				`author:("John Smith" OR Jane)`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.GroupNode{
						Nodes: []ast.Node{
							&ast.StringNode{Key: "name", Value: "moby di*"},
							&ast.OperatorNode{Value: kql.BoolOR},
							&ast.StringNode{Key: "tag", Value: "bestseller"},
						},
					},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Key: "tag", Value: "book"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.OperatorNode{Value: kql.BoolNOT},
					&ast.StringNode{Key: "tag", Value: "read"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.GroupNode{
						Nodes: []ast.Node{
							&ast.GroupNode{
								Key: "author",
								Nodes: []ast.Node{
									&ast.StringNode{Value: "John Smith"},
									&ast.OperatorNode{Value: kql.BoolAND},
									&ast.StringNode{Value: "Jane"},
								},
							},
							&ast.OperatorNode{Value: kql.BoolOR},
							&ast.GroupNode{
								Key: "author",
								Nodes: []ast.Node{
									&ast.StringNode{Value: "John Smith"},
									&ast.OperatorNode{Value: kql.BoolOR},
									&ast.StringNode{Value: "Jane"},
								},
							},
						},
					},
				},
			},
		},
		{
			name: `author:("John Smith" Jane) author:"Jack" AND author:"Oggy"`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.GroupNode{
						Key: "author",
						Nodes: []ast.Node{
							&ast.StringNode{Value: "John Smith"},
							&ast.OperatorNode{Value: kql.BoolAND},
							&ast.StringNode{Value: "Jane"},
						},
					},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Key: "author", Value: "Jack"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Key: "author", Value: "Oggy"},
				},
			},
		},
		{
			name: `author:("John Smith" OR Jane)`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.GroupNode{
						Key: "author",
						Nodes: []ast.Node{
							&ast.StringNode{Value: "John Smith"},
							&ast.OperatorNode{Value: kql.BoolOR},
							&ast.StringNode{Value: "Jane"},
						},
					},
				},
			},
		},
		{
			name: `NOT "John Smith" NOT Jane`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.OperatorNode{Value: kql.BoolNOT},
					&ast.StringNode{Value: "John Smith"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.OperatorNode{Value: kql.BoolNOT},
					&ast.StringNode{Value: "Jane"},
				},
			},
		},
		{
			name: `NOT author:"John Smith" NOT author:"Jane Smith" NOT tag:sifi`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.OperatorNode{Value: kql.BoolNOT},
					&ast.StringNode{Key: "author", Value: "John Smith"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.OperatorNode{Value: kql.BoolNOT},
					&ast.StringNode{Key: "author", Value: "Jane Smith"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.OperatorNode{Value: kql.BoolNOT},
					&ast.StringNode{Key: "tag", Value: "sifi"},
				},
			},
		},
		{
			name: `scope:"<uuid>/new folder/subfolder" file`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{
						Key:   "scope",
						Value: "<uuid>/new folder/subfolder",
					},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{
						Value: "file",
					},
				},
			},
		},
		{
			name: `	😂 "*😀 😁*" name:😂💁👌🎍😍 name:😂💁👌 😍`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{
						Value: "😂",
					},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{
						Value: "*😀 😁*",
					},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.GroupNode{
						Nodes: []ast.Node{
							&ast.StringNode{
								Key:   "name",
								Value: "😂💁👌🎍😍",
							},
							&ast.OperatorNode{Value: kql.BoolOR},
							&ast.StringNode{
								Key:   "name",
								Value: "😂💁👌",
							},
						},
					},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{
						Value: "😍",
					},
				},
			},
		},
		{
			name: "animal:(cat dog turtle)",
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.GroupNode{
						Key: "animal",
						Nodes: []ast.Node{
							&ast.StringNode{
								Value: "cat",
							},
							&ast.OperatorNode{Value: kql.BoolAND},
							&ast.StringNode{
								Value: "dog",
							},
							&ast.OperatorNode{Value: kql.BoolAND},
							&ast.StringNode{
								Value: "turtle",
							},
						},
					},
				},
			},
		},
		{
			name: "(cat dog turtle)",
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.GroupNode{
						Nodes: []ast.Node{
							&ast.StringNode{
								Value: "cat",
							},
							&ast.OperatorNode{Value: kql.BoolAND},
							&ast.StringNode{
								Value: "dog",
							},
							&ast.OperatorNode{Value: kql.BoolAND},
							&ast.StringNode{
								Value: "turtle",
							},
						},
					},
				},
			},
		},
		{
			name: `cat dog fox`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{Value: "cat"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "dog"},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "fox"},
				},
			},
		},
		{
			name: `(cat dog) fox`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.GroupNode{
						Nodes: []ast.Node{
							&ast.StringNode{Value: "cat"},
							&ast.OperatorNode{Value: kql.BoolAND},
							&ast.StringNode{Value: "dog"},
						},
					},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "fox"},
				},
			},
		},
		{
			name: `(mammal:cat mammal:dog) fox`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.GroupNode{
						Nodes: []ast.Node{
							&ast.StringNode{Key: "mammal", Value: "cat"},
							&ast.OperatorNode{Value: kql.BoolOR},
							&ast.StringNode{Key: "mammal", Value: "dog"},
						},
					},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "fox"},
				},
			},
		},
		{
			name: `mammal:(cat dog) fox`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.GroupNode{
						Key: "mammal",
						Nodes: []ast.Node{
							&ast.StringNode{Value: "cat"},
							&ast.OperatorNode{Value: kql.BoolAND},
							&ast.StringNode{Value: "dog"},
						},
					},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{Value: "fox"},
				},
			},
		},
		{
			name: `mammal:(cat dog) mammal:fox`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.GroupNode{
						Key: "mammal",
						Nodes: []ast.Node{
							&ast.StringNode{Value: "cat"},
							&ast.OperatorNode{Value: kql.BoolAND},
							&ast.StringNode{Value: "dog"},
						},
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.StringNode{Key: "mammal", Value: "fox"},
				},
			},
		},
		{
			name: `title:((Advanced OR Search OR Query) -"Advanced Search Query")`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.GroupNode{
						Key: "title",
						Nodes: []ast.Node{
							&ast.GroupNode{
								Nodes: []ast.Node{
									&ast.StringNode{Value: "Advanced"},
									&ast.OperatorNode{Value: kql.BoolOR},
									&ast.StringNode{Value: "Search"},
									&ast.OperatorNode{Value: kql.BoolOR},
									&ast.StringNode{Value: "Query"},
								},
							},
							&ast.OperatorNode{Value: kql.BoolAND},
							&ast.OperatorNode{Value: kql.BoolNOT},
							&ast.StringNode{Value: "Advanced Search Query"},
						},
					},
				},
			},
		},
		{
			name: "ids",
			query: join([]string{
				`id:b27d3bf1-b254-459f-92e8-bdba668d6d3f$d0648459-25fb-4ed8-8684-bc62c7dca29c!d0648459-25fb-4ed8-8684-bc62c7dca29c`,
				`ID:b27d3bf1-b254-459f-92e8-bdba668d6d3f$d0648459-25fb-4ed8-8684-bc62c7dca29c!d0648459-25fb-4ed8-8684-bc62c7dca29c`,
			}),
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{
						Key:   "id",
						Value: "b27d3bf1-b254-459f-92e8-bdba668d6d3f$d0648459-25fb-4ed8-8684-bc62c7dca29c!d0648459-25fb-4ed8-8684-bc62c7dca29c",
					},
					&ast.OperatorNode{Value: kql.BoolOR},
					&ast.StringNode{
						Key:   "ID",
						Value: "b27d3bf1-b254-459f-92e8-bdba668d6d3f$d0648459-25fb-4ed8-8684-bc62c7dca29c!d0648459-25fb-4ed8-8684-bc62c7dca29c",
					},
				},
			},
		},
		{
			name: `"test:test" test:"test:test" "more:*+#!/°^§$%&&/()=?<><<more" more:"more:*+#!/°^§$%&&/()=?<><<more"`,
			ast: &ast.Ast{
				Nodes: []ast.Node{
					&ast.StringNode{
						Value: "test:test",
					},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{
						Key:   "test",
						Value: "test:test",
					},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{
						Value: "more:*+#!/°^§$%&&/()=?<><<more",
					},
					&ast.OperatorNode{Value: kql.BoolAND},
					&ast.StringNode{
						Key:   "more",
						Value: "more:*+#!/°^§$%&&/()=?<><<more",
					},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			testKQL(t, tc)
		})
	}
}

func BenchmarkParse(b *testing.B) {
	b.ReportAllocs()
	for n := 0; n < b.N; n++ {
		if _, err := kql.Parse("", []byte(strings.Join(FullDictionary, " "))); err != nil {
			b.Fatal(err)
		}
	}
}

type testCase struct {
	name  string
	query string
	ast   *ast.Ast
	error error
	skip  bool
	patch func() func()
}

var mustParseTime = func(t *testing.T, ts string) time.Time {
	tp, err := now.Parse(ts)
	if err != nil {
		t.Fatalf("time.Parse(...) error = %v", err)
	}

	return tp
}

var setWorldClock = func(t *testing.T, ts string) func() func() {
	return func() func() {
		kql.PatchTimeNow(func() time.Time {
			return mustParseTime(t, ts)
		})

		return func() {
			kql.PatchTimeNow(time.Now)
		}
	}
}

var patchNow = func(t *testing.T, ts string) func() func() {
	return func() func() {
		kql.PatchTimeNow(func() time.Time {
			return mustParseTime(t, ts)
		})

		return func() {
			kql.PatchTimeNow(time.Now)
		}
	}
}

var join = func(v []string) string {
	return strings.Join(v, " ")
}

func testKQL(t *testing.T, tc testCase) {
	if tc.skip {
		t.Skip()
	}

	if tc.patch != nil {
		revert := tc.patch()
		defer revert()
	}

	query := tc.name
	if tc.query != "" {
		query = tc.query
	}

	astResult, err := kql.Builder{}.Build(query)
	assert := tAssert.New(t)

	if tc.error != nil {
		if expectedError := tc.error.Error(); expectedError != "" {
			assert.Equal(err.Error(), expectedError)
		} else {
			assert.NotNil(err)
		}

		return
	}

	if diff := test.DiffAst(tc.ast, astResult); diff != "" {
		t.Fatalf("AST mismatch \nquery: '%s' \n(-expected +got): %s", query, diff)
	}
}

var FullDictionary = []string{
	`federated search`,
	`federat* search`,
	`search fed*`,
	`author:"John Smith"`,
	`filetype:docx`,
	`filename:budget.xlsx`,
	`author: "John Smith"`,
	`author :"John Smith"`,
	`author : "John Smith"`,
	`author "John Smith"`,
	`author "John Smith"`,
	`author:Shakespear`,
	`author:Paul`,
	`author:Shakesp*`,
	`title:"Advanced Search"`,
	`title:"Advanced Sear*"`,
	`title:"Advan* Search"`,
	`title:"*anced Search"`,
	`author:"John Smith" OR author:"Jane Smith"`,
	`author:"John Smith" AND filetype:docx`,
	`author:("John Smith" "Jane Smith")`,
	`author:("John Smith" OR "Jane Smith")`,
	`(DepartmentId:* OR RelatedHubSites:*) AND contentclass:sts_site NOT IsHubSite:false`,
	`author:"John Smith" (filetype:docx title:"Advanced Search")`,
}
