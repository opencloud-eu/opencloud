package activitylog_test

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/google/uuid"
	nserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/opencloud-eu/opencloud/services/activitylog/pkg/command"
	"github.com/opencloud-eu/opencloud/services/activitylog/pkg/config"
	"github.com/opencloud-eu/opencloud/services/activitylog/pkg/service/activitylog"
	"github.com/rs/zerolog"
	"github.com/vmihailenco/msgpack/v5"
)

var (
	server *nserver.Server
	tmpdir string
)

func getFreeLocalhostPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return -1, err
	}

	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close() // Close the listener immediately to free the port
	return port, nil
}

// Spawn a nats server and a JetStream instance for the duration of the test suite.
// The different tests need to make sure to use different databases to avoid conflicts.
var _ = SynchronizedBeforeSuite(func() {
	port, err := getFreeLocalhostPort()
	server, err = nserver.NewServer(&nserver.Options{
		Port: port,
	})
	Expect(err).ToNot(HaveOccurred())

	tmpdir, err = os.MkdirTemp("", "activitylog-test")
	natsdir := filepath.Join(tmpdir, "nats-js")
	jsConf := &nserver.JetStreamConfig{
		StoreDir: natsdir,
	}
	// first start NATS
	go server.Start()
	time.Sleep(time.Second)

	// second start JetStream
	err = server.EnableJetStream(jsConf)
	Expect(err).ToNot(HaveOccurred())
}, func() {})

var _ = SynchronizedAfterSuite(func() {
	server.Shutdown()
	_ = os.RemoveAll(tmpdir)
}, func() {})

var _ = Describe("ActivitylogService", func() {
	var (
		alog                *activitylog.ActivityLog
		getResource         func(_ context.Context, ref *provider.Reference) (*provider.ResourceInfo, error)
		writebufferduration = 100 * time.Millisecond
	)

	JustBeforeEach(func() {
		var err error
		db := "activitylog-test-" + uuid.New().String()

		kv, js, err := command.ConnectNatsKV(config.Store{
			Nodes:    []string{server.Addr().String()},
			Database: db,
		}, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())

		alog, err = activitylog.New(
			kv,
			activitylog.JetStream(js),
			activitylog.MaxActivities(4),
			activitylog.WriteBufferDuration(writebufferduration),
		)
		Expect(err).ToNot(HaveOccurred())
	})

	Context("with a noop debouncer", func() {
		BeforeEach(func() {
			writebufferduration = 0
		})

		Describe("AddActivity", func() {
			type testCase struct {
				Name       string
				Tree       map[string]*provider.ResourceInfo
				Activities map[string]string
				Expected   map[string][]activitylog.RawActivity
			}

			testCases := []testCase{
				{
					Name: "simple",
					Tree: map[string]*provider.ResourceInfo{
						"base":    resourceInfo("base", "parent"),
						"parent":  resourceInfo("parent", "spaceid"),
						"spaceid": resourceInfo("spaceid", "spaceid"),
					},
					Activities: map[string]string{
						"activity": "base",
					},
					Expected: map[string][]activitylog.RawActivity{
						"base":    activitites("activity", 0),
						"parent":  activitites("activity", 1),
						"spaceid": activitites("activity", 2),
					},
				},
				{
					Name: "two activities on same resource",
					Tree: map[string]*provider.ResourceInfo{
						"base":    resourceInfo("base", "parent"),
						"parent":  resourceInfo("parent", "spaceid"),
						"spaceid": resourceInfo("spaceid", "spaceid"),
					},
					Activities: map[string]string{
						"activity1": "base",
						"activity2": "base",
					},
					Expected: map[string][]activitylog.RawActivity{
						"base":    activitites("activity1", 0, "activity2", 0),
						"parent":  activitites("activity1", 1, "activity2", 1),
						"spaceid": activitites("activity1", 2, "activity2", 2),
					},
				},
				// Add other test cases here...
			}

			for _, tc := range testCases {
				Context(tc.Name, func() {
					JustBeforeEach(func() {
						getResource = func(_ context.Context, ref *provider.Reference) (*provider.ResourceInfo, error) {
							return tc.Tree[ref.GetResourceId().GetOpaqueId()], nil
						}

						for k, v := range tc.Activities {
							err := alog.AddActivity(context.Background(), reference(v), nil, k, time.Time{}, getResource)
							Expect(err).NotTo(HaveOccurred())
						}
					})

					It("should match the expected activities", func() {
						for id, acts := range tc.Expected {
							activities, err := alog.Activities(resourceID(id))
							Expect(err).NotTo(HaveOccurred(), tc.Name+":"+id)
							Expect(activities).To(ConsistOf(acts), tc.Name+":"+id)
						}
					})
				})
			}
		})
	})

	Context("with a debouncing debouncer", func() {
		var (
			tree = map[string]*provider.ResourceInfo{
				"base":    resourceInfo("base", "parent"),
				"parent":  resourceInfo("parent", "spaceid"),
				"spaceid": resourceInfo("spaceid", "spaceid"),
			}
		)

		BeforeEach(func() {
			writebufferduration = 100 * time.Millisecond
		})

		Describe("addActivity", func() {
			var (
				getResource = func(_ context.Context, ref *provider.Reference) (*provider.ResourceInfo, error) {
					return tree[ref.GetResourceId().GetOpaqueId()], nil
				}
			)

			It("debounces activities", func() {

				err := alog.AddActivity(context.Background(), reference("base"), nil, "activity1", time.Time{}, getResource)
				Expect(err).NotTo(HaveOccurred())
				err = alog.AddActivity(context.Background(), reference("base"), nil, "activity2", time.Time{}, getResource)
				Expect(err).NotTo(HaveOccurred())

				Eventually(func(g Gomega) {
					activities, err := alog.Activities(resourceID("base"))
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(activities).To(ConsistOf(activitites("activity1", 0, "activity2", 0)))
				}).Should(Succeed())
			})

			It("adheres to the MaxActivities setting", func() {
				err := alog.AddActivity(context.Background(), reference("base"), nil, "activity1", time.Time{}, getResource)
				Expect(err).NotTo(HaveOccurred())
				Eventually(func(g Gomega) {
					activities, err := alog.Activities(resourceID("base"))
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(len(activities)).To(Equal(1))
				}).Should(Succeed())

				err = alog.AddActivity(context.Background(), reference("base"), nil, "activity2", time.Time{}, getResource)
				Expect(err).NotTo(HaveOccurred())
				Eventually(func(g Gomega) {
					activities, err := alog.Activities(resourceID("base"))
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(len(activities)).To(Equal(2))
				}).Should(Succeed())

				err = alog.AddActivity(context.Background(), reference("base"), nil, "activity3", time.Time{}, getResource)
				Expect(err).NotTo(HaveOccurred())
				err = alog.AddActivity(context.Background(), reference("base"), nil, "activity4", time.Time{}, getResource)
				Expect(err).NotTo(HaveOccurred())
				err = alog.AddActivity(context.Background(), reference("base"), nil, "activity5", time.Time{}, getResource)
				Expect(err).NotTo(HaveOccurred())

				Eventually(func(g Gomega) {
					activities, err := alog.Activities(resourceID("base"))
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(activities).To(ConsistOf(activitites("activity2", 0, "activity3", 0, "activity4", 0, "activity5", 0)))
				}).Should(Succeed())
			})
		})

		Describe("Activities", func() {
			It("combines multiple batches", func() {
				getResource = func(_ context.Context, ref *provider.Reference) (*provider.ResourceInfo, error) {
					return tree[ref.GetResourceId().GetOpaqueId()], nil
				}

				err := alog.AddActivity(context.Background(), reference("base"), nil, "activity1", time.Time{}, getResource)
				Expect(err).NotTo(HaveOccurred())
				err = alog.AddActivity(context.Background(), reference("base"), nil, "activity2", time.Time{}, getResource)
				Expect(err).NotTo(HaveOccurred())

				Eventually(func(g Gomega) {
					activities, err := alog.Activities(resourceID("base"))
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(activities).To(ConsistOf(activitites("activity1", 0, "activity2", 0)))
				}).Should(Succeed())

				err = alog.AddActivity(context.Background(), reference("base"), nil, "activity3", time.Time{}, getResource)
				Expect(err).NotTo(HaveOccurred())
				err = alog.AddActivity(context.Background(), reference("base"), nil, "activity4", time.Time{}, getResource)
				Expect(err).NotTo(HaveOccurred())

				Eventually(func(g Gomega) {
					activities, err := alog.Activities(resourceID("base"))
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(activities).To(ConsistOf(activitites("activity1", 0, "activity2", 0, "activity3", 0, "activity4", 0)))
				}).Should(Succeed())
			})
		})
	})
})

var _ = Describe("ConnectNatsKV", func() {
	var (
		db  string
		cfg config.Store
		js  nats.JetStreamContext
	)

	maxAge := func() time.Duration {
		info, err := js.StreamInfo("KV_" + db)
		Expect(err).ToNot(HaveOccurred())
		return info.Config.MaxAge
	}

	metadata := func() map[string]string {
		info, err := js.StreamInfo("KV_" + db)
		Expect(err).ToNot(HaveOccurred())
		return info.Config.Metadata
	}

	BeforeEach(func() {
		db = "activitylog-ttl-test-" + uuid.New().String()
		cfg = config.Store{
			Nodes:    []string{server.Addr().String()},
			Database: db,
		}

		conn, err := nats.Connect(server.Addr().String())
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(conn.Close)
		js, err = conn.JetStream()
		Expect(err).ToNot(HaveOccurred())
	})

	It("creates a new bucket without expiry by default", func() {
		_, _, err := command.ConnectNatsKV(cfg, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())
		Expect(maxAge()).To(Equal(time.Duration(0)))
	})

	It("applies the TTL to a new bucket", func() {
		cfg.TTL = time.Hour
		_, _, err := command.ConnectNatsKV(cfg, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())
		Expect(maxAge()).To(Equal(time.Hour))
	})

	It("updates the TTL of an existing bucket", func() {
		_, _, err := command.ConnectNatsKV(cfg, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())
		Expect(maxAge()).To(Equal(time.Duration(0)))

		cfg.TTL = time.Hour
		_, _, err = command.ConnectNatsKV(cfg, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())
		Expect(maxAge()).To(Equal(time.Hour))

		cfg.TTL = time.Second
		_, _, err = command.ConnectNatsKV(cfg, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())
		Expect(maxAge()).To(Equal(time.Second))

		cfg.TTL = 0
		_, _, err = command.ConnectNatsKV(cfg, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())
		Expect(maxAge()).To(Equal(time.Duration(0)))
	})

	It("falls back to no expiry for an invalid TTL on a new bucket", func() {
		for _, ttl := range []time.Duration{-time.Hour, 50 * time.Millisecond} {
			db = "activitylog-ttl-test-" + uuid.New().String()
			cfg.Database = db
			cfg.TTL = ttl
			_, _, err := command.ConnectNatsKV(cfg, log.NopLogger())
			Expect(err).ToNot(HaveOccurred())
			Expect(maxAge()).To(Equal(time.Duration(0)))
		}
	})

	It("falls back to no expiry for an invalid TTL on an existing bucket", func() {
		for _, ttl := range []time.Duration{-time.Hour, 50 * time.Millisecond} {
			db = "activitylog-ttl-test-" + uuid.New().String()
			cfg.Database = db
			cfg.TTL = time.Hour
			_, _, err := command.ConnectNatsKV(cfg, log.NopLogger())
			Expect(err).ToNot(HaveOccurred())
			Expect(maxAge()).To(Equal(time.Hour))

			cfg.TTL = ttl
			_, _, err = command.ConnectNatsKV(cfg, log.NopLogger())
			Expect(err).ToNot(HaveOccurred())
			Expect(maxAge()).To(Equal(time.Duration(0)))
		}
	})

	It("copies the version key to the stream metadata of an existing bucket", func() {
		kv, _, err := command.ConnectNatsKV(cfg, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())
		_, err = kv.PutString(activitylog.ActivityLogVersionKey, "1")
		Expect(err).ToNot(HaveOccurred())

		_, _, err = command.ConnectNatsKV(cfg, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())
		Expect(metadata()).To(HaveKeyWithValue(activitylog.ActivityLogVersionMetadataKey, "1"))
		Expect(maxAge()).To(Equal(time.Duration(0)))

		entry, err := kv.Get(activitylog.ActivityLogVersionKey)
		Expect(err).ToNot(HaveOccurred())
		Expect(string(entry.Value())).To(Equal("1"))
	})

	It("copies the version key to the stream metadata while applying a TTL", func() {
		kv, _, err := command.ConnectNatsKV(cfg, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())
		_, err = kv.PutString(activitylog.ActivityLogVersionKey, "1")
		Expect(err).ToNot(HaveOccurred())

		cfg.TTL = time.Hour
		_, _, err = command.ConnectNatsKV(cfg, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())
		Expect(metadata()).To(HaveKeyWithValue(activitylog.ActivityLogVersionMetadataKey, "1"))
		Expect(maxAge()).To(Equal(time.Hour))
	})

	It("keeps the version stream metadata when the version key is missing", func() {
		_, _, err := command.ConnectNatsKV(cfg, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())
		info, err := js.StreamInfo("KV_" + db)
		Expect(err).ToNot(HaveOccurred())
		streamCfg := info.Config
		streamCfg.Metadata = map[string]string{activitylog.ActivityLogVersionMetadataKey: "1"}
		_, err = js.UpdateStream(&streamCfg)
		Expect(err).ToNot(HaveOccurred())

		cfg.TTL = time.Hour
		_, _, err = command.ConnectNatsKV(cfg, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())
		Expect(metadata()).To(HaveKeyWithValue(activitylog.ActivityLogVersionMetadataKey, "1"))
		Expect(maxAge()).To(Equal(time.Hour))
	})

	It("does not set the version stream metadata when there is no version", func() {
		_, _, err := command.ConnectNatsKV(cfg, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())

		_, _, err = command.ConnectNatsKV(cfg, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())
		Expect(metadata()).ToNot(HaveKey(activitylog.ActivityLogVersionMetadataKey))
	})

	It("keeps the current settings when the stream update fails", func() {
		kv, _, err := command.ConnectNatsKV(cfg, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())
		// a version exceeding the stream metadata size limit makes the stream update fail
		_, err = kv.Put(activitylog.ActivityLogVersionKey, bytes.Repeat([]byte("1"), 200*1024))
		Expect(err).ToNot(HaveOccurred())

		// other packages can raise the global zerolog level above error
		globalLevel := zerolog.GlobalLevel()
		zerolog.SetGlobalLevel(zerolog.ErrorLevel)
		DeferCleanup(zerolog.SetGlobalLevel, globalLevel)

		var logs bytes.Buffer
		cfg.TTL = time.Hour
		kv, _, err = command.ConnectNatsKV(cfg, log.Logger{Logger: zerolog.New(&logs)})
		Expect(err).ToNot(HaveOccurred())
		Expect(kv).ToNot(BeNil())
		Expect(maxAge()).To(Equal(time.Duration(0)))
		Expect(metadata()).ToNot(HaveKey(activitylog.ActivityLogVersionMetadataKey))
		Expect(logs.String()).To(ContainSubstring(`"level":"error"`))
		Expect(logs.String()).To(ContainSubstring("could not update the stream config of the existing bucket"))
	})
})

var _ = Describe("migrations", func() {
	const legacyKey = "legacy-key"

	var (
		kv nats.KeyValue
		js nats.JetStreamContext
		db string
	)

	setStreamVersion := func(version string) {
		info, err := js.StreamInfo("KV_" + db)
		Expect(err).ToNot(HaveOccurred())
		streamCfg := info.Config
		streamCfg.Metadata = map[string]string{activitylog.ActivityLogVersionMetadataKey: version}
		_, err = js.UpdateStream(&streamCfg)
		Expect(err).ToNot(HaveOccurred())
	}

	BeforeEach(func() {
		var err error
		db = "activitylog-migration-test-" + uuid.New().String()
		kv, js, err = command.ConnectNatsKV(config.Store{
			Nodes:    []string{server.Addr().String()},
			Database: db,
		}, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())

		data, err := json.Marshal([]activitylog.RawActivity{{EventID: "activity", Depth: 0}})
		Expect(err).ToNot(HaveOccurred())
		envelope, err := json.Marshal(map[string]any{
			"key":      "resource",
			"data":     data,
			"metadata": map[string]any{},
		})
		Expect(err).ToNot(HaveOccurred())
		_, err = kv.Put(legacyKey, envelope)
		Expect(err).ToNot(HaveOccurred())
	})

	It("does not migrate when the stream metadata has the current version", func() {
		setStreamVersion("1")

		_, err := activitylog.New(kv, activitylog.JetStream(js), activitylog.Logger(log.NopLogger()))
		Expect(err).ToNot(HaveOccurred())

		_, err = kv.Get(legacyKey)
		Expect(err).ToNot(HaveOccurred())
		_, err = kv.Get(activitylog.ActivityLogVersionKey)
		Expect(err).To(MatchError(nats.ErrKeyNotFound))
	})

	It("does not migrate when only the version key has the current version", func() {
		_, err := kv.PutString(activitylog.ActivityLogVersionKey, "1")
		Expect(err).ToNot(HaveOccurred())

		_, err = activitylog.New(kv, activitylog.JetStream(js), activitylog.Logger(log.NopLogger()))
		Expect(err).ToNot(HaveOccurred())

		_, err = kv.Get(legacyKey)
		Expect(err).ToNot(HaveOccurred())
	})

	It("falls back to the version key when the stream info cannot be read", func() {
		_, err := kv.PutString(activitylog.ActivityLogVersionKey, "1")
		Expect(err).ToNot(HaveOccurred())

		// a JetStream context of a closed connection makes the stream info lookup fail
		conn, err := nats.Connect(server.Addr().String())
		Expect(err).ToNot(HaveOccurred())
		brokenJS, err := conn.JetStream()
		Expect(err).ToNot(HaveOccurred())
		conn.Close()

		// other packages can raise the global zerolog level above warn
		globalLevel := zerolog.GlobalLevel()
		zerolog.SetGlobalLevel(zerolog.WarnLevel)
		DeferCleanup(zerolog.SetGlobalLevel, globalLevel)

		var logs bytes.Buffer
		_, err = activitylog.New(kv, activitylog.JetStream(brokenJS), activitylog.Logger(log.Logger{Logger: zerolog.New(&logs)}))
		Expect(err).ToNot(HaveOccurred())

		_, err = kv.Get(legacyKey)
		Expect(err).ToNot(HaveOccurred())
		Expect(logs.String()).To(ContainSubstring(`"level":"warn"`))
		Expect(logs.String()).To(ContainSubstring("could not read the stream info"))
	})

	It("migrates when there is no version", func() {
		_, err := activitylog.New(kv, activitylog.JetStream(js), activitylog.Logger(log.NopLogger()))
		Expect(err).ToNot(HaveOccurred())

		_, err = kv.Get(legacyKey)
		Expect(err).To(MatchError(nats.ErrKeyNotFound))
		info, err := js.StreamInfo("KV_" + db)
		Expect(err).ToNot(HaveOccurred())
		Expect(info.Config.Metadata).To(HaveKeyWithValue(activitylog.ActivityLogVersionMetadataKey, "1"))
		_, err = kv.Get(activitylog.ActivityLogVersionKey)
		Expect(err).To(MatchError(nats.ErrKeyNotFound))
	})

	It("stores the version key when no JetStream context is configured", func() {
		_, err := activitylog.New(kv, activitylog.Logger(log.NopLogger()))
		Expect(err).ToNot(HaveOccurred())

		_, err = kv.Get(legacyKey)
		Expect(err).To(MatchError(nats.ErrKeyNotFound))
		entry, err := kv.Get(activitylog.ActivityLogVersionKey)
		Expect(err).ToNot(HaveOccurred())
		Expect(string(entry.Value())).To(Equal("1"))
	})

	It("does not migrate again after the migration stored the version in the stream metadata", func() {
		_, err := activitylog.New(kv, activitylog.JetStream(js), activitylog.Logger(log.NopLogger()))
		Expect(err).ToNot(HaveOccurred())

		_, err = kv.Put("second-legacy-key", []byte("not migrated"))
		Expect(err).ToNot(HaveOccurred())

		_, err = activitylog.New(kv, activitylog.JetStream(js), activitylog.Logger(log.NopLogger()))
		Expect(err).ToNot(HaveOccurred())

		entry, err := kv.Get("second-legacy-key")
		Expect(err).ToNot(HaveOccurred())
		Expect(string(entry.Value())).To(Equal("not migrated"))
	})

	It("does not migrate after the server expired the version key of a bucket upgraded to a TTL", func() {
		const ttl = 200 * time.Millisecond
		cfg := config.Store{
			Nodes:    []string{server.Addr().String()},
			Database: db,
			TTL:      ttl,
		}

		// other packages can raise the global zerolog level above info
		globalLevel := zerolog.GlobalLevel()
		zerolog.SetGlobalLevel(zerolog.InfoLevel)
		DeferCleanup(zerolog.SetGlobalLevel, globalLevel)

		// negative control: the captured logger sees the migration of a bucket without a version
		var controlLogs bytes.Buffer
		controlKV, _, err := command.ConnectNatsKV(config.Store{
			Nodes:    []string{server.Addr().String()},
			Database: "activitylog-migration-test-" + uuid.New().String(),
		}, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())
		_, err = activitylog.New(
			controlKV,
			activitylog.Logger(log.Logger{Logger: zerolog.New(&controlLogs)}),
		)
		Expect(err).ToNot(HaveOccurred())
		Expect(controlLogs.String()).To(ContainSubstring("Running migration to V1"))

		// the old bucket has no expiry and the legacy version key
		_, err = kv.PutString(activitylog.ActivityLogVersionKey, "1")
		Expect(err).ToNot(HaveOccurred())

		// restart 1: the TTL is applied and the version is copied to the stream metadata
		var firstLogs bytes.Buffer
		kv, js, err = command.ConnectNatsKV(cfg, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())
		info, err := js.StreamInfo("KV_" + db)
		Expect(err).ToNot(HaveOccurred())
		Expect(info.Config.MaxAge).To(Equal(ttl))
		Expect(info.Config.Metadata).To(HaveKeyWithValue(activitylog.ActivityLogVersionMetadataKey, "1"))

		_, err = activitylog.New(
			kv,
			activitylog.JetStream(js),
			activitylog.Logger(log.Logger{Logger: zerolog.New(&firstLogs)}),
		)
		Expect(err).ToNot(HaveOccurred())
		Expect(firstLogs.String()).ToNot(ContainSubstring("Running migration to V1"))

		// the server expires the legacy version key
		Eventually(func() error {
			_, err := kv.Get(activitylog.ActivityLogVersionKey)
			return err
		}, 10*time.Second, 100*time.Millisecond).Should(MatchError(nats.ErrKeyNotFound))

		// restart 2: the version is read from the stream metadata
		var secondLogs bytes.Buffer
		kv, js, err = command.ConnectNatsKV(cfg, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())
		_, err = activitylog.New(
			kv,
			activitylog.JetStream(js),
			activitylog.Logger(log.Logger{Logger: zerolog.New(&secondLogs)}),
		)
		Expect(err).ToNot(HaveOccurred())
		Expect(secondLogs.String()).ToNot(ContainSubstring("Running migration to V1"))

		info, err = js.StreamInfo("KV_" + db)
		Expect(err).ToNot(HaveOccurred())
		Expect(info.Config.MaxAge).To(Equal(ttl))
		Expect(info.Config.Metadata).To(HaveKeyWithValue(activitylog.ActivityLogVersionMetadataKey, "1"))
		_, err = kv.Get(activitylog.ActivityLogVersionKey)
		Expect(err).To(MatchError(nats.ErrKeyNotFound))
	})

	It("fails when the stream metadata has an unexpected version", func() {
		setStreamVersion("2")

		_, err := activitylog.New(kv, activitylog.JetStream(js), activitylog.Logger(log.NopLogger()))
		Expect(err).To(MatchError(ContainSubstring("unexpected activitylog version")))
	})
})

var _ = Describe("removing activities", func() {
	var (
		alog *activitylog.ActivityLog
		kv   nats.KeyValue
		js   nats.JetStreamContext
		rid  = &provider.ResourceId{StorageId: "storage-1", SpaceId: "space-1", OpaqueId: "item-1"}
		ts   = time.Unix(1700000000, 0).UTC()
	)

	store := func(r *provider.ResourceId, ids ...string) {
		acts := make([]activitylog.RawActivity, 0, len(ids))
		for _, id := range ids {
			acts = append(acts, activitylog.RawActivity{EventID: id, Timestamp: ts})
		}
		Expect(alog.StoreActivity(storagespace.FormatResourceID(r), acts)).To(Succeed())
	}

	eventIDs := func(r *provider.ResourceId) []string {
		acts, err := alog.Activities(r)
		Expect(err).ToNot(HaveOccurred())
		ids := make([]string, 0, len(acts))
		for _, act := range acts {
			ids = append(ids, act.EventID)
		}
		return ids
	}

	keys := func() []string {
		k, err := kv.Keys()
		if errors.Is(err, nats.ErrNoKeysFound) {
			return nil
		}
		Expect(err).ToNot(HaveOccurred())
		return k
	}

	batchKeys := func(r *provider.ResourceId) []string {
		prefix := base32.StdEncoding.EncodeToString([]byte(storagespace.FormatResourceID(r))) + "."
		var res []string
		for _, k := range keys() {
			if strings.HasPrefix(k, prefix) {
				res = append(res, k)
			}
		}
		return res
	}

	expectValidKeys := func() {
		for _, k := range keys() {
			Expect(k).ToNot(ContainSubstring("$"))
			Expect(k).ToNot(ContainSubstring("!"))
			if k == activitylog.ActivityLogVersionKey {
				continue
			}
			e, err := kv.Get(k)
			Expect(err).ToNot(HaveOccurred())
			var acts []activitylog.RawActivity
			Expect(msgpack.Unmarshal(e.Value(), &acts)).To(Succeed(), k)
			Expect(strings.SplitN(k, ".", 3)[1]).To(Equal(strconv.Itoa(len(acts))), k)
		}
	}

	BeforeEach(func() {
		var err error
		kv, js, err = command.ConnectNatsKV(config.Store{
			Nodes:    []string{server.Addr().String()},
			Database: "activitylog-test-" + uuid.New().String(),
		}, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())

		alog, err = activitylog.New(kv, activitylog.JetStream(js), activitylog.MaxActivities(100), activitylog.WriteBufferDuration(0))
		Expect(err).ToNot(HaveOccurred())
	})

	Describe("RemoveActivities", func() {
		It("removes activities from a single batch", func() {
			store(rid, "e1", "e2", "e3")
			Expect(alog.RemoveActivities(rid, map[string]struct{}{"e2": {}})).To(Succeed())
			Expect(eventIDs(rid)).To(Equal([]string{"e1", "e3"}))
			Expect(batchKeys(rid)).To(HaveLen(1))
			expectValidKeys()
		})

		It("removes activities across multiple batches", func() {
			store(rid, "e1", "e2")
			store(rid, "e3", "e4")
			store(rid, "e5")
			Expect(alog.RemoveActivities(rid, map[string]struct{}{"e1": {}, "e3": {}, "e4": {}})).To(Succeed())
			// a rewritten batch is appended to the stream, so only the set of activities is stable
			Expect(eventIDs(rid)).To(ConsistOf("e2", "e5"))
			Expect(batchKeys(rid)).To(HaveLen(2))
			expectValidKeys()
		})

		It("deletes batch keys when all their activities are removed", func() {
			store(rid, "e1", "e2")
			store(rid, "e3")
			Expect(alog.RemoveActivities(rid, map[string]struct{}{"e1": {}, "e2": {}, "e3": {}})).To(Succeed())
			Expect(eventIDs(rid)).To(BeEmpty())
			Expect(batchKeys(rid)).To(BeEmpty())
		})

		It("does not rewrite batches when no event id matches", func() {
			store(rid, "e1", "e2")
			before := batchKeys(rid)
			e, err := kv.Get(before[0])
			Expect(err).ToNot(HaveOccurred())

			Expect(alog.RemoveActivities(rid, map[string]struct{}{"unknown": {}})).To(Succeed())
			Expect(alog.RemoveActivities(rid, map[string]struct{}{})).To(Succeed())
			Expect(batchKeys(rid)).To(Equal(before))
			e2, err := kv.Get(before[0])
			Expect(err).ToNot(HaveOccurred())
			Expect(e2.Revision()).To(Equal(e.Revision()))
			Expect(eventIDs(rid)).To(Equal([]string{"e1", "e2"}))
		})

		It("succeeds for a resource without activities", func() {
			Expect(alog.RemoveActivities(rid, map[string]struct{}{"e1": {}})).To(Succeed())
			Expect(batchKeys(rid)).To(BeEmpty())
		})

		It("requires a resource id", func() {
			Expect(alog.RemoveActivities(nil, map[string]struct{}{"e1": {}})).ToNot(Succeed())
		})
	})

	Describe("failing store operations", func() {
		var (
			faulty      *faultyKV
			errInjected = errors.New("injected failure")
		)

		BeforeEach(func() {
			faulty = &faultyKV{KeyValue: kv}
			var err error
			alog, err = activitylog.New(faulty, activitylog.JetStream(js), activitylog.MaxActivities(5), activitylog.WriteBufferDuration(0))
			Expect(err).ToNot(HaveOccurred())
		})

		// seed stores the batches [u] and [expired, a, b] and returns the key of the second one
		seed := func() string {
			store(rid, "u")
			first := batchKeys(rid)
			store(rid, "expired", "a", "b")
			for _, k := range batchKeys(rid) {
				if k != first[0] {
					return k
				}
			}
			Fail("second batch not found")
			return ""
		}
		expired := map[string]struct{}{"expired": {}}

		It("rolls back the rewritten batch when the old one cannot be deleted", func() {
			oldKey := seed()
			before := batchKeys(rid)
			faulty.delete = func(key string) error {
				if key == oldKey {
					return errInjected
				}
				return kv.Delete(key)
			}

			Expect(alog.RemoveActivities(rid, expired)).To(MatchError(errInjected))
			Expect(batchKeys(rid)).To(ConsistOf(before))

			// without the rollback the duplicate would push "u" out of the 5 allowed activities
			store(rid, "v")
			Expect(eventIDs(rid)).To(ConsistOf("u", "expired", "a", "b", "v"))

			faulty.delete = nil
			Expect(alog.RemoveActivities(rid, expired)).To(Succeed())
			Expect(eventIDs(rid)).To(ConsistOf("u", "a", "b", "v"))
			expectValidKeys()
		})

		It("succeeds when the old batch is gone despite a delete error", func() {
			oldKey := seed()
			faulty.delete = func(key string) error {
				Expect(kv.Delete(key)).To(Succeed())
				if key == oldKey {
					return errInjected
				}
				return nil
			}

			Expect(alog.RemoveActivities(rid, expired)).To(Succeed())
			Expect(eventIDs(rid)).To(ConsistOf("u", "a", "b"))
			expectValidKeys()
		})

		It("reports both errors when the rollback fails too", func() {
			seed()
			errRollback := errors.New("injected rollback failure")
			calls := 0
			faulty.delete = func(string) error {
				calls++
				if calls == 1 {
					return errInjected
				}
				return errRollback
			}

			err := alog.RemoveActivities(rid, expired)
			Expect(err).To(MatchError(errInjected))
			Expect(err).To(MatchError(errRollback))
		})

		It("keeps the rewritten batch when the old one cannot be checked", func() {
			seed()
			errGet := errors.New("injected get failure")
			faulty.delete = func(string) error { return errInjected }
			faulty.get = func(string) error { return errGet }

			err := alog.RemoveActivities(rid, expired)
			Expect(err).To(MatchError(errInjected))
			Expect(err).To(MatchError(errGet))
			Expect(batchKeys(rid)).To(HaveLen(3))
		})

		for name, breakStore := range map[string]func(){
			"the old batch cannot be checked": func() {
				faulty.get = func(string) error { return errInjected }
				faulty.delete = func(string) error { return errInjected }
			},
			"the rollback fails": func() {
				faulty.delete = func(string) error { return errInjected }
			},
		} {
			It("does not evict history because of the duplicate left when "+name, func() {
				seed()
				breakStore()
				Expect(alog.RemoveActivities(rid, expired)).To(MatchError(errInjected))
				Expect(batchKeys(rid)).To(HaveLen(3))

				// as long as the duplicate cannot be removed, nothing is evicted
				faulty.get = nil
				store(rid, "v")
				Expect(batchKeys(rid)).To(HaveLen(4))

				faulty.delete = nil
				store(rid, "w")
				Expect(eventIDs(rid)).To(ConsistOf("u", "a", "b", "v", "w"))
				expectValidKeys()
			})
		}

		It("keeps unrelated batches which share a timestamp", func() {
			prefix := base32.StdEncoding.EncodeToString([]byte(storagespace.FormatResourceID(rid)))
			for _, ids := range [][]string{{"first"}, {"second", "third"}} {
				acts := make([]activitylog.RawActivity, 0, len(ids))
				for _, id := range ids {
					acts = append(acts, activitylog.RawActivity{EventID: id, Timestamp: ts})
				}
				b, err := msgpack.Marshal(acts)
				Expect(err).ToNot(HaveOccurred())
				_, err = kv.Put(prefix+"."+strconv.Itoa(len(ids))+".1700000000000000000", b)
				Expect(err).ToNot(HaveOccurred())
			}

			store(rid, "trigger")
			Expect(eventIDs(rid)).To(ConsistOf("first", "second", "third", "trigger"))
		})

		It("removes the rewritten batch when the put reports an error", func() {
			seed()
			before := batchKeys(rid)
			faulty.put = func(key string, value []byte) error {
				_, err := kv.Put(key, value)
				Expect(err).ToNot(HaveOccurred())
				return errInjected
			}

			Expect(alog.RemoveActivities(rid, expired)).To(MatchError(errInjected))
			Expect(batchKeys(rid)).To(ConsistOf(before))
		})

		remove := map[string]func() error{
			"RemoveResource":   func() error { return alog.RemoveResource(rid) },
			"RemoveActivities": func() error { return alog.RemoveActivities(rid, expired) },
		}
		for name, call := range remove {
			It(name+" fails when the watcher times out", func() {
				seed()
				before := batchKeys(rid)
				faulty.watchErr = nats.ErrKeyWatcherTimeout

				Expect(call()).To(MatchError(nats.ErrKeyWatcherTimeout))
				Expect(batchKeys(rid)).To(ConsistOf(before))
			})

			It(name+" fails when the watcher closes early", func() {
				seed()
				before := batchKeys(rid)
				faulty.watchClosed = true

				Expect(call()).To(MatchError(ContainSubstring("watcher closed")))
				Expect(batchKeys(rid)).To(ConsistOf(before))
			})
		}
	})

	Describe("RemoveResource", func() {
		It("removes batches with a corrupted payload", func() {
			key := base32.StdEncoding.EncodeToString([]byte(storagespace.FormatResourceID(rid))) + ".1.1700000000000000000"
			_, err := kv.Put(key, []byte{0xc1})
			Expect(err).ToNot(HaveOccurred())

			Expect(alog.RemoveResource(rid)).To(Succeed())
			Expect(batchKeys(rid)).To(BeEmpty())
		})

		It("removes all batches of the resource and keeps other resources", func() {
			other := &provider.ResourceId{StorageId: "storage-1", SpaceId: "space-1", OpaqueId: "item-2"}
			store(rid, "e1", "e2")
			store(rid, "e3")
			store(other, "o1")

			Expect(alog.RemoveResource(rid)).To(Succeed())
			Expect(eventIDs(rid)).To(BeEmpty())
			Expect(batchKeys(rid)).To(BeEmpty())
			Expect(eventIDs(other)).To(Equal([]string{"o1"}))
			expectValidKeys()
		})

		It("is idempotent", func() {
			store(rid, "e1")
			Expect(alog.RemoveResource(rid)).To(Succeed())
			Expect(alog.RemoveResource(rid)).To(Succeed())
			Expect(eventIDs(rid)).To(BeEmpty())
		})

		It("requires a resource id", func() {
			Expect(alog.RemoveResource(nil)).ToNot(Succeed())
		})
	})
})

// faultyKV wraps a KeyValue store and injects failures.
type faultyKV struct {
	nats.KeyValue

	// put, delete and get replace the respective operation if set, a nil error of get passes through
	put    func(key string, value []byte) error
	delete func(key string) error
	get    func(key string) error

	watchErr    error
	watchClosed bool
}

func (f *faultyKV) Put(key string, value []byte) (uint64, error) {
	if f.put != nil {
		return 0, f.put(key, value)
	}
	return f.KeyValue.Put(key, value)
}

func (f *faultyKV) Delete(key string, opts ...nats.DeleteOpt) error {
	if f.delete != nil {
		return f.delete(key)
	}
	return f.KeyValue.Delete(key, opts...)
}

func (f *faultyKV) Get(key string) (nats.KeyValueEntry, error) {
	if f.get != nil {
		if err := f.get(key); err != nil {
			return nil, err
		}
	}
	return f.KeyValue.Get(key)
}

func (f *faultyKV) Watch(keys string, opts ...nats.WatchOpt) (nats.KeyWatcher, error) {
	w, err := f.KeyValue.Watch(keys, opts...)
	if err != nil || (f.watchErr == nil && !f.watchClosed) {
		return w, err
	}
	return &faultyWatcher{KeyWatcher: w, err: f.watchErr, closed: f.watchClosed}, nil
}

type faultyWatcher struct {
	nats.KeyWatcher

	err    error
	closed bool
}

func (w *faultyWatcher) Updates() <-chan nats.KeyValueEntry {
	if w.closed {
		ch := make(chan nats.KeyValueEntry)
		close(ch)
		return ch
	}
	return w.KeyWatcher.Updates()
}

func (w *faultyWatcher) Error() <-chan error {
	ch := make(chan error, 1)
	ch <- w.err
	return ch
}

func activitites(acts ...any) []activitylog.RawActivity {
	var activities []activitylog.RawActivity
	act := activitylog.RawActivity{}
	for _, a := range acts {
		switch v := a.(type) {
		case string:
			act.EventID = v
		case int:
			act.Depth = v
			activities = append(activities, act)
		}
	}
	return activities
}

func resourceID(id string) *provider.ResourceId {
	return &provider.ResourceId{
		StorageId: "storageid",
		OpaqueId:  id,
		SpaceId:   "spaceid",
	}
}

func reference(id string) *provider.Reference {
	return &provider.Reference{ResourceId: resourceID(id)}
}

func resourceInfo(id, parentID string) *provider.ResourceInfo {
	return &provider.ResourceInfo{
		Id:       resourceID(id),
		ParentId: resourceID(parentID),
		Space: &provider.StorageSpace{
			Root: resourceID("spaceid"),
		},
	}
}
