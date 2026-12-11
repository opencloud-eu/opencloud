package parity

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/reva/v3/pkg/schemaextensions"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/search/internal/opensearchtest"
	bleveEngine "github.com/opencloud-eu/opencloud/services/search/pkg/bleve"
	searchmapping "github.com/opencloud-eu/opencloud/services/search/pkg/mapping"
	"github.com/opencloud-eu/opencloud/services/search/pkg/opensearch"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

// The definitions come from configuration files and change between two starts
// of the service, while the index stays the same one: it takes new properties,
// keeps the fields of the ones that are gone, and refuses a property that
// comes with another type than it holds.
var _ = Describe("Schema extensions on an existing index", func() {
	status := schemaextensions.Property{Name: "status", Type: "String", FullText: true}
	priority := schemaextensions.Property{Name: "priority", Type: "Integer"}
	due := schemaextensions.Property{Name: "due", Type: "DateTime"}

	project := func(properties ...schemaextensions.Property) schemaextensions.Definition {
		return schemaextensions.Definition{ID: "contoso_project", TargetTypes: []string{schemaextensions.TargetDriveItem}, Properties: properties}
	}
	review := schemaextensions.Definition{
		ID:          "acme_review",
		TargetTypes: []string{schemaextensions.TargetDriveItem},
		Properties:  []schemaextensions.Property{{Name: "state", Type: "String"}},
	}
	none := func() *schemaextensions.Schema {
		schema, err := schemaextensions.NewSchema(nil)
		Expect(err).NotTo(HaveOccurred())
		return schema
	}

	// start opens the index the way a start of the service with these
	// definitions does. The classification is nil for an engine that does not
	// answer one.
	type start func(schema *schemaextensions.Schema) (search.Engine, *searchmapping.Classification, error)

	follows := func(start start, refresh func()) {
		GinkgoHelper()
		DeferCleanup(func() { search.SetSchemaExtensions(paritySchema()) })

		asks := func(e search.Engine, query string) []string {
			GinkgoHelper()
			refresh()
			names, err := ask(e, query, nil, 0)
			Expect(err).NotTo(HaveOccurred())
			return names
		}

		By("an index from before any definition")
		engine, _, err := start(none())
		Expect(err).NotTo(HaveOccurred())
		old := fixtureDoc("old.txt")
		Expect(engine.Upsert(old.ID, old)).To(Succeed())

		By("takes the properties of a new definition")
		engine, _, err = start(paritySchema(project(status, priority)))
		Expect(err).NotTo(HaveOccurred())
		doc := fixtureDoc("a.txt", withExtensions(map[string]any{
			"contoso_project.status":   "Reviewed",
			"contoso_project.priority": 3,
		}))
		Expect(engine.Upsert(doc.ID, doc)).To(Succeed())
		Expect(asks(engine, `contoso_project.priority>2`)).To(ConsistOf("a.txt"))
		Expect(asks(engine, `extensions:reviewed`)).To(ConsistOf("a.txt"))
		Expect(asks(engine, `reviewed`)).To(ConsistOf("a.txt"))
		found, err := run(engine, `content:reviewed`, nil, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(found.Matches).To(HaveLen(1))
		Expect(found.Matches[0].GetEntity().GetHighlights()).To(Equal("<mark>Reviewed</mark>"))
		Expect(asks(engine, `name:old.txt`)).To(ConsistOf("old.txt"))

		got, err := engine.Get(context.Background(), doc.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Extensions).To(Equal(doc.Extensions))
		resp, err := run(engine, `name:a.txt`, nil, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(resp.Matches).To(HaveLen(1))
		Expect(resp.Matches[0].GetEntity().GetExtensions()).To(Equal(map[string]string{
			"contoso_project.status":   "s:Reviewed",
			"contoso_project.priority": "n:3",
		}))

		By("starts when the definition is gone, and keeps the files findable")
		engine, classification, err := start(none())
		Expect(err).NotTo(HaveOccurred())
		if classification != nil {
			Expect(classification.Verdict).To(Equal(searchmapping.VerdictEqual))
			Expect(classification.Leftover).To(ContainElements("Extensions.contoso_project.status", "Extensions.contoso_project.priority"))
		}
		Expect(asks(engine, `name:a.txt`)).To(ConsistOf("a.txt"))
		Expect(asks(engine, `contoso_project.priority:3`)).To(BeEmpty())
		Expect(asks(engine, `reviewed`)).To(BeEmpty())
		resp, err = run(engine, `name:a.txt`, nil, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(resp.Matches[0].GetEntity().GetExtensions()).To(BeEmpty())

		By("takes another definition while that one is gone")
		engine, classification, err = start(paritySchema(review))
		Expect(err).NotTo(HaveOccurred())
		if classification != nil {
			Expect(classification.Verdict).To(Equal(searchmapping.VerdictAdditive))
			Expect(classification.Leftover).To(ContainElement("Extensions.contoso_project.priority"))
		}
		other := fixtureDoc("b.txt", withExtensions(map[string]any{"acme_review.state": "open"}))
		Expect(engine.Upsert(other.ID, other)).To(Succeed())
		Expect(asks(engine, `acme_review.state:open`)).To(ConsistOf("b.txt"))

		By("finds the old values again when the definition comes back, with a new property")
		engine, _, err = start(paritySchema(project(status, priority, due), review))
		Expect(err).NotTo(HaveOccurred())
		Expect(asks(engine, `contoso_project.priority>2`)).To(ConsistOf("a.txt"))
		Expect(asks(engine, `contoso_project.status:reviewed`)).To(ConsistOf("a.txt"))
		Expect(asks(engine, `acme_review.state:open`)).To(ConsistOf("b.txt"))

		By("refuses a property that comes back with another type")
		_, _, err = start(paritySchema(project(status, schemaextensions.Property{Name: "priority", Type: "String"}, due), review))
		Expect(err).To(MatchError(searchmapping.ErrManualActionRequired))
		Expect(err).To(MatchError(ContainSubstring(search.ExtensionTypeChanged)))
		Expect(err).To(MatchError(ContainSubstring("Extensions.contoso_project.priority")))

		By("and starts again with the former type")
		engine, _, err = start(paritySchema(project(status, priority, due), review))
		Expect(err).NotTo(HaveOccurred())
		Expect(asks(engine, `contoso_project.priority>2`)).To(ConsistOf("a.txt"))
	}

	It("bleve follows the definitions", func() {
		root := GinkgoT().TempDir()
		var stop func()
		DeferCleanup(func() {
			if stop != nil {
				stop()
			}
		})

		follows(func(schema *schemaextensions.Schema) (search.Engine, *searchmapping.Classification, error) {
			if stop != nil {
				stop()
				stop = nil
			}
			search.SetSchemaExtensions(schema)
			idx, classification, err := bleveEngine.NewIndex(root, log.NopLogger())
			if err != nil {
				return nil, &classification, err
			}
			stop = func() { _ = idx.Close() }
			return bleveEngine.NewBackend(idx, log.NopLogger()), &classification, nil
		}, func() {})
	})

	It("OpenSearch follows the definitions", func() {
		ctx := context.Background()
		tc := opensearchtest.NewDefaultTestClient(GinkgoTB(), openSearchClient)
		base := "opencloud-test-engine-parity-schemaextensions-schema"
		index := opensearch.VersionedIndexName(base)
		if err := tc.IndicesReset(ctx, []string{index}); err != nil {
			Skip(err.Error())
		}
		DeferCleanup(func() { _ = tc.IndicesDelete(ctx, []string{index}) })

		follows(func(schema *schemaextensions.Schema) (search.Engine, *searchmapping.Classification, error) {
			search.SetSchemaExtensions(schema)
			backend, err := opensearch.NewBackend(ctx, base, tc.Client(), log.NopLogger())
			if err != nil {
				return nil, nil, err
			}
			return backend, nil, nil
		}, func() { tc.Require.IndicesRefresh([]string{index}, nil) })
	})
})
