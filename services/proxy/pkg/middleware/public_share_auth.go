package middleware

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	cs3rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	"github.com/opencloud-eu/opencloud/pkg/log"
	ocmiddleware "github.com/opencloud-eu/opencloud/pkg/middleware"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/webdav"
	"github.com/opencloud-eu/reva/v3/pkg/audit"
	"github.com/opencloud-eu/reva/v3/pkg/auth"
	revactx "github.com/opencloud-eu/reva/v3/pkg/ctx"
	"github.com/opencloud-eu/reva/v3/pkg/logsafe"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/todo/pool"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const (
	headerRevaAccessToken   = revactx.TokenHeader
	headerShareToken        = "public-token"
	basicAuthPasswordPrefix = "password|"
	authenticationType      = "publicshares"

	_paramSignature  = "signature"
	_paramExpiration = "expiration"
)

// PublicShareAuthenticator is the authenticator which can authenticate public share requests.
// It will add the share owner into the request context.
type PublicShareAuthenticator struct {
	Logger              log.Logger
	RevaGatewaySelector pool.Selectable[gateway.GatewayAPIClient]
}

// The archiver is able to create archives from public shares in which case it needs to use the
// PublicShareAuthenticator. It might however also be called using "normal" authentication or
// using signed url, which are handled by other middleware. For this reason we can't just
// handle `/archiver` with the `isPublicPath()` check.
func isPublicShareArchive(r *http.Request) bool {
	if strings.HasPrefix(r.URL.Path, "/archiver") {
		if r.URL.Query().Get(headerShareToken) != "" || r.Header.Get(headerShareToken) != "" {
			return true
		}
	}
	return false
}

// The app open requests can be made in public share contexts. For that the PublicShareAuthenticator needs to
// augment the request context.
// The app open requests can also be made in authenticated context. In these cases the PublicShareAuthenticator
// needs to ignore the request.
func isPublicShareAppOpen(r *http.Request) bool {
	return (strings.HasPrefix(r.URL.Path, "/app/open") || strings.HasPrefix(r.URL.Path, "/app/new")) &&
		(r.URL.Query().Get(headerShareToken) != "" || r.Header.Get(headerShareToken) != "")
}

// The public-files requests can also be made in authenticated context. In these cases the OIDCAuthenticator and
// the BasicAuthenticator needs to ignore the request when the headerShareToken exist.
func isPublicWithShareToken(r *http.Request) bool {
	return isPublicFilesDAVPath(r.URL.Path) &&
		(r.URL.Query().Get(headerShareToken) != "" || r.Header.Get(headerShareToken) != "")
}

func isPublicFilesDAVPath(path string) bool {
	return strings.HasPrefix(path, "/dav/public-files/") || strings.HasPrefix(path, "/remote.php/dav/public-files/")
}

// Authenticate implements the authenticator interface to authenticate requests via public share auth.
func (a PublicShareAuthenticator) Authenticate(r *http.Request) AuthenticationResult {
	if !isPublicPath(r.URL.Path) && !isPublicShareArchive(r) && !isPublicShareAppOpen(r) {
		return NotApplicable()
	}

	query := r.URL.Query()
	shareToken := r.Header.Get(headerShareToken)
	if shareToken == "" {
		shareToken = query.Get(headerShareToken)
	}

	if shareToken == "" {
		// If the share token is not set then we don't need to inject the user to
		// the request context so we can just continue with the request.
		return Succeeded(r)
	}

	var sharePassword string
	if signature := query.Get(_paramSignature); signature != "" {
		expiration := query.Get(_paramExpiration)
		if expiration == "" {
			a.Logger.Warn().Str("signature", signature).Msg("cannot do signature auth without the expiration")
			return publicShareFailure(Failed(), http.StatusUnauthorized)
		}
		sharePassword = strings.Join([]string{"signature", signature, expiration}, "|")
	} else {
		// We can ignore the username since it is always set to "public" in public shares.
		_, password, ok := r.BasicAuth()

		sharePassword = basicAuthPasswordPrefix
		if ok {
			sharePassword += password
		}
	}

	client, err := a.RevaGatewaySelector.Next()
	if err != nil {
		a.Logger.Error().
			Err(err).
			Str("authenticator", "public_share").
			Str("public_share_token", shareToken).
			Str("path", logsafe.Path(r.URL.Path)).
			Msg("could not select next gateway client")
		return publicShareFailure(AuthenticationErrorResult(err), http.StatusInternalServerError)
	}

	// the token lookup behind this call is audited, it needs the client address;
	// AuditContext only runs after the authentication
	auditCtx := audit.ContextSetRequest(r.Context(), audit.RequestContext{ClientAddress: ocmiddleware.ClientAddress(r), AuthMethod: AuthMethodPublicLink, UserAgent: r.UserAgent()})
	authResp, err := client.Authenticate(auditCtx, &gateway.AuthenticateRequest{
		Type:         authenticationType,
		ClientId:     shareToken,
		ClientSecret: sharePassword,
	})

	if err != nil {
		a.Logger.Error().
			Err(err).
			Str("authenticator", "public_share").
			Str("public_share_token", shareToken).
			Str("path", logsafe.Path(r.URL.Path)).
			Msg("failed to authenticate request")
		return publicShareFailure(AuthenticationErrorResult(err), http.StatusInternalServerError)
	}

	code := authResp.GetStatus().GetCode()
	switch code {
	case cs3rpc.Code_CODE_OK:
		if authResp.GetToken() == "" {
			err := errors.New("public share authentication returned no access token")
			a.Logger.Error().Str("authenticator", "public_share").Err(err).Send()
			return publicShareFailure(AuthenticationErrorResult(err), http.StatusInternalServerError)
		}
	case cs3rpc.Code_CODE_PERMISSION_DENIED, cs3rpc.Code_CODE_UNAUTHENTICATED:
		a.Logger.Debug().Str("authenticator", "public_share").Str("status", code.String()).Msg("public share credentials rejected")
		return publicShareFailure(Failed(), http.StatusUnauthorized)
	case cs3rpc.Code_CODE_NOT_FOUND:
		a.Logger.Debug().Str("authenticator", "public_share").Str("status", code.String()).Msg("public share not found")
		return publicShareFailure(Failed(), http.StatusNotFound)
	case cs3rpc.Code_CODE_RESOURCE_EXHAUSTED:
		// too many wrong passwords were sent, the share is blocked for a while
		a.Logger.Debug().Str("authenticator", "public_share").Str("status", code.String()).Msg("public share blocked")
		return publicShareFailure(Failed(), http.StatusTooManyRequests)
	default:
		a.Logger.Error().Str("authenticator", "public_share").Str("status", code.String()).Msg("unexpected public share authentication status")
		return publicShareFailure(AuthenticationErrorResult(fmt.Errorf("unexpected public share authentication status: %s", code)), http.StatusInternalServerError)
	}

	r.Header.Set(headerRevaAccessToken, authResp.GetToken())

	trace.SpanFromContext(r.Context()).SetAttributes(attribute.String("enduser.id", "public"))

	a.Logger.Debug().
		Str("authenticator", "public_share").
		Str("path", logsafe.Path(r.URL.Path)).
		Msg("successfully authenticated request")
	return Succeeded(r)
}

// publicShareFailureDetails carries the response status for a rejected
// public-share request.
type publicShareFailureDetails struct {
	status int
}

func (publicShareFailureDetails) isErrorDetails() {}

// publicShareFailure makes a public-share authentication failure terminal, so
// the request is neither forwarded nor answered with the generic challenge.
func publicShareFailure(result AuthenticationResult, status int) AuthenticationResult {
	result.Terminal = true
	result.ErrorDetails = publicShareFailureDetails{status: status}
	return result
}

// renderPublicShareFailure answers a rejected public-share request. Public-files
// DAV requests get the response Reva's DAV handler would send, as it no longer
// sees requests rejected by the proxy. Other public-share requests (archiver, app
// open/new) get the plain status without an authentication challenge.
func renderPublicShareFailure(w http.ResponseWriter, r *http.Request, failure publicShareFailureDetails) error {
	if failure.status != http.StatusUnauthorized || !isPublicFilesDAVPath(r.URL.Path) {
		w.WriteHeader(failure.status)
		return nil
	}

	if r.URL.Query().Get(_paramSignature) == "" && r.Header.Get("X-Requested-With") != "XMLHttpRequest" {
		w.Header().Add(WwwAuthenticate, auth.Challenge("Basic", r.Host, `charset="UTF-8"`))
	}
	message, code := "No 'Authorization: Basic' header found", "ERR_MISSING_BASIC_AUTH"
	if _, _, ok := r.BasicAuth(); ok {
		message, code = "Username or password was incorrect", "ERR_INVALID_CREDENTIALS"
	}

	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusUnauthorized)
	return webdav.EncodeRevaException(w, webdav.Exception{
		Code:    webdav.SabredavNotAuthenticated,
		Message: message,
	}, code)
}
