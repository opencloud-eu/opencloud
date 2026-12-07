package middleware

import (
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
)

var repeatedSlashes = regexp.MustCompile(`/{2,}`)

// RejectNonCanonicalPath collapses repeated slashes in client paths and
// rejects paths with dot segments, before redirects, routing and
// authentication. Routing and authentication both match the path as is, so
// they agree on how to handle the request. Escaped separators are not touched:
// a dot segment that only appears after decoding them, e.g. "var%2F..%2Fetc",
// is part of a single path segment and forwarded unchanged. Authentication
// rejects such paths on the routes it lets through without a user, because
// backends that clean the decoded path would route them elsewhere.
func RejectNonCanonicalPath(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p := r.URL.EscapedPath(); strings.Contains(p, "//") {
			p = repeatedSlashes.ReplaceAllString(p, "/")
			// EscapedPath guarantees valid escapes; collapsing literal
			// slashes does not change any escape sequence.
			r.URL.Path, _ = url.PathUnescape(p)
			r.URL.RawPath = p
			r.RequestURI = r.URL.RequestURI()
		}
		if r.URL.Path == "" || hasDotSegment(r.URL.EscapedPath()) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isCanonicalPath reports whether p is non-empty and contains no repeated
// slashes or dot segments. A trailing slash is allowed.
func isCanonicalPath(p string) bool {
	clean := path.Clean(p)
	if strings.HasSuffix(p, "/") && clean != "/" {
		clean += "/"
	}
	return p != "" && p == clean
}

// hasDotSegment reports whether a segment of the escaped path p is a "." or
// ".." segment, literal or escaped ("%2e%2e").
func hasDotSegment(p string) bool {
	for seg := range strings.SplitSeq(p, "/") {
		decoded, err := url.PathUnescape(seg)
		if err != nil || decoded == "." || decoded == ".." {
			return true
		}
	}
	return false
}
