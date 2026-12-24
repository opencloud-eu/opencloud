// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package parser_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/pkg/shared"
	"github.com/opencloud-eu/opencloud/services/sharing/pkg/config/defaults"
	"github.com/opencloud-eu/opencloud/services/sharing/pkg/config/parser"
)

func TestParseConfigGRPCClientTLS(t *testing.T) {
	common := shared.GRPCClientTLS{Mode: "on", CACert: "/common.pem", Insecure: true}

	tests := map[string]struct {
		file string
		env  map[string]string
		want shared.GRPCClientTLS
	}{
		"common config": {
			want: common,
		},
		"own section wins over the common config": {
			file: "grpc_client_tls: {mode: insecure, insecure: false}",
			want: shared.GRPCClientTLS{Mode: "insecure"},
		},
		"reva.tls wins over the common config": {
			file: "reva: {tls: {mode: insecure, cacert: /reva.pem}}",
			want: shared.GRPCClientTLS{Mode: "insecure", CACert: "/reva.pem", Insecure: true},
		},
		"values missing in reva.tls come from the common config": {
			file: "reva: {tls: {mode: insecure}}",
			want: shared.GRPCClientTLS{Mode: "insecure", CACert: "/common.pem", Insecure: true},
		},
		"own section wins over reva.tls": {
			file: "{grpc_client_tls: {mode: on}, reva: {tls: {mode: insecure, cacert: /reva.pem}}}",
			want: shared.GRPCClientTLS{Mode: "on"},
		},
		"environment wins over everything": {
			file: "grpc_client_tls: {mode: insecure, cacert: /own.pem}",
			env:  map[string]string{"OC_GRPC_CLIENT_TLS_MODE": "off", "OC_GRPC_CLIENT_TLS_CACERT": "/env.pem"},
			want: shared.GRPCClientTLS{Mode: "off", CACert: "/env.pem"},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("OC_CONFIG_DIR", dir)
			t.Setenv("OC_JWT_SECRET", "secret")
			t.Setenv("OC_SERVICE_ACCOUNT_ID", "id")
			t.Setenv("OC_SERVICE_ACCOUNT_SECRET", "secret")
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			require.NoError(t, os.WriteFile(filepath.Join(dir, "sharing.yaml"), []byte(tt.file), 0o600))

			// a copy, ParseConfig writes the values of the environment into it
			common := common
			cfg := defaults.DefaultConfig()
			cfg.Commons = &shared.Commons{GRPCClientTLS: &common}
			require.NoError(t, parser.ParseConfig(cfg))

			require.Equal(t, &tt.want, cfg.GRPCClientTLS)
		})
	}
}
