package search_test

import (
	"math"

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

var _ = DescribeTable("ParseQuery takes a value that fits the type of its field",
	func(query string) {
		_, err := search.ParseQuery(query)
		Expect(err).ToNot(HaveOccurred())
	},
	Entry("a number", `size:50`),
	Entry("a quoted number", `size="50"`),
	Entry("a decimal", `size:1.5`),
	Entry("a compared number", `size>=50`),
	Entry("numbers in a group", `size:(50 OR 100)`),
	Entry("the word for a resource type", `type:folder`),
	Entry("the number of a resource type", `type:2`),
	Entry("a date", `mtime:2022-03-15`),
	Entry("a compared date and time", `mtime>=2022-03-15T12:00:00Z`),
	Entry("a date keyword", `mtime:"last 7 days"`),
	Entry("a date on a nested field", `photo.takenDateTime>2022-03-15`),
	Entry("a yes", `hidden:true`),
	Entry("a word for yes", `hidden:T`),
	Entry("a word for no in capitals", `hidden:FALSE`),
	Entry("a quoted yes on a nested field", `audio.hasDrm:"true"`),
	Entry("the word yes", `hidden:yes`),
	Entry("the word no in capitals", `audio.hasDrm:NO`),
	Entry("the beginning of a word for yes", `hidden:tr`),
	Entry("a date on a text field", `name:2022-03-15`),
	Entry("a date keyword on a text field", `content:"today"`),
	Entry("a date with = on a text field", `name=2022-03-15`),
	Entry("a yes on a text field", `name=true`),
	Entry("a number on a text field", `name:5`),
	Entry("a comparison behind the colon on a text field", `name:>5`),
	Entry("free text", `banana 2022-03-15 today`),
	Entry("any value on a field the index does not know", `bogus:banana`),
	Entry("a comparison on a field the index does not know", `bogus>5`),
)

var _ = DescribeTable("ParseQuery rejects a value that does not fit the type of its field",
	func(query, want string) {
		_, err := search.ParseQuery(query)
		Expect(err).To(BeAssignableToTypeOf(errtypes.BadRequest("")))
		Expect(err).To(MatchError(ContainSubstring(want)))
	},
	Entry("text on a number field", `size:banana`, "size takes a number: size:banana"),
	Entry("a comparison behind the colon", `size:>100`, "size takes a number: size:>100"),
	Entry("a range", `size:50..500`, "size takes a number"),
	Entry("a wildcard on a number field", `size:5*`, "size takes a number"),
	Entry("no finite number", `size:NaN`, "size takes a number"),
	Entry("a date on a number field", `size:2022-03-15`, "size takes a number"),
	Entry("a compared date on a number field", `size>2022-03-15`, "size takes a number"),
	Entry("a date keyword on a number field", `size:today`, "size takes a number"),
	Entry("a yes on a number field", `size=true`, "size takes a number"),
	Entry("text on a nested number field", `audio.duration:long`, "audio.duration takes a number"),
	Entry("a word that is no resource type", `type:banana`, "type takes file, folder or a number"),
	Entry("text on a date field", `mtime:banana`, "mtime takes a date: mtime:banana"),
	Entry("a number on a date field", `mtime:5`, "mtime takes a date"),
	Entry("a compared number on a date field", `mtime>2021`, "mtime takes a date"),
	Entry("a comparison behind the colon on a date field", `mtime:>2021-01-01`, "mtime takes a date"),
	Entry("a range of dates", `mtime:2019-01-01..2020-12-31`, "mtime takes a date"),
	Entry("a yes on a date field", `Mtime=true`, "Mtime takes a date"),
	Entry("dates in a group", `mtime:(2022-03-15 OR 2022-03-16)`, "mtime takes one date and no group of values"),
	Entry("text on a yes or no field", `hidden:banana`, "hidden takes true or false: hidden:banana"),
	Entry("more than a word for yes", `hidden:truex`, "hidden takes true or false"),
	Entry("another number on a yes or no field", `hidden:2`, "hidden takes true or false"),
	Entry("a compared number on a yes or no field", `hidden>5`, "hidden takes true or false"),
	Entry("a date on a yes or no field", `audio.hasDrm:today`, "audio.hasDrm takes true or false"),
	Entry("a compared number on a text field", `name>100`, "name takes text and no comparison: name>100"),
	Entry("a compared date on a text field", `name>=2022-03-15`, "name takes text and no comparison"),
	Entry("a compared number on full text", `content<5`, "content takes text and no comparison"),
	Entry("next to another restriction", `name:alpha OR size:banana`, "size takes a number: size:banana"),
	Entry("negated", `NOT size:banana`, "size takes a number"),
	Entry("in a group", `name:alpha AND (tag:red OR size:banana)`, "size takes a number"),
	Entry("the field taken from the group", `size:(50 OR banana)`, "size takes a number: banana"),
	Entry("the field taken from an outer group", `size:(50 OR (banana))`, "size takes a number: banana"),
)

var _ = DescribeTable("ParseQuery hands a yes or no on a bool field on as a bool node",
	func(query string, want bool) {
		a, err := search.ParseQuery(query)
		Expect(err).ToNot(HaveOccurred())
		Expect(a.Nodes).To(HaveLen(1))
		Expect(a.Nodes[0]).To(BeAssignableToTypeOf(&ast.BooleanNode{}))
		Expect(a.Nodes[0].(*ast.BooleanNode).Value).To(Equal(want))
	},
	Entry("true", `hidden:true`, true),
	Entry("true in capitals", `hidden:TRUE`, true),
	Entry("a quoted true", `hidden:"true"`, true),
	Entry("the beginning of true", `hidden:tr`, true),
	Entry("the first letter of true", `hidden:T`, true),
	Entry("yes", `hidden:Yes`, true),
	Entry("the first letter of yes", `hidden:y`, true),
	Entry("one", `hidden:1`, true),
	Entry("with an equals sign", `hidden=yes`, true),
	Entry("on a nested field", `audio.hasDrm:yes`, true),
	Entry("false", `hidden:false`, false),
	Entry("the beginning of false", `hidden:Fals`, false),
	Entry("the first letter of false", `hidden:f`, false),
	Entry("no", `hidden:NO`, false),
	Entry("the first letter of no", `hidden:n`, false),
	Entry("zero", `audio.hasDrm:0`, false),
)

var _ = Describe("ParseQuery", func() {
	It("reads every word in the group of a bool field", func() {
		a, err := search.ParseQuery(`hidden:(yes OR n)`)
		Expect(err).ToNot(HaveOccurred())

		group, ok := a.Nodes[0].(*ast.GroupNode)
		Expect(ok).To(BeTrue())
		Expect(group.Nodes).To(HaveLen(3))
		Expect(group.Nodes[0].(*ast.BooleanNode).Value).To(BeTrue())
		Expect(group.Nodes[2].(*ast.BooleanNode).Value).To(BeFalse())
	})

	It("leaves a word for yes on a text field as text", func() {
		a, err := search.ParseQuery(`name:yes`)
		Expect(err).ToNot(HaveOccurred())
		Expect(a.Nodes).To(HaveLen(1))
		Expect(a.Nodes[0]).To(BeAssignableToTypeOf(&ast.StringNode{}))
	})
})

var _ = DescribeTable("ParseQuery hands a number on a numeric field on as a number node",
	func(query, wantOperator string, want float64) {
		a, err := search.ParseQuery(query)
		Expect(err).ToNot(HaveOccurred())
		Expect(a.Nodes).To(HaveLen(1))
		Expect(a.Nodes[0]).To(BeAssignableToTypeOf(&ast.NumberNode{}))

		number := a.Nodes[0].(*ast.NumberNode)
		Expect(number.Operator.Value).To(Equal(wantOperator))
		Expect(number.Value).To(Equal(want))
		Expect(math.Signbit(number.Value)).To(Equal(math.Signbit(want)))
	},
	Entry("an integer", `size:50`, ":", 50.0),
	Entry("a negative number", `size:-5`, ":", -5.0),
	Entry("a negative zero", `size:-0`, ":", 0.0),
	Entry("a negative zero with an equals sign", `size=-0`, "=", 0.0),
	Entry("a quoted integer", `size:"50"`, ":", 50.0),
	Entry("with an equals sign", `size=50`, "=", 50.0),
	Entry("a decimal", `audio.duration:1.5`, ":", 1.5),
	Entry("on a nested field", `audio.year=2000`, "=", 2000.0),
	Entry("a comparison", `size>=50`, ">=", 50.0),
	Entry("the number of a type", `type:2`, ":", 2.0),
	Entry("the word for a file", `type:file`, ":", 1.0),
	Entry("the word for a folder in capitals", `type:Folder`, ":", 2.0),
)

var _ = Describe("ParseQuery", func() {
	It("reads every number in the group of a numeric field", func() {
		a, err := search.ParseQuery(`size:(50 OR 100)`)
		Expect(err).ToNot(HaveOccurred())

		group, ok := a.Nodes[0].(*ast.GroupNode)
		Expect(ok).To(BeTrue())
		Expect(group.Nodes).To(HaveLen(3))
		Expect(group.Nodes[0].(*ast.NumberNode).Value).To(Equal(50.0))
		Expect(group.Nodes[2].(*ast.NumberNode).Value).To(Equal(100.0))
	})

	It("leaves a number on a text field as text", func() {
		a, err := search.ParseQuery(`name:50`)
		Expect(err).ToNot(HaveOccurred())
		Expect(a.Nodes).To(HaveLen(1))
		Expect(a.Nodes[0]).To(BeAssignableToTypeOf(&ast.StringNode{}))
	})
})
