package parity

import (
	"context"

	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

func openExtensionsLifecycle() lifecycleGroup {
	const priority = "com.example.project.priority"
	const field = "extensions." + priority

	const subject = "com.example.project.subject"

	doc := fixtureDoc("a.txt", withTags("old"), withExtensions(map[string]search.Extension{
		priority: plain(float64(3)),
		subject:  searchable("Akte"),
	}))

	textProperties := map[string]search.Extension{priority: searchable("hoch")}
	asText := doc
	asText.SetExtensions(textProperties)

	isNumber := []expectation{
		{field + `>2`, []string{"a.txt"}},
		{field + `:3`, []string{"a.txt"}},
		{`extensions:akte`, []string{"a.txt"}},
	}
	isText := []expectation{
		{field + `>2`, nil},
		{field + `:3`, nil},
		{field + `:hoch`, []string{"a.txt"}},
		{`extensions:hoch`, []string{"a.txt"}},
		{`extensions:akte`, nil},
	}

	return lifecycleGroup{
		name:     "openextensions",
		fixtures: []search.Resource{doc},
		cases: []lifecycleCase{
			{
				id: 1, title: "a property written with another type loses the old one",
				do:     func(e search.Engine) error { return e.Upsert(asText.ID, asText) },
				expect: isText,
			},
			{
				id: 2, title: "a metadata update with another type loses the old one too",
				do: func(e search.Engine) error {
					return e.Update(context.Background(), doc.ID, search.MetadataUpdate{Tags: doc.Tags, Extensions: &textProperties})
				},
				expect: append(isText, expectation{`tag:old`, []string{"a.txt"}}),
			},
			{
				id: 3, title: "a metadata update can take the last property away",
				do: func(e search.Engine) error {
					return e.Update(context.Background(), doc.ID, search.MetadataUpdate{Tags: doc.Tags, Extensions: &map[string]search.Extension{}})
				},
				expect: []expectation{
					{field + `>2`, nil},
					{field + `:3`, nil},
					{`extensions:akte`, nil},
					{`name:a.txt`, []string{"a.txt"}},
				},
			},
			{
				id: 4, title: "a tag update keeps the extensions",
				do: func(e search.Engine) error {
					return e.Update(context.Background(), doc.ID, search.MetadataUpdate{Tags: []string{"new"}})
				},
				expect: append(isNumber, expectation{`tag:new`, []string{"a.txt"}}),
			},
			{
				id: 5, title: "delete and restore keep the extensions",
				do: func(e search.Engine) error {
					if err := e.Delete(doc.ID); err != nil {
						return err
					}
					return e.Restore(doc.ID)
				},
				expect: isNumber,
			},
			{
				id: 6, title: "a move keeps the extensions",
				do: func(e search.Engine) error { return e.Move(doc.ID, doc.ParentID, "./b.txt") },
				expect: []expectation{
					{field + `>2`, []string{"b.txt"}},
					{`extensions:akte`, []string{"b.txt"}},
				},
			},
		},
	}
}
