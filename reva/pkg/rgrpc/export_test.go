// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package rgrpc

import "time"

// SetInterceptorCloseTimeout sets how long the shutdown waits for one interceptor to close and returns the old value.
func SetInterceptorCloseTimeout(d time.Duration) time.Duration {
	old := interceptorCloseTimeout
	interceptorCloseTimeout = d
	return old
}
