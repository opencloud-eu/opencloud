package cache

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/webdav/pkg/thumbnail"
)

// startNats runs a JetStream server on the given port (-1 picks a free one) and
// stops it when the spec ends.
func startNats(port int) *server.Server {
	srv, err := server.NewServer(&server.Options{
		Host:      "127.0.0.1",
		Port:      port,
		JetStream: true,
		StoreDir:  GinkgoT().TempDir(),
		NoLog:     true,
		NoSigs:    true,
	})
	Expect(err).ToNot(HaveOccurred())
	go srv.Start()
	Expect(srv.ReadyForConnections(5 * time.Second)).To(BeTrue())
	DeferCleanup(srv.Shutdown)
	return srv
}

func freePort() int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	Expect(err).ToNot(HaveOccurred())
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// newNatsCache connects to the server and fails the spec when it cannot.
func newNatsCache(cfg NatsCacheConfig) *NatsCache {
	c, err := NewNatsCache(cfg, log.NopLogger())
	Expect(err).ToNot(HaveOccurred())
	return c
}

var _ = BeforeSuite(func() {
	// a connection closed at the end of a spec must not stop the test binary
	terminate = func() {}
})

func natsConfig(srv *server.Server) NatsCacheConfig {
	return NatsCacheConfig{Nodes: []string{srv.Addr().String()}, Bucket: "thumbnails"}
}

func objectStoreStatus(srv *server.Server, bucket string) jetstream.ObjectStoreStatus {
	conn, err := nats.Connect(srv.ClientURL())
	Expect(err).ToNot(HaveOccurred())
	defer conn.Close()
	js, err := jetstream.New(conn)
	Expect(err).ToNot(HaveOccurred())
	store, err := js.ObjectStore(context.Background(), bucket)
	Expect(err).ToNot(HaveOccurred())
	status, err := store.Status(context.Background())
	Expect(err).ToNot(HaveOccurred())
	return status
}

var _ = Describe("NatsCache", func() {
	var (
		srv   *server.Server
		cache *NatsCache
	)

	BeforeEach(func() {
		srv = startNats(-1)
		cache = newNatsCache(natsConfig(srv))
	})

	It("reports a key it does not have as a miss", func() {
		_, err := cache.Get("ab/cd/missing/128x128-fill")
		Expect(err).To(MatchError(ErrCacheMiss))
	})

	It("keeps the type of the image next to its bytes", func() {
		Expect(cache.Put("ab/cd/ef/128x128-fill", &thumbnail.Image{ContentType: "image/png", Data: []byte("png-bytes")})).To(Succeed())

		got, err := cache.Get("ab/cd/ef/128x128-fill")
		Expect(err).ToNot(HaveOccurred())
		Expect(got.ContentType).To(Equal("image/png"))
		Expect(got.Data).To(Equal([]byte("png-bytes")))
	})

	It("records that a file has no thumbnail", func() {
		Expect(cache.Put("ab/cd/ef/source-tika", nil)).To(Succeed())

		got, err := cache.Get("ab/cd/ef/source-tika")
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(BeNil())
	})

	It("replaces an entry", func() {
		Expect(cache.Put("k", &thumbnail.Image{ContentType: "image/jpeg", Data: []byte("old")})).To(Succeed())
		Expect(cache.Put("k", &thumbnail.Image{ContentType: "image/png", Data: []byte("new")})).To(Succeed())

		got, err := cache.Get("k")
		Expect(err).ToNot(HaveOccurred())
		Expect(got.ContentType).To(Equal("image/png"))
		Expect(got.Data).To(Equal([]byte("new")))
	})

	It("stores an image larger than one chunk", func() {
		data := bytes.Repeat([]byte("0123456789abcdef"), 300_000) // ~4.8 MB, many 128 KB chunks
		Expect(cache.Put("big", &thumbnail.Image{ContentType: "image/jpeg", Data: data})).To(Succeed())

		got, err := cache.Get("big")
		Expect(err).ToNot(HaveOccurred())
		Expect(got.Data).To(Equal(data))
	})

	It("shares entries between instances connected to the same NATS", func() {
		other := newNatsCache(natsConfig(srv))
		Expect(cache.Put("shared", &thumbnail.Image{ContentType: "image/gif", Data: []byte("gif")})).To(Succeed())

		got, err := other.Get("shared")
		Expect(err).ToNot(HaveOccurred())
		Expect(got.ContentType).To(Equal("image/gif"))
	})

	It("creates the bucket with the configured TTL and size", func() {
		cfg := natsConfig(srv)
		cfg.Bucket = "sized"
		cfg.TTL = 48 * time.Hour
		cfg.MaxBytes = 1 << 20
		c := newNatsCache(cfg)
		Expect(c.Put("k", &thumbnail.Image{ContentType: "image/png", Data: []byte("x")})).To(Succeed())

		status := objectStoreStatus(srv, "sized")
		Expect(status.TTL()).To(Equal(48 * time.Hour))
		Expect(status.Storage()).To(Equal(jetstream.FileStorage))
	})

	It("refuses new entries once the bucket is full and keeps the old ones", func() {
		cfg := natsConfig(srv)
		cfg.Bucket = "full"
		cfg.MaxBytes = 256 << 10
		c := newNatsCache(cfg)

		Expect(c.Put("first", &thumbnail.Image{ContentType: "image/png", Data: bytes.Repeat([]byte("a"), 100<<10)})).To(Succeed())

		var err error
		for i := 0; i < 10 && err == nil; i++ {
			err = c.Put(fmt.Sprintf("more-%d", i), &thumbnail.Image{ContentType: "image/png", Data: bytes.Repeat([]byte("b"), 100<<10)})
		}
		Expect(err).To(HaveOccurred(), "the object store discards new writes, it does not evict")

		got, err := c.Get("first")
		Expect(err).ToNot(HaveOccurred())
		Expect(got.Data).To(HaveLen(100 << 10))
	})

	It("drops an entry after its TTL", func() {
		cfg := natsConfig(srv)
		cfg.Bucket = "short"
		cfg.TTL = time.Second
		c := newNatsCache(cfg)
		Expect(c.Put("k", &thumbnail.Image{ContentType: "image/png", Data: []byte("x")})).To(Succeed())

		Eventually(func() error {
			_, err := c.Get("k")
			return err
		}, 5*time.Second, 200*time.Millisecond).Should(MatchError(ErrCacheMiss))
	})
})

var _ = Describe("NatsCache before NATS is up", func() {
	It("waits for NATS and works once it is reachable", func() {
		port := freePort()
		go func() {
			defer GinkgoRecover()
			time.Sleep(time.Second)
			startNats(port)
		}()

		c, err := NewNatsCache(NatsCacheConfig{Nodes: []string{fmt.Sprintf("127.0.0.1:%d", port)}, Bucket: "thumbnails"}, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())

		_, err = c.Get("k")
		Expect(err).To(MatchError(ErrCacheMiss))
		Expect(c.Put("k", &thumbnail.Image{ContentType: "image/png", Data: []byte("x")})).To(Succeed())
	})
})

var _ = Describe("NewThumbnailCache with nats", func() {
	var cfg NatsCacheConfig

	BeforeEach(func() {
		cfg = natsConfig(startNats(-1))
	})

	It("creates a NatsCache for 'nats'", func() {
		c, err := NewThumbnailCache("nats", cfg, nil, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())
		Expect(c).To(BeAssignableToTypeOf(&NatsCache{}))
	})

	It("reads the former 'file' backend as 'nats'", func() {
		c, err := NewThumbnailCache("file", cfg, nil, log.NopLogger())
		Expect(err).ToNot(HaveOccurred())
		Expect(c).To(BeAssignableToTypeOf(&NatsCache{}))
	})

	It("needs nodes and a bucket", func() {
		_, err := NewThumbnailCache("nats", NatsCacheConfig{Bucket: "thumbnails"}, nil, log.NopLogger())
		Expect(err).To(HaveOccurred())
		_, err = NewThumbnailCache("nats", NatsCacheConfig{Nodes: cfg.Nodes}, nil, log.NopLogger())
		Expect(err).To(HaveOccurred())
	})
})
