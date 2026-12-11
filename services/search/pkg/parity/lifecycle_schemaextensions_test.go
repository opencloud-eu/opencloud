package parity

import (
	"context"

	"github.com/opencloud-eu/reva/v3/pkg/schemaextensions"

	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

func schemaExtensionsLifecycle() lifecycleGroup {
	const priority = "contoso_project.priority"
	const subject = "contoso_project.subject"

	doc := fixtureDoc("a.txt", withTags("old"), withExtensions(map[string]any{
		priority: 3,
		subject:  "Akte",
	}))

	changed := extensionValues(map[string]any{priority: 8, subject: "Vorgang"})
	withChanges := doc
	withChanges.SetExtensions(changed)

	onlySubject := extensionValues(map[string]any{subject: "Akte"})
	none := map[string]schemaextensions.Value{}

	asWritten := []expectation{
		{priority + `>2`, []string{"a.txt"}},
		{priority + `:3`, []string{"a.txt"}},
		{`extensions:akte`, []string{"a.txt"}},
	}
	asChanged := []expectation{
		{priority + `:3`, nil},
		{priority + `>5`, []string{"a.txt"}},
		{`extensions:akte`, nil},
		{`extensions:vorgang`, []string{"a.txt"}},
	}

	return lifecycleGroup{
		name:     "schemaextensions",
		fixtures: []search.Resource{doc},
		cases: []lifecycleCase{
			{
				id: 1, title: "a file written again takes the new values",
				do:     func(e search.Engine) error { return e.Upsert(withChanges.ID, withChanges) },
				expect: asChanged,
			},
			{
				id: 2, title: "a metadata update takes the new values",
				do: func(e search.Engine) error {
					return e.Update(context.Background(), doc.ID, search.MetadataUpdate{Tags: doc.Tags, Extensions: &changed})
				},
				expect: append(asChanged, expectation{`tag:old`, []string{"a.txt"}}),
			},
			{
				id: 3, title: "a metadata update takes a property away",
				do: func(e search.Engine) error {
					return e.Update(context.Background(), doc.ID, search.MetadataUpdate{Tags: doc.Tags, Extensions: &onlySubject})
				},
				expect: []expectation{
					{priority + `>2`, nil},
					{subject + `:akte`, []string{"a.txt"}},
					{`extensions:akte`, []string{"a.txt"}},
				},
			},
			{
				id: 4, title: "a metadata update can take the last property away",
				do: func(e search.Engine) error {
					return e.Update(context.Background(), doc.ID, search.MetadataUpdate{Tags: doc.Tags, Extensions: &none})
				},
				expect: []expectation{
					{priority + `>2`, nil},
					{`extensions:akte`, nil},
					{`name:a.txt`, []string{"a.txt"}},
				},
			},
			{
				id: 5, title: "a tag update keeps the extensions",
				do: func(e search.Engine) error {
					return e.Update(context.Background(), doc.ID, search.MetadataUpdate{Tags: []string{"new"}})
				},
				expect: append(asWritten, expectation{`tag:new`, []string{"a.txt"}}),
			},
			{
				id: 6, title: "delete and restore keep the extensions",
				do: func(e search.Engine) error {
					if err := e.Delete(doc.ID); err != nil {
						return err
					}
					return e.Restore(doc.ID)
				},
				expect: asWritten,
			},
			{
				id: 7, title: "a move keeps the extensions",
				do: func(e search.Engine) error { return e.Move(doc.ID, doc.ParentID, "./b.txt") },
				expect: []expectation{
					{priority + `>2`, []string{"b.txt"}},
					{`extensions:akte`, []string{"b.txt"}},
				},
			},
		},
	}
}
