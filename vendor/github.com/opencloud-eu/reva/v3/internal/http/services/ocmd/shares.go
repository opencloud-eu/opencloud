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
	"io"
	"mime"
	"net/http"
	"strings"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	ocmcore "github.com/cs3org/go-cs3apis/cs3/ocm/core/v1beta1"
	ocmprovider "github.com/cs3org/go-cs3apis/cs3/ocm/provider/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	providerpb "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	types "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/go-playground/validator/v10"
	"github.com/opencloud-eu/reva/v3/internal/http/services/reqres"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/reva/v3/pkg/utils"
	grpcstatus "google.golang.org/grpc/status"
)

var validate = validator.New()
var errShareMediaType = errors.New("body request not recognised")

type sharesHandler struct {
	gatewaySelector            *pool.Selector[gateway.GatewayAPIClient]
	exposeRecipientDisplayName bool
	signatures                 *inboundSignatures
}

func (h *sharesHandler) init(c *config) error {
	var err error

	gatewaySelector, err := pool.GatewaySelector(c.GatewaySvc)
	if err != nil {
		return err
	}
	h.gatewaySelector = gatewaySelector

	h.exposeRecipientDisplayName = c.ExposeRecipientDisplayName
	h.signatures, err = newInboundSignatures(c)
	return err
}

type createShareRequest struct {
	ShareWith         string    `json:"shareWith" validate:"required"`                  // identifier of the recipient of the share
	Name              string    `json:"name" validate:"required"`                       // name of the resource
	Description       string    `json:"description"`                                    // (optional) description of the resource
	ProviderID        string    `json:"providerId" validate:"required"`                 // unique identifier of the resource at provider side
	Owner             string    `json:"owner" validate:"required"`                      // unique identifier of the owner at provider side
	Sender            string    `json:"sender" validate:"required"`                     // unique indentifier of the user who wants to share the resource at provider side
	OwnerDisplayName  string    `json:"ownerDisplayName"`                               // display name of the owner of the resource
	SenderDisplayName string    `json:"senderDisplayName"`                              // dispay name of the user who wants to share the resource
	ShareType         string    `json:"shareType" validate:"required,oneof=user group"` // recipient share type (user or group)
	ResourceType      string    `json:"resourceType" validate:"required,oneof=file folder"`
	Expiration        uint64    `json:"expiration"`
	Protocols         Protocols `json:"protocol" validate:"required"`
}

// CreateShare sends all the information to the consumer needed to start
// synchronization between the two services.
func (h *sharesHandler) CreateShare(w http.ResponseWriter, r *http.Request) {
	r, body, ok := h.signatures.capture(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	req, err := getCreateShareRequest(r, h.signatures != nil)
	if err != nil {
		message := "invalid OCM share request"
		if h.signatures == nil {
			// Only return parser reasons known to be independent of the submitted values.
			switch err {
			case errShareMediaType, io.EOF, io.ErrUnexpectedEOF:
				message = err.Error()
			default:
				if invalid, ok := errors.AsType[validator.ValidationErrors](err); ok {
					message = invalid.Error()
				}
			}
		}
		reqres.WriteError(w, r, reqres.APIErrorInvalidParameter, message, nil)
		return
	}

	sender, err := getUserIDFromOCMUser(req.Sender)
	if err != nil {
		reqres.WriteError(w, r, reqres.APIErrorInvalidParameter, h.signatures.diagnostic(err.Error(), "invalid OCM sender"), nil)
		return
	}
	if h.signatures != nil {
		sender.Idp, err = senderAuthority(sender.Idp)
		if err != nil {
			reqres.WriteError(w, r, reqres.APIErrorInvalidParameter, "invalid OCM sender provider", nil)
			return
		}
	}
	signature, err := h.signatures.inspect(r)
	if err != nil {
		reqres.WriteError(w, r, reqres.APIErrorUnauthenticated, "invalid HTTP signature", nil)
		return
	}

	clientIP, err := utils.GetClientIP(r)
	if err != nil {
		message := h.signatures.diagnostic("error retrieving client IP from request: "+r.RemoteAddr, "error retrieving client IP from request")
		reqres.WriteError(w, r, reqres.APIErrorServerError, message, errors.New("invalid client socket address"))
		return
	}
	providerInfo := ocmprovider.ProviderInfo{
		Domain: sender.Idp,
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
		reqres.WriteError(w, r, reqres.APIErrorUnauthenticated, "provider not authorized", ingressRPCError("IsProviderAllowed", code))
		return
	}
	_, err = h.signatures.verify(ctx, signature, body, sender.Idp, gatewayClient)
	if errors.Is(err, errSenderDiscovery) {
		reqres.WriteError(w, r, reqres.APIErrorInvalidParameter, errSenderDiscovery.Error(), nil)
		return
	}
	if err != nil {
		reqres.WriteError(w, r, reqres.APIErrorUnauthenticated, "invalid HTTP signature", nil)
		return
	}

	shareWith, _, err := getLocalUserID(req.ShareWith)
	if err != nil {
		reqres.WriteError(w, r, reqres.APIErrorInvalidParameter, h.signatures.diagnostic(err.Error(), "invalid OCM recipient"), nil)
		return
	}

	userRes, err := gatewayClient.GetUser(ctx, &userpb.GetUserRequest{
		UserId: &userpb.UserId{OpaqueId: shareWith}, SkipFetchingUserGroups: true,
	})
	if err != nil {
		reqres.WriteError(w, r, reqres.APIErrorServerError, "error searching recipient", ingressRPCError("GetUser", grpcstatus.Code(err)))
		return
	}
	if code := userRes.GetStatus().GetCode(); code != rpc.Code_CODE_OK {
		reqres.WriteError(w, r, reqres.APIErrorNotFound, "user not found", ingressRPCError("GetUser", code))
		return
	}

	owner, err := getUserIDFromOCMUser(req.Owner)
	if err != nil {
		reqres.WriteError(w, r, reqres.APIErrorInvalidParameter, h.signatures.diagnostic(err.Error(), "invalid OCM owner"), nil)
		return
	}

	o := &types.Opaque{}
	utils.AppendPlainToOpaque(o, "resourceType", req.ResourceType)

	createShareReq := &ocmcore.CreateOCMCoreShareRequest{
		Description:  req.Description,
		Name:         req.Name,
		ResourceId:   req.ProviderID,
		Owner:        owner,
		Sender:       sender,
		ShareWith:    userRes.User.Id,
		ResourceType: getResourceTypeFromOCMRequest(req.ResourceType),
		ShareType:    getOCMShareType(req.ShareType),
		Protocols:    getProtocols(req.Protocols, o),
	}

	if req.Expiration != 0 {
		createShareReq.Expiration = &types.Timestamp{
			Seconds: req.Expiration,
		}
	}

	createShareResp, err := gatewayClient.CreateOCMCoreShare(ctx, createShareReq)
	if err != nil {
		reqres.WriteError(w, r, reqres.APIErrorServerError, "error creating ocm share", ingressRPCError("CreateOCMCoreShare", grpcstatus.Code(err)))
		return
	}

	if code := createShareResp.GetStatus().GetCode(); code != rpc.Code_CODE_OK {
		// TODO: define errors in the cs3apis
		reqres.WriteError(w, r, reqres.APIErrorServerError, "error creating ocm share", ingressRPCError("CreateOCMCoreShare", code))
		return
	}

	response := map[string]any{}

	if h.exposeRecipientDisplayName {
		response["recipientDisplayName"] = userRes.User.DisplayName
	}

	if err := json.NewEncoder(w).Encode(response); err != nil {
		reqres.WriteError(w, r, reqres.APIErrorServerError, "error encoding response", errors.New("EncodeShareResponse failed"))
		return
	}
	w.WriteHeader(http.StatusCreated)
}

func getLocalUserID(user string) (id, provider string, err error) {
	idPart, provider, err := getIDAndMeshProvider(user)
	if err != nil {
		return "", "", err
	}

	// Handle nested @ in idPart (e.g. "user@idp@provider")
	if inner := strings.LastIndex(idPart, "@"); inner != -1 {
		id = idPart[:inner]
	} else {
		id = idPart
	}

	return id, provider, nil
}

func getUserIDFromOCMUser(user string) (*userpb.UserId, error) {
	id, idp, err := getIDAndMeshProvider(user)
	if err != nil {
		return nil, err
	}
	return &userpb.UserId{
		OpaqueId: id,
		Idp:      idp,
		// the remote user is a federated account for the local reva
		Type: userpb.UserType_USER_TYPE_FEDERATED,
	}, nil
}

func getIDAndMeshProvider(user string) (id, provider string, err error) {
	last := strings.LastIndex(user, "@")
	if last == -1 {
		return "", "", errors.New("not in the form <id>@<provider>")
	}
	if len(user[:last]) == 0 {
		return "", "", errors.New("empty id")
	}
	if len(user[last+1:]) == 0 {
		return "", "", errors.New("empty provider")
	}
	return user[:last], user[last+1:], nil
}

func getCreateShareRequest(r *http.Request, complete bool) (*createShareRequest, error) {
	var req createShareRequest
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err == nil && contentType == "application/json" {
		if err := decodeOCMJSON(r.Body, &req, complete); err != nil {
			return nil, err
		}
	} else {
		return nil, errShareMediaType
	}
	// validate the request
	if err := validate.Struct(req); err != nil {
		return nil, err
	}
	return &req, nil
}

func getResourceTypeFromOCMRequest(t string) providerpb.ResourceType {
	switch t {
	case "file":
		return providerpb.ResourceType_RESOURCE_TYPE_FILE
	case "folder":
		return providerpb.ResourceType_RESOURCE_TYPE_CONTAINER
	default:
		return providerpb.ResourceType_RESOURCE_TYPE_INVALID
	}
}

func getOCMShareType(t string) ocm.ShareType {
	if t == "user" {
		return ocm.ShareType_SHARE_TYPE_USER
	}
	return ocm.ShareType_SHARE_TYPE_GROUP
}

func getProtocols(p Protocols, o *types.Opaque) []*ocm.Protocol {
	prot := make([]*ocm.Protocol, 0, len(p))
	for _, data := range p {
		prot = append(prot, data.ToOCMProtocol(o))
	}
	return prot
}
