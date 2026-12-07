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
			if permission != "read" && permission != "write" {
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
	err := repo.UpdateReceivedShareByRemote(ctx, ref, func(received *ocm.ReceivedShare) ([]*ocm.Protocol, error) {
		folder := received.GetResourceType() == provider.ResourceType_RESOURCE_TYPE_CONTAINER //nolint:staticcheck // CS3 compatibility field
		perms := notificationPermissions(*claims.Permissions, folder)
		return updateWebDAVSnapshot(received.GetProtocols(), perms)
	})
	return remoteMutationStatus(ctx, err)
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

func notificationPermissions(values []string, folder bool) *ocm.SharePermissions {
	p := &provider.ResourcePermissions{}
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
			p.InitiateFileUpload = true
			p.RestoreRecycleItem = true
			p.Move = folder
			p.CreateContainer = folder
			p.Delete = folder
		}
	}
	return &ocm.SharePermissions{Permissions: p}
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
		s.publishShareDelete(ctx, received, received.GetGrantee().GetUserId())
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
