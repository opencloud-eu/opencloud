// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmcore

import (
	"context"
	"errors"
	"time"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	typespb "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/opencloud-eu/reva/v3/internal/ocmnotify"
	"github.com/opencloud-eu/reva/v3/pkg/errtypes"
	"github.com/opencloud-eu/reva/v3/pkg/events"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/notification"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/share"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/status"
	"google.golang.org/protobuf/proto"
)

func (s *service) notificationClaims(opaque *typespb.Opaque, operation string) (*notification.Claims, bool) {
	fields := opaque.GetMap()
	if entry, ok := fields[notification.AttestationKey]; ok {
		if entry.GetDecoder() != "plain" {
			return nil, true
		}
		claims, err := s.attester.Verify(string(entry.GetValue()), operation)
		if err != nil {
			return nil, true
		}
		return claims, true
	}
	_, domain := fields["senderDomain"]
	_, sdom := fields["sdom"]
	return nil, domain || sdom
}

func remoteShare(claims *notification.Claims) (share.RemoteShare, bool) {
	ref := share.RemoteShare{SenderDomain: claims.SenderDomain, ProviderID: claims.ProviderID}
	switch claims.ResourceType {
	case "file":
		ref.ResourceType = provider.ResourceType_RESOURCE_TYPE_FILE
	case "folder":
		ref.ResourceType = provider.ResourceType_RESOURCE_TYPE_CONTAINER
	default:
		return ref, false
	}
	switch claims.ShareType {
	case "":
	case "user":
		ref.ShareType = ocm.ShareType_SHARE_TYPE_USER
	case "group":
		ref.ShareType = ocm.ShareType_SHARE_TYPE_GROUP
	default:
		return ref, false
	}
	return ref, true
}

func (s *service) updateAttestedShare(ctx context.Context, claims *notification.Claims) *rpc.Status {
	if claims == nil {
		return status.NewPermissionDenied(ctx, nil, "invalid OCM notification attestation")
	}
	repo, ok := s.repo.(share.RemoteRepository)
	if !ok {
		return status.NewUnimplemented(ctx, nil, "provider-scoped OCM updates are not supported")
	}
	if claims.Permissions != nil {
		for _, permission := range *claims.Permissions {
			switch permission {
			case "read", "write", "create", "update":
			default:
				return status.NewUnimplemented(ctx, nil, "notification permission is not supported")
			}
		}
	}
	ref, ok := remoteShare(claims)
	if !ok {
		return remoteMutationStatus(ctx, share.ErrShareNotFound)
	}
	if claims.Permissions == nil {
		_, err := repo.GetReceivedShareByRemote(ctx, ref)
		return remoteMutationStatus(ctx, err)
	}
	update := func(received *ocm.ReceivedShare) ([]*ocm.Protocol, error) {
		folder := received.GetResourceType() == provider.ResourceType_RESOURCE_TYPE_CONTAINER //nolint:staticcheck // CS3 compatibility field
		perms, err := notificationPermissions(*claims.Permissions, folder)
		if err != nil {
			return nil, err
		}
		return updateWebDAVSnapshot(received.GetProtocols(), perms)
	}
	if receipts, ok := repo.(share.RemotePermissionReceiptRepository); ok && s.eventStream != nil {
		receipt, err := receipts.UpdateReceivedShareByRemoteWithReceipt(ctx, ref, update)
		if err == nil && receipt != nil && receipt.Changed {
			s.publishShareUpdate(ctx, receipt.Share)
		}
		return remoteMutationStatus(ctx, err)
	}
	return remoteMutationStatus(ctx, repo.UpdateReceivedShareByRemote(ctx, ref, update))
}

func updateWebDAVSnapshot(stored []*ocm.Protocol, permissions *ocm.SharePermissions) ([]*ocm.Protocol, error) {
	found := false
	for _, protocol := range stored {
		if webDAV := protocol.GetWebdavOptions(); webDAV != nil {
			found = true
			if !proto.Equal(webDAV.GetPermissions(), permissions) {
				return replaceWebDAVPermissions(stored, permissions), nil
			}
		}
	}
	if !found {
		return nil, errtypes.NotSupported("received share has no WebDAV protocol")
	}
	return nil, nil
}

func notificationPermissions(values []string, folder bool) (*ocm.SharePermissions, error) {
	p := &provider.ResourcePermissions{}
	var write, create, update bool
	for _, permission := range values {
		switch permission {
		case "read":
			p.GetPath = true
			p.GetQuota = true
			p.InitiateFileDownload = true
			p.ListContainer = true
			p.ListRecycle = true
			p.Stat = true
		case "write":
			write = true
		case "create":
			create = true
		case "update":
			update = true
		}
	}
	// A folder upload can both create and overwrite files. A file grant has
	// no child resources to create.
	if (!folder && create) || (folder && !write && create != update) {
		return nil, errtypes.NotSupported("notification create and update rights are not representable")
	}
	p.InitiateFileUpload = write || update
	p.RestoreRecycleItem = write
	p.CreateContainer = folder && (write || create)
	p.Move = folder && write
	p.Delete = folder && write
	return &ocm.SharePermissions{Permissions: p}, nil
}

func (s *service) deleteAttestedShare(ctx context.Context, claims *notification.Claims) *rpc.Status {
	if claims == nil {
		return status.NewPermissionDenied(ctx, nil, "invalid OCM notification attestation")
	}
	repo, ok := s.repo.(share.RemoteRepository)
	if !ok {
		return status.NewUnimplemented(ctx, nil, "provider-scoped OCM deletes are not supported")
	}
	ref, ok := remoteShare(claims)
	if !ok {
		return remoteMutationStatus(ctx, share.ErrShareNotFound)
	}
	received, err := repo.DeleteReceivedShareByRemote(ctx, ref)
	if err == nil {
		if grantee := s.receivedEventRecipient(ctx, received); grantee != nil {
			s.publishShareDelete(ctx, received, grantee)
		}
	}
	return remoteMutationStatus(ctx, err)
}

func remoteMutationStatus(ctx context.Context, err error) *rpc.Status {
	if err == nil {
		return status.NewOK(ctx)
	}
	if _, ok := errors.AsType[errtypes.NotFound](err); ok {
		return status.NewNotFound(ctx, "remote ocm share not found")
	}
	if _, ok := errors.AsType[errtypes.NotSupported](err); ok {
		return status.NewUnimplemented(ctx, nil, "received share does not support permission updates")
	}
	return status.NewInternal(ctx, "error applying OCM notification")
}

func (s *service) receivedEventRecipient(ctx context.Context, received *ocm.ReceivedShare) *userpb.UserId {
	if s.eventStream == nil || received.GetGrantee().GetType() != provider.GranteeType_GRANTEE_TYPE_USER ||
		received.GetRecipientType() == ocm.RecipientType_RECIPIENT_TYPE_GROUP ||
		received.GetShareType() == ocm.ShareType_SHARE_TYPE_GROUP { //nolint:staticcheck // Existing received grants use the compatibility field.
		return nil
	}
	switch received.GetResourceType() { //nolint:staticcheck // Existing received grants use the compatibility field.
	case provider.ResourceType_RESOURCE_TYPE_FILE, provider.ResourceType_RESOURCE_TYPE_CONTAINER:
		return ocmnotify.VerifiedLocalRecipient(ctx, s.gatewaySelector, received.GetGrantee().GetUserId())
	default:
		return nil
	}
}

func (s *service) publishShareUpdate(ctx context.Context, received *ocm.ReceivedShare) {
	grantee := s.receivedEventRecipient(ctx, received)
	if grantee == nil {
		return
	}

	var permissions *provider.ResourcePermissions
	for _, protocol := range received.GetProtocols() {
		if webDAV := protocol.GetWebdavOptions(); webDAV != nil {
			permissions = webDAV.GetPermissions().GetPermissions()
			break
		}
	}
	if err := events.Publish(ctx, s.eventStream, events.OCMCoreShareUpdated{
		ShareID:      received.GetId().GetOpaqueId(),
		Executant:    received.GetCreator(),
		Sharer:       received.GetOwner(),
		Grantee:      grantee,
		ResourceName: received.GetName(),
		Permissions:  permissions,
		CTime:        received.GetMtime(),
	}); err != nil {
		s.log.Error().Err(err).Msg("failed to publish the ocmcore permission change event")
	}
}

func (s *service) publishShareDelete(ctx context.Context, received *ocm.ReceivedShare, grantee *userpb.UserId) {
	if s.eventStream == nil {
		return
	}
	if err := events.Publish(ctx, s.eventStream, events.OCMCoreShareDelete{
		ShareID:      received.GetId().GetOpaqueId(),
		Executant:    received.GetCreator(),
		Sharer:       received.GetOwner(),
		Grantee:      grantee,
		ResourceName: received.GetName(),
		CTime:        &typespb.Timestamp{Seconds: uint64(time.Now().Unix())},
	}); err != nil {
		s.log.Error().Err(err).Msg("failed to publish the ocmcore share deleted event")
	}
}
