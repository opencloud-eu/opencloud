package middleware

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/golang-jwt/jwt/v5"
	"github.com/libregraph/lico/identity/clients"

	"github.com/opencloud-eu/opencloud/pkg/log"
)

// requestObject holds the parameter of an OpenID Connect request object
// (the "request" parameter) that this middleware looks at.
type requestObject struct {
	jwt.RegisteredClaims

	RedirectURI string `json:"redirect_uri"`
}

// ValidateRedirectURI is a middleware that rejects requests whose redirect_uri
// is not registered for their client_id, with 400 Bad Request.
//
// The OpenID Connect provider answers some invalid authorization requests with
// a redirect to the redirect_uri before it has checked that URI against the
// client registration, which would let anyone use it to redirect to any URL.
// This middleware checks the URI with the same client registry as the
// provider, so the same rules apply (e.g. any port for the loopback redirect
// URIs of native clients).
//
// It checks the redirect_uri wherever the provider reads it from: the query,
// a form body and a request object, every value of a repeated parameter, and
// parameter names in any case. The client is the client_id parameter or, as
// for token requests, the user name of the Basic authorization.
func ValidateRedirectURI(registry *clients.Registry, logger log.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := r.ParseForm(); err != nil {
				logger.Warn().Err(err).Msg("could not parse the request parameters")
				http.Error(w, "invalid request parameters", http.StatusBadRequest)
				return
			}

			redirectURIs := formValues(r.Form, "redirect_uri")
			for _, rawRequest := range formValues(r.Form, "request") {
				if rawRequest == "" {
					// the provider ignores an empty request object
					continue
				}
				// The provider verifies the signature of the request object
				// itself: only the redirect_uri it may contain is needed here.
				var claims requestObject
				if _, _, err := jwt.NewParser().ParseUnverified(rawRequest, &claims); err != nil {
					logger.Warn().Err(err).Msg("could not parse the request object")
					http.Error(w, "invalid request object", http.StatusBadRequest)
					return
				}
				if claims.RedirectURI != "" {
					redirectURIs = append(redirectURIs, claims.RedirectURI)
				}
			}
			redirectURIs = unique(redirectURIs)
			if len(redirectURIs) == 0 {
				next.ServeHTTP(w, r)
				return
			}

			clientIDs := unique(clientIDs(r))
			if len(clientIDs) == 0 {
				// no client can have registered this URI
				clientIDs = []string{""}
			}
			for _, clientID := range clientIDs {
				for _, rawRedirectURI := range redirectURIs {
					redirectURI, err := url.Parse(rawRedirectURI)
					if err == nil {
						_, err = registry.Lookup(r.Context(), clientID, "", redirectURI, "", true)
					}
					if err != nil {
						logger.Warn().Err(err).Str("client_id", clientID).Str("redirect_uri", rawRedirectURI).
							Msg("rejecting a request with a redirect_uri that is not registered for its client")
						http.Error(w, "invalid redirect_uri", http.StatusBadRequest)
						return
					}
				}
			}

			next.ServeHTTP(w, r)
		})
	}
}

// unique returns the distinct values: each client ID is checked with each
// redirect_uri, so repeated values would multiply the lookups.
func unique(values []string) []string {
	slices.Sort(values)
	return slices.Compact(values)
}

// formValues returns the values of every parameter whose name matches name in
// any case: the provider decodes its parameters regardless of the case of
// their names.
func formValues(form url.Values, name string) []string {
	var values []string
	for key, v := range form {
		if strings.EqualFold(key, name) {
			values = append(values, v...)
		}
	}
	return values
}

// clientIDs returns every client ID the provider might use for the request:
// the last value of each client_id parameter (the provider uses the last one
// of a repeated parameter) or, when there is none, the user name of a Basic
// authorization, as the token endpoint does.
func clientIDs(r *http.Request) []string {
	var ids []string
	for key, values := range r.Form {
		if strings.EqualFold(key, "client_id") && len(values) > 0 {
			ids = append(ids, values[len(values)-1])
		}
	}
	if len(ids) > 0 {
		return ids
	}
	if username, _, ok := r.BasicAuth(); ok {
		if id, err := url.QueryUnescape(username); err == nil && id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}
