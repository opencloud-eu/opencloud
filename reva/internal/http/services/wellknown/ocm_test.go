// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package wellknown

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Nextcloud gets its own API version, also while others ask at the same time
// (run with -race). Both have to see that folders can be shared too.
func TestDiscovery(t *testing.T) {
	h := &wkocmHandler{}
	h.init(&OcmProviderConfig{Endpoint: "https://cloud.example"})
	var wg sync.WaitGroup
	for agent, version := range map[string]string{"Nextcloud Server Crawler": "1.1", "reva": OCMAPIVersion} {
		for range 10 {
			wg.Go(func() {
				r := httptest.NewRequest(http.MethodGet, "/.well-known/ocm", nil)
				r.Header.Set("User-Agent", agent)
				w := httptest.NewRecorder()
				h.Ocm(w, r)

				var got OcmDiscoveryData
				assert.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
				assert.Equal(t, version, got.APIVersion)
				protocols := map[string]any{"webdav": "/remote.php/dav/ocm"}
				assert.Equal(t, []resourceTypes{
					{Name: "file", ShareTypes: []string{"user"}, Protocols: protocols},
					{Name: "folder", ShareTypes: []string{"user"}, Protocols: protocols},
				}, got.ResourceTypes)
			})
		}
	}
	wg.Wait()
}
