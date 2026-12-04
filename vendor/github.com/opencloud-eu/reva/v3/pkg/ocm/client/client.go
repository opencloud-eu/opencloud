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

package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/opencloud-eu/reva/v3/pkg/errtypes"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/httpsig"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/notification/peer"
	"github.com/opencloud-eu/reva/v3/pkg/rhttp"
	"github.com/pkg/errors"
)

// ErrTokenInvalid is the error returned by the invite-accepted
// endpoint when the token is not valid.
var ErrTokenInvalid = errors.New("the invitation token is invalid")

// ErrServiceNotTrusted is the error returned by the invite-accepted
// endpoint when the service is not trusted to accept invitations.
var ErrServiceNotTrusted = errors.New("service is not trusted to accept invitations")

// ErrUserAlreadyAccepted is the error returned by the invite-accepted
// endpoint when a user is already know by the remote cloud.
var ErrUserAlreadyAccepted = errors.New("user already accepted an invitation token")

// ErrTokenNotFound is the error returned by the invite-accepted
// endpoint when the request is done using a not existing token.
var ErrTokenNotFound = errors.New("token not found")

// ErrInvalidParameters is the error returned by the shares endpoint
// when the request does not contain required properties.
var ErrInvalidParameters = errors.New("invalid parameters")

var errSignPost = errors.New("could not sign OCM request")

// OCMClient is the client for an OCM provider.
type OCMClient struct {
	client     *http.Client
	signingKey *httpsig.Key
}

// Config is the configuration to be used for the OCMClient.
type Config struct {
	Timeout  time.Duration
	Insecure bool
}

// New returns a new OCMClient.
func New(c *Config) *OCMClient {
	return NewWithSigningKey(c, nil)
}

// NewWithSigningKey returns a client that signs OCM POSTs when key is set.
func NewWithSigningKey(c *Config, key *httpsig.Key) *OCMClient {
	return &OCMClient{
		client: rhttp.GetHTTPClient(
			rhttp.Timeout(c.Timeout),
			rhttp.Insecure(c.Insecure),
		),
		signingKey: key,
	}
}

// InviteAccepted informs the sender that the invitation was accepted to start sharing
// https://cs3org.github.io/OCM-API/docs.html?branch=develop&repo=OCM-API&user=cs3org#/paths/~1invite-accepted/post
func (c *OCMClient) InviteAccepted(ctx context.Context, endpoint string, r *InviteAcceptedRequest) (*User, error) {
	body, err := encodePayload(r)
	if err != nil {
		return nil, err
	}

	resp, err := c.post(ctx, endpoint, "invite-accepted", body.Bytes())
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	return c.parseInviteAcceptedResponse(resp)
}

func (c *OCMClient) parseInviteAcceptedResponse(r *http.Response) (*User, error) {
	switch r.StatusCode {
	case http.StatusOK:
		var u User
		if err := json.NewDecoder(r.Body).Decode(&u); err != nil {
			return nil, errors.New("could not decode OCM invite response")
		}
		return &u, nil
	case http.StatusBadRequest:
		return nil, ErrTokenInvalid
	case http.StatusNotFound:
		return nil, ErrTokenNotFound
	case http.StatusConflict:
		return nil, ErrUserAlreadyAccepted
	case http.StatusForbidden:
		return nil, ErrServiceNotTrusted
	}

	return nil, errtypes.InternalError(fmt.Sprintf("OCM invite returned HTTP %d", r.StatusCode))
}

// NewShare creates a new share.
// https://github.com/cs3org/OCM-API/blob/develop/spec.yaml
func (c *OCMClient) NewShare(ctx context.Context, endpoint string, r *NewShareRequest) (*NewShareResponse, error) {
	body, err := encodePayload(r)
	if err != nil {
		return nil, errors.New("could not encode OCM share")
	}

	resp, err := c.post(ctx, endpoint, "shares", body.Bytes())
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	return c.parseNewShareResponse(resp)
}

func (c *OCMClient) parseNewShareResponse(r *http.Response) (*NewShareResponse, error) {
	switch r.StatusCode {
	case http.StatusOK, http.StatusCreated:
		var res NewShareResponse
		if err := json.NewDecoder(r.Body).Decode(&res); err != nil {
			return &res, errors.New("could not decode OCM share response")
		}
		return &res, nil
	case http.StatusBadRequest:
		return nil, ErrInvalidParameters
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, ErrServiceNotTrusted
	}

	return nil, errtypes.InternalError(fmt.Sprintf("OCM share returned HTTP %d", r.StatusCode))
}

func (c *OCMClient) post(ctx context.Context, endpoint, route string, body []byte) (*http.Response, error) {
	signed := c.signingKey != nil
	if signed {
		if _, err := peer.ParseURL(endpoint); err != nil {
			return nil, errors.New("signed OCM request requires a valid HTTPS endpoint")
		}
	}
	target, err := url.JoinPath(endpoint, route)
	if err != nil {
		return nil, errors.New("invalid OCM endpoint")
	}
	req, err := newJSONPostRequest(ctx, target, body, c.signingKey)
	if err != nil {
		return nil, err
	}
	resp, err := dispatchPost(c.client, req, signed)
	switch {
	case err == nil:
		return resp, nil
	case errors.Is(err, context.Canceled):
		return nil, context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return nil, context.DeadlineExceeded
	default:
		return nil, errors.New("OCM request failed")
	}
}

func newJSONPostRequest(ctx context.Context, target string, body []byte, key *httpsig.Key) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("could not prepare OCM request")
	}
	req.Header.Set("Content-Type", "application/json")
	if key != nil {
		req.GetBody = nil
		if err := key.Sign(req, body); err != nil {
			return nil, errSignPost
		}
	}
	return req, nil
}

func dispatchPost(hc *http.Client, req *http.Request, signed bool) (*http.Response, error) {
	if !signed {
		return hc.Do(req)
	}
	direct := *hc
	direct.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return direct.Do(req)
}

// Discovery returns a number of properties used to discover the capabilities offered by a remote cloud storage.
// https://cs3org.github.io/OCM-API/docs.html?branch=develop&repo=OCM-API&user=cs3org#/paths/~1ocm-provider/get
func (c *OCMClient) Discovery(ctx context.Context, endpoint string) (*Capabilities, error) {
	url, err := url.JoinPath(endpoint, "shares")
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, errors.Wrap(err, "error creating request")
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, errors.Wrap(err, "error doing request")
	}
	defer resp.Body.Close()

	var cap Capabilities
	if err := json.NewDecoder(resp.Body).Decode(&c); err != nil {
		return nil, err
	}

	return &cap, nil
}

// NotifyRemote sends a legacy notification. Call NotifyRemoteWithOutcome
// when the caller needs to distinguish confirmed non-delivery.
func (c *OCMClient) NotifyRemote(ctx context.Context, endpoint string, r *NotificationRequest) error {
	_, err := c.NotifyRemoteWithOutcome(ctx, endpoint, r)
	return err
}
