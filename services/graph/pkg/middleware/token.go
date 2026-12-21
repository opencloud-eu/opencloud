package middleware

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"

	"github.com/opencloud-eu/opencloud/services/graph/pkg/errorcode"
)

var (
	// ErrInvalidToken is returned when the request token is invalid.
	ErrInvalidToken = "invalid or missing token"
)

// Token provides a middleware to check access secured by a static token.
func Token(token string) func(http.Handler) http.Handler {
	// Compare hashes of the same length, so that the comparison takes the
	// same time whatever the length of the token sent.
	requiredTokenHash := sha256.Sum256([]byte("Bearer " + token))
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if token == "" {
				next.ServeHTTP(w, r)
				return
			}

			header := r.Header.Get("Authorization")

			if header == "" {
				errorcode.InvalidAuthenticationToken.Render(w, r, http.StatusUnauthorized, ErrInvalidToken)
				return
			}

			providedTokenHash := sha256.Sum256([]byte(header))
			if subtle.ConstantTimeCompare(requiredTokenHash[:], providedTokenHash[:]) == 0 {
				errorcode.InvalidAuthenticationToken.Render(w, r, http.StatusUnauthorized, ErrInvalidToken)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
