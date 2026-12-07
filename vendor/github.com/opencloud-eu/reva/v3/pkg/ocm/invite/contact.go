// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// Portions copyright 2018-2026 CERN
// SPDX-License-Identifier: Apache-2.0

package invite

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	"github.com/opencloud-eu/reva/v3/pkg/errtypes"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/providerdomain"
	"google.golang.org/protobuf/proto"
)

// ExactContactRepository reports a change only after one authorized pair is removed.
type ExactContactRepository interface {
	DeleteRemoteUserWithReceipt(context.Context, *userpb.UserId, *userpb.UserId) (*RemoteUserRemoval, error)
}

// VerifiedContactRepository checks a historical owner while the selected pair is locked.
type VerifiedContactRepository interface {
	DeleteVerifiedRemoteUser(context.Context, *userpb.UserId, *userpb.UserId, ContactRemovalOptions) (*RemoteUserRemoval, error)
}

// ContactRemovalOptions selects the additional checks for authenticated removal.
type ContactRemovalOptions struct {
	// CheckUnboundOwner runs before removing a selected row without an owner binding.
	// The check must not call the repository while its lock is held.
	CheckUnboundOwner func() error
	// MatchActorAlias allows a historical redundant provider suffix for a verified actor.
	MatchActorAlias bool
}

// ContactIdentityRepository resolves a public contact pair to its stored local owner.
// A nil result and nil error means the pair is absent.
type ContactIdentityRepository interface {
	GetContactIdentity(context.Context, *userpb.UserId, *userpb.UserId) (*userpb.UserId, error)
}

// RemoteUserRemoval identifies the pair that was removed.
type RemoteUserRemoval struct {
	Changed    bool
	Initiator  *userpb.UserId
	RemoteUser *userpb.UserId
}

var (
	ErrIncompletePair          = errtypes.BadRequest("contact pair is not fully identified")
	ErrContactIdentityConflict = errtypes.PermissionDenied("ambiguous or mismatched contact identity")
	ErrContactOwnerUnbound     = errors.New("historical contact has no owner binding")
)

// ValidateContact checks that a stored contact key can be compared byte for byte.
func ValidateContact(local, remote *userpb.UserId) error {
	for _, id := range []string{local.GetOpaqueId(), remote.GetOpaqueId()} {
		if strings.TrimSpace(id) == "" || !utf8.ValidString(id) {
			return ErrIncompletePair
		}
	}
	if !utf8.ValidString(remote.GetIdp()) {
		return ErrIncompletePair
	}
	return nil
}

// ContactProvider preserves the authority (including its port) of a contact.
// Older OpenCloud records also store HTTP(S) endpoint URLs instead of authorities.
func ContactProvider(raw string) (string, error) {
	if host, err := providerdomain.CanonicalOCMHost(raw); err == nil {
		return host, nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil ||
		strings.ContainsAny(raw, "?#") {
		return "", ErrIncompletePair
	}
	return providerdomain.CanonicalOCMHost(u.Host)
}

// ContactAlias matches an opaque ID plus one redundant qualifier for the
// same authority. Only the qualifier is interpreted as a host.
func ContactAlias(qualified, opaque, authority string) bool {
	suffix, ok := strings.CutPrefix(qualified, opaque+"@")
	if !ok || authority == "" {
		return false
	}
	if host, ok := strings.CutPrefix(suffix, "https://"); ok {
		suffix = host
	} else {
		suffix = strings.TrimPrefix(suffix, "http://")
	}
	host, err := providerdomain.CanonicalOCMHost(suffix)
	return err == nil && host == authority
}

// ContactIndex selects a single public actor by its exact stored opaque ID.
func ContactIndex(users []*userpb.User, remote *userpb.UserId, allowMissingProvider bool) (int, error) {
	return contactIndex(users, remote, allowMissingProvider, false)
}

func contactIndex(users []*userpb.User, remote *userpb.UserId, allowMissingProvider, matchActorAlias bool) (int, error) {
	want, providerErr := ContactProvider(remote.GetIdp())
	index := -1
	for i, user := range users {
		id := user.GetId()
		if id.GetOpaqueId() != remote.GetOpaqueId() &&
			!(matchActorAlias && providerErr == nil && ContactAlias(id.GetOpaqueId(), remote.GetOpaqueId(), want)) {
			continue
		}
		if remote.GetIdp() == "" {
			if !allowMissingProvider && id.GetIdp() != "" {
				continue
			}
		} else if id.GetIdp() != remote.GetIdp() {
			host, err := ContactProvider(id.GetIdp())
			if providerErr != nil || err != nil || host != want {
				continue
			}
		}
		if index >= 0 {
			return -1, ErrContactIdentityConflict
		}
		index = i
	}
	if index >= 0 {
		stored := users[index].GetId()
		if (remote.GetTenantId() != "" && remote.GetTenantId() != stored.GetTenantId()) ||
			(remote.GetType() != 0 && stored.GetType() != 0 && remote.GetType() != stored.GetType()) {
			return -1, ErrContactIdentityConflict
		}
	}
	return index, nil
}

// ContactOwners binds new contacts without reinterpreting historical owner buckets.
type ContactOwners map[string]*userpb.UserId

func ContactOwnerKey(local string, remote *userpb.UserId) string {
	return strconv.Quote(local) + strconv.Quote(remote.GetOpaqueId()) + strconv.Quote(remote.GetIdp())
}

func sameContactOwner(a, b *userpb.UserId) bool {
	return a.GetOpaqueId() == b.GetOpaqueId() && a.GetIdp() == b.GetIdp() &&
		a.GetTenantId() == b.GetTenantId() && a.GetType() == b.GetType()
}

func (owners ContactOwners) bucketOwner(local string, users []*userpb.User) (*userpb.UserId, error) {
	var owner *userpb.UserId
	for _, user := range users {
		bound := owners[ContactOwnerKey(local, user.GetId())]
		if bound == nil {
			continue
		}
		if bound.GetOpaqueId() != local || (owner != nil && !sameContactOwner(bound, owner)) {
			return nil, ErrContactIdentityConflict
		}
		owner = bound
	}
	return owner, nil
}

// Authorize requires the authenticated or directory-resolved owner of the bucket.
func (owners ContactOwners) Authorize(local *userpb.UserId, users []*userpb.User) error {
	owner, err := owners.bucketOwner(local.GetOpaqueId(), users)
	if err != nil {
		return err
	}
	if owner != nil && !sameContactOwner(owner, local) {
		return ErrContactIdentityConflict
	}
	return nil
}

// CheckAdmission prevents different principals from sharing one opaque-ID bucket.
func (owners ContactOwners) CheckAdmission(local, remote *userpb.UserId, users []*userpb.User) error {
	if err := owners.Authorize(local, users); err != nil {
		return err
	}
	index, err := ContactIndex(users, remote, false)
	if err != nil || index < 0 {
		return err
	}
	stored := users[index].GetId()
	if stored.GetTenantId() != remote.GetTenantId() ||
		(stored.GetType() != 0 && stored.GetType() != remote.GetType()) {
		return ErrContactIdentityConflict
	}
	return ErrUserAlreadyAccepted
}

// SelectRemoval authorizes one pair while the driver holds its write lock.
func (owners ContactOwners) SelectRemoval(local, remote *userpb.UserId, users []*userpb.User, options ContactRemovalOptions) (int, error) {
	if err := owners.Authorize(local, users); err != nil {
		return -1, err
	}
	index, err := contactIndex(users, remote, !options.MatchActorAlias, options.MatchActorAlias)
	if err != nil || index < 0 {
		return index, err
	}
	if options.CheckUnboundOwner != nil && owners[ContactOwnerKey(local.GetOpaqueId(), users[index].GetId())] == nil {
		if err := options.CheckUnboundOwner(); err != nil {
			return -1, err
		}
	}
	return index, nil
}

// Resolve looks up a provider-qualified pair and returns only its own binding.
// A legacy row requires the caller to resolve the local owner independently.
func (owners ContactOwners) Resolve(local, remote *userpb.UserId, users []*userpb.User) (*userpb.UserId, error) {
	if err := ValidateContact(local, remote); err != nil {
		return nil, err
	}
	if _, err := providerdomain.CanonicalOCMHost(remote.GetIdp()); err != nil {
		return nil, ErrIncompletePair
	}
	index, err := contactIndex(users, remote, false, true)
	if err != nil || index < 0 {
		return nil, err
	}
	if _, err := owners.bucketOwner(local.GetOpaqueId(), users); err != nil {
		return nil, err
	}
	owner := owners[ContactOwnerKey(local.GetOpaqueId(), users[index].GetId())]
	if owner == nil {
		return nil, ErrContactOwnerUnbound
	}
	return proto.CloneOf(owner), nil
}
