package svc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/web/mocks"
	"github.com/opencloud-eu/opencloud/services/web/pkg/announcement"
	"github.com/opencloud-eu/opencloud/services/web/pkg/config"
)

func TestCurrentAnnouncement(t *testing.T) {
	newWeb := func(store *announcement.Store) Web {
		return Web{logger: log.NopLogger(), announcementStore: store}
	}
	// storeReturning builds a store whose backing bucket returns the given JSON for the announcement key.
	storeReturning := func(t *testing.T, value string) *announcement.Store {
		entry := mocks.NewKeyValueEntry(t)
		entry.EXPECT().Value().Return([]byte(value))
		kv := mocks.NewKeyValue(t)
		kv.EXPECT().Get(mock.Anything, "announcement").Return(entry, nil)
		return announcement.NewStore(kv)
	}
	// emptyStore builds a store whose backing bucket has no announcement.
	emptyStore := func(t *testing.T) *announcement.Store {
		kv := mocks.NewKeyValue(t)
		kv.EXPECT().Get(mock.Anything, "announcement").Return(nil, jetstream.ErrKeyNotFound)
		return announcement.NewStore(kv)
	}

	t.Run("nil when there is no store", func(t *testing.T) {
		require.Nil(t, newWeb(nil).currentAnnouncement(context.Background()))
	})

	t.Run("nil when the store is empty", func(t *testing.T) {
		require.Nil(t, newWeb(emptyStore(t)).currentAnnouncement(context.Background()))
	})

	t.Run("nil when disabled", func(t *testing.T) {
		s := storeReturning(t, `{"enabled":false,"bannerText":"hi","infoText":"info"}`)
		require.Nil(t, newWeb(s).currentAnnouncement(context.Background()))
	})

	t.Run("nil when enabled but the banner text is empty", func(t *testing.T) {
		s := storeReturning(t, `{"enabled":true,"bannerText":"","infoText":"info"}`)
		require.Nil(t, newWeb(s).currentAnnouncement(context.Background()))
	})

	t.Run("returns banner and info text when enabled with a banner text", func(t *testing.T) {
		s := storeReturning(t, `{"enabled":true,"bannerText":"hi","infoText":"info"}`)
		require.Equal(t, &config.Announcement{BannerText: "hi", InfoText: "info"}, newWeb(s).currentAnnouncement(context.Background()))
	})
}

func TestConfigETag(t *testing.T) {
	web := Web{
		logger: log.NopLogger(),
		config: &config.Config{Web: config.Web{
			ThemeServer: "https://localhost:9200",
			ThemePath:   "/themes/opencloud/theme.json",
			Config:      config.WebConfig{Server: "https://localhost:9200"},
		}},
	}
	get := func(ifNoneMatch string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/config.json", nil)
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		resp := httptest.NewRecorder()
		web.Config(resp, req)
		return resp
	}

	first := get("")
	require.Equal(t, http.StatusOK, first.Code)
	etag := first.Header().Get("ETag")
	require.True(t, strings.HasPrefix(etag, `W/"`), etag)
	require.NotEmpty(t, first.Body.Bytes())

	t.Run("answers an unchanged config with 304", func(t *testing.T) {
		resp := get(etag)
		require.Equal(t, http.StatusNotModified, resp.Code)
		require.Empty(t, resp.Body.Bytes())
		require.Equal(t, etag, resp.Header().Get("ETag"))
	})

	t.Run("sends the config for another ETag", func(t *testing.T) {
		resp := get(`W/"something-else"`)
		require.Equal(t, http.StatusOK, resp.Code)
		require.Equal(t, first.Body.Bytes(), resp.Body.Bytes())
	})

	t.Run("changes the ETag with the config", func(t *testing.T) {
		web.config.Web.Config.Options.DisableFeedbackLink = true
		defer func() { web.config.Web.Config.Options.DisableFeedbackLink = false }()
		resp := get(etag)
		require.Equal(t, http.StatusOK, resp.Code)
		require.NotEqual(t, etag, resp.Header().Get("ETag"))
	})
}

func TestETagMatches(t *testing.T) {
	const etag = `W/"abc"`
	for _, tc := range []struct {
		header string
		want   bool
	}{
		{"", false},
		{`W/"abc"`, true},
		{`"abc"`, true},
		{`"other", W/"abc"`, true},
		{"*", true},
		{`W/"abcd"`, false},
	} {
		require.Equal(t, tc.want, etagMatches(tc.header, etag), tc.header)
	}
}

func TestConfigFingerprintHeader(t *testing.T) {
	newWeb := func(fingerprint string) Web {
		return Web{
			logger:      log.NopLogger(),
			fingerprint: fingerprint,
			config: &config.Config{Web: config.Web{
				ThemeServer: "https://localhost:9200",
				ThemePath:   "/themes/opencloud/theme.json",
				Config:      config.WebConfig{Server: "https://localhost:9200"},
			}},
		}
	}
	get := func(web Web, ifNoneMatch string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/config.json", nil)
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		resp := httptest.NewRecorder()
		web.Config(resp, req)
		return resp
	}

	web := newWeb("page-fingerprint")
	first := get(web, "")
	require.Equal(t, "page-fingerprint", first.Header().Get("X-Web-Fingerprint"))

	t.Run("also on 304", func(t *testing.T) {
		resp := get(web, first.Header().Get("ETag"))
		require.Equal(t, http.StatusNotModified, resp.Code)
		require.Equal(t, "page-fingerprint", resp.Header().Get("X-Web-Fingerprint"))
	})

	t.Run("not without a fingerprint", func(t *testing.T) {
		resp := get(newWeb(""), "")
		require.Empty(t, resp.Header().Values("X-Web-Fingerprint"))
	})
}
