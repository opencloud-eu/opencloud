// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmd

import (
	"context"
	"errors"
	"net/http"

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
	Type         string `json:"notificationType"`
	SenderDomain string `json:"senderDomain"`
	ResourceType string `json:"resourceType"`
	ShareType    string `json:"shareType"`
	Notification struct {
		File struct {
			ProviderID  string   `json:"providerId"`
			Permissions []string `json:"permissions"`
		} `json:"file"`
	} `json:"notification"`
}

// handleStandard applies a notification that is signed by the server it names as its sender.
func (h *notifHandler) handleStandard(ctx context.Context, r *http.Request, body []byte, n *standardNotification) (*rpc.Status, error) {
	file := n.Notification.File
	aboutShare := n.Type == SHARE_UNSHARED || n.Type == SHARE_CHANGE_PERMISSION
	host, err := peer.Host(n.SenderDomain)
	switch {
	case err != nil:
		return status.NewInvalidArg(ctx, "senderDomain is not in the form <host> or <host>:<port>"), nil
	case n.Type == "" || (n.ResourceType == "" && n.ShareType == ""):
		return status.NewInvalidArg(ctx, "notificationType or resourceType is missing"), nil
	case aboutShare && (n.ResourceType == "" || file.ProviderID == ""):
		return status.NewInvalidArg(ctx, "resourceType or file.providerId is missing"), nil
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

	if n.ShareType != "" && n.ShareType != "user" && aboutShare {
		return status.NewNotFound(ctx, "there are only shares with users"), nil
	}
	ctx, err = utils.GetServiceUserContextWithContext(ctx, gatewayClient, h.serviceAccountID, h.serviceAccountSecret)
	if err != nil {
		return nil, err
	}
	o := utils.AppendPlainToOpaque(nil, "sender", host)
	switch n.Type {
	case SHARE_UNSHARED:
		res, err := gatewayClient.DeleteOCMCoreShare(ctx, &ocmcore.DeleteOCMCoreShareRequest{Id: file.ProviderID, Opaque: o})
		return res.GetStatus(), err
	case SHARE_CHANGE_PERMISSION:
		if file.Permissions == nil {
			// they are optional, without them nothing changed
			return status.NewOK(ctx), nil
		}
		utils.AppendJSONToOpaque(o, "permissions", file.Permissions)
		res, err := gatewayClient.UpdateOCMCoreShare(ctx, &ocmcore.UpdateOCMCoreShareRequest{OcmShareId: file.ProviderID, Opaque: o})
		return res.GetStatus(), err
	case "SHARE_ACCEPTED", "SHARE_DECLINED", "REQUEST_RESHARE", "REQUEST_SHARE", "CONTACT_REMOVED":
		return status.NewUnimplemented(ctx, nil, n.Type+" is not supported"), nil
	}
	// the specification forbids to refuse a type only because it is unknown
	return status.NewOK(ctx), nil
}
