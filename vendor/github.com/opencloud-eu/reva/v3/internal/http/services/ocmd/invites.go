// Copyright 2018-2023 CERN
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// In applying this license, CERN does not waive the privileges and immunities
// granted to it by virtue of its status as an Intergovernmental Organization
// or submit itself to any jurisdiction.

package ocmd

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	invitepb "github.com/cs3org/go-cs3apis/cs3/ocm/invite/v1beta1"
	ocmprovider "github.com/cs3org/go-cs3apis/cs3/ocm/provider/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	"github.com/opencloud-eu/reva/v3/internal/http/services/reqres"
	"github.com/opencloud-eu/reva/v3/pkg/appctx"
	ocmuser "github.com/opencloud-eu/reva/v3/pkg/ocm/user"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/reva/v3/pkg/utils"
	grpcstatus "google.golang.org/grpc/status"
)

type invitesHandler struct {
	gatewaySelector *pool.Selector[gateway.GatewayAPIClient]
	signatures      *inboundSignatures
}

func (h *invitesHandler) init(c *config) error {
	var err error

	gatewaySelector, err := pool.GatewaySelector(c.GatewaySvc)
	if err != nil {
		return err
	}
	h.gatewaySelector = gatewaySelector
	h.signatures, err = newInboundSignatures(c)
	return err
}

type acceptInviteRequest struct {
	Token             string `json:"token"`
	UserID            string `json:"userID"`
	RecipientProvider string `json:"recipientProvider"`
	Name              string `json:"name"`
	Email             string `json:"email"`
}

// AcceptInvite informs about an accepted invitation so that the users
// can initiate the OCM share creation.
func (h *invitesHandler) AcceptInvite(w http.ResponseWriter, r *http.Request) {
	r, body, ok := h.signatures.capture(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	log := appctx.GetLogger(ctx)

	signature, signatureErr := h.signatures.inspect(r)
	req, err := getAcceptInviteRequest(r, h.signatures != nil, signature != nil)
	if err != nil {
		message := h.signatures.diagnostic("missing parameters in request", "invalid OCM invite request")
		reqres.WriteError(w, r, reqres.APIErrorInvalidParameter, message, nil)
		return
	}

	if req.Token == "" || req.UserID == "" || req.RecipientProvider == "" {
		reqres.WriteError(w, r, reqres.APIErrorInvalidParameter, "token, userID and recipientProvider must not be null", nil)
		return
	}
	if h.signatures != nil {
		req.RecipientProvider, err = senderAuthority(req.RecipientProvider)
		if err != nil {
			reqres.WriteError(w, r, reqres.APIErrorInvalidParameter, "invalid OCM recipient provider", nil)
			return
		}
	}
	if signatureErr != nil {
		reqres.WriteError(w, r, reqres.APIErrorUntrustedService, "invalid HTTP signature", nil)
		return
	}

	clientIP, err := utils.GetClientIP(r)
	if err != nil {
		message := h.signatures.diagnostic("error retrieving client IP from request: "+r.RemoteAddr, "error retrieving client IP from request")
		reqres.WriteError(w, r, reqres.APIErrorServerError, message, errors.New("invalid client socket address"))
		return
	}

	providerInfo := ocmprovider.ProviderInfo{
		Domain: req.RecipientProvider,
		Services: []*ocmprovider.Service{
			{
				Host: clientIP,
			},
		},
	}
	gatewayClient, err := h.gatewaySelector.Next()
	if err != nil {
		reqres.WriteError(w, r, reqres.APIErrorServerError, "error getting gateway client", ingressRPCError("GatewaySelector.Next", grpcstatus.Code(err)))
		return
	}
	providerAllowedResp, err := gatewayClient.IsProviderAllowed(ctx, &ocmprovider.IsProviderAllowedRequest{
		Provider: &providerInfo,
	})
	if err != nil {
		reqres.WriteError(w, r, reqres.APIErrorServerError, "error sending a grpc is provider allowed request", ingressRPCError("IsProviderAllowed", grpcstatus.Code(err)))
		return
	}
	if code := providerAllowedResp.GetStatus().GetCode(); code != rpc.Code_CODE_OK {
		reqres.WriteError(w, r, reqres.APIErrorUntrustedService, "provider not trusted", ingressRPCError("IsProviderAllowed", code))
		return
	}
	_, err = h.signatures.verify(ctx, signature, body, req.RecipientProvider, gatewayClient)
	if errors.Is(err, errSenderDiscovery) {
		reqres.WriteError(w, r, reqres.APIErrorUntrustedService, errSenderDiscovery.Error(), nil)
		return
	}
	if err != nil {
		reqres.WriteError(w, r, reqres.APIErrorUntrustedService, "invalid HTTP signature", nil)
		return
	}

	userObj := &userpb.User{
		Id: &userpb.UserId{
			OpaqueId: req.UserID,
			Idp:      req.RecipientProvider,
			Type:     userpb.UserType_USER_TYPE_FEDERATED,
		},
		Mail:        req.Email,
		DisplayName: req.Name,
	}
	acceptInviteRequest := &invitepb.AcceptInviteRequest{
		InviteToken: &invitepb.InviteToken{
			Token: req.Token,
		},
		RemoteUser: userObj,
	}
	acceptInviteResponse, err := gatewayClient.AcceptInvite(ctx, acceptInviteRequest)
	if err != nil {
		reqres.WriteError(w, r, reqres.APIErrorServerError, "error sending a grpc accept invite request", ingressRPCError("AcceptInvite", grpcstatus.Code(err)))
		return
	}
	if code := acceptInviteResponse.GetStatus().GetCode(); code != rpc.Code_CODE_OK {
		switch code {
		case rpc.Code_CODE_NOT_FOUND:
			reqres.WriteError(w, r, reqres.APIErrorNotFound, "token not found", nil)
			return
		case rpc.Code_CODE_INVALID_ARGUMENT:
			reqres.WriteError(w, r, reqres.APIErrorInvalidParameter, "token has expired", nil)
			return
		case rpc.Code_CODE_ALREADY_EXISTS:
			reqres.WriteError(w, r, reqres.APIErrorAlreadyExist, "user already known", nil)
			return
		default:
			reqres.WriteError(w, r, reqres.APIErrorServerError, "unexpected OCM invite error", ingressRPCError("AcceptInvite", code))
			return
		}
	}

	if err := json.NewEncoder(w).Encode(&user{
		UserID: ocmuser.FormatOCMUser(acceptInviteResponse.UserId),
		Email:  acceptInviteResponse.Email,
		Name:   acceptInviteResponse.DisplayName,
	}); err != nil {
		reqres.WriteError(w, r, reqres.APIErrorServerError, "error encoding response", errors.New("EncodeInviteResponse failed"))
		return
	}
	w.WriteHeader(http.StatusOK)
	w.Header().Set("Content-Type", "application/json")

	log.Info().Msg("added to accepted OCM users")
}

type user struct {
	UserID string `json:"userID"`
	Email  string `json:"email"`
	Name   string `json:"name"`
}

func getAcceptInviteRequest(r *http.Request, complete, signed bool) (*acceptInviteRequest, error) {
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	isJSON := err == nil && contentType == "application/json"
	if signed && !isJSON {
		return nil, errors.New("signed invites require application/json")
	}
	if isJSON {
		var req *acceptInviteRequest
		if err := decodeOCMJSON(r.Body, &req, complete || signed); err != nil {
			return nil, err
		}
		if req == nil {
			if signed {
				return nil, errors.New("signed invites require a JSON object")
			}
			return &acceptInviteRequest{}, nil
		}
		return req, nil
	}

	if complete {
		if contentType == "multipart/form-data" {
			err = r.ParseMultipartForm(maxOCMRequestBytes)
			if r.MultipartForm != nil {
				defer func() { _ = r.MultipartForm.RemoveAll() }()
			}
		} else {
			err = r.ParseForm()
		}
		if err != nil {
			return nil, err
		}
	}
	return &acceptInviteRequest{
		Token:             r.FormValue("token"),
		UserID:            r.FormValue("userID"),
		RecipientProvider: r.FormValue("recipientProvider"),
		Name:              r.FormValue("name"),
		Email:             r.FormValue("email"),
	}, nil
}
