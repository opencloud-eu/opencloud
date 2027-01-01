// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package service

// Connections and Broadcast make the connection tracking available to the tests in service_test.
type Connections = connections

// NewConnections returns an empty Connections.
func NewConnections() *Connections { return newConnections() }

// Broadcast is broadcast.
func Broadcast(uids []string, send func(uid string) bool) int { return broadcast(uids, send) }

// Add registers a connection of the user.
func (c *connections) Add(uid string) { c.add(uid) }

// Remove unregisters a connection of the user.
func (c *connections) Remove(uid string) { c.remove(uid) }

// UserIDs returns the users with an open connection.
func (c *connections) UserIDs() []string { return c.userIDs() }

// Total returns the number of open connections.
func (c *connections) Total() int { return c.total() }
