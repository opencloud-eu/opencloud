package signedurl

import (
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	// DefaultKeyRotationPeriod is how long a derived key pair is used for signing.
	// Verification accepts the key of the current and of the previous period, so a
	// derived key is accepted for at most two periods.
	DefaultKeyRotationPeriod = time.Hour

	// clockSkew is the tolerated clock difference between the signer and the verifier.
	clockSkew = time.Minute

	// KeyIDPrefix marks the key ids of the url signing keys, so they can share a key
	// set with keys for other purposes.
	KeyIDPrefix = "url-"

	// JWKSPath is where the service that signs URLs publishes the public keys as a
	// JSON Web Key Set.
	JWKSPath = "/.well-known/jwks.json"

	// derivedKeyInfo separates the derived url signing keys from any other use of the
	// master secret. Change the version suffix to invalidate all derived keys.
	derivedKeyInfo = "reva signed url ed25519 v1|"
)

// KeyResolver returns the public key for a key id. It is used by verifiers that do
// not know the master secret, e.g. because they only get the published public keys.
type KeyResolver func(kid string) (ed25519.PublicKey, error)

// JWTSignedURL implements the Signer and Verifier interfaces using JWT for signing URLs.
type JWTSignedURL struct {
	JWTOptions

	mu   sync.Mutex
	keys map[int64]ed25519.PrivateKey
}

type claims struct {
	TargetURL string `json:"target_url"`
	jwt.RegisteredClaims
}

// JWTOption defines a single option function.
type JWTOption func(o *JWTOptions)

// JWTOptions defines the available options for this package.
type JWTOptions struct {
	secret       string           // Static HS256 secret, used for signing when no master secret is set and for verifying JWTs without a key id
	masterSecret string           // Secret the rotating key pairs are derived from
	resolver     KeyResolver      // Resolves public keys for verifiers without the master secret
	period       time.Duration    // How long a derived key pair is used for signing
	queryParam   string           // Name of the query parameter for the signature
	now          func() time.Time // Clock, replaceable in tests
}

func NewJWTSignedURL(opts ...JWTOption) (*JWTSignedURL, error) {
	opt := JWTOptions{}
	for _, o := range opts {
		o(&opt)
	}

	if opt.secret == "" && opt.masterSecret == "" && opt.resolver == nil {
		return nil, ErrInvalidKey
	}

	if opt.queryParam == "" {
		opt.queryParam = "oc-jwt-sig"
	}

	if opt.period <= 0 {
		opt.period = DefaultKeyRotationPeriod
	}

	if opt.now == nil {
		opt.now = time.Now
	}

	return &JWTSignedURL{JWTOptions: opt, keys: map[int64]ed25519.PrivateKey{}}, nil
}

// WithSecret sets a static HS256 secret. Without WithDerivedKeys it is used for
// signing and verifying. Otherwise it only verifies JWTs that carry no key id, i.e.
// URLs that were signed before the switch to derived keys.
func WithSecret(secret string) JWTOption {
	return func(o *JWTOptions) {
		o.secret = secret
	}
}

// WithDerivedKeys signs URLs with Ed25519 key pairs that are derived from the master
// secret and change every rotation period. A period of zero uses
// DefaultKeyRotationPeriod.
func WithDerivedKeys(masterSecret string, period time.Duration) JWTOption {
	return func(o *JWTOptions) {
		o.masterSecret = masterSecret
		o.period = period
	}
}

// WithKeyResolver verifies URLs signed with derived keys by looking up their public
// keys, so the verifier does not need the master secret. The period must match the
// one of the signer, zero uses DefaultKeyRotationPeriod.
func WithKeyResolver(resolver KeyResolver, period time.Duration) JWTOption {
	return func(o *JWTOptions) {
		o.resolver = resolver
		o.period = period
	}
}

func WithQueryParam(queryParam string) JWTOption {
	return func(o *JWTOptions) {
		o.queryParam = queryParam
	}
}

// WithClock replaces the clock, for tests.
func WithClock(now func() time.Time) JWTOption {
	return func(o *JWTOptions) {
		o.now = now
	}
}

// keyID returns the key id of the key pair of the given period.
func keyID(period int64) string {
	return KeyIDPrefix + strconv.FormatInt(period, 10)
}

// periodOf returns the number of the rotation period t falls in.
func (j *JWTSignedURL) periodOf(t time.Time) int64 {
	return t.UnixNano() / int64(j.period)
}

// privateKey returns the key pair derived for the given period.
func (j *JWTSignedURL) privateKey(period int64) (ed25519.PrivateKey, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if k, ok := j.keys[period]; ok {
		return k, nil
	}
	seed, err := hkdf.Key(sha256.New, []byte(j.masterSecret), nil, derivedKeyInfo+strconv.FormatInt(period, 10), ed25519.SeedSize)
	if err != nil {
		return nil, err
	}
	k := ed25519.NewKeyFromSeed(seed)
	// keep only the keys of the periods that can still be in use
	for p := range j.keys {
		if p < period-2 || p > period+2 {
			delete(j.keys, p)
		}
	}
	j.keys[period] = k
	return k, nil
}

// PublicKeys returns the public keys of the previous, the current and the next
// period, by key id. Only available with WithDerivedKeys.
func (j *JWTSignedURL) PublicKeys() (map[string]ed25519.PublicKey, error) {
	if j.masterSecret == "" {
		return nil, errors.New("no derived keys configured")
	}
	cur := j.periodOf(j.now())
	keys := make(map[string]ed25519.PublicKey, 3)
	for p := cur - 1; p <= cur+1; p++ {
		k, err := j.privateKey(p)
		if err != nil {
			return nil, err
		}
		keys[keyID(p)] = k.Public().(ed25519.PublicKey)
	}
	return keys, nil
}

// Sign signs a URL using JWT with a specified time-to-live (ttl).
func (j *JWTSignedURL) Sign(unsignedURL, subject string, ttl time.Duration) (string, error) {
	// Re-encode the Query parameters to ensure they are "normalized" (Values.Encode() does return them alphabetically ordered).
	u, err := url.Parse(unsignedURL)
	if err != nil {
		return "", NewSignedURLError(err, "failed to parse url")
	}
	now := j.now()
	query := u.Query()
	u.RawQuery = query.Encode()
	c := claims{
		TargetURL: u.String(),
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
			Issuer:    "reva",
			IssuedAt:  jwt.NewNumericDate(now),
			Subject:   subject,
		},
	}

	var signedToken string
	switch {
	case j.masterSecret != "":
		if subject == "" {
			return "", NewSignedURLError(nil, "subject must not be empty")
		}
		if ttl > j.period {
			return "", NewSignedURLError(nil, "ttl must not exceed the key rotation period")
		}
		period := j.periodOf(now)
		key, err := j.privateKey(period)
		if err != nil {
			return "", fmt.Errorf("deriving signing key failed: %w", err)
		}
		token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, c)
		token.Header["kid"] = keyID(period)
		signedToken, err = token.SignedString(key)
		if err != nil {
			return "", fmt.Errorf("signing failed: %w", err)
		}
	case j.secret != "":
		signedToken, err = jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString([]byte(j.secret))
		if err != nil {
			return "", fmt.Errorf("signing failed: %w", err)
		}
	default:
		return "", NewSignedURLError(nil, "no signing key configured")
	}

	query.Set(j.queryParam, signedToken)
	u.RawQuery = query.Encode()
	return u.String(), nil
}

// keyFor returns the key to verify the token with. Tokens with a key id must be
// signed with a derived Ed25519 key, tokens without one with the static secret.
func (j *JWTSignedURL) keyFor(token *jwt.Token) (any, error) {
	kid, ok := token.Header["kid"]
	if !ok {
		if j.secret == "" {
			return nil, errors.New("missing key id")
		}
		if token.Method != jwt.SigningMethodHS256 {
			return nil, errors.New("unexpected signing method")
		}
		return []byte(j.secret), nil
	}
	if token.Method != jwt.SigningMethodEdDSA {
		return nil, errors.New("unexpected signing method")
	}
	if j.masterSecret == "" && j.resolver == nil {
		return nil, errors.New("unexpected key id")
	}
	s, ok := kid.(string)
	if !ok {
		return nil, errors.New("invalid key id")
	}
	n, ok := strings.CutPrefix(s, KeyIDPrefix)
	if !ok {
		return nil, errors.New("invalid key id")
	}
	period, err := strconv.ParseInt(n, 10, 64)
	if err != nil {
		return nil, errors.New("invalid key id")
	}
	// Accept the key of the current and of the previous period. Tolerate a signer
	// whose clock is slightly ahead and already uses the key of the next period.
	now := j.now()
	if period < j.periodOf(now.Add(-j.period)) || period > j.periodOf(now.Add(clockSkew)) {
		return nil, errors.New("key id out of range")
	}
	if j.masterSecret != "" {
		k, err := j.privateKey(period)
		if err != nil {
			return nil, err
		}
		return k.Public(), nil
	}
	return j.resolver(s)
}

// Verify verifies a signed URL using a JWT. Returns the subject of the JWT if verification is successful.
func (j *JWTSignedURL) Verify(signedURL string) (string, error) {
	u, err := url.Parse(signedURL)
	if err != nil {
		return "", NewSignatureVerificationError(fmt.Errorf("could not parse URL: %w", err))
	}
	query := u.Query()
	tokenString := query.Get(j.queryParam)
	if tokenString == "" {
		return "", NewSignatureVerificationError(errors.New("no signature in url"))
	}
	token, err := jwt.ParseWithClaims(tokenString, &claims{}, j.keyFor,
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg(), jwt.SigningMethodEdDSA.Alg()}),
		jwt.WithTimeFunc(j.now),
	)
	if err != nil {
		return "", NewSignatureVerificationError(err)
	}
	c, ok := token.Claims.(*claims)
	if !ok {
		return "", NewSignatureVerificationError(errors.New("invalid JWT claims"))
	}

	if _, derived := token.Header["kid"]; derived {
		if err := j.validateDerived(c); err != nil {
			return "", NewSignatureVerificationError(err)
		}
	}

	query.Del(j.queryParam)
	u.RawQuery = query.Encode()

	if c.TargetURL != u.String() {
		return "", NewSignatureVerificationError(errors.New("url mismatch"))
	}

	return c.Subject, nil
}

// validateDerived applies the stricter checks to JWTs signed with a derived key.
func (j *JWTSignedURL) validateDerived(c *claims) error {
	if c.Subject == "" {
		return errors.New("missing subject")
	}
	if c.IssuedAt == nil || c.ExpiresAt == nil {
		return errors.New("missing iat or exp")
	}
	if c.IssuedAt.After(j.now().Add(clockSkew)) {
		return errors.New("token used before issued")
	}
	if c.ExpiresAt.Sub(c.IssuedAt.Time) > j.period {
		return errors.New("token lifetime exceeds the key rotation period")
	}
	return nil
}
