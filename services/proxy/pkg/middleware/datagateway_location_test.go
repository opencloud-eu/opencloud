package middleware

import (
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A TUS upload created through /data answers with a Location of the data
// provider. The rewritten Location must point to the host the client used, not
// to the host of the data provider that the middleware routed the request to.
func TestDataGatewayTusLocationUsesTheHostOfTheClient(t *testing.T) {
	secret := rand.Text()
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, &transferClaims{
		RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))},
		Target:           "http://storage-users:9158/data/spaces/new-upload",
	}).SignedString([]byte(secret))
	require.NoError(t, err)

	handler := NewDataGatewayMiddleware("/data", secret, time.Minute).Handler(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, "storage-users:9158", r.Host, "the request is routed to the data provider")
			w.Header().Set("Location", "http://storage-users:9158/data/upload-id")
			w.WriteHeader(http.StatusCreated)
		}))

	r := httptest.NewRequest(http.MethodPost, "https://cloud.example.com/data/"+token, nil)
	r.Header.Set("Tus-Resumable", "1.0.0")
	r.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, r)

	require.Equal(t, http.StatusCreated, rec.Code)
	loc, err := url.Parse(rec.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, "https", loc.Scheme)
	assert.Equal(t, "cloud.example.com", loc.Host)
	assert.True(t, strings.HasPrefix(loc.Path, "/data/upload-id/"), "the signed token is appended: %s", loc.Path)
}
