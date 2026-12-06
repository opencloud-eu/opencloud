package generator

import (
	"fmt"
	"mime"
	"strings"
)

// Operations are the imagor resize/crop operations the generator understands.
const (
	// OpFill center-crops to fill the box exactly (imagor default resize).
	OpFill = "fill"
	// OpFitIn fits within the box without cropping and never upscales (imagor
	// fit-in), preserving the source aspect ratio.
	OpFitIn = "fit-in"
	// OpStretch resizes to the exact box without preserving aspect ratio.
	OpStretch = "stretch"
)

// operationSegment maps an operation to its imagor URL path segment. The fill
// operation is the bare WxH resize (imagor's default), so it contributes no
// leading segment; stretch and fit-in use their imagor names. Note that real
// imagor has no /fill/ route, "fill" is only our internal name for the default
// center-crop resize.
func operationSegment(op string) string {
	switch op {
	case OpFitIn:
		return "fit-in"
	case OpStretch:
		return "stretch"
	default: // OpFill and anything unrecognized fall back to the default resize
		return ""
	}
}

// BuildURL constructs the thumbnail generator processing URL for a matched box
// and operation. The operation segment selects the resize/crop mode (which also
// governs upscaling); the image is re-encoded to the requested output format via
// an imagor filters segment. Like real imagor, the default (fill) resize upscales
// small sources to fill the box exactly; pass noUpscale=true to emit the
// no_upscale() filter so the generator caps the result at the source size.
//
// A cropping resize also asks for the smart crop, so the generator keeps the
// region that carries the image instead of whatever sits in the middle. What a
// generator makes of it is its own: real imagor crops on attention, the
// built-in thumbnails service has no such thing and crops the centre.
func BuildURL(baseURL string, width, height int32, operation, format string, noUpscale bool) string {
	base := strings.TrimRight(baseURL, "/")

	box := fmt.Sprintf("%dx%d", width, height)

	filters := "format(" + format + ")"
	if noUpscale {
		filters = "no_upscale():" + filters
	}
	filterSegment := "filters:" + filters

	// a cropping resize keeps the region that carries the image, which imagor
	// reads as a path segment rather than a filter
	if operation == OpFill {
		filterSegment = "smart/" + filterSegment
	}

	segment := operationSegment(operation)
	if segment == "" {
		return fmt.Sprintf("%s/unsafe/%s/%s/", base, box, filterSegment)
	}
	return fmt.Sprintf("%s/unsafe/%s/%s/%s/", base, segment, box, filterSegment)
}

// DefaultFormats are the types the built-in generator writes, by the name its
// format filter uses for them. A generator behind the URL that writes more than
// that is told so through the configuration.
var DefaultFormats = []string{
	"image/png:png",
	"image/gif:gif",
	"image/jpeg:jpg",
}

// Formats says which format the generator is asked for to get a given type.
type Formats struct {
	byType map[string]string
}

// NewFormats parses "mime:format" entries on top of DefaultFormats.
func NewFormats(entries []string) Formats {
	return Formats{byType: ParsePairs(DefaultFormats, entries)}
}

// For is the name the generator's format filter uses for a type, "" for a type
// it cannot write. It guards the configured type mapping: a target nobody can
// write leaves the caller with its default.
func (f Formats) For(contentType string) string {
	m, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return ""
	}

	return f.byType[m]
}

// ParsePairs reads "key:value" configuration entries on top of the defaults,
// lowercased and trimmed, so one configured entry does not take the answer away
// from all the others.
func ParsePairs(defaults, entries []string) map[string]string {
	out := map[string]string{}
	for _, entry := range append(append([]string{}, defaults...), entries...) {
		key, value, _ := strings.Cut(strings.ToLower(strings.TrimSpace(entry)), ":")
		if key = strings.TrimSpace(key); key != "" {
			out[key] = strings.TrimSpace(value)
		}
	}

	return out
}

// BuildExtractURL constructs the URL a video is posted to for the image a
// thumbnail is made of: one frame, or an animation when the filters ask for
// one. The frame is fitted into a square box of the given edge without being
// enlarged, so the aspect ratio of the video survives and the crop is left to
// the resize of each requested size. The filters are handed on as they were
// configured, they are the generator's own.
func BuildExtractURL(baseURL string, edge int, filters string) string {
	base := strings.TrimRight(baseURL, "/")

	chain := "no_upscale()"
	if filters != "" {
		chain += ":" + filters
	}

	return fmt.Sprintf("%s/unsafe/%s/%dx%d/filters:%s/", base, operationSegment(OpFitIn), edge, edge, chain)
}

// LookupType finds the entry for a type in a mapping that may name a whole
// family with a wildcard, like "video/*". The exact type wins over its family.
func LookupType[V any](byType map[string]V, mimeType string) (V, bool) {
	if value, ok := byType[mimeType]; ok {
		return value, true
	}

	if family, _, ok := strings.Cut(mimeType, "/"); ok {
		if value, ok := byType[family+"/*"]; ok {
			return value, true
		}
	}

	var none V

	return none, false
}

// JoinCalls puts entries back together that a comma-separated list tore apart
// inside a pair of parentheses. A filter call like gif(12,4) carries a comma of
// its own, and the environment variable it is configured in is split at every
// comma before anything here sees it.
func JoinCalls(entries []string) []string {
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
