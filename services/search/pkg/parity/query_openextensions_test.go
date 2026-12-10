package parity

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/opencloud-eu/reva/v3/pkg/openextensions"

	"github.com/opencloud-eu/opencloud/services/search/pkg/content"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

// withExtensions sets the extension properties of a fixture, plain(value) for
// one that only its own field finds, searchable(value) for one that the search
// without a property finds as well.
func withExtensions(properties map[string]search.Extension) fixtureOption {
	return func(r *search.Resource) { r.SetExtensions(properties) }
}

func plain(value any) search.Extension      { return extensionOf(value, false) }
func searchable(value any) search.Extension { return extensionOf(value, true) }

// extensionOf is a property the way the indexer reads it from the storage: the
// Go value goes through the stored form.
func extensionOf(value any, searchable bool) search.Extension {
	scalar := func(item any) openextensions.Value {
		switch v := item.(type) {
		case string:
			return openextensions.Value{Kind: openextensions.String, Text: v}
		case float64:
			return openextensions.Value{Kind: openextensions.Number, Number: json.Number(strconv.FormatFloat(v, 'f', -1, 64))}
		case bool:
			return openextensions.Value{Kind: openextensions.Boolean, Bool: v}
		case time.Time:
			return openextensions.Value{Kind: openextensions.DateTime, Time: v}
		case content.GeoPoint:
			return openextensions.Value{Kind: openextensions.Geo, Lat: v.Lat, Lon: v.Lon}
		}
		panic(fmt.Sprintf("no extension value: %T", item))
	}
	list := func(kind openextensions.Kind, items ...any) openextensions.Value {
		out := openextensions.Value{Kind: kind, IsList: true, List: []openextensions.Value{}}
		for _, item := range items {
			out.List = append(out.List, scalar(item))
		}
		return out
	}

	var v openextensions.Value
	switch typed := value.(type) {
	case []string:
		items := make([]any, len(typed))
		for i := range typed {
			items[i] = typed[i]
		}
		v = list(openextensions.String, items...)
	case []float64:
		items := make([]any, len(typed))
		for i := range typed {
			items[i] = typed[i]
		}
		v = list(openextensions.Number, items...)
	case []bool:
		items := make([]any, len(typed))
		for i := range typed {
			items[i] = typed[i]
		}
		v = list(openextensions.Boolean, items...)
	case []time.Time:
		items := make([]any, len(typed))
		for i := range typed {
			items[i] = typed[i]
		}
		v = list(openextensions.DateTime, items...)
	default:
		v = scalar(value)
	}
	v.Searchable = searchable

	stored, err := openextensions.Encode(v)
	if err != nil {
		panic(err)
	}
	e, ok := content.ExtensionOf(stored)
	if !ok {
		panic("unreadable extension value " + stored)
	}
	return e
}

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
				project + "priority": plain(float64(3)),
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
			// lists
			fixtureDoc("h.txt", withExtensions(map[string]search.Extension{
				project + "labels": searchable([]string{"Urgent", "customer"}),
				project + "sizes":  plain([]float64{1, 5, 10}),
				project + "dates":  plain([]time.Time{day(2026, time.January, 1), day(2028, time.January, 1)}),
				project + "flags":  plain([]bool{true, false}),
			})),
			// positions: Berlin and Sydney
			fixtureDoc("i.txt", withExtensions(map[string]search.Extension{
				project + "site": plain(content.GeoPoint{Lat: 52.52, Lon: 13.40}),
			})),
			fixtureDoc("j.txt", withExtensions(map[string]search.Extension{
				project + "site": plain(content.GeoPoint{Lat: -33.87, Lon: 151.21}),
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
			// a date and time with : means that instant, on the dates of the property
			{id: 46, query: `extensions.com.example.project.due:"2026-10-01T00:00:00Z"`, want: []string{"a.txt"}},
			{id: 47, query: `extensions.com.example.project.due:"2026-10-01T00:00:01Z"`},
			// combined with the rest of the language
			{id: 18, query: `extensions.com.example.project.priority>5 AND extensions.com.example.project.status:draft`, want: []string{"b.txt"}},
			{id: 19, query: `extensions.com.example.project.priority:3 AND extensions.com.example.project.status:reviewed`, want: []string{"a.txt"}},
			{id: 20, query: `extensions.com.example.project.priority:3 OR extensions.com.example.project.status:draft`, want: []string{"a.txt", "b.txt", "f.txt"}},
			{id: 21, query: `NOT extensions.com.example.project.status:draft`, want: []string{"a.txt", "c.txt", "d.txt", "e.txt", "f.txt", "g.txt", "h.txt", "i.txt", "j.txt"}},
			{id: 22, query: `name:a.txt AND extensions.com.example.project.priority<5`, want: []string{"a.txt"}},
			// a property nobody wrote, and keys that name no property
			{id: 23, query: `extensions.com.example.project.unknown:reviewed`},
			{id: 24, query: `extensions.status:reviewed`, wantBadRequest: true},
			{id: 43, query: `extensions.com.example.project.due-date:x`, wantBadRequest: true},
			{id: 44, query: `name:a.txt AND extensions.project.status>3`, wantBadRequest: true},
			{id: 45, query: `extensions.status:(a OR b)`, wantBadRequest: true},
			// without a property: the strings that are marked as searchable. d.txt
			// holds "reviewed" and f.txt "3" unmarked, the number 3 of a.txt is no string
			{id: 25, query: `extensions:reviewed`, want: []string{"a.txt"}},
			{id: 26, query: `extensions:bauantrag`, want: []string{"g.txt"}},
			{id: 27, query: `extensions:"Bauantrag Müller"`, want: []string{"g.txt"}},
			{id: 28, query: `extensions:3`, want: []string{"c.txt"}},
			{id: 29, query: `extensions:draft`},
			// a list matches when one of its values does
			{id: 30, query: `extensions.com.example.project.labels:urgent`, want: []string{"h.txt"}},
			{id: 31, query: `extensions.com.example.project.labels:customer`, want: []string{"h.txt"}},
			{id: 32, query: `extensions.com.example.project.labels:cust*`, want: []string{"h.txt"}},
			{id: 33, query: `extensions.com.example.project.sizes>7`, want: []string{"h.txt"}},
			{id: 34, query: `extensions.com.example.project.sizes:5`, want: []string{"h.txt"}},
			{id: 35, query: `extensions.com.example.project.sizes>10`},
			{id: 36, query: `extensions.com.example.project.dates>2027-06-01`, want: []string{"h.txt"}},
			{id: 37, query: `extensions.com.example.project.flags:false`, want: []string{"h.txt"}},
			{id: 38, query: `extensions:customer`, want: []string{"h.txt"}},
			// a position takes the geo predicates
			{id: 39, query: `extensions.com.example.project.site:geo.distance(52.5, 13.4, 50km)`, want: []string{"i.txt"}},
			{id: 40, query: `extensions.com.example.project.site:geo.bbox(-40, 140, -30, 160)`, want: []string{"j.txt"}},
			{id: 41, query: `extensions.com.example.project.site:(geo.distance(52.5, 13.4, 50km) OR geo.distance(-33.9, 151.2, 50km))`, want: []string{"i.txt", "j.txt"}},
			{id: 42, query: `extensions.com.example.project.status:geo.distance(52.5, 13.4, 50km)`},
		},
	}
}
