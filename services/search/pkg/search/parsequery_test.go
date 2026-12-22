package search_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"

	"github.com/opencloud-eu/opencloud/pkg/ast"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

var _ = DescribeTable("ParseQuery geo keys",
	func(query string, wantBadRequest bool) {
		_, err := search.ParseQuery(query)
		if wantBadRequest {
			Expect(err).To(BeAssignableToTypeOf(errtypes.BadRequest("")))
			return
		}
		Expect(err).ToNot(HaveOccurred())
	},
	Entry("geopoint field", `location:geo.distance(48.2, 16.3, 5km)`, false),
	Entry("geopoint field in another spelling", `Location:geo.bbox(47.9, 16.1, 48.3, 16.5)`, false),
	Entry("non-geo field", `name:geo.distance(48.2, 16.3, 5km)`, true),
	Entry("unknown field", `nope:geo.polygon(48.3 16.1, 48.3 16.5, 47.9 16.5)`, true),
	Entry("non-geo field in a group", `name:foo AND (tag:bar OR name:geo.distance(48.2, 16.3, 5km))`, true),
	Entry("field taken from the group", `location:(geo.distance(48.2, 16.3, 5km) OR geo.bbox(47.9, 16.1, 48.3, 16.5))`, false),
	Entry("field taken from an outer group", `location:(name OR (geo.distance(48.2, 16.3, 5km)))`, false),
	Entry("non-geo field taken from the group", `name:(geo.distance(48.2, 16.3, 5km))`, true),
	Entry("no field at all", `geo.distance(48.2, 16.3, 5km)`, true),
	Entry("no field in a group without a key", `(geo.distance(48.2, 16.3, 5km) OR name:foo)`, true),
)

var _ = DescribeTable("ParseQuery reads a date and a yes or no on a text field as text",
	func(query string, want ast.Node) {
		a, err := search.ParseQuery(query)
		Expect(err).ToNot(HaveOccurred())
		Expect(a.Nodes).To(HaveLen(1))

		text, ok := want.(*ast.StringNode)
		if !ok {
			Expect(a.Nodes[0]).To(BeAssignableToTypeOf(want))
			return
		}
		got, ok := a.Nodes[0].(*ast.StringNode)
		Expect(ok).To(BeTrue())
		Expect(got.Key).To(Equal(text.Key))
		Expect(got.Value).To(Equal(text.Value))
		Expect(got.Exact).To(Equal(text.Exact))
	},
	Entry("a keyword in full text", `content:today`, &ast.StringNode{Key: "content", Value: "today"}),
	Entry("a quoted keyword in full text", `content:"today"`, &ast.StringNode{Key: "content", Value: "today"}),
	Entry("a keyword of two words", `tag:"this week"`, &ast.StringNode{Key: "tag", Value: "this week"}),
	Entry("a date in a name", `name:2022-03-15`, &ast.StringNode{Key: "name", Value: "2022-03-15"}),
	Entry("a quoted date in a name", `name:"2022-03-15"`, &ast.StringNode{Key: "name", Value: "2022-03-15"}),
	Entry("a date and time in a name", `name:2022-03-15T12:00:00Z`, &ast.StringNode{Key: "name", Value: "2022-03-15T12:00:00Z"}),
	Entry("a date with =", `name=2022-03-15`, &ast.StringNode{Key: "name", Value: "2022-03-15", Exact: true}),
	Entry("a yes in a name", `name:true`, &ast.StringNode{Key: "name", Value: "true"}),
	Entry("a keyword on a date field stays a date", `mtime:today`, &ast.DateTimeNode{}),
	Entry("a yes on a yes or no field stays one", `hidden:true`, &ast.BooleanNode{}),
)
