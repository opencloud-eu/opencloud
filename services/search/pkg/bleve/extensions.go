package bleve

import (
	"strings"
	"time"

	"github.com/blevesearch/bleve/v2/document"
	"github.com/blevesearch/bleve/v2/mapping"
	index "github.com/blevesearch/bleve_index_api"

	"github.com/opencloud-eu/opencloud/services/search/pkg/content"
	searchmapping "github.com/opencloud-eu/opencloud/services/search/pkg/mapping"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

// newDocument maps the resource through the index mapping and adds its
// extension properties as fields of their own type. They are no part of the
// mapping, and the dynamic mapping of bleve guesses a type from the value: a
// string that reads like a date would be indexed as a date.
func newDocument(m mapping.IndexMapping, id string, r search.Resource) (*document.Document, error) {
	data, err := prepareDocument(r)
	if err != nil {
		return nil, err
	}
	doc := document.NewDocument(id)
	if err := m.MapDocument(doc, data); err != nil {
		return nil, err
	}
	addExtensionFields(doc, r.Extensions)
	return doc, nil
}

func addExtensionFields(doc *document.Document, properties map[string]search.Extension) {
	// what a property is comes back from the stored values, the typed fields
	// only answer queries
	if stored := search.ExtensionsStored(properties); stored != "" {
		doc.AddField(document.NewTextFieldCustom(search.ExtensionStoredField(), nil, []byte(stored), index.StoreField, nil))
	}

	const stored = index.IndexField | index.DocValues
	for name, value := range search.ExtensionIndexFields(properties) {
		field := search.ExtensionsField + "." + name
		text := func(at []uint64, v string) {
			opts := index.FieldIndexingOptions(stored)
			if strings.HasSuffix(name, searchmapping.LowercaseSuffix) {
				opts = index.IndexField
			}
			// no analyzer: the value is one term
			doc.AddField(document.NewTextFieldCustom(field, at, []byte(v), opts, nil))
		}
		date := func(at []uint64, v time.Time) {
			if f, err := document.NewDateTimeFieldWithIndexingOptions(field, at, v, time.RFC3339Nano, stored); err == nil {
				doc.AddField(f)
			}
		}

		// a list is the same field once per value
		switch v := value.(type) {
		case string:
			text(nil, v)
		case []string:
			for i := range v {
				text([]uint64{uint64(i)}, v[i])
			}
		case float64:
			doc.AddField(document.NewNumericFieldWithIndexingOptions(field, nil, v, stored))
		case []float64:
			for i := range v {
				doc.AddField(document.NewNumericFieldWithIndexingOptions(field, []uint64{uint64(i)}, v[i], stored))
			}
		case bool:
			doc.AddField(document.NewBooleanFieldWithIndexingOptions(field, nil, v, stored))
		case []bool:
			for i := range v {
				doc.AddField(document.NewBooleanFieldWithIndexingOptions(field, []uint64{uint64(i)}, v[i], stored))
			}
		case content.GeoPoint:
			doc.AddField(document.NewGeoPointFieldWithIndexingOptions(field, nil, v.Lon, v.Lat, stored))
		case time.Time:
			date(nil, v)
		case []time.Time:
			for i := range v {
				date([]uint64{uint64(i)}, v[i])
			}
		}
	}
}

// extensionsOf reads the extension properties back from the stored fields of a hit
func extensionsOf(fields map[string]any) map[string]search.Extension {
	return search.ExtensionsFromStored(fields[search.ExtensionStoredField()])
}
