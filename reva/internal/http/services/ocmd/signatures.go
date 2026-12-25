// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/opencloud-eu/opencloud/reva/internal/http/services/reqres"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/peer"
)

const maxRequestBytes = 1 << 20

// signatures checks the signatures of incoming requests. It is nil when signing is off.
type signatures struct {
	peers    *peer.Client
	endpoint string
	strict   bool
}

func newSignatures(c *config) (*signatures, error) {
	if !c.HTTPSig {
		return nil, nil
	}
	if c.Endpoint == "" {
		return nil, errors.New("ocmd: http_sig needs the endpoint")
	}
	peers, err := peer.New(5*time.Second, c.Insecure, c.HTTPSigPrivatePeers)
	if err != nil {
		return nil, err
	}
	return &signatures{peers: peers, endpoint: c.Endpoint, strict: c.HTTPSigMode == "strict"}, nil
}

// readBody returns the exact bytes of the body, which the signature covers, and leaves r readable.
// It answers the request itself when that fails.
func (s *signatures) readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if s == nil {
		return nil, true
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	if err != nil {
		reqres.WriteError(w, r, reqres.APIErrorInvalidParameter, "error reading the request body", err)
		return nil, false
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body, true
}

// verify checks that the server at host signed r. Call it only for a host that is
// an allowed provider, since it sends requests there.
func (s *signatures) verify(ctx context.Context, r *http.Request, body []byte, host string) error {
	if s == nil {
		return nil
	}
	if err := s.peers.Verify(ctx, r, body, s.endpoint, host, s.strict); err != nil {
		return fmt.Errorf("%s: %w", host, err)
	}
	return nil
}
