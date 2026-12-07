// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sync/atomic"

	"github.com/opencloud-eu/reva/v3/pkg/ocm/httpsig"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/notification/peer"
	"go.opencensus.io/plugin/ochttp"
)

// DeliveryOutcome reports what is known about the remote effect of a notification.
type DeliveryOutcome string

const (
	DeliveryDelivered DeliveryOutcome = "delivered"
	DeliveryNotSent   DeliveryOutcome = "not-sent"
	DeliveryRejected  DeliveryOutcome = "rejected"
	DeliveryUnknown   DeliveryOutcome = "unknown"
)

// NotificationWarningKey marks a successful local update whose remote delivery is unconfirmed.
const NotificationWarningKey = "ocm-notification-warning"

const maxNotificationAcknowledgment = 64 << 10

// NotifyRemoteWithOutcome sends a legacy notification. Response bodies and
// transport errors can contain credentials, so return only fixed diagnostics.
func (c *OCMClient) NotifyRemoteWithOutcome(ctx context.Context, endpoint string, r *NotificationRequest) (DeliveryOutcome, error) {
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return DeliveryNotSent, errors.New("invalid OCM notification endpoint")
	}
	if c.signingKey != nil {
		if _, err := peer.ParseURL(endpoint); err != nil {
			return DeliveryNotSent, errors.New("signed OCM notification requires a valid HTTPS endpoint")
		}
	}
	if ctx.Err() != nil {
		return DeliveryNotSent, errors.New("OCM notification canceled before dispatch")
	}
	return notifyLegacyPeer(ctx, c.client, u, c.signingKey, r)
}

// NotifyLegacyPeer sends the legacy envelope over the authorized peer transport.
func NotifyLegacyPeer(ctx context.Context, hc *http.Client, endpoint *url.URL, r *NotificationRequest) (DeliveryOutcome, error) {
	return notifyLegacyPeer(ctx, hc, endpoint, nil, r)
}

// NotifySignedLegacyPeer signs a legacy envelope for an authorized HTTPS peer.
func NotifySignedLegacyPeer(ctx context.Context, hc *http.Client, endpoint *url.URL, key *httpsig.Key, r *NotificationRequest) (DeliveryOutcome, error) {
	if key == nil {
		return DeliveryNotSent, errors.New("signed OCM notification requires a signing key")
	}
	return notifyLegacyPeer(ctx, hc, endpoint, key, r)
}

func notifyLegacyPeer(ctx context.Context, hc *http.Client, endpoint *url.URL, key *httpsig.Key, r *NotificationRequest) (DeliveryOutcome, error) {
	if endpoint == nil {
		return DeliveryNotSent, errors.New("invalid OCM notification endpoint")
	}
	body, err := encodePayload(r)
	if err != nil {
		return DeliveryNotSent, errors.New("could not encode OCM notification")
	}
	return postNotification(ctx, hc, endpoint.JoinPath("notifications").String(), body.Bytes(), key)
}

// StandardNotification is the standard OCM notification wire format.
type StandardNotification struct {
	NotificationType string                      `json:"notificationType"`
	SenderDomain     string                      `json:"senderDomain"`
	ResourceType     string                      `json:"resourceType,omitempty"`
	ShareType        string                      `json:"shareType"`
	Notification     StandardNotificationPayload `json:"notification"`
}

type StandardNotificationPayload struct {
	File StandardNotificationFile  `json:"file,omitzero"`
	User *StandardNotificationUser `json:"user,omitempty"`
}

type StandardNotificationFile struct {
	ProviderID  string    `json:"providerId"`
	Permissions *[]string `json:"permissions,omitempty"`
}

type StandardNotificationUser struct {
	UserID       string `json:"userId"`
	TargetUserID string `json:"targetUserId"`
}

// NotifySignedPeer signs the exact bytes that are sent to the authorized peer.
func NotifySignedPeer(ctx context.Context, hc *http.Client, endpoint *url.URL, key *httpsig.Key, notice StandardNotification) (DeliveryOutcome, error) {
	if endpoint == nil || endpoint.Scheme != "https" || key == nil {
		return DeliveryNotSent, errors.New("signed OCM notification requires HTTPS and a signing key")
	}
	body, err := json.Marshal(notice)
	if err != nil {
		return DeliveryNotSent, errors.New("could not encode OCM notification")
	}
	return postNotification(ctx, hc, endpoint.JoinPath("notifications").String(), body, key)
}

func postNotification(ctx context.Context, hc *http.Client, target string, body []byte, key *httpsig.Key) (DeliveryOutcome, error) {
	if ctx.Err() != nil {
		return DeliveryNotSent, errors.New("OCM notification canceled before dispatch")
	}
	if key != nil {
		if _, err := peer.ParseURL(target); err != nil {
			return DeliveryNotSent, errors.New("signed OCM notification requires a valid HTTPS endpoint")
		}
	}

	var failedBeforeDispatch, possibleDispatch atomic.Bool
	recordFailure := func(err error) {
		if err != nil {
			failedBeforeDispatch.Store(true)
		}
	}
	trace := &httptrace.ClientTrace{
		DNSDone:          func(info httptrace.DNSDoneInfo) { recordFailure(info.Err) },
		ConnectDone:      func(_, _ string, err error) { recordFailure(err) },
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) { recordFailure(err) },
		GotConn:          func(httptrace.GotConnInfo) { possibleDispatch.Store(true) },
		WroteHeaders:     func() { possibleDispatch.Store(true) },
	}
	req, err := newJSONPostRequest(httptrace.WithClientTrace(ctx, trace), target, body, key)
	if errors.Is(err, errSignPost) {
		return DeliveryNotSent, errors.New("could not sign OCM notification")
	}
	if err != nil {
		return DeliveryNotSent, errors.New("could not prepare OCM notification")
	}

	resp, err := dispatchPost(hc, req, key != nil)
	if err != nil {
		if usesStandardNotificationTransport(hc.Transport) && failedBeforeDispatch.Load() && !possibleDispatch.Load() {
			return DeliveryNotSent, errors.New("could not connect to OCM notification peer")
		}
		return DeliveryUnknown, errors.New("OCM notification delivery is unconfirmed")
	}
	defer resp.Body.Close()

	// A response status alone cannot establish that the receiver had no
	// effects. An intermediary may have produced the response.
	switch {
	case resp.StatusCode == http.StatusBadRequest:
		return DeliveryUnknown, ErrInvalidParameters
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return DeliveryUnknown, ErrServiceNotTrusted
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return DeliveryUnknown, fmt.Errorf("OCM notification returned HTTP %d", resp.StatusCode)
	}
	if resp.Request != nil && (resp.Request.Method != req.Method || resp.Request.URL.String() != req.URL.String()) {
		return DeliveryUnknown, errors.New("OCM notification acknowledgment came from a redirect")
	}
	n, err := io.Copy(io.Discard, io.LimitReader(resp.Body, maxNotificationAcknowledgment+1))
	if err != nil || n > maxNotificationAcknowledgment {
		return DeliveryUnknown, errors.New("OCM notification acknowledgment was incomplete")
	}
	return DeliveryDelivered, nil
}

// Only the standard transport guarantees the trace events used to establish
// failure before dispatch. A custom round tripper can omit some of them.
func usesStandardNotificationTransport(tr http.RoundTripper) bool {
	if traced, ok := tr.(*ochttp.Transport); ok {
		tr = traced.Base
	}
	if tr == nil {
		tr = http.DefaultTransport
	}
	_, ok := tr.(*http.Transport)
	return ok
}
