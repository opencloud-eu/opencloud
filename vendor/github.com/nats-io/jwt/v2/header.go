/*
 * Copyright 2018-2019 The NATS Authors
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package jwt

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/nats-io/nkeys"
)

const (
	// Version is semantic version.
	Version = "2.9.1"

	// TokenTypeJwt is the JWT token type supported JWT tokens
	// encoded and decoded by this library
	// from RFC7519 5.1 "typ":
	// it is RECOMMENDED that "JWT" always be spelled using uppercase characters for compatibility
	TokenTypeJwt = "JWT"

	// AlgorithmNkeyOld is the legacy Ed25519 algorithm identifier (decode-only; accepted on v1 and v2 tokens).
	AlgorithmNkeyOld = "ed25519"
	// AlgorithmNkey is the v2 Ed25519 algorithm identifier.
	AlgorithmNkey = AlgorithmNkeyOld + "-nkey"

	// RFC 9964 standard JOSE algorithm identifiers for ML-DSA (exact-case).
	AlgorithmMLDSA44 = "ML-DSA-44"
	AlgorithmMLDSA65 = "ML-DSA-65"
	AlgorithmMLDSA87 = "ML-DSA-87"
)

var (
	// ErrIssuerKeyRequired is returned by Decode* when a post-quantum JWT cannot
	// be self-verified and requires its parent issuer's public key.
	ErrIssuerKeyRequired = errors.New("jwt: issuer public key required")
	// ErrUnknownIssuer is returned when a supplied KeyResolver reports that the
	// token's issuer ID is unknown. It wraps alongside ErrIssuerKeyRequired.
	ErrUnknownIssuer = errors.New("jwt: unknown issuer")
	// ErrAlgorithmMismatch is returned when the JOSE header algorithm, issuer ID
	// algorithm, and verifying key algorithm do not match.
	ErrAlgorithmMismatch = errors.New("jwt: token algorithm does not match key")
	// ErrAlgorithmNotAllowed is returned when a token's algorithm is rejected by
	// the configured allowlist policy.
	ErrAlgorithmNotAllowed = errors.New("jwt: algorithm not allowed")
)

// jwtAlgorithm describes a JOSE algorithm name this library knows.
type jwtAlgorithm struct {
	header  string
	nkey    nkeys.Alg
	sigLen  int
	signing bool // emitted when encoding
}

// jwtAlgorithms in AllowedAlgorithms order.
var jwtAlgorithms = []jwtAlgorithm{
	{AlgorithmMLDSA44, nkeys.AlgMLDSA44, 2420, true},
	{AlgorithmMLDSA65, nkeys.AlgMLDSA65, 3309, true},
	{AlgorithmMLDSA87, nkeys.AlgMLDSA87, 4627, true},
	{AlgorithmNkey, nkeys.AlgEd25519, 64, true},
	{AlgorithmNkeyOld, nkeys.AlgEd25519, 64, false},
}

// lookupAlgorithm finds a JOSE algorithm name. ML-DSA names match exact case
// (RFC 9964); Ed25519 names match case-insensitively.
func lookupAlgorithm(alg string) (jwtAlgorithm, bool) {
	for _, a := range jwtAlgorithms {
		if a.header == alg || (!a.nkey.IsPostQuantum() && strings.EqualFold(a.header, alg)) {
			return a, true
		}
	}
	return jwtAlgorithm{}, false
}

// AllowedAlgorithms returns a fresh copy of all JOSE algorithm names accepted
// by this library for decoding and verification.
func AllowedAlgorithms() []string {
	algs := make([]string, 0, len(jwtAlgorithms))
	for _, a := range jwtAlgorithms {
		algs = append(algs, a.header)
	}
	return algs
}

// SigningAlgorithms returns a fresh copy of all JOSE algorithm names emitted
// when encoding v2 JWTs.
func SigningAlgorithms() []string {
	var algs []string
	for _, a := range jwtAlgorithms {
		if a.signing {
			algs = append(algs, a.header)
		}
	}
	return algs
}

// IsAllowedAlgorithm reports whether alg is an allowed JOSE algorithm name.
// ML-DSA algorithms require exact case per RFC 9964; legacy Ed25519 names are
// matched case-insensitively for backward compatibility.
func IsAllowedAlgorithm(alg string) bool {
	_, ok := lookupAlgorithm(alg)
	return ok
}

func isPostQuantumAlgorithm(alg string) bool {
	a, ok := lookupAlgorithm(alg)
	return ok && a.nkey.IsPostQuantum()
}

func headerAlgForNKeyAlg(alg nkeys.Alg) (string, error) {
	for _, a := range jwtAlgorithms {
		if a.signing && a.nkey == alg {
			return a.header, nil
		}
	}
	return "", fmt.Errorf("unsupported signing key algorithm %q", alg)
}

// Header is a JWT Jose Header
type Header struct {
	Type      string `json:"typ"`
	Algorithm string `json:"alg"`
}

// Parses a header JWT token
func parseHeaders(s string) (*Header, error) {
	h, err := decodeString(s)
	if err != nil {
		return nil, err
	}
	// Reject unsupported RFC 7515 §4.1.11 critical header extensions and RFC 7797 b64=false.
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(h, &raw); err != nil {
		return nil, err
	}
	if _, hasCrit := raw["crit"]; hasCrit {
		return nil, errors.New("jwt: critical header parameter \"crit\" is not supported")
	}
	if b64Raw, hasB64 := raw["b64"]; hasB64 {
		var b64Val bool
		if err := json.Unmarshal(b64Raw, &b64Val); err != nil || !b64Val {
			return nil, errors.New("jwt: unencoded payload option \"b64\" is not supported")
		}
	}

	// Extract exact-case registered header keys ("typ", "alg") so case-variant
	// member names (e.g. "ALG", "TYP") cannot be interpreted inconsistently.
	header := Header{}
	if rawTyp, ok := raw["typ"]; ok {
		if err := json.Unmarshal(rawTyp, &header.Type); err != nil {
			return nil, err
		}
	}
	if rawAlg, ok := raw["alg"]; ok {
		if err := json.Unmarshal(rawAlg, &header.Algorithm); err != nil {
			return nil, err
		}
	}

	if err := header.Valid(); err != nil {
		return nil, err
	}
	if isPostQuantumAlgorithm(header.Algorithm) {
		if _, err := decodeStringStrict(s); err != nil {
			return nil, fmt.Errorf("jwt: non-canonical header encoding: %w", err)
		}
	}
	return &header, nil
}

// Valid validates the Header. It returns nil if the Header is
// a JWT header, and the algorithm used is in AllowedAlgorithms().
func (h *Header) Valid() error {
	if TokenTypeJwt != strings.ToUpper(h.Type) {
		return fmt.Errorf("not supported type %q", h.Type)
	}

	if !IsAllowedAlgorithm(h.Algorithm) {
		return fmt.Errorf("unexpected %q algorithm", h.Algorithm)
	}
	return nil
}
