package parity

import (
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

func zeroGroup() queryGroup {
	return queryGroup{
		name: "zero",
		fixtures: []search.Resource{
			fixtureDoc("empty.txt", withSize(0)),
			fixtureDoc("full.txt", withSize(10)),
		},
		cases: []queryCase{
			{id: 1, query: `size>0`, want: []string{"full.txt"}},
			{id: 2, query: `size>=0`, want: []string{"empty.txt", "full.txt"}},
			{id: 3, query: `size<=0`, want: []string{"empty.txt"}},
			{id: 4, query: `size<0`},
			{id: 5, query: `size:0`, want: []string{"empty.txt"}},
			{id: 6, query: `size=0`, want: []string{"empty.txt"}},
			{id: 7, query: `name:""`},
			{id: 8, query: `name=""`},
			{id: 9, query: `tag:""`},
			{id: 10, query: `content:""`},
			{id: 11, query: `name:"" OR size>0`, want: []string{"full.txt"}},
			{id: 12, query: `name:"" AND size>0`},
			{id: 13, query: `NOT name:""`, want: []string{"empty.txt", "full.txt"}},
			{id: 14, query: `size:-0`, want: []string{"empty.txt"}},
			{id: 15, query: `size=-0`, want: []string{"empty.txt"}},
		},
	}
}
