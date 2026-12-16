package middleware

import (
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/user/backend"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/userroles"
	revactx "github.com/opencloud-eu/reva/v3/pkg/ctx"
	"github.com/opencloud-eu/reva/v3/pkg/logsafe"
	"github.com/opencloud-eu/reva/v3/pkg/signedurl"
	microstore "go-micro.dev/v4/store"
	"golang.org/x/crypto/pbkdf2"
)

const (
	_paramOCSignature  = "OC-Signature"
	_paramOCCredential = "OC-Credential" // #nosec G101
	_paramOCDate       = "OC-Date"
	_paramOCExpires    = "OC-Expires"
	_paramOCVerb       = "OC-Verb"
	_paramOCAlgo       = "OC-Algo"
	_paramOCJWTSig     = "oc-jwt-sig"
)

var (
	_requiredParams = [...]string{
		_paramOCSignature,
		_paramOCCredential,
		_paramOCDate,
		_paramOCExpires,
		_paramOCVerb,
	}
)

// SignedURLAuthenticator is the authenticator responsible for authenticating signed URL requests.
type SignedURLAuthenticator struct {
	Logger             log.Logger
	PreSignedURLConfig config.PreSignedURL
	UserProvider       backend.UserBackend
	UserRoleAssigner   userroles.UserRoleAssigner
	Store              microstore.Store
	Now                func() time.Time
	URLVerifier        signedurl.Verifier
}

func (m SignedURLAuthenticator) shouldServeLegacy(req *http.Request) bool {
	if !m.PreSignedURLConfig.Enabled {
		return false
	}
	return req.URL.Query().Get(_paramOCSignature) != ""
}

func (m SignedURLAuthenticator) shouldServe(req *http.Request) bool {
	if m.URLVerifier == nil {
		return false
	}
	return req.URL.Query().Get(_paramOCJWTSig) != ""
}

// SuppressAuthenticationChallenge prevents other authentication mechanisms from challenging signed URL clients.
// Requests that carry an Authorization header are not suppressed, so clients that additionally sent
// (possibly stale) credentials still receive a challenge and can re-authenticate.
func (m SignedURLAuthenticator) SuppressAuthenticationChallenge(req *http.Request) bool {
	if req.Header.Get("Authorization") != "" {
		return false
	}
	return m.shouldServeLegacy(req) || m.shouldServe(req)
}

func (m SignedURLAuthenticator) validate(req *http.Request) (err error) {
	query := req.URL.Query()

	if err := m.allRequiredParametersArePresent(query); err != nil {
		return err
	}

	if err := m.requestMethodMatches(req.Method, query); err != nil {
		return err
	}

	if err := m.requestMethodIsAllowed(req.Method); err != nil {
		return err
	}

	if err = m.urlIsExpired(query); err != nil {
		return err
	}

	if err := m.signatureIsValid(req); err != nil {
		return err
	}

	return nil
}

func (m SignedURLAuthenticator) allRequiredParametersArePresent(query url.Values) (err error) {
	// check if required query parameters exist in given request query parameters
	// OC-Signature - the computed signature - server will verify the request upon this REQUIRED
	// OC-Credential - defines the user scope (shall we use the opencloud user id here - this might leak internal data ....) REQUIRED
	// OC-Date - defined the date the url was signed (ISO 8601 UTC) REQUIRED
	// OC-Expires - defines the expiry interval in seconds (between 1 and 604800 = 7 days) REQUIRED
	// TODO OC-Verb - defines for which http verb the request is valid - defaults to GET OPTIONAL
	for _, p := range _requiredParams {
		if query.Get(p) == "" {
			return fmt.Errorf("required %s parameter not found", p)
		}
	}

	return nil
}

func (m SignedURLAuthenticator) requestMethodMatches(meth string, query url.Values) (err error) {
	// check if given url query parameter OC-Verb matches given request method
	if !strings.EqualFold(meth, query.Get(_paramOCVerb)) {
		return errors.New("required OC-Verb parameter did not match request method")
	}

	return nil
}

func (m SignedURLAuthenticator) requestMethodIsAllowed(meth string) (err error) {
	//  check if given request method is allowed
	methodIsAllowed := false
	for _, am := range m.PreSignedURLConfig.AllowedHTTPMethods {
		if strings.EqualFold(meth, am) {
			methodIsAllowed = true
			break
		}
	}

	if !methodIsAllowed {
		return errors.New("request method is not listed in PreSignedURLConfig AllowedHTTPMethods")
	}

	return nil
}

func (m SignedURLAuthenticator) urlIsExpired(query url.Values) (err error) {
	// check if url is expired by checking if given date (OC-Date) + expires in seconds (OC-Expires) is after now
	validFrom, err := time.Parse(time.RFC3339, query.Get(_paramOCDate))
	if err != nil {
		return err
	}

	requestExpiry, err := time.ParseDuration(query.Get(_paramOCExpires) + "s")
	if err != nil {
		return err
	}

	validTo := validFrom.Add(requestExpiry)
	if !(m.Now().Before(validTo)) {
		return errors.New("URL is expired")
	}

	return nil
}

func (m SignedURLAuthenticator) signatureIsValid(req *http.Request) (err error) {
	c := revactx.ContextMustGetUser(req.Context())
	signingKey, err := m.Store.Read(c.Id.OpaqueId)
	if err != nil {
		m.Logger.Error().Err(err).Msg("could not retrieve signing key")
		return err
	}
	// Some stores, e.g. the noop store, return no records and no error for a missing key.
	if len(signingKey) == 0 || len(signingKey[0].Value) == 0 {
		m.Logger.Error().Str("userid", c.GetId().GetOpaqueId()).Msg("no signing key for the user")
		return errors.New("no signing key for the user")
	}
	u := m.buildUrlToSign(req)
	computedSignature := m.createSignature(u, signingKey[0].Value)
	signatureInURL := req.URL.Query().Get(_paramOCSignature)
	// hmac.Equal takes the same time wherever the signatures differ, so the
	// response time doesn't tell how much of a guessed signature was right.
	if hmac.Equal([]byte(computedSignature), []byte(signatureInURL)) {
		return nil
	}

	// try a workaround for https://github.com/owncloud/ocis/issues/10180
	// Some reverse proxies might replace $ with %24 in the URL leading to a mismatch in the signature
	u = strings.Replace(u, "$", "%24", 1)
	computedSignature = m.createSignature(u, signingKey[0].Value)
	// in constant time as well, see above
	if hmac.Equal([]byte(computedSignature), []byte(signatureInURL)) {
		return nil
	}

	// Leave both signatures out of the error: it gets logged, and the expected
	// one would be a valid signature for the URL.
	return errors.New("signature mismatch")
}

func (m SignedURLAuthenticator) buildUrlToSign(req *http.Request) string {
	q := req.URL.Query()

	// only params required for signing
	signParameters := make(url.Values)
	signParameters.Add(_paramOCCredential, q.Get(_paramOCCredential))
	signParameters.Add(_paramOCDate, q.Get(_paramOCDate))
	signParameters.Add(_paramOCExpires, q.Get(_paramOCExpires))
	signParameters.Add(_paramOCVerb, q.Get(_paramOCVerb))

	// remaining query params
	q.Del(_paramOCAlgo)
	q.Del(_paramOCCredential)
	q.Del(_paramOCDate)
	q.Del(_paramOCExpires)
	q.Del(_paramOCSignature)
	q.Del(_paramOCVerb)

	url := *req.URL
	if len(q) == 0 {
		url.RawQuery = signParameters.Encode()
	} else {
		url.RawQuery = strings.Join([]string{q.Encode(), signParameters.Encode()}, "&")
	}
	u := url.String()
	if !url.IsAbs() {
		u = "https://" + req.Host + u // TODO where do we get the scheme
	}
	return u
}

func (m SignedURLAuthenticator) createSignature(url string, signingKey []byte) string {
	// the oc10 signature check: $hash = \hash_pbkdf2("sha512", $url, $signingKey, 10000, 64, false);
	// - sets the length of the output string to 64
	// - sets raw output to false ->  if raw_output is FALSE length corresponds to twice the byte-length of the derived key (as every byte of the key is returned as two hexits).
	// TODO change to length 128 in oc10?
	// fo golangs pbkdf2.Key we need to use 32 because it will be encoded into 64 hexits later
	hash := pbkdf2.Key([]byte(url), signingKey, 10000, 32, sha512.New)
	return hex.EncodeToString(hash)
}

// Authenticate implements the authenticator interface to authenticate requests via signed URL auth.
func (m SignedURLAuthenticator) Authenticate(r *http.Request) AuthenticationResult {
	switch {
	case m.shouldServeLegacy(r):
		return m.authenticateLegacy(r)
	case m.shouldServe(r):
		return m.authenticate(r)
	}
	return NotApplicable()
}

func (m SignedURLAuthenticator) authenticate(r *http.Request) AuthenticationResult {
	if err := m.requestMethodIsAllowed(r.Method); err != nil {
		m.Logger.Error().
			Err(err).
			Str("authenticator", "signed_url_jwt").
			Str("path", logsafe.Path(r.URL.Path)).
			Str("method", r.Method).
			Msg("Request method not allowed for signed urls")
		return Failed()
	}

	u := r.URL.String()
	if !r.URL.IsAbs() {
		u = "https://" + r.Host + u
	}

	userid, err := m.URLVerifier.Verify(u)
	if err != nil {
		m.Logger.Error().
			Err(err).
			Str("authenticator", "signed_url_jwt").
			Str("path", logsafe.Path(r.URL.Path)).
			Str("url", logsafe.URL(u)).
			Msg("Could not verify JWT signature")
		return FailedWithErr(err)
	}
	user, _, err := m.UserProvider.GetUserByClaims(r.Context(), "userid", userid)
	if err != nil {
		m.Logger.Error().
			Err(err).
			Str("authenticator", "signed_url_jwt").
			Str("path", logsafe.Path(r.URL.Path)).
			Msg("Could not get user by claim")
		return FailedWithErr(err)
	}
	user, err = m.UserRoleAssigner.ApplyUserRole(r.Context(), user)
	if err != nil {
		m.Logger.Error().
			Err(err).
			Str("authenticator", "signed_url").
			Str("path", logsafe.Path(r.URL.Path)).
			Msg("Could not get user by claim")
		return FailedWithErr(err)
	}
	ctx := revactx.ContextSetUser(r.Context(), user)
	r = r.WithContext(ctx)
	m.Logger.Debug().
		Str("authenticator", "signed_url").
		Str("path", logsafe.Path(r.URL.Path)).
		Msg("successfully authenticated request")
	return Succeeded(r)
}

// authenticateLegacy is a helper function to authenticate requests that use the legacy
// client side signed URLs
func (m SignedURLAuthenticator) authenticateLegacy(r *http.Request) AuthenticationResult {
	user, _, err := m.UserProvider.GetUserByClaims(r.Context(), "username", r.URL.Query().Get(_paramOCCredential))
	if err != nil {
		m.Logger.Error().
			Err(err).
			Str("authenticator", "signed_url").
			Str("path", logsafe.Path(r.URL.Path)).
			Msg("Could not get user by claim")
		return FailedWithErr(err)
	}

	user, err = m.UserRoleAssigner.ApplyUserRole(r.Context(), user)
	if err != nil {
		m.Logger.Error().
			Err(err).
			Str("authenticator", "signed_url").
			Str("path", logsafe.Path(r.URL.Path)).
			Msg("Could not get user by claim")
		return FailedWithErr(err)
	}

	ctx := revactx.ContextSetUser(r.Context(), user)

	r = r.WithContext(ctx)

	if err := m.validate(r); err != nil {
		// Without the query: it holds the signature of the URL, which can still be
		// valid, e.g. when only the method doesn't match. Logging it would let
		// whoever reads the logs use the URL until it expires.
		m.Logger.Error().
			Err(err).
			Str("authenticator", "signed_url").
			Str("path", logsafe.Path(r.URL.Path)).
			Msg("Could not validate the signed URL")
		return FailedWithErr(err)
	}

	m.Logger.Debug().
		Str("authenticator", "signed_url").
		Str("path", logsafe.Path(r.URL.Path)).
		Msg("successfully authenticated request")
	return Succeeded(r)
}
