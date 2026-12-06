package thumbnail

import (
	"mime"
	"strings"

	"github.com/opencloud-eu/opencloud/services/webdav/pkg/generator"
)

// DefaultVideoFilters is what a video generator is asked for without further
// configuration: every video, with no filter of its own, which leaves the
// choice of the frame to the generator.
var DefaultVideoFilters = []string{"video/*"}

// Video is the configured video generator, an imagorvideo or anything that
// answers the same URLs: where it is, which types go there, and what it is
// asked to make of each. It only decides which file goes there, the call lives
// in the workflow.
type Video struct {
	URL string
	// Edge is the edge length of the box the image is extracted in.
	Edge int
	// our mime type, or a family like video/*, -> the filters it is extracted with
	filters map[string]string
}

// NewVideo parses "mime[:filters]" entries. The filters are a chain of calls in
// the generator's own syntax, like seek(0.1) or seek(1m):gif(2s,10), and reach
// it unchanged. A type can be a family, video/*, which the exact type wins
// over. An empty list sends nothing.
func NewVideo(url string, edge int, entries []string) Video {
	v := Video{URL: strings.TrimSpace(url), Edge: edge, filters: map[string]string{}}
	for _, entry := range entries {
		// only the type is lowercased, the filters belong to the generator
		mimeType, filters, _ := strings.Cut(strings.TrimSpace(entry), ":")
		if mimeType = strings.ToLower(strings.TrimSpace(mimeType)); mimeType != "" {
			v.filters[mimeType] = strings.TrimSpace(filters)
		}
	}

	return v
}

// Supports reports whether the type is sent to the video generator.
func (v Video) Supports(mimeType string) bool {
	_, ok := v.lookup(mimeType)

	return ok
}

// Filters is the chain a file of this type is extracted with, "" for a type
// that is sent without one and for a type that is not sent at all.
func (v Video) Filters(mimeType string) string {
	filters, _ := v.lookup(mimeType)

	return filters
}

func (v Video) lookup(mimeType string) (string, bool) {
	if v.URL == "" {
		return "", false
	}
	m, _, err := mime.ParseMediaType(mimeType)
	if err != nil {
		return "", false
	}

	return generator.LookupType(v.filters, m)
}

// JoinFilterCalls puts entries back together that a comma-separated list tore apart
// inside a pair of parentheses. A filter call like gif(12,4) carries a comma of
// its own, and the environment variable it is configured in is split at every
// comma before anything here sees it.
func JoinFilterCalls(entries []string) []string {
	out := make([]string, 0, len(entries))
	open := 0
	for _, entry := range entries {
		if open > 0 {
			out[len(out)-1] += "," + entry
		} else {
			out = append(out, entry)
		}
		open = max(open+strings.Count(entry, "(")-strings.Count(entry, ")"), 0)
	}

	return out
}
