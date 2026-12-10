package search

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/opencloud-eu/opencloud/services/search/pkg/mapping"
)

// ExtensionsField is the index object that holds the open extension properties
// of a resource. Its fields are not part of the code mapping: a property gets
// one field per value type, "<extensionName>.<property><suffix>", so a number
// and a string of the same property never share a field.
const ExtensionsField = "Extensions"

// ExtensionValuesField collects the string values of all extension properties
// of a resource, for a search that names no property.
const ExtensionValuesField = "ExtensionValues"

const (
	extensionString = "_s"
	extensionNumber = "_n"
	extensionDate   = "_d"
	extensionBool   = "_b"
)

// extensionKey is "<extensionName>.<property>": at least two name segments, the
// last segment is the property and takes no hyphen.
var extensionKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*(\.[A-Za-z][A-Za-z0-9-]*)+\.[A-Za-z][A-Za-z0-9]*$`)

// ExtensionProperty is the index field stem of the extension property a
// resolved KQL key names, ok is false for any other key.
func ExtensionProperty(key string) (stem string, ok bool) {
	rest, found := strings.CutPrefix(key, ExtensionsField+".")
	if !found || !extensionKey.MatchString(rest) {
		return "", false
	}
	return key, true
}

// IsExtensionKey reports whether a resolved KQL key points into the extensions,
// valid property or not.
func IsExtensionKey(key string) bool {
	return strings.HasPrefix(key, ExtensionsField+".")
}

func ExtensionStringField(stem string) string { return stem + extensionString }
func ExtensionNumberField(stem string) string { return stem + extensionNumber }
func ExtensionDateField(stem string) string   { return stem + extensionDate }
func ExtensionBoolField(stem string) string   { return stem + extensionBool }

// ExtensionLowercaseField is the lowercased sibling of the string field, values
// match without regard to case like every other keyword.
func ExtensionLowercaseField(stem string) string {
	return stem + extensionString + mapping.LowercaseSuffix
}

// ExtensionIndexFields turns extension values ("<extensionName>.<property>" to
// a string, float64, bool or time.Time) into their typed index fields, named
// relative to ExtensionsField. A value of another type or under a name that is
// no extension key is left out.
func ExtensionIndexFields(values map[string]any) map[string]any {
	out := make(map[string]any, len(values))
	for key, value := range values {
		if !extensionKey.MatchString(key) {
			continue
		}
		switch v := value.(type) {
		case string:
			out[key+extensionString] = v
			out[key+extensionString+mapping.LowercaseSuffix] = strings.ToLower(v)
		case float64:
			out[key+extensionNumber] = v
		case bool:
			out[key+extensionBool] = v
		case time.Time:
			out[key+extensionDate] = v.UTC()
		}
	}
	return out
}

// ExtensionValuesOf reads extension values back from typed index fields named
// relative to ExtensionsField, the inverse of ExtensionIndexFields. A date
// comes back from both engines as an RFC 3339 string.
func ExtensionValuesOf(fields map[string]any) map[string]any {
	out := map[string]any{}
	for name, value := range fields {
		switch {
		case strings.HasSuffix(name, extensionString):
			if v, ok := value.(string); ok {
				out[strings.TrimSuffix(name, extensionString)] = v
			}
		case strings.HasSuffix(name, extensionNumber):
			if v, ok := value.(float64); ok {
				out[strings.TrimSuffix(name, extensionNumber)] = v
			}
		case strings.HasSuffix(name, extensionBool):
			if v, ok := value.(bool); ok {
				out[strings.TrimSuffix(name, extensionBool)] = v
			}
		case strings.HasSuffix(name, extensionDate):
			switch v := value.(type) {
			case time.Time:
				out[strings.TrimSuffix(name, extensionDate)] = v.UTC()
			case string:
				if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
					out[strings.TrimSuffix(name, extensionDate)] = t.UTC()
				}
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Extension is one open extension property the way the storage holds it.
type Extension struct {
	// Value is a string, float64, bool or time.Time
	Value any
	// Searchable puts a string value among the ExtensionValues, where a search
	// that names no property finds it. Other types take no part in it.
	Searchable bool
}

// SetExtensions writes the extension properties to the resource: every one as
// a typed field, the searchable strings among the values as well. The index
// does not keep which property is searchable, so the values are never derived
// again from a resource that was read back from it.
func (r *Resource) SetExtensions(properties map[string]Extension) {
	r.Extensions = nil
	r.ExtensionValues = nil
	for key, property := range properties {
		if !extensionKey.MatchString(key) {
			continue
		}
		if r.Extensions == nil {
			r.Extensions = map[string]any{}
		}
		r.Extensions[key] = property.Value
		if v, ok := property.Value.(string); ok && property.Searchable {
			r.ExtensionValues = append(r.ExtensionValues, v)
		}
	}
	slices.Sort(r.ExtensionValues)
	r.ExtensionValues = slices.Compact(r.ExtensionValues)
}
