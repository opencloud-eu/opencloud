// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

// Package sseconnections lets other services ask the replicas of the sse service how many sse
// connections they hold. It uses NATS request/reply: every replica answers the same request,
// and the asking side adds up the answers it gets within a short time.
package sseconnections

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/nats-io/nats.go"
)

// Subject is the NATS subject the sse replicas answer on.
const Subject = "opencloud.sse.connections"

// Reply is the answer of one sse replica.
type Reply struct {
	Connections int `json:"connections"`
}

// Respond answers every request for the connection count with the result of count until the
// returned subscription is unsubscribed.
func Respond(nc *nats.Conn, count func() int) (*nats.Subscription, error) {
	return nc.Subscribe(Subject, func(msg *nats.Msg) {
		data, err := json.Marshal(Reply{Connections: count()})
		if err != nil {
			return
		}
		_ = msg.Respond(data)
	})
}

// _maxConnections is the most connections a single replica can plausibly report. Larger or
// negative answers are ignored, so that a broken or forged answer can't distort the sum.
const _maxConnections = 10_000_000

// Result is the sum of all answers.
type Result struct {
	Connections int
	Replicas    int
}

// Count asks all sse replicas for their connection count and adds up the answers that arrive
// within the given wait time. The number of replicas isn't known in advance, so it always waits
// that long. Without any answer it returns an error.
func Count(ctx context.Context, nc *nats.Conn, wait time.Duration) (Result, error) {
	inbox := nc.NewRespInbox()
	sub, err := nc.SubscribeSync(inbox)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = sub.Unsubscribe() }()

	if err := nc.PublishRequest(Subject, inbox, nil); err != nil {
		return Result{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()

	var result Result
	for {
		msg, err := sub.NextMsgWithContext(ctx)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				break
			}
			return result, err
		}
		var reply Reply
		if err := json.Unmarshal(msg.Data, &reply); err != nil {
			continue
		}
		if reply.Connections < 0 || reply.Connections > _maxConnections {
			continue
		}
		result.Connections += reply.Connections
		result.Replicas++
	}

	if result.Replicas == 0 {
		return result, errors.New("no sse replica answered")
	}
	return result, nil
}
