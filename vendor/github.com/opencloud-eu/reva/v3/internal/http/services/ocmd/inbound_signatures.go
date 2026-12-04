// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/opencloud-eu/reva/v3/internal/http/services/reqres"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/httpsig"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/notification/peer"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/providerdomain"
)

const maxOCMRequestBytes = 1 << 20

var errSenderDiscovery = errors.New("could not discover the OCM sender")

func ingressRPCError(operation string, code fmt.Stringer) error {
	return fmt.Errorf("%s failed with code %s", operation, code)
}

type inboundSignatures struct {
	client   *peer.Client
	endpoint string
	strict   bool
}

func (s *inboundSignatures) diagnostic(disabled, enabled string) string {
	if s == nil {
		return disabled
	}
	return enabled
}

func newInboundSignatures(c *config) (*inboundSignatures, error) {
	switch c.HTTPSigMode {
	case "", "permissive":
	case "strict":
		if !c.HTTPSig {
			return nil, errors.New("strict http_sig_mode requires http_sig")
		}
	default:
		return nil, errors.New("http_sig_mode must be permissive or strict")
	}
	if !c.HTTPSig {
		return nil, nil
	}
	endpoint, err := peer.ParseURL(c.Endpoint)
	if err != nil {
		return nil, errors.New("http_sig requires an absolute HTTPS endpoint")
	}
	client, err := peer.New(c.Insecure, 5*time.Second, c.HTTPSigPrivatePeers)
	if err != nil {
		return nil, err
	}
	return &inboundSignatures{client: client, endpoint: endpoint.String(), strict: c.HTTPSigMode == "strict"}, nil
}

func (s *inboundSignatures) capture(w http.ResponseWriter, r *http.Request) (*http.Request, []byte, bool) {
	if s == nil {
		return r, nil, true
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxOCMRequestBytes))
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return nil, nil, false
	}
	if err != nil || (r.ContentLength >= 0 && int64(len(body)) != r.ContentLength) {
		reqres.WriteError(w, r, reqres.APIErrorInvalidParameter, "could not read OCM request body", nil)
		return nil, nil, false
	}
	target, err := url.ParseRequestURI(r.RequestURI)
	if err != nil {
		reqres.WriteError(w, r, reqres.APIErrorInvalidParameter, "invalid OCM request target", nil)
		return nil, nil, false
	}
	captured := r.Clone(r.Context())
	captured.Body = io.NopCloser(bytes.NewReader(body))
	// Preserve the original query for unsigned form requests, including when
	// a proxy rewrites the backend URL.
	captured.URL.RawQuery = target.RawQuery
	captured.Form, captured.PostForm, captured.MultipartForm = nil, nil, nil
	return captured, body, true
}

func decodeOCMJSON(body io.Reader, target any, complete bool) error {
	decoder := json.NewDecoder(body)
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if complete {
		var extra json.RawMessage
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
			return errors.New("expected a single JSON value")
		}
	}
	return nil
}

func senderAuthority(raw string) (string, error) {
	host, err := providerdomain.CanonicalOCMHost(raw)
	if err != nil {
		return "", err
	}
	if _, err := peer.ParseURL("https://" + host); err != nil {
		return "", err
	}
	return host, nil
}

func (s *inboundSignatures) inspect(r *http.Request) (*httpsig.RequestSignature, error) {
	if s == nil {
		return nil, nil
	}
	signature, err := httpsig.ParseRequestSignature(r)
	if errors.Is(err, httpsig.ErrUnsigned) && !s.strict {
		return nil, nil
	}
	return signature, err
}

// verify distinguishes an authenticated signature from an allowed unsigned
// request. The caller must authorize the sender before fetching its metadata.
func (s *inboundSignatures) verify(ctx context.Context, signature *httpsig.RequestSignature, body []byte, sender string, directory peer.Directory) (bool, error) {
	if s == nil {
		return false, nil
	}
	discovery, err := s.client.Discover(ctx, sender)
	if err != nil {
		return false, errSenderDiscovery
	}
	if signature == nil {
		if s.strict || slices.Contains(discovery.Capabilities, "http-sig") {
			return false, httpsig.ErrUnsigned
		}
		return false, nil
	}
	err = signature.Verify(body, s.endpoint, func() ([]byte, error) {
		return s.client.FetchJWKS(ctx, discovery, directory)
	})
	return err == nil, err
}
