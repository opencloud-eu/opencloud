// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocminvitemanager

import (
	"context"
	"errors"
	"strings"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpcpb "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	"github.com/opencloud-eu/reva/v3/internal/ocmnotify"
	"github.com/opencloud-eu/reva/v3/pkg/appctx"
	"github.com/opencloud-eu/reva/v3/pkg/events"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/invite"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/notification"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/providerdomain"
	ocmuser "github.com/opencloud-eu/reva/v3/pkg/ocm/user"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/status"
	"github.com/opencloud-eu/reva/v3/pkg/sharedconf"
	"github.com/opencloud-eu/reva/v3/pkg/utils"
	"google.golang.org/protobuf/proto"
)

func (s *service) deleteNotifiedContact(ctx context.Context, claims *notification.ContactClaims) *rpcpb.Status {
	local, err := providerdomain.CanonicalOCMHost(s.conf.ProviderDomain)
	if err != nil || local != claims.TargetDomain {
		return status.NewPermissionDenied(ctx, nil, "contact target is not local")
	}
	identities, canResolve := s.repo.(invite.ContactIdentityRepository)
	remover, canRemove := s.repo.(invite.ExactContactRepository)
	if !canResolve || !canRemove {
		return status.NewUnimplemented(ctx, nil, "contact repository cannot remove an exact pair")
	}

	actor := claims.Actor()
	owner, err := s.resolveNotifiedOwner(ctx, identities, claims, actor)
	if errors.Is(err, invite.ErrContactIdentityConflict) {
		return status.NewPermissionDenied(ctx, nil, "contact owner cannot be verified")
	}
	if err != nil {
		return status.NewInternal(ctx, "error resolving contact owner")
	}
	if owner == nil {
		return status.NewOK(ctx)
	}

	var receipt *invite.RemoteUserRemoval
	if verified, ok := s.repo.(invite.VerifiedContactRepository); ok {
		receipt, err = verified.DeleteVerifiedRemoteUser(ctx, owner, actor, invite.ContactRemovalOptions{MatchActorAlias: true})
	} else {
		receipt, err = remover.DeleteRemoteUserWithReceipt(ctx, owner, actor)
	}
	if errors.Is(err, invite.ErrContactIdentityConflict) {
		return status.NewPermissionDenied(ctx, nil, "contact owner cannot be verified")
	}
	if err != nil {
		return status.NewInternal(ctx, "error removing contact pair")
	}
	s.publishContactRemoved(ctx, receipt, owner, actor)
	return status.NewOK(ctx)
}

func (s *service) publishContactRemoved(ctx context.Context, receipt *invite.RemoteUserRemoval, owner, actor *userpb.UserId) {
	if s.eventStream == nil || s.gatewaySelector == nil || receipt == nil || !receipt.Changed ||
		!proto.Equal(receipt.Initiator, owner) {
		return
	}
	executant := receipt.RemoteUser
	domain, err := invite.ContactProvider(executant.GetIdp())
	if err != nil || domain != actor.GetIdp() ||
		(executant.GetOpaqueId() != actor.GetOpaqueId() && !invite.ContactAlias(executant.GetOpaqueId(), actor.GetOpaqueId(), domain)) {
		return
	}
	timestamp := utils.TSNow()
	recipient := ocmnotify.VerifiedLocalRecipient(ctx, s.gatewaySelector, receipt.Initiator)
	if recipient == nil {
		return
	}

	if err := events.Publish(ctx, s.eventStream, events.OCMContactRemoved{
		Executant: executant, Recipient: recipient, Timestamp: timestamp,
	}); err != nil {
		appctx.GetLogger(ctx).Error().Err(err).Msg("failed to publish the inbound OCM contact removal event")
	}
}

func (s *service) resolveNotifiedOwner(ctx context.Context, identities invite.ContactIdentityRepository, claims *notification.ContactClaims, actor *userpb.UserId) (*userpb.UserId, error) {
	candidates := []string{claims.TargetID}
	// OpenCloud also sends FormatOCMUser(owner) as the opaque wire ID. A
	// prefix is only a lookup candidate. The resolved IdP must match the suffix.
	if last := strings.LastIndexByte(claims.TargetID, '@'); last > 0 && last < len(claims.TargetID)-1 {
		candidates = append(candidates, claims.TargetID[:last])
	}
	var match *userpb.UserId
	for _, id := range candidates {
		owner, err := identities.GetContactIdentity(ctx, &userpb.UserId{OpaqueId: id, Idp: claims.TargetDomain}, actor)
		if errors.Is(err, invite.ErrContactOwnerUnbound) {
			owner, err = s.resolveHistoricalOwner(ctx, id)
		}
		if err != nil {
			return nil, err
		}
		if owner == nil {
			continue
		}
		if owner.GetOpaqueId() != id || (sharedconf.MultiTenantEnabled() && owner.GetTenantId() == "") ||
			!matchesNotifiedTarget(claims, owner) ||
			match != nil {
			return nil, invite.ErrContactIdentityConflict
		}
		match = owner
	}
	return match, nil
}

func matchesNotifiedTarget(claims *notification.ContactClaims, owner *userpb.UserId) bool {
	opaque := owner.GetOpaqueId()
	formatted := ocmuser.FormatOCMUser(owner)
	return claims.TargetID == opaque || claims.TargetID == formatted ||
		(invite.ContactAlias(formatted, opaque, claims.TargetDomain) &&
			invite.ContactAlias(claims.TargetID, opaque, claims.TargetDomain))
}

func (s *service) resolveHistoricalOwner(ctx context.Context, id string) (*userpb.UserId, error) {
	// The wire address cannot establish the tenant of an unbound row.
	if sharedconf.MultiTenantEnabled() || s.gatewaySelector == nil {
		return nil, invite.ErrContactIdentityConflict
	}
	gw, err := s.gatewaySelector.Next()
	if err != nil {
		return nil, err
	}
	res, err := gw.GetUserByClaim(ctx, &userpb.GetUserByClaimRequest{
		Claim: "userid", Value: id, SkipFetchingUserGroups: true,
	})
	if err != nil {
		return nil, err
	}
	owner := res.GetUser().GetId()
	if res.GetStatus() == nil || res.GetStatus().GetCode() != rpcpb.Code_CODE_OK ||
		owner.GetType() != userpb.UserType_USER_TYPE_PRIMARY || owner.GetOpaqueId() != id ||
		strings.TrimSpace(owner.GetIdp()) == "" {
		return nil, invite.ErrContactIdentityConflict
	}
	return owner, nil
}
