// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package json

import (
	"context"

	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/providerdomain"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/share"
	"google.golang.org/protobuf/proto"
)

var (
	_ share.RemoteRepository                  = (*mgr)(nil)
	_ share.RemotePermissionReceiptRepository = (*mgr)(nil)
)

func (m *mgr) GetReceivedShareByRemote(ctx context.Context, ref share.RemoteShare) (*ocm.ReceivedShare, error) {
	unlock, err := m.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	_, received, err := m.lookupRemote(ref)
	return received, err
}

func (m *mgr) UpdateReceivedShareByRemote(ctx context.Context, ref share.RemoteShare, update func(*ocm.ReceivedShare) ([]*ocm.Protocol, error)) error {
	_, err := m.UpdateReceivedShareByRemoteWithReceipt(ctx, ref, update)
	return err
}

func (m *mgr) UpdateReceivedShareByRemoteWithReceipt(ctx context.Context, ref share.RemoteShare, update func(*ocm.ReceivedShare) ([]*ocm.Protocol, error)) (*share.ReceivedPermissionUpdate, error) {
	unlock, err := m.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	id, received, err := m.lookupRemote(ref)
	if err != nil {
		return nil, err
	}

	protocols, err := update(proto.CloneOf(received))
	if err != nil {
		return nil, err
	}
	if protocols == nil {
		return &share.ReceivedPermissionUpdate{}, nil
	}
	candidate := proto.CloneOf(received)
	candidate.Protocols = protocols
	if proto.Equal(candidate, received) {
		return &share.ReceivedPermissionUpdate{}, nil
	}
	candidate.Mtime, err = nextShareMtime(received.GetMtime())
	if err != nil {
		return nil, err
	}
	m.model.ReceivedShares[id] = candidate
	if err := m.save(); err != nil {
		m.model.ReceivedShares[id] = received
		return nil, err
	}
	return &share.ReceivedPermissionUpdate{Changed: true, Share: proto.CloneOf(candidate)}, nil
}

func (m *mgr) DeleteReceivedShareByRemote(ctx context.Context, ref share.RemoteShare) (*ocm.ReceivedShare, error) {
	unlock, err := m.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	id, received, err := m.lookupRemote(ref)
	if err != nil {
		return nil, err
	}
	delete(m.model.ReceivedShares, id)
	if err := m.save(); err != nil {
		return nil, err
	}
	return received, nil
}

func (m *mgr) lookupRemote(ref share.RemoteShare) (string, *ocm.ReceivedShare, error) {
	if err := m.load(); err != nil {
		return "", nil, err
	}
	if ref.ProviderID == "" || ref.ResourceType == provider.ResourceType_RESOURCE_TYPE_INVALID {
		return "", nil, share.ErrShareNotFound
	}
	var id string
	var match *ocm.ReceivedShare
	for key, received := range m.model.ReceivedShares {
		if received.GetRemoteShareId() != ref.ProviderID {
			continue
		}
		domain, err := providerdomain.CanonicalOCMHost(received.GetCreator().GetIdp())
		if err != nil {
			return "", nil, share.ErrShareNotFound
		}
		if domain != ref.SenderDomain {
			continue
		}
		if match != nil {
			return "", nil, share.ErrShareNotFound
		}
		id, match = key, received
	}
	// The deprecated CS3 fields still carry the resource and share types of received OCM shares.
	if match == nil || match.GetResourceType() != ref.ResourceType || //nolint:staticcheck // CS3 compatibility field
		(ref.ShareType != ocm.ShareType_SHARE_TYPE_INVALID && match.GetShareType() != ref.ShareType) { //nolint:staticcheck // CS3 compatibility field
		return "", nil, share.ErrShareNotFound
	}
	return id, match, nil
}
