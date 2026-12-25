package middleware

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLimitExpand(t *testing.T) {
	nested := func(depth int) string {
		return strings.Repeat("a($expand=", depth) + "a" + strings.Repeat(")", depth)
	}

	tests := []struct {
		name   string
		expand string
		want   int
	}{
		{"nested", "root($expand=permissions)", http.StatusOK},
		{"at the limit", nested(maxExpandDepth), http.StatusOK},
		{"above the limit", nested(maxExpandDepth + 1), http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
			r := httptest.NewRequest(http.MethodGet, "/graph/v1.0/me?$expand="+url.QueryEscape(tt.expand), nil)
			w := httptest.NewRecorder()

			LimitExpand(next).ServeHTTP(w, r)

			assert.Equal(t, tt.want, w.Code)
		})
	}
}
