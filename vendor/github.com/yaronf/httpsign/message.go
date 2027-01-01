package httpsign

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// MessageDetails aggregates the details of a signed message, for a given signature
type MessageDetails struct {
	Label        string  // Signature dictionary member name (the label in Signature / Signature-Input)
	KeyID        *string // nil when keyid parameter is absent (RFC 9421 does not require it)
	Alg          string
	Fields       Fields
	Created      *time.Time
	Expires      *time.Time
	Nonce        *string
	Tag          *string
	CustomParams map[string]interface{} // non-standard parameters; values are int64, string, bool, or []byte. Nil if none present.
	// Note: when populated via RequestDetails/ResponseDetails (or *ByTag / *WithTrailers), the message has not been
	// cryptographically verified — treat CustomParams (and all other fields) as untrusted until verified.
}

// Message represents a parsed HTTP message ready for signature verification.
// Prefer [VerifyRequest] / [VerifyResponse] when you have an *http.Request / *http.Response.
// Use Message when you only have constituent parts (for example, a serverless event).
type Message struct {
	headers  http.Header
	trailers http.Header
	body     *io.ReadCloser

	method        string
	url           *url.URL
	authority     string
	scheme        string
	requestTarget string // optional; HTTP/1.1 request-target (RequestURI) when known
	statusCode    *int
	assocReq      *Message
}

// NewMessage constructs a Message from config. Request and response fields must not be mixed.
func NewMessage(config *MessageConfig) (*Message, error) {
	if config == nil {
		config = NewMessageConfig()
	}

	hasRequest := config.method != ""
	hasResponse := config.statusCode != nil

	if !hasRequest && !hasResponse {
		return nil, fmt.Errorf("message config must have either method (for request) or status code (for response)")
	}

	if hasRequest && hasResponse {
		return nil, fmt.Errorf("message config cannot have both request and response fields set")
	}

	if hasRequest {
		if config.headers == nil {
			return nil, fmt.Errorf("request message must have headers")
		}
	}

	if hasResponse {
		if config.headers == nil {
			return nil, fmt.Errorf("response message must have headers")
		}
	}

	var assocReq *Message
	if config.assocReq != nil {
		method := config.assocReq.method
		u := config.assocReq.url
		headers := config.assocReq.headers
		authority := config.assocReq.authority
		scheme := config.assocReq.scheme
		if method == "" || u == nil || headers == nil || authority == "" || scheme == "" {
			return nil, fmt.Errorf("invalid associated request")
		}
		assocReq = &Message{
			method:        method,
			url:           u,
			headers:       headers,
			authority:     authority,
			scheme:        scheme,
			requestTarget: config.assocReq.requestTarget,
		}
	}

	return &Message{
		headers:       config.headers,
		trailers:      config.trailers,
		body:          config.body,
		method:        config.method,
		url:           config.url,
		authority:     config.authority,
		scheme:        config.scheme,
		requestTarget: config.requestTarget,
		statusCode:    config.statusCode,
		assocReq:      assocReq,
	}, nil
}

// MessageConfig builds a [Message] from constituent parts for verification.
type MessageConfig struct {
	method        string
	url           *url.URL
	headers       http.Header
	trailers      http.Header
	body          *io.ReadCloser
	authority     string
	scheme        string
	requestTarget string

	statusCode *int

	assocReq *MessageConfig
}

// NewMessageConfig returns an empty MessageConfig.
func NewMessageConfig() *MessageConfig {
	return &MessageConfig{}
}

// WithMethod sets the HTTP method (@method).
func (b *MessageConfig) WithMethod(method string) *MessageConfig {
	b.method = method
	return b
}

// WithURL sets the request URL for derived components (@path, @query, …).
func (b *MessageConfig) WithURL(u *url.URL) *MessageConfig {
	b.url = u
	return b
}

// WithHeaders sets the HTTP headers (required).
func (b *MessageConfig) WithHeaders(headers http.Header) *MessageConfig {
	b.headers = headers
	return b
}

// WithTrailers sets trailer fields (;tr).
func (b *MessageConfig) WithTrailers(trailers http.Header) *MessageConfig {
	b.trailers = trailers
	return b
}

// WithBody sets the message body (Content-Digest).
func (b *MessageConfig) WithBody(body *io.ReadCloser) *MessageConfig {
	b.body = body
	return b
}

// WithAuthority sets @authority (typically req.Host; use req.URL.Host if Host is empty).
func (b *MessageConfig) WithAuthority(authority string) *MessageConfig {
	b.authority = authority
	return b
}

// WithScheme sets @scheme ("http" or "https").
func (b *MessageConfig) WithScheme(scheme string) *MessageConfig {
	b.scheme = scheme
	return b
}

// WithRequestTarget sets the HTTP/1.1 request-target for @request-target
// (typically req.RequestURI). Empty keeps the library's URL-derived fallback.
func (b *MessageConfig) WithRequestTarget(requestTarget string) *MessageConfig {
	b.requestTarget = requestTarget
	return b
}

// WithStatusCode sets the response @status.
func (b *MessageConfig) WithStatusCode(statusCode int) *MessageConfig {
	b.statusCode = &statusCode
	return b
}

// WithAssociatedRequest attaches the request for ;req on a response.
func (b *MessageConfig) WithAssociatedRequest(method string, u *url.URL, headers http.Header, authority, scheme string) *MessageConfig {
	b.assocReq = &MessageConfig{
		method:    method,
		url:       u,
		headers:   headers,
		authority: authority,
		scheme:    scheme,
	}
	return b
}

// WithRequest copies fields from an *http.Request. Prefer [VerifyRequest] for verification.
func (b *MessageConfig) WithRequest(req *http.Request) *MessageConfig {
	if req == nil {
		return b
	}

	scheme := "http"
	if req.TLS != nil {
		scheme = "https"
	}

	return b.
		WithMethod(req.Method).
		WithURL(req.URL).
		WithHeaders(req.Header).
		WithTrailers(req.Trailer).
		WithBody(&req.Body).
		WithAuthority(requestAuthority(req)).
		WithScheme(scheme).
		WithRequestTarget(req.RequestURI)
}

// WithResponse copies fields from an *http.Response; non-nil req attaches ;req components.
// Prefer [VerifyResponse] for verification.
// If WithScheme was already set, that value is used for the associated request's @scheme
// (e.g. X-Forwarded-Proto); otherwise the scheme is derived from req.TLS.
func (b *MessageConfig) WithResponse(res *http.Response, req *http.Request) *MessageConfig {
	if res == nil {
		return b
	}

	b = b.
		WithStatusCode(res.StatusCode).
		WithHeaders(res.Header).
		WithTrailers(res.Trailer).
		WithBody(&res.Body)

	if req != nil {
		scheme := "http"
		if req.TLS != nil {
			scheme = "https"
		}
		if b.scheme != "" {
			scheme = b.scheme
		}
		b = b.WithAssociatedRequest(req.Method, req.URL, req.Header, requestAuthority(req), scheme)
		b.assocReq.WithRequestTarget(req.RequestURI)
	}

	return b
}

// Verify verifies signatureName on this message.
// The signature covers the listed components, not the message body. If Content-Digest is covered,
// validate it against the body with [ValidateContentDigestHeader]; this method does not.
func (m *Message) Verify(signatureName string, verifier Verifier) (*MessageDetails, error) {
	_, psiSig, err := verifyDebug(signatureName, verifier, m)
	if err != nil {
		return nil, err
	}
	return signatureDetails(signatureName, psiSig)
}
