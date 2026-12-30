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
	"crypto/fips140"
	"crypto/mldsa"
	"crypto/rand"
	"io"
)

// kp is the internal struct for a signing keypair backed by an encoded seed.
type kp struct {
	seed    []byte
	prefix  PrefixByte
	alg     Alg
	edSK    ed25519.PrivateKey
	mldsaSK *mldsa.PrivateKey
}

// All seeds are 32 bytes long.
const seedLen = 32

func newKP(prefix PrefixByte, alg Alg, rawSeed, encodedSeed []byte) (*kp, error) {
	if alg == AlgEd25519 {
		sk := ed25519.NewKeyFromSeed(rawSeed)
		return &kp{
			seed:   encodedSeed,
			prefix: prefix,
			alg:    AlgEd25519,
			edSK:   sk,
		}, nil
	}
	params, err := alg.mldsaParams()
	if err != nil {
		clear(encodedSeed)
		return nil, err
	}
	sk, err := mldsa.NewPrivateKey(params, rawSeed)
	if err != nil {
		clear(encodedSeed)
		return nil, err
	}
	return &kp{
		seed:    encodedSeed,
		prefix:  prefix,
		alg:     alg,
		mldsaSK: sk,
	}, nil
}

// CreatePair will create a KeyPair based on crypto/rand entropy and a role prefix.
// Signing prefixes default to Ed25519; PrefixByteCurve defaults to AlgX25519.
func CreatePair(prefix PrefixByte) (KeyPair, error) {
	return CreatePairWithRand(prefix, nil)
}

// CreatePairWithRand will create a KeyPair based on the rand reader and a role prefix. rr can be nil.
// Signing prefixes default to Ed25519; PrefixByteCurve defaults to AlgX25519.
func CreatePairWithRand(prefix PrefixByte, rr io.Reader) (KeyPair, error) {
	if prefix == PrefixByteCurve {
		return CreateCurveKeysWithRand(rr)
	}
	return CreatePairWithAlgAndRand(prefix, AlgEd25519, rr)
}

// CreatePairWithAlg will create a KeyPair for the given role prefix and algorithm.
//
// NOTE: The *WithAlg functions are temporary for v0.5.x backward compatibility and will most
// likely change (consolidating into the primary functions) in v1.0.0.
func CreatePairWithAlg(prefix PrefixByte, alg Alg) (KeyPair, error) {
	return CreatePairWithAlgAndRand(prefix, alg, nil)
}

// CreatePairWithAlgAndRand will create a KeyPair for the given role prefix, algorithm, and rand reader.
// rr can be nil (defaults to crypto/rand.Reader).
// Under strict FIPS 140-3 enforcement (GODEBUG=fips140=only), caller-supplied entropy readers
// other than nil or crypto/rand.Reader are rejected.
//
// NOTE: The *WithAlg functions are temporary for v0.5.x backward compatibility and will most
// likely change (consolidating into the primary functions) in v1.0.0.
func CreatePairWithAlgAndRand(prefix PrefixByte, alg Alg, rr io.Reader) (KeyPair, error) {
	if err := checkValidPublicPrefixByte(prefix); err != nil {
		return nil, err
	}
	if err := checkValidAlgForPrefix(prefix, alg); err != nil {
		return nil, err
	}
	if rr != nil && rr != rand.Reader && fips140.Enforced() {
		return nil, ErrCustomEntropyFIPS
	}
	if prefix == PrefixByteCurve {
		return createCurvePairWithAlgAndRand(alg, rr)
	}

	if alg == AlgEd25519 {
		edRand := rr
		if edRand == rand.Reader {
			// Pass nil so Go's internal secure random source is used directly,
			// immune to replacements of the exported crypto/rand.Reader variable.
			edRand = nil
		}
		_, priv, err := ed25519.GenerateKey(edRand)
		if err != nil {
			return nil, err
		}
		raw := priv.Seed()
		seed, err := EncodeSeedWithAlg(prefix, AlgEd25519, raw)
		clear(raw)
		if err != nil {
			clear(priv)
			return nil, err
		}
		return &kp{
			seed:   seed,
			prefix: prefix,
			alg:    AlgEd25519,
			edSK:   priv,
		}, nil
	}

	params, err := alg.mldsaParams()
	if err != nil {
		return nil, err
	}

	var sk *mldsa.PrivateKey
	if rr == nil || rr == rand.Reader {
		sk, err = mldsa.GenerateKey(params)
		if err != nil {
			return nil, err
		}
	} else {
		var rawSeed [seedLen]byte
		defer clear(rawSeed[:])
		if _, err := io.ReadFull(rr, rawSeed[:]); err != nil {
			return nil, err
		}
		sk, err = mldsa.NewPrivateKey(params, rawSeed[:])
		if err != nil {
			return nil, err
		}
	}

	rawBytes := sk.Bytes()
	seed, err := EncodeSeedWithAlg(prefix, alg, rawBytes)
	clear(rawBytes)
	if err != nil {
		return nil, err
	}
	return &kp{
		seed:    seed,
		prefix:  prefix,
		alg:     alg,
		mldsaSK: sk,
	}, nil
}

// rawSeed will return the role prefix, algorithm, and raw 32-byte seed.
func (pair *kp) rawSeed() (PrefixByte, Alg, []byte, error) {
	return DecodeSeedWithAlg(pair.seed)
}

func (pair *kp) ensureLoaded() error {
	if len(pair.seed) == 0 || (pair.edSK == nil && pair.mldsaSK == nil) {
		return ErrInvalidSeed
	}
	return nil
}

// Wipe clears owned secret buffers (best effort) and invalidates the KeyPair.
func (pair *kp) Wipe() {
	clear(pair.seed)
	clear(pair.edSK)
	pair.seed = nil
	pair.edSK = nil
	pair.mldsaSK = nil
	pair.alg = AlgUnknown
}

// Seed will return a defensive copy of the encoded seed.
func (pair *kp) Seed() ([]byte, error) {
	if len(pair.seed) == 0 {
		return nil, ErrInvalidSeed
	}
	out := make([]byte, len(pair.seed))
	copy(out, pair.seed)
	return out, nil
}

// Algorithm returns the cryptographic algorithm of this KeyPair.
func (pair *kp) Algorithm() Alg {
	if len(pair.seed) == 0 {
		return AlgUnknown
	}
	return pair.alg
}

// PublicKey will return the encoded full public key associated with the KeyPair.
func (pair *kp) PublicKey() (string, error) {
	if err := pair.ensureLoaded(); err != nil {
		return "", err
	}
	if pair.alg == AlgEd25519 {
		pub := pair.edSK.Public().(ed25519.PublicKey)
		pk, err := EncodeWithAlg(pair.prefix, AlgEd25519, pub)
		if err != nil {
			return "", err
		}
		return string(pk), nil
	}
	pk, err := EncodeWithAlg(pair.prefix, pair.alg, pair.mldsaSK.PublicKey().Bytes())
	if err != nil {
		return "", err
	}
	return string(pk), nil
}

// ID returns the canonical short identifier for this KeyPair.
// For Ed25519 keys this equals PublicKey(); for ML-DSA keys it is the hashed ID.
func (pair *kp) ID() (string, error) {
	if err := pair.ensureLoaded(); err != nil {
		return "", err
	}
	if pair.alg == AlgEd25519 {
		pub := pair.edSK.Public().(ed25519.PublicKey)
		pk, err := EncodeWithAlg(pair.prefix, AlgEd25519, pub)
		if err != nil {
			return "", err
		}
		return string(pk), nil
	}
	return encodePQID(pair.prefix, pair.alg, pair.mldsaSK.PublicKey().Bytes())
}

// PrivateKey will return the encoded private key for KeyPair.
// For Ed25519 this encodes the 64-byte expanded private key; for ML-DSA this encodes
// the 32-byte private seed (PPQ2.../PPQ3.../PPQ5...).
func (pair *kp) PrivateKey() ([]byte, error) {
	if err := pair.ensureLoaded(); err != nil {
		return nil, err
	}
	if pair.alg == AlgEd25519 {
		return EncodeWithAlg(PrefixBytePrivate, AlgEd25519, pair.edSK)
	}
	raw := pair.mldsaSK.Bytes()
	defer clear(raw)
	return EncodeWithAlg(PrefixBytePrivate, pair.alg, raw)
}

// Sign will sign the input with KeyPair's private key.
// For ML-DSA keys, FIPS 204 hedged signing with an empty context is used.
func (pair *kp) Sign(input []byte) ([]byte, error) {
	return pair.SignWithContext(input, "")
}

// SignWithContext signs the input with KeyPair's private key under an explicit
// FIPS 204 context string (up to 255 bytes). Non-empty contexts are supported
// only on ML-DSA keys and return ErrContextNotSupported on Ed25519 keys.
func (pair *kp) SignWithContext(input []byte, context string) ([]byte, error) {
	if err := pair.ensureLoaded(); err != nil {
		return nil, err
	}
	if len(context) > MaxContextLength {
		return nil, ErrInvalidContext
	}
	if pair.alg == AlgEd25519 {
		if context != "" {
			return nil, ErrContextNotSupported
		}
		return ed25519.Sign(pair.edSK, input), nil
	}
	var opts *mldsa.Options
	if context != "" {
		opts = &mldsa.Options{Context: context}
	}
	return pair.mldsaSK.Sign(nil, input, opts)
}

// Verify will verify the input against a signature utilizing the public key.
func (pair *kp) Verify(input []byte, sig []byte) error {
	return pair.VerifyWithContext(input, sig, "")
}

// VerifyWithContext verifies the input against a signature under an explicit
// FIPS 204 context string (up to 255 bytes). Non-empty contexts are supported
// only on ML-DSA keys and return ErrContextNotSupported on Ed25519 keys.
func (pair *kp) VerifyWithContext(input []byte, sig []byte, context string) error {
	if err := pair.ensureLoaded(); err != nil {
		return err
	}
	if len(context) > MaxContextLength {
		return ErrInvalidContext
	}
	if pair.alg == AlgEd25519 {
		if context != "" {
			return ErrContextNotSupported
		}
		pub := pair.edSK.Public().(ed25519.PublicKey)
		if !ed25519.Verify(pub, input, sig) {
			return ErrInvalidSignature
		}
		return nil
	}
	var opts *mldsa.Options
	if context != "" {
		opts = &mldsa.Options{Context: context}
	}
	if err := mldsa.Verify(pair.mldsaSK.PublicKey(), input, sig, opts); err != nil {
		return ErrInvalidSignature
	}
	return nil
}

// Seal is only supported on CurveKeyPair
func (pair *kp) Seal(input []byte, recipient string) ([]byte, error) {
	return nil, ErrInvalidNKeyOperation
}

// SealWithRand is only supported on CurveKeyPair
func (pair *kp) SealWithRand(input []byte, recipient string, rr io.Reader) ([]byte, error) {
	return nil, ErrInvalidNKeyOperation
}

// Open is only supported on CurveKey
func (pair *kp) Open(input []byte, sender string) ([]byte, error) {
	return nil, ErrInvalidNKeyOperation
}
