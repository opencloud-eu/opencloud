package cache

import (
	"errors"
	"fmt"

	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/webdav/pkg/thumbnail"
)

var ErrCacheMiss = errors.New("thumbnail cache miss")

// ThumbnailCache provides cached storage for generated thumbnails. A nil image
// records that a file has none.
type ThumbnailCache interface {
	Get(key string) (*thumbnail.Image, error)
	Put(key string, img *thumbnail.Image) error
}

// NewThumbnailCache creates a cache instance based on the configured backend. A
// backend nobody can serve is an error, not a silently disabled cache.
func NewThumbnailCache(backend string, natscfg NatsCacheConfig, s3cfg *S3CacheConfig, logger log.Logger) (ThumbnailCache, error) {
	switch backend {
	case "none":
		return NoopCache{}, nil
	case "memory":
		return NewInMemoryCache(), nil
	// file was the default before the cache moved to NATS, and a deployment
	// that named it must not stop starting
	case "nats", "file":
		if len(natscfg.Nodes) == 0 || natscfg.Bucket == "" {
			return nil, errors.New("nats thumbnail cache needs nodes and a bucket")
		}
		return NewNatsCache(natscfg, logger)
	case "s3":
		if s3cfg == nil || !s3cfg.IsComplete() {
			return nil, errors.New("s3 thumbnail cache needs a bucket, a region and credentials")
		}
		return NewS3Cache(*s3cfg), nil
	default:
		return nil, fmt.Errorf("unknown thumbnail cache backend %q, expected none, memory, nats or s3", backend)
	}
}

// BuildS3CacheConfig creates an S3CacheConfig from raw config fields.
func BuildS3CacheConfig(bucket, region, endpoint, accessKey, secretKey string) *S3CacheConfig {
	cfg := &S3CacheConfig{
		Bucket:   bucket,
		Region:   region,
		Endpoint: endpoint,
		Secure:   true,
	}
	if accessKey != "" && secretKey != "" {
		cfg.Credentials = credentials.NewStaticV4(accessKey, secretKey, "")
	}
	return cfg
}
