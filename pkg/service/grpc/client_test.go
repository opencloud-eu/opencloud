package grpc

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/pkg/registry"
	"github.com/opencloud-eu/opencloud/pkg/shared"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go-micro.dev/v4/client"
)

func TestMain(m *testing.M) {
	// NewClient looks up the service registry; use the in-memory one so that
	// the tests don't need a running NATS server.
	registry.GetRegistry(registry.Inmemory())
	// go-micro's logger sets zerolog's global level to 'error'; log.NewLogger
	// resets it when a service starts, the tests have to do the same to see
	// the warnings of their own loggers.
	zerolog.SetGlobalLevel(zerolog.TraceLevel)
	os.Exit(m.Run())
}

// setInsecureEnv sets OC_INSECURE for the duration of the test, or unsets it
// when unset is true. The original value is restored afterwards.
func setInsecureEnv(t *testing.T, value string, unset bool) {
	t.Helper()
	t.Setenv("OC_INSECURE", value)
	if unset {
		if err := os.Unsetenv("OC_INSECURE"); err != nil {
			t.Fatalf("unsetting OC_INSECURE: %v", err)
		}
	}
}

// warningLogger returns a logger that writes into the returned buffer.
func warningLogger(t *testing.T) (log.Logger, *bytes.Buffer) {
	t.Helper()

	buf := &bytes.Buffer{}
	return log.Logger{Logger: zerolog.New(buf)}, buf
}

// assertInsecureModeWarned checks that the insecure TLS mode still works when
// it isn't allowed explicitly, and that a warning announces that it won't.
func assertInsecureModeWarned(t *testing.T, c client.Client, err error, logged string) {
	t.Helper()
	assertClientCreated(t, c, err)

	if !strings.Contains(logged, `"level":"warn"`) {
		t.Fatalf("expected a warning for TLS mode 'insecure', got %q", logged)
	}
	// the permission can be given through the environment or the config file,
	// so the warning has to name both
	for _, setting := range []string{"OC_GRPC_CLIENT_TLS_INSECURE", "grpc_client_tls.insecure"} {
		if !strings.Contains(logged, setting) {
			t.Errorf("expected the warning to name %s, got %q", setting, logged)
		}
	}
}

func assertNothingLogged(t *testing.T, logged string) {
	t.Helper()
	if logged != "" {
		t.Errorf("expected nothing to be logged, got %q", logged)
	}
}

func assertClientCreated(t *testing.T, c client.Client, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if c == nil {
		t.Fatal("expected a client, got nil")
	}
}

func TestNewClientInsecureTLSMode(t *testing.T) {
	tests := []struct {
		name       string
		opts       []ClientOption
		ocInsecure string
		unsetEnv   bool
		wantWarn   bool
	}{
		{
			name:     "insecure allowed",
			opts:     []ClientOption{WithTLSInsecure(true)},
			unsetEnv: true,
			wantWarn: false,
		},
		{
			name:     "insecure not allowed",
			opts:     []ClientOption{WithTLSInsecure(false)},
			unsetEnv: true,
			wantWarn: true,
		},
		{
			name:     "insecure option not given",
			unsetEnv: true,
			wantWarn: true,
		},
		{
			// the environment is applied through the configuration,
			// NewClient itself must only look at the option
			name:       "insecure not allowed, OC_INSECURE set in the environment",
			opts:       []ClientOption{WithTLSInsecure(false)},
			ocInsecure: "true",
			wantWarn:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setInsecureEnv(t, tt.ocInsecure, tt.unsetEnv)
			logger, logged := warningLogger(t)

			opts := append([]ClientOption{WithTLSMode("insecure"), WithLogger(logger)}, tt.opts...)
			c, err := NewClient(opts...)

			if tt.wantWarn {
				assertInsecureModeWarned(t, c, err, logged.String())
				return
			}
			assertClientCreated(t, c, err)
			assertNothingLogged(t, logged.String())
		})
	}
}

func TestNewClientInsecureTLSModeWithoutLogger(t *testing.T) {
	setInsecureEnv(t, "", true)

	// the logger is optional, the mode has to keep working without one
	c, err := NewClient(WithTLSMode("insecure"))
	assertClientCreated(t, c, err)
}

func TestNewClientOtherTLSModesIgnoreInsecure(t *testing.T) {
	for _, mode := range []string{"", "off", "on"} {
		t.Run("mode "+mode, func(t *testing.T) {
			setInsecureEnv(t, "", true)
			logger, logged := warningLogger(t)

			c, err := NewClient(WithTLSMode(mode), WithTLSInsecure(false), WithLogger(logger))
			assertClientCreated(t, c, err)
			assertNothingLogged(t, logged.String())
		})
	}
}

func TestGetClientOptionsInsecure(t *testing.T) {
	t.Run("insecure allowed in the configuration", func(t *testing.T) {
		setInsecureEnv(t, "", true)
		logger, logged := warningLogger(t)

		opts := append(GetClientOptions(&shared.GRPCClientTLS{Mode: "insecure", Insecure: true}), WithLogger(logger))
		c, err := NewClient(opts...)
		assertClientCreated(t, c, err)
		assertNothingLogged(t, logged.String())
	})

	t.Run("insecure not allowed in the configuration", func(t *testing.T) {
		setInsecureEnv(t, "", true)
		logger, logged := warningLogger(t)

		opts := append(GetClientOptions(&shared.GRPCClientTLS{Mode: "insecure"}), WithLogger(logger))
		c, err := NewClient(opts...)
		assertInsecureModeWarned(t, c, err, logged.String())
	})
}

func TestWithDefaultCallOptionsAppliesGivenCallOptionsToDefaults(t *testing.T) {
	var applied int
	fake := client.CallOption(func(_ *client.CallOptions) {
		applied++
	})

	opt := withDefaultCallOptions(fake, fake)
	var opts client.Options
	opt(&opts)

	assert.Equal(t, 2, applied)
}

// TestNewClientKeepaliveDialOptions ensures that keepalive params configured via
// WithKeepaliveParams end up in the client's *default* CallOptions.Context, and only then. That
// context is where the go-micro grpc plugin looks up the dial options on every dial (see
// grpcClient.getGrpcDialOptions in github.com/go-micro/plugins/v4/client/grpc, which reads
// g.opts.CallOptions.Context and ignores per-call CallOptions). Without them a black-holed peer
// would hang the caller for as long as it allows instead of being detected by the keepalive ping.
//
// The dial options themselves cannot be asserted on: the plugin stores them under an unexported
// context key, so a non-nil context is as close as this package can get from the outside.
func TestNewClientKeepaliveDialOptions(t *testing.T) {
	// the plugin needs a registry to construct a client, and an in-memory one keeps the test
	// from reaching out to a nats-js-kv that isn't there
	t.Setenv("MICRO_REGISTRY", "memory")
	// an empty address is treated like an unset one by pkg/registry
	t.Setenv("MICRO_REGISTRY_ADDRESS", "")

	tests := map[string]struct {
		opts           []ClientOption
		wantContextSet bool
	}{
		"keepalive configured": {
			opts: []ClientOption{
				WithKeepaliveParams(&shared.GRPCClientOptions{GRPCClientKeepaliveTime: 30 * time.Second}),
			},
			wantContextSet: true,
		},
		"no keepalive option leaves grpc's own dial defaults untouched": {
			wantContextSet: false,
		},
		"keepalive option without a configured time leaves grpc's own dial defaults untouched": {
			opts:           []ClientOption{WithKeepaliveParams(&shared.GRPCClientOptions{})},
			wantContextSet: false,
		},
		"keepalive option without any options leaves grpc's own dial defaults untouched": {
			opts:           []ClientOption{WithKeepaliveParams(nil)},
			wantContextSet: false,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			c, err := NewClient(append(GetClientOptions(&shared.GRPCClientTLS{Mode: "off"}), tt.opts...)...)
			require.NoError(t, err)

			if tt.wantContextSet {
				assert.NotNil(t, c.Options().CallOptions.Context)
				return
			}
			assert.Nil(t, c.Options().CallOptions.Context)
		})
	}
}
