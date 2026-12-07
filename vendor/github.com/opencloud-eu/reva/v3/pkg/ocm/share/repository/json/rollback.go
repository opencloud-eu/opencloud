// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package json

import (
	"context"
	"errors"
	"math"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	typespb "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/share"
	"github.com/opencloud-eu/reva/v3/pkg/utils"
	"google.golang.org/protobuf/proto"
)

var _ share.ValidatingVersionedRepository = (*mgr)(nil)

func (m *mgr) RestoreShareIfUnchanged(ctx context.Context, user *userpb.User, ref *ocm.ShareReference, written, previous *ocm.Share) (bool, error) {
	id := ref.GetId().GetOpaqueId()
	if id == "" || written.GetId().GetOpaqueId() != id || previous.GetId().GetOpaqueId() != id {
		return false, share.ErrShareNotFound
	}
	unlock, err := m.lock(ctx)
	if err != nil {
		return false, err
	}
	defer unlock()
	if err := m.load(); err != nil {
		return false, err
	}

	stored := m.model.Shares[id]
	if stored == nil || (!utils.UserEqual(user.GetId(), stored.GetOwner()) && !utils.UserEqual(user.GetId(), stored.GetCreator())) {
		return false, share.ErrShareNotFound
	}
	if !proto.Equal(stored, written) {
		return false, nil
	}

	mtime, err := nextShareMtime(stored.GetMtime())
	if err != nil {
		return false, err
	}
	snapshot := proto.Clone(previous).(*ocm.Share)
	stored.AccessMethods = snapshot.GetAccessMethods()
	stored.Expiration = snapshot.GetExpiration()
	stored.Mtime = mtime
	if err := m.save(); err != nil {
		return false, err
	}
	return true, nil
}

// nextShareMtime also serves as the persisted version. Advance it on every
// write, even if the clock stalls or moves backwards.
func nextShareMtime(previous *typespb.Timestamp) (*typespb.Timestamp, error) {
	now := utils.TSNow()
	seconds, nanos := previous.GetSeconds(), previous.GetNanos()
	if now.Seconds > seconds || (now.Seconds == seconds && now.Nanos > nanos) {
		return now, nil
	}
	if nanos < 999999999 {
		return &typespb.Timestamp{Seconds: seconds, Nanos: nanos + 1}, nil
	}
	if seconds == math.MaxUint64 {
		return nil, errors.New("OCM share modification time cannot advance")
	}
	return &typespb.Timestamp{Seconds: seconds + 1}, nil
}
