package search

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	libregraph "github.com/opencloud-eu/libre-graph-api-go"
	"github.com/opencloud-eu/reva/v3/pkg/schemaextensions"

	"github.com/opencloud-eu/opencloud/services/search/pkg/content"
	"github.com/opencloud-eu/opencloud/services/search/pkg/mapping"
)

// ExtensionsField is the index object that holds the schema extension
// properties of a resource, "<id>.<property>" below it. KQL names a property
// without it.
const ExtensionsField = "Extensions"

// ExtensionValuesField collects the strings of the extension properties that
// take part in the full text search.
const ExtensionValuesField = "ExtensionValues"

// ExtensionTypeChanged explains a breaking difference of the index mapping
// below the extensions object: an index field keeps its type for good.
const ExtensionTypeChanged = "a schema extension property has another type than the search index holds for it: give the property its former type again, or define it under another name"

// extensionFields is what the schema extension definitions mean for the index.
// The properties are described as a struct type, so everything that derives
// from the type of a resource derives the same for them: the mappings of both
// engines, the field types, the KQL keys and the sibling fields.
type extensionFields struct {
	schema *schemaextensions.Schema
	// typ is nil without definitions
	typ reflect.Type
	// overrides are keyed relative to the extensions object, the other maps by
	// the full name of the index field
	overrides map[string]mapping.FieldOpts
	types     map[string]string
	keys      map[string]string
	siblings  map[string]mapping.Siblings
	// fullText says that a property takes part in the full text search
	fullText bool
}

var extensions atomic.Pointer[extensionFields]

// FullTextExtensions reports whether a schema extension property takes part in
// the full text search. A search word without a key and a search of the file
// content then search ExtensionValuesField too.
func FullTextExtensions() bool { return extensions.Load().fullText }

func init() {
	extensions.Store(&extensionFields{})
}

// SetSchemaExtensions makes the properties of the definitions index fields. It
// is called once, before an index is opened or a query is parsed.
func SetSchemaExtensions(schema *schemaextensions.Schema) {
	content.SetSchemaExtensions(schema)

	e := &extensionFields{schema: schema}
	for _, d := range schema.Definitions() {
		for _, p := range d.Properties {
			e.fullText = e.fullText || p.FullText
		}
	}
	if len(schema.Definitions()) == 0 {
		extensions.Store(e)
		return
	}

	notInAll := false
	e.overrides = map[string]mapping.FieldOpts{}
	definitions := make([]reflect.StructField, 0, len(schema.Definitions()))
	for i, d := range schema.Definitions() {
		properties := make([]reflect.StructField, 0, len(d.Properties))
		for j, p := range d.Properties {
			properties = append(properties, reflect.StructField{
				Name: "P" + strconv.Itoa(j),
				Type: extensionGoType(p),
				Tag:  reflect.StructTag(`json:"` + p.Name + `"`),
			})
			switch p.Kind() {
			case schemaextensions.Geo:
				e.overrides[d.ID+"."+p.Name] = mapping.FieldOpts{Type: mapping.TypeGeopoint}
			case schemaextensions.String:
				e.overrides[d.ID+"."+p.Name] = mapping.FieldOpts{IncludeInAll: &notInAll}
			}
		}
		definitions = append(definitions, reflect.StructField{
			Name: "D" + strconv.Itoa(i),
			Type: reflect.StructOf(properties),
			Tag:  reflect.StructTag(`json:"` + d.ID + `"`),
		})
	}
	e.typ = reflect.StructOf(definitions)

	e.types = map[string]string{}
	for field, fieldType := range mapping.FieldTypes(e.typ, e.overrides) {
		e.types[ExtensionsField+"."+field] = fieldType
	}
	e.keys = map[string]string{}
	for key, field := range mapping.FieldNameIndex(e.typ, e.overrides) {
		e.keys[key] = ExtensionsField + "." + field
	}
	e.siblings = map[string]mapping.Siblings{}
	for field, siblings := range mapping.SearchSiblings(e.typ, e.overrides) {
		e.siblings[ExtensionsField+"."+field] = siblings
	}
	extensions.Store(e)
}

func extensionGoType(p schemaextensions.Property) reflect.Type {
	var t reflect.Type
	switch p.Kind() {
	case schemaextensions.Number:
		// whole numbers too: a property that changes between Integer and
		// Double keeps its index field
		t = reflect.TypeFor[float64]()
	case schemaextensions.Boolean:
		t = reflect.TypeFor[bool]()
	case schemaextensions.DateTime:
		t = reflect.TypeFor[time.Time]()
	case schemaextensions.Geo:
		return reflect.TypeFor[libregraph.GeoCoordinates]()
	default:
		t = reflect.TypeFor[string]()
	}
	if p.IsList() {
		return reflect.SliceOf(t)
	}
	return t
}

// ExtensionsMapping answers the type and the field overrides the engines build
// the mapping of the extensions object from, a nil type without definitions.
func ExtensionsMapping() (reflect.Type, map[string]mapping.FieldOpts) {
	e := extensions.Load()
	return e.typ, e.overrides
}

// ExtensionSiblings lists the sibling fields of the extension properties by
// the name of their index field.
func ExtensionSiblings() map[string]mapping.Siblings {
	return extensions.Load().siblings
}

// ExtensionDocument is the extensions object of an index document, nil
// without properties. An empty list has no field.
func ExtensionDocument(properties map[string]schemaextensions.Value) map[string]any {
	e := extensions.Load()
	doc := map[string]any{}
	for key, value := range properties {
		id, name, _ := strings.Cut(key, ".")
		property, err := e.schema.Property(id, name)
		if err != nil || property.Check(value) != nil {
			continue
		}
		indexed, ok := extensionIndexValue(value)
		if !ok {
			continue
		}
		object, _ := doc[id].(map[string]any)
		if object == nil {
			object = map[string]any{}
			doc[id] = object
		}
		object[name] = indexed
	}
	if len(doc) == 0 {
		return nil
	}
	mapping.AddSiblings(doc, e.typ, e.overrides)
	return doc
}

func extensionIndexValue(v schemaextensions.Value) (any, bool) {
	if v.IsList {
		if len(v.List) == 0 {
			return nil, false
		}
		items := make([]any, 0, len(v.List))
		for _, item := range v.List {
			indexed, ok := extensionIndexValue(item)
			if !ok {
				return nil, false
			}
			items = append(items, indexed)
		}
		return items, true
	}
	switch v.Kind {
	case schemaextensions.String:
		return v.Text, true
	case schemaextensions.Number:
		n, err := v.Number.Float64()
		return n, err == nil
	case schemaextensions.Boolean:
		return v.Bool, true
	case schemaextensions.DateTime:
		return v.Time.UTC().Format(time.RFC3339Nano), true
	case schemaextensions.Geo:
		position := map[string]any{"latitude": v.Lat, "longitude": v.Lon}
		if v.Alt != nil {
			position["altitude"] = *v.Alt
		}
		return position, true
	}
	return nil, false
}

// ExtensionsFromDocument reads the extension properties back from the
// extensions object of an index document, by "<id>.<property>". The
// definitions decide what a value is: the index answers a list of one value
// like the value itself.
func ExtensionsFromDocument(doc map[string]any) map[string]schemaextensions.Value {
	e := extensions.Load()
	var out map[string]schemaextensions.Value
	for _, d := range e.schema.Definitions() {
		object, _ := doc[d.ID].(map[string]any)
		for _, p := range d.Properties {
			raw, ok := object[p.Name]
			if !ok || raw == nil {
				continue
			}
			value, err := extensionValue(p, raw)
			if err != nil || p.Check(value) != nil {
				continue
			}
			if out == nil {
				out = map[string]schemaextensions.Value{}
			}
			out[d.ID+"."+p.Name] = value
		}
	}
	return out
}

func extensionValue(p schemaextensions.Property, raw any) (schemaextensions.Value, error) {
	if !p.IsList() {
		return extensionScalar(p.Kind(), raw)
	}
	items, isList := raw.([]any)
	if !isList {
		items = []any{raw}
	}
	list := schemaextensions.Value{Kind: p.Kind(), IsList: true, List: make([]schemaextensions.Value, 0, len(items))}
	for _, item := range items {
		value, err := extensionScalar(p.Kind(), item)
		if err != nil {
			return schemaextensions.Value{}, err
		}
		list.List = append(list.List, value)
	}
	return list, nil
}

func extensionScalar(kind schemaextensions.Kind, raw any) (schemaextensions.Value, error) {
	switch v := raw.(type) {
	case string:
		switch kind {
		case schemaextensions.String:
			return schemaextensions.Value{Kind: schemaextensions.String, Text: v}, nil
		case schemaextensions.DateTime:
			return schemaextensions.ParseDateTime(v)
		}
	case float64:
		if kind == schemaextensions.Number {
			return schemaextensions.ParseNumber(strconv.FormatFloat(v, 'f', -1, 64))
		}
	case bool:
		if kind == schemaextensions.Boolean {
			return schemaextensions.Value{Kind: schemaextensions.Boolean, Bool: v}, nil
		}
	case map[string]any:
		lat, hasLat := v["latitude"].(float64)
		lon, hasLon := v["longitude"].(float64)
		if kind == schemaextensions.Geo && hasLat && hasLon {
			var altitude *float64
			if alt, ok := v["altitude"].(float64); ok {
				altitude = &alt
			}
			return schemaextensions.NewGeo(lat, lon, altitude)
		}
	}
	return schemaextensions.Value{}, fmt.Errorf("%w: %v", schemaextensions.ErrValue, raw)
}

// ExtensionsFromSource reads the extension properties from the JSON of an
// index document.
func ExtensionsFromSource(source []byte) map[string]schemaextensions.Value {
	var doc struct {
		Extensions map[string]any `json:"Extensions"`
	}
	if err := json.Unmarshal(source, &doc); err != nil {
		return nil
	}
	return ExtensionsFromDocument(doc.Extensions)
}

// StoredExtensions is what a search hit carries: "<id>.<property>" to the
// value the way the storage holds it.
func StoredExtensions(properties map[string]schemaextensions.Value) map[string]string {
	if len(properties) == 0 {
		return nil
	}
	out := make(map[string]string, len(properties))
	for key, value := range properties {
		if stored, err := schemaextensions.Encode(value); err == nil {
			out[key] = stored
		}
	}
	return out
}

// extensionProperty finds the property a sort or query name points to.
func extensionProperty(name string) (key string, p schemaextensions.Property, ok bool) {
	e := extensions.Load()
	field, found := e.keys[strings.ToLower(name)]
	if !found {
		return "", schemaextensions.Property{}, false
	}
	key = strings.TrimPrefix(field, ExtensionsField+".")
	id, property, _ := strings.Cut(key, ".")
	p, err := e.schema.Property(id, property)
	return key, p, err == nil
}
