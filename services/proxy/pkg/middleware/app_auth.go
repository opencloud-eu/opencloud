package middleware

import (
	"errors"
	"net/http"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	cs3rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	"github.com/opencloud-eu/opencloud/pkg/log"
	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/userroles"
)

// AppAuthAuthenticator defines the app auth authenticator
type AppAuthAuthenticator struct {
	Logger              log.Logger
	RevaGatewaySelector pool.Selectable[gateway.GatewayAPIClient]
	UserRoleAssigner    userroles.UserRoleAssigner
}

// Authenticate implements the authenticator interface to authenticate requests via app auth.
func (m AppAuthAuthenticator) Authenticate(r *http.Request) AuthenticationResult {
	if isPublicPath(r.URL.Path) {
		// The authentication of public path requests is handled by another authenticator.
		// Since we can't guarantee the order of execution of the authenticators, we better
		// implement an early return here for paths we can't authenticate in this authenticator.
		return NotApplicable()
	}

	username, password, ok := r.BasicAuth()
	if !ok {
		return NotApplicable()
	}
	next, err := m.RevaGatewaySelector.Next()
	if err != nil {
		return AuthenticationErrorResult(err)
	}

	authenticateResponse, err := next.Authenticate(r.Context(), &gateway.AuthenticateRequest{
		Type:         "appauth",
		ClientId:     username,
		ClientSecret: password,
	})
	if err != nil {
		return AuthenticationErrorResult(err)
	}
	status := authenticateResponse.GetStatus()
	if status == nil {
		err := errors.New("app authentication returned no status")
		m.Logger.Error().Err(err).Str("clientid", username).Msg("invalid app authentication response")
		return AuthenticationErrorResult(err)
	}
	if status.GetCode() != cs3rpc.Code_CODE_OK {
		m.Logger.Debug().Str("msg", status.GetMessage()).Str("clientid", username).Msg("app auth failed")
		return Failed()
	}

	user := authenticateResponse.GetUser()
	token := authenticateResponse.GetToken()
	if user.GetId().GetOpaqueId() == "" || token == "" {
		err := errors.New("app authentication returned no user ID or access token")
		m.Logger.Error().Err(err).Str("clientid", username).Msg("invalid app authentication response")
		return AuthenticationErrorResult(err)
	}
	if user, err = m.UserRoleAssigner.ApplyUserRole(r.Context(), user); err != nil {
		m.Logger.Error().Err(err).Str("clientid", username).Msg("app auth: failed to load user roles")
		return FailedWithErr(err)
	}

	ctx := revactx.ContextSetUser(r.Context(), user)
	ctx = revactx.ContextSetToken(ctx, token)

	r = r.WithContext(ctx)

	return Succeeded(r)
}
