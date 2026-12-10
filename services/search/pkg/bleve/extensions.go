package bleve

import (
	"strings"
	"time"

	"github.com/blevesearch/bleve/v2/document"
	"github.com/blevesearch/bleve/v2/mapping"
	index "github.com/blevesearch/bleve_index_api"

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

func addExtensionFields(doc *document.Document, values map[string]any) {
	const stored = index.IndexField | index.StoreField | index.DocValues
	for name, value := range search.ExtensionIndexFields(values) {
		field := search.ExtensionsField + "." + name
		switch v := value.(type) {
		case string:
			opts := stored
			if strings.HasSuffix(name, searchmapping.LowercaseSuffix) {
				opts = index.IndexField
			}
			// no analyzer: the value is one term
			doc.AddField(document.NewTextFieldCustom(field, nil, []byte(v), opts, nil))
		case float64:
			doc.AddField(document.NewNumericFieldWithIndexingOptions(field, nil, v, stored))
		case bool:
			doc.AddField(document.NewBooleanFieldWithIndexingOptions(field, nil, v, stored))
		case time.Time:
			if f, err := document.NewDateTimeFieldWithIndexingOptions(field, nil, v, time.RFC3339Nano, stored); err == nil {
				doc.AddField(f)
			}
		}
	}
}

// extensionsOf reads the extension properties back from the stored fields of a hit
func extensionsOf(fields map[string]any) map[string]any {
	typed := map[string]any{}
	for name, value := range fields {
		if rest, ok := strings.CutPrefix(name, search.ExtensionsField+"."); ok {
			typed[rest] = value
		}
	}
	return search.ExtensionValuesOf(typed)
}
