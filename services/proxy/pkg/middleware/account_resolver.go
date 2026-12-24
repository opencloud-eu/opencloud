package middleware

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	tenantpb "github.com/cs3org/go-cs3apis/cs3/identity/tenant/v1beta1"
	rpcpb "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	"github.com/jellydator/ttlcache/v3"
	"github.com/opencloud-eu/opencloud/reva/pkg/audit"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/router"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/user/backend"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/userroles"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	cs3user "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	ocevents "github.com/opencloud-eu/opencloud/pkg/events"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/pkg/oidc"
	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
)

// AccountResolver provides a middleware which mints a jwt and adds it to the proxied request based
// on the oidc-claims
func AccountResolver(optionSetters ...Option) func(next http.Handler) http.Handler {
	options := newOptions(optionSetters...)
	logger := options.Logger
	tracer := getTraceProvider(options).Tracer("proxy.middleware.account_resolver")

	lastGroupSyncCache := ttlcache.New(
		ttlcache.WithTTL[string, struct{}](5*time.Minute),
		ttlcache.WithDisableTouchOnHit[string, struct{}](),
	)
	go lastGroupSyncCache.Start()

	tenantIDCache := ttlcache.New(
		ttlcache.WithTTL[string, string](10*time.Minute),
		ttlcache.WithDisableTouchOnHit[string, string](),
	)
	go tenantIDCache.Start()

	return func(next http.Handler) http.Handler {
		return &accountResolver{
			next:                   next,
			logger:                 logger,
			tracer:                 tracer,
			userProvider:           options.UserProvider,
			userOIDCClaim:          options.UserOIDCClaim,
			userCS3Claim:           options.UserCS3Claim,
			tenantOIDCClaim:        options.TenantOIDCClaim,
			pictureClaim:           options.PictureClaim,
			tenantIDMappingEnabled: options.TenantIDMappingEnabled,
			gatewaySelector:        options.RevaGatewaySelector,
			serviceAccount:         options.ServiceAccount,
			userRoleAssigner:       options.UserRoleAssigner,
			autoProvisionAccounts:  options.AutoprovisionAccounts,
			multiTenantEnabled:     options.MultiTenantEnabled,
			lastGroupSyncCache:     lastGroupSyncCache,
			tenantIDCache:          tenantIDCache,
			eventsPublisher:        options.EventsPublisher,
			auditEmitter:           options.AuditEmitter,
		}
	}
}

type accountResolver struct {
	next                   http.Handler
	logger                 log.Logger
	tracer                 trace.Tracer
	userProvider           backend.UserBackend
	userRoleAssigner       userroles.UserRoleAssigner
	autoProvisionAccounts  bool
	multiTenantEnabled     bool
	tenantIDMappingEnabled bool
	gatewaySelector        pool.Selectable[gateway.GatewayAPIClient]
	serviceAccount         config.ServiceAccount
	userOIDCClaim          string
	userCS3Claim           string
	tenantOIDCClaim        string
	pictureClaim           string
	// lastGroupSyncCache is used to keep track of when the last sync of group
	// memberships was done for a specific user. This is used to trigger a sync
	// with every single request.
	lastGroupSyncCache *ttlcache.Cache[string, struct{}]
	// tenantIDCache maps external tenant IDs (from OIDC claims) to internal tenant IDs.
	tenantIDCache   *ttlcache.Cache[string, string]
	eventsPublisher events.Publisher
	auditEmitter    audit.Emitter
}

func readStringClaim(path string, claims map[string]any) (string, error) {
	// happy path
	value, _ := claims[path].(string)
	if value != "" {
		return value, nil
	}

	// try splitting path at .
	segments := oidc.SplitWithEscaping(path, ".", "\\")
	subclaims := claims
	lastSegment := len(segments) - 1
	for i := range segments {
		if i < lastSegment {
			if castedClaims, ok := subclaims[segments[i]].(map[string]any); ok {
				subclaims = castedClaims
			} else if castedClaims, ok := subclaims[segments[i]].(map[any]any); ok {
				subclaims = make(map[string]any, len(castedClaims))
				for k, v := range castedClaims {
					if s, ok := k.(string); ok {
						subclaims[s] = v
					} else {
						return "", fmt.Errorf("could not walk claims path, key '%v' is not a string", k)
					}
				}
			}
		} else {
			if value, _ = subclaims[segments[i]].(string); value != "" {
				return value, nil
			}
		}
	}

	return value, fmt.Errorf("claim path '%s' not set or empty", path)
}

func (m accountResolver) readProfilePictureURL(claims map[string]any, userID string) string {
	if m.pictureClaim == "" {
		return ""
	}
	pictureURL, err := readStringClaim(m.pictureClaim, claims)
	if err != nil {
		m.logger.Debug().Err(err).Str("claim", m.pictureClaim).Str("userid", userID).Msg("no profile picture claim found in OIDC claims")
		return ""
	}
	return pictureURL
}

// TODO do not use the context to store values: https://medium.com/@cep21/how-to-correctly-use-context-context-in-go-1-7-8f2c0fafdf39
func (m accountResolver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	ctx, span := m.tracer.Start(req.Context(), fmt.Sprintf("%s %s", req.Method, req.URL.Path), trace.WithSpanKind(trace.SpanKindServer))
	claims := oidc.FromContext(ctx)
	user, ok := revactx.ContextGetUser(ctx)
	token, hasToken := revactx.ContextGetToken(ctx)
	req = req.WithContext(ctx)
	defer span.End()
	if claims == nil && !ok {
		span.End()
		m.next.ServeHTTP(w, req)
		return
	}

	if user == nil && claims != nil {
		value, err := readStringClaim(m.userOIDCClaim, claims)
		if err != nil {
			m.logger.Error().Err(err).Msg("could not read user id claim")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}

		user, token, err = m.userProvider.GetUserByClaims(req.Context(), m.userCS3Claim, value)

		if errors.Is(err, backend.ErrAccountNotFound) {
			m.logger.Debug().Str("claim", m.userOIDCClaim).Str("value", value).Msg("User by claim not found")
			if !m.autoProvisionAccounts {
				m.logger.Debug().Interface("claims", claims).Msg("Autoprovisioning disabled")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			m.logger.Debug().Interface("claims", claims).Msg("Autoprovisioning user")
			var newuser *cs3user.User
			newuser, err = m.userProvider.CreateUserFromClaims(req.Context(), claims)
			if err != nil {
				m.logger.Error().Err(err).Msg("Autoprovisioning user failed")
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			user, token, err = m.userProvider.GetUserByClaims(req.Context(), "userid", newuser.Id.OpaqueId)
			if err != nil {
				m.logger.Error().Err(err).Str("userid", newuser.Id.OpaqueId).Msg("Error getting token for autoprovisioned user")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}

		if errors.Is(err, backend.ErrAccountDisabled) {
			m.logger.Debug().Interface("claims", claims).Msg("Disabled")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		if err != nil {
			m.logger.Error().Err(err).Msg("Could not get user by claim")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}

		// if this is a multi-tenant setup, make sure the resolved user has a tenant id set
		if m.multiTenantEnabled && user.GetId().GetTenantId() == "" {
			m.logger.Error().Str("userid", user.Id.OpaqueId).Msg("User does not have a tenantId assigned")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		// if a tenant claim is configured, verify it matches the tenant id on the resolved user
		if m.tenantOIDCClaim != "" {
			if err = m.verifyTenantClaim(req.Context(), user.GetId().GetTenantId(), claims); err != nil {
				m.logger.Error().Err(err).Str("userid", user.GetId().GetOpaqueId()).Msg("Tenant claim mismatch")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}

		// update user if needed
		if m.autoProvisionAccounts {
			if err = m.userProvider.UpdateUserIfNeeded(req.Context(), user, claims); err != nil {
				m.logger.Error().Err(err).Str("userid", user.GetId().GetOpaqueId()).Interface("claims", claims).Msg("Failed to update autoprovisioned user")
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			// Only	sync group memberships if the user has not been synced since the last cache invalidation
			if !m.lastGroupSyncCache.Has(user.GetId().GetOpaqueId()) {
				if err = m.userProvider.SyncGroupMemberships(req.Context(), user, claims); err != nil {
					m.logger.Error().Err(err).Str("userid", user.GetId().GetOpaqueId()).Interface("claims", claims).Msg("Failed to sync group memberships for autoprovisioned user")
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				// refresh the user and token so that the request is processed with the updated group memberships
				userID := user.GetId().GetOpaqueId()
				user, token, err = m.userProvider.GetUserByClaims(req.Context(), "userid", userID)
				switch {
				case errors.Is(err, backend.ErrAccountNotFound), errors.Is(err, backend.ErrAccountDisabled):
					m.logger.Debug().Err(err).Str("userid", userID).Msg("User not found or disabled after group membership synchronization")
					w.WriteHeader(http.StatusUnauthorized)
					return
				case err != nil:
					m.logger.Error().Err(err).Str("userid", userID).Msg("Could not refresh user after group membership synchronization")
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				m.lastGroupSyncCache.Set(user.GetId().GetOpaqueId(), struct{}{}, ttlcache.DefaultTTL)
			}
		}

		// resolve the user's roles
		user, err = m.userRoleAssigner.UpdateUserRoleAssignment(ctx, user, claims)
		if err != nil {
			m.logger.Error().Err(err).Msg("Could not get user roles")
			if errors.Is(err, userroles.ErrRoleClaim) {
				// the token has no usable role claim: the user is not authorized, OpenCloud did not fail
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
			return
		}

		// If this is a new session, publish user login event
		if newSession := oidc.NewSessionFlagFromContext(ctx); newSession {
			if m.eventsPublisher != nil {
				event := events.UserSignedIn{
					Executant: user.Id,
					Timestamp: utils.TimeToTS(time.Now()),
				}
				if err := events.Publish(req.Context(), m.eventsPublisher, event); err != nil {
					m.logger.Error().Err(err).Msg("could not publish user signin event.")
				}
			}
			if newLoginFromContext(ctx) {
				auditLogin(revactx.ContextSetUser(ctx, user), m.auditEmitter, user)
			}

			// If the OIDC claims contain a profile picture URL, request
			// the graph service to sync it.
			if pictureURL := m.readProfilePictureURL(claims, user.Id.GetOpaqueId()); pictureURL != "" && m.eventsPublisher != nil {
				if err := events.Publish(req.Context(), m.eventsPublisher, ocevents.UserProfilePictureSyncRequested{
					Executant:  user.Id,
					PictureURL: pictureURL,
					Timestamp:  utils.TimeToTS(time.Now()),
				}); err != nil {
					m.logger.Error().Err(err).Msg("could not publish profile picture sync event.")
				}
			}
		}

		// add user to context for selectors
		ctx = revactx.ContextSetUser(ctx, user)
		req = req.WithContext(ctx)

		m.logger.Debug().Interface("claims", claims).Interface("user", user).Msg("associated claims with user")
	} else if user != nil && !hasToken {
		// if this is a multi-tenant setup, make sure the resolved user has a tenant id set
		if m.multiTenantEnabled && user.GetId().GetTenantId() == "" {
			m.logger.Error().Str("userid", user.Id.OpaqueId).Msg("User does not have a tenantId assigned")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		// If we already have a token (e.g. the app auth middleware adds the token to the context) there is no need
		// to get yet another one here.
		var err error
		_, token, err = m.userProvider.GetUserByClaims(req.Context(), "username", user.Username)
		if errors.Is(err, backend.ErrAccountDisabled) {
			m.logger.Debug().Interface("user", user).Msg("Disabled")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		if err != nil {
			m.logger.Error().Err(err).Msg("Could not get user by claim")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
	}

	span.SetAttributes(attribute.String("enduser.id", user.GetId().GetOpaqueId()))

	ri := router.ContextRoutingInfo(ctx)
	if !ri.SkipXAccessToken() {
		req.Header.Set(revactx.TokenHeader, token)
	}
	span.End()
	m.next.ServeHTTP(w, req)
}

func (m accountResolver) verifyTenantClaim(ctx context.Context, userTenantID string, claims map[string]any) error {
	claimTenantID, err := readStringClaim(m.tenantOIDCClaim, claims)
	if err != nil {
		return fmt.Errorf("could not read tenant claim: %w", err)
	}

	internalTenantID := claimTenantID
	if m.tenantIDMappingEnabled {
		internalTenantID, err = m.resolveInternalTenantID(ctx, claimTenantID)
		if err != nil {
			return fmt.Errorf("could not resolve internal tenant id for external tenant id %q: %w", claimTenantID, err)
		}
	}

	if internalTenantID != userTenantID {
		return fmt.Errorf("tenant id from claim %q does not match user tenant id %q", claimTenantID, userTenantID)
	}
	return nil
}

// resolveInternalTenantID maps an external tenant ID (as it appears in OIDC claims) to the
// internal tenant ID stored on the user object by calling the gateway's TenantAPI.
// Results are cached for 10 minutes to avoid repeated lookups on every request.
// The call is authenticated using the configured service account.
func (m accountResolver) resolveInternalTenantID(ctx context.Context, externalTenantID string) (string, error) {
	if item := m.tenantIDCache.Get(externalTenantID); item != nil {
		return item.Value(), nil
	}

	gwc, err := m.gatewaySelector.Next()
	if err != nil {
		return "", fmt.Errorf("could not get gateway client: %w", err)
	}
	authCtx, err := utils.GetServiceUserContextWithContext(ctx, gwc, m.serviceAccount.ServiceAccountID, m.serviceAccount.ServiceAccountSecret)
	if err != nil {
		return "", fmt.Errorf("could not authenticate service account: %w", err)
	}
	resp, err := gwc.GetTenantByClaim(authCtx, &tenantpb.GetTenantByClaimRequest{
		Claim: "externalid",
		Value: externalTenantID,
	})
	if err != nil {
		return "", err
	}
	if resp.GetStatus().GetCode() != rpcpb.Code_CODE_OK {
		return "", fmt.Errorf("TenantAPI returned status %s: %s", resp.GetStatus().GetCode(), resp.GetStatus().GetMessage())
	}

	internalID := resp.GetTenant().GetId()
	m.tenantIDCache.Set(externalTenantID, internalID, ttlcache.DefaultTTL)
	return internalID, nil
}
