// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmshareprovider

import (
	"context"
	"slices"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/reva/v3/pkg/appctx"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/client"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/providerdomain"
	"google.golang.org/protobuf/proto"
)

func (s *service) notifyReceivedState(ctx context.Context, user *userpb.User, before, written *ocm.ReceivedShare, explicitDecline bool) {
	if before == nil || written == nil || before.GetState() == written.GetState() {
		return
	}
	var event string
	switch written.GetState() {
	case ocm.ShareState_SHARE_STATE_ACCEPTED:
		// The gateway sets the legacy transfer state before scheduling the job.
		for _, protocol := range written.GetProtocols() {
			if slices.Contains(protocol.GetWebdavOptions().GetAccessTypes(), ocm.AccessType_ACCESS_TYPE_DATATX) {
				return
			}
		}
		event = "SHARE_ACCEPTED"
	case ocm.ShareState_SHARE_STATE_REJECTED:
		if !explicitDecline {
			return
		}
		event = "SHARE_DECLINED"
	default:
		return
	}
	domain, err := providerdomain.CanonicalOCMHost(written.GetCreator().GetIdp())
	sender := s.notifications
	resourceType := receivedNoticeResourceType(written)
	if err != nil || domain == sender.domain || written.GetRemoteShareId() == "" || resourceType == "" ||
		written.GetGrantee().GetType() != provider.GranteeType_GRANTEE_TYPE_USER ||
		!proto.Equal(user.GetId(), written.GetGrantee().GetUserId()) {
		return
	}

	noticeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sender.timeout)
	defer cancel()
	log := appctx.GetLogger(ctx).With().Str("peer", domain).Str("notification_type", event).Logger()
	discovery, err := sender.peers.Discover(noticeCtx, domain)
	if err != nil {
		log.Warn().Msg("could not discover the OCM share creator over HTTPS")
		return
	}
	if !slices.Contains(discovery.Capabilities, "notifications") {
		return
	}
	directory, err := s.gatewaySelector.Next()
	if err != nil {
		log.Warn().Msg("could not contact the OCM provider directory")
		return
	}
	endpoint, err := sender.peers.Endpoint(noticeCtx, domain, discovery.Endpoint, directory)
	if err != nil {
		log.Warn().Msg("OCM share creator advertised an unauthorized notification endpoint")
		return
	}

	ref := &ocm.ShareReference{Spec: &ocm.ShareReference_Id{Id: written.GetId()}}
	current, err := s.repo.GetReceivedShare(noticeCtx, user, ref)
	if err != nil || !proto.Equal(current, written) {
		return
	}

	hc := sender.peers.HTTPClient(domain)
	defer hc.CloseIdleConnections()
	outcome, err := client.NotifySignedPeer(noticeCtx, hc, endpoint, sender.key, client.StandardNotification{
		NotificationType: event,
		SenderDomain:     sender.domain,
		ResourceType:     resourceType,
		ShareType:        "user",
		Notification: client.StandardNotificationPayload{
			File: client.StandardNotificationFile{ProviderID: written.GetRemoteShareId()},
		},
	})
	if err != nil {
		log.Warn().Str("outcome", string(outcome)).Msg(err.Error())
	}
}

func receivedNoticeResourceType(s *ocm.ReceivedShare) string {
	switch s.GetSharedResourceType() {
	case ocm.SharedResourceType_SHARE_RESOURCE_TYPE_FILE:
		return "file"
	case ocm.SharedResourceType_SHARE_RESOURCE_TYPE_CONTAINER:
		return "folder"
	case ocm.SharedResourceType_SHARE_RESOURCE_TYPE_INVALID:
		// Existing OpenCloud grants carry the CS3 compatibility field.
		switch s.GetResourceType() { //nolint:staticcheck // Read existing received grants.
		case provider.ResourceType_RESOURCE_TYPE_FILE:
			return "file"
		case provider.ResourceType_RESOURCE_TYPE_CONTAINER:
			return "folder"
		}
	}
	return ""
}
