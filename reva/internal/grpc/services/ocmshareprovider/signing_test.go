// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmshareprovider

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/client"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/httpsig"
)

func TestSigningKeyIsUsed(t *testing.T) {
	key := filepath.Join(t.TempDir(), "key.pem")
	_, err := httpsig.LoadOrCreateKey(key)
	require.NoError(t, err)
	var signature string
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { signature = r.Header.Get("Signature") }))
	defer server.Close()

	for path, signed := range map[string]bool{"": false, key: true} {
		s, err := New(map[string]any{
			"gatewaysvc": "localhost:9142", "provider_domain": "cloud.example", "signing_key": path, "webdav_endpoint": "https://cloud.example",
			"drivers": map[string]any{"json": map[string]any{"file": filepath.Join(t.TempDir(), "data.json")}},
		}, nil, nil)
		require.NoError(t, err)
		_ = s.(*service).client.NotifyRemote(t.Context(), server.URL, &client.NotificationRequest{})
		require.Equal(t, signed, signature != "")
	}
}
