// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package clientreload

import (
	"context"
	"math"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/opencloud-eu/opencloud/pkg/generators"
	"github.com/opencloud-eu/opencloud/pkg/log"
	natspkg "github.com/opencloud-eu/opencloud/pkg/nats"
	"github.com/opencloud-eu/opencloud/pkg/sseconnections"
	"github.com/opencloud-eu/opencloud/services/web/pkg/config"
)

// _countWait is how long the web service waits for the sse replicas to report their connections.
const _countWait = time.Second

const (
	// MaxSpread is the longest spread of any event. Longer delays would overflow the timers of
	// the browsers, which then fire at once: the opposite of a spread.
	MaxSpread = 24 * time.Hour
	// MaxCountdown is the longest countdown of a forced reload.
	MaxCountdown = time.Hour
	// _defaultMaxSpread caps the dynamic spread when no maximum is configured.
	_defaultMaxSpread = 30 * time.Minute
)

// SpreadPolicy decides the longest random time the web clients wait before they act on an event,
// so that not all of them load config.json or the page at the same moment.
type SpreadPolicy struct {
	// ConfigSpread applies to the modes config and theme, PageSpread to page. With Dynamic,
	// they are the minimum.
	ConfigSpread time.Duration
	PageSpread   time.Duration
	// Dynamic computes the spread from the number of open sse connections and the rate the
	// installation can handle.
	Dynamic    bool
	ConfigRate int
	PageRate   int
	MaxSpread  time.Duration
	// CountConnections returns the number of open sse connections. Required with Dynamic.
	CountConnections func(ctx context.Context) (int, error)
	Logger           log.Logger
}

// NewSpreadPolicy returns the SpreadPolicy of the given configuration. With a dynamic spread, it
// connects to NATS to ask the sse service for the number of connections; call the returned
// function to close that connection.
func NewSpreadPolicy(cfg *config.Config, logger log.Logger) (SpreadPolicy, func(), error) {
	rc := cfg.ClientReload
	policy := SpreadPolicy{
		ConfigSpread: rc.ConfigSpread,
		PageSpread:   rc.PageSpread,
		Dynamic:      rc.DynamicSpread,
		ConfigRate:   rc.ConfigRate,
		PageRate:     rc.PageRate,
		MaxSpread:    rc.MaxSpread,
		Logger:       logger,
	}
	if !rc.DynamicSpread {
		return policy, func() {}, nil
	}

	nc, err := nats.Connect(
		cfg.Events.Endpoint,
		natspkg.Secure(cfg.Events.EnableTLS, cfg.Events.TLSInsecure, cfg.Events.TLSRootCACertificate),
		nats.UserInfo(cfg.Events.AuthUsername, cfg.Events.AuthPassword),
		nats.Name(generators.GenerateConnectionName(cfg.Service.Name, generators.NTypeBus)),
	)
	if err != nil {
		return policy, func() {}, err
	}
	policy.CountConnections = func(ctx context.Context) (int, error) {
		result, err := sseconnections.Count(ctx, nc, _countWait)
		return result.Connections, err
	}
	return policy, nc.Close, nil
}

// SpreadResult is the spread for an event and how it came about.
type SpreadResult struct {
	Spread time.Duration
	// Connections is the number of open sse connections, -1 if they weren't counted.
	Connections int
}

// Spread returns the spread for the given mode.
func (p SpreadPolicy) Spread(ctx context.Context, mode Mode) SpreadResult {
	fixed, rate := p.ConfigSpread, p.ConfigRate
	if mode == ModePage {
		fixed, rate = p.PageSpread, p.PageRate
	}
	result := SpreadResult{Spread: fixed, Connections: -1}
	if !p.Dynamic || p.CountConnections == nil || rate <= 0 {
		return result
	}

	connections, err := p.CountConnections(ctx)
	if err != nil {
		p.Logger.Warn().Err(err).Msg("could not count the open sse connections, using the fixed spread")
		return result
	}
	result.Connections = connections

	maxSpread := p.MaxSpread
	if maxSpread <= 0 || maxSpread > MaxSpread {
		maxSpread = _defaultMaxSpread
	}
	// clamp in seconds before converting, so that a huge count can't overflow the duration
	seconds := math.Min(math.Ceil(float64(max(connections, 0))/float64(rate)), maxSpread.Seconds())
	if dynamic := time.Duration(seconds) * time.Second; dynamic > result.Spread {
		result.Spread = dynamic
	}
	return result
}

// Event returns the event for the given mode with its spread.
func (p SpreadPolicy) Event(ctx context.Context, mode Mode) Event {
	ev := Event{Mode: mode}
	if mode != ModeAnnouncement {
		ev.Spread = Seconds(min(p.Spread(ctx, mode).Spread, MaxSpread))
	}
	return ev
}
