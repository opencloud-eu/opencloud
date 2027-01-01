package middleware

import (
	"net/http"

	"github.com/opencloud-eu/opencloud/services/graph/pkg/errorcode"
)

// maxExpandDepth is the number of levels a $expand can be nested, root($expand=permissions) has one
const maxExpandDepth = 5

// LimitExpand rejects requests with a deeply nested $expand. The odata parser reads the
// remaining query again on every level.
func LimitExpand(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		depth := 0
		for _, c := range r.URL.Query().Get("$expand") {
			switch c {
			case '(':
				depth++
			case ')':
				depth--
			}
			if depth > maxExpandDepth {
				errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "$expand is nested too deeply")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
