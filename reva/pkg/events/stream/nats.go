package stream

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"os"
	"time"

	"github.com/cenkalti/backoff"
	"github.com/go-micro/plugins/v4/events/natsjs"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/events/raw"
	"github.com/opencloud-eu/opencloud/reva/pkg/logger"
)

const (
	mainQueueName   = "main-queue"
	mainQueueMaxAge = 7 * 24 * time.Hour
)

// NatsConfig is the configuration needed for a NATS event stream
type NatsConfig struct {
	Endpoint             string `mapstructure:"address"`          // Endpoint of the nats server
	Cluster              string `mapstructure:"clusterID"`        // CluserID of the nats cluster
	TLSInsecure          bool   `mapstructure:"tls-insecure"`     // Whether to verify TLS certificates
	TLSRootCACertificate string `mapstructure:"tls-root-ca-cert"` // The root CA certificate used to validate the TLS certificate
	EnableTLS            bool   `mapstructure:"enable-tls"`       // Enable TLS
	AuthUsername         string `mapstructure:"username"`         // Username for authentication
	AuthPassword         string `mapstructure:"password"`         // Password for authentication

}

// Raw returns the config for a raw stream, whose events are acknowledged by the consumer
func (cfg NatsConfig) Raw() raw.Config {
	return raw.Config{
		Endpoint:             cfg.Endpoint,
		Cluster:              cfg.Cluster,
		TLSInsecure:          cfg.TLSInsecure,
		TLSRootCACertificate: cfg.TLSRootCACertificate,
		EnableTLS:            cfg.EnableTLS,
		AuthUsername:         cfg.AuthUsername,
		AuthPassword:         cfg.AuthPassword,
	}
}

// NatsFromConfig returns a nats stream from the given config
func NatsFromConfig(connName string, disableDurability bool, cfg NatsConfig) (events.Stream, error) {
	var tlsConf *tls.Config
	if cfg.EnableTLS {
		var rootCAPool *x509.CertPool
		if cfg.TLSRootCACertificate != "" {
			rootCrtFile, err := os.Open(cfg.TLSRootCACertificate)
			if err != nil {
				return nil, err
			}

			rootCAPool, err = newCertPoolFromPEM(rootCrtFile)
			if err != nil {
				return nil, err
			}
			cfg.TLSInsecure = false
		}

		tlsConf = &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: cfg.TLSInsecure, //nolint:gosec
			RootCAs:            rootCAPool,
		}
	}

	opts := []natsjs.Option{
		natsjs.TLSConfig(tlsConf),
		natsjs.Address(cfg.Endpoint),
		natsjs.ClusterID(cfg.Cluster),
		natsjs.SynchronousPublish(true),
		natsjs.Name(connName),
		natsjs.Authenticate(cfg.AuthUsername, cfg.AuthPassword),
	}

	if disableDurability {
		opts = append(opts, natsjs.DisableDurableStreams())
	}

	s, err := Nats(opts...)
	if err != nil {
		return nil, err
	}

	// apply a MaxAge to the main queue to prevent it from filling up
	ctx := context.Background()
	jsConn, err := raw.JetStream(ctx, connName, cfg.Raw())
	if err != nil {
		return nil, err
	}
	if err := ensureMainQueueMaxAge(ctx, jsConn); err != nil {
		logger.New().Warn().Err(err).Str("stream", mainQueueName).Msg("could not apply max age to the main queue")
	}

	return s, nil
}

// ensureMainQueueMaxAge creates the main queue with a MaxAge or sets the MaxAge
// on an existing main queue that doesn't have one yet. All other settings of an
// existing stream, like the number of replicas, are left alone because a stream
// update replaces the whole config and would reset them to their defaults.
func ensureMainQueueMaxAge(ctx context.Context, js jetstream.JetStream) error {
	stream, err := js.Stream(ctx, mainQueueName)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		_, err = js.CreateStream(ctx, jetstream.StreamConfig{
			Name:   mainQueueName,
			MaxAge: mainQueueMaxAge,
		})
		if !errors.Is(err, jetstream.ErrStreamNameAlreadyInUse) {
			return err
		}
		// another service created it in the meantime
		stream, err = js.Stream(ctx, mainQueueName)
	}
	if err != nil {
		return err
	}

	cfg := stream.CachedInfo().Config
	if cfg.MaxAge != 0 {
		return nil
	}
	cfg.MaxAge = mainQueueMaxAge
	_, err = js.UpdateStream(ctx, cfg)
	return err
}

// nats returns a nats streaming client
// retries exponentially to connect to a nats server
func Nats(opts ...natsjs.Option) (events.Stream, error) {
	b := backoff.NewExponentialBackOff()
	var stream events.Stream
	o := func() error {
		n := b.NextBackOff()
		s, err := natsjs.NewStream(opts...)
		if err != nil && n > time.Second {
			logger.New().Error().Err(err).Msgf("can't connect to nats (jetstream) server, retrying in %s", n)
		}
		stream = s
		return err
	}

	err := backoff.Retry(o, b)
	return stream, err
}

// newCertPoolFromPEM reads certificates from io.Reader and returns a x509.CertPool
// containing those certificates.
func newCertPoolFromPEM(crts ...io.Reader) (*x509.CertPool, error) {
	certPool := x509.NewCertPool()

	var buf bytes.Buffer
	for _, c := range crts {
		if _, err := io.Copy(&buf, c); err != nil {
			return nil, err
		}
		if !certPool.AppendCertsFromPEM(buf.Bytes()) {
			return nil, errors.New("failed to append cert from PEM")
		}
		buf.Reset()
	}

	return certPool, nil
}
