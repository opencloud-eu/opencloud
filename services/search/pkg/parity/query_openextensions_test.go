package parity

import (
	"time"

	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

// withExtensions sets the extension properties of a fixture, plain(value) for
// one that only its own field finds, searchable(value) for one that the search
// without a property finds as well.
func withExtensions(properties map[string]search.Extension) fixtureOption {
	return func(r *search.Resource) { r.SetExtensions(properties) }
}

func plain(value any) search.Extension      { return search.Extension{Value: value} }
func searchable(value any) search.Extension { return search.Extension{Value: value, Searchable: true} }

func day(year int, month time.Month, d int) time.Time {
	return time.Date(year, month, d, 0, 0, 0, 0, time.UTC)
}

func openExtensionsGroup() queryGroup {
	const project = "com.example.project."

	return queryGroup{
		name: "openextensions",
		fixtures: []search.Resource{
			fixtureDoc("a.txt", withExtensions(map[string]search.Extension{
				project + "status":   searchable("Reviewed"),
				project + "priority": searchable(float64(3)),
				project + "due":      plain(day(2026, time.October, 1)),
				project + "done":     plain(true),
			})),
			fixtureDoc("b.txt", withExtensions(map[string]search.Extension{
				project + "status":   plain("draft"),
				project + "priority": plain(float64(7)),
				project + "due":      plain(day(2027, time.January, 15)),
				project + "done":     plain(false),
			})),
			// a string that reads like a number, and a property that differs in case only
			fixtureDoc("c.txt", withExtensions(map[string]search.Extension{
				project + "status": searchable("3"),
				project + "Status": plain("other"),
			})),
			// a hyphen and a digit in the extension name
			fixtureDoc("d.txt", withExtensions(map[string]search.Extension{
				"org.other-app.x2.status": plain("reviewed"),
			})),
			fixtureDoc("e.txt"),
			// strings that read like a date, a number and a boolean
			fixtureDoc("f.txt", withExtensions(map[string]search.Extension{
				project + "due":      plain("2026-10-01T00:00:00Z"),
				project + "priority": plain("3"),
				project + "done":     plain("true"),
			})),
			fixtureDoc("g.txt", withExtensions(map[string]search.Extension{
				project + "subject": searchable("Bauantrag Müller"),
			})),
		},
		cases: []queryCase{
			// a value matches without regard to case, like every keyword
			{id: 1, query: `extensions.com.example.project.status:reviewed`, want: []string{"a.txt"}},
			{id: 2, query: `extensions.com.example.project.status:REVIEWED`, want: []string{"a.txt"}},
			{id: 3, query: `extensions.com.example.project.status=Reviewed`, want: []string{"a.txt"}},
			{id: 4, query: `extensions.com.example.project.status:rev*`, want: []string{"a.txt"}},
			// the names of the extension and of the property are case sensitive, the prefix is not
			{id: 5, query: `extensions.com.example.project.Status:other`, want: []string{"c.txt"}},
			{id: 6, query: `extensions.com.example.project.Status:reviewed`},
			{id: 7, query: `extensions.com.Example.project.status:draft`},
			{id: 8, query: `EXTENSIONS.com.example.project.status:draft`, want: []string{"b.txt"}},
			{id: 9, query: `extensions.org.other-app.x2.status:reviewed`, want: []string{"d.txt"}},
			// a range takes the typed values only
			{id: 10, query: `extensions.com.example.project.priority>5`, want: []string{"b.txt"}},
			{id: 11, query: `extensions.com.example.project.priority<=3`, want: []string{"a.txt"}},
			{id: 12, query: `extensions.com.example.project.due>2026-12-31`, want: []string{"b.txt"}},
			{id: 13, query: `extensions.com.example.project.due<2026-12-31`, want: []string{"a.txt"}},
			// equality finds the value in every type that can spell it
			{id: 14, query: `extensions.com.example.project.priority:3`, want: []string{"a.txt", "f.txt"}},
			{id: 15, query: `extensions.com.example.project.status:3`, want: []string{"c.txt"}},
			{id: 16, query: `extensions.com.example.project.done:true`, want: []string{"a.txt", "f.txt"}},
			// a string that reads like a date stays a string
			{id: 17, query: `extensions.com.example.project.due:2026*`, want: []string{"f.txt"}},
			// combined with the rest of the language
			{id: 18, query: `extensions.com.example.project.priority>5 AND extensions.com.example.project.status:draft`, want: []string{"b.txt"}},
			{id: 19, query: `extensions.com.example.project.priority:3 AND extensions.com.example.project.status:reviewed`, want: []string{"a.txt"}},
			{id: 20, query: `extensions.com.example.project.priority:3 OR extensions.com.example.project.status:draft`, want: []string{"a.txt", "b.txt", "f.txt"}},
			{id: 21, query: `NOT extensions.com.example.project.status:draft`, want: []string{"a.txt", "c.txt", "d.txt", "e.txt", "f.txt", "g.txt"}},
			{id: 22, query: `name:a.txt AND extensions.com.example.project.priority<5`, want: []string{"a.txt"}},
			// a property nobody wrote, and a key that names no property
			{id: 23, query: `extensions.com.example.project.unknown:reviewed`},
			{id: 24, query: `extensions.status:reviewed`},
			// without a property: the strings that are marked as searchable. d.txt
			// holds "reviewed" and f.txt "3" unmarked, the number 3 of a.txt is no string
			{id: 25, query: `extensions:reviewed`, want: []string{"a.txt"}},
			{id: 26, query: `extensions:bauantrag`, want: []string{"g.txt"}},
			{id: 27, query: `extensions:"Bauantrag Müller"`, want: []string{"g.txt"}},
			{id: 28, query: `extensions:3`, want: []string{"c.txt"}},
			{id: 29, query: `extensions:draft`},
		},
	}
}
