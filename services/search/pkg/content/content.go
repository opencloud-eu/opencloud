package content

import (
	"strconv"
	"strings"
	"time"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"

	"github.com/bbalet/stopwords"
	libregraph "github.com/opencloud-eu/libre-graph-api-go"

	"github.com/opencloud-eu/opencloud/pkg/conversions"
)

func init() {
	stopwords.OverwriteWordSegmenter(`[^ ]+`)
}

// Document wraps all resource meta fields,
// it is used as a content extraction result.
type Document struct {
	Title       string                     `json:"Title"`
	Name        string                     `json:"Name"`
	Content     string                     `json:"Content"`
	Size        uint64                     `json:"Size"`
	Mtime       *time.Time                 `json:"Mtime,omitempty"`
	MimeType    string                     `json:"MimeType"`
	Tags        []string                   `json:"Tags"`
	Favorites   []string                   `json:"Favorites"`
	Audio       *libregraph.Audio          `json:"audio,omitempty"`
	Image       *libregraph.Image          `json:"image,omitempty"`
	Location    *libregraph.GeoCoordinates `json:"location,omitempty"`
	Photo       *libregraph.Photo          `json:"photo,omitempty"`
	Video       *libregraph.Video          `json:"video,omitempty"`
	MotionPhoto *libregraph.MotionPhoto    `json:"motionPhoto,omitempty"`
	LivePhoto   *libregraph.LivePhoto      `json:"livePhoto,omitempty"`
	Bundle      *Bundle                    `json:"bundle,omitempty"`
}

// Bundle is the bundle facet of a document. Bundles are driveItems that reference other driveItems.
type Bundle struct {
	Type       string `json:"type"`
	ChildCount *int32 `json:"childCount,omitempty"`
}

// Metadata keys a bundle carries its name, type and child count in.
const (
	BundleNameKey       = "oc.bundle.name"
	BundleTypeKey       = "oc.bundle.type"
	BundleChildCountKey = "oc.bundle.childCount"
)

// IsBundle tells whether ri is a bundle.
func IsBundle(ri *provider.ResourceInfo) bool {
	_, ok := ri.GetArbitraryMetadata().GetMetadata()[BundleNameKey]
	return ok
}

func CleanString(content, langCode string) string {
	return strings.TrimSpace(stopwords.CleanString(content, langCode, false))
}

// AddBundle sets the name and the bundle facet of a bundle from its metadata.
func AddBundle(doc *Document, ri *provider.ResourceInfo) {
	m := ri.GetArbitraryMetadata().GetMetadata()
	name, ok := m[BundleNameKey]
	if !ok {
		return
	}
	doc.Name = name
	doc.Bundle = &Bundle{Type: m[BundleTypeKey]}
	if n, err := strconv.ParseInt(m[BundleChildCountKey], 10, 32); err == nil {
		doc.Bundle.ChildCount = conversions.ToPointer(int32(n))
	}
}
