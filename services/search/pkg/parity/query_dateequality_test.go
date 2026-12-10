package parity

import (
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

func dateEqualityGroup() queryGroup {
	return queryGroup{
		name: "dateequality",
		fixtures: []search.Resource{
			fixtureDoc("day.txt", withMtime("2022-03-15T12:00:00Z")),
			fixtureDoc("other.txt", withMtime("2022-03-16T12:00:00Z")),
		},
		cases: []queryCase{
			// a date means that day, with : and with =
			{id: 1, query: `mtime:2022-03-15`, want: []string{"day.txt"}},
			{id: 2, query: `mtime=2022-03-15`, want: []string{"day.txt"}},
			{id: 3, query: `mtime:"2022-03-15"`, want: []string{"day.txt"}},
			{id: 4, query: `mtime:2022-03-14`},
			// a date and time means that instant
			{id: 5, query: `mtime:"2022-03-15T12:00:00Z"`, want: []string{"day.txt"}},
			{id: 6, query: `mtime:"2022-03-15T12:00:01Z"`},
			// with the rest of the language
			{id: 7, query: `name:other.txt AND mtime:2022-03-15`},
			{id: 8, query: `name:day.txt AND mtime:2022-03-15`, want: []string{"day.txt"}},
			{id: 9, query: `NOT mtime:2022-03-15`, want: []string{"other.txt"}},
			{id: 10, query: `mtime:2022-03-15 OR name:other.txt`, want: []string{"day.txt", "other.txt"}},
			// two restrictions on the same field without an operator are an OR
			{id: 11, query: `mtime:2022-03-15 mtime:2022-03-16`, want: []string{"day.txt", "other.txt"}},
		},
	}
}
