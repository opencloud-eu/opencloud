// Copyright 2022-2026 The NATS Authors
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
	"bytes"
	"crypto/ecdh"
	"crypto/fips140"
	"crypto/hkdf"
	"crypto/hpke"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"strings"

	"golang.org/x/crypto/nacl/box"
)

// Asymmetric authenticated encryption for NATS XKeys:
//   - xkv2 (default, AlgXWingMLDSA44): Sign-in-HPKE using MLKEM768-X25519 (X-Wing),
//     HKDF-SHA256, AES-256-GCM, and an encrypted ML-DSA-44 sender signature.
//   - xkv1 (legacy, AlgX25519): NaCl box (X25519 + HSalsa20 + XSalsa20-Poly1305)
//     validated with error-returning crypto/ecdh X25519 agreement.

const (
	curveKeyLen   = 32
	curveNonceLen = 24

	xwingPubKeySize        = 1216 // ML-KEM-768 (1184) + X25519 (32)
	xwingEncSize           = 1120 // ML-KEM-768 (1088) + X25519 (32)
	xwingMLDSA44PubKeySize = xwingPubKeySize + mldsa.MLDSA44PublicKeySize
	xkv2GCMTagSize         = 16

	// XKeyVersionV1 is the wire prefix for classical X25519 NaCl box ciphertexts.
	XKeyVersionV1 = "xkv1"
	// XKeyVersionV2 is the wire prefix for post-quantum X-Wing + ML-DSA-44 Sign-in-HPKE ciphertexts.
	XKeyVersionV2 = "xkv2"

	vlen       = len(XKeyVersionV1)
	v2len      = len(XKeyVersionV2)
	xkv2MinLen = v2len + xwingEncSize + mldsa.MLDSA44SignatureSize + xkv2GCMTagSize

	xwingSeedSalt     = "NATS nkeys XPQW seed v1"
	xwingSeedInfoKEM  = "X-Wing"
	xwingSeedInfoSig  = "ML-DSA-44"
	xkv2HPKEInfoLabel = "NATS nkeys xkv2 hpke v1"
	xkv2AuthExpLabel  = "NATS nkeys xkv2 auth v1"
	xkv2MLDSAContext  = "NATS nkeys xkv2 sender"
)

type ckp struct {
	seed       [curveKeyLen]byte
	alg        Alg
	wiped      bool
	ecdhSK     *ecdh.PrivateKey
	xwingSK    hpke.PrivateKey
	mldsaSK    *mldsa.PrivateKey
	selfDigest [sha256.Size]byte
}

func expandXWingMLDSA44Seed(master []byte) (kemSeed, sigSeed []byte, err error) {
	prk, err := hkdf.Extract(sha256.New, master, []byte(xwingSeedSalt))
	if err != nil {
		return nil, nil, err
	}
	defer clear(prk)

	kemSeed, err = hkdf.Expand(sha256.New, prk, xwingSeedInfoKEM, curveKeyLen)
	if err != nil {
		return nil, nil, err
	}
	sigSeed, err = hkdf.Expand(sha256.New, prk, xwingSeedInfoSig, curveKeyLen)
	if err != nil {
		clear(kemSeed)
		return nil, nil, err
	}
	return kemSeed, sigSeed, nil
}

func newX25519CurveKP(raw []byte) (*ckp, error) {
	sk, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return nil, err
	}
	pair := &ckp{
		alg:    AlgX25519,
		ecdhSK: sk,
	}
	copy(pair.seed[:], raw)
	return pair, nil
}

func newXWingCurveKP(master []byte) (*ckp, error) {
	kemSeed, sigSeed, err := expandXWingMLDSA44Seed(master)
	if err != nil {
		return nil, err
	}
	// Safe to clear kemSeed because xwingSK.Bytes() is never called on this private key.
	defer clear(kemSeed)
	defer clear(sigSeed)

	xwingSK, err := hpke.MLKEM768X25519().NewPrivateKey(kemSeed)
	if err != nil {
		return nil, err
	}
	mldsaSK, err := mldsa.NewPrivateKey(mldsa.MLDSA44(), sigSeed)
	if err != nil {
		return nil, err
	}

	rawPub := make([]byte, xwingMLDSA44PubKeySize)
	copy(rawPub[:xwingPubKeySize], xwingSK.PublicKey().Bytes())
	copy(rawPub[xwingPubKeySize:], mldsaSK.PublicKey().Bytes())
	digest, err := hashPublicKeyID(PrefixByteCurve, AlgXWingMLDSA44, rawPub)
	if err != nil {
		return nil, err
	}

	pair := &ckp{
		alg:     AlgXWingMLDSA44,
		xwingSK: xwingSK,
		mldsaSK: mldsaSK,
	}
	copy(pair.seed[:], master)
	copy(pair.selfDigest[:], digest)
	return pair, nil
}

// CreateCurveKeys will create a Curve typed KeyPair (defaults to AlgX25519).
func CreateCurveKeys() (KeyPair, error) {
	return CreateCurveKeysWithRand(nil)
}

// CreateCurveKeysWithRand will create a Curve typed KeyPair with specified rand source
// (defaults to AlgX25519).
func CreateCurveKeysWithRand(rr io.Reader) (KeyPair, error) {
	return createCurvePairWithAlgAndRand(AlgX25519, rr)
}

func createCurvePairWithAlgAndRand(alg Alg, rr io.Reader) (KeyPair, error) {
	if rr != nil && rr != rand.Reader && fips140.Enforced() {
		return nil, ErrCustomEntropyFIPS
	}
	switch alg {
	case AlgX25519:
		var raw []byte
		if rr == nil || rr == rand.Reader {
			// Pass nil so Go's internal secure random source is used directly.
			sk, err := ecdh.X25519().GenerateKey(nil)
			if err != nil {
				return nil, err
			}
			raw = sk.Bytes()
			defer clear(raw)
		} else {
			// Since Go 1.26, ecdh.Curve.GenerateKey ignores its rand parameter by default;
			// read explicitly from caller-supplied readers outside strict FIPS mode.
			var buf [curveKeyLen]byte
			defer clear(buf[:])
			if _, err := io.ReadFull(rr, buf[:]); err != nil {
				return nil, err
			}
			raw = buf[:]
		}
		pair, err := newX25519CurveKP(raw)
		if err != nil {
			return nil, err
		}
		return pair, nil

	case AlgXWingMLDSA44:
		var master []byte
		if rr == nil || rr == rand.Reader {
			// Generate the 32-byte master seed through Go's internal DRBG via mldsa.GenerateKey
			// so strict FIPS 140-3 generation does not trust the mutable crypto/rand.Reader global.
			sk, err := mldsa.GenerateKey(mldsa.MLDSA44())
			if err != nil {
				return nil, err
			}
			master = sk.Bytes()
			defer clear(master)
		} else {
			var buf [curveKeyLen]byte
			defer clear(buf[:])
			if _, err := io.ReadFull(rr, buf[:]); err != nil {
				return nil, err
			}
			master = buf[:]
		}
		pair, err := newXWingCurveKP(master)
		if err != nil {
			return nil, err
		}
		return pair, nil

	default:
		return nil, ErrInvalidAlgorithm
	}
}

// FromCurveSeed creates a curve KeyPair from an encoded curve seed (SX... or SXPQW...).
// Leading and trailing whitespace is trimmed to support file/environment inputs; embedded whitespace
// is rejected.
func FromCurveSeed(seed []byte) (KeyPair, error) {
	pb, alg, raw, err := DecodeSeedWithAlg(bytes.TrimSpace(seed))
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	if pb != PrefixByteCurve || len(raw) != curveKeyLen {
		return nil, ErrInvalidCurveSeed
	}
	switch alg {
	case AlgX25519:
		pair, err := newX25519CurveKP(raw)
		if err != nil {
			return nil, err
		}
		return pair, nil
	case AlgXWingMLDSA44:
		pair, err := newXWingCurveKP(raw)
		if err != nil {
			return nil, err
		}
		return pair, nil
	default:
		return nil, ErrInvalidCurveSeed
	}
}

// Algorithm returns the cryptographic algorithm of this curve KeyPair.
func (pair *ckp) Algorithm() Alg {
	if pair.wiped {
		return AlgUnknown
	}
	return pair.alg
}

// Seed will return the encoded seed.
func (pair *ckp) Seed() ([]byte, error) {
	if pair.wiped {
		return nil, ErrInvalidCurveKey
	}
	return EncodeSeedWithAlg(PrefixByteCurve, pair.alg, pair.seed[:])
}

func (pair *ckp) rawPublicKey() ([]byte, error) {
	if pair.wiped {
		return nil, ErrInvalidCurveKey
	}
	if pair.alg == AlgX25519 {
		return pair.ecdhSK.PublicKey().Bytes(), nil
	}
	rawPub := make([]byte, xwingMLDSA44PubKeySize)
	copy(rawPub[:xwingPubKeySize], pair.xwingSK.PublicKey().Bytes())
	copy(rawPub[xwingPubKeySize:], pair.mldsaSK.PublicKey().Bytes())
	return rawPub, nil
}

// PublicKey will return the encoded public key.
func (pair *ckp) PublicKey() (string, error) {
	rawPub, err := pair.rawPublicKey()
	if err != nil {
		return "", err
	}
	key, err := EncodeWithAlg(PrefixByteCurve, pair.alg, rawPub)
	return string(key), err
}

// ID returns the canonical short identifier for this curve KeyPair.
// For AlgX25519 this equals PublicKey(); for AlgXWingMLDSA44 it is the 60-char SHA-256 hash ID.
func (pair *ckp) ID() (string, error) {
	if pair.wiped {
		return "", ErrInvalidCurveKey
	}
	if pair.alg == AlgX25519 {
		return pair.PublicKey()
	}
	hdr, err := encodeHeader(PrefixByteCurve, AlgXWingMLDSA44, true)
	if err != nil {
		return "", err
	}
	return string(encodeRaw(hdr, pair.selfDigest[:])), nil
}

// PrivateKey will return the encoded private key (P... for X25519, PPQW... for AlgXWingMLDSA44).
func (pair *ckp) PrivateKey() ([]byte, error) {
	if pair.wiped {
		return nil, ErrInvalidCurveKey
	}
	return EncodeWithAlg(PrefixBytePrivate, pair.alg, pair.seed[:])
}

// decodePubCurveKey decodes a legacy X25519 curve public key, keeping base32 CR/LF leniency
// while enforcing canonical Base32 trailing bits, CRC16, prefix, and algorithm.
func decodePubCurveKey(src string, dest []byte) error {
	cleaned := strings.NewReplacer("\r", "", "\n", "").Replace(src)
	pre, alg, key, _, _, err := decodePublicKey(cleaned)
	if err != nil {
		return err
	}
	if pre != PrefixByteCurve || alg != AlgX25519 || len(key) != curveKeyLen {
		return ErrInvalidCurveKey
	}
	copy(dest, key)
	return nil
}

func decodeXWingPeerKey(src string) (hpke.PublicKey, *mldsa.PublicKey, []byte, error) {
	pre, alg, key, mldsaPub, kemPub, err := decodePublicKey(src)
	if err != nil {
		return nil, nil, nil, err
	}
	if pre != PrefixByteCurve || alg != AlgXWingMLDSA44 || len(key) != xwingMLDSA44PubKeySize || kemPub == nil || mldsaPub == nil {
		return nil, nil, nil, ErrInvalidCurveKey
	}
	digest, err := hashPublicKeyID(PrefixByteCurve, AlgXWingMLDSA44, key)
	if err != nil {
		return nil, nil, nil, err
	}
	return kemPub, mldsaPub, digest, nil
}

func buildXKV2Info(senderDigest, recipientDigest []byte) []byte {
	info := make([]byte, len(xkv2HPKEInfoLabel)+sha256.Size*2)
	n := copy(info, xkv2HPKEInfoLabel)
	n += copy(info[n:], senderDigest)
	copy(info[n:], recipientDigest)
	return info
}

func (pair *ckp) x25519SharedBoxKey(boxKey *[curveKeyLen]byte, peerRaw []byte) error {
	peerPK, err := ecdh.X25519().NewPublicKey(peerRaw)
	if err != nil {
		return err
	}
	// Validate via error-returning crypto/ecdh X25519 to reject low-order Curve25519
	// points and enforce FIPS 140-3 mode before delegating to nacl/box.Precompute.
	// This performs an extra X25519 scalar multiplication on the legacy xkv1 path to
	// avoid importing deprecated golang.org/x/crypto/salsa20/salsa directly.
	shared, err := pair.ecdhSK.ECDH(peerPK)
	if err != nil {
		return err
	}
	clear(shared)

	var peerArr [curveKeyLen]byte
	copy(peerArr[:], peerRaw)
	box.Precompute(boxKey, &peerArr, &pair.seed)
	return nil
}

// Seal encrypts and authenticates input for recipient.
// For AlgXWingMLDSA44, produces an xkv2 Sign-in-HPKE ciphertext.
// For AlgX25519, produces an xkv1 NaCl box ciphertext with a random nonce.
func (pair *ckp) Seal(input []byte, recipient string) ([]byte, error) {
	return pair.SealWithRand(input, recipient, rand.Reader)
}

// SealWithRand encrypts and authenticates input for recipient using rr for nonce generation.
// Custom entropy readers other than nil or crypto/rand.Reader are not supported for
// AlgXWingMLDSA44 (xkv2) and return ErrCustomEntropyUnsupported (or ErrCustomEntropyFIPS
// under strict FIPS 140-3 enforcement).
func (pair *ckp) SealWithRand(input []byte, recipient string, rr io.Reader) ([]byte, error) {
	if pair.wiped {
		return nil, ErrInvalidCurveKey
	}
	if pair.alg == AlgXWingMLDSA44 {
		return pair.sealV2(input, recipient, rr)
	}
	return pair.sealV1(input, recipient, rr)
}

func (pair *ckp) sealV1(input []byte, recipient string, rr io.Reader) ([]byte, error) {
	var (
		rpub   [curveKeyLen]byte
		nonce  [curveNonceLen]byte
		boxKey [curveKeyLen]byte
		out    [vlen + curveNonceLen]byte
	)
	if err := decodePubCurveKey(recipient, rpub[:]); err != nil {
		return nil, ErrInvalidRecipient
	}
	if err := pair.x25519SharedBoxKey(&boxKey, rpub[:]); err != nil {
		return nil, ErrInvalidRecipient
	}
	defer clear(boxKey[:])

	if rr == nil {
		rr = rand.Reader
	}
	if _, err := io.ReadFull(rr, nonce[:]); err != nil {
		return nil, err
	}
	copy(out[:vlen], XKeyVersionV1)
	copy(out[vlen:], nonce[:])
	return box.SealAfterPrecomputation(out[:], input, &nonce, &boxKey), nil
}

func (pair *ckp) sealV2(input []byte, recipient string, rr io.Reader) ([]byte, error) {
	if rr != nil && rr != rand.Reader {
		if fips140.Enforced() {
			return nil, ErrCustomEntropyFIPS
		}
		return nil, ErrCustomEntropyUnsupported
	}
	recipKEMPub, _, recipDigest, err := decodeXWingPeerKey(recipient)
	if err != nil {
		return nil, ErrInvalidRecipient
	}

	info := buildXKV2Info(pair.selfDigest[:], recipDigest)
	enc, senderCtx, err := hpke.NewSender(recipKEMPub, hpke.HKDFSHA256(), hpke.AES256GCM(), info)
	if err != nil {
		return nil, ErrInvalidRecipient
	}

	authBind, err := senderCtx.Export(xkv2AuthExpLabel, sha256.Size)
	if err != nil {
		return nil, err
	}
	defer clear(authBind)

	msgHash := sha256.Sum256(input)
	defer clear(msgHash[:])
	var sigInput [sha256.Size * 2]byte
	copy(sigInput[:sha256.Size], authBind)
	copy(sigInput[sha256.Size:], msgHash[:])
	defer clear(sigInput[:])

	sig, err := pair.mldsaSK.Sign(nil, sigInput[:], &mldsa.Options{Context: xkv2MLDSAContext})
	if err != nil {
		return nil, err
	}

	aad := make([]byte, v2len+len(enc))
	copy(aad[:v2len], XKeyVersionV2)
	copy(aad[v2len:], enc)

	inner := make([]byte, len(sig)+len(input))
	copy(inner, sig)
	copy(inner[len(sig):], input)
	defer clear(inner)

	ct, err := senderCtx.Seal(aad, inner)
	if err != nil {
		return nil, err
	}

	out := make([]byte, len(aad)+len(ct))
	copy(out, aad)
	copy(out[len(aad):], ct)
	return out, nil
}

// Open decrypts and verifies sender authentication on input.
func (pair *ckp) Open(input []byte, sender string) ([]byte, error) {
	if pair.wiped {
		return nil, ErrInvalidCurveKey
	}
	if pair.alg == AlgXWingMLDSA44 {
		return pair.openV2(input, sender)
	}
	return pair.openV1(input, sender)
}

func (pair *ckp) openV1(input []byte, sender string) ([]byte, error) {
	if len(input) < vlen {
		return nil, ErrInvalidEncrypted
	}
	if !bytes.Equal(input[:vlen], []byte(XKeyVersionV1)) {
		return nil, ErrInvalidEncVersion
	}
	if len(input) < vlen+curveNonceLen+box.Overhead {
		return nil, ErrInvalidEncrypted
	}
	var (
		spub   [curveKeyLen]byte
		nonce  [curveNonceLen]byte
		boxKey [curveKeyLen]byte
	)
	copy(nonce[:], input[vlen:vlen+curveNonceLen])

	if err := decodePubCurveKey(sender, spub[:]); err != nil {
		return nil, ErrInvalidSender
	}
	if err := pair.x25519SharedBoxKey(&boxKey, spub[:]); err != nil {
		return nil, ErrInvalidSender
	}
	defer clear(boxKey[:])

	decrypted, ok := box.OpenAfterPrecomputation(nil, input[vlen+curveNonceLen:], &nonce, &boxKey)
	if !ok {
		return nil, ErrCouldNotDecrypt
	}
	return decrypted, nil
}

func (pair *ckp) openV2(input []byte, sender string) ([]byte, error) {
	if len(input) < v2len {
		return nil, ErrInvalidEncrypted
	}
	if !bytes.Equal(input[:v2len], []byte(XKeyVersionV2)) {
		return nil, ErrInvalidEncVersion
	}
	if len(input) < xkv2MinLen {
		return nil, ErrInvalidEncrypted
	}

	_, senderMLDSAPub, senderDigest, err := decodeXWingPeerKey(sender)
	if err != nil {
		return nil, ErrInvalidSender
	}

	aad := input[:v2len+xwingEncSize]
	enc := input[v2len : v2len+xwingEncSize]
	ct := input[v2len+xwingEncSize:]

	info := buildXKV2Info(senderDigest, pair.selfDigest[:])
	recipCtx, err := hpke.NewRecipient(enc, pair.xwingSK, hpke.HKDFSHA256(), hpke.AES256GCM(), info)
	if err != nil {
		return nil, ErrCouldNotDecrypt
	}

	inner, err := recipCtx.Open(aad, ct)
	if err != nil {
		return nil, ErrCouldNotDecrypt
	}
	defer clear(inner)

	if len(inner) < mldsa.MLDSA44SignatureSize {
		return nil, ErrCouldNotDecrypt
	}
	sig := inner[:mldsa.MLDSA44SignatureSize]
	pt := inner[mldsa.MLDSA44SignatureSize:]

	authBind, err := recipCtx.Export(xkv2AuthExpLabel, sha256.Size)
	if err != nil {
		return nil, ErrCouldNotDecrypt
	}
	defer clear(authBind)

	msgHash := sha256.Sum256(pt)
	defer clear(msgHash[:])
	var sigInput [sha256.Size * 2]byte
	copy(sigInput[:sha256.Size], authBind)
	copy(sigInput[sha256.Size:], msgHash[:])
	defer clear(sigInput[:])

	if err := mldsa.Verify(senderMLDSAPub, sigInput[:], sig, &mldsa.Options{Context: xkv2MLDSAContext}); err != nil {
		return nil, ErrCouldNotDecrypt
	}
	return bytes.Clone(pt), nil
}

// Wipe clears owned secret buffers (best effort) and invalidates the KeyPair.
func (pair *ckp) Wipe() {
	clear(pair.seed[:])
	clear(pair.selfDigest[:])
	pair.ecdhSK = nil
	pair.xwingSK = nil
	pair.mldsaSK = nil
	pair.alg = AlgUnknown
	pair.wiped = true
}

func (pair *ckp) Sign(_ []byte) ([]byte, error) {
	return nil, ErrInvalidCurveKeyOperation
}

func (pair *ckp) SignWithContext(_ []byte, _ string) ([]byte, error) {
	return nil, ErrInvalidCurveKeyOperation
}

func (pair *ckp) Verify(_ []byte, _ []byte) error {
	return ErrInvalidCurveKeyOperation
}

func (pair *ckp) VerifyWithContext(_ []byte, _ []byte, _ string) error {
	return ErrInvalidCurveKeyOperation
}
