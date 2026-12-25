// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package clientreload_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	nserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/web/pkg/clientreload"
)

// recordingPublisher records the events sent to the web clients.
type recordingPublisher struct {
	mu     sync.Mutex
	events []clientreload.Event
}

func (p *recordingPublisher) Publish(_ context.Context, ev clientreload.Event) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, ev)
	return nil
}

func (p *recordingPublisher) modes() []clientreload.Mode {
	p.mu.Lock()
	defer p.mu.Unlock()
	modes := make([]clientreload.Mode, 0, len(p.events))
	for _, ev := range p.events {
		modes = append(modes, ev.Mode)
	}
	return modes
}

// refusingDeleteKV is a key-value store whose deletes fail, e.g. because the entry was renewed.
type refusingDeleteKV struct {
	jetstream.KeyValue
}

func (refusingDeleteKV) Delete(context.Context, string, ...jetstream.KVDeleteOpt) error {
	return errors.New("delete refused")
}

// flakyPublisher fails the first publishes, then records the events.
type flakyPublisher struct {
	recordingPublisher
	failMu   sync.Mutex
	failures int
}

func (p *flakyPublisher) Publish(ctx context.Context, ev clientreload.Event) error {
	p.failMu.Lock()
	if p.failures > 0 {
		p.failures--
		p.failMu.Unlock()
		return errors.New("event bus down")
	}
	p.failMu.Unlock()
	return p.recordingPublisher.Publish(ctx, ev)
}

var _ = Describe("Coordinator", func() {
	var (
		ctx context.Context
		kv  jetstream.KeyValue
		js  jetstream.JetStream

		v1 = clientreload.Fingerprint{Page: "page-1", Config: "config-1"}
		v2 = clientreload.Fingerprint{Page: "page-2", Config: "config-1"}
		v3 = clientreload.Fingerprint{Page: "page-2", Config: "config-2"}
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

		js, err = jetstream.New(nc)
		Expect(err).ToNot(HaveOccurred())
		kv, err = js.CreateOrUpdateKeyValue(ctx, jetstream.KeyValueConfig{Bucket: "web"})
		Expect(err).ToNot(HaveOccurred())
	})

	// start starts the watch of the coordinator and registers it
	start := func(c *clientreload.Coordinator) {
		watchCtx, cancel := context.WithCancel(ctx)
		DeferCleanup(cancel)
		Expect(c.Start(watchCtx)).To(Succeed())
		_, err := c.Register(ctx)
		Expect(err).ToNot(HaveOccurred())
	}

	replica := func(fp clientreload.Fingerprint) *clientreload.Coordinator {
		c := clientreload.NewCoordinator(clientreload.CoordinatorOptions{
			KV:          kv,
			Publisher:   &recordingPublisher{},
			Logger:      log.NopLogger(),
			Fingerprint: fp,
			StaleAfter:  time.Hour,
		})
		start(c)
		return c
	}

	check := func(c *clientreload.Coordinator) (clientreload.Mode, bool) {
		mode, changed, err := c.Check(ctx)
		Expect(err).ToNot(HaveOccurred())
		return mode, changed
	}

	// announce lets a single replica store the given fingerprint as the announced one
	announce := func(fp clientreload.Fingerprint) {
		c := replica(fp)
		check(c)
		Expect(c.Unregister(ctx)).To(Succeed())
	}

	It("reports nothing on the first start", func() {
		_, changed := check(replica(v1))
		Expect(changed).To(BeFalse())
	})

	It("reports nothing when the configuration is unchanged", func() {
		announce(v1)
		_, changed := check(replica(v1))
		Expect(changed).To(BeFalse())
	})

	It("reports a change of a single replica", func() {
		announce(v1)
		mode, changed := check(replica(v2))
		Expect(changed).To(BeTrue())
		Expect(mode).To(Equal(clientreload.ModePage))
	})

	It("reports a change of the options only as a config change", func() {
		announce(v2)
		mode, changed := check(replica(v3))
		Expect(changed).To(BeTrue())
		Expect(mode).To(Equal(clientreload.ModeConfig))
	})

	It("waits for a rolling update to finish and reports it once", func() {
		announce(v1)
		oldA, oldB := replica(v1), replica(v1)

		// the first new replica starts while the old ones still run
		newA := replica(v2)
		_, changed := check(newA)
		Expect(changed).To(BeFalse())

		// an old replica stops, another old one starts again
		Expect(oldA.Unregister(ctx)).To(Succeed())
		oldC := replica(v1)
		_, changed = check(oldC)
		Expect(changed).To(BeFalse())
		_, changed = check(newA)
		Expect(changed).To(BeFalse())

		// the second new replica starts, the remaining old ones stop
		newB := replica(v2)
		Expect(oldB.Unregister(ctx)).To(Succeed())
		Expect(oldC.Unregister(ctx)).To(Succeed())

		mode, changed := check(newA)
		Expect(changed).To(BeTrue())
		Expect(mode).To(Equal(clientreload.ModePage))

		// the other new replica doesn't report it again
		_, changed = check(newB)
		Expect(changed).To(BeFalse())
		_, changed = check(newA)
		Expect(changed).To(BeFalse())
	})

	It("reports a rollback as a change", func() {
		announce(v1)
		announce(v2)
		mode, changed := check(replica(v1))
		Expect(changed).To(BeTrue())
		Expect(mode).To(Equal(clientreload.ModePage))
	})

	It("ignores and removes the entries of replicas that stopped without unregistering", func() {
		announce(v1)
		// an old replica that crashed
		Expect(replica(v1)).ToNot(BeNil())

		c := clientreload.NewCoordinator(clientreload.CoordinatorOptions{
			KV:          kv,
			Publisher:   &recordingPublisher{},
			Logger:      log.NopLogger(),
			Fingerprint: v2,
			StaleAfter:  100 * time.Millisecond,
		})
		start(c)
		_, changed := check(c)
		Expect(changed).To(BeFalse())

		time.Sleep(200 * time.Millisecond)
		mode, changed := check(c)
		Expect(changed).To(BeTrue())
		Expect(mode).To(Equal(clientreload.ModePage))

		keys, err := kv.ListKeysFiltered(ctx, "client-reload.replicas.*")
		Expect(err).ToNot(HaveOccurred())
		var remaining []string
		for key := range keys.Keys() {
			remaining = append(remaining, key)
		}
		Expect(remaining).To(HaveLen(1))
	})

	It("fails to check without a running watch", func() {
		c := clientreload.NewCoordinator(clientreload.CoordinatorOptions{
			KV:          kv,
			Publisher:   &recordingPublisher{},
			Logger:      log.NopLogger(),
			Fingerprint: v2,
		})
		_, _, err := c.Check(ctx)
		Expect(err).To(HaveOccurred())
	})

	// the number of messages in the bucket, delete markers included
	messages := func() uint64 {
		status, err := kv.Status(ctx)
		Expect(err).ToNot(HaveOccurred())
		return status.Values()
	}

	purgeKey := func(ctx context.Context, key string) error {
		stream, err := js.Stream(ctx, "KV_web")
		if err != nil {
			return err
		}
		return stream.Purge(ctx, jetstream.WithPurgeSubject("$KV.web."+key))
	}

	It("removes the delete markers of stopped replicas at the start", func() {
		stopped := replica(v1)
		Expect(stopped.Unregister(ctx)).To(Succeed())
		Expect(messages()).To(Equal(uint64(1)))

		c := clientreload.NewCoordinator(clientreload.CoordinatorOptions{
			KV:          kv,
			Publisher:   &recordingPublisher{},
			Logger:      log.NopLogger(),
			Fingerprint: v1,
			MarkerAge:   -1,
			PurgeKey:    purgeKey,
		})
		watchCtx, cancel := context.WithCancel(ctx)
		DeferCleanup(cancel)
		Expect(c.Start(watchCtx)).To(Succeed())

		Eventually(messages).Should(Equal(uint64(0)))
	})

	It("leaves delete markers of other keys alone", func() {
		_, err := kv.Put(ctx, "announcement", []byte(`{}`))
		Expect(err).ToNot(HaveOccurred())
		Expect(kv.Delete(ctx, "announcement")).To(Succeed())
		stopped := replica(v1)
		Expect(stopped.Unregister(ctx)).To(Succeed())
		Expect(messages()).To(Equal(uint64(2)))

		c := clientreload.NewCoordinator(clientreload.CoordinatorOptions{
			KV:          kv,
			Publisher:   &recordingPublisher{},
			Logger:      log.NopLogger(),
			Fingerprint: v1,
			MarkerAge:   -1,
			PurgeKey:    purgeKey,
		})
		watchCtx, cancel := context.WithCancel(ctx)
		DeferCleanup(cancel)
		Expect(c.Start(watchCtx)).To(Succeed())

		// only the marker of the replica goes, the one of the announcement stays
		Eventually(messages).Should(Equal(uint64(1)))
		Consistently(messages, 200*time.Millisecond).Should(Equal(uint64(1)))
	})

	It("keeps young delete markers", func() {
		stopped := replica(v1)
		Expect(stopped.Unregister(ctx)).To(Succeed())

		c := clientreload.NewCoordinator(clientreload.CoordinatorOptions{
			KV:          kv,
			Publisher:   &recordingPublisher{},
			Logger:      log.NopLogger(),
			Fingerprint: v1,
			PurgeKey:    purgeKey,
		})
		watchCtx, cancel := context.WithCancel(ctx)
		DeferCleanup(cancel)
		Expect(c.Start(watchCtx)).To(Succeed())

		Consistently(messages, 200*time.Millisecond).Should(Equal(uint64(1)))
	})

	Describe("the entry of a replica", func() {
		named := func(host string) *clientreload.Coordinator {
			return clientreload.NewCoordinator(clientreload.CoordinatorOptions{
				KV:          kv,
				Publisher:   &recordingPublisher{},
				Logger:      log.NopLogger(),
				Fingerprint: v1,
				Host:        host,
			})
		}

		It("is named after the host, with a random suffix", func() {
			c := named("opencloud-api-7f9c6d-x2kqp.web.svc.cluster.local")
			// dots become hyphens, so that the key stays one token for the watch
			Expect(c.Key()).To(MatchRegexp(`^client-reload\.replicas\.opencloud-api-7f9c6d-x2kqp-web-svc-cluster-local-[0-9a-f]{8}$`))
		})

		It("differs for two replicas on the same host", func() {
			Expect(named("host").Key()).ToNot(Equal(named("host").Key()))
		})

		It("holds the fingerprint, the host and the start time", func() {
			before := time.Now()
			c := named("opencloud-api-1")
			_, err := c.Register(ctx)
			Expect(err).ToNot(HaveOccurred())

			entry, err := kv.Get(ctx, c.Key())
			Expect(err).ToNot(HaveOccurred())
			var info clientreload.ReplicaInfo
			Expect(json.Unmarshal(entry.Value(), &info)).To(Succeed())
			Expect(info.Fingerprint).To(Equal(v1))
			Expect(info.Host).To(Equal("opencloud-api-1"))
			Expect(info.Started).To(BeTemporally(">=", before.Add(-time.Second)))
			Expect(info.Started).To(BeTemporally("<=", time.Now()))
		})
	})

	It("doesn't count on agreement when a stale entry can't be removed", func() {
		announce(v1)
		// an old replica that crashed
		Expect(replica(v1)).ToNot(BeNil())

		c := clientreload.NewCoordinator(clientreload.CoordinatorOptions{
			KV:          refusingDeleteKV{kv},
			Publisher:   &recordingPublisher{},
			Logger:      log.NopLogger(),
			Fingerprint: v2,
			StaleAfter:  100 * time.Millisecond,
		})
		start(c)
		time.Sleep(200 * time.Millisecond)

		// the old entry is stale, but it could have been renewed: no event in this round
		_, changed := check(c)
		Expect(changed).To(BeFalse())
	})

	Describe("Run", func() {
		It("sends the event again when sending failed", func() {
			announce(v1)
			pub := &flakyPublisher{failures: 2}
			runCtx, cancel := context.WithCancel(ctx)
			DeferCleanup(cancel)
			go clientreload.NewCoordinator(clientreload.CoordinatorOptions{
				KV:          kv,
				Publisher:   pub,
				Logger:      log.NopLogger(),
				Fingerprint: v2,
				Interval:    10 * time.Millisecond,
			}).Run(runCtx)

			// the stored fingerprint is put back after each failure, so the next check retries
			Eventually(pub.modes, 5*time.Second).Should(Equal([]clientreload.Mode{clientreload.ModePage}))
			Consistently(pub.modes, 100*time.Millisecond).Should(HaveLen(1))

			entry, err := kv.Get(ctx, "client-reload.announced")
			Expect(err).ToNot(HaveOccurred())
			var announced clientreload.Fingerprint
			Expect(json.Unmarshal(entry.Value(), &announced)).To(Succeed())
			Expect(announced).To(Equal(v2))
		})

		It("sends the event once after the delay and unregisters when it stops", func() {
			announce(v1)
			pub := &recordingPublisher{}
			runCtx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})

			go func() {
				defer close(done)
				clientreload.NewCoordinator(clientreload.CoordinatorOptions{
					KV:          kv,
					Publisher:   pub,
					Logger:      log.NopLogger(),
					Fingerprint: v2,
					Delay:       50 * time.Millisecond,
					Interval:    10 * time.Millisecond,
					Spread: clientreload.SpreadPolicy{
						ConfigSpread: 30 * time.Second,
						PageSpread:   2 * time.Minute,
					},
				}).Run(runCtx)
			}()

			Eventually(pub.modes).Should(Equal([]clientreload.Mode{clientreload.ModePage}))
			Consistently(pub.modes, 100*time.Millisecond).Should(HaveLen(1))
			pub.mu.Lock()
			Expect(pub.events[0].Spread).To(HaveValue(Equal(120)))
			// clients that already loaded this state ignore the event
			Expect(pub.events[0].Fingerprint).To(Equal(v2.Page))
			pub.mu.Unlock()

			cancel()
			Eventually(done).Should(BeClosed())

			keys, err := kv.ListKeysFiltered(ctx, "client-reload.replicas.*")
			Expect(err).ToNot(HaveOccurred())
			var remaining []string
			for key := range keys.Keys() {
				remaining = append(remaining, key)
			}
			Expect(remaining).To(BeEmpty())
		})
	})
})
