package oidc

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// AccessTokenClaims are the claims of an access token. The map keeps every
// claim of the token, the methods give typed access to the registered claims
// and the session ID. It implements jwt.Claims, so the payload of a token is
// decoded only once.
//
// The registered claims and the session ID are type checked while decoding,
// like jwt.RegisteredClaims does: a claim of the wrong type makes the token
// malformed, even if nothing validates the claim afterwards.
type AccessTokenClaims map[string]any

// UnmarshalJSON decodes the payload of a token and rejects registered claims
// of the wrong type.
func (c *AccessTokenClaims) UnmarshalJSON(data []byte) error {
	claims := map[string]any(*c)
	if err := json.Unmarshal(data, &claims); err != nil {
		return err
	}
	*c = claims

	for _, key := range []string{"iss", "sub", "jti", "sid"} {
		if _, err := c.stringClaim(key); err != nil {
			return err
		}
	}
	for _, key := range []string{"exp", "nbf", "iat"} {
		if _, err := c.numericDateClaim(key); err != nil {
			return err
		}
	}
	_, err := c.GetAudience()
	return err
}

// GetExpirationTime implements the jwt.Claims interface.
func (c AccessTokenClaims) GetExpirationTime() (*jwt.NumericDate, error) {
	return c.numericDateClaim("exp")
}

// GetNotBefore implements the jwt.Claims interface.
func (c AccessTokenClaims) GetNotBefore() (*jwt.NumericDate, error) {
	return c.numericDateClaim("nbf")
}

// GetIssuedAt implements the jwt.Claims interface.
func (c AccessTokenClaims) GetIssuedAt() (*jwt.NumericDate, error) {
	return c.numericDateClaim("iat")
}

// GetIssuer implements the jwt.Claims interface.
func (c AccessTokenClaims) GetIssuer() (string, error) {
	return c.stringClaim("iss")
}

// GetSubject implements the jwt.Claims interface.
func (c AccessTokenClaims) GetSubject() (string, error) {
	return c.stringClaim("sub")
}

// GetAudience implements the jwt.Claims interface.
func (c AccessTokenClaims) GetAudience() (jwt.ClaimStrings, error) {
	switch v := c["aud"].(type) {
	case nil:
		return nil, nil
	case string:
		return jwt.ClaimStrings{v}, nil
	case []string:
		return v, nil
	case []any:
		audiences := make(jwt.ClaimStrings, 0, len(v))
		for _, entry := range v {
			audience, ok := entry.(string)
			if !ok {
				return nil, invalidClaimType("aud")
			}
			audiences = append(audiences, audience)
		}
		return audiences, nil
	}
	return nil, invalidClaimType("aud")
}

// SessionID returns the sid claim, it is empty for a token without a session.
func (c AccessTokenClaims) SessionID() string {
	sid, _ := c.stringClaim("sid")
	return sid
}

func (c AccessTokenClaims) stringClaim(key string) (string, error) {
	switch v := c[key].(type) {
	case nil:
		return "", nil
	case string:
		return v, nil
	}
	return "", invalidClaimType(key)
}

// numericDateClaim returns nil for a missing claim or a null. Unlike
// jwt.MapClaims a zero is a date: a token with "exp": 0 is expired and not
// without expiration.
func (c AccessTokenClaims) numericDateClaim(key string) (*jwt.NumericDate, error) {
	var seconds float64
	switch v := c[key].(type) {
	case nil:
		return nil, nil
	case float64:
		seconds = v
	case int64:
		// claims that were built in code and not decoded from a token
		seconds = float64(v)
	case int:
		seconds = float64(v)
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return nil, invalidClaimType(key)
		}
		seconds = f
	case string:
		// jwt.NumericDate accepts a number in quotes, keep doing so
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || !json.Valid([]byte(v)) {
			return nil, invalidClaimType(key)
		}
		seconds = f
	default:
		return nil, invalidClaimType(key)
	}
	whole, frac := math.Modf(seconds)
	return jwt.NewNumericDate(time.Unix(int64(whole), int64(frac*1e9))), nil
}

func invalidClaimType(key string) error {
	return fmt.Errorf("%s is invalid: %w", key, jwt.ErrInvalidType)
}
