package content

import (
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/bbalet/stopwords"
	libregraph "github.com/opencloud-eu/libre-graph-api-go"
	"github.com/opencloud-eu/reva/v3/pkg/schemaextensions"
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
	// Extensions holds the schema extension properties by "<id>.<property>".
	// They are indexed below their own object, see search.ExtensionDocument.
	Extensions map[string]schemaextensions.Value `json:"-"`
	// ExtensionValues are the strings of the extension properties that take
	// part in the full text search, see SetExtensions
	ExtensionValues []string                   `json:"ExtensionValues"`
	Audio           *libregraph.Audio          `json:"audio,omitempty"`
	Image           *libregraph.Image          `json:"image,omitempty"`
	Location        *libregraph.GeoCoordinates `json:"location,omitempty"`
	Photo           *libregraph.Photo          `json:"photo,omitempty"`
	Video           *libregraph.Video          `json:"video,omitempty"`
	MotionPhoto     *libregraph.MotionPhoto    `json:"motionPhoto,omitempty"`
	LivePhoto       *libregraph.LivePhoto      `json:"livePhoto,omitempty"`
}

var schemaExtensions atomic.Pointer[schemaextensions.Schema]

// SetSchemaExtensions gives the extractors the schema extension definitions.
// Without them a resource has no extension properties.
func SetSchemaExtensions(schema *schemaextensions.Schema) {
	schemaExtensions.Store(schema)
}

// SetExtensions writes the extension properties to the document and collects
// the strings of those the definition puts into the full text search.
func (d *Document) SetExtensions(properties map[string]schemaextensions.Value) {
	schema := schemaExtensions.Load()
	d.Extensions = nil
	d.ExtensionValues = nil
	for key, value := range properties {
		id, name, _ := strings.Cut(key, ".")
		property, err := schema.Property(id, name)
		if err != nil || property.Check(value) != nil {
			continue
		}
		if d.Extensions == nil {
			d.Extensions = map[string]schemaextensions.Value{}
		}
		d.Extensions[key] = value
		if !property.FullText {
			continue
		}
		if !value.IsList {
			d.ExtensionValues = append(d.ExtensionValues, value.Text)
		}
		for _, item := range value.List {
			d.ExtensionValues = append(d.ExtensionValues, item.Text)
		}
	}
	slices.Sort(d.ExtensionValues)
	d.ExtensionValues = slices.Compact(d.ExtensionValues)
}

// extensionsOf reads the extension properties from the arbitrary metadata of a
// resource. A value no definition covers is skipped.
func extensionsOf(metadata map[string]string) map[string]schemaextensions.Value {
	schema := schemaExtensions.Load()
	properties := map[string]schemaextensions.Value{}
	for key, stored := range metadata {
		id, name, ok := schemaextensions.ParseKey(key)
		if !ok {
			continue
		}
		if value, ok := schema.Read(id, name, stored); ok {
			properties[id+"."+name] = value
		}
	}
	return properties
}

func CleanString(content, langCode string) string {
	return strings.TrimSpace(stopwords.CleanString(content, langCode, false))
}
