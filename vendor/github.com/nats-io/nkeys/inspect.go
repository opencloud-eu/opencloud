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
	"crypto/ed25519"
	"strings"
)

// Kind identifies what an encoded nkey string holds.
type Kind uint8

const (
	// KindUnknown is the zero value, returned with an error.
	KindUnknown Kind = iota
	// KindPublic is a full public key.
	KindPublic
	// KindID is a post-quantum hash ID.
	KindID
	// KindSeed is a seed.
	KindSeed
	// KindPrivate is a private key.
	KindPrivate
)

func (k Kind) String() string {
	switch k {
	case KindPublic:
		return "public"
	case KindID:
		return "id"
	case KindSeed:
		return "seed"
	case KindPrivate:
		return "private"
	}
	return "unknown"
}

// Info describes an encoded nkey.
type Info struct {
	Kind Kind
	// Role is the key role (user, account, curve, ...).
	// It is PrefixByteUnknown for private keys, which do not encode a role.
	Role PrefixByte
	Alg  Alg
}

var unknownInfo = Info{
	Kind: KindUnknown,
	Role: PrefixByteUnknown,
	Alg:  AlgUnknown,
}

// IsPostQuantum reports whether the value uses a post-quantum algorithm.
func (i Info) IsPostQuantum() bool {
	return i.Alg.IsPostQuantum()
}

// IsID reports whether the value can be used as a canonical key ID.
// Ed25519 and X25519 public keys are their own ID.
func (i Info) IsID() bool {
	if i.Kind == KindID {
		return true
	}
	return i.Kind == KindPublic && (i.Alg == AlgEd25519 || i.Alg == AlgX25519)
}

// Inspect decodes src once and reports its kind, role and algorithm.
// Leading and trailing whitespace is ignored.
// It checks canonical encoding, checksum, header and payload length, but does not
// parse the key material; use IsValid*ID, IsValidPublic*Key, FromPublicKey, or FromSeed
// for strict wire validation and usable keys. On error, the returned Info has
// KindUnknown, PrefixByteUnknown, and AlgUnknown.
func Inspect(src string) (Info, error) {
	trimmed := strings.TrimSpace(src)
	if len(trimmed) == 0 || len(trimmed) > maxEncodedKeyLen {
		return unknownInfo, ErrInvalidEncoding
	}
	raw, err := decode([]byte(trimmed))
	if err != nil {
		return unknownInfo, err
	}
	defer clear(raw)

	if PrefixByte(raw[0]&0xF8) == PrefixByteSeed {
		role, alg, _, err := decodeSeedRaw(raw)
		if err != nil {
			return unknownInfo, err
		}
		return Info{Kind: KindSeed, Role: role, Alg: alg}, nil
	}

	pre, alg, isID, payload, err := decodeHeader(raw)
	if err != nil {
		return unknownInfo, err
	}
	switch {
	case pre == PrefixBytePrivate:
		want := seedLen
		if alg == AlgEd25519 {
			want = ed25519.PrivateKeySize
		}
		if len(payload) != want {
			return unknownInfo, ErrInvalidPrivateKey
		}
		return Info{Kind: KindPrivate, Role: PrefixByteUnknown, Alg: alg}, nil
	case isID:
		if len(payload) != alg.idDigestSize() {
			return unknownInfo, ErrInvalidID
		}
		return Info{Kind: KindID, Role: pre, Alg: alg}, nil
	default:
		if len(payload) != alg.publicKeySize() {
			return unknownInfo, ErrInvalidPublicKey
		}
		return Info{Kind: KindPublic, Role: pre, Alg: alg}, nil
	}
}
