package parity

import (
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

func valueTypesGroup() queryGroup {
	return queryGroup{
		name: "valuetypes",
		fixtures: []search.Resource{
			fixtureDoc("notes.txt", withContent("see you today at noon"), withTags("today")),
			fixtureDoc("today"),
			fixtureDoc("2022-03-15"),
			fixtureDoc("true"),
		},
		cases: []queryCase{
			// a text field takes a date and a yes or no as the text it is written as
			{id: 1, query: `content:today`, want: []string{"notes.txt"}},
			{id: 2, query: `content:"today"`, want: []string{"notes.txt"}},
			{id: 3, query: `(name:"*today*" OR content:"today" OR tag:"*today*")`, want: []string{"notes.txt", "today"}},
			{id: 4, query: `name:today`, want: []string{"today"}},
			{id: 5, query: `tag:today`, want: []string{"notes.txt"}},
			{id: 6, query: `name:2022-03-15`, want: []string{"2022-03-15"}},
			{id: 7, query: `name="2022-03-15"`, want: []string{"2022-03-15"}},
			{id: 8, query: `name:true`, want: []string{"true"}},
			{id: 9, query: `name:today OR name:2022-03-15`, want: []string{"today", "2022-03-15"}},
			{id: 10, query: `NOT name:today`, want: []string{"notes.txt", "2022-03-15", "true"}},
		},
	}
}
