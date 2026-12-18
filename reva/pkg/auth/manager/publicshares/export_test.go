// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package publicshares

import (
	"time"

	microstore "go-micro.dev/v4/store"

	"github.com/opencloud-eu/opencloud/reva/pkg/auth"
)

// NewWithStore returns an auth manager that keeps the failed attempts in the
// given store, for tests that count or break the store calls.
func NewWithStore(gatewayAddr string, s microstore.Store, timeGap time.Duration, maxAttempts int) auth.Manager {
	return &manager{
		c:   &config{GatewayAddr: gatewayAddr},
		bfp: NewBruteForceProtection(s, timeGap, maxAttempts),
	}
}
