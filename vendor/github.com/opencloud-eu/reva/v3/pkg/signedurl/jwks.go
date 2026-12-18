package signedurl

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// DefaultMinRefreshInterval limits how often a JWKSResolver fetches the keys when
// it sees an unknown key id.
const DefaultMinRefreshInterval = 10 * time.Second

type jwk struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	Alg string `json:"alg"`
	Use string `json:"use"`
	Kid string `json:"kid"`
	X   string `json:"x"`
}

type jwks struct {
	Keys []jwk `json:"keys"`
}

// MarshalJWKS encodes Ed25519 public keys by key id as a JSON Web Key Set (RFC 7517, RFC 8037).
func MarshalJWKS(keys map[string]ed25519.PublicKey) ([]byte, error) {
	set := jwks{Keys: make([]jwk, 0, len(keys))}
	for kid, k := range keys {
		set.Keys = append(set.Keys, jwk{
			Kty: "OKP",
			Crv: "Ed25519",
			Alg: "EdDSA",
			Use: "sig",
			Kid: kid,
			X:   base64.RawURLEncoding.EncodeToString(k),
		})
	}
	sort.Slice(set.Keys, func(a, b int) bool { return set.Keys[a].Kid < set.Keys[b].Kid })
	return json.Marshal(set)
}

// ParseJWKS decodes the Ed25519 signing keys of a JSON Web Key Set. Other keys are skipped.
func ParseJWKS(data []byte) (map[string]ed25519.PublicKey, error) {
	var set jwks
	if err := json.Unmarshal(data, &set); err != nil {
		return nil, fmt.Errorf("could not decode jwks: %w", err)
	}
	keys := make(map[string]ed25519.PublicKey, len(set.Keys))
	for _, k := range set.Keys {
		if k.Kty != "OKP" || k.Crv != "Ed25519" || k.Kid == "" || (k.Use != "" && k.Use != "sig") {
			continue
		}
		x, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil || len(x) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("invalid key %q", k.Kid)
		}
		keys[k.Kid] = ed25519.PublicKey(x)
	}
	return keys, nil
}

// JWKSResolver resolves public keys from a JSON Web Key Set that it fetches on
// demand: when it sees an unknown key id, at most once per minimum refresh interval.
type JWKSResolver struct {
	fetch       func(ctx context.Context) ([]byte, error)
	minInterval time.Duration
	timeout     time.Duration
	now         func() time.Time

	fetchMu   sync.Mutex // serializes fetches
	mu        sync.Mutex // guards keys and lastFetch
	keys      map[string]ed25519.PublicKey
	lastFetch time.Time
}

// NewJWKSResolver returns a resolver that gets the key set from fetch. A
// minInterval of zero uses DefaultMinRefreshInterval.
func NewJWKSResolver(fetch func(ctx context.Context) ([]byte, error), minInterval time.Duration) *JWKSResolver {
	if minInterval <= 0 {
		minInterval = DefaultMinRefreshInterval
	}
	return &JWKSResolver{
		fetch:       fetch,
		minInterval: minInterval,
		timeout:     10 * time.Second,
		now:         time.Now,
		keys:        map[string]ed25519.PublicKey{},
	}
}

// Resolve returns the public key for the key id. It implements KeyResolver.
func (r *JWKSResolver) Resolve(kid string) (ed25519.PublicKey, error) {
	if k, ok := r.lookup(kid); ok {
		return k, nil
	}

	// only one fetch at a time, known keys stay available meanwhile
	r.fetchMu.Lock()
	defer r.fetchMu.Unlock()

	r.mu.Lock()
	if k, ok := r.keys[kid]; ok { // fetched while we waited
		r.mu.Unlock()
		return k, nil
	}
	if !r.lastFetch.IsZero() && r.now().Sub(r.lastFetch) < r.minInterval {
		r.mu.Unlock()
		return nil, errors.New("unknown key id")
	}
	r.lastFetch = r.now()
	r.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), r.timeout)
	defer cancel()
	data, err := r.fetch(ctx)
	if err != nil {
		return nil, fmt.Errorf("could not fetch jwks: %w", err)
	}
	keys, err := ParseJWKS(data)
	if err != nil {
		return nil, err
	}

	r.mu.Lock()
	// replace the set, the signer only publishes the keys that are still in use
	r.keys = keys
	r.mu.Unlock()

	if k, ok := keys[kid]; ok {
		return k, nil
	}
	return nil, errors.New("unknown key id")
}

func (r *JWKSResolver) lookup(kid string) (ed25519.PublicKey, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k, ok := r.keys[kid]
	return k, ok
}
