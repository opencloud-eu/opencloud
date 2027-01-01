package httpsign

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"time"
)

// customParam holds a single custom signature parameter name/value pair.
type customParam struct {
	name  string
	value interface{} // must be int64, string, or bool
}

// SignConfig contains additional configuration for the signer.
type SignConfig struct {
	signAlg           bool
	signCreated       bool
	fakeCreated       int64
	expires           int64
	expiresAfter      int64
	nonce             string
	tag               string
	keyID             *string
	maxBodySize       int64
	schemeFromRequest func(*http.Request) string
	customParams      []customParam
}

// NewSignConfig generates a default configuration.
func NewSignConfig() *SignConfig {
	return &SignConfig{
		signAlg:      true,
		signCreated:  true,
		fakeCreated:  0,
		expires:      0,
		expiresAfter: 0,
		nonce:        "",
		tag:          "", // we disallow an empty tag
		keyID:        nil,
	}
}

// SignAlg indicates that an "alg" signature parameter must be generated and signed (default: true for native signers).
// NewJWSSigner rejects SignAlg(true) and defaults nil configs to SignAlg(false).
func (c *SignConfig) SignAlg(b bool) *SignConfig {
	c.signAlg = b
	return c
}

// SignCreated indicates that a "created" signature parameters must be generated and signed (default: true).
func (c *SignConfig) SignCreated(b bool) *SignConfig {
	c.signCreated = b
	return c
}

// setFakeCreated indicates that the specified Unix timestamp must be used instead of the current time
// (default: 0, meaning use current time). Only used for testing.
func (c *SignConfig) setFakeCreated(ts int64) *SignConfig {
	c.fakeCreated = ts
	return c
}

// SetExpires adds an "expires" parameter containing an expiration deadline, as Unix time.
// Default: 0 (do not add the parameter).
func (c *SignConfig) SetExpires(expires int64) *SignConfig {
	c.expires = expires
	return c
}

// SetExpiresAfter sets the "expires" parameter to createdTime + delay (seconds).
// Use this for a relative validity window instead of an absolute timestamp.
// Default: 0 (do not add the parameter).
func (c *SignConfig) SetExpiresAfter(delay int64) *SignConfig {
	if delay > 0 {
		c.expiresAfter = delay
	}
	return c
}

// SetNonce adds a "nonce" string parameter whose content should be unique per signed message.
// Default: empty string (do not add the parameter).
func (c *SignConfig) SetNonce(nonce string) *SignConfig {
	c.nonce = nonce
	return c
}

// SetTag adds a "tag" string parameter that defines a per-application or per-protocol signature
// tag, to mitigate cross-protocol attacks.
func (c *SignConfig) SetTag(tag string) *SignConfig {
	c.tag = tag
	return c
}

// SetKeyID configures a keyid value that will be included as a signature parameter.
func (c *SignConfig) SetKeyID(keyID string) *SignConfig {
	c.keyID = &keyID
	return c
}

// SetMaxBodySize sets the maximum message body size in bytes when reading for trailers.
// Default: 0 (no limit).
func (c *SignConfig) SetMaxBodySize(maxBytes int64) *SignConfig {
	c.maxBodySize = maxBytes
	return c
}

// SetSchemeFromRequest sets a function to derive the @scheme value from the request.
// The callback should return a string, typically "http" or "https".
// Use this when behind a TLS-terminating reverse proxy where req.TLS is nil;
// the callback can read X-Forwarded-Proto or similar headers.
// Default: nil (use req.TLS to determine scheme).
func (c *SignConfig) SetSchemeFromRequest(f func(*http.Request) string) *SignConfig {
	c.schemeFromRequest = f
	return c
}

// AddCustomParam adds a custom (non-standard) parameter to the signature.
// The name must not conflict with reserved parameter names (created, expires, nonce, alg, tag, keyid).
// Names must conform to the RFC 8941 "key" syntax used for Structured Field parameters: start with
// a lowercase letter (a–z) or '*', and contain only lowercase letters, digits, and '_', '-', '.', '*'.
// The value must be int64, string, bool, or []byte (RFC 8941 Byte Sequence).
// Errors (reserved name, duplicate name, unsupported type, invalid name syntax) are reported at sign time.
func (c *SignConfig) AddCustomParam(name string, value interface{}) *SignConfig {
	c.customParams = append(c.customParams, customParam{name, value})
	return c
}

// VerifyConfig contains additional configuration for the verifier.
type VerifyConfig struct {
	verifyCreated     bool
	notNewerThan      time.Duration
	notOlderThan      time.Duration
	allowedAlgs       []string
	rejectExpired     bool
	keyID             *string
	dateWithin        time.Duration
	allowedTags       []string
	maxBodySize       int64
	schemeFromRequest func(*http.Request) string
	nonceValidator    func(string) error
}

// SetNonceValidator sets a callback to validate the nonce parameter during verification.
// When the signature includes a nonce, the callback is invoked after the signature verifies;
// returning an error fails verification.
// Use this for replay prevention: the callback should check that the nonce has not been seen before
// (e.g. store in a cache or database) and return an error if it has. Nonce uniqueness requires
// application-layer state—the library does not track seen nonces. Default: nil (no validation).
func (v *VerifyConfig) SetNonceValidator(f func(string) error) *VerifyConfig {
	v.nonceValidator = f
	return v
}

// SetNotNewerThan sets the window for messages that appear to be newer than the current time,
// which can only happen if clocks are out of sync. Default: 2 seconds.
// This is a security parameter; tune it for your deployment.
func (v *VerifyConfig) SetNotNewerThan(notNewerThan time.Duration) *VerifyConfig {
	v.notNewerThan = notNewerThan
	return v
}

// SetNotOlderThan sets the window for messages that are older than the current time,
// because of network latency. Default: 10 seconds.
// Without nonce validation, this is the only replay defense—signatures can be replayed
// within the window. For sensitive operations (financial, privileged), reduce this value
// or use SetNonceValidator. This is a security parameter; tune it for your deployment.
func (v *VerifyConfig) SetNotOlderThan(notOlderThan time.Duration) *VerifyConfig {
	v.notOlderThan = notOlderThan
	return v
}

// SetVerifyCreated indicates that the "created" parameter must be within some time window,
// defined by NotNewerThan and NotOlderThan. Default: true.
func (v *VerifyConfig) SetVerifyCreated(verifyCreated bool) *VerifyConfig {
	v.verifyCreated = verifyCreated
	return v
}

// SetRejectExpired indicates that expired messages (according to the "expires" parameter) must fail verification.
// Default: true.
func (v *VerifyConfig) SetRejectExpired(rejectExpired bool) *VerifyConfig {
	v.rejectExpired = rejectExpired
	return v
}

// SetAllowedAlgs defines the allowed values of the HTTP Message Signatures "alg" parameter
// (RFC 9421), not the JWS algorithm passed to NewJWSSigner/NewJWSVerifier.
// Useful only if verification takes "alg" from the message (not recommended). NewJWSSigner
// cannot emit "alg" (see SignAlg), so this policy applies only when a peer still includes it.
// Default: empty list — all values accepted.
func (v *VerifyConfig) SetAllowedAlgs(allowedAlgs []string) *VerifyConfig {
	v.allowedAlgs = allowedAlgs
	return v
}

// SetKeyID defines how to verify the keyid parameter, if one exists. If this value is a non-nil string,
// the signature verifies only if the value is the same as was specified here.
// Default: nil.
func (v *VerifyConfig) SetKeyID(keyID string) *VerifyConfig {
	v.keyID = &keyID
	return v
}

// SetVerifyDateWithin indicates that the Date header should be verified if it exists, and its value
// must be within a certain time duration (positive or negative) of the Created signature parameter.
// This verification is only available if the Created field itself is verified.
// Default: 0, meaning no verification of the Date header.
func (v *VerifyConfig) SetVerifyDateWithin(d time.Duration) *VerifyConfig {
	v.dateWithin = d
	return v
}

// SetAllowedTags defines the allowed values of the "tag" parameter.
// Default: an empty list, signifying all values are accepted.
func (v *VerifyConfig) SetAllowedTags(allowedTags []string) *VerifyConfig {
	v.allowedTags = allowedTags
	return v
}

// SetMaxBodySize sets the maximum message body size in bytes when reading for trailers.
// Default: 0 (no limit).
func (v *VerifyConfig) SetMaxBodySize(maxBytes int64) *VerifyConfig {
	v.maxBodySize = maxBytes
	return v
}

// SetSchemeFromRequest sets a function to derive the @scheme value from the request.
// The callback should return a string, typically "http" or "https".
// Use this when behind a TLS-terminating reverse proxy where req.TLS is nil;
// the callback can read X-Forwarded-Proto or similar headers.
// When the function returns a non-empty string, it overrides the default (req.TLS).
// Default: nil (use req.TLS to determine scheme).
func (v *VerifyConfig) SetSchemeFromRequest(f func(*http.Request) string) *VerifyConfig {
	v.schemeFromRequest = f
	return v
}

// NewVerifyConfig generates a default configuration.
func NewVerifyConfig() *VerifyConfig {
	return &VerifyConfig{
		verifyCreated: true,
		notNewerThan:  2 * time.Second,
		notOlderThan:  10 * time.Second,
		rejectExpired: true,
		allowedAlgs:   []string{},
		keyID:         nil,
		dateWithin:    0,   // meaning no constraint
		allowedTags:   nil, // no constraint
	}
}

// HandlerConfig contains additional configuration for the HTTP message handler wrapper.
// Either or both of fetchVerifier and fetchSigner may be nil for the corresponding operation
// to be skipped.
type HandlerConfig struct {
	reqNotVerified func(w http.ResponseWriter,
		r *http.Request, logger *log.Logger, err error)
	fetchVerifier     func(r *http.Request) (sigName string, verifier *Verifier)
	fetchSigner       func(res http.Response, r *http.Request) (sigName string, signer *Signer)
	logger            *log.Logger
	computeDigest     bool
	digestSchemesSend []string
	digestSchemesRecv []string
	maxBodySize       int64
}

// NewHandlerConfig generates a default configuration. When verification or respectively,
// signing is required, the respective "fetch" callback must be supplied.
func NewHandlerConfig() *HandlerConfig {
	return &HandlerConfig{
		reqNotVerified:    defaultReqNotVerified,
		fetchVerifier:     nil,
		fetchSigner:       nil,
		logger:            log.New(os.Stderr, "httpsign: ", log.LstdFlags|log.Lmsgprefix),
		computeDigest:     true,
		digestSchemesSend: []string{DigestSha256},
		digestSchemesRecv: []string{DigestSha256, DigestSha512},
	}
}

func defaultReqNotVerified(w http.ResponseWriter, _ *http.Request, logger *log.Logger, err error) {
	w.WriteHeader(http.StatusUnauthorized)
	if err == nil { // should not happen
		_, _ = fmt.Fprintf(w, "Unknown error")
	} else {
		if logger != nil {
			logger.Println("Could not verify request signature: " + err.Error())
		}
		_, _ = fmt.Fprintln(w, "Could not verify request signature") // For security reasons, do not print error
	}
}

// SetReqNotVerified defines a callback to be called when a request fails to verify. The default
// callback sends an unsigned 401 status code with a generic error message. For production, you
// probably need to sign it.
func (h *HandlerConfig) SetReqNotVerified(f func(w http.ResponseWriter, r *http.Request, l *log.Logger,
	err error)) *HandlerConfig {
	h.reqNotVerified = f
	return h
}

// SetFetchVerifier defines a callback that looks at the incoming request and provides
// a Verifier structure. In the simplest case, the signature name is a constant, and the key ID
// and key value are fetched based on the sender's identity, which in turn is gleaned
// from a header or query parameter. If a Verifier cannot be determined, the function should return Verifier as nil.
func (h *HandlerConfig) SetFetchVerifier(f func(r *http.Request) (sigName string, verifier *Verifier)) *HandlerConfig {
	h.fetchVerifier = f
	return h
}

// SetFetchSigner defines a callback that looks at the incoming request and the response, just before it is sent,
// and provides
// a Signer structure. In the simplest case, the signature name is a constant, and the key ID
// and key value are fetched based on the sender's identity. To simplify this logic,
// it is recommended to use the request's ctx (Context) member
// to store this information. If a Signer cannot be determined, the function should return Signer as nil.
func (h *HandlerConfig) SetFetchSigner(f func(res http.Response, r *http.Request) (sigName string, signer *Signer)) *HandlerConfig {
	h.fetchSigner = f
	return h
}

// SetLogger defines a logger for cases where an error cannot be returned. The default logger prints to stderr.
// Set to nil to prevent logging.
func (h *HandlerConfig) SetLogger(l *log.Logger) *HandlerConfig {
	h.logger = l
	return h
}

// SetComputeDigest when set to its default value (true), this flag indicates that
// if Content-Digest is covered but the header itself is missing,
// the header value will be computed and added to the message before sending it.
// On received messages, if Content-Digest is covered, the digest is validated against the body.
// Covered trailer Content-Digest requires SetMaxBodySize > 0.
// Setting the flag to false inhibits this behavior.
func (h *HandlerConfig) SetComputeDigest(b bool) *HandlerConfig {
	h.computeDigest = b
	return h
}

// SetDigestSchemesSend defines the scheme(s) (cryptographic hash algorithms) to be used to generate the message digest.
// It only needs to be set if a Content-Digest header is signed. Default: DigestSha256
func (h *HandlerConfig) SetDigestSchemesSend(s []string) *HandlerConfig {
	h.digestSchemesSend = s
	return h
}

// SetDigestSchemesRecv defines the cryptographic algorithms to accept when receiving the
// Content-Digest header. Any recognized algorithm's digest must be correct, but the overall header is valid if at least
// one accepted digest is included. Default: DigestSha256, DigestSha512.
func (h *HandlerConfig) SetDigestSchemesRecv(s []string) *HandlerConfig {
	h.digestSchemesRecv = s
	return h
}

// SetMaxBodySize sets the maximum message body size in bytes when computing or validating Content-Digest,
// buffering the response body for signing in WrapHandler, and reading trailers.
// When exceeded, WrapHandler returns HTTP 500. Default: 0 (no limit).
// Covered trailer Content-Digest requires a positive value.
func (h *HandlerConfig) SetMaxBodySize(maxBytes int64) *HandlerConfig {
	h.maxBodySize = maxBytes
	return h
}

// ClientConfig contains additional configuration for the HTTP client-side wrapper.
// Signing and verification may either be skipped, independently.
type ClientConfig struct {
	signatureName     string
	signer            *Signer
	verifier          *Verifier
	fetchVerifier     func(res *http.Response, req *http.Request) (sigName string, verifier *Verifier)
	computeDigest     bool
	digestSchemesSend []string
	digestSchemesRecv []string
	maxBodySize       int64
}

// NewClientConfig creates a new, default ClientConfig.
func NewClientConfig() *ClientConfig {
	return &ClientConfig{
		computeDigest:     true,
		digestSchemesSend: []string{DigestSha256},
		digestSchemesRecv: []string{DigestSha256, DigestSha512},
	}
}

// SetSignatureName sets the signature name to be used for signing or verification.
func (c *ClientConfig) SetSignatureName(s string) *ClientConfig {
	c.signatureName = s
	return c
}

// SetSigner defines a signer for outgoing requests.
func (c *ClientConfig) SetSigner(s *Signer) *ClientConfig {
	c.signer = s
	return c
}

// SetVerifier defines a verifier for incoming responses.
func (c *ClientConfig) SetVerifier(v *Verifier) *ClientConfig {
	c.verifier = v
	return c
}

// SetFetchVerifier defines a function that fetches a verifier which may be customized for the incoming response.
func (c *ClientConfig) SetFetchVerifier(fv func(res *http.Response, req *http.Request) (sigName string, verifier *Verifier)) *ClientConfig {
	c.fetchVerifier = fv
	return c
}

// SetComputeDigest when set to its default value (true), this flag indicates that
// if Content-Digest is covered but the header itself is missing,
// the header value will be computed and added to the request before sending it.
// On received responses, if Content-Digest is present or covered, the digest is validated against the body.
// Covered trailer Content-Digest requires SetMaxBodySize > 0.
// Setting the flag to false inhibits this behavior.
func (c *ClientConfig) SetComputeDigest(b bool) *ClientConfig {
	c.computeDigest = b
	return c
}

// SetDigestSchemesSend defines the cryptographic algorithms to use when generating the
// Content-Digest header. Default: DigestSha256.
func (c *ClientConfig) SetDigestSchemesSend(s []string) *ClientConfig {
	c.digestSchemesSend = s
	return c
}

// SetDigestSchemesRecv defines the cryptographic algorithms to accept when receiving the
// Content-Digest header. Any recognized algorithm's digest must be correct, but the overall header is valid if at least
// one accepted digest is included. Default: DigestSha256, DigestSha512.
func (c *ClientConfig) SetDigestSchemesRecv(s []string) *ClientConfig {
	c.digestSchemesRecv = s
	return c
}

// SetMaxBodySize sets the maximum message body size in bytes when computing or validating Content-Digest.
// Default: 0 (no limit). Covered trailer Content-Digest requires a positive value.
// VerifyResponse trailer reads use the Verifier's SetMaxBodySize.
func (c *ClientConfig) SetMaxBodySize(maxBytes int64) *ClientConfig {
	c.maxBodySize = maxBytes
	return c
}
