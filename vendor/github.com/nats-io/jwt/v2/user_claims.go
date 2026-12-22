/*
 * Copyright 2018-2024 The NATS Authors
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package jwt

import (
	"errors"
	"fmt"
	"reflect"

	"github.com/nats-io/nkeys"
)

const (
	ConnectionTypeStandard   = "STANDARD"
	ConnectionTypeWebsocket  = "WEBSOCKET"
	ConnectionTypeLeafnode   = "LEAFNODE"
	ConnectionTypeLeafnodeWS = "LEAFNODE_WS"
	ConnectionTypeMqtt       = "MQTT"
	ConnectionTypeMqttWS     = "MQTT_WS"
	ConnectionTypeInProcess  = "IN_PROCESS"
)

type UserPermissionLimits struct {
	Permissions
	Limits
	BearerToken            bool       `json:"bearer_token,omitempty"`
	ProxyRequired          bool       `json:"proxy_required,omitempty"`
	AllowedConnectionTypes StringList `json:"allowed_connection_types,omitempty"`
}

// Clone returns a deep copy of the permissions and limits.
func (u UserPermissionLimits) Clone() UserPermissionLimits {
	c := u
	c.Pub = u.Pub.clone()
	c.Sub = u.Sub.clone()
	if u.Resp != nil {
		r := *u.Resp
		c.Resp = &r
	}
	c.Src = cloneStrings(u.Src)
	if u.Times != nil {
		c.Times = append([]TimeRange(nil), u.Times...)
	}
	c.AllowedConnectionTypes = cloneStrings(u.AllowedConnectionTypes)
	return c
}

func (p Permission) clone() Permission {
	return Permission{Allow: cloneStrings(p.Allow), Deny: cloneStrings(p.Deny)}
}

// cloneStrings copies a string slice, keeping nil as nil.
func cloneStrings[T ~[]string](s T) T {
	if s == nil {
		return nil
	}
	return append(T(nil), s...)
}

// User defines the user specific data in a user JWT
type User struct {
	UserPermissionLimits
	// PublicKey holds the full encoded post-quantum public key for Subject.
	// Omitted for classical Ed25519 users where Subject is the public key.
	// Kept on User (outside UserPermissionLimits) so scoped PQ users preserve
	// HasEmptyPermissions().
	PublicKey string `json:"public_key,omitempty"`
	// IssuerAccount stores the canonical ID for the account the issuer represents.
	// When set, the claim was issued by a signing key.
	IssuerAccount string `json:"issuer_account,omitempty"`
	GenericFields
}

// Validate checks the permissions and limits in a User jwt
func (u *User) Validate(vr *ValidationResults) {
	u.Permissions.Validate(vr)
	u.Limits.Validate(vr)
	// When BearerToken is true server will ignore any nonce-signing verification
}

// UserClaims defines a user JWT
type UserClaims struct {
	ClaimsData
	User `json:"nats,omitempty"`
}

// ChangeIdentity returns a cloned UserClaims with its Subject and PublicKey
// updated to pub (normalized), preserving permissions, limits, IssuerAccount,
// Audience, and tags.
func (u *UserClaims) ChangeIdentity(pub string) (*UserClaims, error) {
	if u == nil {
		return nil, errors.New("user claims is nil")
	}
	if !nkeys.IsValidPublicUserKey(pub) {
		return nil, fmt.Errorf("%q is not a valid user public key", pub)
	}
	clone := *u
	setIdentity(&clone.Subject, &clone.PublicKey, pub)
	clone.ID = ""
	clone.IssuedAt = 0
	clone.Tags = cloneStrings(u.Tags)
	clone.UserPermissionLimits = u.UserPermissionLimits.Clone()
	return &clone, nil
}

// NewUserClaims creates a user JWT for subject. For post-quantum users, pass
// the full encoded public key (kp.PublicKey()): the subject becomes its ID and
// PublicKey holds the key. Encode does not fill in a missing PublicKey; use
// ChangeIdentity to set it.
func NewUserClaims(subject string) *UserClaims {
	if subject == "" {
		return nil
	}
	c := &UserClaims{}
	setIdentity(&c.Subject, &c.PublicKey, subject)
	c.Limits = Limits{
		UserLimits{CIDRList{}, nil, ""},
		NatsLimits{NoLimit, NoLimit, NoLimit},
	}
	return c
}

func (u *UserClaims) SetScoped(t bool) {
	if t {
		u.UserPermissionLimits = UserPermissionLimits{}
	} else {
		u.Limits = Limits{
			UserLimits{CIDRList{}, nil, ""},
			NatsLimits{NoLimit, NoLimit, NoLimit},
		}
	}
}

func (u *UserClaims) HasEmptyPermissions() bool {
	return reflect.DeepEqual(u.UserPermissionLimits, UserPermissionLimits{})
}

// Encode tries to turn the user claims into a JWT string
func (u *UserClaims) Encode(pair nkeys.KeyPair) (string, error) {
	return u.EncodeWithSigner(pair, nil)
}

func (u *UserClaims) EncodeWithSigner(pair nkeys.KeyPair, fn SignFn) (string, error) {
	u.Normalize()
	if !nkeys.IsValidUserID(u.Subject) {
		return "", fmt.Errorf("expected subject %q to be user ID", u.Subject)
	}
	if err := checkEncodeIdentity(u, pair, validateSubjectPublicKey(u.Subject, u.PublicKey, nkeys.PrefixByteUser),
		"create the claims from the full user public key, or call ChangeIdentity"); err != nil {
		return "", err
	}
	u.Type = UserClaim
	return u.ClaimsData.encode(pair, u, fn)
}

// DecodeUserClaims tries to parse a user claims from a JWT string
func DecodeUserClaims(token string) (*UserClaims, error) {
	claims, err := Decode(token)
	if err != nil {
		return nil, err
	}
	ac, ok := claims.(*UserClaims)
	if !ok {
		return nil, errors.New("not user claim")
	}
	return ac, nil
}

// SubjectPublicKey returns the full encoded NKey public key for the user's
// subject when available (PublicKey for PQ keys, or Subject for classical Ed25519).
func (u *UserClaims) SubjectPublicKey() string {
	if u.PublicKey != "" {
		return u.PublicKey
	}
	if nkeys.IsValidPublicKey(u.Subject) {
		return u.Subject
	}
	return ""
}

func (u *UserClaims) ClaimType() ClaimType {
	return u.Type
}

// Validate checks the generic and specific parts of the user jwt
func (u *UserClaims) Validate(vr *ValidationResults) {
	u.ClaimsData.Validate(vr)
	u.User.Validate(vr)
	if u.Subject != "" {
		addIdentityErrors(vr, u, validateSubjectPublicKey(u.Subject, u.PublicKey, nkeys.PrefixByteUser))
	}
	if u.IssuerAccount != "" && !nkeys.IsValidAccountID(u.IssuerAccount) {
		vr.AddError("account_id %q is not an account ID", u.IssuerAccount)
	}
}

// ExpectedPrefixes defines the types that can encode a user JWT, account
func (u *UserClaims) ExpectedPrefixes() []nkeys.PrefixByte {
	return []nkeys.PrefixByte{nkeys.PrefixByteAccount}
}

// Claims returns the generic data from a user jwt
func (u *UserClaims) Claims() *ClaimsData {
	return &u.ClaimsData
}

// Payload returns the user specific data from a user JWT
func (u *UserClaims) Payload() interface{} {
	return &u.User
}

func (u *UserClaims) String() string {
	return u.ClaimsData.String(u)
}

func (u *UserClaims) updateVersion() {
	u.GenericFields.Version = libVersion
}

// IsBearerToken returns true if nonce-signing requirements should be skipped
func (u *UserClaims) IsBearerToken() bool {
	return u.BearerToken
}

func (u *UserClaims) GetTags() TagList {
	return u.User.Tags
}
