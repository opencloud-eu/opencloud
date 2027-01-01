package jwsbb

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"fmt"

	"github.com/lestrrat-go/dsig"
	"github.com/lestrrat-go/jwx/v4/internal/keyconv"
	"github.com/lestrrat-go/jwx/v4/internal/okp"
)

// Verify verifies a JWS signature using the specified key and algorithm.
//
// This function loads the verifier registered in the jwsbb package _ONLY_.
// It does not support custom verifiers that the user might have registered.
//
// Deprecated in spirit: in the next major release of jwx (v5), the
// signature of Verify will change to match [VerifyWithOpts], i.e. it
// will accept an additional [crypto.SignerOpts] parameter at the end.
// Callers that need to pass per-call options today should use
// [VerifyWithOpts]; callers that do not can keep using Verify and
// migrate when v5 ships by threading a nil opts argument through at
// the call site.
func Verify(key any, alg string, payload, signature []byte) error {
	return VerifyWithOpts(key, alg, payload, signature, nil)
}

// VerifyWithOpts is like [Verify] but threads an optional
// [crypto.SignerOpts] through to the underlying dsig verifier. See
// [SignWithOpts] for the rationale and the migration story.
func VerifyWithOpts(key any, alg string, payload, signature []byte, opts crypto.SignerOpts) error {
	dsigAlg, ok := GetDsigAlgorithm(alg)
	if !ok {
		// For custom algorithms registered with dsig, JWS name = dsig name
		dsigAlg = alg
	}

	// Get dsig algorithm info to determine key conversion strategy
	dsigInfo, ok := dsig.GetAlgorithmInfo(dsigAlg)
	if !ok {
		return fmt.Errorf(`jwsbb.VerifyWithOpts: dsig algorithm %q not registered`, dsigAlg)
	}

	switch dsigInfo.Family {
	case dsig.HMAC:
		return dispatchHMACVerify(key, dsigAlg, payload, signature)
	case dsig.RSA:
		return dispatchAsymmetricVerify[*rsa.PublicKey](key, dsigAlg, payload, signature, "*rsa.PublicKey", keyconv.RSAPublicKey)
	case dsig.ECDSA:
		return dispatchAsymmetricVerify[*ecdsa.PublicKey](key, dsigAlg, payload, signature, "*ecdsa.PublicKey", keyconv.ECDSAPublicKey)
	case dsig.EdDSAFamily:
		return dispatchEdDSAVerify(key, alg, dsigAlg, payload, signature)
	case dsig.Custom, dsig.MLDSAFamily:
		return dsig.VerifyWithOpts(key, dsigAlg, payload, signature, opts)
	default:
		return fmt.Errorf(`jwsbb.VerifyWithOpts: unsupported dsig algorithm family %q`, dsigInfo.Family)
	}
}

func dispatchHMACVerify(key any, dsigAlg string, payload, signature []byte) error {
	hmackey, err := keyconv.KeyAs[[]byte](key)
	if err != nil {
		return fmt.Errorf(`jwsbb.Verify: invalid key type %T. []byte is required: %w`, key, err)
	}

	return dsig.Verify(hmackey, dsigAlg, payload, signature)
}

func dispatchAsymmetricVerify[P any](key any, dsigAlg string, payload, signature []byte, required string,
	convert func(any) (P, error),
) error {
	// Reject malformed Ed25519 keys before crypto.Signer.Public can panic.
	if err := validateEd25519KeyShape(key); err != nil {
		return fmt.Errorf(`jwsbb.Verify: %w`, err)
	}
	if signer, ok := key.(crypto.Signer); ok {
		if _, ok := signer.Public().(P); ok {
			return dsig.Verify(signer, dsigAlg, payload, signature)
		}
	}
	pubkey, err := convert(key)
	if err != nil {
		return fmt.Errorf(`jwsbb.Verify: invalid key type %T. %s is required: %w`, key, required, err)
	}
	return dsig.Verify(pubkey, dsigAlg, payload, signature)
}

func dispatchEdDSAVerify(key any, jwsAlg, dsigAlg string, payload, signature []byte) error {
	// Note: Extension algorithms (e.g. Ed448) are registered as dsig.Custom family,
	// so they take the dsig.Custom branch in Verify() and never reach this function.

	// A concrete ed25519.PrivateKey satisfies crypto.Signer, but its Public()
	// method panics ("slice bounds out of range") when the key is not exactly
	// ed25519.PrivateKeySize bytes. Reject malformed keys here so we return an
	// error instead of panicking inside the crypto.Signer branch below.
	if err := validateEd25519KeyShape(key); err != nil {
		return fmt.Errorf(`jwsbb.Verify: %w`, err)
	}

	// Try crypto.Signer first (dsig can handle it directly)
	if signer, ok := key.(crypto.Signer); ok {
		// Verify it's an EdDSA key
		if pub, ok := signer.Public().(ed25519.PublicKey); ok {
			// A custom signer may hand back a wrong-length ed25519.PublicKey,
			// which would panic inside dsig. Reject it before any crypto call.
			if err := validateEd25519KeyShape(pub); err != nil {
				return fmt.Errorf(`jwsbb.Verify: %w`, err)
			}
			if err := okp.ValidateEd25519PublicKey(pub); err != nil {
				return fmt.Errorf(`jwsbb.Verify: %w`, err)
			}
			if err := validateEdDSACurve(jwsAlg, pub); err != nil {
				return fmt.Errorf(`jwsbb.Verify: %w`, err)
			}
			return dsig.Verify(signer, dsigAlg, payload, signature)
		}
	}

	// Fall back to concrete key types
	pubkeyPtr, err := keyconv.Ed25519PublicKey(key)
	if err != nil {
		return fmt.Errorf(`jwsbb.Verify: invalid key type %T. ed25519.PublicKey is required: %w`, key, err)
	}
	pubkey := *pubkeyPtr

	if err := okp.ValidateEd25519PublicKey(pubkey); err != nil {
		return fmt.Errorf(`jwsbb.Verify: %w`, err)
	}
	if err := validateEdDSACurve(jwsAlg, pubkey); err != nil {
		return fmt.Errorf(`jwsbb.Verify: %w`, err)
	}

	return dsig.Verify(pubkey, dsigAlg, payload, signature)
}
