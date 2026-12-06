// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocminvitemanager

import (
	"context"
	"errors"
	"slices"
	"time"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	"github.com/opencloud-eu/reva/v3/pkg/appctx"
	"github.com/opencloud-eu/reva/v3/pkg/errtypes"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/client"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/httpsig"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/invite"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/notification"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/notification/peer"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/providerdomain"
	ocmuser "github.com/opencloud-eu/reva/v3/pkg/ocm/user"
	"google.golang.org/protobuf/proto"
)

type contactNotifier struct {
	local   string
	timeout time.Duration
	key     *httpsig.Key
	peers   *peer.Client
}

func newContactNotifier(c *config, key *httpsig.Key) (*contactNotifier, error) {
	if key == nil {
		return nil, nil
	}
	local, err := providerdomain.CanonicalOCMHost(c.ProviderDomain)
	if err != nil {
		return nil, errors.New("ocminvitemanager.signing_key requires a valid provider_domain")
	}
	if _, err := peer.ParseURL("https://" + local); err != nil {
		return nil, errors.New("ocminvitemanager.signing_key requires a valid provider_domain")
	}
	timeout := time.Duration(c.OCMClientTimeout) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	peers, err := peer.New(false, timeout, c.HTTPSigPrivatePeers)
	if err != nil {
		return nil, err
	}
	return &contactNotifier{local: local, timeout: timeout, key: key, peers: peers}, nil
}

func (s *service) deleteLocalContact(ctx context.Context, owner, actor *userpb.UserId) error {
	if s.contactNotifier == nil {
		return s.repo.DeleteRemoteUser(ctx, owner, actor)
	}
	remover, ok := s.repo.(invite.VerifiedContactRepository)
	if !ok {
		return errtypes.NotSupported("contact repository cannot verify an exact removal")
	}
	receipt, err := remover.DeleteVerifiedRemoteUser(ctx, owner, actor, invite.ContactRemovalOptions{
		CheckUnboundOwner: func() error {
			checkCtx, cancel := context.WithTimeout(ctx, s.contactNotifier.timeout)
			defer cancel()
			resolved, err := s.resolveHistoricalOwner(checkCtx, owner.GetOpaqueId())
			if err != nil || !proto.Equal(resolved, owner) {
				return invite.ErrContactIdentityConflict
			}
			return nil
		},
	})
	if err != nil || receipt == nil || !receipt.Changed {
		return err
	}

	noticeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.contactNotifier.timeout)
	defer cancel()
	if err := s.notifyContactRemoval(noticeCtx, receipt); err != nil {
		appctx.GetLogger(ctx).Warn().Err(err).Msg("could not notify peer after local contact removal")
	}
	return nil
}

func (s *service) notifyContactRemoval(ctx context.Context, receipt *invite.RemoteUserRemoval) error {
	owner, remote := receipt.Initiator, receipt.RemoteUser
	if err := invite.ValidateContact(owner, remote); err != nil {
		return err
	}

	notifier := s.contactNotifier
	domain, err := invite.ContactProvider(remote.GetIdp())
	if err != nil || domain == notifier.local {
		return errors.New("contact has no verified remote provider")
	}
	discovery, err := notifier.peers.Discover(ctx, domain)
	if err != nil {
		return errors.New("could not discover the OCM contact peer over HTTPS")
	}
	if !slices.Contains(discovery.Capabilities, "notifications") {
		return errors.New("OCM peer does not advertise notifications")
	}
	directory, err := s.gatewaySelector.Next()
	if err != nil {
		return errors.New("could not contact the OCM provider directory")
	}
	endpoint, err := notifier.peers.Endpoint(ctx, domain, discovery.Endpoint, directory)
	if err != nil {
		return errors.New("OCM peer advertised an unauthorized notification endpoint")
	}

	// The local OCM authority already qualifies the owner when its IdP
	// is the same server. An unrelated IdP is part of the advertised ID.
	actor := ocmuser.FormatOCMUser(owner)
	if invite.ContactAlias(actor, owner.GetOpaqueId(), notifier.local) {
		actor = owner.GetOpaqueId()
	}
	hc := notifier.peers.HTTPClient(domain)
	defer hc.CloseIdleConnections()
	_, err = client.NotifySignedPeer(ctx, hc, endpoint, notifier.key, client.StandardNotification{
		NotificationType: notification.ContactRemoved,
		SenderDomain:     notifier.local,
		ShareType:        "user",
		Notification: client.StandardNotificationPayload{User: &client.StandardNotificationUser{
			UserID:       actor + "@" + notifier.local,
			TargetUserID: remote.GetOpaqueId() + "@" + domain,
		}},
	})
	return err
}
