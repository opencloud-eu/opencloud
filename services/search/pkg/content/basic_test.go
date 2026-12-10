package content_test

import (
	"time"

	"github.com/opencloud-eu/opencloud/pkg/conversions"

	"context"
	"encoding/json"

	storageProvider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	cs3Types "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/search/pkg/content"
)

var _ = Describe("Basic", func() {
	var (
		basic  content.Extractor
		logger = log.NewLogger()
		ctx    = context.TODO()
	)

	BeforeEach(func() {
		basic, _ = content.NewBasicExtractor(logger)
	})

	Describe("extract", func() {
		It("basic fields", func() {
			ri := &storageProvider.ResourceInfo{
				Name:     "bar.pdf",
				Path:     "./foo/bar.pdf",
				Size:     1024,
				MimeType: "application/pdf",
			}

			doc, err := basic.Extract(ctx, ri)

			Expect(err).To(BeNil())
			Expect(doc).ToNot(BeNil())
			Expect(doc.Name).To(Equal(ri.Name))
			Expect(doc.Size).To(Equal(ri.Size))
			Expect(doc.MimeType).To(Equal(ri.MimeType))
		})

		It("reads the open extension properties with their types", func() {
			ri := &storageProvider.ResourceInfo{
				ArbitraryMetadata: &storageProvider.ArbitraryMetadata{
					Metadata: map[string]string{
						"http://opencloud.eu/ns/extensions/com.example.project/status":   "s:reviewed",
						"http://opencloud.eu/ns/extensions/com.example.project/subject":  "s+:Akte",
						"http://opencloud.eu/ns/extensions/com.example.project/priority": "n:3",
						"http://opencloud.eu/ns/extensions/com.example.project/done":     "b:true",
						"http://opencloud.eu/ns/extensions/com.example.project/due":      "d:2026-10-01T00:00:00Z",
						"http://opencloud.eu/ns/extensions/com.example.project/labels":   `S+:["urgent","customer"]`,
						"http://opencloud.eu/ns/extensions/com.example.project/sizes":    `N:[1,2.5]`,
						// without a type, of an unknown type, in another namespace
						"http://opencloud.eu/ns/extensions/com.example.project/legacy": "reviewed",
						"http://opencloud.eu/ns/extensions/com.example.project/future": "x:1",
						"http://example.org/ns/other":                                  "s:reviewed",
						"tags":                                                         "a,b",
					},
				},
			}

			doc, err := basic.Extract(ctx, ri)

			Expect(err).To(BeNil())
			Expect(doc.Extensions).To(Equal(map[string]content.Extension{
				"com.example.project.status":   {Value: "reviewed", Stored: "s:reviewed"},
				"com.example.project.subject":  {Value: "Akte", Searchable: true, Stored: "s+:Akte"},
				"com.example.project.priority": {Value: float64(3), Stored: "n:3"},
				"com.example.project.done":     {Value: true, Stored: "b:true"},
				"com.example.project.due":      {Value: time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC), Stored: "d:2026-10-01T00:00:00Z"},
				"com.example.project.labels":   {Value: []string{"urgent", "customer"}, Searchable: true, Stored: `S+:["urgent","customer"]`},
				"com.example.project.sizes":    {Value: []float64{1, 2.5}, Stored: `N:[1,2.5]`},
			}))
			Expect(doc.ExtensionValues).To(Equal([]string{"Akte", "customer", "urgent"}))
			Expect(doc.Tags).To(Equal([]string{"a", "b"}))
		})

		It("adds tags", func() {
			for _, data := range []struct {
				tags   string
				expect []string
			}{
				{tags: "", expect: []string{}},
				{tags: ",,,", expect: []string{}},
				{tags: ",foo,,", expect: []string{"foo"}},
				{tags: ",foo,,bar,", expect: []string{"foo", "bar"}},
			} {
				ri := &storageProvider.ResourceInfo{
					ArbitraryMetadata: &storageProvider.ArbitraryMetadata{
						Metadata: map[string]string{
							"tags": data.tags,
						},
					},
				}

				doc, err := basic.Extract(ctx, ri)
				Expect(err).To(BeNil())
				Expect(doc).ToNot(BeNil())
				Expect(doc.Tags).To(Equal(data.expect))
			}
		})

		It("RFC3339 mtime", func() {
			for _, data := range []struct {
				second uint64
				expect *time.Time
			}{
				{second: 4000, expect: conversions.ToPointer(time.Unix(4000, 0).UTC())},
				{second: 3000, expect: conversions.ToPointer(time.Unix(3000, 0).UTC())},
				{},
			} {
				ri := &storageProvider.ResourceInfo{}

				if data.second != 0 {
					ri.Mtime = &cs3Types.Timestamp{Seconds: data.second}
				}

				doc, err := basic.Extract(ctx, ri)
				Expect(err).To(BeNil())
				Expect(doc).ToNot(BeNil())
				Expect(doc.Mtime).To(Equal(data.expect))
			}
		})

		It("extracts favorites", func() {
			favorites := []string{"foo", "bar"}
			favBytes, _ := json.Marshal(favorites)

			ri := &storageProvider.ResourceInfo{
				Opaque: &cs3Types.Opaque{
					Map: map[string]*cs3Types.OpaqueEntry{
						"favorites": {
							Decoder: "json",
							Value:   favBytes,
						},
					},
				},
			}

			doc, err := basic.Extract(ctx, ri)
			Expect(err).To(BeNil())
			Expect(doc).ToNot(BeNil())
			Expect(doc.Favorites).To(Equal(favorites))
		})
	})
})
