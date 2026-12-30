# NKeys

[![License Apache 2](https://img.shields.io/badge/License-Apache2-blue.svg)](https://www.apache.org/licenses/LICENSE-2.0)
[![Go Report Card](https://goreportcard.com/badge/github.com/nats-io/nkeys)](https://goreportcard.com/report/github.com/nats-io/nkeys)
[![Build Status](https://github.com/nats-io/nkeys/actions/workflows/release.yaml/badge.svg)](https://github.com/nats-io/nkeys/actions/workflows/release.yaml)
[![GoDoc](https://godoc.org/github.com/nats-io/nkeys?status.svg)](https://godoc.org/github.com/nats-io/nkeys)
[![Coverage Status](https://coveralls.io/repos/github/nats-io/nkeys/badge.svg?branch=main&service=github)](https://coveralls.io/github/nats-io/nkeys?branch=main)

A public-key signature and authenticated encryption key system for the NATS ecosystem, supporting post-quantum ML-DSA and X-Wing alongside classical Ed25519 and X25519.

## About

NKeys provides identity, authentication, authorization, and authenticated encryption keys for NATS entities such as Operators, Accounts, Users, Servers, Clusters, and Curve keys (XKeys).

Originally designed around [Ed25519](https://ed25519.cr.yp.to/) for digital signatures and X25519 (`xkv1` NaCl box) for authenticated curve encryption, NKeys uses a random challenge-response mechanism so NATS servers never store or have access to private keys.

Starting in `v0.5.0`, NKeys extends this design with NIST FIPS 204 **ML-DSA** (`ML-DSA-44`, `ML-DSA-65`, `ML-DSA-87`) for post-quantum digital signatures and **X-Wing + ML-DSA-44** (`xkv2`) for post-quantum authenticated encryption, while maintaining full interoperability with classical Ed25519 and X25519 keys:

- **Classical by default (`v0.5.0`)**: `CreateUser`, `CreateAccount`, `CreateServer`, `CreateCluster`, `CreateOperator`, and `CreatePair` remain on `AlgEd25519`; `CreateCurveKeys` and `CreatePair(PrefixByteCurve)` remain on `AlgX25519` for drop-in `v0.4.x` compatibility.
- **Post-quantum opt-in & transparent decoding**: `AlgMLDSA44`, `AlgMLDSA65`, `AlgMLDSA87`, and `AlgXWingMLDSA44` are created via `CreatePairWithAlg` / `FromRawSeedWithAlg` (temporary `*WithAlg` APIs for `v0.5.x` that will most likely change in `v1.0.0`), and are automatically detected by `FromSeed`, `FromCurveSeed`, `FromPublicKey`, and `Inspect`.
- **Compact 32-byte seeds**: Regardless of algorithm, only a 32-byte seed needs to be stored and kept safe—both the public and private keys are deterministically derived from it.
- **Go requirement**: Requires Go `1.27.0` or later (uses Go standard library `crypto/mldsa`, `crypto/hpke`, `crypto/hkdf`, `crypto/x509`, and `crypto/fips140`).

## Key Format & Algorithms

NKeys encodes raw keys using strict, canonical, unpadded RFC 4648 Base32 with a CRC16-XMODEM checksum and human-readable role prefixes:

| Prefix | Role |
| --- | --- |
| `O` | Operator |
| `A` | Account |
| `U` | User |
| `N` | Server |
| `C` | Cluster |
| `X` | Curve / XKey |
| `P` | Private key |
| `S` | Seed (followed by the role prefix, e.g. `SU…`, `SA…`, `SX…`) |

Classical Ed25519 and X25519 keys keep their original 1-byte key header and 2-byte seed header. Post-quantum keys use a 3-byte key/ID header (`<Role>PQ<Param>`) and 4-byte seed header (`S<Role>PQ<Param>`), where `<Param>` uniquely identifies the algorithm:

| Algorithm | `Alg` Constant | Seed Prefix & Len | Public Key Prefix & Len | Canonical `ID()` Prefix & Len | Private Key Prefix & Len | Sig / Overhead |
| --- | --- | --- | --- | --- | --- | --- |
| **Ed25519** *(default signing)* | `AlgEd25519` | `S<Role>…` (58) | `<Role>…` (56) | `<Role>…` (56, `== PublicKey`) | `P…` (108) | 64 B sig |
| **ML-DSA-44** | `AlgMLDSA44` | `S<Role>PQ2…` (61) | `<Role>PQ2…` (2,108) | `<Role>PQ2…` (60, SHA-256) | `PPQ2…` (60) | 2,420 B sig |
| **ML-DSA-65** | `AlgMLDSA65` | `S<Role>PQ3…` (61) | `<Role>PQ3…` (3,132) | `<Role>PQ3…` (85, SHA-384) | `PPQ3…` (60) | 3,309 B sig |
| **ML-DSA-87** | `AlgMLDSA87` | `S<Role>PQ5…` (61) | `<Role>PQ5…` (4,156) | `<Role>PQ5…` (111, SHA-512) | `PPQ5…` (60) | 4,627 B sig |
| **X25519** *(default curve)* | `AlgX25519` | `SX…` (58) | `X…` (56) | `X…` (56, `== PublicKey`) | `P…` (56) | 44 B (`xkv1`) |
| **X-Wing + ML-DSA-44** | `AlgXWingMLDSA44` | `SXPQW…` (61) | `XPQW…` (4,053) | `XPQW…` (60, SHA-256) | `PPQW…` (60) | 3,560 B (`xkv2`) |

## Public Keys vs. Canonical IDs

Post-quantum public keys are several kilobytes long, which is too large for compact NATS subjects, JWT identifiers, and routing keys. `KeyPair.ID()` provides a compact canonical identifier for every key type:

- **Classical keys (`AlgEd25519`, `AlgX25519`)**: `ID()` equals `PublicKey()` (56 characters).
- **Post-quantum keys (`<Role>PQ<Param>`)**: `ID()` is a domain-separated hash of the full public key: `H(fullPublicKeyHeader3B || rawPubKey)` using SHA-256 (`AlgMLDSA44`, `AlgXWingMLDSA44`), SHA-384 (`AlgMLDSA65`), or SHA-512 (`AlgMLDSA87`).
- **Wire separation**: Post-quantum headers carry an explicit `isID` bit (the 5th Base32 character, index 4, is `Q`/`R` for hash IDs vs. `A`/`B` for full public keys). Full PQ public keys and PQ hash IDs are strictly disjoint:
  - `FromPublicKey` and `IDFromPublicKey` return `ErrKeyIDNotPublicKey` if given a PQ hash ID.
  - `IsValidID` and role-specific validators (`IsValidUserID`, `IsValidAccountID`, `IsValidServerID`, `IsValidClusterID`, `IsValidOperatorID`, `IsValidCurveID`) accept classical public keys and PQ hash IDs, and reject full PQ public keys.
  - `MatchPublicKeyToID(pub, id)` verifies that a full public key corresponds to a given canonical ID.
  - `Algorithm(src)` inspects any encoded seed, private key, public key, or ID and returns its `Alg` (with `Alg.IsPostQuantum()` to distinguish post-quantum from classical algorithms).
  - `SignatureAlgorithms()` lists the algorithms nkeys can sign and verify with (Ed25519, ML-DSA-44/65/87), and `Alg.CanVerify()` reports whether an `Alg` is one of them. Curve algorithms are excluded.
  - `Inspect(src)` classifies any encoded seed, public key, canonical ID, or private key in a single decode, returning its `Kind`, `Role`, and `Alg` (plus `Info.IsID()` and `Info.IsPostQuantum()`).

## Installation

Use the `go` command:

```bash
go get github.com/nats-io/nkeys
```

## `nk` - Command Line Utility

Located under the [`nk`](./nk) directory. See [`nk/README.md`](./nk/README.md) for CLI options and examples.

## Basic API Usage

```go
// Create a new classical Ed25519 User KeyPair (default in v0.5.x).
edUser, err := nkeys.CreateUser()

// Create a post-quantum ML-DSA-44 User KeyPair.
user, err := nkeys.CreatePairWithAlg(nkeys.PrefixByteUser, nkeys.AlgMLDSA44)

// Sign and verify data.
data := []byte("Hello World")
sig, err := user.Sign(data)
err = user.Verify(data, sig)

// Access the encoded seed (derived from 32 bytes of entropy), the only secret that needs to be stored safely.
// seed = "SUPQ2ABAEERCGJBFEYTSQKJKFMWC2LRPGAYTEMZUGU3DOOBZHI5TYPJ6H6KR2"
seed, err := user.Seed()

// Access the compact canonical ID (60 chars for ML-DSA-44) and full public key (2,108 chars).
// id = "UPQ2RSQ2A4EXFRD4A5SX6TABRQH7HDU5QEANGPMO5VNKNLFGAX64RPJW2JBQ"
id, err := user.ID()
publicKey, err := user.PublicKey()

// Verify that a full public key matches an expected canonical ID.
err = nkeys.MatchPublicKeyToID(publicKey, id)

// Reconstruct a signing KeyPair from a seed (auto-detects algorithm).
user, err = nkeys.FromSeed(seed)

// Reconstruct a verification-only KeyPair from a full public key.
pubUser, err := nkeys.FromPublicKey(publicKey)

// Opt into higher post-quantum security tiers (e.g. ML-DSA-65 or ML-DSA-87).
pq87Op, err := nkeys.CreatePairWithAlg(nkeys.PrefixByteOperator, nkeys.AlgMLDSA87)

// Create a KeyPair from your own 32-byte raw seed.
var rawSeed [32]byte
_, err = io.ReadFull(rand.Reader, rawSeed[:])
user2, err := nkeys.FromRawSeedWithAlg(nkeys.PrefixByteUser, nkeys.AlgMLDSA44, rawSeed[:])

// Domain-separated ML-DSA signing (FIPS 204 context strings, 0..255 bytes).
// Prevents signing-oracle and cross-protocol signature reuse; Ed25519 returns
// ErrContextNotSupported for non-empty contexts.
nonceSig, err := user.SignWithContext(nonce, nkeys.ContextClientAuthNonceV1)
err = pubUser.VerifyWithContext(nonce, nonceSig, nkeys.ContextClientAuthNonceV1)
```

### ML-DSA Domain-Separation Context Constants

| Constant | Value | Usage |
|---|---|---|
| `ContextClientAuthNonceV1` | `"NATS client auth nonce v1"` | Client `CONNECT.sig` nonce challenge |
| `ContextLeafAuthNonceV1` | `"NATS leaf auth nonce v1"` | Leafnode `CONNECT.sig` nonce challenge |
| `ContextProxyAuthNonceV1` | `"NATS proxy auth nonce v1"` | Trusted proxy `CONNECT.proxy_sig` challenge |
| *(internal)* | `"NATS nkeys xkv2 sender"` | `xkv2` (`AlgXWingMLDSA44`) sender authentication |
| `""` *(empty)* | `""` | Raw `Sign`/`Verify` (RFC 9964 JWTs and application signatures) |

## Curve Keys / XKeys (`xkv2` and `xkv1`)

Curve keys provide asymmetric authenticated encryption via `Seal` and `Open`:

```go
// Create post-quantum X-Wing + ML-DSA-44 (xkv2) sender and recipient curve keys.
sender, err := nkeys.CreatePairWithAlg(nkeys.PrefixByteCurve, nkeys.AlgXWingMLDSA44)
recipient, err := nkeys.CreatePairWithAlg(nkeys.PrefixByteCurve, nkeys.AlgXWingMLDSA44)

senderPub, err := sender.PublicKey()
recipientPub, err := recipient.PublicKey()

// Encrypt and authenticate a payload for the recipient.
sealed, err := sender.Seal([]byte("secret payload"), recipientPub)

// Decrypt and verify the sender's identity.
plaintext, err := recipient.Open(sealed, senderPub)

// Classical X25519 (xkv1) remains the default for CreateCurveKeys() in v0.5.x.
legacy, err := nkeys.CreateCurveKeys()
```

### `xkv2` Design Summary (`AlgXWingMLDSA44`)

- **Single 32-byte master seed (`SXPQW…`)** expanded via `HKDF-SHA256` into independent `X-Wing` (`MLKEM768-X25519`) and `ML-DSA-44` component seeds.
- **Sign-in-HPKE construction**: HPKE (`MLKEM768-X25519`, `HKDF-SHA256`, `AES-256-GCM`) binds both sender and recipient key digests into the HPKE `info`, exports a 32-byte `authBind` token, signs `authBind || SHA-256(plaintext)` with the sender's `ML-DSA-44` key (FIPS 204 context `"NATS nkeys xkv2 sender"`), and encrypts `signature || plaintext` under `AES-256-GCM` with `aad = "xkv2" || enc`.
- **Wire format**: `"xkv2" (4 B) || enc (1,120 B) || AEAD(sig (2,420 B) || plaintext) (+16 B tag)` = 3,560 bytes of overhead.
- **Security model note**: Unlike `xkv1` (which uses symmetric Diffie-Hellman shared secrets and is deniable), `xkv2` authenticates the sender with a digital signature (`ML-DSA-44`), providing non-deniable sender authentication to a recipient who decrypts the message.
- **`SealWithRand`**: Custom `io.Reader` sources are not supported for `xkv2` and return `ErrCustomEntropyUnsupported` (or `ErrCustomEntropyFIPS` under strict FIPS 140-3). Pass `nil` or use `Seal`.
- **Legacy `xkv1` (`AlgX25519`)**: Remains bit-for-bit wire-compatible with NaCl box (`"xkv1" || nonce (24 B) || box (+16 B tag)`) while using error-returning `crypto/ecdh` X25519 key agreement to reject low-order points.

## Standard PEM & Go `crypto` Interoperability

NKeys provides helpers to convert keys to and from standard RFC 5280 PKIX (`PUBLIC KEY`) and RFC 5958 PKCS#8 (`PRIVATE KEY`) PEM encodings and Go `crypto` types:

- `PublicKeyPEM(kp)` / `FromPublicKeyPEM(prefix, pemBytes)`
- `PrivateKeyPEM(kp)` / `FromPrivateKeyPEM(prefix, pemBytes)` *(uses RFC 9881 seed-only PKCS#8 for ML-DSA)*
- `CryptoPublicKey(kp)` *(returns `ed25519.PublicKey`, `*mldsa.PublicKey`, or `*ecdh.PublicKey`)*
- `CryptoSigner(kp)` *(returns `ed25519.PrivateKey` or `*mldsa.PrivateKey`)*

PEM/PKIX helpers support `AlgEd25519`, `AlgMLDSA44`, `AlgMLDSA65`, `AlgMLDSA87`, and `AlgX25519`. Composite `AlgXWingMLDSA44` keys do not have a standard X.509/PKCS#8 encoding and return `ErrInvalidAlgorithm`.

`FromPrivateKeyPEM` reads ML-DSA private keys in the RFC 9881 seed-only form. OpenSSL's `genpkey` writes the "both" form (seed and expanded key) by default, which Go's `crypto/x509` refuses; convert it first:

```sh
openssl pkey -in key.pem -provparam ml-dsa.output_formats=seed-only -out key-seed.pem
```

When a PEM can't be parsed, the error wraps `ErrInvalidPrivateKey` (or `ErrInvalidPublicKey`) and the underlying `crypto/x509` error, so `errors.Is` still matches and the message says why.

## FIPS 140-3 & Cross-Language Test Vectors

- **FIPS 140-3 (`GODEBUG=fips140=only`)**: `AlgMLDSA44`, `AlgMLDSA65`, `AlgMLDSA87`, `AlgEd25519`, and `AlgXWingMLDSA44` (`xkv2`) run under Go's strict `fips140=only` mode without failing (this describes Go runtime compatibility, not a NIST FIPS 140-3 validation claim for `xkv2` or X-Wing). Classical `xkv1` (`AlgX25519`, including `CreateCurveKeys()`) fails cleanly at key creation in `fips140=only` mode, and caller-supplied entropy readers are rejected with `ErrCustomEntropyFIPS`. *(Note: Go's certified module `GOFIPS140=certified` (`v1.0.0`) does not yet include `crypto/mldsa`, so ML-DSA / X-Wing constructors fail under that module while default Ed25519 signing constructors continue to work.)*
- **Cross-Language Test Vectors**: Deterministic test vectors covering all algorithms, PEM encodings, canonical hash IDs, fixed two-party `xkv2`/`xkv1` decryption vectors, and invalid-input cases are published in [`testvectors/nkeys_pq_vectors.json`](./testvectors/nkeys_pq_vectors.json).

## Upgrading from `v0.4.x` (`v0.5.0` Notes)

- **Go `1.27.0+`** is required.
- **Classical defaults preserved**: `CreateUser`, `CreateAccount`, `CreateServer`, `CreateCluster`, `CreateOperator`, and `CreatePair` keep defaulting to `AlgEd25519`, and `CreateCurveKeys` / `CreatePair(PrefixByteCurve)` keep defaulting to `AlgX25519`. Existing `Encode`, `Decode`, `EncodeSeed`, `DecodeSeed`, and `FromRawSeed` signatures are preserved for classical keys (`Decode` / `DecodeSeed` return `ErrInvalidAlgorithm` on PQ keys).
- **Bounded decoding**: decoding now refuses strings longer than 4,156 characters (the length of an ML-DSA-87 public key, the longest valid key). This applies to `Decode`, `DecodeWithAlg`, `IsValidEncoding`, `Algorithm`, `Prefix`, and `Inspect`; `v0.4.x` had no limit. `Encode` and `EncodeWithAlg` do not enforce it, so they can write a string that `Decode` refuses.
- **Temporary `*WithAlg` APIs**: Algorithm-aware constructors and codecs (`CreatePairWithAlg`, `CreatePairWithAlgAndRand`, `EncodeWithAlg`, `DecodeWithAlg`, `EncodeSeedWithAlg`, `DecodeSeedWithAlg`, `FromRawSeedWithAlg`) are temporary for `v0.5.x` backward compatibility and will most likely change (consolidating into the primary functions) in `v1.0.0`.
- **No cross-version XKey interoperability**: `xkv2` (`AlgXWingMLDSA44`) and `xkv1` (`AlgX25519`) keys cannot seal to or open from each other. Services that need to communicate with existing `xkv1` peers must retain or explicitly create an `AlgX25519` curve key alongside `AlgXWingMLDSA44`.
- **`SealWithRand` on `xkv2`**: Custom `io.Reader` sources are rejected for `AlgXWingMLDSA44` (`ErrCustomEntropyUnsupported`, or `ErrCustomEntropyFIPS` in strict FIPS mode).
- **`KeyPair` interface**: Added `ID() (string, error)`, `Algorithm() Alg`, `SignWithContext(input []byte, context string) ([]byte, error)`, and `VerifyWithContext(input []byte, sig []byte, context string) error`.
- **Strict canonical Base32 decoding**: Wire and validation APIs (`Decode`, `DecodeWithAlg`, `DecodeSeed`, `DecodeSeedWithAlg`, `IsValidEncoding`, `IsValidPublic*Key`, `IsValid*ID`, `IDFromPublicKey`, `MatchPublicKeyToID`) reject non-canonical trailing pad bits, lowercase input, embedded whitespace/newlines, and trailing incomplete Base32 fragments. To keep file and environment loading ergonomic, `FromSeed`, `FromCurveSeed`, `FromPublicKey`, `Inspect`, and `DecodeSeed`/`DecodeSeedWithAlg` trim leading/trailing whitespace before canonical validation (embedded whitespace is still rejected). *(Legacy `xkv1` `Seal`/`Open` retains CR/LF stripping on `AlgX25519` peer public keys for backward compatibility.)*
- **`PrefixByteCurve.String()`**: Now returns `"curve"` (previously `"x25519"`).

## License

Unless otherwise noted, the NATS source files are distributed
under the Apache Version 2.0 license found in the LICENSE file.
