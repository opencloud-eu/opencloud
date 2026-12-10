package parity

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	bleveSearch "github.com/blevesearch/bleve/v2"
	bleveMapping "github.com/blevesearch/bleve/v2/mapping"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	opensearchgoAPI "github.com/opensearch-project/opensearch-go/v4/opensearchapi"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/search/internal/opensearchtest"
	bleveEngine "github.com/opencloud-eu/opencloud/services/search/pkg/bleve"
	"github.com/opencloud-eu/opencloud/services/search/pkg/content"
	searchmapping "github.com/opencloud-eu/opencloud/services/search/pkg/mapping"
	"github.com/opencloud-eu/opencloud/services/search/pkg/opensearch"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

// An index built before the extensions has to take them without a new index:
// the values field as an additive change, the typed fields of the properties
// without any change to the mapping in code.
var _ = Describe("Open extensions on an existing index", func() {
	const project = "com.example.project."
	valueFields := []string{
		search.ExtensionValuesField,
		search.ExtensionValuesField + searchmapping.LowercaseSuffix,
		search.ExtensionValuesField + searchmapping.WordsSuffix,
	}

	doc := fixtureDoc("a.txt", withExtensions(map[string]search.Extension{
		project + "status":   searchable("Reviewed"),
		project + "priority": plain(float64(3)),
		project + "due":      plain(day(2026, time.October, 1)),
		project + "done":     plain(true),
		project + "note":     plain("2026-10-01T00:00:00Z"),
		project + "site":     plain(content.GeoPoint{Lat: 52.5, Lon: 13.4}),
		project + "labels":   plain([]string{"a", "b"}),
		project + "sizes":    plain([]float64{1, 2.5}),
		project + "dates":    plain([]time.Time{day(2026, time.January, 1), day(2028, time.January, 1)}),
	}))
	old := fixtureDoc("old.txt")

	asks := func(e search.Engine, query string) []string {
		GinkgoHelper()
		names, err := ask(e, query, nil, 0)
		Expect(err).NotTo(HaveOccurred())
		return names
	}

	It("bleve takes them and opens again unchanged", func() {
		root := GinkgoT().TempDir()
		path := filepath.Join(root, fmt.Sprintf("bleve-v%d", search.SchemaVersion))

		before, err := bleveEngine.NewMapping()
		Expect(err).NotTo(HaveOccurred())
		impl := before.(*bleveMapping.IndexMappingImpl)
		for _, f := range valueFields {
			Expect(impl.DefaultMapping.Properties).To(HaveKey(f))
			delete(impl.DefaultMapping.Properties, f)
		}
		idx, err := bleveSearch.New(path, before)
		Expect(err).NotTo(HaveOccurred())
		Expect(idx.Index(old.ID, map[string]any{"ID": old.ID, "Name": old.Name, "RootID": old.RootID, "Path": old.Path})).To(Succeed())
		Expect(idx.Close()).To(Succeed())

		idx, classification, err := bleveEngine.NewIndex(root, log.NopLogger())
		Expect(err).NotTo(HaveOccurred())
		Expect(classification.Verdict).To(Equal(searchmapping.VerdictAdditive))
		Expect(classification.NewFields).To(ConsistOf(valueFields))

		backend := bleveEngine.NewBackend(idx, log.NopLogger())
		Expect(backend.Upsert(doc.ID, doc)).To(Succeed())
		Expect(asks(backend, `extensions.com.example.project.priority>2`)).To(ConsistOf("a.txt"))
		Expect(asks(backend, `extensions:reviewed`)).To(ConsistOf("a.txt"))
		Expect(idx.Close()).To(Succeed())

		// the next start: the typed fields are in the index and not in the mapping
		idx, classification, err = bleveEngine.NewIndex(root, log.NopLogger())
		Expect(err).NotTo(HaveOccurred())
		Expect(classification.Verdict).To(Equal(searchmapping.VerdictEqual))
		DeferCleanup(func() { _ = idx.Close() })

		backend = bleveEngine.NewBackend(idx, log.NopLogger())
		Expect(asks(backend, `extensions.com.example.project.priority>2`)).To(ConsistOf("a.txt"))
		Expect(asks(backend, `extensions.com.example.project.due<2027-01-01`)).To(ConsistOf("a.txt"))
		// the string that reads like a date was not indexed as a date
		Expect(asks(backend, `extensions.com.example.project.note<2027-01-01`)).To(BeEmpty())
		Expect(asks(backend, `extensions.com.example.project.note:2026*`)).To(ConsistOf("a.txt"))

		got, err := backend.Get(context.Background(), doc.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Extensions).To(Equal(doc.Extensions))
		expectHitCarriesStored(backend, doc)
	})

	It("OpenSearch takes them and reconciles again unchanged", func() {
		ctx := context.Background()
		tc := opensearchtest.NewDefaultTestClient(GinkgoTB(), openSearchClient)
		base := "opencloud-test-engine-parity-openextensions-schema"
		index := opensearch.VersionedIndexName(base)
		if err := tc.IndicesReset(ctx, []string{index}); err != nil {
			Skip(err.Error())
		}
		DeferCleanup(func() { _ = tc.IndicesDelete(ctx, []string{index}) })

		// the index of a release before the extensions
		body := opensearch.IndexManagerLatest.String()
		var err error
		body, err = sjson.Delete(body, "mappings.dynamic_templates")
		Expect(err).NotTo(HaveOccurred())
		for _, f := range valueFields {
			body, err = sjson.Delete(body, "mappings.properties."+f)
			Expect(err).NotTo(HaveOccurred())
		}
		tc.Require.IndicesCreate(index, strings.NewReader(body))

		mappings := func() gjson.Result {
			GinkgoHelper()
			resp, err := tc.Client().Indices.Get(ctx, opensearchgoAPI.IndicesGetReq{Indices: []string{index}})
			Expect(err).NotTo(HaveOccurred())
			raw, err := json.Marshal((*resp.IndicesGetRespData)[index])
			Expect(err).NotTo(HaveOccurred())
			return gjson.ParseBytes(raw).Get("mappings")
		}
		Expect(mappings().Get("dynamic_templates").Exists()).To(BeFalse())
		fieldsBefore := countMappers(mappings().Get("properties"))

		backend, err := opensearch.NewBackend(ctx, base, tc.Client(), log.NopLogger())
		Expect(err).NotTo(HaveOccurred())
		Expect(mappings().Get("dynamic_templates").Array()).To(HaveLen(7))
		Expect(mappings().Get("properties." + search.ExtensionValuesField + ".type").String()).To(Equal("keyword"))
		fieldsInCode := countMappers(mappings().Get("properties"))

		Expect(backend.Upsert(old.ID, old)).To(Succeed())
		Expect(backend.Upsert(doc.ID, doc)).To(Succeed())
		tc.Require.IndicesRefresh([]string{index}, nil)

		property := func(name string) string {
			GinkgoHelper()
			return mappings().Get("properties.Extensions.properties.com.properties.example.properties.project.properties." + name + ".type").String()
		}
		Expect(property("status_s")).To(Equal("keyword"))
		Expect(property("status_s_lowercase")).To(Equal("keyword"))
		Expect(property("priority_n")).To(Equal("double"))
		Expect(property("due_d")).To(Equal("date"))
		Expect(property("done_b")).To(Equal("boolean"))
		Expect(property("site_g")).To(Equal("geo_point"))
		// the string that reads like a date is a keyword, the template wins over date detection
		Expect(property("note_s")).To(Equal("keyword"))
		fieldsWithExtensions := countMappers(mappings().Get("properties"))
		AddReportEntry("OpenSearch mappers", fmt.Sprintf("old index %d, code mapping %d, with 9 properties of one extension %d",
			fieldsBefore, fieldsInCode, fieldsWithExtensions))

		Expect(asks(backend, `extensions.com.example.project.priority>2`)).To(ConsistOf("a.txt"))
		Expect(asks(backend, `extensions.com.example.project.note<2027-01-01`)).To(BeEmpty())
		Expect(asks(backend, `extensions:reviewed`)).To(ConsistOf("a.txt"))

		// the next start reconciles the index that now holds fields the code does not know
		Expect(opensearch.IndexManagerLatest.Apply(ctx, index, tc.Client(), log.NopLogger())).To(Succeed())
		again, err := opensearch.NewBackend(ctx, base, tc.Client(), log.NopLogger())
		Expect(err).NotTo(HaveOccurred())
		Expect(asks(again, `extensions.com.example.project.due<2027-01-01`)).To(ConsistOf("a.txt"))

		got, err := again.Get(ctx, doc.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Extensions).To(Equal(doc.Extensions))
		expectHitCarriesStored(again, doc)
	})

	It("OpenSearch keeps a file findable when its index takes no further field", func() {
		ctx := context.Background()
		tc := opensearchtest.NewDefaultTestClient(GinkgoTB(), openSearchClient)
		base := "opencloud-test-engine-parity-openextensions-limit"
		index := opensearch.VersionedIndexName(base)
		if err := tc.IndicesReset(ctx, []string{index}); err != nil {
			Skip(err.Error())
		}
		DeferCleanup(func() { _ = tc.IndicesDelete(ctx, []string{index}) })

		backend, err := opensearch.NewBackend(ctx, base, tc.Client(), log.NopLogger())
		Expect(err).NotTo(HaveOccurred())

		// room for the extensions object, the three name segments, the stored
		// values and two properties. OpenSearch refuses a document that brings
		// one field more as a whole.
		_, err = tc.Client().Indices.Settings.Put(ctx, opensearchgoAPI.SettingsPutReq{
			Indices: []string{index},
			Body:    strings.NewReader(`{"index": {"mapping": {"total_fields": {"limit": 111}}}}`),
		})
		Expect(err).NotTo(HaveOccurred())

		fits := fixtureDoc("fits.txt", withExtensions(map[string]search.Extension{
			project + "one": plain(float64(1)),
			project + "two": plain(float64(2)),
		}))
		Expect(backend.Upsert(fits.ID, fits)).To(Succeed())

		tooMany := fixtureDoc("toomany.txt", withExtensions(map[string]search.Extension{
			project + "one":   plain(float64(1)),
			project + "three": plain(float64(3)),
			project + "title": searchable("Akte"),
		}))
		Expect(backend.Upsert(tooMany.ID, tooMany)).To(Succeed())
		tc.Require.IndicesRefresh([]string{index}, nil)

		// the file is there, with what it is and with its searchable values
		Expect(asks(backend, `name:toomany.txt`)).To(ConsistOf("toomany.txt"))
		Expect(asks(backend, `extensions:akte`)).To(ConsistOf("toomany.txt"))
		got, err := backend.Get(ctx, tooMany.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Extensions).To(Equal(tooMany.Extensions))
		// its properties are not searchable by name, not even the ones the index knows
		Expect(asks(backend, `extensions.com.example.project.three>2`)).To(BeEmpty())
		Expect(asks(backend, `extensions.com.example.project.one:1`)).To(ConsistOf("fits.txt"))

		// a metadata update that brings a field too many
		more := map[string]search.Extension{
			project + "one":  plain(float64(5)),
			project + "four": plain(float64(4)),
		}
		Expect(backend.Update(ctx, fits.ID, search.MetadataUpdate{Extensions: &more})).To(Succeed())
		tc.Require.IndicesRefresh([]string{index}, nil)
		Expect(asks(backend, `name:fits.txt`)).To(ConsistOf("fits.txt"))
		got, err = backend.Get(ctx, fits.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Extensions).To(Equal(more))
		Expect(asks(backend, `extensions.com.example.project.one:1`)).To(BeEmpty())
	})
})

// expectHitCarriesStored holds a search hit to carrying the properties the way
// the storage holds them
func expectHitCarriesStored(e search.Engine, doc search.Resource) {
	GinkgoHelper()
	resp, err := run(e, `name:"`+doc.Name+`"`, nil, 0)
	Expect(err).NotTo(HaveOccurred())
	Expect(resp.Matches).To(HaveLen(1))

	want := map[string]string{}
	for key, property := range doc.Extensions {
		want[key] = property.Stored
	}
	Expect(resp.Matches[0].GetEntity().GetExtensions()).To(Equal(want))
}

// countMappers counts what OpenSearch counts against the field limit of an
// index: every field and every object on the way to it.
func countMappers(properties gjson.Result) int {
	n := 0
	properties.ForEach(func(_, node gjson.Result) bool {
		n++
		if sub := node.Get("properties"); sub.Exists() {
			n += countMappers(sub)
		}
		if multi := node.Get("fields"); multi.Exists() {
			n += countMappers(multi)
		}
		return true
	})
	return n
}
