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

package json

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	invitepb "github.com/cs3org/go-cs3apis/cs3/ocm/invite/v1beta1"
	"github.com/gofrs/flock"
	"github.com/google/renameio/v2"
	"github.com/opencloud-eu/reva/v3/pkg/appctx"
	"github.com/opencloud-eu/reva/v3/pkg/errtypes"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/invite"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/invite/repository/registry"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/providerdomain"
	"github.com/opencloud-eu/reva/v3/pkg/utils"
	"github.com/opencloud-eu/reva/v3/pkg/utils/cfg"
	"github.com/opencloud-eu/reva/v3/pkg/utils/list"
	"github.com/pkg/errors"
	"google.golang.org/protobuf/proto"
)

type inviteModel struct {
	File          string
	Invites       map[string]*invitepb.InviteToken `json:"invites"`
	AcceptedUsers map[string][]*userpb.User        `json:"accepted_users"`
	ContactOwners invite.ContactOwners             `json:"contact_owners,omitempty"`
}

type manager struct {
	file string
}

var (
	_ invite.VerifiedContactRepository = (*manager)(nil)
	_ invite.ExactContactRepository    = (*manager)(nil)
	_ invite.ContactIdentityRepository = (*manager)(nil)
)

type config struct {
	File string `mapstructure:"file"`
}

func init() {
	registry.Register("json", New)
}

func (c *config) ApplyDefaults() {
	if c.File == "" {
		c.File = "/var/tmp/reva/ocm-invites.json"
	}
}

// New returns a new invite manager object.
func New(m map[string]interface{}) (invite.Repository, error) {
	var c config
	if err := cfg.Decode(m, &c); err != nil {
		return nil, err
	}

	if err := os.MkdirAll(filepath.Dir(c.File), 0700); err != nil {
		return nil, errors.Wrap(err, "error creating the invite storage directory")
	}
	file, err := resolveInviteFile(c.File)
	if err != nil {
		return nil, errors.Wrap(err, "error resolving the invite file")
	}
	mgr := &manager{file: file}
	unlock, err := mgr.lock(context.Background())
	if err != nil {
		return nil, err
	}
	defer unlock()
	if _, err := os.Stat(file); os.IsNotExist(err) {
		if err := os.WriteFile(file, []byte("{}"), 0700); err != nil {
			return nil, errors.Wrap(err, "error creating the invite file")
		}
	}
	if _, err := loadModel(file); err != nil {
		return nil, errors.Wrap(err, "error loading the invite file")
	}
	return mgr, nil
}

// Resolve the target before taking the sidecar lock or replacing the JSON file.
// The last component may be absent, including behind a configured symlink.
func resolveInviteFile(file string) (string, error) {
	file, err := filepath.Abs(file)
	if err != nil {
		return "", err
	}
	for range 40 {
		dir, err := filepath.EvalSymlinks(filepath.Dir(file))
		if err != nil {
			return "", err
		}
		file = filepath.Join(dir, filepath.Base(file))
		info, err := os.Lstat(file)
		if os.IsNotExist(err) {
			return file, nil
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return file, nil
		}
		target, err := os.Readlink(file)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(dir, target)
		}
		file = target
	}
	return "", errors.New("too many symlinks in invite file path")
}

// The sidecar stays in place while the data file is replaced, so every handle
// to this repository locks the same path for the entire transaction.
func (m *manager) lock(ctx context.Context) (func(), error) {
	sidecar := flock.New(m.file + ".lock")
	locked, err := sidecar.TryLockContext(ctx, 10*time.Millisecond)
	if err != nil || !locked {
		_ = sidecar.Close()
		if err == nil {
			err = ctx.Err()
		}
		return nil, err
	}
	return func() { _ = sidecar.Close() }, nil
}

func (m *manager) loadLocked(ctx context.Context) (*inviteModel, func(), error) {
	unlock, err := m.lock(ctx)
	if err != nil {
		return nil, nil, err
	}
	model, err := loadModel(m.file)
	if err != nil {
		unlock()
		return nil, nil, err
	}
	return model, unlock, nil
}

func loadModel(file string) (*inviteModel, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, errors.Wrap(err, "error reading the invite file")
	}

	model := &inviteModel{}
	if err := json.Unmarshal(data, model); err != nil {
		return nil, errors.Wrap(err, "error decoding invite data to json")
	}

	if model.Invites == nil {
		model.Invites = make(map[string]*invitepb.InviteToken)
	}
	if model.AcceptedUsers == nil {
		model.AcceptedUsers = make(map[string][]*userpb.User)
	}

	if model.ContactOwners == nil {
		model.ContactOwners = make(invite.ContactOwners)
	}

	model.File = file
	return model, nil
}

func (model *inviteModel) save() error {
	data, err := json.Marshal(model)
	if err != nil {
		return errors.Wrap(err, "error encoding invite data to json")
	}

	info, err := os.Stat(model.File)
	if err != nil {
		return errors.Wrap(err, "error stating invite data file")
	}
	if err := renameio.WriteFile(model.File, data, info.Mode().Perm(), renameio.WithTempDir(filepath.Dir(model.File))); err != nil {
		return errors.Wrap(err, "error writing invite data to file: "+model.File)
	}

	return nil
}

func (m *manager) AddToken(ctx context.Context, token *invitepb.InviteToken) error {
	model, unlock, err := m.loadLocked(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	model.Invites[token.GetToken()] = token
	return model.save()
}

func (m *manager) GetToken(ctx context.Context, token string) (*invitepb.InviteToken, error) {
	model, unlock, err := m.loadLocked(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if tkn, ok := model.Invites[token]; ok {
		return tkn, nil
	}
	return nil, invite.ErrTokenNotFound
}

func (m *manager) ListTokens(ctx context.Context, initiator *userpb.UserId) ([]*invitepb.InviteToken, error) {
	model, unlock, err := m.loadLocked(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	tokens := []*invitepb.InviteToken{}
	for _, token := range model.Invites {
		if utils.UserEqual(token.UserId, initiator) && !tokenIsExpired(token) {
			tokens = append(tokens, token)
		}
	}
	return tokens, nil
}

func tokenIsExpired(token *invitepb.InviteToken) bool {
	return token.Expiration != nil && token.Expiration.Seconds < uint64(time.Now().Unix())
}

func (m *manager) AddRemoteUser(ctx context.Context, initiator *userpb.UserId, remoteUser *userpb.User) error {
	remote := remoteUser.GetId()
	if err := invite.ValidateContact(initiator, remote); err != nil {
		return err
	}
	model, unlock, err := m.loadLocked(ctx)
	if err != nil {
		return err
	}
	defer unlock()

	key := initiator.GetOpaqueId()
	users := model.AcceptedUsers[key]
	if err := model.ContactOwners.CheckAdmission(initiator, remote, users); err != nil {
		return err
	}
	model.AcceptedUsers[key] = append(users, remoteUser)
	model.ContactOwners[invite.ContactOwnerKey(key, remote)] = initiator
	return model.save()
}

func idpsEqual(idp1, idp2 string) bool {
	normalizeIDP := func(s string) (string, error) {
		if host, err := providerdomain.CanonicalOCMHost(s); err == nil {
			return host, nil
		}
		u, err := url.Parse(s)
		if err != nil {
			return "", errors.New("could not parse url")
		}

		if u.Host != "" {
			return strings.ToLower(u.Host), nil
		}
		if u.Scheme == "" {
			return strings.ToLower(u.Path), nil
		}
		return "", errors.New("could not parse provider authority")
	}

	domain1, err := normalizeIDP(idp1)
	if err != nil {
		return false
	}
	domain2, err := normalizeIDP(idp2)
	if err != nil {
		return false
	}

	return domain1 == domain2
}

func (m *manager) GetRemoteUser(ctx context.Context, initiator *userpb.UserId, remoteUserID *userpb.UserId) (*userpb.User, error) {
	model, unlock, err := m.loadLocked(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	log := appctx.GetLogger(ctx)
	for _, acceptedUser := range model.AcceptedUsers[initiator.GetOpaqueId()] {
		if acceptedUser.GetId() == nil {
			continue
		}
		log.Info().Msgf("looking for '%s' at '%s' - considering '%s' at '%s'",
			remoteUserID.OpaqueId,
			remoteUserID.Idp,
			acceptedUser.Id.GetOpaqueId(),
			acceptedUser.Id.GetIdp(),
		)
		if (acceptedUser.Id.GetOpaqueId() == remoteUserID.OpaqueId) && (remoteUserID.Idp == "" || idpsEqual(acceptedUser.Id.GetIdp(), remoteUserID.Idp)) {
			return acceptedUser, nil
		}
	}
	return nil, errtypes.NotFound(remoteUserID.OpaqueId)
}

func (m *manager) FindRemoteUsers(ctx context.Context, initiator *userpb.UserId, query string) ([]*userpb.User, error) {
	model, unlock, err := m.loadLocked(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	users := []*userpb.User{}
	for _, acceptedUser := range model.AcceptedUsers[initiator.GetOpaqueId()] {
		if acceptedUser.GetId() != nil && (query == "" || userContains(acceptedUser, query)) {
			users = append(users, acceptedUser)
		}
	}
	return users, nil
}

func userContains(u *userpb.User, query string) bool {
	query = strings.ToLower(query)
	return strings.Contains(strings.ToLower(u.Username), query) || strings.Contains(strings.ToLower(u.DisplayName), query) ||
		strings.Contains(strings.ToLower(u.Mail), query) || strings.Contains(strings.ToLower(u.Id.OpaqueId), query)
}

func (m *manager) GetContactIdentity(ctx context.Context, local, remote *userpb.UserId) (*userpb.UserId, error) {
	model, unlock, err := m.loadLocked(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return model.ContactOwners.Resolve(local, remote, model.AcceptedUsers[local.GetOpaqueId()])
}

func (m *manager) DeleteRemoteUser(ctx context.Context, local, remote *userpb.UserId) error {
	_, err := m.DeleteRemoteUserWithReceipt(ctx, local, remote)
	return err
}

func (m *manager) DeleteRemoteUserWithReceipt(ctx context.Context, local, remote *userpb.UserId) (*invite.RemoteUserRemoval, error) {
	return m.DeleteVerifiedRemoteUser(ctx, local, remote, invite.ContactRemovalOptions{})
}

func (m *manager) DeleteVerifiedRemoteUser(ctx context.Context, local, remote *userpb.UserId, options invite.ContactRemovalOptions) (*invite.RemoteUserRemoval, error) {
	if err := invite.ValidateContact(local, remote); err != nil {
		return nil, err
	}
	model, unlock, err := m.loadLocked(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return model.deleteRemoteUser(local, remote, options)
}

// deleteRemoteUser operates on the model loaded under the sidecar lock.
// The caller discards the model when the operation returns.
func (model *inviteModel) deleteRemoteUser(local, remote *userpb.UserId, options invite.ContactRemovalOptions) (*invite.RemoteUserRemoval, error) {
	key := local.GetOpaqueId()
	users := model.AcceptedUsers[key]
	index, err := model.ContactOwners.SelectRemoval(local, remote, users, options)
	if err != nil {
		return nil, err
	}
	if index < 0 {
		return &invite.RemoteUserRemoval{}, nil
	}
	stored := users[index].GetId()
	ownerKey := invite.ContactOwnerKey(key, stored)
	model.AcceptedUsers[key] = list.Remove(users, index)
	delete(model.ContactOwners, ownerKey)
	if err := model.save(); err != nil {
		return nil, err
	}
	return &invite.RemoteUserRemoval{Changed: true, Initiator: proto.CloneOf(local), RemoteUser: stored}, nil
}
