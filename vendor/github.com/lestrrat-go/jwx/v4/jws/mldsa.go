//go:build go1.27

package jws

import (
	"bytes"
	"crypto/mldsa"
	"fmt"

	"github.com/lestrrat-go/jwx/v4/jwa"
	"github.com/lestrrat-go/jwx/v4/jwk"
	"github.com/lestrrat-go/jwx/v4/jws/internal/keyalg"
	"github.com/lestrrat-go/jwx/v4/jws/jwsbb"
)

// ML-DSA (FIPS 204) is available from Go 1.27, when crypto/mldsa joined the
// standard library. On Go 1.26 these algorithms are not registered.
func init() {
	for _, entry := range []struct {
		alg    jwa.SignatureAlgorithm
		params mldsa.Parameters
	}{{jwa.MLDSA44(), mldsa.MLDSA44()}, {jwa.MLDSA65(), mldsa.MLDSA65()}, {jwa.MLDSA87(), mldsa.MLDSA87()}} {
		alg, params := entry.alg, entry.params
		// dsig owns the algorithm and parameter-set checks. Its names match JOSE.
		if err := RegisterSigner(alg, mldsaSigner{params: params}); err != nil {
			panic(fmt.Sprintf("jws: failed to register signer for %s: %s", params, err))
		}
		if err := RegisterVerifier(alg, mldsaVerifier{params: params}); err != nil {
			panic(fmt.Sprintf("jws: failed to register verifier for %s: %s", params, err))
		}
		if err := RegisterAlgorithmForKeyType(jwa.AKP(), alg); err != nil {
			panic(fmt.Sprintf("jws: failed to associate %s with the AKP key type: %s", params, err))
		}
	}
}

func mldsaRawKey[T any](key any, params mldsa.Parameters, field string,
	construct func(mldsa.Parameters, []byte) (T, error),
) (any, error) {
	if k, ok := key.(jwk.Key); ok {
		if k.KeyType() != jwa.AKP() {
			return nil, fmt.Errorf("expected AKP key type, got %s", k.KeyType())
		}
		alg, ok := k.Algorithm()
		if !ok {
			return nil, fmt.Errorf("AKP key is missing the required alg field")
		}
		if alg.String() != params.String() {
			return nil, fmt.Errorf("ML-DSA parameter set mismatch: key is %s, algorithm is %s", alg, params)
		}
		value, ok := k.Field(field)
		if !ok {
			return nil, fmt.Errorf("AKP key does not contain the %q field", field)
		}
		encoded, ok := value.([]byte)
		if !ok {
			return nil, fmt.Errorf("AKP key %q field is %T, expected []byte", field, value)
		}
		raw, err := construct(params, encoded)
		if err != nil {
			return nil, fmt.Errorf("failed to construct ML-DSA key from %q: %w", field, err)
		}
		return raw, nil
	}
	// dsig may call Public on an Ed25519 private key, which panics if it is short.
	if err := keyalg.ValidateEd25519KeyShape(key); err != nil {
		return nil, err
	}
	return key, nil
}

type mldsaSigner struct{ params mldsa.Parameters }

func (s mldsaSigner) Sign(key any, payload []byte) ([]byte, error) {
	raw, err := mldsaRawKey(key, s.params, jwk.AKPPrivKey, mldsa.NewPrivateKey)
	if err != nil {
		return nil, fmt.Errorf("mldsa.Sign: %w", err)
	}
	if k, ok := key.(jwk.Key); ok {
		pub, ok := k.Field(jwk.AKPPubKey)
		if !ok {
			return nil, fmt.Errorf(`mldsa.Sign: AKP key does not contain the "pub" field`)
		}
		pubBytes, ok := pub.([]byte)
		if !ok {
			return nil, fmt.Errorf(`mldsa.Sign: AKP key "pub" field is %T, expected []byte`, pub)
		}
		// The private seed determines the public key; reject an inconsistent JWK.
		privateKey, ok := raw.(*mldsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("mldsa.Sign: unexpected constructed key type %T", raw)
		}
		if !bytes.Equal(privateKey.PublicKey().Bytes(), pubBytes) {
			return nil, fmt.Errorf(`mldsa.Sign: AKP key "pub" does not match the public key derived from "priv"`)
		}
	}
	return jwsbb.Sign(raw, s.params.String(), payload, nil)
}

type mldsaVerifier struct{ params mldsa.Parameters }

func (v mldsaVerifier) Verify(key any, payload, signature []byte) error {
	key, err := mldsaRawKey(key, v.params, jwk.AKPPubKey, mldsa.NewPublicKey)
	if err != nil {
		return fmt.Errorf("mldsa.Verify: %w", err)
	}
	return jwsbb.Verify(key, v.params.String(), payload, signature)
}
