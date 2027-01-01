// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

// Package accesstoken makes the access tokens of the OCM token exchange. They
// are only good for the WebDAV access to one share, nothing else accepts them.
package accesstoken

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/opencloud-eu/opencloud/reva/pkg/sharedconf"
)

// Lifetime is how long a token lasts.
const Lifetime = time.Hour

const prefix = "ocm-at."

// Share is what a token stands for.
type Share struct {
	ID      string
	Secret  string
	Expires time.Time
}

func aead() (cipher.AEAD, error) {
	secret := sharedconf.GetJWTSecret("")
	if secret == "" {
		return nil, errors.New("ocm access token: no jwt_secret")
	}
	// an own key, so that no token of another kind is taken for one of these
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, "ocm access token", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// New returns a token for the share. The secret in it is encrypted.
func New(id, secret string) (string, error) {
	c, err := aead()
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(Share{ID: id, Secret: secret, Expires: time.Now().Add(Lifetime)})
	if err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(c.Seal(nil, nil, data, nil)), nil
}

// Is tells whether a bearer is an access token, and not the secret of a share.
func Is(bearer string) bool {
	return strings.HasPrefix(bearer, prefix)
}

// Open returns the share of a token that is valid.
func Open(token string) (*Share, error) {
	c, err := aead()
	if err != nil {
		return nil, err
	}
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(token, prefix))
	if err != nil {
		return nil, err
	}
	if data, err = c.Open(nil, nil, data, nil); err != nil {
		return nil, err
	}
	s := &Share{}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, err
	}
	if !time.Now().Before(s.Expires) {
		return nil, errors.New("ocm access token: expired")
	}
	return s, nil
}
