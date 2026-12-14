package content

import (
	"slices"
	"strings"
	"time"

	"github.com/bbalet/stopwords"
	libregraph "github.com/opencloud-eu/libre-graph-api-go"
	"github.com/opencloud-eu/reva/v3/pkg/openextensions"
)

func init() {
	stopwords.OverwriteWordSegmenter(`[^ ]+`)
}

// Document wraps all resource meta fields,
// it is used as a content extraction result.
type Document struct {
	Title     string     `json:"Title"`
	Name      string     `json:"Name"`
	Content   string     `json:"Content"`
	Size      uint64     `json:"Size"`
	Mtime     *time.Time `json:"Mtime,omitempty"`
	MimeType  string     `json:"MimeType"`
	Tags      []string   `json:"Tags"`
	Favorites []string   `json:"Favorites"`
	// Extensions holds the open extension properties by "<extensionName>.<property>".
	// The engines index them themselves, they are no part of the mapping.
	Extensions map[string]Extension `json:"-"`
	// ExtensionValues are the strings of the extension properties that are
	// marked as searchable, see SetExtensions
	ExtensionValues []string                   `json:"ExtensionValues"`
	Audio           *libregraph.Audio          `json:"audio,omitempty"`
	Image           *libregraph.Image          `json:"image,omitempty"`
	Location        *libregraph.GeoCoordinates `json:"location,omitempty"`
	Photo           *libregraph.Photo          `json:"photo,omitempty"`
	Video           *libregraph.Video          `json:"video,omitempty"`
	MotionPhoto     *libregraph.MotionPhoto    `json:"motionPhoto,omitempty"`
	LivePhoto       *libregraph.LivePhoto      `json:"livePhoto,omitempty"`
}

// GeoPoint is the position an extension property holds, the way both engines
// take a geopoint.
type GeoPoint struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

// Extension is one open extension property the way the storage holds it.
type Extension struct {
	// Value is a string, float64, bool, time.Time or GeoPoint, or a slice of
	// one of the first four
	Value any
	// Searchable puts a string, or the strings of a list, among the
	// ExtensionValues, where a search that names no property finds them. Other
	// types take no part in it.
	Searchable bool
	// Stored is the value the way the storage holds it, with its type in
	// front. The index keeps it next to the typed fields and answers it back.
	Stored string
}

// ExtensionOf reads a stored value, ok is false for one without a known type.
func ExtensionOf(stored string) (Extension, bool) {
	v, err := openextensions.Decode(stored)
	if err != nil {
		return Extension{}, false
	}
	value, ok := indexValueOf(v)
	if !ok {
		return Extension{}, false
	}
	return Extension{Value: value, Searchable: v.Searchable, Stored: stored}, true
}

// SetExtensions writes the extension properties to the document and derives
// the searchable values from them.
func (d *Document) SetExtensions(properties map[string]Extension) {
	d.Extensions = nil
	d.ExtensionValues = nil
	for key, property := range properties {
		at := strings.LastIndex(key, ".")
		if at < 0 || !openextensions.ValidExtensionName(key[:at]) || !openextensions.ValidPropertyName(key[at+1:]) {
			continue
		}
		if d.Extensions == nil {
			d.Extensions = map[string]Extension{}
		}
		d.Extensions[key] = property
		if !property.Searchable {
			continue
		}
		switch v := property.Value.(type) {
		case string:
			d.ExtensionValues = append(d.ExtensionValues, v)
		case []string:
			d.ExtensionValues = append(d.ExtensionValues, v...)
		}
	}
	slices.Sort(d.ExtensionValues)
	d.ExtensionValues = slices.Compact(d.ExtensionValues)
}

// extensionsOf reads the extension properties from the arbitrary metadata of a
// resource. A value without a known type is skipped.
func extensionsOf(metadata map[string]string) map[string]Extension {
	properties := map[string]Extension{}
	for key, stored := range metadata {
		extension, property, ok := openextensions.ParseKey(key)
		if !ok {
			continue
		}
		if e, ok := ExtensionOf(stored); ok {
			properties[extension+"."+property] = e
		}
	}
	return properties
}

// indexValueOf turns a stored value into what the index takes: a number as a
// float64, a list as a slice of its kind.
func indexValueOf(v openextensions.Value) (any, bool) {
	if !v.IsList {
		switch v.Kind {
		case openextensions.String:
			return v.Text, true
		case openextensions.Number:
			n, err := v.Number.Float64()
			return n, err == nil
		case openextensions.Boolean:
			return v.Bool, true
		case openextensions.DateTime:
			return v.Time, true
		case openextensions.Geo:
			return GeoPoint{Lat: v.Lat, Lon: v.Lon}, true
		}
		return nil, false
	}

	switch v.Kind {
	case openextensions.String:
		out := make([]string, 0, len(v.List))
		for _, item := range v.List {
			out = append(out, item.Text)
		}
		return out, true
	case openextensions.Number:
		out := make([]float64, 0, len(v.List))
		for _, item := range v.List {
			n, err := item.Number.Float64()
			if err != nil {
				return nil, false
			}
			out = append(out, n)
		}
		return out, true
	case openextensions.Boolean:
		out := make([]bool, 0, len(v.List))
		for _, item := range v.List {
			out = append(out, item.Bool)
		}
		return out, true
	case openextensions.DateTime:
		out := make([]time.Time, 0, len(v.List))
		for _, item := range v.List {
			out = append(out, item.Time)
		}
		return out, true
	}
	return nil, false
}

func CleanString(content, langCode string) string {
	return strings.TrimSpace(stopwords.CleanString(content, langCode, false))
}
