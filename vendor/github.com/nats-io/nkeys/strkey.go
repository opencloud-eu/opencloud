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
	"bytes"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/mldsa"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base32"
	"encoding/binary"
)

// PrefixByte is a lead byte representing the key role (top 5 bits).
type PrefixByte byte

const (
	// PrefixByteSeed is the version byte used for encoded NATS Seeds
	PrefixByteSeed PrefixByte = 18 << 3 // Base32-encodes to 'S...'

	// PrefixBytePrivate is the version byte used for encoded NATS Private keys
	PrefixBytePrivate PrefixByte = 15 << 3 // Base32-encodes to 'P...'

	// PrefixByteServer is the version byte used for encoded NATS Servers
	PrefixByteServer PrefixByte = 13 << 3 // Base32-encodes to 'N...'

	// PrefixByteCluster is the version byte used for encoded NATS Clusters
	PrefixByteCluster PrefixByte = 2 << 3 // Base32-encodes to 'C...'

	// PrefixByteOperator is the version byte used for encoded NATS Operators
	PrefixByteOperator PrefixByte = 14 << 3 // Base32-encodes to 'O...'

	// PrefixByteAccount is the version byte used for encoded NATS Accounts
	PrefixByteAccount PrefixByte = 0 // Base32-encodes to 'A...'

	// PrefixByteUser is the version byte used for encoded NATS Users
	PrefixByteUser PrefixByte = 20 << 3 // Base32-encodes to 'U...'

	// PrefixByteCurve is the version byte used for encoded CurveKeys (X-Wing + ML-DSA-44 and X25519)
	PrefixByteCurve PrefixByte = 23 << 3 // Base32-encodes to 'X...'

	// PrefixByteUnknown is for unknown prefixes.
	PrefixByteUnknown PrefixByte = 25 << 3 // Base32-encodes to 'Z...'
)

// Alg identifies a cryptographic algorithm supported by nkeys.
// Go Alg values are distinct registry identifiers decoupled from wire header encodings.
type Alg byte

const (
	// AlgEd25519 is classical Ed25519 for signing keys (default for Create*).
	AlgEd25519 Alg = 0

	// AlgMLDSA44 is NIST FIPS 204 ML-DSA-44 (NIST Category 2).
	AlgMLDSA44 Alg = 1

	// AlgMLDSA65 is NIST FIPS 204 ML-DSA-65 (NIST Category 3).
	AlgMLDSA65 Alg = 2

	// AlgMLDSA87 is NIST FIPS 204 ML-DSA-87 (NIST Category 5 / CNSA 2.0).
	AlgMLDSA87 Alg = 3

	// AlgX25519 is classical X25519 for curve encryption keys (PrefixByteCurve, default for CreateCurveKeys).
	AlgX25519 Alg = 4

	// AlgXWingMLDSA44 is authenticated composite X-Wing (MLKEM768-X25519) + ML-DSA-44
	// for post-quantum curve encryption keys (PrefixByteCurve).
	AlgXWingMLDSA44 Alg = 5

	// AlgUnknown represents an unknown or invalid algorithm.
	AlgUnknown Alg = 0xFF
)

// RFC 4648 Base32 indices for the <Role>PQ<Param> post-quantum wire header.
// 'P' = 15 (0b01111), 'Q' = 16 (0b10000).
// Param characters:
//   - '2'=26 (ML-DSA-44), '3'=27 (ML-DSA-65), '5'=29 (ML-DSA-87)
//   - 'W'=22 (X-Wing + ML-DSA-44 composite XKey)
const (
	pqLeadLow3  byte = 0x03 // top 3 bits of 'P' (0b011) placed in b0[2:0]
	pqByte1Mask byte = 0xFE // b1[7:1] = 0b11_10000 (low 2 bits of 'P' + 5 bits of 'Q')
	pqByte1Val  byte = 0xE0 // expected value of b1 & pqByte1Mask
	pqIDBit     byte = 0x08 // b2[3]: 0 = full public/private key, 1 = canonical hash ID
	pqSeedB1Low byte = 0x1F // b1[5:0] in 4-byte PQ seed header = 'P' (01111) + MSB of 'Q' (1)

	pqParamMLDSA44      byte = 26 // Base32 '2'
	pqParamMLDSA65      byte = 27 // Base32 '3'
	pqParamMLDSA87      byte = 29 // Base32 '5'
	pqParamXWingMLDSA44 byte = 22 // Base32 'W'
)

// String returns the human-readable algorithm name.
func (a Alg) String() string {
	switch a {
	case AlgEd25519:
		return "ed25519"
	case AlgMLDSA44:
		return "ml-dsa-44"
	case AlgMLDSA65:
		return "ml-dsa-65"
	case AlgMLDSA87:
		return "ml-dsa-87"
	case AlgX25519:
		return "x25519"
	case AlgXWingMLDSA44:
		return "xwing-ml-dsa-44"
	default:
		return "unknown"
	}
}

// IsPostQuantum reports whether a is a post-quantum algorithm
// (ML-DSA-44/65/87 or X-Wing + ML-DSA-44).
func (a Alg) IsPostQuantum() bool {
	return a.isMLDSA() || a == AlgXWingMLDSA44
}

// signatureAlgorithms lists, in Alg order, the algorithms whose keys can sign
// and verify. Curve (encryption) algorithms are not included.
var signatureAlgorithms = []Alg{AlgEd25519, AlgMLDSA44, AlgMLDSA65, AlgMLDSA87}

// SignatureAlgorithms returns the algorithms nkeys can sign and verify with:
// Ed25519 and ML-DSA-44/65/87. Callers can use it to decide which algorithms a
// token format accepts without hard-coding them. The returned slice is a copy.
func SignatureAlgorithms() []Alg {
	return append([]Alg(nil), signatureAlgorithms...)
}

// CanVerify reports whether keys of algorithm a can sign and verify
// signatures. It is false for curve algorithms and AlgUnknown.
func (a Alg) CanVerify() bool {
	for _, s := range signatureAlgorithms {
		if a == s {
			return true
		}
	}
	return false
}

func (a Alg) isMLDSA() bool {
	return a == AlgMLDSA44 || a == AlgMLDSA65 || a == AlgMLDSA87
}

func (a Alg) pqParam() (byte, error) {
	switch a {
	case AlgMLDSA44:
		return pqParamMLDSA44, nil
	case AlgMLDSA65:
		return pqParamMLDSA65, nil
	case AlgMLDSA87:
		return pqParamMLDSA87, nil
	case AlgXWingMLDSA44:
		return pqParamXWingMLDSA44, nil
	default:
		return 0, ErrInvalidAlgorithm
	}
}

func algFromPQParam(param byte) (Alg, error) {
	switch param {
	case pqParamMLDSA44:
		return AlgMLDSA44, nil
	case pqParamMLDSA65:
		return AlgMLDSA65, nil
	case pqParamMLDSA87:
		return AlgMLDSA87, nil
	case pqParamXWingMLDSA44:
		return AlgXWingMLDSA44, nil
	default:
		return AlgUnknown, ErrInvalidAlgorithm
	}
}

func (a Alg) mldsaParams() (mldsa.Parameters, error) {
	switch a {
	case AlgMLDSA44:
		return mldsa.MLDSA44(), nil
	case AlgMLDSA65:
		return mldsa.MLDSA65(), nil
	case AlgMLDSA87:
		return mldsa.MLDSA87(), nil
	default:
		return mldsa.Parameters{}, ErrInvalidAlgorithm
	}
}

func (a Alg) publicKeySize() int {
	switch a {
	case AlgEd25519, AlgX25519:
		return ed25519.PublicKeySize
	case AlgMLDSA44:
		return mldsa.MLDSA44PublicKeySize
	case AlgMLDSA65:
		return mldsa.MLDSA65PublicKeySize
	case AlgMLDSA87:
		return mldsa.MLDSA87PublicKeySize
	case AlgXWingMLDSA44:
		return xwingMLDSA44PubKeySize
	default:
		return 0
	}
}

func (a Alg) idDigestSize() int {
	switch a {
	case AlgEd25519, AlgX25519:
		return ed25519.PublicKeySize
	case AlgMLDSA44, AlgXWingMLDSA44:
		return sha256.Size
	case AlgMLDSA65:
		return sha512.Size384
	case AlgMLDSA87:
		return sha512.Size
	default:
		return 0
	}
}

// encodeHeader returns the raw wire header bytes for a non-seed object:
//   - Classical (Ed25519 / X25519): 1 byte [role]
//   - Post-Quantum (<Role>PQ<Param>): 3 bytes:
//     b0 = role | 0b011
//     b1 = 0b11_10000_0 | (param >> 4)
//     b2 = ((param & 0x0F) << 4) | (isID << 3)
func encodeHeader(prefix PrefixByte, alg Alg, isID bool) ([]byte, error) {
	if prefix == PrefixByteSeed {
		return nil, ErrInvalidPrefixByte
	}
	if err := checkValidPrefixByte(prefix); err != nil {
		return nil, err
	}
	if err := checkValidAlgForPrefix(prefix, alg); err != nil {
		return nil, err
	}
	if alg == AlgEd25519 || alg == AlgX25519 {
		return []byte{byte(prefix)}, nil
	}
	if prefix == PrefixBytePrivate && isID {
		return nil, ErrInvalidPrivateKey
	}
	param, err := alg.pqParam()
	if err != nil {
		return nil, err
	}
	var idBit byte
	if isID {
		idBit = pqIDBit
	}
	b0 := byte(prefix) | pqLeadLow3
	b1 := pqByte1Val | ((param >> 4) & 0x01)
	b2 := ((param & 0x0F) << 4) | idBit
	return []byte{b0, b1, b2}, nil
}

// decodeHeader parses a non-seed raw header (after base32 + CRC16 validation).
func decodeHeader(raw []byte) (PrefixByte, Alg, bool, []byte, error) {
	if len(raw) < 1 {
		return PrefixByteUnknown, AlgUnknown, false, nil, ErrInvalidEncoding
	}
	pre := PrefixByte(raw[0] & 0xF8)
	if pre == PrefixByteSeed {
		return PrefixByteUnknown, AlgUnknown, false, nil, ErrInvalidPrefixByte
	}
	if err := checkValidPrefixByte(pre); err != nil {
		return PrefixByteUnknown, AlgUnknown, false, nil, err
	}

	low3 := raw[0] & 0x07
	if low3 == 0 {
		alg := AlgEd25519
		if pre == PrefixByteCurve || (pre == PrefixBytePrivate && len(raw[1:]) == curveKeyLen) {
			alg = AlgX25519
		}
		if err := checkValidAlgForPrefix(pre, alg); err != nil {
			return PrefixByteUnknown, AlgUnknown, false, nil, err
		}
		return pre, alg, false, raw[1:], nil
	}

	if low3 == pqLeadLow3 {
		if len(raw) < 3 {
			return PrefixByteUnknown, AlgUnknown, false, nil, ErrInvalidEncoding
		}
		if raw[1]&pqByte1Mask != pqByte1Val {
			return PrefixByteUnknown, AlgUnknown, false, nil, ErrInvalidAlgorithm
		}
		// Reserved low 3 bits of b2 must be zero.
		if raw[2]&0x07 != 0 {
			return PrefixByteUnknown, AlgUnknown, false, nil, ErrInvalidAlgorithm
		}
		param := ((raw[1] & 0x01) << 4) | ((raw[2] & 0xF0) >> 4)
		isID := (raw[2] & pqIDBit) != 0
		alg, err := algFromPQParam(param)
		if err != nil {
			return PrefixByteUnknown, AlgUnknown, false, nil, err
		}
		if err := checkValidAlgForPrefix(pre, alg); err != nil {
			return PrefixByteUnknown, AlgUnknown, false, nil, err
		}
		if pre == PrefixBytePrivate && isID {
			return PrefixByteUnknown, AlgUnknown, false, nil, ErrInvalidPrivateKey
		}
		return pre, alg, isID, raw[3:], nil
	}

	return PrefixByteUnknown, AlgUnknown, false, nil, ErrInvalidAlgorithm
}

// hashPublicKeyID hashes (fullPublicKeyHeader || rawPubKey) using the algorithm's designated hash function.
func hashPublicKeyID(prefix PrefixByte, alg Alg, rawPubKey []byte) ([]byte, error) {
	hdr, err := encodeHeader(prefix, alg, false)
	if err != nil {
		return nil, err
	}
	switch alg {
	case AlgMLDSA44, AlgXWingMLDSA44:
		h := sha256.New()
		h.Write(hdr)
		h.Write(rawPubKey)
		return h.Sum(nil), nil
	case AlgMLDSA65:
		h := sha512.New384()
		h.Write(hdr)
		h.Write(rawPubKey)
		return h.Sum(nil), nil
	case AlgMLDSA87:
		h := sha512.New()
		h.Write(hdr)
		h.Write(rawPubKey)
		return h.Sum(nil), nil
	default:
		return nil, ErrInvalidAlgorithm
	}
}

// Set our encoding to not include padding '=='
var b32Enc = base32.StdEncoding.WithPadding(base32.NoPadding)

func encodeRaw(header, src []byte) []byte {
	total := len(header) + len(src)
	raw := make([]byte, total+2)
	copy(raw, header)
	copy(raw[len(header):], src)
	crc := crc16(raw[:total])
	binary.LittleEndian.PutUint16(raw[total:], crc)

	buf := make([]byte, b32Enc.EncodedLen(len(raw)))
	b32Enc.Encode(buf, raw)
	clear(raw)
	return buf
}

// Encode encodes a classical raw key or payload (Ed25519 for signing/private prefixes, X25519 for
// PrefixByteCurve) with the role prefix and crc16, then base32 encodes.
// Use EncodeSeed for seeds, or EncodeWithAlg for post-quantum keys.
func Encode(prefix PrefixByte, src []byte) ([]byte, error) {
	alg := AlgEd25519
	if prefix == PrefixByteCurve {
		alg = AlgX25519
	}
	return EncodeWithAlg(prefix, alg, src)
}

// EncodeWithAlg encodes a raw key or payload with the role prefix, algorithm header, and crc16,
// then base32 encodes. Use EncodeSeedWithAlg for seeds.
//
// NOTE: The *WithAlg functions are temporary for v0.5.x backward compatibility and will most
// likely change (consolidating into the primary functions) in v1.0.0.
func EncodeWithAlg(prefix PrefixByte, alg Alg, src []byte) ([]byte, error) {
	hdr, err := encodeHeader(prefix, alg, false)
	if err != nil {
		return nil, err
	}
	return encodeRaw(hdr, src), nil
}

// EncodeSeed encodes a classical raw 32-byte seed (Ed25519 for signing prefixes, X25519 for
// PrefixByteCurve) with the seed prefix, public role prefix, and crc16, then base32 encodes.
// `src` must be 32 bytes long. Use EncodeSeedWithAlg for post-quantum seeds.
func EncodeSeed(public PrefixByte, src []byte) ([]byte, error) {
	alg := AlgEd25519
	if public == PrefixByteCurve {
		alg = AlgX25519
	}
	return EncodeSeedWithAlg(public, alg, src)
}

// EncodeSeedWithAlg encodes a raw 32-byte seed with the seed prefix, public role prefix,
// algorithm header, and crc16, then base32 encodes. `src` must be 32 bytes long.
//   - Classical (Ed25519 / X25519): 2-byte header -> 58 chars (S<Role>A...)
//   - Post-Quantum (ML-DSA-44/65/87, X-Wing+ML-DSA-44): 4-byte header -> 61 chars (S<Role>PQ<Param>...)
//
// NOTE: The *WithAlg functions are temporary for v0.5.x backward compatibility and will most
// likely change (consolidating into the primary functions) in v1.0.0.
func EncodeSeedWithAlg(public PrefixByte, alg Alg, src []byte) ([]byte, error) {
	if err := checkValidPublicPrefixByte(public); err != nil {
		return nil, err
	}
	if err := checkValidAlgForPrefix(public, alg); err != nil {
		return nil, err
	}
	if len(src) != seedLen {
		return nil, ErrInvalidSeedLen
	}

	if alg == AlgEd25519 || alg == AlgX25519 {
		b0 := byte(PrefixByteSeed) | (byte(public) >> 5)
		b1 := (byte(public) & 31) << 3
		return encodeRaw([]byte{b0, b1}, src), nil
	}

	param, err := alg.pqParam()
	if err != nil {
		return nil, err
	}
	// 32-bit header: S(5) | Role(5) | 'P'(5) | 'Q'(5) | Param(5) | zero(7)
	b0 := byte(PrefixByteSeed) | (byte(public) >> 5)
	b1 := ((byte(public) & 0x18) << 3) | pqSeedB1Low
	b2 := (param >> 1) & 0x0F
	b3 := (param & 0x01) << 7
	return encodeRaw([]byte{b0, b1, b2, b3}, src), nil
}

// IsValidEncoding reports whether src is a valid canonical base32+CRC16 nkey encoding of at most
// 4,156 characters (the length of an ML-DSA-87 public key). It does not check the payload length.
func IsValidEncoding(src []byte) bool {
	_, err := decode(src)
	return err == nil
}

const (
	// Upper bounds for unpadded RFC 4648 Base32 encodings (header + payload + 2-byte CRC16).
	// Checked before heap allocation in decode / DecodeSeed / decodeID.
	maxEncodedKeyLen  = ((3+mldsa.MLDSA87PublicKeySize+2)*8 + 4) / 5 // 4156 chars (ML-DSA-87 public key)
	maxEncodedSeedLen = ((4+seedLen+2)*8 + 4) / 5                    // 61 chars (4-byte PQ seed)
	maxEncodedIDLen   = ((3+sha512.Size+2)*8 + 4) / 5                // 111 chars (ML-DSA-87 SHA-512 ID)
)

// decode decodes canonical unpadded uppercase RFC 4648 base32 and verifies the CRC16 checksum.
// Non-canonical inputs (embedded CR/LF, non-zero trailing pad bits, or truncated trailing groups)
// and inputs exceeding maxEncodedKeyLen are rejected.
func decode(src []byte) ([]byte, error) {
	if len(src) == 0 || len(src) > maxEncodedKeyLen {
		return nil, ErrInvalidEncoding
	}
	raw := make([]byte, b32Enc.DecodedLen(len(src)))
	n, err := b32Enc.Decode(raw, src)
	if err != nil {
		clear(raw)
		return nil, err
	}
	raw = raw[:n]

	if n < 4 {
		clear(raw)
		return nil, ErrInvalidEncoding
	}

	// Enforce exact canonical Base32 encoding (rejects CR/LF, non-zero trailing pad bits,
	// lowercase, and dropped trailing 1/3/6-character fragments).
	if b32Enc.EncodedLen(n) != len(src) {
		clear(raw)
		return nil, ErrInvalidEncoding
	}
	reenc := make([]byte, len(src))
	defer clear(reenc)
	b32Enc.Encode(reenc, raw)
	if !bytes.Equal(reenc, src) {
		clear(raw)
		return nil, ErrInvalidEncoding
	}

	crc := binary.LittleEndian.Uint16(raw[n-2:])
	if err := validate(raw[:n-2], crc); err != nil {
		clear(raw)
		return nil, err
	}

	return raw[:n-2], nil
}

// Decode decodes a classical canonical base32 string (Ed25519 / X25519), checks crc16,
// enforces the expected role prefix, and returns the raw payload.
// Post-quantum keys return ErrInvalidAlgorithm; use DecodeWithAlg, FromPublicKey, or FromSeed instead.
func Decode(expectedPrefix PrefixByte, src []byte) ([]byte, error) {
	alg, out, err := DecodeWithAlg(expectedPrefix, src)
	if err != nil {
		return nil, err
	}
	if alg.IsPostQuantum() {
		clear(out)
		return nil, ErrInvalidAlgorithm
	}
	return out, nil
}

// DecodeWithAlg decodes the canonical base32 string, checks crc16, enforces the expected role prefix,
// and returns the algorithm and raw payload.
// For PrefixByteSeed, DecodeWithAlg returns the seed's algorithm and 32-byte raw seed (equivalent to DecodeSeedWithAlg).
// Note: DecodeWithAlg does not distinguish full post-quantum public keys from post-quantum hash IDs,
// and for keys and IDs it does not check that the payload length matches the algorithm;
// use FromPublicKey, Inspect, IsValidPublic*Key, or IsValid*ID to validate a key or an ID.
//
// NOTE: The *WithAlg functions are temporary for v0.5.x backward compatibility and will most
// likely change (consolidating into the primary functions) in v1.0.0.
func DecodeWithAlg(expectedPrefix PrefixByte, src []byte) (Alg, []byte, error) {
	if err := checkValidPrefixByte(expectedPrefix); err != nil {
		return AlgUnknown, nil, err
	}
	raw, err := decode(src)
	if err != nil {
		return AlgUnknown, nil, err
	}
	if expectedPrefix == PrefixByteSeed {
		_, alg, seed, err := decodeSeedRaw(raw)
		if err != nil {
			clear(raw)
			return AlgUnknown, nil, err
		}
		out := append([]byte(nil), seed...)
		clear(raw)
		return alg, out, nil
	}
	pre, alg, _, payload, err := decodeHeader(raw)
	if err != nil {
		clear(raw)
		return AlgUnknown, nil, err
	}
	if pre != expectedPrefix {
		clear(raw)
		return AlgUnknown, nil, ErrInvalidPrefixByte
	}
	out := append([]byte(nil), payload...)
	clear(raw)
	return alg, out, nil
}

func decodeSeedRaw(raw []byte) (PrefixByte, Alg, []byte, error) {
	if len(raw) < 2 {
		return PrefixByteSeed, AlgUnknown, nil, ErrInvalidSeed
	}
	if PrefixByte(raw[0]&0xF8) != PrefixByteSeed {
		return PrefixByteSeed, AlgUnknown, nil, ErrInvalidSeed
	}

	pubPrefix := PrefixByte(((raw[0] & 0x07) << 5) | ((raw[1] & 0xC0) >> 3))
	if checkValidPublicPrefixByte(pubPrefix) != nil {
		return PrefixByteSeed, AlgUnknown, nil, ErrInvalidSeed
	}

	low6 := raw[1] & 0x3F
	if low6 == 0 {
		// Classical 2-byte seed header.
		if len(raw) != 2+seedLen {
			return PrefixByteSeed, AlgUnknown, nil, ErrInvalidSeed
		}
		alg := AlgEd25519
		if pubPrefix == PrefixByteCurve {
			alg = AlgX25519
		}
		return pubPrefix, alg, raw[2:], nil
	}

	if low6 == pqSeedB1Low {
		// Post-quantum 4-byte seed header: S<Role>PQ<Param>.
		if len(raw) != 4+seedLen {
			return PrefixByteSeed, AlgUnknown, nil, ErrInvalidSeed
		}
		if raw[2]&0xF0 != 0 {
			return PrefixByteSeed, AlgUnknown, nil, ErrInvalidSeed
		}
		if raw[3]&0x7F != 0 {
			return PrefixByteSeed, AlgUnknown, nil, ErrInvalidSeed
		}
		param := ((raw[2] & 0x0F) << 1) | ((raw[3] & 0x80) >> 7)
		alg, err := algFromPQParam(param)
		if err != nil {
			return PrefixByteSeed, AlgUnknown, nil, ErrInvalidSeed
		}
		if checkValidAlgForPrefix(pubPrefix, alg) != nil {
			return PrefixByteSeed, AlgUnknown, nil, ErrInvalidSeed
		}
		return pubPrefix, alg, raw[4:], nil
	}

	return PrefixByteSeed, AlgUnknown, nil, ErrInvalidSeed
}

// DecodeSeed decodes a classical canonical base32 seed (Ed25519 / X25519), checks crc16,
// enforces the prefix is a seed with a valid public role type, and returns the public role
// prefix and raw 32-byte seed. Leading and trailing whitespace is trimmed to support
// file/environment inputs; embedded whitespace is rejected.
// Post-quantum seeds return ErrInvalidAlgorithm; use DecodeSeedWithAlg or FromSeed instead.
func DecodeSeed(src []byte) (PrefixByte, []byte, error) {
	pre, alg, out, err := DecodeSeedWithAlg(src)
	if err != nil {
		return PrefixByteSeed, nil, err
	}
	if alg.IsPostQuantum() {
		clear(out)
		return PrefixByteSeed, nil, ErrInvalidAlgorithm
	}
	return pre, out, nil
}

// DecodeSeedWithAlg decodes the canonical base32 string, checks crc16, enforces the prefix is a seed
// with a valid public role type and algorithm, and returns the public role prefix, algorithm,
// and raw 32-byte seed. Leading and trailing whitespace is trimmed to support file/environment
// inputs; embedded whitespace is rejected.
//
// NOTE: The *WithAlg functions are temporary for v0.5.x backward compatibility and will most
// likely change (consolidating into the primary functions) in v1.0.0.
func DecodeSeedWithAlg(src []byte) (PrefixByte, Alg, []byte, error) {
	src = bytes.TrimSpace(src)
	if len(src) == 0 || len(src) > maxEncodedSeedLen {
		return PrefixByteSeed, AlgUnknown, nil, ErrInvalidSeed
	}
	raw, err := decode(src)
	if err != nil {
		return PrefixByteSeed, AlgUnknown, nil, err
	}
	pre, alg, seed, err := decodeSeedRaw(raw)
	if err != nil {
		clear(raw)
		return PrefixByteSeed, AlgUnknown, nil, err
	}
	out := append([]byte(nil), seed...)
	clear(raw)
	return pre, alg, out, nil
}

// Prefix returns the role PrefixByte (top 5 bits) of any valid encoded key, ID, private key, or seed.
// It classifies by the header: for keys and IDs it does not check the payload length (for seeds it
// does). Use Inspect or the IsValid* functions to validate a key.
func Prefix(src string) PrefixByte {
	b, err := decode([]byte(src))
	if err != nil {
		return PrefixByteUnknown
	}
	defer clear(b)

	if PrefixByte(b[0]&0xF8) == PrefixByteSeed {
		if _, _, _, err := decodeSeedRaw(b); err == nil {
			return PrefixByteSeed
		}
		return PrefixByteUnknown
	}
	pre, _, _, _, err := decodeHeader(b)
	if err != nil {
		return PrefixByteUnknown
	}
	return pre
}

// Algorithm returns the Alg for any valid encoded public key, ID, private key, or seed.
// It classifies by the header: for keys and IDs it does not check the payload length (for seeds it
// does). Use Inspect or the IsValid* functions to validate a key.
func Algorithm(src string) Alg {
	b, err := decode([]byte(src))
	if err != nil {
		return AlgUnknown
	}
	defer clear(b)

	if PrefixByte(b[0]&0xF8) == PrefixByteSeed {
		_, alg, _, err := decodeSeedRaw(b)
		if err != nil {
			return AlgUnknown
		}
		return alg
	}
	_, alg, _, _, err := decodeHeader(b)
	if err != nil {
		return AlgUnknown
	}
	return alg
}

// IsValidPublicKey will decode and verify that the string is a valid encoded full public key.
// It returns false for post-quantum hash IDs.
func IsValidPublicKey(src string) bool {
	_, _, _, _, _, err := decodePublicKey(src)
	return err == nil
}

// Small-order Ed25519 encodings from libsodium 1.0.18's ge25519_has_small_order. The sign bit is
// ignored when comparing, so these cover all eight points, including noncanonical aliases with y = p and p+1.
// https://github.com/jedisct1/libsodium/blob/1.0.18/src/libsodium/crypto_core/ed25519/ref10/ed25519_ref10.c#L965-L1022
var smallOrderPublicKeys = [...][32]byte{
	{},
	{1},
	{38, 232, 149, 143, 194, 178, 39, 176, 69, 195, 244, 137, 242, 239, 152, 240, 213, 223, 172, 5, 211, 198, 51, 57, 177, 56, 2, 136, 109, 83, 252, 5},
	{199, 23, 106, 112, 61, 77, 216, 79, 186, 60, 11, 118, 13, 16, 103, 15, 42, 32, 83, 250, 44, 57, 204, 198, 78, 199, 253, 119, 146, 172, 3, 122},
	{236, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 127},
	{237, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 127},
	{238, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 127},
}

func isSmallOrderEd25519Key(key []byte) bool {
	for i := range smallOrderPublicKeys {
		bad := &smallOrderPublicKeys[i]
		if key[31]&127 == bad[31] && bytes.Equal(key[:31], bad[:31]) {
			return true
		}
	}
	return false
}

func decodePublicKey(public string) (PrefixByte, Alg, []byte, *mldsa.PublicKey, hpke.PublicKey, error) {
	raw, err := decode([]byte(public))
	if err != nil {
		return PrefixByteUnknown, AlgUnknown, nil, nil, nil, err
	}
	pre, alg, isID, key, err := decodeHeader(raw)
	if err != nil {
		return PrefixByteUnknown, AlgUnknown, nil, nil, nil, ErrInvalidPublicKey
	}
	if err := checkValidPublicPrefixByte(pre); err != nil {
		return PrefixByteUnknown, AlgUnknown, nil, nil, nil, ErrInvalidPublicKey
	}

	if alg == AlgEd25519 || alg == AlgX25519 {
		if len(key) != ed25519.PublicKeySize {
			return PrefixByteUnknown, AlgUnknown, nil, nil, nil, ErrInvalidPublicKey
		}
		if alg == AlgEd25519 && isSmallOrderEd25519Key(key) {
			return PrefixByteUnknown, AlgUnknown, nil, nil, nil, ErrInvalidPublicKey
		}
		return pre, alg, key, nil, nil, nil
	}

	// Post-quantum keys: explicit isID bit distinguishes hash IDs from full public keys.
	if isID {
		return PrefixByteUnknown, AlgUnknown, nil, nil, nil, ErrKeyIDNotPublicKey
	}
	if alg == AlgXWingMLDSA44 {
		if len(key) != xwingMLDSA44PubKeySize {
			return PrefixByteUnknown, AlgUnknown, nil, nil, nil, ErrInvalidPublicKey
		}
		kemPub, err := hpke.MLKEM768X25519().NewPublicKey(key[:xwingPubKeySize])
		if err != nil {
			return PrefixByteUnknown, AlgUnknown, nil, nil, nil, ErrInvalidPublicKey
		}
		pk, err := mldsa.NewPublicKey(mldsa.MLDSA44(), key[xwingPubKeySize:])
		if err != nil {
			return PrefixByteUnknown, AlgUnknown, nil, nil, nil, ErrInvalidPublicKey
		}
		return pre, alg, key, pk, kemPub, nil
	}
	if len(key) != alg.publicKeySize() {
		return PrefixByteUnknown, AlgUnknown, nil, nil, nil, ErrInvalidPublicKey
	}
	params, err := alg.mldsaParams()
	if err != nil {
		return PrefixByteUnknown, AlgUnknown, nil, nil, nil, ErrInvalidPublicKey
	}
	pk, err := mldsa.NewPublicKey(params, key)
	if err != nil {
		return PrefixByteUnknown, AlgUnknown, nil, nil, nil, ErrInvalidPublicKey
	}
	return pre, alg, key, pk, nil, nil
}

func decodeID(id string) (PrefixByte, Alg, []byte, error) {
	if len(id) == 0 || len(id) > maxEncodedIDLen {
		return PrefixByteUnknown, AlgUnknown, nil, ErrInvalidID
	}
	raw, err := decode([]byte(id))
	if err != nil {
		return PrefixByteUnknown, AlgUnknown, nil, ErrInvalidID
	}
	pre, alg, isID, payload, err := decodeHeader(raw)
	if err != nil {
		return PrefixByteUnknown, AlgUnknown, nil, ErrInvalidID
	}
	if err := checkValidPublicPrefixByte(pre); err != nil {
		return PrefixByteUnknown, AlgUnknown, nil, ErrInvalidID
	}

	if alg == AlgEd25519 || alg == AlgX25519 {
		if len(payload) != ed25519.PublicKeySize {
			return PrefixByteUnknown, AlgUnknown, nil, ErrInvalidID
		}
		if alg == AlgEd25519 && isSmallOrderEd25519Key(payload) {
			return PrefixByteUnknown, AlgUnknown, nil, ErrInvalidID
		}
		return pre, alg, payload, nil
	}

	if !isID || len(payload) != alg.idDigestSize() {
		return PrefixByteUnknown, AlgUnknown, nil, ErrInvalidID
	}
	return pre, alg, payload, nil
}

func encodePQID(prefix PrefixByte, alg Alg, rawPubKey []byte) (string, error) {
	digest, err := hashPublicKeyID(prefix, alg, rawPubKey)
	if err != nil {
		return "", err
	}
	hdr, err := encodeHeader(prefix, alg, true)
	if err != nil {
		return "", err
	}
	return string(encodeRaw(hdr, digest)), nil
}

// IDFromPublicKey derives the canonical ID from an encoded full public key.
// For Ed25519/X25519 keys, the ID is the public key itself.
// Returns an error (including ErrKeyIDNotPublicKey) if passed a PQ hash ID or invalid key.
func IDFromPublicKey(public string) (string, error) {
	pre, alg, key, _, _, err := decodePublicKey(public)
	if err != nil {
		return "", err
	}
	if alg == AlgEd25519 || alg == AlgX25519 {
		return public, nil
	}
	return encodePQID(pre, alg, key)
}

// MatchPublicKeyToID verifies that public is a valid full public key whose canonical ID matches id.
func MatchPublicKeyToID(public, id string) error {
	wantID, err := IDFromPublicKey(public)
	if err != nil {
		return err
	}
	if _, _, _, err := decodeID(id); err != nil {
		return err
	}
	if wantID != id {
		return ErrKeyIDMismatch
	}
	return nil
}

// IsValidPublicUserKey will decode and verify the string is a valid encoded full Public User Key.
func IsValidPublicUserKey(src string) bool {
	return isValidPublicKey(src, PrefixByteUser)
}

// IsValidPublicAccountKey will decode and verify the string is a valid encoded full Public Account Key.
func IsValidPublicAccountKey(src string) bool {
	return isValidPublicKey(src, PrefixByteAccount)
}

// IsValidPublicServerKey will decode and verify the string is a valid encoded full Public Server Key.
func IsValidPublicServerKey(src string) bool {
	return isValidPublicKey(src, PrefixByteServer)
}

// IsValidPublicClusterKey will decode and verify the string is a valid encoded full Public Cluster Key.
func IsValidPublicClusterKey(src string) bool {
	return isValidPublicKey(src, PrefixByteCluster)
}

// IsValidPublicOperatorKey will decode and verify the string is a valid encoded full Public Operator Key.
func IsValidPublicOperatorKey(src string) bool {
	return isValidPublicKey(src, PrefixByteOperator)
}

func isValidPublicKey(src string, expected PrefixByte) bool {
	prefix, _, _, _, _, err := decodePublicKey(src)
	return err == nil && prefix == expected
}

// IsValidPublicCurveKey will decode and verify the string is a valid encoded Public Curve Key.
func IsValidPublicCurveKey(src string) bool {
	return isValidPublicKey(src, PrefixByteCurve)
}

// IsValidID will decode and verify that the string is a valid canonical key ID
// (either an Ed25519/X25519 public key or a post-quantum hash ID).
func IsValidID(src string) bool {
	_, _, _, err := decodeID(src)
	return err == nil
}

// IsValidUserID will decode and verify that the string is a valid User ID.
func IsValidUserID(src string) bool {
	return isValidID(src, PrefixByteUser)
}

// IsValidAccountID will decode and verify that the string is a valid Account ID.
func IsValidAccountID(src string) bool {
	return isValidID(src, PrefixByteAccount)
}

// IsValidServerID will decode and verify that the string is a valid Server ID.
func IsValidServerID(src string) bool {
	return isValidID(src, PrefixByteServer)
}

// IsValidClusterID will decode and verify that the string is a valid Cluster ID.
func IsValidClusterID(src string) bool {
	return isValidID(src, PrefixByteCluster)
}

// IsValidOperatorID will decode and verify that the string is a valid Operator ID.
func IsValidOperatorID(src string) bool {
	return isValidID(src, PrefixByteOperator)
}

// IsValidCurveID will decode and verify that the string is a valid Curve ID.
func IsValidCurveID(src string) bool {
	return isValidID(src, PrefixByteCurve)
}

func isValidID(src string, expected PrefixByte) bool {
	prefix, _, _, err := decodeID(src)
	return err == nil && prefix == expected
}

// checkValidPrefixByte returns an error if the provided value
// is not one of the defined valid prefix byte constants.
func checkValidPrefixByte(prefix PrefixByte) error {
	switch prefix {
	case PrefixByteOperator, PrefixByteServer, PrefixByteCluster,
		PrefixByteAccount, PrefixByteUser, PrefixByteSeed, PrefixBytePrivate, PrefixByteCurve:
		return nil
	}
	return ErrInvalidPrefixByte
}

// checkValidPublicPrefixByte returns an error if the provided value
// is not one of the public defined valid prefix byte constants.
func checkValidPublicPrefixByte(prefix PrefixByte) error {
	switch prefix {
	case PrefixByteOperator, PrefixByteServer, PrefixByteCluster, PrefixByteAccount, PrefixByteUser, PrefixByteCurve:
		return nil
	}
	return ErrInvalidPrefixByte
}

// checkValidAlgForPrefix validates that alg is defined and allowed for the given role prefix.
func checkValidAlgForPrefix(prefix PrefixByte, alg Alg) error {
	switch prefix {
	case PrefixByteCurve:
		if alg == AlgX25519 || alg == AlgXWingMLDSA44 {
			return nil
		}
		return ErrInvalidAlgorithm
	case PrefixBytePrivate:
		switch alg {
		case AlgEd25519, AlgX25519, AlgMLDSA44, AlgMLDSA65, AlgMLDSA87, AlgXWingMLDSA44:
			return nil
		}
		return ErrInvalidAlgorithm
	case PrefixByteOperator, PrefixByteServer, PrefixByteCluster,
		PrefixByteAccount, PrefixByteUser:
		switch alg {
		case AlgEd25519, AlgMLDSA44, AlgMLDSA65, AlgMLDSA87:
			return nil
		}
		return ErrInvalidAlgorithm
	default:
		return ErrInvalidPrefixByte
	}
}

func (p PrefixByte) String() string {
	switch p {
	case PrefixByteOperator:
		return "operator"
	case PrefixByteServer:
		return "server"
	case PrefixByteCluster:
		return "cluster"
	case PrefixByteAccount:
		return "account"
	case PrefixByteUser:
		return "user"
	case PrefixByteSeed:
		return "seed"
	case PrefixBytePrivate:
		return "private"
	case PrefixByteCurve:
		return "curve"
	}
	return "unknown"
}

// CompatibleKeyPair returns an error if the KeyPair doesn't match expected PrefixByte(s).
func CompatibleKeyPair(kp KeyPair, expected ...PrefixByte) error {
	id, err := kp.ID()
	if err != nil {
		return err
	}
	pkType := Prefix(id)
	for _, k := range expected {
		if pkType == k {
			return nil
		}
	}

	return ErrIncompatibleKey
}
