package parity

import (
	"github.com/opencloud-eu/opencloud/pkg/conversions"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

func purgeLifecycle() lifecycleGroup {
	parent, child := fixtureTree()
	trashed, _, samePath := fixtureSamePath()
	pathless, _, withPathless := fixturePathless()
	first, second, trashedTwice := fixtureTrashedTwice()

	return lifecycleGroup{
		name:     "purge",
		fixtures: []search.Resource{parent, child},
		cases: []lifecycleCase{
			{
				id: 1, title: "removes one resource",
				do:           func(e search.Engine) error { return e.Purge(child.ID, false) },
				expect:       treeIsLeft("parent"),
				wantDocCount: conversions.ToPointer(uint64(1)),
			},
			{
				id: 2, title: "removes the tree",
				do:           func(e search.Engine) error { return e.Purge(parent.ID, false) },
				expect:       treeIsLeft(),
				wantDocCount: conversions.ToPointer(uint64(0)),
			},
			{
				id: 3, title: "takes only the deleted ones when it is told to",
				do: func(e search.Engine) error {
					if err := e.Delete(child.ID); err != nil {
						return err
					}

					return e.Purge(parent.ID, true)
				},
				expect: treeIsLeft("parent"),
			},
			{
				id: 4, title: "leaves the live folder that took the trashed one's path alone",
				fixtures:     samePath,
				do:           func(e search.Engine) error { return e.Purge(trashed.ID, false) },
				expect:       []expectation{{`path:"./a"`, []string{"a", "y.txt"}}},
				wantDocCount: conversions.ToPointer(uint64(2)),
			},
			{
				id: 5, title: "removes a resource without a path and nothing else",
				fixtures: withPathless,
				do:       func(e search.Engine) error { return e.Purge(pathless.ID, false) },
				expect: []expectation{
					{`name:"*pathless*"`, nil},
					{`name:"*kept*"`, []string{"kept.txt"}},
				},
				wantDocCount: conversions.ToPointer(uint64(1)),
			},
			{
				id: 6, title: "removes one of two trashed files on the same path",
				fixtures: trashedTwice,
				do: func(e search.Engine) error {
					if err := e.Purge(first.ID, false); err != nil {
						return err
					}

					return e.Restore(second.ID)
				},
				expect: []expectation{
					{`content:first`, nil},
					{`content:second`, []string{"report.docx"}},
				},
				wantDocCount: conversions.ToPointer(uint64(1)),
			},
		},
	}
}
