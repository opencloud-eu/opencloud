package parity

import (
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

func dateEqualityGroup() queryGroup {
	return queryGroup{
		name: "dateequality",
		fixtures: []search.Resource{
			fixtureDoc("day.txt", withMtime("2022-03-15T12:00:00.123456789Z")),
			fixtureDoc("other.txt", withMtime("2022-03-16T12:00:00Z")),
		},
		cases: []queryCase{
			// a date means that day, with : and with =
			{id: 1, query: `mtime:2022-03-15`, want: []string{"day.txt"}},
			{id: 2, query: `mtime=2022-03-15`, want: []string{"day.txt"}},
			{id: 3, query: `mtime:"2022-03-15"`, want: []string{"day.txt"}},
			{id: 4, query: `mtime:2022-03-14`},
			// a date and time means the second, or the fraction of it that is written
			{id: 5, query: `mtime:"2022-03-15T12:00:00Z"`, want: []string{"day.txt"}},
			{id: 6, query: `mtime:"2022-03-15T12:00:01Z"`},
			{id: 7, query: `mtime:"2022-03-15T12:00:00.123Z"`, want: []string{"day.txt"}},
			{id: 8, query: `mtime:"2022-03-15T12:00:00.124Z"`},
			{id: 20, query: `mtime:"2022-03-15T12:00:00.1Z"`, want: []string{"day.txt"}},
			{id: 21, query: `mtime:"2022-03-15T12:00:00.2Z"`},
			// with the rest of the language
			{id: 9, query: `name:other.txt AND mtime:2022-03-15`},
			{id: 10, query: `name:day.txt AND mtime:2022-03-15`, want: []string{"day.txt"}},
			{id: 11, query: `NOT mtime:2022-03-15`, want: []string{"other.txt"}},
			{id: 12, query: `mtime:2022-03-15 OR name:other.txt`, want: []string{"day.txt", "other.txt"}},
			// two restrictions on the same field without an operator are an OR
			{id: 13, query: `mtime:2022-03-15 mtime:2022-03-16`, want: []string{"day.txt", "other.txt"}},
			// a comparison takes the day or the second as a whole too
			{id: 14, query: `mtime<=2022-03-15`, want: []string{"day.txt"}},
			{id: 15, query: `mtime>2022-03-15`, want: []string{"other.txt"}},
			{id: 16, query: `mtime>=2022-03-15`, want: []string{"day.txt", "other.txt"}},
			{id: 17, query: `mtime<2022-03-15`},
			{id: 18, query: `mtime<="2022-03-15T12:00:00Z"`, want: []string{"day.txt"}},
			{id: 19, query: `mtime>"2022-03-15T12:00:00Z"`, want: []string{"other.txt"}},
			// a date and time without a zone is UTC
			{id: 22, query: `mtime:2022-03-15T12:00:00`, want: []string{"day.txt"}},
			{id: 23, query: `mtime:"2022-03-15T12:00:00"`, want: []string{"day.txt"}},
			{id: 24, query: `mtime:"2022-03-15T13:00:00"`},
			{id: 25, query: `mtime>2022-03-15T12:00:00`, want: []string{"other.txt"}},
			// a date fits no number field, on a text field it is text
			{id: 26, query: `size:2022-03-15`, wantBadRequest: true},
			{id: 27, query: `size>2022-03-15`, wantBadRequest: true},
			{id: 28, query: `size:today`, wantBadRequest: true},
			{id: 29, query: `name:2022-03-15`},
			{id: 30, query: `name:other.txt OR size:2022-03-15`, wantBadRequest: true},
			{id: 31, query: `NOT size:2022-03-15`, wantBadRequest: true},
		},
	}
}
