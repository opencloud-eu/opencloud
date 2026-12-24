package parity

import (
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

func implicitGroup() queryGroup {
	return queryGroup{
		name: "implicit",
		fixtures: []search.Resource{
			fixtureDoc("alpha.txt", withTags("red")),
			fixtureDoc("beta.txt", withTags("blue")),
			fixtureDoc("gamma.md", withTags("green")),
		},
		cases: []queryCase{
			{id: 1, query: `tag:red tag:blue name:"*beta*"`, want: []string{"beta.txt"}},
			{id: 2, query: `name:"*alpha*" tag:red tag:blue`, want: []string{"alpha.txt"}},
			{id: 3, query: `tag:red name:"*beta*" tag:blue`, want: []string{"beta.txt"}},
			{id: 4, query: `tag:(red) tag:blue name:"*beta*"`, want: []string{"beta.txt"}},
			{id: 5, query: `tag:red OR tag:blue name:"*beta*"`, want: []string{"beta.txt"}},
			{id: 6, query: `tag:red tag:blue AND name:"*beta*"`},
		},
	}
}
