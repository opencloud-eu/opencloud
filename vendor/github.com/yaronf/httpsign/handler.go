package httpsign

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// WrapHandler optionally verifies the request and signs the response.
// Signing buffers the full response in memory (not for large/streaming responses).
// Set HandlerConfig and Verifier SetMaxBodySize in production; see those methods.
// With default computeDigest, HandlerConfig max 0 refuses covered trailer Content-Digest
// and requests whose signature fields are not in headers.
// Side effects when signing: Signature, Signature-Input, and Content-Digest if covered.
// Content-Type is signed only if the handler sets it (unlike net/http).
func WrapHandler(h http.Handler, config HandlerConfig) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if config.fetchVerifier != nil {
			err := verifyServerRequest(r, config)
			if err != nil {
				config.reqNotVerified(w, r, config.logger, err)
				return
			}
		}
		wrapped := newWrappedResponseWriter(w, r, config)
		h.ServeHTTP(wrapped, r)
		if wrapped.bodyOverflow {
			sigFailed(wrapped.ResponseWriter, r, config.logger, errResponseBodyExceedsMaxSize)
			return
		}
		if config.fetchSigner != nil {
			err := signServerResponse(wrapped, r, config)
			if err != nil {
				sigFailed(wrapped.ResponseWriter, r, config.logger, err)
				return
			}
		}
		err := finalizeResponseBody(wrapped)
		if err != nil {
			sigFailed(wrapped.ResponseWriter, r, config.logger, err)
			return
		}
	})
}

var errResponseBodyExceedsMaxSize = fmt.Errorf("response body exceeds maximum size")

// This error case is not optional, as it's always a server bug
func sigFailed(w http.ResponseWriter, _ *http.Request, logger *log.Logger, err error) {
	w.WriteHeader(http.StatusInternalServerError)
	if logger != nil { // sanitize error string, just in case
		escapedErr := err.Error()
		escapedErr = strings.ReplaceAll(escapedErr, "\n", "")
		escapedErr = strings.ReplaceAll(escapedErr, "\r", "")
		logger.Printf("Failed to sign response: %v\n", escapedErr)
	}
	_, _ = fmt.Fprintln(w, "Failed to sign response.") // For security reasons, error is not printed
}

func finalizeResponseBody(wrapped *wrappedResponseWriter) error {
	wrapped.ResponseWriter.WriteHeader(wrapped.status)
	if wrapped.body != nil {
		_, err := wrapped.ResponseWriter.Write(wrapped.body.Bytes())
		return err
	}
	return nil
}

func signServerResponse(wrapped *wrappedResponseWriter, r *http.Request, config HandlerConfig) error {
	if wrapped.Header().Get("Date") == "" {
		wrapped.Header().Set("Date", time.Now().UTC().Format(http.TimeFormat))
	}

	response := http.Response{
		Status:           strconv.Itoa(wrapped.status),
		StatusCode:       wrapped.status,
		Proto:            r.Proto,
		ProtoMajor:       r.ProtoMajor,
		ProtoMinor:       r.ProtoMinor,
		Header:           wrapped.Header(),
		Body:             nil, // Not required for the signature
		ContentLength:    0,
		TransferEncoding: nil,
		Close:            false,
		Uncompressed:     false,
		Trailer:          nil,
		Request:          r,
		TLS:              nil,
	}
	if config.fetchSigner == nil {
		return fmt.Errorf("could not fetch a Signer")
	}
	sigName, signer := config.fetchSigner(response, r)
	if signer == nil {
		return fmt.Errorf("could not fetch a Signer, check key ID")
	}

	if config.computeDigest && wrapped.body != nil && wrapped.Header().Get("Content-Digest") == "" {
		inHeader, _, err := signer.fields.componentCoverage("Content-Digest")
		if err != nil {
			return err
		}
		if inHeader {
			closer := io.NopCloser(bytes.NewReader(wrapped.body.Bytes()))
			digest, err := GenerateContentDigestHeader(&closer, config.digestSchemesSend, NewDigestOptions().SetMaxBodySize(config.maxBodySize))
			if err != nil {
				return err
			}
			wrapped.Header().Add("Content-Digest", digest)
		}
	}

	signatureInput, signature, err := SignResponse(sigName, *signer, &response, r)
	if err != nil {
		return fmt.Errorf("failed to sign the response: %w", err)
	}
	wrapped.Header().Add("Signature-Input", signatureInput)
	wrapped.Header().Add("Signature", signature)
	return nil
}

type wrappedResponseWriter struct {
	http.ResponseWriter
	status       int
	body         *bytes.Buffer
	config       HandlerConfig
	wroteHeader  bool
	r            *http.Request
	bodyOverflow bool
}

func newWrappedResponseWriter(w http.ResponseWriter, r *http.Request, config HandlerConfig) *wrappedResponseWriter {
	return &wrappedResponseWriter{ResponseWriter: w, r: r, config: config}
}

func (w *wrappedResponseWriter) Write(p []byte) (n int, err error) {
	if !w.wroteHeader {
		w.status = http.StatusOK
	}
	w.wroteHeader = true
	if w.body == nil {
		w.body = new(bytes.Buffer)
	}
	if w.config.maxBodySize > 0 && int64(w.body.Len())+int64(len(p)) > w.config.maxBodySize {
		w.bodyOverflow = true
		return 0, errResponseBodyExceedsMaxSize
	}
	return w.body.Write(p)
}

func (w *wrappedResponseWriter) WriteHeader(code int) {
	w.status = code
	w.wroteHeader = true
}

func verifyServerRequest(r *http.Request, config HandlerConfig) error {
	if config.fetchVerifier == nil {
		return fmt.Errorf("could not fetch a Verifier")
	}
	sigName, verifier := config.fetchVerifier(r)
	if verifier == nil {
		return fmt.Errorf("could not fetch a Verifier, check key ID")
	}
	details, err := messageDetailsForPreCheck(
		func() (*MessageDetails, error) { return RequestDetails(sigName, r) },
		func(max int64) (*MessageDetails, error) { return RequestDetailsWithTrailers(sigName, r, max) },
		config.maxBodySize,
	)
	if err != nil {
		return err
	}
	if config.computeDigest {
		if details == nil {
			// Signature fields not in headers and no body bound to peek trailers:
			// signed Content-Digest coverage is unknown, so fail closed.
			if config.maxBodySize <= 0 {
				return fmt.Errorf("Content-Digest validation: %w", ErrMaxBodySizeRequired)
			}
		} else if err := validateContentDigests(&details.Fields, false, r.Header, &r.Trailer, &r.Body,
			config.digestSchemesRecv, config.maxBodySize); err != nil {
			return err
		}
	}
	return VerifyRequest(sigName, *verifier, r)
}
