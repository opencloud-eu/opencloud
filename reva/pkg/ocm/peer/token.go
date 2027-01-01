// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package peer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/httpsig"
)

// MustExchangeToken is the requirement of a share whose secret is only good to get an access token.
const MustExchangeToken = "must-exchange-token"

// ExchangesTokens tells whether the peer hands out access tokens for the secrets of its shares.
func (d *Discovery) ExchangesTokens() bool {
	return slices.Contains(d.Capabilities, "exchange-token") && strings.HasPrefix(d.TokenEndPoint, "https://")
}

// Token gets an access token for a share secret and how long it lasts. clientID is the address of this server.
func (c *Client) Token(ctx context.Context, d *Discovery, clientID, secret string, key *httpsig.Key) (string, time.Duration, error) {
	if !strings.HasPrefix(d.TokenEndPoint, "https://") {
		return "", 0, fmt.Errorf("%s publishes no https tokenEndPoint", d.host)
	}
	// The spec names the grant refresh_token, but Nextcloud and CERNBox only take this one so far.
	form := url.Values{"grant_type": {"authorization_code"}, "client_id": {clientID}, "code": {secret}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.TokenEndPoint, strings.NewReader(form))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := key.Sign(req, []byte(form)); err != nil {
		return "", 0, err
	}
	data, err := c.do(req, d.host)
	if err != nil {
		return "", 0, err
	}
	var res struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(data, &res); err != nil || res.AccessToken == "" || !strings.EqualFold(res.TokenType, "bearer") {
		return "", 0, errors.New(d.host + " answered without a bearer token")
	}
	return res.AccessToken, time.Duration(res.ExpiresIn) * time.Second, nil
}
