package middleware

import (
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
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
var _ = Describe("the response writer of the data gateway", func() {
	DescribeTable("forwards informational responses at once and keeps the final status for later",
		func(written, informational []int, final int) {
			codes := &codesWriter{ResponseWriter: httptest.NewRecorder()}
			rw := &responseWriter{ResponseWriter: codes}
			for _, code := range written {
				rw.WriteHeader(code)
			}

			Expect(codes.codes).To(Equal(informational), "only the informational responses went out")
			Expect(rw.statusCode).To(Equal(final), "the final status is kept for later")

			rw.flush()
			Expect(codes.codes).To(Equal(append(append([]int{}, informational...), final)))
		},
		Entry("100 Continue, then 201",
			[]int{http.StatusContinue, http.StatusCreated}, []int{http.StatusContinue}, http.StatusCreated),
		Entry("several informational responses",
			[]int{http.StatusContinue, http.StatusEarlyHints, http.StatusCreated}, []int{http.StatusContinue, http.StatusEarlyHints}, http.StatusCreated),
		Entry("101 Switching Protocols",
			[]int{http.StatusSwitchingProtocols}, nil, http.StatusSwitchingProtocols),
		Entry("103 Early Hints, then 101",
			[]int{http.StatusEarlyHints, http.StatusSwitchingProtocols}, []int{http.StatusEarlyHints}, http.StatusSwitchingProtocols),
	)
})
