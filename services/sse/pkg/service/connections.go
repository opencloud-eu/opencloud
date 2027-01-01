// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package service

import "sync"

// connections counts the open sse connections per user, so that an event can be sent to
// every user that is currently connected. A user can have several connections, e.g. one
// per browser tab.
type connections struct {
	mu    sync.Mutex
	users map[string]int
}

func newConnections() *connections {
	return &connections{users: make(map[string]int)}
}

// add registers a new connection of the given user.
func (c *connections) add(uid string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.users[uid]++
}

// remove unregisters a connection of the given user.
func (c *connections) remove(uid string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.users[uid] <= 1 {
		delete(c.users, uid)
		return
	}
	c.users[uid]--
}

// userIDs returns the ids of all users with at least one open connection.
func (c *connections) userIDs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := make([]string, 0, len(c.users))
	for uid := range c.users {
		ids = append(ids, uid)
	}
	return ids
}

// total returns the number of open connections of all users.
func (c *connections) total() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, count := range c.users {
		n += count
	}
	return n
}

// broadcast hands an event to every given user with the non-blocking send function and returns
// the number of users it couldn't be handed to.
func broadcast(uids []string, send func(uid string) bool) int {
	dropped := 0
	for _, uid := range uids {
		if !send(uid) {
			dropped++
		}
	}
	return dropped
}
