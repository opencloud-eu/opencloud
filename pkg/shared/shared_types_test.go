package shared_test

import (
	"errors"
	"os"
	"testing"

	"github.com/opencloud-eu/opencloud/pkg/config/envdecode"
	"github.com/opencloud-eu/opencloud/pkg/shared"
)

func TestGRPCClientTLSInsecureFromEnv(t *testing.T) {
	const unset = "<unset>"
	tests := []struct {
		name          string
		ocInsecure    string
		grpcClientTLS string
		want          bool
	}{
		{name: "OC_INSECURE=true", ocInsecure: "true", grpcClientTLS: unset, want: true},
		{name: "OC_INSECURE=1", ocInsecure: "1", grpcClientTLS: unset, want: true},
		{name: "OC_INSECURE=false", ocInsecure: "false", grpcClientTLS: unset, want: false},
		{name: "nothing set", ocInsecure: unset, grpcClientTLS: unset, want: false},
		// the dedicated variable allows the mode without OC_INSECURE, which
		// would switch off the certificate checks of other clients as well
		{name: "OC_GRPC_CLIENT_TLS_INSECURE=true", ocInsecure: unset, grpcClientTLS: "true", want: true},
		{name: "OC_GRPC_CLIENT_TLS_INSECURE=false", ocInsecure: unset, grpcClientTLS: "false", want: false},
		// the more specific variable wins, as for the other OC_INSECURE aliases
		{name: "OC_INSECURE=true, OC_GRPC_CLIENT_TLS_INSECURE=false", ocInsecure: "true", grpcClientTLS: "false", want: false},
		{name: "OC_INSECURE=false, OC_GRPC_CLIENT_TLS_INSECURE=true", ocInsecure: "false", grpcClientTLS: "true", want: true},
	}

	setenv := func(t *testing.T, key, value string) {
		t.Helper()
		t.Setenv(key, value)
		if value == unset {
			if err := os.Unsetenv(key); err != nil {
				t.Fatalf("unsetting %s: %v", key, err)
			}
		}
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setenv(t, "OC_INSECURE", tt.ocInsecure)
			setenv(t, "OC_GRPC_CLIENT_TLS_INSECURE", tt.grpcClientTLS)

			cfg := shared.GRPCClientTLS{}
			// Decode reports an error when no variable is set at all
			if err := envdecode.Decode(&cfg); err != nil && !errors.Is(err, envdecode.ErrNoTargetFieldsAreSet) {
				t.Fatalf("decoding the environment: %v", err)
			}
			if cfg.Insecure != tt.want {
				t.Errorf("expected Insecure to be %v, got %v", tt.want, cfg.Insecure)
			}
		})
	}
}
