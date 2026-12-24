package debug

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestConfigDumpRequiresToken(t *testing.T) {
	dump := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("{}"))
	})

	tests := []struct {
		name          string
		token         string
		authorization string
		noDump        bool
		want          int
	}{
		{name: "no token configured", want: http.StatusOK},
		{name: "token configured, none sent", token: "secret", want: http.StatusUnauthorized},
		{name: "token configured, wrong one sent", token: "secret", authorization: "Bearer wrong", want: http.StatusUnauthorized},
		{name: "token configured, right one sent", token: "secret", authorization: "Bearer secret", want: http.StatusOK},
		{name: "no config dump, right token sent", token: "secret", authorization: "Bearer secret", noDump: true, want: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var handler http.Handler = dump
			if tt.noDump {
				handler = nil
			}
			srv := NewService(Token(tt.token), ConfigDump(handler))

			req := httptest.NewRequest(http.MethodGet, "/config", nil)
			if tt.authorization != "" {
				req.Header.Set("Authorization", tt.authorization)
			}
			rec := httptest.NewRecorder()
			srv.Handler.ServeHTTP(rec, req)

			if rec.Code != tt.want {
				t.Errorf("got status %d, want %d", rec.Code, tt.want)
			}
		})
	}
}
