package search_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

var _ = DescribeTable("PinnedRootID",
	func(query, want string) {
		Expect(search.PinnedRootID(parse(query))).To(Equal(want))
	},
	Entry("bare driveId is completed to the root id", `driveId:"1$2"`, "1$2!2"),
	Entry("full root id passes through", `driveId:"1$2!4" name:x`, "1$2!4"),
	Entry("RootID works as well", `RootID:"1$2" AND name:x`, "1$2!2"),
	Entry("top-level AND conjuncts pin", `driveId:"1$2" AND name:x AND tag:y`, "1$2!2"),
	Entry("repeated identical AND restrictions pin", `driveId:"1$2" AND driveId:"1$2"`, "1$2!2"),
	// KQL groups adjacent same-key restrictions into an implicit OR group
	Entry("implicitly repeated restrictions do not pin", `driveId:"1$2" driveId:"1$2"`, ""),
	Entry("no restriction, no pin", `name:x`, ""),
	Entry("a top-level OR disables pruning", `name:x OR driveId:"1$2"`, ""),
	Entry("OR between other terms disables pruning", `driveId:"1$2" AND (a OR b)`, "1$2!2"),
	Entry("a negated restriction disables pruning", `NOT driveId:"1$2" AND name:x`, ""),
	Entry("a restriction in brackets pins", `(driveId:"1$2") AND name:x`, "1$2!2"),
	Entry("a group of conjuncts pins", `name:x AND (driveId:"1$2" AND tag:y)`, "1$2!2"),
	Entry("nested brackets pin", `name:x AND ((driveId:"1$2"))`, "1$2!2"),
	Entry("the key of a group pins", `name:x AND driveId:("1$2")`, "1$2!2"),
	Entry("a group with an OR does not pin", `name:x AND (driveId:"1$2" OR tag:y)`, ""),
	Entry("a negated group does not pin", `name:x AND NOT (driveId:"1$2")`, ""),
	Entry("a negated restriction in a group does not pin", `name:x AND (tag:y AND NOT driveId:"1$2")`, ""),
	Entry("a group that does not pin leaves the pin next to it", `driveId:"1$2" AND (driveId:"1$3" OR tag:y)`, "1$2!2"),
	Entry("another root in brackets disables pruning", `driveId:"1$2" AND (driveId:"1$3")`, ""),
	Entry("two different roots disable pruning", `driveId:"1$2" AND driveId:"1$3"`, ""),
	Entry("a wildcard drive id does not pin", `driveId:"1$*" AND name:x`, ""),
	Entry("a wildcard space id does not pin", `driveId:"1$2*"`, ""),
)

var _ = DescribeTable("ReplaceRootID",
	func(query, want string) {
		a := parse(query)
		before := render(a.Nodes)

		replaced := search.ReplaceRootID(a, "5$6!6", func(drive string) bool { return drive == "1$2!4" })

		Expect(render(replaced.Nodes)).To(Equal(render(parse(want).Nodes)))
		Expect(render(a.Nodes)).To(Equal(before), "the other spaces get the query as it was")
	},
	Entry("a top-level restriction", `driveId:"1$2!4" AND name:x`, `driveId:"5$6!6" AND name:x`),
	Entry("RootID as well", `name:x AND RootID:"1$2!4"`, `name:x AND RootID:"5$6!6"`),
	Entry("joined with OR", `driveId:"1$2!4" OR name:x`, `driveId:"5$6!6" OR name:x`),
	Entry("negated", `name:x AND NOT driveId:"1$2!4"`, `name:x AND NOT driveId:"5$6!6"`),
	Entry("inside groups", `name:x AND (name:y OR (driveId:"1$2!4" AND name:z))`, `name:x AND (name:y OR (driveId:"5$6!6" AND name:z))`),
	Entry("as the key of a group", `driveId:("1$2!4" OR "7$8!8")`, `driveId:("5$6!6" OR "7$8!8")`),
	Entry("every time it is named", `driveId:"1$2!4" AND (driveId:"1$2!4" OR name:x)`, `driveId:"5$6!6" AND (driveId:"5$6!6" OR name:x)`),
	Entry("no other drive", `driveId:"7$8!8" OR driveId:"1$2!4"`, `driveId:"7$8!8" OR driveId:"5$6!6"`),
	Entry("no other field", `name:"1$2!4" AND id:"1$2!4"`, `name:"1$2!4" AND id:"1$2!4"`),
	Entry("nothing without a restriction", `name:x`, `name:x`),
)

var _ = DescribeTable("CompleteRootID",
	func(in, want string) {
		Expect(search.CompleteRootID(in)).To(Equal(want))
	},
	Entry("bare drive id gains the space id", "1$2", "1$2!2"),
	Entry("complete id passes through", "1$2!4", "1$2!4"),
	Entry("wildcards pass through", "1$*", "1$*"),
	Entry("question marks pass through", "1$2?", "1$2?"),
	Entry("no separator passes through", "abc", "abc"),
)
