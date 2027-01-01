// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmd

import (
	"encoding/json"
	"net/http"
	"strings"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"

	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/accesstoken"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"google.golang.org/grpc/status"
)

type tokenHandler struct {
	gatewaySelector *pool.Selector[gateway.GatewayAPIClient]
	signatures      *signatures
}

// Token gives the server that received a share an access token for the secret of the share.
// Neither of the two may be logged.
func (h *tokenHandler) Token(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	log := appctx.GetLogger(ctx)
	body, ok := h.signatures.readBody(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		writeTokenResponse(w, http.StatusBadRequest, tokenError{"invalid_request"})
		return
	}
	var secret string
	switch r.PostForm.Get("grant_type") {
	case "refresh_token":
		secret = r.PostForm.Get("refresh_token")
	case "authorization_code":
		// the older form, which Nextcloud and CERNBox send
		secret = r.PostForm.Get("code")
	default:
		writeTokenResponse(w, http.StatusBadRequest, tokenError{"unsupported_grant_type"})
		return
	}
	clientID := r.PostForm.Get("client_id")
	if secret == "" || clientID == "" {
		writeTokenResponse(w, http.StatusBadRequest, tokenError{"invalid_request"})
		return
	}

	gw, err := h.gatewaySelector.Next()
	if err != nil {
		log.Error().Err(err).Msg("token exchange: error getting gateway client")
		writeTokenResponse(w, http.StatusInternalServerError, tokenError{"server_error"})
		return
	}
	shareRes, err := gw.GetOCMShareByToken(ctx, &ocm.GetOCMShareByTokenRequest{Token: secret})
	if code := shareRes.GetStatus().GetCode(); err != nil || code != rpc.Code_CODE_OK {
		if code == rpc.Code_CODE_NOT_FOUND {
			writeTokenResponse(w, http.StatusBadRequest, tokenError{"invalid_grant"})
			return
		}
		// the error may quote the request, so only the codes are logged
		log.Error().Str("grpc_code", status.Code(err).String()).Str("code", code.String()).Msg("token exchange: error getting the share")
		writeTokenResponse(w, http.StatusInternalServerError, tokenError{"server_error"})
		return
	}
	share := shareRes.GetShare()
	if !strings.EqualFold(clientID, share.GetGrantee().GetUserId().GetIdp()) {
		writeTokenResponse(w, http.StatusBadRequest, tokenError{"invalid_grant"})
		return
	}
	// Only now, so that we don't send requests to any server a caller names. The spec wants
	// every token request signed, so this is strict in permissive mode too.
	if err := h.signatures.peers.Verify(ctx, r, body, h.signatures.endpoint, clientID, true); err != nil {
		log.Info().Err(err).Str("client_id", clientID).Msg("token exchange: invalid HTTP signature")
		writeTokenResponse(w, http.StatusUnauthorized, tokenError{"invalid_client"})
		return
	}

	token, err := accesstoken.New(share.GetId().GetOpaqueId(), secret)
	if err != nil {
		log.Error().Err(err).Msg("token exchange: error making the token")
		writeTokenResponse(w, http.StatusInternalServerError, tokenError{"server_error"})
		return
	}
	writeTokenResponse(w, http.StatusOK, map[string]any{
		"access_token": token,
		"token_type":   "Bearer",
		"expires_in":   int64(accesstoken.Lifetime.Seconds()),
	})
}

type tokenError struct {
	Error string `json:"error"`
}

func writeTokenResponse(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}
