package dsig

import (
	"crypto"
	"fmt"
)

// exactPublicKey handles key types whose public representation is a value or a pointer.
func exactPublicKey[T any](key any) (T, bool) {
	pub, ok := key.(T)
	return pub, ok
}

// pointerPublicKey accepts the pointer or value returned by an opaque signer.
func pointerPublicKey[T any](key any) (*T, bool) {
	switch pub := key.(type) {
	case *T:
		return pub, true
	case T:
		return &pub, true
	default:
		return nil, false
	}
}

func signerKey[T any](key any, public func(any) (T, bool)) (crypto.Signer, T, error) {
	var zero T
	signer, ok := key.(crypto.Signer)
	if !ok {
		return nil, zero, fmt.Errorf("expected crypto.Signer, got %T", key)
	}
	raw := signer.Public()
	pub, ok := public(raw)
	if !ok {
		return nil, zero, fmt.Errorf("expected crypto.Signer.Public() to return %T, but got %T", zero, raw)
	}
	return signer, pub, nil
}

func verificationKey[T any](key any, public func(any) (T, bool)) (T, error) {
	if signer, ok := key.(crypto.Signer); ok {
		raw := signer.Public()
		pub, ok := public(raw)
		if !ok {
			var zero T
			return zero, fmt.Errorf("unexpected crypto.Signer.Public() type %T", raw)
		}
		return pub, nil
	}
	pub, ok := public(key)
	if !ok {
		return pub, fmt.Errorf("unexpected public key type %T", key)
	}
	return pub, nil
}
