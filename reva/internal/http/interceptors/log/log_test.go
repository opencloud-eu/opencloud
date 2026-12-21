// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package log

import (
	"bytes"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

func TestWriteLogLeavesOutSecrets(t *testing.T) {
	var buf bytes.Buffer
	logger := zerolog.New(&buf)
	req := httptest.NewRequest("GET", "/remote.php/dav/public-files/aBcDeF/file.txt?signature=s3cr3t&expiration=2026", nil)

	writeLog(&logger, req, *req.URL, time.Now(), 404, 0)

	out := buf.String()
	for _, secret := range []string{"aBcDeF", "s3cr3t"} {
		if strings.Contains(out, secret) {
			t.Errorf("log entry contains %q: %s", secret, out)
		}
	}
	if !strings.Contains(out, "/remote.php/dav/public-files/***/file.txt?signature=***") {
		t.Errorf("log entry lacks the redacted URL: %s", out)
	}
}
