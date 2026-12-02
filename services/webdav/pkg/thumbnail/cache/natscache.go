package cache

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/cenkalti/backoff"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/opencloud-eu/opencloud/pkg/log"
	natspkg "github.com/opencloud-eu/opencloud/pkg/nats"
	"github.com/opencloud-eu/opencloud/services/webdav/pkg/thumbnail"
)

// contentTypeHeader carries the type of the image on the object, the way S3
// keeps it in the object's Content-Type.
const contentTypeHeader = "Content-Type"

// NatsCacheConfig holds the configuration for the NATS object store backend.
type NatsCacheConfig struct {
	Nodes                []string
	Bucket               string
	AuthUsername         string
	AuthPassword         string
	EnableTLS            bool
	TLSInsecure          bool
	TLSRootCACertificate string
	// TTL drops an entry this long after it was written. Zero keeps it.
	TTL time.Duration
	// MaxBytes bounds the bucket. The object store refuses a write once the
	// bucket is full instead of dropping old entries, so a full cache keeps
	// what it has and new thumbnails are made on every request until the TTL
	// frees room. Zero leaves the bound to the server.
	MaxBytes int64
}

// NatsCache stores thumbnails in a NATS JetStream object store. The bucket is
// shared by every webdav instance connected to the same NATS.
type NatsCache struct {
	store jetstream.ObjectStore
	// stream is the object store's own stream, its chunks are read from it
	// directly
	stream jetstream.Stream
}

// terminate shuts the process down once the NATS connection is closed for
// good. Tests replace it.
var terminate = func() {
	if p, err := os.FindProcess(os.Getpid()); err == nil {
		_ = p.Signal(syscall.SIGTERM)
	}
}

// NewNatsCache connects to NATS and opens the bucket, creating it when it is
// missing. It handles the connection the way reva's NATS key value caches do
// (pkg/storage/cache.NewNatsKeyValue): it retries with an exponential backoff
// until NATS is reachable, logs a lost and a regained connection once, and
// shuts the process down when the connection is closed for good.
func NewNatsCache(cfg NatsCacheConfig, logger log.Logger) (*NatsCache, error) {
	opts := []nats.Option{
		nats.Name("webdav-thumbnail-cache"),
		natspkg.Secure(cfg.EnableTLS, cfg.TLSInsecure, cfg.TLSRootCACertificate),
		nats.UserInfo(cfg.AuthUsername, cfg.AuthPassword),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			logger.Error().Err(err).Str("bucket", cfg.Bucket).Msg("Disconnected from NATS. Trying to reconnect...")
		}),
		nats.ReconnectHandler(func(nc *nats.Conn) {
			logger.Info().Str("bucket", cfg.Bucket).Msgf("Successfully reconnected to NATS at: %s", nc.ConnectedUrl())
		}),
		nats.ClosedHandler(func(_ *nats.Conn) {
			logger.Error().Str("bucket", cfg.Bucket).Msg("NATS connection closed permanently. Shutting down...")
			terminate()
		}),
	}

	var js jetstream.JetStream
	err := backoff.Retry(func() error {
		nc, err := nats.Connect(strings.Join(cfg.Nodes, ","), opts...)
		if err != nil {
			return err
		}
		js, err = jetstream.New(nc)
		return err
	}, backoff.NewExponentialBackOff())
	if err != nil {
		return nil, fmt.Errorf("connect to nats: %w", err)
	}

	c := &NatsCache{}
	err = backoff.Retry(func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		store, err := js.CreateOrUpdateObjectStore(ctx, jetstream.ObjectStoreConfig{
			Bucket:      cfg.Bucket,
			Description: "webdav thumbnail cache",
			TTL:         cfg.TTL,
			MaxBytes:    maxBytes(cfg.MaxBytes),
			Storage:     jetstream.FileStorage,
		})
		if err != nil {
			return err
		}
		stream, err := js.Stream(ctx, "OBJ_"+cfg.Bucket)
		if err != nil {
			return err
		}
		c.store, c.stream = store, stream
		return nil
	}, backoff.NewExponentialBackOff())
	if err != nil {
		return nil, fmt.Errorf("open thumbnail cache bucket %q: %w", cfg.Bucket, err)
	}

	return c, nil
}

// maxBytes maps "no bound" to the -1 JetStream expects.
func maxBytes(n int64) int64 {
	if n <= 0 {
		return -1
	}
	return n
}

func (c *NatsCache) Get(key string) (*thumbnail.Image, error) {
	ctx := context.Background()

	info, err := c.store.GetInfo(ctx, key)
	if err != nil {
		if errors.Is(err, jetstream.ErrObjectNotFound) {
			return nil, ErrCacheMiss
		}
		return nil, err
	}

	// an empty object records that the file has no thumbnail
	if info.Size == 0 {
		return nil, nil
	}

	data, err := readChunks(ctx, c.stream, info)
	if err != nil {
		if errors.Is(err, jetstream.ErrObjectNotFound) || errors.Is(err, jetstream.ErrMsgNotFound) {
			return nil, ErrCacheMiss
		}
		return nil, err
	}

	return &thumbnail.Image{ContentType: info.Headers.Get(contentTypeHeader), Data: data}, nil
}

// readChunks reads the chunks of an entry with direct gets, each one the next
// message on the entry's chunk subject. ObjectStore.Get creates a consumer for
// every read, which costs a few milliseconds; a direct get is one request. The
// chunk subject and the digest are the ones the object store spec (ADR-20)
// defines.
func readChunks(ctx context.Context, stream jetstream.Stream, info *jetstream.ObjectInfo) ([]byte, error) {
	subject := fmt.Sprintf("$O.%s.C.%s", info.Bucket, info.NUID)
	data := make([]byte, 0, info.Size)
	hash := sha256.New()

	var seq uint64
	for range info.Chunks {
		msg, err := stream.GetMsg(ctx, seq+1, jetstream.WithGetMsgSubject(subject))
		if err != nil {
			return nil, err
		}
		seq = msg.Sequence
		data = append(data, msg.Data...)
		hash.Write(msg.Data)
	}

	if uint64(len(data)) != info.Size || "SHA-256="+base64.URLEncoding.EncodeToString(hash.Sum(nil)) != info.Digest {
		return nil, errors.New("thumbnail cache entry does not match its digest")
	}

	return data, nil
}

func (c *NatsCache) Put(key string, img *thumbnail.Image) error {
	ctx := context.Background()

	meta := jetstream.ObjectMeta{Name: key}
	var data []byte
	if img != nil {
		data = img.Data
		meta.Headers = nats.Header{}
		meta.Headers.Set(contentTypeHeader, img.ContentType)
	}

	_, err := c.store.Put(ctx, meta, bytes.NewReader(data))
	return err
}
