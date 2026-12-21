// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

// Package logsafe prepares values taken from requests for log entries,
// without the secrets they may contain.
//
// The token of a public link without a password, the signature of a signed
// URL or a WOPI access token are all it takes to access a resource, so they
// must never end up in the logs, just like passwords.
// See https://github.com/opencloud-eu/opencloud/issues/4277
package logsafe

import (
	"net/url"
	"path"
	"strings"
)

// Redacted replaces the secrets in the values returned by this package.
const Redacted = "***"

// tokenPathPrefixes are the paths that are followed by a public link token
// as their next path segment.
var tokenPathPrefixes = []string{
	// the namespace of public links in CS3 paths, e.g. in ocdav
	"/public/",
	"/s/",
	"/dav/public-files/",
	"/remote.php/dav/public-files/",
	"/ocs/v1.php/apps/files_sharing/api/v1/tokeninfo/protected/",
	"/ocs/v1.php/apps/files_sharing/api/v1/tokeninfo/unprotected/",
	"/ocs/v2.php/apps/files_sharing/api/v1/tokeninfo/protected/",
	"/ocs/v2.php/apps/files_sharing/api/v1/tokeninfo/unprotected/",
}

// secretQueryParameters are the query parameters that hold a secret, compared
// case-insensitively:
//   - signature: the signature of a public link URL
//   - OC-Signature: the signature of a signed URL
//   - access_token: the WOPI access token, and the bearer token when it is
//     sent in the query
//   - token: the app token of the auth-app service
//   - public-token: the token of a public link, e.g. on /archiver and
//     /app/open, where the path doesn't contain it
//   - oc-jwt-sig: the signature of a signed URL of a guest link
var secretQueryParameters = []string{
	"signature",
	"OC-Signature",
	"access_token",
	"token",
	"public-token",
	"oc-jwt-sig",
}

// URL returns s, a path, a request URI or a whole URL, with the secrets it
// may contain replaced by Redacted:
//   - the public link token in the path of public link requests
//   - any path segment that has the form of a JWT, such as the transfer token
//     of the data gateway
//   - the values of query parameters that hold a secret, such as signatures
//     and access tokens
//
// s must be escaped, as in a URL. If s can't be parsed, its query is left out.
// For a path that isn't escaped, such as url.URL.Path, use Path.
func URL(s string) string {
	u, err := parseURL(s)
	if err != nil {
		p, _, _ := strings.Cut(s, "?")
		return redactPath(p)
	}

	if escaped := u.EscapedPath(); escaped != "" {
		redacted := redactPath(escaped)
		unescaped, err := url.PathUnescape(redacted)
		if err != nil {
			// can't happen: redacting only replaces whole segments of
			// an escaped path, but don't take any chances
			return Redacted
		}
		switch decoded := redactPath(u.Path); {
		case decoded != unescaped:
			// The escaping hides a secret from the escaped path, e.g. in
			// /%73/<token>, which is /s/<token>: take the unescaped path,
			// even if that loses the original escaping.
			u.Path, u.RawPath = decoded, escapePath(decoded)
		case redacted != escaped:
			u.Path, u.RawPath = unescaped, redacted
		}
	}
	u.RawQuery = redactQuery(u.RawQuery)
	return u.String()
}

// Path returns p, an unescaped path such as url.URL.Path or a CS3 path, with
// the secrets it may contain replaced by Redacted:
//   - the public link token in the path of public link requests, and in CS3
//     paths in the namespace of public links (/public/<token>/...)
//   - any path segment that has the form of a JWT
//
// Unlike URL, it takes "?" and "#" as part of the path.
func Path(p string) string {
	return redactPath(p)
}

// Query returns q, a raw query such as url.URL.RawQuery, with the values of
// the query parameters that hold a secret, such as signatures and access
// tokens, replaced by Redacted.
func Query(q string) string {
	return redactQuery(q)
}

// parseURL parses s like url.Parse, except that a leading "//" starts a path,
// as in a request URI, not a host: the routers take "//dav/public-files/..."
// as a path too.
func parseURL(s string) (*url.URL, error) {
	if strings.HasPrefix(s, "//") {
		return url.ParseRequestURI(s)
	}
	return url.Parse(s)
}

// escapePath escapes the segments of p, an unescaped path, except for
// Redacted, which url.URL would escape otherwise.
func escapePath(p string) string {
	segments := strings.Split(p, "/")
	for i, segment := range segments {
		if segment != Redacted {
			segments[i] = url.PathEscape(segment)
		}
	}
	return strings.Join(segments, "/")
}

// redactPath redacts the secrets in p. The routers clean the path before they
// route it, so a token behind e.g. "//" or "/./" reaches the public link
// handlers all the same: if the cleaned path holds a secret, take the cleaned
// path, even if that loses the original form of p.
func redactPath(p string) string {
	if cleaned := cleanPath(p); cleaned != p {
		if redacted := redactCleanPath(cleaned); redacted != cleaned {
			return redacted
		}
	}
	return redactCleanPath(p)
}

// cleanPath returns path.Clean of p, but keeps a trailing slash, and an empty
// path empty.
func cleanPath(p string) string {
	if p == "" {
		return p
	}
	cleaned := path.Clean(p)
	if strings.HasSuffix(p, "/") && cleaned != "/" {
		cleaned += "/"
	}
	return cleaned
}

func redactCleanPath(p string) string {
	for _, prefix := range tokenPathPrefixes {
		rest, ok := strings.CutPrefix(p, prefix)
		if !ok || rest == "" {
			continue
		}
		_, tail, found := strings.Cut(rest, "/")
		p = prefix + Redacted
		if found {
			p += "/" + tail
		}
		break
	}

	segments := strings.Split(p, "/")
	for i, segment := range segments {
		if looksLikeJWT(segment) {
			segments[i] = Redacted
		}
	}
	return strings.Join(segments, "/")
}

// looksLikeJWT tells whether s has the form of a JWT in its compact
// serialization: three base64url parts separated by dots, the first one being
// a JSON object, hence starting with "eyJ" ("{\"" encoded).
func looksLikeJWT(s string) bool {
	return strings.HasPrefix(s, "eyJ") && strings.Count(s, ".") == 2
}

func redactQuery(q string) string {
	if q == "" {
		return q
	}
	params := strings.Split(q, "&")
	for i, param := range params {
		key, _, _ := strings.Cut(param, "=")
		if k, err := url.QueryUnescape(key); err == nil {
			key = k
		}
		if isSecretQueryParameter(key) {
			params[i] = url.QueryEscape(key) + "=" + Redacted
		}
	}
	return strings.Join(params, "&")
}

func isSecretQueryParameter(key string) bool {
	for _, secret := range secretQueryParameters {
		if strings.EqualFold(key, secret) {
			return true
		}
	}
	return false
}
