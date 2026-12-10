package content

import (
	"strings"
	"time"

	"github.com/bbalet/stopwords"
	libregraph "github.com/opencloud-eu/libre-graph-api-go"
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
	// Extensions holds the open extension properties, "<extensionName>.<property>"
	// to a string, float64, bool or time.Time. The engines index it themselves,
	// it is no part of the mapping.
	Extensions map[string]any `json:"-"`
	// ExtensionValues are the string values of the extension properties that
	// are marked as searchable
	ExtensionValues []string                   `json:"ExtensionValues"`
	Audio           *libregraph.Audio          `json:"audio,omitempty"`
	Image           *libregraph.Image          `json:"image,omitempty"`
	Location        *libregraph.GeoCoordinates `json:"location,omitempty"`
	Photo           *libregraph.Photo          `json:"photo,omitempty"`
	Video           *libregraph.Video          `json:"video,omitempty"`
	MotionPhoto     *libregraph.MotionPhoto    `json:"motionPhoto,omitempty"`
	LivePhoto       *libregraph.LivePhoto      `json:"livePhoto,omitempty"`
}

func CleanString(content, langCode string) string {
	return strings.TrimSpace(stopwords.CleanString(content, langCode, false))
}
