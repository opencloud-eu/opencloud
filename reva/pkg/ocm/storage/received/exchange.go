// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	ocmpb "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	"github.com/jellydator/ttlcache/v3"
	"github.com/studio-b12/gowebdav"

	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/httpsig"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/peer"
)

// exchanger gets the access tokens for received shares.
type exchanger struct {
	peers    *peer.Client
	key      *httpsig.Key // nil turns the token exchange off
	clientID string
	// asked is a directory with a file for every share secret that was sent in a token request,
	// which must not be used for WebDAV any more. The storage and the data provider share it.
	asked  string
	tokens *ttlcache.Cache[string, string] // by share secret
}

func newExchanger(c *config) (*exchanger, error) {
	asked := filepath.Join(c.StorageRoot, "exchanged")
	if c.SigningKey == "" {
		return &exchanger{asked: asked}, nil
	}
	key, err := httpsig.LoadKey(c.SigningKey)
	if err != nil {
		return nil, fmt.Errorf("ocmreceived: signing_key: %w", err)
	}
	if _, err := peer.Host(c.ProviderDomain); err != nil {
		return nil, fmt.Errorf("ocmreceived: provider_domain: %w", err)
	}
	peers, err := peer.New(5*time.Second, c.Insecure, c.HTTPSigPrivatePeers)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(asked, 0o700); err != nil {
		return nil, err
	}
	tokens := ttlcache.New(ttlcache.WithDisableTouchOnHit[string, string]())
	return &exchanger{peers: peers, key: key, clientID: c.ProviderDomain, asked: asked, tokens: tokens}, nil
}

// authenticator returns the credential for the WebDAV requests of a share from idp: an access
// token if that server hands them out, else secretLogin.
func (x *exchanger) authenticator(ctx context.Context, idp string, dav *ocmpb.WebDAVProtocol, secretLogin *secretAuthenticator) (gowebdav.Authenticator, error) {
	secret := dav.GetSharedSecret()
	sum := sha256.Sum256([]byte(secret))
	mark := filepath.Join(x.asked, hex.EncodeToString(sum[:]))
	_, notAsked := os.Stat(mark)
	required := slices.Contains(dav.GetRequirements(), peer.MustExchangeToken) || !os.IsNotExist(notAsked)
	host, err := peer.Host(idp)
	if x.key == nil || err != nil {
		if required {
			return nil, errtypes.NotSupported("ocm: the share requires a token exchange")
		}
		return secretLogin, nil
	}

	refused := func() { x.tokens.Delete(secret) }
	if token := x.tokens.Get(secret); token != nil {
		return BearerAuthenticator{Token: token.Value(), refused: refused}, nil
	}
	d, err := x.peers.Discover(ctx, host)
	if (err != nil || !d.ExchangesTokens()) && !required {
		appctx.GetLogger(ctx).Debug().Err(err).Str("server", host).Msg("no token exchange, using the secret of the share")
		return secretLogin, nil
	}
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		return nil, err
	}
	token, lifetime, err := x.peers.Token(ctx, d, x.clientID, secret, x.key)
	if err != nil {
		return nil, err
	}
	// leave time for the requests that start with this token
	if ttl := lifetime - min(lifetime/2, time.Minute); ttl > 0 {
		x.tokens.Set(secret, token, ttl)
	}
	return BearerAuthenticator{Token: token, refused: refused}, nil
}
