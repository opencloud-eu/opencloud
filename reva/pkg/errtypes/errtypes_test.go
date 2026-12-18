// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package errtypes_test

import (
	"net/http"
	"testing"

	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
)

func TestTooManyRequests(t *testing.T) {
	var err error = errtypes.TooManyRequests("slow down")

	if _, ok := err.(errtypes.IsTooManyRequests); !ok {
		t.Fatalf("TooManyRequests must implement IsTooManyRequests")
	}
	if got := err.Error(); got != "error: too many requests: slow down" {
		t.Fatalf("unexpected message %q", got)
	}
	if got := errtypes.NewHTTPStatusCodeFromErrtype(err); got != http.StatusTooManyRequests {
		t.Fatalf("expected HTTP status 429, got %d", got)
	}
	if _, ok := errtypes.NewErrtypeFromHTTPStatusCode(http.StatusTooManyRequests, "slow down").(errtypes.TooManyRequests); !ok {
		t.Fatalf("HTTP status 429 must map to TooManyRequests")
	}
}
