// Copyright 2026 The NATS Authors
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
	"crypto"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
)

const (
	pemTypePublicKey  = "PUBLIC KEY"
	pemTypePrivateKey = "PRIVATE KEY"
)

func algFromMLDSAParams(params mldsa.Parameters) (Alg, error) {
	switch params {
	case mldsa.MLDSA44():
		return AlgMLDSA44, nil
	case mldsa.MLDSA65():
		return AlgMLDSA65, nil
	case mldsa.MLDSA87():
		return AlgMLDSA87, nil
	default:
		return AlgUnknown, ErrInvalidAlgorithm
	}
}

// CryptoPublicKey returns the standard Go crypto.PublicKey for kp:
// ed25519.PublicKey, *mldsa.PublicKey, or *ecdh.PublicKey (X25519).
func CryptoPublicKey(kp KeyPair) (crypto.PublicKey, error) {
	if kp == nil {
		return nil, ErrInvalidKey
	}
	pubStr, err := kp.PublicKey()
	if err != nil {
		return nil, err
	}
	pre, alg, key, mldsaPub, _, err := decodePublicKey(pubStr)
	if err != nil {
		return nil, err
	}
	if pre == PrefixByteCurve {
		if alg != AlgX25519 {
			return nil, ErrInvalidAlgorithm
		}
		return ecdh.X25519().NewPublicKey(key)
	}
	if alg == AlgEd25519 {
		return ed25519.PublicKey(key), nil
	}
	return mldsaPub, nil
}

// CryptoSigner returns the standard Go crypto.Signer for a signing KeyPair:
// ed25519.PrivateKey or *mldsa.PrivateKey.
// Returned signers have independent lifetimes from kp.Wipe().
func CryptoSigner(kp KeyPair) (crypto.Signer, error) {
	if kp == nil {
		return nil, ErrInvalidKey
	}
	seed, err := kp.Seed()
	if err != nil {
		return nil, err
	}
	defer clear(seed)

	pre, alg, raw, err := DecodeSeedWithAlg(seed)
	if err != nil {
		return nil, err
	}
	defer clear(raw)

	if pre == PrefixByteCurve {
		return nil, ErrInvalidCurveKeyOperation
	}
	if alg == AlgEd25519 {
		return ed25519.NewKeyFromSeed(raw), nil
	}
	params, err := alg.mldsaParams()
	if err != nil {
		return nil, err
	}
	return mldsa.NewPrivateKey(params, raw)
}

// PublicKeyPEM encodes kp's public key in standard RFC 5280 PKIX PEM format
// ("PUBLIC KEY"), compatible with crypto/x509 and OpenSSL.
func PublicKeyPEM(kp KeyPair) ([]byte, error) {
	pub, err := CryptoPublicKey(kp)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{
		Type:  pemTypePublicKey,
		Bytes: der,
	}), nil
}

// PrivateKeyPEM encodes kp's private key in standard RFC 5958 PKCS#8 PEM format
// ("PRIVATE KEY") using the RFC 9881 seed-only representation for ML-DSA keys,
// compatible with crypto/x509 and OpenSSL. Callers should wipe the returned slice when done.
func PrivateKeyPEM(kp KeyPair) ([]byte, error) {
	if kp == nil {
		return nil, ErrInvalidKey
	}
	seed, err := kp.Seed()
	if err != nil {
		return nil, err
	}
	defer clear(seed)

	pre, alg, raw, err := DecodeSeedWithAlg(seed)
	if err != nil {
		return nil, err
	}
	defer clear(raw)

	var priv any
	switch {
	case pre == PrefixByteCurve:
		if alg != AlgX25519 {
			return nil, ErrInvalidAlgorithm
		}
		priv, err = ecdh.X25519().NewPrivateKey(raw)
	case alg == AlgEd25519:
		sk := ed25519.NewKeyFromSeed(raw)
		defer clear(sk)
		priv = sk
	default:
		var params mldsa.Parameters
		params, err = alg.mldsaParams()
		if err == nil {
			priv, err = mldsa.NewPrivateKey(params, raw)
		}
	}
	if err != nil {
		return nil, err
	}

	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	defer clear(der)

	return pem.EncodeToMemory(&pem.Block{
		Type:  pemTypePrivateKey,
		Bytes: der,
	}), nil
}

// FromPublicKeyPEM parses a PKIX PEM ("PUBLIC KEY") for Ed25519, ML-DSA-44/65/87,
// or X25519 and returns a verify-only (or public curve) KeyPair with the given role prefix.
// When crypto/x509 cannot parse the key, the error wraps both ErrInvalidPublicKey and
// x509's error.
func FromPublicKeyPEM(prefix PrefixByte, pemBytes []byte) (KeyPair, error) {
	if err := checkValidPublicPrefixByte(prefix); err != nil {
		return nil, err
	}
	block, _ := pem.Decode(pemBytes)
	if block == nil || block.Type != pemTypePublicKey {
		return nil, ErrInvalidPublicKey
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidPublicKey, err)
	}

	switch key := parsed.(type) {
	case ed25519.PublicKey:
		if prefix == PrefixByteCurve {
			return nil, ErrIncompatibleKey
		}
		enc, err := EncodeWithAlg(prefix, AlgEd25519, key)
		if err != nil {
			return nil, err
		}
		return FromPublicKey(string(enc))
	case *mldsa.PublicKey:
		if prefix == PrefixByteCurve {
			return nil, ErrIncompatibleKey
		}
		alg, err := algFromMLDSAParams(key.Parameters())
		if err != nil {
			return nil, err
		}
		enc, err := EncodeWithAlg(prefix, alg, key.Bytes())
		if err != nil {
			return nil, err
		}
		return FromPublicKey(string(enc))
	case *ecdh.PublicKey:
		if key.Curve() != ecdh.X25519() {
			return nil, ErrInvalidAlgorithm
		}
		if prefix != PrefixByteCurve {
			return nil, ErrIncompatibleKey
		}
		enc, err := EncodeWithAlg(PrefixByteCurve, AlgX25519, key.Bytes())
		if err != nil {
			return nil, err
		}
		return FromPublicKey(string(enc))
	default:
		return nil, ErrInvalidAlgorithm
	}
}

// FromPrivateKeyPEM parses a PKCS#8 PEM ("PRIVATE KEY") for Ed25519, ML-DSA-44/65/87,
// or X25519 and returns a full KeyPair with the given role prefix.
// Note: Go's crypto/x509 accepts RFC 9881 seed-only PKCS#8 ML-DSA private keys and
// rejects expanded-only ones and the "both" form (seed and expanded key), which is
// what OpenSSL's genpkey writes by default. Convert such a key to seed-only with
//
//	openssl pkey -in key.pem -provparam ml-dsa.output_formats=seed-only -out key-seed.pem
//
// When crypto/x509 cannot parse the key, the error wraps both ErrInvalidPrivateKey and
// x509's error, which says why.
func FromPrivateKeyPEM(prefix PrefixByte, pemBytes []byte) (KeyPair, error) {
	if err := checkValidPublicPrefixByte(prefix); err != nil {
		return nil, err
	}
	block, _ := pem.Decode(pemBytes)
	if block == nil || block.Type != pemTypePrivateKey {
		return nil, ErrInvalidPrivateKey
	}
	defer clear(block.Bytes)

	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidPrivateKey, err)
	}

	switch key := parsed.(type) {
	case ed25519.PrivateKey:
		defer clear(key)
		if prefix == PrefixByteCurve {
			return nil, ErrIncompatibleKey
		}
		raw := key.Seed()
		defer clear(raw)
		return FromRawSeedWithAlg(prefix, AlgEd25519, raw)
	case *mldsa.PrivateKey:
		if prefix == PrefixByteCurve {
			return nil, ErrIncompatibleKey
		}
		alg, err := algFromMLDSAParams(key.PublicKey().Parameters())
		if err != nil {
			return nil, err
		}
		raw := key.Bytes()
		defer clear(raw)
		return FromRawSeedWithAlg(prefix, alg, raw)
	case *ecdh.PrivateKey:
		if key.Curve() != ecdh.X25519() {
			return nil, ErrInvalidAlgorithm
		}
		if prefix != PrefixByteCurve {
			return nil, ErrIncompatibleKey
		}
		raw := key.Bytes()
		defer clear(raw)
		return FromRawSeedWithAlg(PrefixByteCurve, AlgX25519, raw)
	default:
		return nil, ErrInvalidAlgorithm
	}
}
