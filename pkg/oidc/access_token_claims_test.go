package oidc_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/MicahParks/keyfunc/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/pkg/oidc"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestAccessTokenClaimExtraction(t *testing.T) {
	client, key := newClaimExtractionClient(t, "https://issuer.example")
	t.Run("preserves arbitrary claims and numeric types", func(t *testing.T) {
		claims := jwt.MapClaims{
			"iss": "https://issuer.example", "sub": "alice", "sid": "session",
			"exp": 4102444800.75, "groups": []any{"users", "engineering"},
			"profile": map[string]any{"enabled": true, "score": 1.25}, "custom": nil,
		}
		verified, err := client.VerifyAccessToken(context.Background(), signClaimExtractionToken(t, key, claims))
		require.NoError(t, err)
		subject, err := verified.GetSubject()
		require.NoError(t, err)
		require.Equal(t, "alice", subject)
		require.Equal(t, "session", verified.SessionID())
		expiresAt, err := verified.GetExpirationTime()
		require.NoError(t, err)
		require.EqualValues(t, 4102444800, expiresAt.Unix())
		require.Equal(t, map[string]any(claims), map[string]any(verified))
	})
	t.Run("preserves malformed map claim errors", func(t *testing.T) {
		// A number that does not fit into a float64 makes the token malformed,
		// also in a claim that nothing validates.
		_, err := client.VerifyAccessToken(context.Background(), signClaimExtractionToken(t, key, jwt.MapClaims{
			"iss": "https://issuer.example", "custom": json.Number("1e1000"),
		}))
		require.ErrorIs(t, err, jwt.ErrTokenMalformed)
		var jsonError *json.UnmarshalTypeError
		require.ErrorAs(t, err, &jsonError)
		require.Equal(t, "number 1e1000", jsonError.Value)
	})
	t.Run("retains empty map for null payload", func(t *testing.T) {
		// Without an issuer requirement a signed null payload is a token without
		// claims. The proxy adds claims to the result, so it must not be nil.
		client, key := newClaimExtractionClient(t, "")
		verified, err := client.VerifyAccessToken(context.Background(), signClaimExtractionToken(t, key, nil))
		require.NoError(t, err)
		require.NotNil(t, verified)
		require.Empty(t, verified)
	})
	t.Run("rejects invalid tokens before extracting map claims", func(t *testing.T) {
		_, otherKey := newClaimExtractionClient(t, "https://issuer.example")
		for _, tt := range []struct {
			name    string
			claims  jwt.MapClaims
			key     *rsa.PrivateKey
			wantErr error
		}{
			{name: "invalid signature", claims: jwt.MapClaims{"iss": "https://issuer.example"}, key: otherKey, wantErr: jwt.ErrTokenSignatureInvalid},
			{name: "invalid issuer", claims: jwt.MapClaims{"iss": "https://other.example"}, key: key, wantErr: jwt.ErrTokenInvalidIssuer},
			{name: "expired", claims: jwt.MapClaims{"iss": "https://issuer.example", "exp": time.Now().Add(-time.Hour).Unix()}, key: key, wantErr: jwt.ErrTokenExpired},
			{name: "not yet valid", claims: jwt.MapClaims{"iss": "https://issuer.example", "nbf": time.Now().Add(time.Hour).Unix()}, key: key, wantErr: jwt.ErrTokenNotValidYet},
		} {
			t.Run(tt.name, func(t *testing.T) {
				verified, err := client.VerifyAccessToken(context.Background(), signClaimExtractionToken(t, tt.key, tt.claims))
				require.ErrorIs(t, err, tt.wantErr)
				require.Empty(t, verified, "unverified claims must not be returned")
			})
		}
	})
}

// The registered claims and the session ID keep the type checks that decoding
// into jwt.RegisteredClaims did, where they differ from jwt.MapClaims.
func TestAccessTokenClaimTypes(t *testing.T) {
	client, key := newClaimExtractionClient(t, "https://issuer.example")
	future := time.Now().Add(time.Hour).Unix()
	for _, tt := range []struct {
		name    string
		claim   string
		value   any
		wantErr error
	}{
		{name: "zero exp is expired, not absent", claim: "exp", value: 0, wantErr: jwt.ErrTokenExpired},
		{name: "null exp is absent", claim: "exp", value: nil},
		{name: "fractional exp", claim: "exp", value: float64(future) + 0.5},
		{name: "quoted exp", claim: "exp", value: strconv.FormatInt(future, 10)},
		{name: "quoted exp is validated", claim: "exp", value: "1", wantErr: jwt.ErrTokenExpired},
		{name: "exp is not a number", claim: "exp", value: "tomorrow", wantErr: jwt.ErrTokenMalformed},
		{name: "exp is a bool", claim: "exp", value: true, wantErr: jwt.ErrTokenMalformed},
		{name: "nbf is an object", claim: "nbf", value: map[string]any{}, wantErr: jwt.ErrTokenMalformed},
		{name: "iat is not a number", claim: "iat", value: "now", wantErr: jwt.ErrTokenMalformed},
		{name: "null sub is absent", claim: "sub", value: nil},
		{name: "sub is a number", claim: "sub", value: 1, wantErr: jwt.ErrTokenMalformed},
		{name: "sid is a number", claim: "sid", value: 1, wantErr: jwt.ErrTokenMalformed},
		{name: "jti is a list", claim: "jti", value: []string{"id"}, wantErr: jwt.ErrTokenMalformed},
		{name: "aud is a number without expected audiences", claim: "aud", value: 1, wantErr: jwt.ErrTokenMalformed},
		{name: "aud list with a number without expected audiences", claim: "aud", value: []any{"opencloud", 1}, wantErr: jwt.ErrTokenMalformed},
		{name: "null aud is absent", claim: "aud", value: nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			claims := jwt.MapClaims{"iss": "https://issuer.example", "exp": future}
			claims[tt.claim] = tt.value
			verified, err := client.VerifyAccessToken(context.Background(), signClaimExtractionToken(t, key, claims))
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				require.Empty(t, verified, "unverified claims must not be returned")
				return
			}
			require.NoError(t, err)
			require.Contains(t, verified, tt.claim)
		})
	}
}

// Claim names are case sensitive. Decoding into jwt.RegisteredClaims matched
// them without regard to case, so "SUB" was the subject and "EXP" the expiry.
func TestAccessTokenClaimNamesAreCaseSensitive(t *testing.T) {
	client, key := newClaimExtractionClient(t, "https://issuer.example")
	verified, err := client.VerifyAccessToken(context.Background(), signClaimExtractionToken(t, key, jwt.MapClaims{
		"iss": "https://issuer.example", "SUB": "alice", "Sid": "session", "EXP": 0, "AUD": 1,
	}))
	require.NoError(t, err)
	subject, err := verified.GetSubject()
	require.NoError(t, err)
	require.Empty(t, subject)
	require.Empty(t, verified.SessionID())
	expiresAt, err := verified.GetExpirationTime()
	require.NoError(t, err)
	require.Nil(t, expiresAt)
	require.Equal(t, "alice", verified["SUB"])
}

func TestAccessTokenClaimsAccessors(t *testing.T) {
	t.Run("empty claims", func(t *testing.T) {
		for _, claims := range []oidc.AccessTokenClaims{nil, {}} {
			subject, err := claims.GetSubject()
			require.NoError(t, err)
			require.Empty(t, subject)
			require.Empty(t, claims.SessionID())
			expiresAt, err := claims.GetExpirationTime()
			require.NoError(t, err)
			require.Nil(t, expiresAt)
			issuedAt, err := claims.GetIssuedAt()
			require.NoError(t, err)
			require.Nil(t, issuedAt)
		}
	})
	t.Run("claims built in code", func(t *testing.T) {
		claims := oidc.AccessTokenClaims{
			"sub": "alice", "sid": "session", "iss": "https://issuer.example",
			"aud": []string{"opencloud"}, "exp": int64(4102444800), "iat": 1700000000, "nbf": json.Number("1700000000"),
		}
		subject, err := claims.GetSubject()
		require.NoError(t, err)
		require.Equal(t, "alice", subject)
		require.Equal(t, "session", claims.SessionID())
		issuer, err := claims.GetIssuer()
		require.NoError(t, err)
		require.Equal(t, "https://issuer.example", issuer)
		audience, err := claims.GetAudience()
		require.NoError(t, err)
		require.Equal(t, jwt.ClaimStrings{"opencloud"}, audience)
		for want, get := range map[int64]func() (*jwt.NumericDate, error){
			4102444800: claims.GetExpirationTime, 1700000000: claims.GetIssuedAt,
		} {
			date, err := get()
			require.NoError(t, err)
			require.Equal(t, want, date.Unix())
		}
		notBefore, err := claims.GetNotBefore()
		require.NoError(t, err)
		require.EqualValues(t, 1700000000, notBefore.Unix())
	})
	t.Run("wrong types", func(t *testing.T) {
		claims := oidc.AccessTokenClaims{"sub": 1, "sid": 1, "exp": "tomorrow", "aud": 1}
		_, err := claims.GetSubject()
		require.ErrorIs(t, err, jwt.ErrInvalidType)
		require.Empty(t, claims.SessionID())
		_, err = claims.GetExpirationTime()
		require.ErrorIs(t, err, jwt.ErrInvalidType)
		_, err = claims.GetAudience()
		require.ErrorIs(t, err, jwt.ErrInvalidType)
	})
}

func BenchmarkVerifyAccessTokenClaims(b *testing.B) {
	client, key := newClaimExtractionClient(b, "https://issuer.example")
	token := signClaimExtractionToken(b, key, jwt.MapClaims{
		"iss": "https://issuer.example", "sub": "alice", "sid": "session",
		"exp": time.Now().Add(time.Hour).Unix(), "preferred_username": "alice",
		"email": "alice@example.com", "groups": []any{"users", "engineering"},
		"profile": map[string]any{"enabled": true, "score": 1.25},
	})
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := client.VerifyAccessToken(ctx, token); err != nil {
			b.Fatal(err)
		}
	}
}

func newClaimExtractionClient(t testing.TB, issuer string) (oidc.OIDCClient, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	jwks := keyfunc.NewGiven(map[string]keyfunc.GivenKey{
		"1": keyfunc.NewGivenRSA(&key.PublicKey, keyfunc.GivenKeyOptions{Algorithm: jwt.SigningMethodRS256.Alg()}),
	})
	client, err := oidc.NewOIDCClient(
		oidc.WithLogger(log.NopLogger()),
		oidc.WithOidcIssuer(issuer),
		oidc.WithAccessTokenVerifyMethod(config.AccessTokenVerificationJWT),
		oidc.WithJWKS(jwks),
		oidc.WithProviderMetadata(&oidc.ProviderMetadata{}),
	)
	require.NoError(t, err)
	return client, key
}

func signClaimExtractionToken(t testing.TB, key *rsa.PrivateKey, claims jwt.MapClaims) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = "1"
	signed, err := token.SignedString(key)
	require.NoError(t, err)
	return signed
}
