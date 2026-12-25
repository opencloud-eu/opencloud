package httpsign

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/dunglas/httpsfv"
)

// reservedSigParams lists the RFC 9421 standard signature parameter names.
// Custom parameters must not use these names.
var reservedSigParams = map[string]bool{
	"created": true,
	"expires": true,
	"nonce":   true,
	"alg":     true,
	"tag":     true,
	"keyid":   true,
}

func signMessage(config SignConfig, signatureName string, signer Signer, parsedMessage, parsedAssocMessage *parsedMessage,
	fields Fields) (signatureInput, signature, signatureBase string, err error) {
	filtered, err := filterOptionalFields(fields, parsedMessage, parsedAssocMessage, signer.sfTypes)
	if err != nil {
		return "", "", "", err
	}
	err = applyFieldConstraints(fields)
	if err != nil {
		return "", "", "", err
	}
	sigParams, err := generateSigParams(&config, signer.alg, signer.foreignSigner, filtered)
	if err != nil {
		return "", "", "", err
	}
	signatureInput = fmt.Sprintf("%s=%s", signatureName, sigParams)
	signatureBase, err = generateSignatureBase(parsedMessage, parsedAssocMessage, filtered, sigParams, signer.sfTypes)
	if err != nil {
		return "", "", "", err
	}
	signature, err = generateSignature(signatureName, signer, signatureBase)
	if err != nil {
		return "", "", "", err
	}
	return signatureInput, signature, signatureBase, nil
}

func resolvedScheme(schemeFromRequest func(*http.Request) string, req *http.Request) string {
	if req == nil || schemeFromRequest == nil {
		return ""
	}
	return schemeFromRequest(req)
}

func applyFieldConstraints(fields Fields) error {
	if err := rejectDuplicateComponentIdentifiers(fields); err != nil {
		return err
	}
	binaryFields := map[string]bool{"set-cookie": true}
	for _, f := range fields.f {
		name, err := f.name()
		if err != nil {
			return fmt.Errorf("malformed field")
		}
		if err := f.validateSignPathParams(); err != nil {
			return err
		}
		bs, err := f.binarySequence()
		if err != nil {
			return err
		}
		if binaryFields[name] && !bs {
			return fmt.Errorf("field %s should be a binary sequence", name)
		}
	}
	return nil
}

// rejectDuplicateComponentIdentifiers enforces RFC 9421 §2: each component
// identifier (name + parameters) MUST occur only once. Parameter order is not
// significant for equality.
func rejectDuplicateComponentIdentifiers(fields Fields) error {
	for i := 0; i < len(fields.f); i++ {
		for j := i + 1; j < len(fields.f); j++ {
			if fields.f[i].Equal(fields.f[j]) {
				return fmt.Errorf("duplicate component identifier %s", fields.f[i])
			}
		}
	}
	return nil
}

func applyVerificationFieldConstraints(fields Fields) error {
	for _, f := range fields.f {
		if _, err := f.name(); err != nil {
			return fmt.Errorf("malformed field")
		}
		if err := f.validateVerificationComponentParams(); err != nil {
			return err
		}
	}
	return nil
}

func filterOptionalFields(fields Fields, message, assocMessage *parsedMessage, sfTypes *StructuredFieldTypes) (Fields, error) {
	filtered := *NewFields()
	for _, f := range fields.f {
		optional, err := f.optional()
		if err != nil {
			return Fields{}, err
		}
		if !optional {
			filtered.f = append(filtered.f, f)
		} else {
			// Missing SF types must not look like an absent optional component.
			if sf, err := f.structuredField(); err != nil {
				return Fields{}, err
			} else if sf {
				if _, err := sfTypes.kindFor(f); err != nil {
					return Fields{}, err
				}
			}
			assoc, err := f.associatedRequest()
			if err != nil {
				return Fields{}, err
			}
			if !assoc {
				_, err := generateFieldValues(f, *message, sfTypes)
				if err == nil { // value was found
					ff := f.copy()
					ff.unmarkOptional()
					filtered.f = append(filtered.f, ff)
				}
			} else if assocMessage != nil {
				_, err := generateFieldValues(f, *assocMessage, sfTypes)
				if err == nil { // value was found
					ff := f.copy()
					ff.unmarkOptional()
					filtered.f = append(filtered.f, ff)
				}
			}
		}
	}
	return filtered, nil
}

func generateSignature(name string, signer Signer, input string) (string, error) {
	raw, err := signer.sign([]byte(input))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s=%s", name, encodeBytes(raw)), nil
}

func encodeBytes(raw []byte) string {
	i := httpsfv.NewItem(raw)
	s, _ := httpsfv.Marshal(i)
	return s
}

func generateSignatureBase(message, assocMessage *parsedMessage, fields Fields, params string, sfTypes *StructuredFieldTypes) (string, error) {
	if err := rejectDuplicateComponentIdentifiers(fields); err != nil {
		return "", err
	}
	inp := ""
	for _, c := range fields.f {
		f, err := c.asSignatureBase()
		if err != nil {
			return "", fmt.Errorf("could not marshal %v", f)
		}
		var fieldValues []string
		assoc, err := c.associatedRequest()
		if err != nil {
			return "", err
		}
		if !assoc {
			fieldValues, err = generateFieldValues(c, *message, sfTypes)
			if err != nil {
				return "", err
			}
		} else {
			if assocMessage == nil {
				return "", fmt.Errorf("required field %s but no associated message", c.String())
			}
			fieldValues, err = generateFieldValues(c, *assocMessage, sfTypes)
			if err != nil {
				return "", err
			}
		}
		for _, v := range fieldValues {
			if err := validateSignatureBaseValue(v); err != nil {
				return "", fmt.Errorf("component %s: %w", f, err)
			}
			inp += fmt.Sprintf("%s: %s\n", f, v)
		}
	}
	inp += fmt.Sprintf("\"%s\": %s", "@signature-params", params)
	// log.Println("inp:", "\n"+inp)
	return inp, nil
}

// validateSignatureBaseValue enforces RFC 9421 §2.5: component values must be
// ASCII, and the signature-base-line grammar allows only VCHAR / SP / HTAB
// (no CR, LF, DEL, or other controls; no obs-text).
func validateSignatureBaseValue(v string) error {
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case c == '\t' || (c >= ' ' && c <= '~'):
			continue
		case c > 0x7f:
			return fmt.Errorf("contains non-ASCII byte %#x", c)
		default:
			return fmt.Errorf("contains invalid byte %#x", c)
		}
	}
	return nil
}

func generateFieldValues(f field, message parsedMessage, sfTypes *StructuredFieldTypes) ([]string, error) {
	ok, name := f.headerName()
	if ok {
		if strings.HasPrefix(name, "@") { // derived component
			vv, found := message.derived[name]
			if !found {
				return nil, fmt.Errorf("derived header %s not found", name)
			}
			return []string{vv}, nil
		}
		structured, err := f.structuredField()
		if err != nil {
			return nil, err
		}
		binary, err := f.binarySequence()
		if err != nil {
			return nil, err
		}
		trailer, err := f.trailer()
		if err != nil {
			return nil, err
		}
		var kind StructuredFieldKind
		if structured {
			kind, err = sfTypes.kindFor(f)
			if err != nil {
				return nil, err
			}
		}
		return message.getHeader(name, structured, binary, trailer, kind)
	}
	ok, name = f.queryParam()
	if ok {
		vals, found := message.qParams[name]
		if !found {
			return nil, fmt.Errorf("query parameter %s not found", name)
		}
		// RFC 9421 §2.2.8: a name that occurs more than once MUST NOT be signed.
		if len(vals) > 1 {
			return nil, fmt.Errorf("query parameter %s occurs more than once", name)
		}
		return vals, nil
	}
	ok, hdr, key := f.dictHeader()
	if ok {
		trailer, err := f.trailer()
		if err != nil {
			return nil, err
		}
		return message.getDictHeader(hdr, trailer, key)
	}
	return nil, fmt.Errorf("unrecognized field %s", f)
}

func (message *parsedMessage) getHeader(hdr string, structured, binary, trailer bool, kind StructuredFieldKind) ([]string, error) {
	if structured && binary {
		return nil, fmt.Errorf("the \"bs\" and \"sf\" flags are incompatible")
	}
	fieldLines, err := message.getRawHeader(hdr, trailer)
	if err != nil {
		return nil, err
	}
	if binary {
		// RFC 9421 §2.1.3 step 3.1: trim leading/trailing whitespace before bs encoding.
		return []string{mapJoin(fieldLines, func(v string) string {
			return encodeBytes([]byte(trimHTTPWhitespace(v)))
		})}, nil
	} else if structured {
		s, err := canonicalizeStructuredField(hdr, fieldLines, kind)
		if err != nil {
			return nil, err
		}
		return []string{s}, nil
	} else {
		return []string{foldFields(fieldLines)}, nil
	}
}

// canonicalizeStructuredField re-marshals a header as Dictionary, List, or Item per RFC 9421 §2.1.1.
func canonicalizeStructuredField(hdr string, fieldLines []string, kind StructuredFieldKind) (string, error) {
	var (
		s   string
		err error
	)
	switch kind {
	case SFDictionary:
		sfv, uerr := httpsfv.UnmarshalDictionary(fieldLines)
		if uerr != nil {
			return "", fmt.Errorf("could not unmarshal %s as dictionary, possibly not a structured field: %w", hdr, uerr)
		}
		s, err = httpsfv.Marshal(sfv)
	case SFList:
		sfv, uerr := httpsfv.UnmarshalList(fieldLines)
		if uerr != nil {
			return "", fmt.Errorf("could not unmarshal %s as list, possibly not a structured field: %w", hdr, uerr)
		}
		s, err = httpsfv.Marshal(sfv)
	case SFItem:
		sfv, uerr := httpsfv.UnmarshalItem(fieldLines)
		if uerr != nil {
			return "", fmt.Errorf("could not unmarshal %s as item, possibly not a structured field: %w", hdr, uerr)
		}
		s, err = httpsfv.Marshal(sfv)
	default:
		return "", fmt.Errorf("unknown structured field type for %s", hdr)
	}
	if err != nil {
		return "", fmt.Errorf("could not re-marshal %s: %w", hdr, err)
	}
	return s, nil
}

func (message *parsedMessage) getRawHeader(hdr string, trailer bool) ([]string, error) {
	var vv []string
	var found bool
	if !trailer {
		vv, found = message.headers[hdr] // normal header, cannot use "Values" on lowercased header name
	} else {
		vv, found = message.trailers[hdr]
	}
	if !found {
		return nil, fmt.Errorf("header %s not found", hdr)
	}
	if len(vv) == 0 {
		return nil, fmt.Errorf("header %s has no values", hdr)
	}
	return vv, nil
}

func (message *parsedMessage) getDictHeader(hdr string, trailer bool, member string) ([]string, error) {
	vals, err := message.getRawHeader(hdr, trailer)
	if err != nil {
		return nil, err
	}
	return lookupMember(hdr, vals, member)
}

var errHeaderNotFound = fmt.Errorf("header not found")

// Note: no support for Signature headers that straddle header and trailer (which is probably illegal HTTP)
func getDictHeader(headers http.Header, hdr string, member string) ([]string, error) {
	if headers == nil {
		return nil, errHeaderNotFound
	}
	normalized := normalizeHeaderNames(headers)
	vals, found := normalized[hdr]
	if !found {
		return nil, errHeaderNotFound
	}
	return lookupMember(hdr, vals, member)
}

func lookupMember(hdr string, vals []string, member string) ([]string, error) {
	dict, err := httpsfv.UnmarshalDictionary(vals)
	if err != nil {
		return nil, fmt.Errorf("cannot parse dictionary for %s: %w", hdr, err)
	}
	v, found := dict.Get(member)
	if !found {
		return nil, fmt.Errorf("cannot find member %s of dictionary %s", member, hdr)
	}
	switch v := v.(type) { // fixed per Staticcheck S1034
	case httpsfv.Item:
		vv, err := httpsfv.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("malformed dictionry member %s: %v", hdr, err)
		}
		return []string{vv}, nil
	case httpsfv.InnerList:
		vv, err := httpsfv.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("malformed dictionry member %s: %v", hdr, err)
		}
		return []string{vv}, nil
	default:
		return nil, fmt.Errorf("unexpected dictionary value")
	}
}

// quotedString returns s ready to be quoted per quoted-string in RFC 7230.
// Credit: https://stackoverflow.com/a/68154993/955670
func quotedString(s string) (string, error) {
	var result strings.Builder
	result.Grow(len(s)) // optimize for case where no \ are added.

	for i := 0; i < len(s); i++ {
		b := s[i]
		if (b < ' ' && b != '\t') || b == 0x7f {
			return "", fmt.Errorf("invalid byte %0x", b)
		}
		if b == '\\' || b == '"' {
			result.WriteByte('\\')
		}
		result.WriteByte(b)
	}
	return result.String(), nil
}

func generateSigParams(config *SignConfig, alg string, foreignSigner interface{}, fields Fields) (string, error) {
	p := httpsfv.NewParams()
	var createdTime int64
	if config.fakeCreated != 0 {
		createdTime = config.fakeCreated
	} else {
		createdTime = time.Now().Unix()
	}
	if config.signCreated {
		p.Add("created", createdTime)
	}
	if config.expires != 0 {
		p.Add("expires", config.expires)
	}
	if config.expiresAfter != 0 {
		if config.expires != 0 {
			return "", fmt.Errorf("cannot use both expires and expiresAfter")
		}
		p.Add("expires", config.expiresAfter+createdTime)
	}
	if config.nonce != "" {
		qNonce, err := quotedString(config.nonce)
		if err != nil {
			return "", fmt.Errorf("malformed nonce: %w", err)
		}
		p.Add("nonce", qNonce)
	}
	if config.signAlg {
		if foreignSigner != nil {
			return "", fmt.Errorf("cannot use the alg parameter with a JWS signer")
		}
		p.Add("alg", alg)
	}
	if config.tag != "" {
		qContext, err := quotedString(config.tag)
		if err != nil {
			return "", fmt.Errorf("malformed tag: %w", err)
		}
		p.Add("tag", qContext)
	}
	if config.keyID != nil {
		if *config.keyID == "" {
			return "", fmt.Errorf("key ID must not be an empty string")
		}
		p.Add("keyid", *config.keyID)
	}
	seen := map[string]bool{}
	for _, cp := range config.customParams {
		if reservedSigParams[cp.name] {
			return "", fmt.Errorf("custom param name %q conflicts with reserved parameter", cp.name)
		}
		if seen[cp.name] {
			return "", fmt.Errorf("duplicate custom param name %q", cp.name)
		}
		seen[cp.name] = true
		switch v := cp.value.(type) {
		case int64:
			p.Add(cp.name, v)
		case string:
			p.Add(cp.name, v)
		case bool:
			p.Add(cp.name, v)
		case []byte:
			p.Add(cp.name, v)
		default:
			return "", fmt.Errorf("custom param %q: value must be int64, string, bool, or []byte", cp.name)
		}
	}
	s, err := fields.asSignatureInput(p)
	if err != nil && errors.Is(err, httpsfv.ErrInvalidKeyFormat) {
		return "", fmt.Errorf("invalid custom signature parameter name (RFC 8941 key syntax): %w", err)
	}
	return s, err
}

// SignRequest signs an HTTP request. Returns the Signature-Input and the Signature header values.
func SignRequest(signatureName string, signer Signer, req *http.Request) (signatureInput, signature string, err error) {
	signatureInput, signature, signatureBase, err := signRequestDebug(signatureName, signer, req)
	_ = signatureBase
	return
}

// Same as SignRequest, but also returns the raw signature input string
func signRequestDebug(signatureName string, signer Signer, req *http.Request) (signatureInput, signature, signatureBase string, err error) {
	if req == nil {
		return "", "", "", fmt.Errorf("nil request")
	}
	if signatureName == "" {
		return "", "", "", fmt.Errorf("empty signature name")
	}
	if signer.config == nil {
		return "", "", "", fmt.Errorf("nil signer config")
	}
	withTrailers, err := signer.fields.hasTrailerFields(false)
	if err != nil {
		return "", "", "", err
	}
	parsedMessage, err := parseRequest(req, withTrailers, signer.config.maxBodySize, resolvedScheme(signer.config.schemeFromRequest, req))
	if err != nil {
		return "", "", "", err
	}
	return signMessage(*signer.config, signatureName, signer, parsedMessage, nil, signer.fields)
}

// SignResponse signs an HTTP response. Returns the Signature-Input and the Signature header values.
// The req parameter (optional) is the associated request.
func SignResponse(signatureName string, signer Signer, res *http.Response, req *http.Request) (signatureInput, signature string, err error) {
	signatureInput, signature, signatureBase, err := signResponseDebug(signatureName, signer, res, req)
	_ = signatureBase
	return
}

func signResponseDebug(signatureName string, signer Signer, res *http.Response, req *http.Request) (signatureInput, signature, signatureBase string, err error) {
	if res == nil {
		return "", "", "", fmt.Errorf("nil response")
	}
	if signatureName == "" {
		return "", "", "", fmt.Errorf("empty signature name")
	}
	if signer.config == nil {
		return "", "", "", fmt.Errorf("nil signer config")
	}
	resWithTrailers, err := signer.fields.hasTrailerFields(false)
	if err != nil {
		return "", "", "", err
	}
	parsedRes, err := parseResponse(res, resWithTrailers, signer.config.maxBodySize)
	if err != nil {
		return "", "", "", err
	}
	var parsedReq *parsedMessage
	if req != nil {
		reqWithTrailers, err := signer.fields.hasTrailerFields(true)
		if err != nil {
			return "", "", "", err
		}
		parsedReq, err = parseRequest(req, reqWithTrailers, signer.config.maxBodySize, resolvedScheme(signer.config.schemeFromRequest, req))
		if err != nil {
			return "", "", "", err
		}
	} else {
		hasAssoc, err := signer.fields.hasAssociatedRequestFields()
		if err != nil {
			return "", "", "", err
		}
		if hasAssoc {
			return "", "", "", fmt.Errorf("nil request")
		}
	}
	return signMessage(*signer.config, signatureName, signer, parsedRes, parsedReq, signer.fields)
}

// VerifyRequest verifies a signed HTTP request. Returns an error if verification failed for any reason, otherwise nil.
// The signature covers the listed components, not the message body. If Content-Digest is covered,
// validate it against the body with [ValidateContentDigestHeader]; this function does not.
func VerifyRequest(signatureName string, verifier Verifier, req *http.Request) error {
	_, err := verifyRequestDebug(signatureName, verifier, req)
	return err
}

func verifyRequestDebug(signatureName string, verifier Verifier, req *http.Request) (signatureBase string, err error) {
	if verifier.config == nil {
		return "", fmt.Errorf("nil verifier config")
	}
	config := NewMessageConfig().WithRequest(req)
	if s := resolvedScheme(verifier.config.schemeFromRequest, req); s != "" {
		config = config.WithScheme(s)
	}
	msg, err := NewMessage(config)
	if err != nil {
		return "", err
	}
	signatureBase, _, err = verifyDebug(signatureName, verifier, msg)
	return
}

// ErrSignatureNotInHeaders means Signature / Signature-Input are absent from headers.
// Use *DetailsWithTrailers or Verify*.
var ErrSignatureNotInHeaders = errors.New("signature not in headers: use RequestDetailsWithTrailers, ResponseDetailsWithTrailers, or Verify*")

// ErrTrailersRequireMaxBodySize means withTrailers was true on *SignatureNames.
// Use *SignatureNamesWithTrailers with maxBodySize > 0.
var ErrTrailersRequireMaxBodySize = errors.New("withTrailers requires RequestSignatureNamesWithTrailers or ResponseSignatureNamesWithTrailers with maxBodySize > 0")

// ErrMaxBodySizeRequired means a body read needed a positive maxBodySize.
// Zero is not unlimited on *DetailsWithTrailers, *SignatureNamesWithTrailers,
// or WrapHandler/Client Content-Digest checks that must read trailers.
var ErrMaxBodySizeRequired = errors.New("maxBodySize must be greater than 0")

// messageDetailsForPreCheck: headers first; trailers only if maxBodySize > 0.
// Missing signature → nil details (Verify* decides). Oversize body → error.
func messageDetailsForPreCheck(
	fromHeaders func() (*MessageDetails, error),
	fromTrailers func(maxBodySize int64) (*MessageDetails, error),
	maxBodySize int64,
) (*MessageDetails, error) {
	details, err := fromHeaders()
	if err == nil {
		return details, nil
	}
	if !errors.Is(err, ErrSignatureNotInHeaders) {
		return nil, err
	}
	if maxBodySize <= 0 {
		return nil, nil
	}
	details, err = fromTrailers(maxBodySize)
	if err == nil {
		return details, nil
	}
	if errors.Is(err, ErrSignatureNotInHeaders) {
		return nil, nil
	}
	return nil, err
}

// RequestDetails returns metadata for signatureName from request headers only.
// No body or trailer read; no crypto verify. Missing headers → ErrSignatureNotInHeaders.
func RequestDetails(signatureName string, req *http.Request) (*MessageDetails, error) {
	if req == nil {
		return nil, fmt.Errorf("nil request")
	}
	return messageDetailsFromHeaders(signatureName, req.Header)
}

// RequestDetailsWithTrailers is RequestDetails with a trailer fallback.
// Requires maxBodySize > 0; caps the body read. Skips the body if the signature is in headers.
func RequestDetailsWithTrailers(signatureName string, req *http.Request, maxBodySize int64) (*MessageDetails, error) {
	if req == nil {
		return nil, fmt.Errorf("nil request")
	}
	return messageDetailsWithTrailers(signatureName, req.Header, req.Trailer, &req.Body, maxBodySize)
}

func verifyDebug(signatureName string, verifier Verifier, message *Message) (string, *psiSignature, error) {
	if message == nil {
		return "", nil, fmt.Errorf("nil message")
	}
	if signatureName == "" {
		return "", nil, fmt.Errorf("empty signature name")
	}
	if verifier.config == nil {
		return "", nil, fmt.Errorf("nil verifier config")
	}

	withTrailers, wantSigRaw, psiSig, err := extractSignatureFields(
		signatureName, &verifier, message.headers, message.trailers, message.body, verifier.config.maxBodySize)
	if err != nil {
		return "", nil, err
	}

	var parsedMsg *parsedMessage
	var parsedAssoc *parsedMessage

	// Parse the main message
	parsedMsg, err = parseMessage(message, withTrailers, verifier.config.maxBodySize)
	if err != nil {
		return "", nil, err
	}

	// If there's an associated request, parse that too
	if assocMsg := message.assocReq; assocMsg != nil {
		parsedAssoc, err = parseMessage(assocMsg, false, verifier.config.maxBodySize)
		if err != nil {
			return "", nil, err
		}
	}

	signatureBase, err := verifyMessage(*verifier.config, verifier, parsedMsg, parsedAssoc,
		verifier.fields, wantSigRaw, psiSig)
	if err != nil {
		return "", nil, err
	}

	return signatureBase, psiSig, nil
}

// ResponseDetails returns metadata for signatureName from response headers only.
// No body or trailer read; no crypto verify. Missing headers → ErrSignatureNotInHeaders.
func ResponseDetails(signatureName string, res *http.Response) (*MessageDetails, error) {
	if res == nil {
		return nil, fmt.Errorf("nil response")
	}
	return messageDetailsFromHeaders(signatureName, res.Header)
}

// ResponseDetailsWithTrailers is ResponseDetails with a trailer fallback.
// Requires maxBodySize > 0; caps the body read. Skips the body if the signature is in headers.
func ResponseDetailsWithTrailers(signatureName string, res *http.Response, maxBodySize int64) (*MessageDetails, error) {
	if res == nil {
		return nil, fmt.Errorf("nil response")
	}
	return messageDetailsWithTrailers(signatureName, res.Header, res.Trailer, &res.Body, maxBodySize)
}

func messageDetailsFromHeaders(signatureName string, headers http.Header) (*MessageDetails, error) {
	if signatureName == "" {
		return nil, fmt.Errorf("empty signature name")
	}
	_, psiSig, err := signatureFieldsFromHeaders(headers, signatureName)
	if err != nil {
		if errors.Is(err, errHeaderNotFound) {
			return nil, ErrSignatureNotInHeaders
		}
		return nil, fmt.Errorf("could not extract signature: %w", err)
	}
	return signatureDetails(signatureName, psiSig)
}

func messageDetailsWithTrailers(signatureName string, headers, trailers http.Header, body *io.ReadCloser, maxBodySize int64) (*MessageDetails, error) {
	if signatureName == "" {
		return nil, fmt.Errorf("empty signature name")
	}
	if maxBodySize <= 0 {
		return nil, ErrMaxBodySizeRequired
	}
	_, _, psiSig, err := extractSignatureFields(signatureName, nil, headers, trailers, body, maxBodySize)
	if err != nil {
		if errors.Is(err, errHeaderNotFound) {
			return nil, ErrSignatureNotInHeaders
		}
		return nil, fmt.Errorf("could not extract signature: %w", err)
	}
	return signatureDetails(signatureName, psiSig)
}

// RequestSignatureNames returns signature names in the request (empty if none).
// withTrailers false: headers only. withTrailers true: ErrTrailersRequireMaxBodySize.
func RequestSignatureNames(req *http.Request, withTrailers bool) ([]string, error) {
	if withTrailers {
		return nil, ErrTrailersRequireMaxBodySize
	}
	parsedMessage, err := parseRequest(req, false, 0, "")
	if err != nil {
		return nil, fmt.Errorf("could not parse request: %w", err)
	}
	return messageSignatureNames(parsedMessage, false)
}

// RequestSignatureNamesWithTrailers returns names from headers and trailers.
// Requires maxBodySize > 0; caps the body read.
func RequestSignatureNamesWithTrailers(req *http.Request, maxBodySize int64) ([]string, error) {
	if maxBodySize <= 0 {
		return nil, ErrMaxBodySizeRequired
	}
	parsedMessage, err := parseRequest(req, true, maxBodySize, "")
	if err != nil {
		return nil, fmt.Errorf("could not parse request: %w", err)
	}
	return messageSignatureNames(parsedMessage, true)
}

// ResponseSignatureNames returns signature names in the response (empty if none).
// withTrailers false: headers only. withTrailers true: ErrTrailersRequireMaxBodySize.
func ResponseSignatureNames(res *http.Response, withTrailers bool) ([]string, error) {
	if withTrailers {
		return nil, ErrTrailersRequireMaxBodySize
	}
	parsedMessage, err := parseResponse(res, false, 0)
	if err != nil {
		return nil, fmt.Errorf("could not parse response: %w", err)
	}
	return messageSignatureNames(parsedMessage, false)
}

// ResponseSignatureNamesWithTrailers returns names from headers and trailers.
// Requires maxBodySize > 0; caps the body read.
func ResponseSignatureNamesWithTrailers(res *http.Response, maxBodySize int64) ([]string, error) {
	if maxBodySize <= 0 {
		return nil, ErrMaxBodySizeRequired
	}
	parsedMessage, err := parseResponse(res, true, maxBodySize)
	if err != nil {
		return nil, fmt.Errorf("could not parse response: %w", err)
	}
	return messageSignatureNames(parsedMessage, true)
}

func messageSignatureNames(parsedMessage *parsedMessage, withTrailers bool) ([]string, error) {
	// parsedMessage.headers/trailers use lowercase keys (see httpparse.go), not http.Header canonical form.
	signatureField := parsedMessage.headers["signature"] //nolint:staticcheck // SA1008: lowercase map keys by design
	dict, err := httpsfv.UnmarshalDictionary(signatureField)
	if err != nil {
		return nil, fmt.Errorf("cannot parse signature field: %w", err)
	}
	names := dict.Names()
	if withTrailers {
		signatureField := parsedMessage.trailers["signature"] //nolint:staticcheck // SA1008: lowercase map keys by design
		dict, err := httpsfv.UnmarshalDictionary(signatureField)
		if err != nil {
			return nil, fmt.Errorf("cannot parse signature field in trailers: %w", err)
		}
		names = append(names, dict.Names()...)
	}
	return names, nil
}

func signatureDetails(label string, signature *psiSignature) (details *MessageDetails, err error) {
	var keyID *string
	if keyIDParam, ok := signature.params["keyid"]; ok {
		k, ok := keyIDParam.(string)
		if !ok {
			return nil, fmt.Errorf("malformed \"keyid\" parameter")
		}
		keyID = &k
	}
	var alg string
	algParam, ok := signature.params["alg"] // "alg" is optional
	if ok {
		alg, ok = algParam.(string)
		if !ok {
			return nil, fmt.Errorf("malformed \"alg\" parameter")
		}
	}
	details = &MessageDetails{
		Label:  label,
		KeyID:  keyID,
		Alg:    alg,
		Fields: signature.fields,
	}

	if created, ok := signature.params["created"].(int64); ok {
		t := time.Unix(created, 0)
		details.Created = &t
	}
	if expires, ok := signature.params["expires"].(int64); ok {
		t := time.Unix(expires, 0)
		details.Expires = &t
	}
	if nonce, ok := signature.params["nonce"].(string); ok {
		details.Nonce = &nonce
	}
	if tag, ok := signature.params["tag"].(string); ok {
		details.Tag = &tag
	}

	custom := map[string]interface{}{}
	for name, val := range signature.params {
		if !reservedSigParams[name] {
			custom[name] = val
		}
	}
	if len(custom) > 0 {
		details.CustomParams = custom
	}

	return details, nil
}

// VerifyResponse verifies a signed HTTP response. Returns an error if verification failed for any reason, otherwise nil.
// The signature covers the listed components, not the message body. If Content-Digest is covered,
// validate it against the body with [ValidateContentDigestHeader]; this function does not.
func VerifyResponse(signatureName string, verifier Verifier, res *http.Response, req *http.Request) error {
	_, err := verifyResponseDebug(signatureName, verifier, res, req)
	return err
}

func verifyResponseDebug(signatureName string, verifier Verifier, res *http.Response, req *http.Request) (signatureBase string, err error) {
	if verifier.config == nil {
		return "", fmt.Errorf("nil verifier config")
	}
	config := NewMessageConfig()
	if s := resolvedScheme(verifier.config.schemeFromRequest, req); s != "" {
		config = config.WithScheme(s)
	}
	config = config.WithResponse(res, req)
	msg, err := NewMessage(config)
	if err != nil {
		return "", err
	}
	signatureBase, _, err = verifyDebug(signatureName, verifier, msg)
	return
}

func extractSignatureFields(signatureName string, verifier *Verifier,
	headers http.Header, trailers http.Header, body *io.ReadCloser, maxBodySize int64) (bool, []byte, *psiSignature, error) {
	/*
		Parse trailers if:
		- A trailer field needs to be verified
		- The Signature or Signature-Input headers are not found
		- A trailer field was covered in the signature
	*/
	var needTrailers = false
	if verifier != nil {
		verifierTrailers, err := verifier.fields.hasTrailerFields(false)
		if err != nil {
			return false, nil, nil, err
		}
		needTrailers = needTrailers || verifierTrailers
	}
	sigRaw, parsedSigInput, err := signatureFieldsFromHeaders(headers, signatureName)
	if err != nil {
		if errors.Is(err, errHeaderNotFound) {
			_, err := duplicateBody(body, maxBodySize)
			if err != nil {
				return false, nil, nil, err
			}
			sigRaw, parsedSigInput, err = signatureFieldsFromHeaders(trailers, signatureName)
			if err != nil {
				return false, nil, nil, err
			}
			needTrailers = true
		} else {
			return false, nil, nil, err
		}
	}
	sigTrailers, err := parsedSigInput.fields.hasTrailerFields(false)
	if err != nil {
		return false, nil, nil, err
	}
	needTrailers = needTrailers || sigTrailers
	return needTrailers, sigRaw, parsedSigInput, nil
}

func verifyMessage(config VerifyConfig, verifier Verifier, message, assocMessage *parsedMessage,
	fields Fields, wantSigRaw []byte, psiSig *psiSignature) (string, error) {
	filtered, err := filterOptionalFields(fields, message, assocMessage, verifier.sfTypes)
	if err != nil {
		return "", err
	}
	if !(psiSig.fields.contains(&filtered)) {
		return "", fmt.Errorf("actual signature does not cover all required fields")
	}
	if err := applyVerificationFieldConstraints(psiSig.fields); err != nil {
		return "", err
	}
	err = applyVerificationPolicy(*message, psiSig, config)
	if err != nil {
		return "", err
	}
	signatureBase, err := generateSignatureBase(message, assocMessage, psiSig.fields, psiSig.origSigParams, verifier.sfTypes)
	if err != nil {
		return "", err
	}
	if err := verifySignature(verifier, signatureBase, wantSigRaw); err != nil {
		return "", err
	}
	if err := applyPolicyNonce(psiSig, config); err != nil {
		return "", err
	}
	return signatureBase, nil
}

func signatureFieldsFromHeaders(header http.Header, name string) ([]byte, *psiSignature, error) {
	wsi, err := getDictHeader(header, "signature-input", name)
	if err != nil {
		return nil, nil, err
	}
	if len(wsi) > 1 {
		return nil, nil, fmt.Errorf("multiple \"signature-header\" values for %s", name)
	}
	wantSignatureInput := wsi[0]
	ws, err := getDictHeader(header, "signature", name)
	if err != nil {
		return nil, nil, err
	}
	if len(ws) > 1 {
		return nil, nil, fmt.Errorf("multiple \"signature\" values for %s", name)
	}
	wantSignature := ws[0]
	wantSigRaw, err := parseWantSignature(wantSignature)
	if err != nil {
		return nil, nil, err
	}
	psiSig, err := parseSignatureInput(wantSignatureInput, name)
	if err != nil {
		return nil, nil, err
	}
	return wantSigRaw, psiSig, nil
}

func applyVerificationPolicy(message parsedMessage, psi *psiSignature, config VerifyConfig) error {
	err := applyPolicyCreated(psi, message, config)
	if err != nil {
		return err
	}
	err2 := applyPolicyAlgs(psi, config)
	if err2 != nil {
		return err2
	}
	err3 := applyPolicyContexts(psi, config)
	if err3 != nil {
		return err3
	}
	err4 := applyPolicyExpired(psi, config)
	if err4 != nil {
		return err4
	}
	err5 := applyPolicyOthers(psi, config)
	if err5 != nil {
		return err5
	}
	return nil
}

func applyPolicyNonce(psi *psiSignature, config VerifyConfig) error {
	if config.nonceValidator == nil {
		return nil
	}
	nonceParam, ok := psi.params["nonce"]
	if !ok {
		return nil
	}
	nonce, ok := nonceParam.(string)
	if !ok {
		return fmt.Errorf("malformed \"nonce\" parameter")
	}
	return config.nonceValidator(nonce)
}

func applyPolicyOthers(psi *psiSignature, config VerifyConfig) error {
	if config.keyID != nil {
		keyidParam, ok := psi.params["keyid"]
		if !ok {
			return fmt.Errorf("missing \"keyid\" parameter")
		}
		keyID, ok := keyidParam.(string)
		if !ok {
			return fmt.Errorf("malformed \"keyid\" parameter")
		}
		if keyID != *config.keyID {
			return fmt.Errorf("wrong keyid \"%s\"", keyID)
		}
	}
	return nil
}

func applyPolicyExpired(psi *psiSignature, config VerifyConfig) error {
	if config.rejectExpired {
		now := time.Now()
		expiresParam, ok := psi.params["expires"]
		if ok {
			expires, ok := expiresParam.(int64)
			if !ok {
				return fmt.Errorf("malformed \"expires\" parameter")
			}
			expiresTime := time.Unix(expires, 0)
			if now.After(expiresTime) {
				return fmt.Errorf("expired signature")
			}
		}
	}
	return nil
}

func applyPolicyAlgs(psi *psiSignature, config VerifyConfig) error {
	if len(config.allowedAlgs) > 0 {
		algParam, ok := psi.params["alg"]
		if !ok {
			return fmt.Errorf("missing \"alg\" parameter")
		}
		alg, ok := algParam.(string)
		if !ok {
			return fmt.Errorf("malformed \"alg\" parameter")
		}
		var algFound = false
		for _, a := range config.allowedAlgs {
			if a == alg {
				algFound = true
			}
		}
		if !algFound {
			return fmt.Errorf("\"alg\" parameter not allowed by policy")
		}
	}
	return nil
}

func applyPolicyContexts(psi *psiSignature, config VerifyConfig) error {
	if len(config.allowedTags) > 0 {
		ctxParam, ok := psi.params["tag"]
		if !ok {
			return fmt.Errorf("missing \"tag\" parameter")
		}
		ctx, ok := ctxParam.(string)
		if !ok {
			return fmt.Errorf("malformed \"tag\" parameter")
		}
		var ctxFound = false
		for _, c := range config.allowedTags {
			if c == ctx {
				ctxFound = true
			}
		}
		if !ctxFound {
			return fmt.Errorf("\"tag\" parameter not allowed by policy")
		}
	}
	return nil
}

func applyPolicyCreated(psi *psiSignature, message parsedMessage, config VerifyConfig) error {
	if !config.verifyCreated && config.dateWithin != 0 {
		return fmt.Errorf("cannot verify Date header if Created parameter is not verified")
	}
	if config.verifyCreated {
		now := time.Now()
		createdParam, ok := psi.params["created"]
		if !ok {
			return fmt.Errorf("missing \"created\" parameter")
		}
		created, ok := createdParam.(int64)
		if !ok {
			return fmt.Errorf("malformed \"created\" parameter")
		}
		createdTime := time.Unix(created, 0)
		if createdTime.After(now.Add(config.notNewerThan)) {
			return fmt.Errorf("message appears to be too new, check for clock skew")
		}
		if createdTime.Add(config.notOlderThan).Before(now) {
			return fmt.Errorf("message is too old, check for replay")
		}

		if config.dateWithin != 0 {
			dateHdr, ok := message.headers["date"] //nolint:staticcheck // SA1008: lowercase map keys by design
			if ok {
				if len(dateHdr) > 1 {
					return fmt.Errorf("multiple Date headers")
				}
				if len(dateHdr) == 0 {
					return fmt.Errorf("empty Date header")
				}
				date, err := http.ParseTime(dateHdr[0])
				if err != nil {
					return fmt.Errorf("cannot parse Date header: %w", err)
				}
				if createdTime.After(date.Add(config.dateWithin)) ||
					date.After(createdTime.Add(config.dateWithin)) {
					return fmt.Errorf("the Date header is not within time window of Created parameter")
				}
			}
		}
	}
	return nil
}

func verifySignature(verifier Verifier, input string, signature []byte) error {
	verified, err := verifier.verify([]byte(input), signature)
	if !verified && (err == nil) {
		err = fmt.Errorf("signature verification failed")
	}
	return err
}

type psiSignature struct {
	signatureName string
	origSigParams string
	fields        Fields
	params        map[string]interface{}
}

func parseSignatureInput(input string, sigName string) (*psiSignature, error) {
	sigs, err := httpsfv.UnmarshalDictionary([]string{sigName + "=" + input}) // yes this is a hack, there is no UnmarshalInnerList
	if err != nil {
		return nil, fmt.Errorf("could not parse Signature-Input as dictionary: %w", err)
	}
	memberForName, _ := sigs.Get(sigName)
	fieldsList, ok := memberForName.(httpsfv.InnerList)
	if !ok {
		return nil, fmt.Errorf("Signature-Input: signature %s does not have an inner list", sigName)
	}
	return psiSignatureFromInnerList(sigName, fieldsList)
}

func psiSignatureFromInnerList(sigName string, fieldsList httpsfv.InnerList) (*psiSignature, error) {
	osp, err := httpsfv.Marshal(fieldsList) // undocumented functionality
	if err != nil {
		return nil, fmt.Errorf("could not marshal inner list: %w", err)
	}
	var f Fields
	for _, ff := range fieldsList.Items {
		f.f = append(f.f, field(ff))
	}
	params := map[string]interface{}{}
	ps := fieldsList.Params
	for _, p := range (*ps).Names() {
		pp, ok := ps.Get(p)
		if !ok {
			return nil, fmt.Errorf("could not read param \"%s\"", p)
		}
		params[p] = pp
	}
	return &psiSignature{sigName, osp, f, params}, nil
}

// signatureDetailsListFromHeaders builds MessageDetails for each Signature-Input member
// in a single SFV pass. Each label must also appear in Signature (RFC 9421). Missing
// Signature / Signature-Input yields an empty list (same spirit as RequestSignatureNames).
func signatureDetailsListFromHeaders(headers http.Header) ([]*MessageDetails, error) {
	if headers == nil {
		return nil, nil
	}
	normalized := normalizeHeaderNames(headers)
	siVals := normalized["signature-input"] //nolint:staticcheck // SA1008: lowercase map keys by design
	sigVals := normalized["signature"]     //nolint:staticcheck // SA1008: lowercase map keys by design
	if len(siVals) == 0 || len(sigVals) == 0 {
		return nil, nil
	}
	siDict, err := httpsfv.UnmarshalDictionary(siVals)
	if err != nil {
		return nil, fmt.Errorf("cannot parse Signature-Input: %w", err)
	}
	sigDict, err := httpsfv.UnmarshalDictionary(sigVals)
	if err != nil {
		return nil, fmt.Errorf("cannot parse Signature: %w", err)
	}
	var out []*MessageDetails
	for _, name := range siDict.Names() {
		if _, ok := sigDict.Get(name); !ok {
			return nil, fmt.Errorf("Signature-Input label %q missing from Signature", name)
		}
		member, ok := siDict.Get(name)
		if !ok {
			return nil, fmt.Errorf("cannot read Signature-Input member %q", name)
		}
		inner, ok := member.(httpsfv.InnerList)
		if !ok {
			return nil, fmt.Errorf("Signature-Input: signature %s does not have an inner list", name)
		}
		psi, err := psiSignatureFromInnerList(name, inner)
		if err != nil {
			return nil, err
		}
		details, err := signatureDetails(name, psi)
		if err != nil {
			return nil, err
		}
		out = append(out, details)
	}
	return out, nil
}

func parseWantSignature(wantSignature string) ([]byte, error) {
	wantSigItem, err := httpsfv.UnmarshalItem([]string{wantSignature})
	if err != nil {
		return nil, fmt.Errorf("unexpected value in signature field: %s", err)
	}
	wantSigRaw, ok := wantSigItem.Value.([]byte)
	if !ok {
		return nil, fmt.Errorf("could not parse raw signature")
	}
	return wantSigRaw, nil
}
