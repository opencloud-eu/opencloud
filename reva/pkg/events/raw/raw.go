package raw

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"time"

	"github.com/cenkalti/backoff"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/pkg/errors"
	"github.com/rs/zerolog"
)

// Config is the configuration needed for a NATS event stream
type Config struct {
	Endpoint             string        `mapstructure:"address"`          // Endpoint of the nats server
	Cluster              string        `mapstructure:"clusterID"`        // CluserID of the nats cluster
	TLSInsecure          bool          `mapstructure:"tls-insecure"`     // Whether to verify TLS certificates
	TLSRootCACertificate string        `mapstructure:"tls-root-ca-cert"` // The root CA certificate used to validate the TLS certificate
	EnableTLS            bool          `mapstructure:"enable-tls"`       // Enable TLS
	AuthUsername         string        `mapstructure:"username"`         // Username for authentication
	AuthPassword         string        `mapstructure:"password"`         // Password for authentication
	MaxAckPending        int           `mapstructure:"max-ack-pending"`  // Maximum number of unacknowledged messages
	AckWait              time.Duration `mapstructure:"ack-wait"`         // Time to wait for an ack
}

type RawEvent struct {
	Timestamp time.Time
	Metadata  map[string]string
	ID        string
	Topic     string
	Payload   []byte

	msg jetstream.Msg
}

type Event struct {
	events.Event

	msg jetstream.Msg
}

func (re *Event) Ack() error {
	if re.msg == nil {
		return errors.New("cannot ack event without message")
	}
	return re.msg.Ack()
}

func (re *Event) Nak() error {
	if re.msg == nil {
		return errors.New("cannot nack event without message")
	}
	return re.msg.Nak()
}

// NakWithDelay negatively acknowledges the event, the server redelivers it after the delay
func (re *Event) NakWithDelay(delay time.Duration) error {
	if re.msg == nil {
		return errors.New("cannot nack event without message")
	}
	return re.msg.NakWithDelay(delay)
}

// NumDelivered returns how many times the server has delivered the event, the first delivery counts as 1
func (re *Event) NumDelivered() (uint64, error) {
	if re.msg == nil {
		return 0, errors.New("cannot get delivery count of event without message")
	}
	md, err := re.msg.Metadata()
	if err != nil {
		return 0, err
	}
	return md.NumDelivered, nil
}

func (re *Event) Term() error {
	if re.msg == nil {
		return errors.New("cannot terminate event without message")
	}
	return re.msg.Term()
}

func (re *Event) InProgress() error {
	if re.msg == nil {
		return errors.New("cannot mark event as in progress without message")
	}
	return re.msg.InProgress()
}

type Stream interface {
	Consume(group string, evs ...events.Unmarshaller) (<-chan Event, error)
	JetStream() jetstream.Stream
}

type RawStream struct {
	js jetstream.Stream

	c Config
}

func JetStream(ctx context.Context, name string, cfg Config) (jetstream.JetStream, error) {
	var js jetstream.JetStream

	connect := func() error {
		var tlsConf *tls.Config
		if cfg.EnableTLS {
			var rootCAPool *x509.CertPool
			if cfg.TLSRootCACertificate != "" {
				rootCrtFile, err := os.Open(cfg.TLSRootCACertificate)
				if err != nil {
					return err
				}

				rootCAPool, err = newCertPoolFromPEM(rootCrtFile)
				if err != nil {
					return err
				}
				cfg.TLSInsecure = false
			}

			tlsConf = &tls.Config{
				MinVersion:         tls.VersionTLS12,
				InsecureSkipVerify: cfg.TLSInsecure,
				RootCAs:            rootCAPool,
			}
		}

		nopts := nats.GetDefaultOptions()
		nopts.Name = name
		if tlsConf != nil {
			nopts.Secure = true
			nopts.TLSConfig = tlsConf
		}

		if len(cfg.Endpoint) > 0 {
			nopts.Servers = []string{cfg.Endpoint}
		}

		if cfg.AuthUsername != "" && cfg.AuthPassword != "" {
			nopts.User = cfg.AuthUsername
			nopts.Password = cfg.AuthPassword
		}

		conn, err := nopts.Connect()
		if err != nil {
			return err
		}

		js, err = jetstream.New(conn)
		return err
	}

	err := backoff.Retry(connect, backoff.NewExponentialBackOff())
	if err != nil {
		return nil, errors.Wrap(err, "could not connect to nats jetstream")
	}
	return js, nil
}

func FromConfig(ctx context.Context, name string, cfg Config) (Stream, error) {
	jsConn, err := JetStream(ctx, name, cfg)
	if err != nil {
		return nil, err
	}

	js, err := jsConn.Stream(ctx, events.MainQueueName)
	if err != nil {
		return nil, err
	}

	return &RawStream{
		js: js,
		c:  cfg,
	}, nil
}

func (s *RawStream) Consume(group string, evs ...events.Unmarshaller) (<-chan Event, error) {
	c, err := s.consumeRaw(group)
	if err != nil {
		return nil, err
	}

	registeredEvents := map[string]events.Unmarshaller{}
	for _, e := range evs {
		typ := reflect.TypeOf(e)
		registeredEvents[typ.String()] = e
	}

	outchan := make(chan Event)
	go func() {
		for {
			e := <-c
			eventType := e.Metadata[events.MetadatakeyEventType]
			ev, ok := registeredEvents[eventType]
			if !ok {
				_ = e.msg.Ack() // Discard. We are not interested in this event type
				continue
			}

			event, err := ev.Unmarshal(e.Payload)
			if err != nil {
				continue
			}

			outchan <- Event{
				Event: events.Event{
					Type:        eventType,
					ID:          e.Metadata[events.MetadatakeyEventID],
					TraceParent: e.Metadata[events.MetadatakeyTraceParent],
					InitiatorID: e.Metadata[events.MetadatakeyInitiatorID],
					Event:       event,
				},
				msg: e.msg,
			}
		}
	}()
	return outchan, nil
}

func (s *RawStream) consumeRaw(group string) (<-chan RawEvent, error) {
	consumer, err := s.js.CreateOrUpdateConsumer(context.Background(), jetstream.ConsumerConfig{
		Durable:       group,
		DeliverPolicy: jetstream.DeliverNewPolicy,
		AckPolicy:     jetstream.AckExplicitPolicy, // Require manual acknowledgment
		MaxAckPending: s.c.MaxAckPending,           // Maximum number of unacknowledged messages
		AckWait:       s.c.AckWait,                 // Time to wait for an ack
	})
	if err != nil {
		return nil, err
	}

	channel := make(chan RawEvent)
	callback := func(msg jetstream.Msg) {
		var rawEvent RawEvent
		if err := json.Unmarshal(msg.Data(), &rawEvent); err != nil {
			fmt.Printf("error unmarshalling event: %v\n", err)
			return
		}
		rawEvent.msg = msg
		channel <- rawEvent
	}
	_, err = consumer.Consume(callback)
	if err != nil {
		return nil, err
	}

	return channel, nil
}

// retryDelay is the time after which the server delivers an event again that Process failed to handle
const retryDelay = 30 * time.Second

// Process hands the events to handle until ch is closed. It acknowledges an event only once it is
// handled: if handle fails, or the process stops, the server delivers the event again.
func Process(ch <-chan Event, log *zerolog.Logger, handle func(ctx context.Context, ev events.Event) error) {
	for ev := range ch {
		var err error
		if herr := handle(ev.GetTraceContext(context.Background()), ev.Event); herr != nil {
			log.Error().Err(herr).Str("event", ev.Type).Str("id", ev.ID).Dur("delay", retryDelay).Msg("error handling an event, retrying later")
			err = ev.NakWithDelay(retryDelay)
		} else {
			err = ev.Ack()
		}
		if err != nil {
			log.Error().Err(err).Str("event", ev.Type).Str("id", ev.ID).Msg("error acknowledging an event")
		}
	}
}

func (s *RawStream) JetStream() jetstream.Stream {
	return s.js
}
