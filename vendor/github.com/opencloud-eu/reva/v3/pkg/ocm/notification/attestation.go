// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package notification

import (
	"crypto/hkdf"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/providerdomain"
)

const (
	AttestationKey   = "ocm-notification-attestation"
	PermissionChange = "SHARE_CHANGE_PERMISSION"
	Unshare          = "SHARE_UNSHARED"
	audience         = "ocmcore.notification"
	lifetime         = time.Minute
)

var errInvalidAttestation = errors.New("invalid OCM notification attestation")

// Claims are the verified fields passed from notification ingress to ocmcore.
type Claims struct {
	jwt.RegisteredClaims
	Type         string    `json:"typ"`
	SenderDomain string    `json:"sdom"`
	ProviderID   string    `json:"pid"`
	ResourceType string    `json:"rtype"`
	ShareType    string    `json:"stype,omitempty"`
	Permissions  *[]string `json:"perms,omitempty"`
	BodyDigest   string    `json:"bdig"`
}

// Attester signs and verifies short-lived internal notification claims.
type Attester struct {
	key []byte
}

func NewAttester(secret string) (*Attester, error) {
	if secret == "" || secret == "changemeplease" {
		return nil, errors.New("OCM notifications require a configured shared.jwt_secret")
	}
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, "ocm-notification-attestation/v1", sha256.Size)
	if err != nil {
		return nil, err
	}
	return &Attester{key: key}, nil
}

func (a *Attester) Sign(claims Claims) (string, error) {
	now := time.Now()
	claims.RegisteredClaims = jwt.RegisteredClaims{
		Audience:  jwt.ClaimStrings{audience},
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(lifetime)),
		ID:        uuid.NewString(),
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(a.key)
}

func (a *Attester) Verify(token, operation string) (*Claims, error) {
	if a == nil || token == "" {
		return nil, errInvalidAttestation
	}
	var claims Claims
	_, err := jwt.ParseWithClaims(token, &claims, func(*jwt.Token) (any, error) { return a.key, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithAudience(audience),
		jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithLeeway(30*time.Second))
	if err != nil || claims.IssuedAt == nil || claims.ID == "" ||
		!claims.ExpiresAt.After(claims.IssuedAt.Time) || claims.ExpiresAt.Sub(claims.IssuedAt.Time) > lifetime ||
		claims.Type != operation || claims.ProviderID == "" || claims.ResourceType == "" || claims.BodyDigest == "" {
		return nil, errInvalidAttestation
	}
	domain, err := providerdomain.CanonicalOCMHost(claims.SenderDomain)
	if err != nil || domain != claims.SenderDomain {
		return nil, errInvalidAttestation
	}
	return &claims, nil
}
