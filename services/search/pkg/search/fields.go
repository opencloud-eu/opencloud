package search

import (
	"reflect"
	"strings"
	"sync"

	"github.com/opencloud-eu/opencloud/services/search/pkg/mapping"
)

var fieldTypes = sync.OnceValue(func() map[string]string {
	return mapping.FieldTypes(reflect.TypeFor[Resource](), Resource{}.SearchFieldOverrides())
})

// FieldType returns the mapping type of an index field (one of the
// mapping.Type* constants), empty for a field the index does not know.
func FieldType(field string) string {
	if t, ok := fieldTypes()[field]; ok {
		return t
	}
	return extensionFieldType(field)
}

// AggregatableFieldType is FieldType for the fields a client may name, empty
// for the internal ones.
func AggregatableFieldType(field string) string {
	if resourceFieldOverrides()[field].Internal {
		return ""
	}
	return FieldType(field)
}

// FieldIsGeopoint reports whether a field is indexed as a geopoint, so a geo
// predicate can target its geopoint sibling.
func FieldIsGeopoint(field string) bool {
	return FieldType(field) == mapping.TypeGeopoint
}

// aliases are KQL spellings the derived index can't produce (fields are plural).
var aliases = map[string]string{
	"tag":      "Tags",
	"favorite": "Favorites",
	"driveid":  "RootID",
	// a search over the values of all extension properties
	"extensions": ExtensionValuesField,
}

// fieldIndex maps a lowercased KQL key to its canonical field name ("" is the
// bare-search default).
var fieldIndex = sync.OnceValue(func() map[string]string {
	idx := mapping.FieldNameIndex(reflect.TypeFor[Resource](), Resource{}.SearchFieldOverrides())
	for k, v := range aliases {
		idx[k] = v
	}
	idx[""] = idx["name"]
	return idx
})

// ResolveField maps a KQL key to its canonical field name; unknown keys pass through.
func ResolveField(name string) string {
	if v, ok := fieldIndex()[strings.ToLower(name)]; ok {
		return v
	}
	// the prefix is ours and matches in any case, the extension name and the
	// property behind it have no canonical form and stay as written
	const prefix = "extensions."
	if len(name) > len(prefix) && strings.EqualFold(name[:len(prefix)], prefix) {
		return ExtensionsField + "." + name[len(prefix):]
	}
	return name
}
