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

package nkeys

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"io"
)

// A KeyPair from a public key capable of verifying only.
type pub struct {
	pre      PrefixByte
	alg      Alg
	pub      []byte
	mldsaPub *mldsa.PublicKey
}

// Algorithm returns the cryptographic algorithm of this public key.
func (p *pub) Algorithm() Alg {
	return p.alg
}

// PublicKey will return the encoded public key associated with the KeyPair.
func (p *pub) PublicKey() (string, error) {
	pk, err := EncodeWithAlg(p.pre, p.alg, p.pub)
	if err != nil {
		return "", err
	}
	return string(pk), nil
}

// ID returns the canonical short identifier for this public key.
func (p *pub) ID() (string, error) {
	if p.alg == AlgEd25519 || p.alg == AlgX25519 {
		return p.PublicKey()
	}
	return encodePQID(p.pre, p.alg, p.pub)
}

// Seed will return an error since this is not available for public key only KeyPairs.
func (p *pub) Seed() ([]byte, error) {
	return nil, ErrPublicKeyOnly
}

// PrivateKey will return an error since this is not available for public key only KeyPairs.
func (p *pub) PrivateKey() ([]byte, error) {
	return nil, ErrPublicKeyOnly
}

// Sign will return an error since this is not available for public key only KeyPairs.
func (p *pub) Sign(input []byte) ([]byte, error) {
	return nil, ErrCannotSign
}

// SignWithContext will return an error since this is not available for public key only KeyPairs.
func (p *pub) SignWithContext(input []byte, context string) ([]byte, error) {
	return nil, ErrCannotSign
}

// Verify will verify the input against a signature utilizing the public key.
func (p *pub) Verify(input []byte, sig []byte) error {
	return p.VerifyWithContext(input, sig, "")
}

// VerifyWithContext verifies the input against a signature under an explicit
// FIPS 204 context string (up to 255 bytes). Non-empty contexts are supported
// only on ML-DSA keys and return ErrContextNotSupported on Ed25519 keys.
func (p *pub) VerifyWithContext(input []byte, sig []byte, context string) error {
	if p.pre == PrefixByteCurve {
		return ErrInvalidCurveKeyOperation
	}
	if len(context) > MaxContextLength {
		return ErrInvalidContext
	}
	if p.alg == AlgEd25519 {
		if context != "" {
			return ErrContextNotSupported
		}
		if len(p.pub) != ed25519.PublicKeySize {
			return ErrInvalidPublicKey
		}
		if !ed25519.Verify(ed25519.PublicKey(p.pub), input, sig) {
			return ErrInvalidSignature
		}
		return nil
	}
	if p.alg.isMLDSA() {
		if p.mldsaPub == nil {
			return ErrInvalidPublicKey
		}
		var opts *mldsa.Options
		if context != "" {
			opts = &mldsa.Options{Context: context}
		}
		if err := mldsa.Verify(p.mldsaPub, input, sig, opts); err != nil {
			return ErrInvalidSignature
		}
		return nil
	}
	return ErrInvalidAlgorithm
}

// Wipe clears the public key buffer and invalidates the KeyPair.
func (p *pub) Wipe() {
	p.pre = '0'
	p.alg = AlgUnknown
	p.mldsaPub = nil
	clear(p.pub)
}

func (p *pub) Seal(input []byte, recipient string) ([]byte, error) {
	if p.pre == PrefixByteCurve {
		return nil, ErrCannotSeal
	}
	return nil, ErrInvalidNKeyOperation
}

func (p *pub) SealWithRand(input []byte, _recipient string, rr io.Reader) ([]byte, error) {
	if p.pre == PrefixByteCurve {
		return nil, ErrCannotSeal
	}
	return nil, ErrInvalidNKeyOperation
}

func (p *pub) Open(input []byte, sender string) ([]byte, error) {
	if p.pre == PrefixByteCurve {
		return nil, ErrCannotOpen
	}
	return nil, ErrInvalidNKeyOperation
}
