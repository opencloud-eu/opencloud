package httpsign

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	whatwgurl "github.com/nationallibraryofnorway/whatwg-url/url"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/unicode"
)

// some fields (specifically, query params) may appear more than once, and those occurrences are ordered.
type components map[string]string

type parsedMessage struct {
	derived           components
	url               *url.URL
	headers, trailers http.Header // we abuse this type: names are lowercase instead of canonicalized
	qParams           url.Values
}

func parseRequest(req *http.Request, withTrailers bool, maxBodySize int64, schemeOverride string) (*parsedMessage, error) {
	if req == nil {
		return nil, fmt.Errorf("nil request")
	}

	scheme := "http"
	if req.TLS != nil {
		scheme = "https"
	}
	if schemeOverride != "" {
		scheme = schemeOverride
	}

	msg := &Message{
		method:        req.Method,
		url:           req.URL,
		headers:       req.Header,
		trailers:      req.Trailer,
		body:          &req.Body,
		authority:     requestAuthority(req),
		scheme:        scheme,
		requestTarget: req.RequestURI,
	}

	return parseMessage(msg, withTrailers, maxBodySize)
}

// parseQueryForSignature applies RFC 9421 §2.2.8: WHATWG
// application/x-www-form-urlencoded parsing, then form percent-encoding
// with spaces as %20. Decoding uses whatwg-url PercentDecode plus UTF-8
// decode-without-BOM (U+FFFD for invalid sequences). We do not use
// Url.SetSearch / SearchParams here: those re-encode raw non-UTF-8 query
// bytes as Unicode code points before form parsing, which disagrees with
// net/url.RawQuery byte strings (e.g. "a=\xff").
func parseQueryForSignature(query string) url.Values {
	escaped := url.Values{}
	decoder := unicode.UTF8.NewDecoder()
	for pair := range strings.SplitSeq(query, "&") {
		if pair == "" {
			continue
		}
		name, value, _ := strings.Cut(pair, "=")
		escaped.Add(
			queryEscapeForSignature(decodeFormComponent(name, decoder)),
			queryEscapeForSignature(decodeFormComponent(value, decoder)),
		)
	}
	return escaped
}

func decodeFormComponent(s string, decoder *encoding.Decoder) string {
	s = strings.ReplaceAll(s, "+", " ")
	s = whatwgurl.PercentDecode(s)
	// UTF-8 decode without BOM preserves a leading U+FEFF and replaces
	// malformed sequences with U+FFFD, so String cannot fail
	// (https://encoding.spec.whatwg.org/#utf-8-decode-without-bom).
	out, _ := decoder.String(s)
	return out
}

// queryEscapeForSignature percent-encodes a decoded query name or value for
// the signature base (RFC 9421 §2.2.8 / WHATWG
// "percent-encode after encoding"). Spaces become %20; the encode set is the
// application/x-www-form-urlencoded percent-encode set (* unescaped, ~ escaped).
func queryEscapeForSignature(s string) string {
	return whatwgurl.PercentEncode(s, whatwgurl.FormPercentEncodeSet)
}

func normalizeHeaderNames(header http.Header) http.Header {
	if header == nil {
		return nil
	}
	var t = http.Header{}
	for k, v := range header {
		t[strings.ToLower(k)] = v
	}
	return t
}

func parseResponse(res *http.Response, withTrailers bool, maxBodySize int64) (*parsedMessage, error) {
	msg := &Message{
		statusCode: &res.StatusCode,
		headers:    res.Header,
		trailers:   res.Trailer,
		body:       &res.Body,
	}

	return parseMessage(msg, withTrailers, maxBodySize)
}

func validateMessageHeaders(header http.Header) error {
	// Go accepts header names that start with "@", which is forbidden by the RFC
	for k := range header {
		if strings.HasPrefix(k, "@") {
			return fmt.Errorf("potentially malicious header detected \"%s\"", k)
		}
	}
	return nil
}

func foldFields(fields []string) string {
	return mapJoin(fields, trimHTTPWhitespace)
}

// mapJoin applies mapFn to each field and joins with ", " (RFC 9421 field combination).
func mapJoin(fields []string, mapFn func(string) string) string {
	if len(fields) == 0 {
		return ""
	}
	parts := make([]string, len(fields))
	for i, f := range fields {
		parts[i] = mapFn(f)
	}
	return strings.Join(parts, ", ")
}

// trimHTTPWhitespace removes leading and trailing SP and HTAB only (RFC 9110 OWS).
// strings.TrimSpace is wrong here: it also strips Unicode spaces such as U+00A0.
func trimHTTPWhitespace(s string) string {
	start := 0
	for start < len(s) && (s[start] == ' ' || s[start] == '\t') {
		start++
	}
	end := len(s)
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t') {
		end--
	}
	return s[start:end]
}

func derivedComponent(name, v string, components components) {
	components[name] = v
}

func generateReqDerivedComponents(method string, u *url.URL, authority, requestTarget string, components components) {
	derivedComponent("@method", method, components)
	derivedComponent("@target-uri", scTargetURI(u), components)
	derivedComponent("@path", scPath(u), components)
	derivedComponent("@authority", canonicalAuthority(u.Scheme, effectiveAuthority(authority, u)), components)
	derivedComponent("@scheme", scScheme(u), components)
	derivedComponent("@request-target", scRequestTarget(method, u, requestTarget), components)
	derivedComponent("@query", scQuery(u), components)
}

// effectiveAuthority prefers an explicit Host / authority string, then URL.Host
// (client-built requests often leave Request.Host empty while URL.Host is set).
func effectiveAuthority(authority string, u *url.URL) string {
	if authority != "" {
		return authority
	}
	if u != nil {
		return u.Host
	}
	return ""
}

// canonicalAuthority normalizes @authority per RFC 9421 §2.2.3 / HTTP §4.2.3:
// lowercase hostname, omit default port (443 for https, 80 for http).
// An empty port (host:) is equivalent to the default port and is omitted.
func canonicalAuthority(scheme, authority string) string {
	scheme = strings.ToLower(scheme)
	host, port, err := net.SplitHostPort(authority)
	if err != nil {
		// No port present (or not host:port form). Case-fold only.
		return strings.ToLower(authority)
	}
	host = strings.ToLower(host)
	if port == "" || (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		// SplitHostPort returns an unbracketed IPv6 literal; Host-form @authority needs brackets.
		return formatHostPortless(host)
	}
	return net.JoinHostPort(host, port)
}

// formatHostPortless returns host for an authority with no port.
// Same rule as net.JoinHostPort: any host containing ":" (IPv6, IPv4-mapped,
// zone ID) must be wrapped in brackets; names and IPv4 are unchanged.
func formatHostPortless(host string) string {
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

func requestAuthority(req *http.Request) string {
	if req.Host != "" {
		return req.Host
	}
	if req.URL != nil {
		return req.URL.Host
	}
	return ""
}

func scPath(theURL *url.URL) string {
	// Prefer RawPath: EscapedPath() re-encodes when RawPath is not a valid
	// escaping of Path (e.g. wire "/a{b}" becomes "/a%7Bb%7D"). RFC 9421
	// §2.2.6 wants the path before decoding percent-encoded octets, i.e. the
	// form that appeared on the wire / in the request-target.
	path := theURL.RawPath
	if path == "" {
		path = theURL.EscapedPath()
	}
	if path == "" {
		// RFC 9421 §2.2.6 / HTTP §4.2.3: empty path normalizes to "/".
		return "/"
	}
	return path
}

func scQuery(url *url.URL) string {
	return "?" + url.RawQuery
}

func scRequestTarget(method string, u *url.URL, requestTarget string) string {
	// RFC 9421 §2.2.5: for HTTP/1.1 this is the request-target from the request line.
	if requestTarget != "" {
		return requestTarget
	}
	if method == http.MethodConnect {
		// Authority-form when RequestURI was not preserved (typical client build).
		return u.Host
	}
	path := scPath(u)
	if u.RawQuery == "" && !u.ForceQuery {
		return path
	}
	return path + "?" + u.RawQuery
}

func scScheme(url *url.URL) string {
	if url.Scheme == "" {
		return "http"
	}
	// RFC 9421 §2.2.4: scheme MUST be lowercase in the signature base.
	return strings.ToLower(url.Scheme)
}

func scTargetURI(url *url.URL) string {
	// HTTP §7.1: the target URI excludes the fragment, which is never sent to the server.
	// Drop userinfo too: credentials in the URL are not part of the request target.
	u := *url
	u.User = nil
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}

func scStatus(statusCode int) string {
	return strconv.Itoa(statusCode)
}

func parseMessage(msg *Message, withTrailers bool, maxBodySize int64) (*parsedMessage, error) {
	if msg == nil {
		return nil, fmt.Errorf("message must not be nil")
	}

	err := validateMessageHeaders(msg.headers)
	if err != nil {
		return nil, err
	}
	err = validateMessageHeaders(msg.trailers)
	if err != nil {
		return nil, fmt.Errorf("could not validate trailers: %w", err)
	}

	if withTrailers {
		if msg.body != nil {
			_, err = duplicateBody(msg.body, maxBodySize)
			if err != nil {
				return nil, fmt.Errorf("cannot duplicate message body: %w", err)
			}
		}
	}

	derived := components{}
	var u *url.URL
	var qParams url.Values

	if msg.method != "" || msg.url != nil {
		if msg.method == "" || msg.url == nil {
			return nil, fmt.Errorf("invalid state: method or url without the other")
		}

		// Copy so filling Host/Scheme for derived components does not mutate
		// the caller's *url.URL (e.g. req.URL after verify).
		uCopy := *msg.url
		u = &uCopy
		if u.Host == "" && msg.authority != "" {
			u.Host = msg.authority
		}
		if u.Scheme == "" {
			if msg.scheme != "" {
				u.Scheme = msg.scheme
			} else {
				u.Scheme = "http"
			}
		}

		if u.RawQuery != "" {
			qParams = parseQueryForSignature(u.RawQuery)
		}

		generateReqDerivedComponents(msg.method, u, msg.authority, msg.requestTarget, derived)
	} else if msg.statusCode != nil {
		derivedComponent("@status", scStatus(*msg.statusCode), derived)
	} else {
		return nil, fmt.Errorf("invalid state: method and url, or status required")
	}

	return &parsedMessage{
		derived:  derived,
		url:      u,
		headers:  normalizeHeaderNames(msg.headers),
		trailers: normalizeHeaderNames(msg.trailers),
		qParams:  qParams,
	}, nil
}
