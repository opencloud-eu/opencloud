// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/accesstoken"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/httpsig"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/sharedconf"
)

func (g *ocmGateway) GetOCMShareByToken(ctx context.Context, req *ocm.GetOCMShareByTokenRequest, _ ...grpc.CallOption) (*ocm.GetOCMShareByTokenResponse, error) {
	if req.GetToken() != "s3cret" {
		return &ocm.GetOCMShareByTokenResponse{Status: status.NewNotFound(ctx, "")}, nil
	}
	return &ocm.GetOCMShareByTokenResponse{Status: status.NewOK(ctx), Share: &ocm.Share{
		Id: &ocm.ShareId{OpaqueId: "42"}, Grantee: &provider.Grantee{Id: &provider.Grantee_UserId{UserId: &userpb.UserId{Idp: g.grantee}}},
	}}, nil
}

func TestTokenExchange(t *testing.T) {
	require.NoError(t, sharedconf.Decode(map[string]any{"jwt_secret": "x"}))
	recipient, other := newSender(t, false), newSender(t, false)
	refresh := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"s3cret"}, "client_id": {recipient.host}, "scope": {"ignored"}}
	with := func(key, value string) url.Values {
		form := url.Values{}
		for k, v := range refresh {
			form[k] = v
		}
		form.Set(key, value)
		return form
	}
	for name, tc := range map[string]struct {
		form url.Values
		key  *httpsig.Key
		want int
		err  string
	}{
		"refresh token":         {form: refresh, key: recipient.key, want: 200},
		"authorization code":    {form: url.Values{"grant_type": {"authorization_code"}, "code": {"s3cret"}, "client_id": {recipient.host}}, key: recipient.key, want: 200},
		"unsigned":              {form: refresh, want: 401, err: "invalid_client"},
		"signed by another one": {form: refresh, key: other.key, want: 401, err: "invalid_client"},
		"share of another one":  {form: with("client_id", other.host), key: other.key, want: 400, err: "invalid_grant"},
		"no secret":             {form: with("refresh_token", ""), key: recipient.key, want: 400, err: "invalid_request"},
		"wrong secret":          {form: with("refresh_token", "nope"), key: recipient.key, want: 400, err: "invalid_grant"},
		"other grant type":      {form: with("grant_type", "password"), key: recipient.key, want: 400, err: "unsupported_grant_type"},
	} {
		t.Run(name, func(t *testing.T) {
			g := &ocmGateway{grantee: recipient.host}
			body := tc.form.Encode()
			r := httptest.NewRequest(http.MethodPost, receiver+"/ocm/token", strings.NewReader(body))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if tc.key != nil {
				require.NoError(t, tc.key.Sign(r, []byte(body)))
			}
			r.RequestURI, r.URL.Path = "/ocm/token", "/token"
			w := httptest.NewRecorder()
			newService(t, g, nil, recipient, other).ServeHTTP(w, r)

			require.Equal(t, tc.want, w.Code)
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			var res struct {
				Error       string  `json:"error"`
				AccessToken string  `json:"access_token"`
				TokenType   string  `json:"token_type"`
				ExpiresIn   float64 `json:"expires_in"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
			require.Equal(t, tc.err, res.Error)
			if tc.want == 200 {
				require.NotContains(t, res.AccessToken, "s3cret")
				share, err := accesstoken.Open(res.AccessToken)
				require.NoError(t, err)
				require.Equal(t, []string{"42", "s3cret"}, []string{share.ID, share.Secret})
				require.Equal(t, "Bearer", res.TokenType)
				require.InDelta(t, time.Hour.Seconds(), res.ExpiresIn, 5)
			}
		})
	}
	require.Contains(t, new(svc).Unprotected(), "/token")
}
