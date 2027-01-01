package jwsbb

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"fmt"
	"io"

	"github.com/lestrrat-go/dsig"
	"github.com/lestrrat-go/jwx/v4/internal/keyconv"
)

// Sign generates a JWS signature using the specified key and algorithm.
//
// This function loads the signer registered in the jwsbb package _ONLY_.
// It does not support custom signers that the user might have registered.
//
// rr is an io.Reader that provides randomness for signing. If rr is nil, it defaults to rand.Reader.
// Not all algorithms require this parameter, but it is included for consistency.
// 99% of the time, you can pass nil for rr, and it will work fine.
//
// Deprecated in spirit: in the next major release of jwx (v5), the
// signature of Sign will change to match [SignWithOpts], i.e. it will
// accept an additional [crypto.SignerOpts] parameter immediately before
// rr. Callers that need to pass per-call options today should use
// [SignWithOpts]; callers that do not can keep using Sign and migrate
// when v5 ships by threading a nil opts argument through at the call
// site.
func Sign(key any, alg string, payload []byte, rr io.Reader) ([]byte, error) {
	return SignWithOpts(key, alg, payload, nil, rr)
}

// SignWithOpts is like [Sign] but threads an optional
// [crypto.SignerOpts] through to the underlying dsig signer. The
// canonical use case is composite ML-DSA signatures, where a per-call
// domain-separation context (`*mldsa.Options`) must reach
// `filippo.io/mldsa` via the `dsig.SignerWithOpts` interface
// implemented by `github.com/jwx-go/mldsa/v4`. For built-in families
// (HMAC, RSA, ECDSA, EdDSA) the opts argument is ignored.
//
// This function exists as a transitional API. In the next major release
// of jwx (v5) it will be removed and its signature will become the
// canonical shape of [Sign]. Code that uses SignWithOpts today will
// need a mechanical rename to Sign (and nothing else) when v5 ships.
func SignWithOpts(key any, alg string, payload []byte, opts crypto.SignerOpts, rr io.Reader) ([]byte, error) {
	dsigAlg, ok := GetDsigAlgorithm(alg)
	if !ok {
		// For custom algorithms registered with dsig, JWS name = dsig name
		dsigAlg = alg
	}

	// Get dsig algorithm info to determine key conversion strategy
	dsigInfo, ok := dsig.GetAlgorithmInfo(dsigAlg)
	if !ok {
		return nil, fmt.Errorf(`jwsbb.SignWithOpts: dsig algorithm %q not registered`, dsigAlg)
	}

	switch dsigInfo.Family {
	case dsig.HMAC:
		return dispatchHMACSign(key, dsigAlg, payload)
	case dsig.RSA:
		return dispatchAsymmetricSign[*rsa.PublicKey, *rsa.PrivateKey](key, dsigAlg, payload, rr, "*rsa.PrivateKey")
	case dsig.ECDSA:
		// RFC 7518 curve binding is opt-in at the jws layer via WithStrictECDSA.
		// This raw building block has always allowed mismatched curves.
		return dispatchAsymmetricSign[*ecdsa.PublicKey, *ecdsa.PrivateKey](key, dsigAlg, payload, rr, "*ecdsa.PrivateKey")
	case dsig.EdDSAFamily:
		return dispatchEdDSASign(key, alg, dsigAlg, payload, rr)
	case dsig.Custom, dsig.MLDSAFamily:
		return dsig.SignWithOpts(key, dsigAlg, payload, opts, rr)
	default:
		return nil, fmt.Errorf(`jwsbb.SignWithOpts: unsupported dsig algorithm family %q`, dsigInfo.Family)
	}
}

func dispatchHMACSign(key any, dsigAlg string, payload []byte) ([]byte, error) {
	hmackey, err := keyconv.KeyAs[[]byte](key)
	if err != nil {
		return nil, fmt.Errorf(`jwsbb.Sign: invalid key type %T. []byte is required: %w`, key, err)
	}

	return dsig.Sign(hmackey, dsigAlg, payload, nil)
}

func dispatchAsymmetricSign[P, K any](key any, dsigAlg string, payload []byte, rr io.Reader, required string) ([]byte, error) {
	// Reject malformed Ed25519 keys before crypto.Signer.Public can panic.
	if err := validateEd25519KeyShape(key); err != nil {
		return nil, fmt.Errorf(`jwsbb.Sign: %w`, err)
	}
	if signer, ok := key.(crypto.Signer); ok {
		if _, ok := signer.Public().(P); ok {
			return dsig.Sign(signer, dsigAlg, payload, rr)
		}
	}
	privkey, err := keyconv.KeyAs[K](key)
	if err != nil {
		return nil, fmt.Errorf(`jwsbb.Sign: invalid key type %T. %s is required: %w`, key, required, err)
	}
	return dsig.Sign(privkey, dsigAlg, payload, rr)
}

func dispatchEdDSASign(key any, jwsAlg, dsigAlg string, payload []byte, rr io.Reader) ([]byte, error) {
	// Note: Extension algorithms (e.g. Ed448) are registered as dsig.Custom family,
	// so they take the dsig.Custom branch in Sign() and never reach this function.

	// A concrete ed25519.PrivateKey satisfies crypto.Signer, but its Public()
	// method panics ("slice bounds out of range") when the key is not exactly
	// ed25519.PrivateKeySize bytes. Reject malformed keys here so we return an
	// error instead of panicking inside the crypto.Signer branch below.
	if err := validateEd25519KeyShape(key); err != nil {
		return nil, fmt.Errorf(`jwsbb.Sign: %w`, err)
	}

	// Try crypto.Signer first (dsig can handle it directly)
	if signer, ok := key.(crypto.Signer); ok {
		// Verify it's an EdDSA key
		if pub, ok := signer.Public().(ed25519.PublicKey); ok {
			// A custom signer may hand back a wrong-length ed25519.PublicKey,
			// which would panic inside dsig. Reject it before any crypto call.
			if err := validateEd25519KeyShape(pub); err != nil {
				return nil, fmt.Errorf(`jwsbb.Sign: %w`, err)
			}
			if err := validateEdDSACurve(jwsAlg, pub); err != nil {
				return nil, fmt.Errorf(`jwsbb.Sign: %w`, err)
			}
			return dsig.Sign(signer, dsigAlg, payload, rr)
		}
	}

	// Fall back to concrete key types
	privkeyPtr, err := keyconv.Ed25519PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf(`jwsbb.Sign: invalid key type %T. ed25519.PrivateKey is required: %w`, key, err)
	}
	privkey := *privkeyPtr

	if err := validateEdDSACurve(jwsAlg, privkey.Public()); err != nil {
		return nil, fmt.Errorf(`jwsbb.Sign: %w`, err)
	}

	return dsig.Sign(privkey, dsigAlg, payload, rr)
}
