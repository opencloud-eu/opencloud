package dsig

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"fmt"
	"io"
)

// Sign generates a digital signature using the specified key and algorithm.
//
// rr is an io.Reader that provides randomness for signing. If rr is nil, it defaults to rand.Reader.
// Not all algorithms require this parameter, but it is included for consistency.
// 99% of the time, you can pass nil for rr, and it will work fine.
//
// Deprecated in spirit: in the next major release of dsig (v2), the
// signature of Sign will change to match [SignWithOpts], i.e. it will
// accept an additional [crypto.SignerOpts] parameter immediately before
// rr. Callers that need to pass per-call options today should use
// [SignWithOpts]; callers that do not can keep using Sign and migrate
// when v2 ships by threading a nil opts argument through at the call
// site.
func Sign(key any, alg string, payload []byte, rr io.Reader) ([]byte, error) {
	return SignWithOpts(key, alg, payload, nil, rr)
}

// SignWithOpts is like [Sign] but threads an optional [crypto.SignerOpts]
// through to the underlying signer. For built-in families (HMAC, RSA,
// ECDSA, EdDSA) the opts argument is ignored — those algorithms have no
// per-call options the dsig layer understands. For Custom-family
// algorithms whose Meta implements [SignerWithOpts], the opts are
// forwarded; otherwise the plain [Signer.Sign] method is called and
// opts are dropped.
//
// This function exists as a transitional API. In the next major release
// of dsig (v2) it will be removed and its signature will become the
// canonical shape of [Sign]. Code that uses SignWithOpts today will need
// a mechanical rename to Sign (and nothing else) when v2 ships.
func SignWithOpts(key any, alg string, payload []byte, opts crypto.SignerOpts, rr io.Reader) ([]byte, error) {
	info, ok := GetAlgorithmInfo(alg)
	if !ok {
		return nil, fmt.Errorf(`dsig.SignWithOpts: unsupported signature algorithm %q`, alg)
	}

	switch info.Family {
	case HMAC:
		return dispatchHMACSign(key, info, payload)
	case RSA:
		return dispatchRSASign(key, info, payload, rr)
	case ECDSA:
		return dispatchECDSASign(key, info, payload, rr)
	case EdDSAFamily:
		return dispatchEdDSASign(key, info, payload, rr)
	case Custom, MLDSAFamily:
		return dispatchMetaSign(key, info, payload, opts, rr)
	default:
		return nil, fmt.Errorf(`dsig.SignWithOpts: unsupported signature family %q`, info.Family)
	}
}

func dispatchHMACSign(key any, info AlgorithmInfo, payload []byte) ([]byte, error) {
	meta, ok := info.Meta.(HMACFamilyMeta)
	if !ok {
		return nil, fmt.Errorf(`dsig.Sign: invalid HMAC metadata`)
	}

	var hmackey []byte
	if err := toHMACKey(&hmackey, key); err != nil {
		return nil, fmt.Errorf(`dsig.Sign: %w`, err)
	}
	return SignHMAC(hmackey, payload, meta.HashFunc)
}

func dispatchRSASign(key any, info AlgorithmInfo, payload []byte, rr io.Reader) ([]byte, error) {
	meta, ok := info.Meta.(RSAFamilyMeta)
	if !ok {
		return nil, fmt.Errorf(`dsig.Sign: invalid RSA metadata`)
	}
	signer, _, err := signerKey(key, pointerPublicKey[rsa.PublicKey])
	if err != nil {
		return nil, fmt.Errorf(`dsig.Sign: %w`, err)
	}
	return SignCryptoSigner(signer, payload, meta.Hash, rsaSignerOptions(meta), rr)
}

func dispatchEdDSASign(key any, _ AlgorithmInfo, payload []byte, rr io.Reader) ([]byte, error) {
	signer, _, err := signerKey(key, exactPublicKey[ed25519.PublicKey])
	if err != nil {
		return nil, fmt.Errorf(`dsig.Sign: %w`, err)
	}
	return SignCryptoSigner(signer, payload, crypto.Hash(0), crypto.Hash(0), rr)
}

func dispatchECDSASign(key any, info AlgorithmInfo, payload []byte, rr io.Reader) ([]byte, error) {
	meta, ok := info.Meta.(ECDSAFamilyMeta)
	if !ok {
		return nil, fmt.Errorf(`dsig.Sign: invalid ECDSA metadata`)
	}
	signer, pub, err := signerKey(key, pointerPublicKey[ecdsa.PublicKey])
	if err != nil {
		return nil, fmt.Errorf(`dsig.Sign: %w`, err)
	}
	signed, err := SignCryptoSigner(signer, payload, meta.Hash, meta.Hash, rr)
	if err != nil {
		return nil, fmt.Errorf(`dsig.Sign: %w`, err)
	}
	return packECDSASignerSignature(pub, signed)
}

func dispatchMetaSign(key any, info AlgorithmInfo, payload []byte, opts crypto.SignerOpts, rr io.Reader) ([]byte, error) {
	if signer, ok := info.Meta.(SignerWithOpts); ok {
		return signer.SignWithOpts(key, payload, opts, rr)
	}
	signer, ok := info.Meta.(Signer)
	if !ok {
		return nil, fmt.Errorf(`dsig.Sign: algorithm has no signer registered`)
	}
	return signer.Sign(key, payload, rr)
}

// SignDigest generates a digital signature from a pre-computed digest.
//
// For RSA/ECDSA, digest is the hash of the signing input and key is the
// private key used for signing.
//
// For HMAC, the digest must be the pre-computed MAC (i.e. the output of
// hmac.New(hashFunc, key) after writing the signing input). The digest IS
// the signature, so it is returned as-is.
//
// EdDSA and Custom families are not supported and return an error.
//
// rr is an io.Reader that provides randomness for signing. If rr is nil,
// it defaults to rand.Reader.
//
// Deprecated in spirit: in the next major release of dsig (v2), the
// signature of SignDigest will gain a [crypto.SignerOpts] parameter to
// align with [Sign]. No SignDigestWithOpts shim exists in v1 because
// Custom-family algorithms (the only ones that would benefit from
// per-call opts) are rejected outright today; once a DigestSigner
// interface for the Custom family is added, the opts parameter will
// appear at the same time.
func SignDigest(key any, alg string, digest []byte, rr io.Reader) ([]byte, error) {
	info, ok := GetAlgorithmInfo(alg)
	if !ok {
		return nil, fmt.Errorf(`dsig.SignDigest: unsupported signature algorithm %q`, alg)
	}

	switch info.Family {
	case HMAC:
		// The caller already computed the HMAC (which incorporates the key)
		// and passed it as digest. The digest IS the signature.
		return digest, nil
	case RSA:
		return dispatchRSASignDigest(key, info, digest, rr)
	case ECDSA:
		return dispatchECDSASignDigest(key, info, digest, rr)
	case EdDSAFamily:
		return nil, fmt.Errorf(`dsig.SignDigest: EdDSA does not support digest-based signing`)
	case Custom:
		return nil, fmt.Errorf(`dsig.SignDigest: custom algorithms do not support digest-based signing`)
	case MLDSAFamily:
		// ML-DSA's pre-hashed mode takes a mu representative. That is a
		// different thing from a plain digest; pass mu to Sign with
		// crypto.MLDSAMu.
		return nil, fmt.Errorf(`dsig.SignDigest: ML-DSA does not support digest-based signing`)
	default:
		return nil, fmt.Errorf(`dsig.SignDigest: unsupported signature family %q`, info.Family)
	}
}

func dispatchRSASignDigest(key any, info AlgorithmInfo, digest []byte, rr io.Reader) ([]byte, error) {
	meta, ok := info.Meta.(RSAFamilyMeta)
	if !ok {
		return nil, fmt.Errorf(`dsig.SignDigest: invalid RSA metadata`)
	}
	signer, _, err := signerKey(key, pointerPublicKey[rsa.PublicKey])
	if err != nil {
		return nil, fmt.Errorf(`dsig.SignDigest: %w`, err)
	}
	if rr == nil {
		rr = rand.Reader
	}
	return signer.Sign(rr, digest, rsaSignerOptions(meta))
}

func dispatchECDSASignDigest(key any, info AlgorithmInfo, digest []byte, rr io.Reader) ([]byte, error) {
	meta, ok := info.Meta.(ECDSAFamilyMeta)
	if !ok {
		return nil, fmt.Errorf(`dsig.SignDigest: invalid ECDSA metadata`)
	}
	signer, pub, err := signerKey(key, pointerPublicKey[ecdsa.PublicKey])
	if err != nil {
		return nil, fmt.Errorf(`dsig.SignDigest: %w`, err)
	}
	if rr == nil {
		rr = rand.Reader
	}
	signed, err := signer.Sign(rr, digest, meta.Hash)
	if err != nil {
		return nil, fmt.Errorf(`dsig.SignDigest: failed to sign digest using crypto.Signer: %w`, err)
	}
	return packECDSASignerSignature(pub, signed)
}
