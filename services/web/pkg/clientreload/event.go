// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

// Package clientreload tells the web clients that the web configuration has changed, so
// that they load it again or reload the page.
package clientreload

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"

	"github.com/opencloud-eu/opencloud/services/web/pkg/config"
)

// EventType is the type of the sse event the web clients listen to.
const EventType = "client-reload"

// FingerprintHeader is the header of config.json with the Page part of the fingerprint the web
// service runs with. A web client keeps the value it got while loading the page and ignores page
// events with the same value: it already has that state.
const FingerprintHeader = "X-Web-Fingerprint"

// Mode says what a web client does when it gets the event.
type Mode string

const (
	// ModeAnnouncement updates the announcement banner with the one in the event.
	ModeAnnouncement Mode = "announcement"
	// ModeConfig loads config.json again.
	ModeConfig Mode = "config"
	// ModePage reloads the page, e.g. because apps, the theme or the web version have changed.
	ModePage Mode = "page"
	// ModeTheme loads theme.json again and applies it, e.g. after a new logo was uploaded.
	ModeTheme Mode = "theme"
)

// ParseMode returns the Mode for the given name, or an error for an unknown one.
func ParseMode(name string) (Mode, error) {
	switch m := Mode(name); m {
	case ModeAnnouncement, ModeConfig, ModePage, ModeTheme:
		return m, nil
	default:
		return "", fmt.Errorf("unknown mode %q, valid modes are %q, %q, %q and %q", name, ModeAnnouncement, ModeConfig, ModePage, ModeTheme)
	}
}

// Event is the payload of the sse event sent to the web clients.
type Event struct {
	// ID lets a client ignore an event it has already handled.
	ID   string `json:"id"`
	Mode Mode   `json:"mode"`
	// Force makes the client reload the page after a countdown instead of asking the user.
	// Only used with ModePage.
	Force bool `json:"force,omitempty"`
	// Countdown is the number of seconds a forced reload waits. 0 means the client's default.
	Countdown int `json:"countdown,omitempty"`
	// Spread is the maximum number of seconds a client waits at random before it loads
	// config.json or reloads the page, so that not all clients do it at the same moment.
	// nil means the client's default, 0 means at once.
	Spread *int `json:"spread,omitempty"`
	// Fingerprint is the Page part of the fingerprint a page event of the startup check announces.
	// Clients that already loaded that state ignore the event. Events from the command have none:
	// all clients act on them.
	Fingerprint string `json:"fingerprint,omitempty"`
	// Announcement is the current announcement for ModeAnnouncement. nil removes the banner.
	Announcement *config.Announcement `json:"announcement"`
}

// Publisher sends an Event to all web clients.
type Publisher interface {
	Publish(ctx context.Context, ev Event) error
}

// StreamPublisher sends the events through the event bus to the sse service, which passes them
// on to every connected user.
type StreamPublisher struct {
	stream events.Publisher
}

// NewStreamPublisher returns a Publisher that publishes on the given event stream.
func NewStreamPublisher(s events.Publisher) StreamPublisher {
	return StreamPublisher{stream: s}
}

// Publish sends the event to all web clients. An empty ID is replaced with a new one.
func (p StreamPublisher) Publish(ctx context.Context, ev Event) error {
	if ev.ID == "" {
		ev.ID = uuid.NewString()
	}

	msg, err := json.Marshal(ev)
	if err != nil {
		return err
	}

	return events.Publish(ctx, p.stream, events.BroadcastSSE{
		Type:    EventType,
		Message: msg,
	})
}
