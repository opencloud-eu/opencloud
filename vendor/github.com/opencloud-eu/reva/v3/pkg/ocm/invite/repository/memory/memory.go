// Copyright 2018-2023 CERN
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// In applying this license, CERN does not waive the privileges and immunities
// granted to it by virtue of its status as an Intergovernmental Organization
// or submit itself to any jurisdiction.

package memory

import (
	"context"
	"strings"
	"sync"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	invitepb "github.com/cs3org/go-cs3apis/cs3/ocm/invite/v1beta1"
	"github.com/opencloud-eu/reva/v3/pkg/errtypes"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/invite"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/invite/repository/registry"
	"github.com/opencloud-eu/reva/v3/pkg/utils"
	"github.com/opencloud-eu/reva/v3/pkg/utils/list"
	"google.golang.org/protobuf/proto"
)

func init() {
	registry.Register("memory", New)
}

// New returns a new invite manager.
func New(m map[string]interface{}) (invite.Repository, error) {
	return &manager{
		acceptedUsers: make(map[string][]*userpb.User),
		contactOwners: make(invite.ContactOwners),
	}, nil
}

type manager struct {
	Invites sync.Map

	mu            sync.RWMutex
	acceptedUsers map[string][]*userpb.User
	contactOwners invite.ContactOwners
}

var (
	_ invite.VerifiedContactRepository = (*manager)(nil)
	_ invite.ExactContactRepository    = (*manager)(nil)
	_ invite.ContactIdentityRepository = (*manager)(nil)
)

func (m *manager) AddToken(ctx context.Context, token *invitepb.InviteToken) error {
	m.Invites.Store(token.GetToken(), token)
	return nil
}

func (m *manager) GetToken(ctx context.Context, token string) (*invitepb.InviteToken, error) {
	if v, ok := m.Invites.Load(token); ok {
		return v.(*invitepb.InviteToken), nil
	}
	return nil, invite.ErrTokenNotFound
}

func (m *manager) ListTokens(ctx context.Context, initiator *userpb.UserId) ([]*invitepb.InviteToken, error) {
	tokens := []*invitepb.InviteToken{}
	m.Invites.Range(func(_, value any) bool {
		token := value.(*invitepb.InviteToken)
		if utils.UserEqual(token.UserId, initiator) {
			tokens = append(tokens, token)
		}
		return true
	})
	return tokens, nil
}

func (m *manager) AddRemoteUser(_ context.Context, local *userpb.UserId, remoteUser *userpb.User) error {
	remote := remoteUser.GetId()
	if err := invite.ValidateContact(local, remote); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	key := local.GetOpaqueId()
	users := m.acceptedUsers[key]
	if err := m.contactOwners.CheckAdmission(local, remote, users); err != nil {
		return err
	}
	m.acceptedUsers[key] = append(users, proto.CloneOf(remoteUser))
	m.contactOwners[invite.ContactOwnerKey(key, remote)] = proto.CloneOf(local)
	return nil
}

func (m *manager) GetRemoteUser(_ context.Context, local *userpb.UserId, remote *userpb.UserId) (*userpb.User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, user := range m.acceptedUsers[local.GetOpaqueId()] {
		id := user.GetId()
		if id.GetOpaqueId() == remote.GetOpaqueId() && (remote.GetIdp() == "" || id.GetIdp() == remote.GetIdp()) {
			return proto.CloneOf(user), nil
		}
	}
	return nil, errtypes.NotFound(remote.GetOpaqueId())
}

func (m *manager) FindRemoteUsers(_ context.Context, local *userpb.UserId, query string) ([]*userpb.User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	users := []*userpb.User{}
	for _, user := range m.acceptedUsers[local.GetOpaqueId()] {
		if query == "" || userContains(user, query) {
			users = append(users, proto.CloneOf(user))
		}
	}
	return users, nil
}

func userContains(u *userpb.User, query string) bool {
	query = strings.ToLower(query)
	return strings.Contains(strings.ToLower(u.Username), query) || strings.Contains(strings.ToLower(u.DisplayName), query) ||
		strings.Contains(strings.ToLower(u.Mail), query) || strings.Contains(strings.ToLower(u.Id.OpaqueId), query)
}

func (m *manager) GetContactIdentity(_ context.Context, local, remote *userpb.UserId) (*userpb.UserId, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.contactOwners.Resolve(local, remote, m.acceptedUsers[local.GetOpaqueId()])
}

func (m *manager) DeleteRemoteUser(ctx context.Context, local, remote *userpb.UserId) error {
	_, err := m.DeleteRemoteUserWithReceipt(ctx, local, remote)
	return err
}

func (m *manager) DeleteRemoteUserWithReceipt(ctx context.Context, local, remote *userpb.UserId) (*invite.RemoteUserRemoval, error) {
	return m.DeleteVerifiedRemoteUser(ctx, local, remote, invite.ContactRemovalOptions{})
}

func (m *manager) DeleteVerifiedRemoteUser(_ context.Context, local, remote *userpb.UserId, options invite.ContactRemovalOptions) (*invite.RemoteUserRemoval, error) {
	if err := invite.ValidateContact(local, remote); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	key := local.GetOpaqueId()
	users := m.acceptedUsers[key]
	index, err := m.contactOwners.SelectRemoval(local, remote, users, options)
	if err != nil {
		return nil, err
	}
	if index < 0 {
		return &invite.RemoteUserRemoval{}, nil
	}
	stored := users[index].GetId()
	ownerKey := invite.ContactOwnerKey(key, stored)
	m.acceptedUsers[key] = list.Remove(users, index)
	delete(m.contactOwners, ownerKey)
	return &invite.RemoteUserRemoval{Changed: true, Initiator: proto.CloneOf(local), RemoteUser: proto.CloneOf(stored)}, nil
}
