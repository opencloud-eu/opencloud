package middleware

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

type dummyHandler struct{}

func (h dummyHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
}

func TestToken(t *testing.T) {
	tests := []struct {
		name          string
		token         string
		authorization string
		want          int
	}{
		{name: "no token configured", want: http.StatusOK},
		{name: "no token configured, one sent", authorization: "Bearer anything", want: http.StatusOK},
		{name: "no header", token: "test-api-key", want: http.StatusUnauthorized},
		{name: "wrong token", token: "test-api-key", authorization: "Bearer wrong", want: http.StatusUnauthorized},
		{name: "wrong token of the same length", token: "test-api-key", authorization: "Bearer test-api-kez", want: http.StatusUnauthorized},
		{name: "right token with a suffix", token: "test-api-key", authorization: "Bearer test-api-key2", want: http.StatusUnauthorized},
		{name: "right token without the scheme", token: "test-api-key", authorization: "test-api-key", want: http.StatusUnauthorized},
		{name: "right token", token: "test-api-key", authorization: "Bearer test-api-key", want: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := Token(tt.token)(dummyHandler{})

			req := httptest.NewRequest(http.MethodGet, "/token-protected", nil)
			if tt.authorization != "" {
				req.Header.Set("Authorization", tt.authorization)
			}
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)

			if rr.Code != tt.want {
				t.Errorf("got status %d, want %d", rr.Code, tt.want)
			}
		})
	}
}

// TestTokenConcurrentRequests is meant for the race detector (go test -race):
// the middleware must not share state between requests.
func TestTokenConcurrentRequests(t *testing.T) {
	handler := Token("test-api-key")(dummyHandler{})

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/token-protected", nil)
			req.Header.Set("Authorization", "Bearer test-api-key")
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)
			if rr.Code != http.StatusOK {
				t.Errorf("got status %d, want %d", rr.Code, http.StatusOK)
			}
		}()
	}
	wg.Wait()
}
