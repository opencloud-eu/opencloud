// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmd

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	ocmcore "github.com/cs3org/go-cs3apis/cs3/ocm/core/v1beta1"
	ocmprovider "github.com/cs3org/go-cs3apis/cs3/ocm/provider/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"

	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/peer"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

// standardNotification is a notification in the format of the OCM specification.
// It names its sender, so it can be verified.
type standardNotification struct {
	Type         string          `json:"notificationType"`
	SenderDomain string          `json:"senderDomain"`
	ResourceType string          `json:"resourceType"`
	ShareType    json.RawMessage `json:"shareType"`
	Notification struct {
		File struct {
			ProviderID  string          `json:"providerId"`
			Permissions json.RawMessage `json:"permissions"`
		} `json:"file"`
	} `json:"notification"`
}

// handleStandard applies a notification that is signed by the server it names as its sender.
func (h *notifHandler) handleStandard(ctx context.Context, r *http.Request, body []byte, n *standardNotification) (*rpc.Status, error) {
	file := n.Notification.File
	aboutShare := n.Type == SHARE_UNSHARED || n.Type == SHARE_CHANGE_PERMISSION

	var shareType string
	if n.ShareType != nil {
		err := json.Unmarshal(n.ShareType, &shareType)
		if err != nil || (aboutShare && shareType == "") {
			return status.NewInvalidArg(ctx, "shareType must be a non-empty string"), nil
		}
	}
	var permissions []string
	if file.Permissions != nil {
		err := json.Unmarshal(file.Permissions, &permissions)
		if err != nil || (aboutShare && (permissions == nil || slices.Contains(permissions, ""))) {
			return status.NewInvalidArg(ctx, "file.permissions must be an array of non-empty strings"), nil
		}
	}

	host, err := peer.Host(n.SenderDomain)
	switch {
	case err != nil:
		return status.NewInvalidArg(ctx, "senderDomain is not in the form <host> or <host>:<port>"), nil
	case n.Type == "" || (n.ResourceType == "" && shareType == ""):
		return status.NewInvalidArg(ctx, "notificationType or resourceType is missing"), nil
	case aboutShare && (n.ResourceType == "" || file.ProviderID == ""):
		return status.NewInvalidArg(ctx, "resourceType or file.providerId is missing"), nil
	case aboutShare && n.ResourceType != "file" && n.ResourceType != "folder":
		return status.NewInvalidArg(ctx, "unsupported resourceType"), nil
	}

	gatewayClient, err := h.gatewaySelector.Next()
	if err != nil {
		return nil, err
	}
	clientIP, err := utils.GetClientIP(r)
	if err != nil {
		return nil, err
	}
	allowed, err := gatewayClient.IsProviderAllowed(ctx, &ocmprovider.IsProviderAllowedRequest{
		Provider: &ocmprovider.ProviderInfo{Domain: host, Services: []*ocmprovider.Service{{Host: clientIP}}},
	})
	if err != nil {
		return nil, err
	}
	if allowed.GetStatus().GetCode() != rpc.Code_CODE_OK {
		return status.NewUnauthenticated(ctx, errors.New(allowed.GetStatus().GetMessage()), "provider not authorized"), nil
	}
	// a server that sends this format always signs it
	if err := h.signatures.peers.Verify(ctx, r, body, h.signatures.endpoint, host, true); err != nil {
		appctx.GetLogger(ctx).Info().Err(err).Str("sender", host).Msg("refused an OCM notification")
		return status.NewUnauthenticated(ctx, err, "invalid HTTP signature"), nil
	}

	if aboutShare && shareType != "" && shareType != "user" {
		return status.NewNotFound(ctx, "there are only shares with users"), nil
	}
	ctx, err = utils.GetServiceUserContextWithContext(ctx, gatewayClient, h.serviceAccountID, h.serviceAccountSecret)
	if err != nil {
		return nil, err
	}
	o := utils.AppendPlainToOpaque(nil, "sender", host)
	utils.AppendPlainToOpaque(o, "resourceType", n.ResourceType)
	switch n.Type {
	case SHARE_UNSHARED:
		res, err := gatewayClient.DeleteOCMCoreShare(ctx, &ocmcore.DeleteOCMCoreShareRequest{Id: file.ProviderID, Opaque: o})
		return res.GetStatus(), err
	case SHARE_CHANGE_PERMISSION:
		if permissions == nil {
			// they are optional, without them nothing changed
			return status.NewOK(ctx), nil
		}
		utils.AppendJSONToOpaque(o, "permissions", permissions)
		res, err := gatewayClient.UpdateOCMCoreShare(ctx, &ocmcore.UpdateOCMCoreShareRequest{OcmShareId: file.ProviderID, Opaque: o})
		return res.GetStatus(), err
	case "SHARE_ACCEPTED", "SHARE_DECLINED", "REQUEST_RESHARE", "REQUEST_SHARE", "CONTACT_REMOVED":
		return status.NewUnimplemented(ctx, nil, n.Type+" is not supported"), nil
	}
	// the specification forbids to refuse a type only because it is unknown
	return status.NewOK(ctx), nil
}
