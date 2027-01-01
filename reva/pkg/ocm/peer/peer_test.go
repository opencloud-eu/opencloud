// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package peer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/httpsig"
)

func TestHost(t *testing.T) {
	for raw, want := range map[string]string{
		"cloud.example":          "cloud.example",
		"Cloud.Example:9443":     "cloud.example:9443",
		"[2001:DB8::1]:9443":     "[2001:db8::1]:9443",
		"https://cloud.example":  "",
		"cloud.example/instance": "",
		"alice@cloud.example":    "",
		"cloud.example:":         "",
		"cloud.example:0":        "",
		"cloud.example:65536":    "",
		":9443":                  "",
	} {
		got, err := Host(raw)
		require.Equal(t, want, got, raw)
		require.Equal(t, want == "", err != nil, raw)
	}
	_, err := Host(strings.Repeat("a.", 127))
	require.Error(t, err, "too long for a host")
}

func TestDiscoverOnlyConnectsToAllowedAddresses(t *testing.T) {
	var body, legacy string
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/ocm", func(w http.ResponseWriter, r *http.Request) {
		if body == "" {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, body)
	})
	mux.HandleFunc("/ocm-provider", func(w http.ResponseWriter, _ *http.Request) {
		if legacy == "" {
			w.WriteHeader(http.StatusNotFound)
		}
		_, _ = io.WriteString(w, legacy)
	})
	mux.HandleFunc("/elsewhere", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"enabled":true}`) })
	server := httptest.NewTLSServer(mux)
	defer server.Close()
	host := server.Listener.Addr().String()

	for name, tc := range map[string]struct {
		body    string
		legacy  string
		private map[string][]string
		wantErr string
	}{
		"listed private address":    {body: `{"enabled":true}`, private: map[string][]string{host: {host}}},
		"private address":           {body: `{"enabled":true}`, wantErr: "non-public"},
		"listed for another server": {body: `{"enabled":true}`, private: map[string][]string{"other.example": {host}}, wantErr: "non-public"},
		"other port listed":         {body: `{"enabled":true}`, private: map[string][]string{host: {"127.0.0.1:1"}}, wantErr: "non-public"},
		"redirect":                  {private: map[string][]string{host: {host}}, wantErr: "HTTP 302"},
		"redirect, older address":   {legacy: `{"enabled":true}`, private: map[string][]string{host: {host}}},
		"OCM switched off":          {body: `{}`, private: map[string][]string{host: {host}}, wantErr: "disabled"},
		"too large":                 {body: strings.Repeat(" ", maxResponseBytes) + `{"enabled":true}`, private: map[string][]string{host: {host}}, wantErr: "too large"},
	} {
		t.Run(name, func(t *testing.T) {
			body, legacy = tc.body, tc.legacy
			c, err := New(time.Second, true, tc.private)
			require.NoError(t, err)
			_, err = c.Discover(t.Context(), host)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestCacheForgets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, fetches := newCache[int](), 0
		get := func() int {
			v, _ := c.get("a", metadataTTL, func() (int, error) { fetches++; return fetches, nil })
			return v
		}
		require.Equal(t, 1, get())
		time.Sleep(metadataTTL - time.Second)
		require.Equal(t, 1, get())
		time.Sleep(time.Second)
		require.Equal(t, 2, get(), "using an entry kept it for longer")
	})
}

func TestManyRequestsShareOneFetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, fetches := newCache[int](), 0
		for _, down := range []error{errors.New("down"), nil} {
			var wg sync.WaitGroup
			for range 20 {
				wg.Go(func() {
					_, err := c.get("a", metadataTTL, func() (int, error) {
						fetches++
						time.Sleep(time.Second)
						return 7, down
					})
					assert.Equal(t, down, err)
				})
			}
			wg.Wait()
		}
		require.Equal(t, 2, fetches)
	})
}

func TestVerifyAfterTheServerChangedItsKey(t *testing.T) {
	newKey := func() *httpsig.Key {
		key, err := httpsig.LoadOrCreateKey(filepath.Join(t.TempDir(), "key.pem"))
		require.NoError(t, err)
		return key
	}
	key, fetches := newKey(), 0
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/ocm" {
			_ = json.NewEncoder(w).Encode(map[string]any{"enabled": true, "jwksUri": server.URL + "/keys"})
			return
		}
		fetches++
		jwks, _ := key.JWKS()
		_, _ = w.Write(jwks)
	}))
	defer server.Close()
	host := server.Listener.Addr().String()
	c, err := New(time.Second, true, map[string][]string{host: {host}})
	require.NoError(t, err)
	verify := func(k *httpsig.Key) error {
		r := httptest.NewRequest(http.MethodPost, "https://receiver.example/ocm/shares", nil)
		require.NoError(t, k.Sign(r, []byte("{}")))
		return c.Verify(t.Context(), r, []byte("{}"), "https://receiver.example", host, true)
	}
	require.NoError(t, verify(key))

	key = newKey()
	require.Error(t, verify(key))
	require.Equal(t, 1, fetches, "asked again within the cooldown")
	c.cooldown = 0
	require.NoError(t, verify(key))
	require.Equal(t, 2, fetches)

	c, err = New(time.Second, true, map[string][]string{host: {host}})
	require.NoError(t, err)
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = c.Discover(gone, host)
	require.NoError(t, err, "others may wait for the same answer")
}
