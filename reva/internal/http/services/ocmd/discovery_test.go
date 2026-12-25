// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmd

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// CERNBox describes some protocols with an object instead of a string.
func TestDiscoverReadsCERNBox(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"enabled": true, "apiVersion": "1.4.0", "endPoint": "https://cernbox.example/ocm", "provider": "cernbox",
			"resourceTypes": [
				{"name": "file", "shareTypes": ["user"], "protocols": {"webdav": "/remote.php/dav/ocm", "webdav-receive": {"uri": "absolute"}}},
				{"name": "ro-crate", "shareTypes": ["user"], "protocols": {"embedded-receive": {}}}],
			"capabilities": ["invites", "notifications", "http-sig"], "criteria": ["must-invite"],
			"inviteAcceptDialog": "https://cernbox.example/open-cloud-mesh/accept-invite"}`))
	}))
	defer srv.Close()

	got, err := NewClient(5*time.Second, true).Discover(t.Context(), srv.URL)
	require.NoError(t, err)
	require.Contains(t, got.Capabilities, "notifications")
	require.Equal(t, "https://cernbox.example/open-cloud-mesh/accept-invite", got.InviteAcceptDialog)
}
