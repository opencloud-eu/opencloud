package parity

import (
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

func restoreLifecycle() lifecycleGroup {
	parent, child := fixtureTree()
	secret := fixtureDoc("file.txt", withID("1$1!5"), withPath("./.secret/file.txt"), isHidden())
	pathless, kept, withPathless := fixturePathless()
	first, _, trashedTwice := fixtureTrashedTwice()

	return lifecycleGroup{
		name:     "restore",
		fixtures: []search.Resource{parent, child},
		cases: []lifecycleCase{
			{
				id: 1, title: "brings the descendants back",
				do: func(e search.Engine) error {
					if err := e.Delete(parent.ID); err != nil {
						return err
					}

					return e.Restore(parent.ID)
				},
				expect: treeIsLeft("parent", "child.pdf"),
			},
			{
				id: 2, title: "leaves the hidden flag alone",
				fixtures: []search.Resource{secret},
				do: func(e search.Engine) error {
					if err := e.Delete(secret.ID); err != nil {
						return err
					}

					return e.Restore(secret.ID)
				},
				expect: []expectation{{`hidden:true`, []string{"file.txt"}}},
			},
			{
				id: 3, title: "brings a resource without a path back and nothing else",
				fixtures: withPathless,
				do: func(e search.Engine) error {
					if err := e.Delete(pathless.ID); err != nil {
						return err
					}
					if err := e.Delete(kept.ID); err != nil {
						return err
					}

					return e.Restore(pathless.ID)
				},
				expect: []expectation{
					{`name:"*pathless*"`, []string{"pathless.txt"}},
					{`name:"*kept*"`, nil},
				},
			},
			{
				id: 4, title: "brings one of two trashed files on the same path back",
				fixtures: trashedTwice,
				do:       func(e search.Engine) error { return e.Restore(first.ID) },
				expect: []expectation{
					{`content:first`, []string{"report.docx"}},
					{`content:second`, nil},
				},
			},
		},
	}
}
