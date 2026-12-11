package parity

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/opencloud-eu/reva/v3/pkg/schemaextensions"

	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

// paritySchema is the schema extension configuration of the suite.
func paritySchema(definitions ...schemaextensions.Definition) *schemaextensions.Schema {
	if len(definitions) == 0 {
		definitions = []schemaextensions.Definition{
			{
				ID:          "contoso_project",
				TargetTypes: []string{schemaextensions.TargetDriveItem},
				Properties: []schemaextensions.Property{
					{Name: "status", Type: "String", FullText: true},
					{Name: "subject", Type: "String", FullText: true},
					{Name: "note", Type: "String"},
					{Name: "priority", Type: "Integer"},
					{Name: "ratio", Type: "Double"},
					{Name: "due", Type: "DateTime"},
					{Name: "done", Type: "Boolean"},
					{Name: "site", Type: "GeoCoordinates"},
					{Name: "labels", Type: "Collection(String)", FullText: true},
					{Name: "sizes", Type: "Collection(Double)"},
					{Name: "dates", Type: "Collection(DateTime)"},
					{Name: "flags", Type: "Collection(Boolean)"},
				},
			},
			{
				ID:          "acme_review",
				TargetTypes: []string{schemaextensions.TargetDriveItem},
				Properties:  []schemaextensions.Property{{Name: "status", Type: "String"}},
			},
		}
	}
	schema, err := schemaextensions.NewSchema(definitions)
	if err != nil {
		panic(err)
	}
	return schema
}

// position is a GeoCoordinates value of a fixture
type position struct{ Lat, Lon float64 }

// withExtensions sets the extension properties of a fixture, by
// "<id>.<property>", from Go values.
func withExtensions(properties map[string]any) fixtureOption {
	return func(r *search.Resource) { r.SetExtensions(extensionValues(properties)) }
}

func extensionValues(properties map[string]any) map[string]schemaextensions.Value {
	values := make(map[string]schemaextensions.Value, len(properties))
	for key, value := range properties {
		values[key] = extensionValue(value)
	}
	return values
}

func extensionValue(value any) schemaextensions.Value {
	list := func(kind schemaextensions.Kind, items ...any) schemaextensions.Value {
		out := schemaextensions.Value{Kind: kind, IsList: true, List: []schemaextensions.Value{}}
		for _, item := range items {
			out.List = append(out.List, extensionValue(item))
		}
		return out
	}
	items := func(n int, at func(int) any) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = at(i)
		}
		return out
	}

	switch v := value.(type) {
	case string:
		return schemaextensions.Value{Kind: schemaextensions.String, Text: v}
	case int:
		return schemaextensions.Value{Kind: schemaextensions.Number, Number: json.Number(strconv.Itoa(v))}
	case float64:
		return schemaextensions.Value{Kind: schemaextensions.Number, Number: json.Number(strconv.FormatFloat(v, 'f', -1, 64))}
	case bool:
		return schemaextensions.Value{Kind: schemaextensions.Boolean, Bool: v}
	case time.Time:
		return schemaextensions.Value{Kind: schemaextensions.DateTime, Time: v}
	case position:
		return schemaextensions.Value{Kind: schemaextensions.Geo, Lat: v.Lat, Lon: v.Lon}
	case []string:
		return list(schemaextensions.String, items(len(v), func(i int) any { return v[i] })...)
	case []float64:
		return list(schemaextensions.Number, items(len(v), func(i int) any { return v[i] })...)
	case []bool:
		return list(schemaextensions.Boolean, items(len(v), func(i int) any { return v[i] })...)
	case []time.Time:
		return list(schemaextensions.DateTime, items(len(v), func(i int) any { return v[i] })...)
	}
	panic(fmt.Sprintf("no extension value: %T", value))
}

func day(year int, month time.Month, d int) time.Time {
	return time.Date(year, month, d, 0, 0, 0, 0, time.UTC)
}

func schemaExtensionsGroup() queryGroup {
	const project = "contoso_project."
	all := []string{"a.txt", "b.txt", "c.txt", "d.txt", "e.txt", "f.txt", "g.txt", "h.txt", "i.txt", "j.txt"}
	without := func(name string) []string {
		var out []string
		for _, n := range all {
			if n != name {
				out = append(out, n)
			}
		}
		return out
	}

	return queryGroup{
		name: "schemaextensions",
		fixtures: []search.Resource{
			fixtureDoc("a.txt", withExtensions(map[string]any{
				project + "status":   "Reviewed",
				project + "priority": 3,
				project + "ratio":    0.5,
				project + "due":      day(2026, time.October, 1),
				project + "done":     true,
			})),
			fixtureDoc("b.txt", withExtensions(map[string]any{
				project + "status":   "draft",
				project + "priority": 7,
				project + "ratio":    2.0,
				project + "due":      day(2027, time.January, 15),
				project + "done":     false,
			})),
			// more than one word
			fixtureDoc("c.txt", withExtensions(map[string]any{
				project + "status": "In Review",
			})),
			// the same property name in another extension, outside the full text search
			fixtureDoc("d.txt", withExtensions(map[string]any{
				"acme_review.status": "reviewed",
			})),
			fixtureDoc("e.txt"),
			// a string that reads like a date, outside the full text search
			fixtureDoc("f.txt", withExtensions(map[string]any{
				project + "note": "2026-10-01T00:00:00Z",
			})),
			fixtureDoc("g.txt", withExtensions(map[string]any{
				project + "subject": "Bauantrag Müller",
			})),
			// lists
			fixtureDoc("h.txt", withExtensions(map[string]any{
				project + "labels": []string{"Urgent", "customer"},
				project + "sizes":  []float64{1, 5, 10},
				project + "dates":  []time.Time{day(2026, time.January, 1), day(2028, time.January, 1)},
				project + "flags":  []bool{true, false},
			})),
			// positions: Berlin and Sydney
			fixtureDoc("i.txt", withExtensions(map[string]any{
				project + "site": position{Lat: 52.52, Lon: 13.40},
			})),
			fixtureDoc("j.txt", withExtensions(map[string]any{
				project + "site": position{Lat: -33.87, Lon: 151.21},
			})),
		},
		cases: []queryCase{
			// a string matches like every keyword: without regard to case, by
			// one of its words, as a whole with =, with a wildcard
			{id: 1, query: `contoso_project.status:reviewed`, want: []string{"a.txt"}},
			{id: 2, query: `contoso_project.status:REVIEWED`, want: []string{"a.txt"}},
			{id: 3, query: `contoso_project.status=Reviewed`, want: []string{"a.txt"}},
			{id: 4, query: `contoso_project.status:rev*`, want: []string{"a.txt"}},
			{id: 5, query: `contoso_project.status:review`, want: []string{"c.txt"}},
			{id: 6, query: `contoso_project.status="in review"`, want: []string{"c.txt"}},
			// the key matches in any case, like every key
			{id: 7, query: `Contoso_Project.Status:reviewed`, want: []string{"a.txt"}},
			{id: 8, query: `CONTOSO_PROJECT.PRIORITY>5`, want: []string{"b.txt"}},
			// the extension is part of the name
			{id: 9, query: `acme_review.status:reviewed`, want: []string{"d.txt"}},
			// numbers, dates and booleans
			{id: 10, query: `contoso_project.priority>5`, want: []string{"b.txt"}},
			{id: 11, query: `contoso_project.priority<=3`, want: []string{"a.txt"}},
			{id: 12, query: `contoso_project.priority:3`, want: []string{"a.txt"}},
			{id: 13, query: `contoso_project.ratio<1`, want: []string{"a.txt"}},
			{id: 14, query: `contoso_project.due>2026-12-31`, want: []string{"b.txt"}},
			{id: 15, query: `contoso_project.due<2026-12-31`, want: []string{"a.txt"}},
			{id: 16, query: `contoso_project.done:true`, want: []string{"a.txt"}},
			{id: 17, query: `contoso_project.done:false`, want: []string{"b.txt"}},
			// a string that reads like a date stays a string
			{id: 18, query: `contoso_project.note:2026*`, want: []string{"f.txt"}},
			// combined with the rest of the language
			{id: 19, query: `contoso_project.priority>5 AND contoso_project.status:draft`, want: []string{"b.txt"}},
			{id: 20, query: `contoso_project.priority:3 OR contoso_project.status:draft`, want: []string{"a.txt", "b.txt"}},
			{id: 21, query: `NOT contoso_project.status:draft`, want: without("b.txt")},
			{id: 22, query: `name:a.txt AND contoso_project.priority<5`, want: []string{"a.txt"}},
			// a property that is not defined is a key like any other the index does not know
			{id: 23, query: `contoso_project.unknown:reviewed`},
			{id: 24, query: `contoso_other.status:reviewed`},
			// without a property: the strings of the properties that are defined
			// for the full text search. d.txt holds "reviewed" and f.txt its note
			// outside of it, the number 3 of a.txt is no string.
			{id: 25, query: `extensions:reviewed`, want: []string{"a.txt"}},
			{id: 26, query: `extensions:bauantrag`, want: []string{"g.txt"}},
			{id: 27, query: `extensions:"Bauantrag Müller"`, want: []string{"g.txt"}},
			{id: 28, query: `extensions:2026*`},
			{id: 29, query: `extensions:3`},
			// a list matches when one of its values does
			{id: 30, query: `contoso_project.labels:urgent`, want: []string{"h.txt"}},
			{id: 31, query: `contoso_project.labels:customer`, want: []string{"h.txt"}},
			{id: 32, query: `contoso_project.labels:cust*`, want: []string{"h.txt"}},
			{id: 33, query: `contoso_project.sizes>7`, want: []string{"h.txt"}},
			{id: 34, query: `contoso_project.sizes:5`, want: []string{"h.txt"}},
			{id: 35, query: `contoso_project.sizes>10`},
			{id: 36, query: `contoso_project.dates>2027-06-01`, want: []string{"h.txt"}},
			{id: 37, query: `contoso_project.flags:false`, want: []string{"h.txt"}},
			{id: 38, query: `extensions:customer`, want: []string{"h.txt"}},
			// a position takes the geo predicates, and its parts are numbers
			{id: 39, query: `contoso_project.site:geo.distance(52.5, 13.4, 50km)`, want: []string{"i.txt"}},
			{id: 40, query: `contoso_project.site:geo.bbox(-40, 140, -30, 160)`, want: []string{"j.txt"}},
			{id: 41, query: `contoso_project.site:(geo.distance(52.5, 13.4, 50km) OR geo.distance(-33.9, 151.2, 50km))`, want: []string{"i.txt", "j.txt"}},
			{id: 42, query: `contoso_project.site.latitude>50`, want: []string{"i.txt"}},
			// a geo predicate on a property that is no position
			{id: 43, query: `contoso_project.status:geo.distance(52.5, 13.4, 50km)`, wantBadRequest: true},
			// the full text search takes the strings of these properties along: a
			// word without a key next to the name, the file content next to itself
			{id: 44, query: `reviewed`, want: []string{"a.txt"}},
			{id: 45, query: `content:reviewed`, want: []string{"a.txt"}},
			{id: 46, query: `content:"Bauantrag Müller"`, want: []string{"g.txt"}},
			{id: 47, query: `content:(bauantrag OR customer)`, want: []string{"g.txt", "h.txt"}},
			{id: 48, query: `bauantrag OR e.txt`, want: []string{"e.txt", "g.txt"}},
			{id: 49, query: `name:reviewed`},
			{id: 50, query: `NOT content:reviewed AND name:a.txt`},
			{id: 51, query: `content:2026*`},
		},
	}
}
