// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmd

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	invitepb "github.com/cs3org/go-cs3apis/cs3/ocm/invite/v1beta1"
	typespb "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/opencloud-eu/reva/v3/pkg/appctx"
	ocmnotification "github.com/opencloud-eu/reva/v3/pkg/ocm/notification"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/providerdomain"
	"github.com/opencloud-eu/reva/v3/pkg/utils"
)

// removeNotifiedContact runs only after provider policy and signature verification.
func (h *notifHandler) removeNotifiedContact(w http.ResponseWriter, r *http.Request, client gateway.GatewayAPIClient, envelope notificationEnvelope, body []byte, sender string) {
	if h.contactAttester == nil {
		w.WriteHeader(http.StatusNotImplemented)
		return
	}
	user, _ := notificationObject(envelope.payload["user"]) // validated by standardClaims
	actorAddress, _ := notificationString(user["userId"])
	targetAddress, _ := notificationString(user["targetUserId"])
	actor, actorHost, actorErr := providerdomain.ParseOCMAddress(actorAddress)
	target, targetHost, targetErr := providerdomain.ParseOCMAddress(targetAddress)
	endpoint, err := url.Parse(h.signatures.endpoint)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	local, err := senderAuthority(endpoint.Host)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if actorErr != nil || targetErr != nil || actorHost != sender || targetHost != local || sender == local {
		renderErrorBadRequest(w, r, http.StatusBadRequest, errInvalidNotification.Error())
		return
	}
	digest := sha256.Sum256(body)
	claims := ocmnotification.ContactClaims{
		SenderDomain: sender, ActorID: actor, TargetDomain: local, TargetID: target,
		BodyDigest: hex.EncodeToString(digest[:]),
	}
	token, err := h.contactAttester.Sign(claims)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	res, err := client.DeleteAcceptedUser(r.Context(), &invitepb.DeleteAcceptedUserRequest{
		RemoteUserId: claims.Actor(),
		Opaque:       utils.AppendPlainToOpaque(&typespb.Opaque{}, ocmnotification.ContactAttestationKey, token),
	})
	if err != nil || res.GetStatus() == nil {
		appctx.GetLogger(r.Context()).Error().Msg("error applying OCM contact removal")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	writeNotificationStatus(w, r, res.GetStatus())
}
