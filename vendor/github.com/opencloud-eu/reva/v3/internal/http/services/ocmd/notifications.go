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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	ocmcore "github.com/cs3org/go-cs3apis/cs3/ocm/core/v1beta1"
	ocmprovider "github.com/cs3org/go-cs3apis/cs3/ocm/provider/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	typesv1beta1 "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/go-chi/render"
	"github.com/opencloud-eu/reva/v3/pkg/appctx"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/httpsig"
	ocmnotification "github.com/opencloud-eu/reva/v3/pkg/ocm/notification"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/reva/v3/pkg/sharedconf"
	"github.com/opencloud-eu/reva/v3/pkg/utils"
)

const (
	SHARE_UNSHARED          = "SHARE_UNSHARED"
	SHARE_CHANGE_PERMISSION = "SHARE_CHANGE_PERMISSION"
)

type notifHandler struct {
	gatewayClient   func() (gateway.GatewayAPIClient, error)
	attester        *ocmnotification.Attester
	contactAttester *ocmnotification.ContactAttester
	signatures      *inboundSignatures
}

func (h *notifHandler) init(c *config) error {
	gatewaySelector, err := pool.GatewaySelector(c.GatewaySvc)
	if err != nil {
		return err
	}
	h.gatewayClient = func() (gateway.GatewayAPIClient, error) { return gatewaySelector.Next() }
	h.signatures, err = newInboundSignatures(c)
	if err != nil || h.signatures == nil {
		return err
	}
	secret := sharedconf.GetJWTSecret("")
	h.attester, err = ocmnotification.NewAttester(secret)
	if err != nil {
		return err
	}
	h.contactAttester, err = ocmnotification.NewContactAttester(secret)
	return err
}

// https://cs3org.github.io/OCM-API/docs.html?branch=develop&repo=OCM-API&user=cs3org#/paths/~1notifications/post
type notificationRequest struct {
	NotificationType string `json:"notificationType" validate:"required"`
	ResourceType     string `json:"resourceType" validate:"required"`
	// Identifier to identify the shared resource at the provider side. This is unique per provider such that if the same resource is shared twice, this providerId will not be repeated.
	ProviderId string `json:"providerId" validate:"required"`
	// Optional additional parameters, depending on the notification and the resource type.
	Notification *notification `json:"notification,omitempty"`
}

type notification struct {
	Owner        string    `json:"owner,omitempty"`
	Grantee      string    `json:"grantee,omitempty"`
	SharedSecret string    `json:"sharedSecret,omitempty"`
	Expiration   uint64    `json:"expiration,omitempty"`
	Protocols    Protocols `json:"protocol,omitempty" validate:"required"`
}

// ErrorMessageResponse is the response returned by the OCM API in case of an error.
// https://cs3org.github.io/OCM-API/docs.html?branch=develop&repo=OCM-API&user=cs3org#/paths/~1notifications/post
type ErrorMessageResponse struct {
	Message          string             `json:"message"`
	ValidationErrors []*ValidationError `json:"validationErrors,omitempty"`
}

// ValidationError is the payload for the validationErrors field in the ErrorMessageResponse.
type ValidationError struct {
	Name    string `json:"name"`
	Message string `json:"message"`
}

// Notifications dispatches any notifications received from remote OCM sites
// according to the specifications at:
// https://cs3org.github.io/OCM-API/docs.html?branch=v1.1.0&repo=OCM-API&user=cs3org#/paths/~1notifications/post
func (h *notifHandler) Notifications(w http.ResponseWriter, r *http.Request) {
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		renderErrorBadRequest(w, r, http.StatusBadRequest, "expected application/json")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxOCMRequestBytes))
	if err != nil {
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		renderErrorBadRequest(w, r, http.StatusBadRequest, errInvalidNotification.Error())
		return
	}
	envelope, err := parseNotificationEnvelope(body)
	if err != nil {
		renderErrorBadRequest(w, r, http.StatusBadRequest, errInvalidNotification.Error())
		return
	}
	if !envelope.isLegacy() {
		h.standardNotification(w, r, body, envelope)
		return
	}
	// Legacy envelopes identify the recipient and grant. Only permissive
	// or disabled ingress accepts them, independently of signature headers.
	if h.signatures != nil && h.signatures.strict {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	var req notificationRequest
	if json.Unmarshal(body, &req) != nil || req.ProviderId == "" || req.Notification == nil || req.Notification.Grantee == "" {
		renderErrorBadRequest(w, r, http.StatusBadRequest, errInvalidNotification.Error())
		return
	}
	ctx := r.Context()
	var status *rpc.Status
	switch req.NotificationType {
	case SHARE_UNSHARED:
		status, err = h.handleShareUnshared(ctx, &req)
		if err != nil {
			appctx.GetLogger(ctx).Error().Msg("error handling legacy OCM withdrawal")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
	case SHARE_CHANGE_PERMISSION:
		if req.Notification.Protocols == nil {
			renderErrorBadRequest(w, r, http.StatusBadRequest, "protocol is required")
			return
		}
		status, err = h.handleShareChangePermission(ctx, &req)
		if err != nil {
			appctx.GetLogger(ctx).Error().Msg("error handling legacy OCM permission change")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
	default:
		renderErrorBadRequest(w, r, http.StatusBadRequest, "notification type is not supported")
		return
	}
	writeNotificationStatus(w, r, status)
}

func writeNotificationStatus(w http.ResponseWriter, r *http.Request, status *rpc.Status) {
	switch status.GetCode() {
	case rpc.Code_CODE_OK:
		w.WriteHeader(http.StatusCreated)
		return
	case rpc.Code_CODE_NOT_FOUND:
		w.WriteHeader(http.StatusNotFound)
		return
	case rpc.Code_CODE_INVALID_ARGUMENT:
		renderErrorBadRequest(w, r, http.StatusBadRequest, errInvalidNotification.Error())
		return
	case rpc.Code_CODE_UNAUTHENTICATED:
		w.WriteHeader(http.StatusUnauthorized)
		return
	case rpc.Code_CODE_PERMISSION_DENIED:
		w.WriteHeader(http.StatusForbidden)
		return
	case rpc.Code_CODE_UNIMPLEMENTED:
		w.WriteHeader(http.StatusNotImplemented)
	default:
		appctx.GetLogger(r.Context()).Error().Str("code", status.GetCode().String()).Msg("error handling OCM notification")
		w.WriteHeader(http.StatusInternalServerError)
	}
}

func (h *notifHandler) handleShareUnshared(ctx context.Context, req *notificationRequest) (*rpc.Status, error) {
	gatewayClient, err := h.gatewayClient()
	if err != nil {
		return nil, fmt.Errorf("error getting gateway client: %w", err)
	}

	o := &typesv1beta1.Opaque{}
	utils.AppendPlainToOpaque(o, "grantee", req.Notification.Grantee)

	res, err := gatewayClient.DeleteOCMCoreShare(ctx, &ocmcore.DeleteOCMCoreShareRequest{
		Id:     req.ProviderId,
		Opaque: o,
	})
	if err != nil {
		return nil, fmt.Errorf("error calling DeleteOCMCoreShare: %w", err)
	}
	return res.GetStatus(), nil
}

func (h *notifHandler) handleShareChangePermission(ctx context.Context, req *notificationRequest) (*rpc.Status, error) {
	gatewayClient, err := h.gatewayClient()
	if err != nil {
		return nil, fmt.Errorf("error getting gateway client: %w", err)
	}

	if req.Notification == nil || req.Notification.Protocols == nil {
		return nil, fmt.Errorf("error getting protocols from notification")
	}

	o := &typesv1beta1.Opaque{}
	utils.AppendPlainToOpaque(o, "grantee", req.Notification.Grantee)
	utils.AppendPlainToOpaque(o, "resourceType", req.ResourceType)

	res, err := gatewayClient.UpdateOCMCoreShare(ctx, &ocmcore.UpdateOCMCoreShareRequest{
		OcmShareId: req.ProviderId,
		Protocols:  getProtocols(req.Notification.Protocols, o),
		Opaque:     o,
	})
	if err != nil {
		return nil, fmt.Errorf("error calling DeleteOCMCoreShare: %w", err)
	}
	return res.GetStatus(), nil
}

func (h *notifHandler) standardNotification(w http.ResponseWriter, r *http.Request, body []byte, envelope notificationEnvelope) {
	claims, known, err := envelope.standardClaims()
	if err != nil {
		renderErrorBadRequest(w, r, http.StatusBadRequest, errInvalidNotification.Error())
		return
	}
	if len(r.Header.Values("Signature")) == 0 || len(r.Header.Values("Signature-Input")) == 0 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if h.attester == nil {
		w.WriteHeader(http.StatusNotImplemented)
		return
	}
	signature, err := httpsig.ParseRequestSignature(r)
	if err != nil {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	claims.SenderDomain, err = senderAuthority(claims.SenderDomain)
	if err != nil {
		renderErrorBadRequest(w, r, http.StatusBadRequest, errInvalidNotification.Error())
		return
	}
	ctx := r.Context()
	gatewayClient, err := h.gatewayClient()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if claims.Type == ocmnotification.ContactRemoved && net.ParseIP(ip) == nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	allowed, err := gatewayClient.IsProviderAllowed(ctx, &ocmprovider.IsProviderAllowedRequest{
		Provider: &ocmprovider.ProviderInfo{Domain: claims.SenderDomain, Services: []*ocmprovider.Service{{Host: ip}}},
	})
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if allowed.GetStatus().GetCode() != rpc.Code_CODE_OK {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	verified, err := h.signatures.verify(ctx, signature, body, claims.SenderDomain, gatewayClient)
	if err != nil || !verified {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	switch {
	case known && claims.ResourceType == "collection":
		if !envelope.matchesCollectionAuthorities(claims, h.signatures.endpoint) {
			renderErrorBadRequest(w, r, http.StatusBadRequest, errInvalidNotification.Error())
			return
		}
		// A collection decline reports request intent and never selects a
		// share, including when notification.file carries a providerId.
		w.WriteHeader(http.StatusNotImplemented)
	case claims.Type == ocmnotification.ContactRemoved:
		h.removeNotifiedContact(w, r, gatewayClient, envelope, body, claims.SenderDomain)
	case claims.Type == ocmnotification.PermissionChange || claims.Type == ocmnotification.Unshare:
		claims.BodyDigest = strings.Join(r.Header.Values("Content-Digest"), ", ")
		code, err := h.applyStandardNotification(ctx, gatewayClient, claims)
		if err != nil {
			appctx.GetLogger(ctx).Error().Msg("error applying OCM notification")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		writeNotificationStatus(w, r, code)
	default:
		if known {
			w.WriteHeader(http.StatusNotImplemented)
		} else {
			w.WriteHeader(http.StatusCreated)
		}
	}
}

func (h *notifHandler) applyStandardNotification(ctx context.Context, client gateway.GatewayAPIClient, claims ocmnotification.Claims) (*rpc.Status, error) {
	token, err := h.attester.Sign(claims)
	if err != nil {
		return nil, err
	}
	opaque := utils.AppendPlainToOpaque(&typesv1beta1.Opaque{}, ocmnotification.AttestationKey, token)
	if claims.Type == ocmnotification.Unshare {
		response, err := client.DeleteOCMCoreShare(ctx, &ocmcore.DeleteOCMCoreShareRequest{Opaque: opaque})
		return response.GetStatus(), err
	}
	response, err := client.UpdateOCMCoreShare(ctx, &ocmcore.UpdateOCMCoreShareRequest{Opaque: opaque})
	return response.GetStatus(), err
}

func renderJSON(w http.ResponseWriter, r *http.Request, statusCode int, resp any) {
	render.Status(r, statusCode)
	render.JSON(w, r, resp)
}

func renderErrorBadRequest(w http.ResponseWriter, r *http.Request, statusCode int, message string) {
	resp := &ErrorMessageResponse{
		Message: "BAD_REQUEST",
		ValidationErrors: []*ValidationError{
			{
				Name:    "notification",
				Message: message,
			},
		},
	}
	renderJSON(w, r, statusCode, resp)
}
