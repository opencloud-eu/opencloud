package search

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"

	searchsvc "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/services/search/v0"
	"github.com/opencloud-eu/opencloud/services/search/pkg/aggregation"
	"github.com/opencloud-eu/opencloud/services/search/pkg/content"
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
	extensionGeo    = "_g"

	// extensionStored names the field that keeps the properties the way the
	// storage holds them. It is not searched: the typed fields answer a query,
	// this one what a property is.
	extensionStored = "stored_json"
)

// ExtensionStoredField is the index field that keeps the stored values.
func ExtensionStoredField() string { return ExtensionsField + "." + extensionStored }

// ExtensionsStored renders the properties for that field: a JSON object from
// "<extensionName>.<property>" to the stored value, empty without properties.
func ExtensionsStored(properties map[string]Extension) string {
	stored := make(map[string]string, len(properties))
	for key, property := range properties {
		if extensionKey.MatchString(key) && property.Stored != "" {
			stored[key] = property.Stored
		}
	}
	if len(stored) == 0 {
		return ""
	}
	out, err := json.Marshal(stored)
	if err != nil {
		return ""
	}
	return string(out)
}

// ExtensionsFromStored reads the properties back from that field.
func ExtensionsFromStored(field any) map[string]Extension {
	raw, ok := field.(string)
	if !ok || raw == "" {
		return nil
	}
	var stored map[string]string
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return nil
	}
	out := make(map[string]Extension, len(stored))
	for key, value := range stored {
		if e, ok := content.ExtensionOf(value); ok && extensionKey.MatchString(key) {
			out[key] = e
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// StoredExtensions is what a search hit carries: "<extensionName>.<property>"
// to the stored value.
func StoredExtensions(field any) map[string]string {
	properties := ExtensionsFromStored(field)
	if len(properties) == 0 {
		return nil
	}
	out := make(map[string]string, len(properties))
	for key, property := range properties {
		out[key] = property.Stored
	}
	return out
}

// StoredOnly keeps of an extensions object only the stored values, for an
// index that takes no further field.
func StoredOnly(extensions map[string]any) map[string]any {
	stored, ok := extensions[extensionStored]
	if !ok {
		return map[string]any{}
	}
	return map[string]any{extensionStored: stored}
}

// ExtensionDocument is the extensions object of an index document: the typed
// fields and the stored values, nil without properties.
func ExtensionDocument(properties map[string]Extension) map[string]any {
	fields := ExtensionIndexFields(properties)
	if stored := ExtensionsStored(properties); stored != "" {
		fields[extensionStored] = stored
	}
	if len(fields) == 0 {
		return nil
	}
	return fields
}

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
func ExtensionGeoField(stem string) string    { return stem + extensionGeo }

// ExtensionLowercaseField is the lowercased sibling of the string field, values
// match without regard to case like every other keyword.
func ExtensionLowercaseField(stem string) string {
	return stem + extensionString + mapping.LowercaseSuffix
}

// ExtensionIndexFields turns the extension properties into their typed index
// fields, named relative to ExtensionsField. A value of another type than
// string, float64, bool or time.Time, or under a name that is no extension key,
// is left out.
func ExtensionIndexFields(properties map[string]Extension) map[string]any {
	out := make(map[string]any, len(properties))
	for key, property := range properties {
		if !extensionKey.MatchString(key) {
			continue
		}
		switch v := property.Value.(type) {
		case string:
			out[key+extensionString] = v
			out[key+extensionString+mapping.LowercaseSuffix] = strings.ToLower(v)
		case float64:
			out[key+extensionNumber] = v
		case bool:
			out[key+extensionBool] = v
		case time.Time:
			out[key+extensionDate] = v.UTC()
		case content.GeoPoint:
			out[key+extensionGeo] = v
		// a list is the same field with several values, an empty one has no field
		case []string:
			if len(v) == 0 {
				continue
			}
			lower := make([]string, len(v))
			for i := range v {
				lower[i] = strings.ToLower(v[i])
			}
			out[key+extensionString] = v
			out[key+extensionString+mapping.LowercaseSuffix] = lower
		case []float64:
			if len(v) > 0 {
				out[key+extensionNumber] = v
			}
		case []bool:
			if len(v) > 0 {
				out[key+extensionBool] = v
			}
		case []time.Time:
			if len(v) == 0 {
				continue
			}
			utc := make([]time.Time, len(v))
			for i := range v {
				utc[i] = v[i].UTC()
			}
			out[key+extensionDate] = utc
		}
	}
	return out
}

// Extension is one open extension property, see content.Extension.
type Extension = content.Extension

// extensionFieldType answers the mapping type of a typed extension field by
// its suffix, empty for any other field.
func extensionFieldType(field string) string {
	rest, ok := strings.CutPrefix(field, ExtensionsField+".")
	if !ok {
		return ""
	}
	for suffix, fieldType := range map[string]string{
		extensionString: mapping.TypeKeyword,
		extensionNumber: mapping.TypeNumeric,
		extensionDate:   mapping.TypeDatetime,
		extensionBool:   mapping.TypeBool,
		extensionGeo:    mapping.TypeGeopoint,
	} {
		if stem, typed := strings.CutSuffix(rest, suffix); typed && extensionKey.MatchString(stem) {
			return fieldType
		}
	}
	return ""
}

// ResolveExtensionAggregations points every aggregation on an extension
// property to the typed field its kind runs on, sub-aggregations included: a
// metric and numeric ranges to the numbers, date ranges to the dates, terms to
// the strings. The index does not know which type a property has, the
// aggregation says which one it means. Any other aggregation stays as it is.
func ResolveExtensionAggregations(opts []*searchsvc.AggregationOption) {
	for _, opt := range opts {
		ResolveExtensionAggregations(opt.GetSubAggregations())

		stem, ok := ExtensionProperty(ResolveField(opt.GetField()))
		if !ok {
			continue
		}
		switch aggregation.KindOf(opt) {
		case aggregation.KindMetric:
			opt.Field = ExtensionNumberField(stem)
		case aggregation.KindRange:
			ranges, err := aggregation.ParseRanges(opt.GetField(), opt.GetBucketDefinition().GetRanges())
			switch {
			case err != nil:
				// the validation names the range that is wrong
			case len(ranges.Dates) > 0:
				opt.Field = ExtensionDateField(stem)
			default:
				opt.Field = ExtensionNumberField(stem)
			}
		case aggregation.KindTerms:
			opt.Field = ExtensionStringField(stem)
		}
	}
}
