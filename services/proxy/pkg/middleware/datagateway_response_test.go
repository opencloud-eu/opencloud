package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

// codesWriter records the status codes that are written to it.
type codesWriter struct {
	http.ResponseWriter
	codes []int
}

func (w *codesWriter) WriteHeader(code int) {
	w.codes = append(w.codes, code)
}

// Informational responses go out right away, the final status waits until
// the Location could be rewritten. 101 Switching Protocols is a final status.
func TestDataGatewayResponseWriterForwardsInformationalResponses(t *testing.T) {
	for _, tc := range []struct {
		name          string
		written       []int
		informational []int
		final         int
	}{
		{"100 Continue, then 201", []int{http.StatusContinue, http.StatusCreated}, []int{http.StatusContinue}, http.StatusCreated},
		{"several informational responses", []int{http.StatusContinue, http.StatusEarlyHints, http.StatusCreated}, []int{http.StatusContinue, http.StatusEarlyHints}, http.StatusCreated},
		{"101 Switching Protocols", []int{http.StatusSwitchingProtocols}, nil, http.StatusSwitchingProtocols},
		{"103 Early Hints, then 101", []int{http.StatusEarlyHints, http.StatusSwitchingProtocols}, []int{http.StatusEarlyHints}, http.StatusSwitchingProtocols},
	} {
		t.Run(tc.name, func(t *testing.T) {
			codes := &codesWriter{ResponseWriter: httptest.NewRecorder()}
			rw := &responseWriter{ResponseWriter: codes}
			for _, code := range tc.written {
				rw.WriteHeader(code)
			}

			assert.Equal(t, tc.informational, codes.codes, "only the informational responses went out")
			assert.Equal(t, tc.final, rw.statusCode, "the final status is kept for later")

			rw.flush()
			assert.Equal(t, append(tc.informational, tc.final), codes.codes)
		})
	}
}
