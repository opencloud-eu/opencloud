// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package clientreload_test

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/nats-io/nats.go/jetstream"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/stretchr/testify/mock"
	microevents "go-micro.dev/v4/events"

	"github.com/opencloud-eu/opencloud/services/web/mocks"
	"github.com/opencloud-eu/opencloud/services/web/pkg/clientreload"
	"github.com/opencloud-eu/opencloud/services/web/pkg/config"
)

// fakeStream records the published events.
type fakeStream struct {
	published []any
}

func (f *fakeStream) Publish(_ string, msg any, _ ...microevents.PublishOption) error {
	f.published = append(f.published, msg)
	return nil
}

func newConfig() *config.Config {
	return &config.Config{
		Web: config.Web{
			ThemeServer: "https://localhost:9200",
			ThemePath:   "/themes/opencloud/theme.json",
			Config: config.WebConfig{
				Server: "https://localhost:9200",
				Apps:   []string{"files", "search"},
			},
		},
	}
}

func fingerprint(cfg *config.Config, version string) clientreload.Fingerprint {
	fp, err := clientreload.NewFingerprint(cfg, version, []byte("<script src=\"js/index-abc.mjs\">"))
	Expect(err).ToNot(HaveOccurred())
	return fp
}

func storedEntry(fp clientreload.Fingerprint, revision uint64) *mocks.KeyValueEntry {
	value, err := json.Marshal(fp)
	Expect(err).ToNot(HaveOccurred())
	entry := mocks.NewKeyValueEntry(GinkgoT())
	entry.EXPECT().Value().Return(value)
	entry.EXPECT().Revision().Return(revision).Maybe()
	return entry
}

var _ = Describe("ParseMode", func() {
	It("accepts the known modes", func() {
		for _, name := range []string{"announcement", "config", "page"} {
			mode, err := clientreload.ParseMode(name)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(mode)).To(Equal(name))
		}
	})

	It("rejects an unknown mode", func() {
		_, err := clientreload.ParseMode("clear-cache")
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("StreamPublisher", func() {
	It("broadcasts the event with a new id", func() {
		s := &fakeStream{}
		Expect(clientreload.NewStreamPublisher(s).Publish(context.Background(), clientreload.Event{
			Mode:         clientreload.ModeAnnouncement,
			Announcement: &config.Announcement{BannerText: "maintenance"},
		})).To(Succeed())

		Expect(s.published).To(HaveLen(1))
		ev, ok := s.published[0].(events.BroadcastSSE)
		Expect(ok).To(BeTrue())
		Expect(ev.Type).To(Equal(clientreload.EventType))

		var got map[string]any
		Expect(json.Unmarshal(ev.Message, &got)).To(Succeed())
		Expect(got["id"]).ToNot(BeEmpty())
		Expect(got["mode"]).To(Equal("announcement"))
		Expect(got["announcement"]).To(HaveKeyWithValue("bannerText", "maintenance"))
	})

	It("sends a null announcement when the banner is removed", func() {
		s := &fakeStream{}
		Expect(clientreload.NewStreamPublisher(s).Publish(context.Background(), clientreload.Event{
			Mode: clientreload.ModeAnnouncement,
		})).To(Succeed())

		var got map[string]any
		Expect(json.Unmarshal(s.published[0].(events.BroadcastSSE).Message, &got)).To(Succeed())
		Expect(got).To(HaveKeyWithValue("announcement", BeNil()))
	})
})

var _ = Describe("NewFingerprint", func() {
	It("is stable for the same configuration", func() {
		Expect(fingerprint(newConfig(), "1.0.0")).To(Equal(fingerprint(newConfig(), "1.0.0")))
	})

	It("ignores the announcement", func() {
		cfg := newConfig()
		cfg.Web.Config.Options.Announcement = &config.Announcement{BannerText: "hello"}
		Expect(fingerprint(cfg, "1.0.0")).To(Equal(fingerprint(newConfig(), "1.0.0")))
	})

	It("changes the page part for a new version", func() {
		before, after := fingerprint(newConfig(), "1.0.0"), fingerprint(newConfig(), "1.1.0")
		Expect(after.Page).ToNot(Equal(before.Page))
		Expect(after.Config).To(Equal(before.Config))
	})

	It("changes the page part for a new web build", func() {
		before := fingerprint(newConfig(), "1.0.0")
		after, err := clientreload.NewFingerprint(newConfig(), "1.0.0", []byte("<script src=\"js/index-def.mjs\">"))
		Expect(err).ToNot(HaveOccurred())
		Expect(after.Page).ToNot(Equal(before.Page))
	})

	It("changes the page part when an app is disabled", func() {
		cfg := newConfig()
		cfg.Web.Config.Apps = []string{"files"}
		Expect(fingerprint(cfg, "1.0.0").Page).ToNot(Equal(fingerprint(newConfig(), "1.0.0").Page))
	})

	It("changes only the config part when an option changes", func() {
		cfg := newConfig()
		cfg.Web.Config.Options.DisableFeedbackLink = true
		before, after := fingerprint(newConfig(), "1.0.0"), fingerprint(cfg, "1.0.0")
		Expect(after.Page).To(Equal(before.Page))
		Expect(after.Config).ToNot(Equal(before.Config))
	})
})

var _ = Describe("Changed", func() {
	const key = "client-reload.announced"

	It("stores the fingerprint and reports nothing on the first start", func() {
		kv := mocks.NewKeyValue(GinkgoT())
		kv.EXPECT().Get(mock.Anything, key).Return(nil, jetstream.ErrKeyNotFound)
		kv.EXPECT().Create(mock.Anything, key, mock.Anything).Return(uint64(1), nil)

		_, changed, err := clientreload.Changed(context.Background(), kv, fingerprint(newConfig(), "1.0.0"))
		Expect(err).ToNot(HaveOccurred())
		Expect(changed).To(BeFalse())
	})

	It("reports nothing when another replica stored it first", func() {
		kv := mocks.NewKeyValue(GinkgoT())
		kv.EXPECT().Get(mock.Anything, key).Return(nil, jetstream.ErrKeyNotFound)
		kv.EXPECT().Create(mock.Anything, key, mock.Anything).Return(uint64(0), jetstream.ErrKeyExists)

		_, changed, err := clientreload.Changed(context.Background(), kv, fingerprint(newConfig(), "1.0.0"))
		Expect(err).ToNot(HaveOccurred())
		Expect(changed).To(BeFalse())
	})

	It("reports nothing when the fingerprint is unchanged", func() {
		fp := fingerprint(newConfig(), "1.0.0")
		kv := mocks.NewKeyValue(GinkgoT())
		kv.EXPECT().Get(mock.Anything, key).Return(storedEntry(fp, 3), nil)

		_, changed, err := clientreload.Changed(context.Background(), kv, fp)
		Expect(err).ToNot(HaveOccurred())
		Expect(changed).To(BeFalse())
	})

	It("reports a page reload for a new version", func() {
		kv := mocks.NewKeyValue(GinkgoT())
		kv.EXPECT().Get(mock.Anything, key).Return(storedEntry(fingerprint(newConfig(), "1.0.0"), 3), nil)
		kv.EXPECT().Update(mock.Anything, key, mock.Anything, uint64(3)).Return(uint64(4), nil)

		mode, changed, err := clientreload.Changed(context.Background(), kv, fingerprint(newConfig(), "1.1.0"))
		Expect(err).ToNot(HaveOccurred())
		Expect(changed).To(BeTrue())
		Expect(mode).To(Equal(clientreload.ModePage))
	})

	It("reports a config reload when only options changed", func() {
		cfg := newConfig()
		cfg.Web.Config.Options.DisableFeedbackLink = true
		kv := mocks.NewKeyValue(GinkgoT())
		kv.EXPECT().Get(mock.Anything, key).Return(storedEntry(fingerprint(newConfig(), "1.0.0"), 3), nil)
		kv.EXPECT().Update(mock.Anything, key, mock.Anything, uint64(3)).Return(uint64(4), nil)

		mode, changed, err := clientreload.Changed(context.Background(), kv, fingerprint(cfg, "1.0.0"))
		Expect(err).ToNot(HaveOccurred())
		Expect(changed).To(BeTrue())
		Expect(mode).To(Equal(clientreload.ModeConfig))
	})

	It("reports nothing when another replica updated it first", func() {
		kv := mocks.NewKeyValue(GinkgoT())
		kv.EXPECT().Get(mock.Anything, key).Return(storedEntry(fingerprint(newConfig(), "1.0.0"), 3), nil)
		kv.EXPECT().Update(mock.Anything, key, mock.Anything, uint64(3)).Return(uint64(0), jetstream.ErrKeyRevisionMismatch)

		_, changed, err := clientreload.Changed(context.Background(), kv, fingerprint(newConfig(), "1.1.0"))
		Expect(err).ToNot(HaveOccurred())
		Expect(changed).To(BeFalse())
	})

	It("returns store errors", func() {
		kv := mocks.NewKeyValue(GinkgoT())
		kv.EXPECT().Get(mock.Anything, key).Return(nil, errors.New("nats is down"))

		_, _, err := clientreload.Changed(context.Background(), kv, fingerprint(newConfig(), "1.0.0"))
		Expect(err).To(HaveOccurred())
	})
})
