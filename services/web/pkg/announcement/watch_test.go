// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package announcement_test

import (
	"context"
	"time"

	nserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/services/web/pkg/announcement"
)

var _ = Describe("Store with a watch", func() {
	var (
		ctx    context.Context
		kv     jetstream.KeyValue
		store  *announcement.Store
		cancel context.CancelFunc
	)

	BeforeEach(func() {
		ctx = context.Background()

		srv, err := nserver.NewServer(&nserver.Options{
			DontListen: true,
			JetStream:  true,
			StoreDir:   GinkgoT().TempDir(),
			NoLog:      true,
			NoSigs:     true,
		})
		Expect(err).ToNot(HaveOccurred())
		go srv.Start()
		Expect(srv.ReadyForConnections(5 * time.Second)).To(BeTrue())
		DeferCleanup(srv.Shutdown)

		nc, err := nats.Connect("", nats.InProcessServer(srv))
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(nc.Close)

		js, err := jetstream.New(nc)
		Expect(err).ToNot(HaveOccurred())
		kv, err = js.CreateOrUpdateKeyValue(ctx, jetstream.KeyValueConfig{Bucket: "web"})
		Expect(err).ToNot(HaveOccurred())

		store = announcement.NewStore(kv)
	})

	startWatch := func() {
		var watchCtx context.Context
		watchCtx, cancel = context.WithCancel(ctx)
		DeferCleanup(func() { cancel() })
		Expect(store.Watch(watchCtx)).To(Succeed())
	}

	current := func() announcement.Announcement {
		a, err := store.Current(ctx)
		Expect(err).ToNot(HaveOccurred())
		return a
	}

	It("reads from the store without a watch", func() {
		Expect(store.Set(ctx, announcement.Announcement{Enabled: true, BannerText: "hello"})).To(Succeed())
		Expect(current().BannerText).To(Equal("hello"))
	})

	It("starts with the stored announcement", func() {
		Expect(store.Set(ctx, announcement.Announcement{Enabled: true, BannerText: "hello"})).To(Succeed())
		startWatch()
		Eventually(current).Should(HaveField("BannerText", "hello"))
	})

	It("starts empty without a stored announcement", func() {
		startWatch()
		Expect(current()).To(Equal(announcement.Announcement{}))
	})

	It("follows changes and deletions", func() {
		startWatch()

		Expect(store.Set(ctx, announcement.Announcement{Enabled: true, BannerText: "first"})).To(Succeed())
		Eventually(current).Should(HaveField("BannerText", "first"))

		Expect(store.Set(ctx, announcement.Announcement{Enabled: true, BannerText: "second"})).To(Succeed())
		Eventually(current).Should(HaveField("BannerText", "second"))

		Expect(store.Delete(ctx)).To(Succeed())
		Eventually(current).Should(Equal(announcement.Announcement{}))
	})

	It("falls back to the store when the watch stops", func() {
		startWatch()
		Eventually(current).Should(Equal(announcement.Announcement{}))
		cancel()

		// a change the stopped watch doesn't see anymore
		Expect(store.Set(ctx, announcement.Announcement{Enabled: true, BannerText: "later"})).To(Succeed())
		Eventually(current).Should(HaveField("BannerText", "later"))
	})
})
