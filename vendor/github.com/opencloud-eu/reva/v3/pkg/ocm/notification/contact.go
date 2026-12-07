// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package notification

import (
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
	"unicode/utf8"

	authpb "github.com/cs3org/go-cs3apis/cs3/auth/provider/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	invitepb "github.com/cs3org/go-cs3apis/cs3/ocm/invite/v1beta1"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	ctxpkg "github.com/opencloud-eu/reva/v3/pkg/ctx"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/providerdomain"
	"github.com/opencloud-eu/reva/v3/pkg/sharedconf"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
)

const (
	ContactRemoved        = "CONTACT_REMOVED"
	ContactAttestationKey = "ocm-contact-removal-attestation"
	contactAudience       = "ocminvitemanager.contact-removal"
)

// ContactClaims binds the verified peer and notification body to one actor and
// one local target. It is separate from the grant notification credential.
type ContactClaims struct {
	jwt.RegisteredClaims
	Type         string `json:"typ"`
	SenderDomain string `json:"sender"`
	ActorID      string `json:"actor"`
	TargetDomain string `json:"domain"`
	TargetID     string `json:"target"`
	BodyDigest   string `json:"digest"`
}

func (c ContactClaims) Actor() *userpb.UserId {
	return &userpb.UserId{OpaqueId: c.ActorID, Idp: c.SenderDomain, Type: userpb.UserType_USER_TYPE_FEDERATED}
}

func (c ContactClaims) valid() bool {
	for _, domain := range []string{c.SenderDomain, c.TargetDomain} {
		canonical, err := providerdomain.CanonicalOCMHost(domain)
		if err != nil || canonical != domain {
			return false
		}
	}
	for _, id := range []string{c.ActorID, c.TargetID} {
		if strings.TrimSpace(id) == "" || !utf8.ValidString(id) {
			return false
		}
	}
	digest, err := hex.DecodeString(c.BodyDigest)
	return err == nil && len(digest) == sha256.Size && c.SenderDomain != c.TargetDomain
}

// ContactAttester is the internal credential for a verified contact notice.
type ContactAttester struct {
	key []byte
}

func NewContactAttester(secret string) (*ContactAttester, error) {
	if secret == "" || secret == "changemeplease" {
		return nil, errInvalidAttestation
	}
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, "ocm-contact-removal-attestation/v1", sha256.Size)
	if err != nil {
		return nil, err
	}
	return &ContactAttester{key: key}, nil
}

func (a *ContactAttester) Sign(claims ContactClaims) (string, error) {
	if a == nil || !claims.valid() {
		return "", errInvalidAttestation
	}
	now := time.Now()
	claims.Type = ContactRemoved
	claims.RegisteredClaims = jwt.RegisteredClaims{
		Audience:  jwt.ClaimStrings{contactAudience},
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(lifetime)),
		ID:        uuid.NewString(),
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(a.key)
}

func (a *ContactAttester) verify(token string) (*ContactClaims, error) {
	if a == nil || token == "" {
		return nil, errInvalidAttestation
	}
	var claims ContactClaims
	_, err := jwt.ParseWithClaims(token, &claims, func(*jwt.Token) (any, error) { return a.key, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithAudience(contactAudience),
		jwt.WithExpirationRequired(), jwt.WithIssuedAt())
	if err != nil || claims.IssuedAt == nil || claims.ExpiresAt == nil || claims.ID == "" ||
		!claims.ExpiresAt.After(claims.IssuedAt.Time) || claims.ExpiresAt.Sub(claims.IssuedAt.Time) > lifetime ||
		len(claims.Audience) != 1 || claims.Type != ContactRemoved || !claims.valid() {
		return nil, errInvalidAttestation
	}
	return &claims, nil
}

// AuthorizeDelete checks the mutually exclusive local-user and signed-notice
// paths. A nil claim and nil error denotes an authenticated ordinary user.
func (a *ContactAttester) AuthorizeDelete(ctx context.Context, req *invitepb.DeleteAcceptedUserRequest) (*ContactClaims, error) {
	if req == nil {
		return nil, errInvalidAttestation
	}
	fields := req.GetOpaque().GetMap()
	entry, contact := fields[ContactAttestationKey]
	user, hasUser := ctxpkg.ContextGetUser(ctx)
	scopes, hasScopes := ctxpkg.ContextGetScopes(ctx)
	token, hasToken := ctxpkg.ContextGetToken(ctx)
	incoming, _ := metadata.FromIncomingContext(ctx)
	outgoing, _ := metadata.FromOutgoingContext(ctx)
	if contact {
		if len(fields) != 1 || entry.GetDecoder() != "plain" || hasUser || hasScopes || hasToken ||
			len(incoming.Get(ctxpkg.TokenHeader)) != 0 || len(outgoing.Get(ctxpkg.TokenHeader)) != 0 {
			return nil, errInvalidAttestation
		}
		claims, err := a.verify(string(entry.GetValue()))
		if err != nil || !proto.Equal(req.GetRemoteUserId(), claims.Actor()) {
			return nil, errInvalidAttestation
		}
		return claims, nil
	}

	_, grant := fields[AttestationKey]
	id := user.GetId()
	if grant || !hasUser || token == "" || strings.TrimSpace(id.GetOpaqueId()) == "" ||
		scopes["user"].GetRole() != authpb.Role_ROLE_OWNER ||
		(sharedconf.MultiTenantEnabled() && id.GetType() != userpb.UserType_USER_TYPE_SERVICE && id.GetTenantId() == "") {
		return nil, errInvalidAttestation
	}
	return nil, nil
}
