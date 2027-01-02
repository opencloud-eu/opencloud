package middleware

import (
	"context"
	"encoding/base64"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/pkg/errors"
	"github.com/vmihailenco/msgpack/v5"
	"go-micro.dev/v4/store"
	"golang.org/x/crypto/sha3"
	"golang.org/x/oauth2"

	"github.com/opencloud-eu/opencloud/pkg/log"
	ocmiddleware "github.com/opencloud-eu/opencloud/pkg/middleware"
	"github.com/opencloud-eu/opencloud/pkg/oidc"
	"github.com/opencloud-eu/opencloud/reva/pkg/audit"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
	bcl "github.com/opencloud-eu/opencloud/services/proxy/pkg/staticroutes/backchannellogout"
)

const (
	_headerAuthorization = "Authorization"
	_bearerPrefix        = "Bearer "
)

// NewOIDCAuthenticator returns a ready to use authenticator which can handle OIDC authentication.
func NewOIDCAuthenticator(opts ...Option) *OIDCAuthenticator {
	options := newOptions(opts...)

	loginStore := options.AuditLoginStore
	if loginStore == nil {
		loginStore = options.UserInfoCache
	}

	return &OIDCAuthenticator{
		Logger:                  options.Logger,
		userInfoCache:           options.UserInfoCache,
		loginStore:              loginStore,
		HTTPClient:              options.HTTPClient,
		OIDCIss:                 options.OIDCIss,
		DefaultTokenCacheTTL:    options.DefaultAccessTokenTTL,
		oidcClient:              options.OIDCClient,
		AccessTokenVerifyMethod: options.AccessTokenVerifyMethod,
		skipUserInfo:            options.SkipUserInfo,
		logoutMarkers:           options.LogoutMarkers,
		maxAccessTokenLifetime:  options.MaxAccessTokenLifetime,
		auditLogins:             auditEnabled(options.AuditEmitter),
		TimeFunc:                time.Now,
	}
}

// OIDCAuthenticator is an authenticator responsible for OIDC authentication.
type OIDCAuthenticator struct {
	Logger                  log.Logger
	HTTPClient              *http.Client
	OIDCIss                 string
	userInfoCache           store.Store
	DefaultTokenCacheTTL    time.Duration
	oidcClient              oidc.OIDCClient
	AccessTokenVerifyMethod string
	skipUserInfo            bool
	logoutMarkers           *bcl.LogoutMarkers
	maxAccessTokenLifetime  time.Duration
	// auditLogins makes the authenticator tell new logins from renewed tokens
	auditLogins bool
	// loginStore keeps the access tokens already reported as sign-ins and the
	// sessions already recorded as logins
	loginStore store.Store
	TimeFunc   func() time.Time
}

func (m *OIDCAuthenticator) getClaims(token string, req *http.Request) (map[string]any, bool, error) {
	var claims map[string]any

	// use a 64 bytes long hash to have 256-bit collision resistance.
	hash := make([]byte, 64)
	sha3.ShakeSum256(hash, []byte(token))
	encodedHash := base64.URLEncoding.EncodeToString(hash)

	record, err := m.userInfoCache.Read(encodedHash)
	if err != nil && err != store.ErrNotFound {
		m.Logger.Error().Err(err).Msg("could not read from userinfo cache")
	}
	if len(record) > 0 {
		var cached bcl.TokenRecord
		if err = msgpack.Unmarshal(record[0].Value, &cached); err == nil {
			m.Logger.Debug().Interface("claims", cached.Claims).Msg("cache hit for userinfo")
			if verifyExpiresAt(cached.Claims, m.TimeFunc()) {
				markerErr := m.verifyNotLoggedOut(cached.Subject, cached.SessionID, cached.IssuedAt)
				if markerErr == nil {
					return cached.Claims, false, nil
				}
				if !m.canFallBackToUserInfo(markerErr) {
					return nil, false, markerErr
				}
				// The markers cannot be read, so the cached claims prove nothing.
				// The token is verified again below and the IDP is asked about it.
			} else {
				m.Logger.Debug().Msg("cached userinfo claims expired, ignoring cache")
			}
		} else {
			m.Logger.Error().Err(err).Msg("failed to unmarshal cached userinfo, ignoring cache")
		}
	}

	tokenClaims, err := m.oidcClient.VerifyAccessToken(req.Context(), token)
	if err != nil {
		return nil, false, errors.Wrap(err, "failed to verify access token")
	}

	// Logout checks and the cache expiry rely on what the IDP signed. These
	// values are read before the userinfo is merged into the claims below, as
	// the userinfo may overwrite their keys.
	signed, err := signedValuesOf(tokenClaims)
	if err != nil {
		return nil, false, errors.Wrap(err, "failed to read access token claims")
	}
	claims = tokenClaims
	if claims == nil {
		claims = map[string]any{}
	}

	m.warnAboutLifetime(signed)

	issuedAt := int64(0)
	if signed.issuedAt != nil {
		issuedAt = signed.issuedAt.Unix()
	}
	if err := m.verifyNotLoggedOut(signed.subject, signed.sessionID, issuedAt); err != nil {
		if !m.canFallBackToUserInfo(err) {
			return nil, false, err
		}
		m.Logger.Warn().Err(err).Msg("could not read the backchannel logout markers, asking the userinfo endpoint instead")
	}

	if !m.skipUserInfo {
		oauth2Token := &oauth2.Token{
			AccessToken: token,
		}

		userInfo, err := m.oidcClient.UserInfo(
			context.WithValue(req.Context(), oauth2.HTTPClient, m.HTTPClient),
			oauth2.StaticTokenSource(oauth2Token),
		)
		if err != nil {
			return nil, false, errors.Wrap(err, "failed to get userinfo")
		}
		if err := userInfo.Claims(&claims); err != nil {
			return nil, false, errors.Wrap(err, "failed to unmarshal userinfo claims")
		}
	}

	expiration := m.extractExpiration(signed)
	// always set an exp claim
	claims["exp"] = expiration.Unix()

	d, err := msgpack.Marshal(bcl.TokenRecord{
		Claims:    claims,
		Subject:   signed.subject,
		SessionID: signed.sessionID,
		IssuedAt:  issuedAt,
	})
	if err != nil {
		m.Logger.Error().Err(err).Msg("failed to marshal claims for userinfo cache")

		return claims, true, nil
	}

	go func() {
		err = m.userInfoCache.Write(&store.Record{
			Key:    encodedHash,
			Value:  d,
			Expiry: time.Until(expiration),
		})
		if err != nil {
			m.Logger.Error().Err(err).Msg("failed to write to userinfo cache")
		}

		// fail if creating the storage key fails,
		// it means there is no subject and no session.
		//
		// ok: {key: ".sessionId"}
		// ok: {key: "subject."}
		// ok: {key: "subject.sessionId"}
		// fail: {key: "."}
		subjectSessionKey, err := bcl.NewKey(signed.subject, signed.sessionID)
		switch {
		// fails if the verify method is set to `none`, in that case the oidc client verification returns
		// empty oidc.AccessTokenClaims but no err.
		//
		// revisit once:
		//   - Authelia OpenID Connect Back-Channel Logout 1.0 is implemented,
		//     e.g. https://www.authelia.com/roadmap/active/openid-connect-1.0-provider/#beta-9
		case m.AccessTokenVerifyMethod == config.AccessTokenVerificationNone && errors.Is(err, bcl.ErrInvalidKey):
			return
		case err != nil:
			m.Logger.Error().Err(err).Msg("failed to build subject.session")
			return
		}

		if err := m.userInfoCache.Write(&store.Record{
			Key:    subjectSessionKey,
			Value:  []byte(encodedHash),
			Expiry: time.Until(expiration),
		}); err != nil {
			m.Logger.Error().Err(err).Msg("failed to write session lookup cache")
		}
	}()

	// If we get here the claims were not cached: this is a new login, a renewal
	// of the token, or only the cache entry has expired. Authenticate tells them
	// apart and sets the flag for the accountresolver middleware.

	m.Logger.Debug().Interface("claims", claims).Msg("extracted claims")
	return claims, true, nil
}

// signedValues are the claims of the verified access token that the logout
// checks and the cache expiry rely on.
type signedValues struct {
	subject   string
	sessionID string
	issuedAt  *jwt.NumericDate
	expiresAt *jwt.NumericDate
}

func signedValuesOf(claims oidc.AccessTokenClaims) (signedValues, error) {
	var err error
	signed := signedValues{sessionID: claims.SessionID()}
	if signed.subject, err = claims.GetSubject(); err != nil {
		return signedValues{}, err
	}
	if signed.issuedAt, err = claims.GetIssuedAt(); err != nil {
		return signedValues{}, err
	}
	if signed.expiresAt, err = claims.GetExpirationTime(); err != nil {
		return signedValues{}, err
	}
	return signed, nil
}

// verifyNotLoggedOut returns an error for a token that is covered by a backchannel
// logout, and for a token whose markers cannot be read.
func (m *OIDCAuthenticator) verifyNotLoggedOut(subject, session string, issuedAt int64) error {
	if m.logoutMarkers == nil {
		return nil
	}
	return m.logoutMarkers.Verify(subject, session, issuedAt)
}

// canFallBackToUserInfo reports whether the userinfo endpoint can decide about a
// token instead of the markers. That is the case if the marker store cannot be
// read and the userinfo lookup is enabled. Without the lookup there is no other
// check, so a store failure must not make a logged out token valid again.
func (m *OIDCAuthenticator) canFallBackToUserInfo(err error) bool {
	return !m.skipUserInfo && errors.Is(err, bcl.ErrMarkersUnavailable)
}

// warnAboutLifetime logs a warning for JWT access tokens that can outlive the
// logout markers. Markers are only kept for the maximum lifetime, so a
// longer-lived token could become valid again after its marker has expired.
func (m *OIDCAuthenticator) warnAboutLifetime(signed signedValues) {
	if m.logoutMarkers == nil || m.maxAccessTokenLifetime <= 0 || m.AccessTokenVerifyMethod != config.AccessTokenVerificationJWT {
		return
	}
	if signed.expiresAt == nil {
		m.Logger.Warn().Msg("access token has no expiration, a backchannel logout might not cover it for its whole lifetime")
		return
	}

	start := m.TimeFunc()
	if signed.issuedAt != nil {
		start = signed.issuedAt.Time
	}
	if lifetime := signed.expiresAt.Sub(start); lifetime > m.maxAccessTokenLifetime {
		m.Logger.Warn().
			Str("lifetime", lifetime.String()).
			Str("max_lifetime", m.maxAccessTokenLifetime.String()).
			Msg("access token lifetime exceeds PROXY_OIDC_MAX_ACCESS_TOKEN_LIFETIME, a backchannel logout might not cover it for its whole lifetime")
	}
}

// extractExpiration tries to extract the expriration time from the access token
// If the access token does not have an exp claim it will fallback to the configured
// default expiration
func (m OIDCAuthenticator) extractExpiration(signed signedValues) time.Time {
	defaultExpiration := time.Now().Add(m.DefaultTokenCacheTTL)
	if signed.expiresAt != nil {
		m.Logger.Debug().Str("exp", signed.expiresAt.String()).Msg("Expiration Time from access_token")
		return signed.expiresAt.Time
	}
	return defaultExpiration
}

func verifyExpiresAt(claims map[string]any, cmp time.Time) bool {
	var expiry time.Time
	switch v := claims["exp"].(type) {
	case nil:
		return false
	case int64:
		expiry = time.Unix(v, 0)
	case uint32:
		expiry = time.Unix(int64(v), 0)
	}
	return cmp.Before(expiry)
}

// isExpectedTokenTimeError reports whether the error is caused by a token that
// failed its expiry (or not-before) validation. These are expected as part of
// the normal token renewal cycle and should not be logged at error level.
func isExpectedTokenTimeError(err error) bool {
	return errors.Is(err, jwt.ErrTokenExpired) || errors.Is(err, jwt.ErrTokenNotValidYet)
}

// isExpectedTokenError reports whether the error is caused by a token that
// failed its time validation or was issued before a backchannel logout. A
// client that has not renewed its token yet runs into both, so they should not
// be logged at error level.
func isExpectedTokenError(err error) bool {
	return isExpectedTokenTimeError(err) || errors.Is(err, bcl.ErrLoggedOut)
}

func (m OIDCAuthenticator) shouldServe(req *http.Request) bool {
	if m.OIDCIss == "" {
		return false
	}

	header := req.Header.Get(_headerAuthorization)
	return strings.HasPrefix(header, _bearerPrefix)
}

// Authenticate implements the authenticator interface to authenticate requests via oidc auth.
func (m *OIDCAuthenticator) Authenticate(r *http.Request) AuthenticationResult {
	// there is no bearer token on the request,
	if !m.shouldServe(r) {
		// The authentication of public path requests is handled by another authenticator.
		// Since we can't guarantee the order of execution of the authenticators, we better
		// implement an early return here for paths we can't authenticate in this authenticator.
		return NotApplicable()
	}
	token := strings.TrimPrefix(r.Header.Get(_headerAuthorization), _bearerPrefix)
	if token == "" {
		return NotApplicable()
	}

	claims, cacheMiss, err := m.getClaims(token, r)
	if err != nil {
		host, port, _ := net.SplitHostPort(r.RemoteAddr)

		// Expired (or not yet valid) tokens are a normal part of the token
		// renewal cycle: the client hits the proxy with a token that is just
		// past its expiry, receives a 401 challenge and refreshes. This is not
		// a failure of the proxy, so we log it at debug level to avoid noise.
		logEvent := m.Logger.Debug()
		if !isExpectedTokenError(err) {
			logEvent = m.Logger.Error()
		}

		logEvent.
			Err(err).
			Str("authenticator", "oidc").
			Str("path", r.URL.Path).
			Str("user_agent", r.UserAgent()).
			Str("client.address", ocmiddleware.ClientAddress(r)).
			Str("network.peer.address", host).
			Str("network.peer.port", port).
			Msg("failed to authenticate the request")
		return FailedWithErr(err)
	}
	m.Logger.Debug().
		Str("authenticator", "oidc").
		Str("path", r.URL.Path).
		Msg("successfully authenticated request")

	ctx := r.Context()
	if cacheMiss {
		// The claims can expire in the userinfo cache long before the token
		// does, so only a token that was not reported yet is a sign-in.
		if key := signInKey(token); !m.loginRecorded(key) {
			ctx = oidc.NewContextSessionFlag(ctx, true)
			ctx = contextSetSignInReported(ctx, func() { m.recordLogin(key) })
			if m.auditLogins && m.newLogin(claims) {
				ctx = contextSetNewLogin(ctx)
			}
		}
	}

	return Succeeded(r.WithContext(oidc.NewContext(ctx, claims)))
}

// AuditLoginTTL is how long a session counts as logged in for the audit log,
// and how long an access token counts as already reported as a sign-in.
// It only has to outlive the session at the identity provider; a session that
// lasts longer is recorded as a new login once a day. Stores that only support
// a TTL per bucket, like nats-js-kv, need it as the TTL of the login store.
const AuditLoginTTL = 24 * time.Hour

// newLogin reports whether a new access token starts a login for the audit
// log. A token with a session ID, as Keycloak issues them, renews the session
// of its client: only the first token of a session and client is a login.
// Without a session ID every new token counts, as before.
func (m *OIDCAuthenticator) newLogin(claims map[string]any) bool {
	sid := stringClaim(claims, "sid")
	if sid == "" {
		return true
	}
	key := loginKey(sid, oidcClientID(claims))
	if m.loginRecorded(key) {
		return false
	}
	m.recordLogin(key)
	return true
}

// loginRecorded reports whether the login store has the key. If the store
// cannot be read, the login is reported again rather than lost.
func (m *OIDCAuthenticator) loginRecorded(key string) bool {
	if m.loginStore == nil {
		return false
	}
	records, err := m.loginStore.Read(key)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		m.Logger.Error().Err(err).Msg("could not read the login record, recording a login")
	}
	return err == nil && len(records) > 0
}

func (m *OIDCAuthenticator) recordLogin(key string) {
	if m.loginStore == nil {
		return
	}
	if err := m.loginStore.Write(&store.Record{Key: key, Value: []byte{1}, Expiry: AuditLoginTTL}); err != nil {
		m.Logger.Error().Err(err).Msg("could not write the login record")
	}
}

// signInKey is the login store key of an access token. Like the loginKey it has
// no dot, so the backchannel logout never finds it.
func signInKey(token string) string {
	hash := make([]byte, 64)
	sha3.ShakeSum256(hash, []byte(token))
	return "signin-" + base64.RawURLEncoding.EncodeToString(hash)
}

// loginKey is the cache key of a session and client. It has no dot, so the
// backchannel logout, which looks up "subject.session" keys, never finds it.
func loginKey(sid, client string) string {
	hash := make([]byte, 32)
	sha3.ShakeSum256(hash, []byte(sid+"\x00"+client))
	return "auditlogin-" + base64.RawURLEncoding.EncodeToString(hash)
}

type signInReportedKey struct{}

// contextSetSignInReported adds the function that records the access token as
// reported. The request can still fail after the authentication, so only the
// accountresolver middleware knows when the sign-in was reported.
func contextSetSignInReported(ctx context.Context, record func()) context.Context {
	return context.WithValue(ctx, signInReportedKey{}, record)
}

// signInReported records that the sign-in of the request was reported.
func signInReported(ctx context.Context) {
	if record, ok := ctx.Value(signInReportedKey{}).(func()); ok {
		record()
	}
}

type newLoginKey struct{}

func contextSetNewLogin(ctx context.Context) context.Context {
	return context.WithValue(ctx, newLoginKey{}, true)
}

// newLoginFromContext reports whether the request starts a login for the audit log.
func newLoginFromContext(ctx context.Context) bool {
	v, _ := ctx.Value(newLoginKey{}).(bool)
	return v
}

func auditEnabled(e audit.Emitter) bool {
	if e == nil {
		return false
	}
	_, off := e.(audit.Discard)
	return !off
}
