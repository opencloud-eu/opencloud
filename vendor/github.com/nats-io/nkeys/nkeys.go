// Copyright 2018-2026 The NATS Authors
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package nkeys is a public-key signature system supporting post-quantum ML-DSA (FIPS 204)
// and Ed25519 keys, simplifying keys and seeds and performing signing and verification.
// It also supports authenticated encryption via post-quantum X-Wing + ML-DSA-44 (xkv2)
// and classical X25519 (xkv1) curve keys.
package nkeys

import (
	"bytes"
	"io"
	"strings"
)

// Version is our current version
const Version = "0.5.1"

// FIPS 204 ML-DSA domain-separation context strings used across the NATS ecosystem.
// Using distinct contexts prevents signing-oracle and cross-protocol signature reuse
// between challenge-response authentication, xkv2, and empty-context signatures (RFC 9964 JWTs and applications).
const (
	// MaxContextLength is the maximum FIPS 204 ML-DSA context length in bytes.
	MaxContextLength = 255
	// ContextClientAuthNonceV1 is the ML-DSA context for NATS client CONNECT nonce challenges.
	ContextClientAuthNonceV1 = "NATS client auth nonce v1"
	// ContextLeafAuthNonceV1 is the ML-DSA context for NATS leafnode CONNECT nonce challenges.
	ContextLeafAuthNonceV1 = "NATS leaf auth nonce v1"
	// ContextProxyAuthNonceV1 is the ML-DSA context for NATS trusted proxy CONNECT nonce challenges.
	ContextProxyAuthNonceV1 = "NATS proxy auth nonce v1"
)

// KeyPair provides the central interface to nkeys.
type KeyPair interface {
	Seed() ([]byte, error)
	PublicKey() (string, error)
	// ID returns the canonical short identifier for this key pair.
	// For Ed25519/X25519 keys this equals PublicKey(); for post-quantum keys it is the hashed ID.
	ID() (string, error)
	// Algorithm returns the cryptographic algorithm of this key pair.
	Algorithm() Alg
	PrivateKey() ([]byte, error)
	// Sign is only supported on Non CurveKeyPairs
	Sign(input []byte) ([]byte, error)
	// SignWithContext signs input under an explicit FIPS 204 context string (0..255 bytes).
	// An empty context is equivalent to Sign. Non-empty contexts are supported only on ML-DSA
	// keys and return ErrContextNotSupported on Ed25519 keys.
	SignWithContext(input []byte, context string) ([]byte, error)
	// Verify is only supported on Non CurveKeyPairs
	Verify(input []byte, sig []byte) error
	// VerifyWithContext verifies sig over input under an explicit FIPS 204 context string (0..255 bytes).
	// An empty context is equivalent to Verify. Non-empty contexts are supported only on ML-DSA
	// keys and return ErrContextNotSupported on Ed25519 keys.
	VerifyWithContext(input []byte, sig []byte, context string) error
	// Wipe clears owned secret buffers (best effort; expanded standard-library keys are
	// released for GC) and invalidates the KeyPair. Callers must finish all other operations
	// on this KeyPair before calling Wipe.
	Wipe()
	// Seal is only supported on CurveKeyPair
	Seal(input []byte, recipient string) ([]byte, error)
	// SealWithRand is only supported on CurveKeyPair.
	// Custom entropy readers are not supported for AlgXWingMLDSA44 (xkv2).
	SealWithRand(input []byte, recipient string, rr io.Reader) ([]byte, error)
	// Open is only supported on CurveKey
	Open(input []byte, sender string) ([]byte, error)
}

// CreateUser will create a User typed KeyPair (defaults to Ed25519).
func CreateUser() (KeyPair, error) {
	return CreatePair(PrefixByteUser)
}

// CreateAccount will create an Account typed KeyPair (defaults to Ed25519).
func CreateAccount() (KeyPair, error) {
	return CreatePair(PrefixByteAccount)
}

// CreateServer will create a Server typed KeyPair (defaults to Ed25519).
func CreateServer() (KeyPair, error) {
	return CreatePair(PrefixByteServer)
}

// CreateCluster will create a Cluster typed KeyPair (defaults to Ed25519).
func CreateCluster() (KeyPair, error) {
	return CreatePair(PrefixByteCluster)
}

// CreateOperator will create an Operator typed KeyPair (defaults to Ed25519).
func CreateOperator() (KeyPair, error) {
	return CreatePair(PrefixByteOperator)
}

// FromPublicKey will create a KeyPair capable of verifying signatures from a full encoded public key.
// Leading and trailing whitespace is trimmed to support file/environment inputs; embedded whitespace
// is rejected. Passing a post-quantum hash ID returns ErrKeyIDNotPublicKey.
func FromPublicKey(public string) (KeyPair, error) {
	prefix, alg, key, mldsaPub, _, err := decodePublicKey(strings.TrimSpace(public))
	if err != nil {
		return nil, err
	}
	return &pub{pre: prefix, alg: alg, pub: key, mldsaPub: mldsaPub}, nil
}

// FromSeed will create a KeyPair from an encoded signing or curve seed.
// Leading and trailing whitespace is trimmed to support file/environment inputs; embedded whitespace
// is rejected.
func FromSeed(seed []byte) (KeyPair, error) {
	trimmed := bytes.TrimSpace(seed)
	prefix, alg, raw, err := DecodeSeedWithAlg(trimmed)
	if err != nil {
		return nil, err
	}
	defer clear(raw)

	if prefix == PrefixByteCurve {
		return FromCurveSeed(trimmed)
	}
	cp := append([]byte(nil), trimmed...)
	pair, err := newKP(prefix, alg, raw, cp)
	if err != nil {
		return nil, err
	}
	return pair, nil
}

// FromRawSeed will create a classical KeyPair (Ed25519 for signing prefixes, X25519 for
// PrefixByteCurve) from the raw 32-byte seed. Use FromRawSeedWithAlg for post-quantum keys.
func FromRawSeed(prefix PrefixByte, rawSeed []byte) (KeyPair, error) {
	alg := AlgEd25519
	if prefix == PrefixByteCurve {
		alg = AlgX25519
	}
	return FromRawSeedWithAlg(prefix, alg, rawSeed)
}

// FromRawSeedWithAlg will create a KeyPair from the raw 32-byte seed for a given role prefix
// and algorithm.
//
// NOTE: The *WithAlg functions are temporary for v0.5.x backward compatibility and will most
// likely change (consolidating into the primary functions) in v1.0.0.
func FromRawSeedWithAlg(prefix PrefixByte, alg Alg, rawSeed []byte) (KeyPair, error) {
	seed, err := EncodeSeedWithAlg(prefix, alg, rawSeed)
	if err != nil {
		return nil, err
	}
	if prefix == PrefixByteCurve {
		defer clear(seed)
		return FromCurveSeed(seed)
	}
	pair, err := newKP(prefix, alg, rawSeed, seed)
	if err != nil {
		return nil, err
	}
	return pair, nil
}
