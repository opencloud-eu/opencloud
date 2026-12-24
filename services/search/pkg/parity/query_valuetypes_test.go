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
			// a number field takes a number, a date field a date, a yes or no field one of the two
			{id: 11, query: `size:banana`, wantBadRequest: true},
			{id: 12, query: `mtime:banana`, wantBadRequest: true},
			{id: 13, query: `mtime:5`, wantBadRequest: true},
			{id: 14, query: `hidden>5`, wantBadRequest: true},
			{id: 15, query: `size=true`, wantBadRequest: true},
			{id: 16, query: `mtime:(2022-03-15 OR 2022-03-16)`, wantBadRequest: true},
			// a text field takes no comparison
			{id: 17, query: `name>2022-03-15`, wantBadRequest: true},
			// one value that does not fit rejects the whole query
			{id: 18, query: `name:today OR size:banana`, wantBadRequest: true},
			{id: 19, query: `NOT size:banana`, wantBadRequest: true},
			{id: 20, query: `name:today AND (tag:today OR size:banana)`, wantBadRequest: true},
			{id: 21, query: `size:(0 OR banana)`, wantBadRequest: true},
			// a field the index does not know takes any value
			{id: 22, query: `bogus:banana`},
			{id: 23, query: `bogus>5`},
		},
	}
}
