package parser

import (
	"os"
	"testing"

	"github.com/opencloud-eu/opencloud/services/ocm/pkg/config/defaults"
	"github.com/stretchr/testify/require"
)

func TestParseHTTPSigConfig(t *testing.T) {
	t.Setenv("OC_CONFIG_DIR", t.TempDir())
	t.Setenv("OC_SERVICE_ACCOUNT_ID", "test-id")
	t.Setenv("OC_SERVICE_ACCOUNT_SECRET", "test-secret")
	for _, name := range []string{"OCM_HTTP_SIG_ENABLED", "OCM_HTTP_SIG_MODE"} {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}

	for _, tc := range []struct {
		name, enabled, mode, wantError string
		setEmptyMode                   bool
	}{
		{name: "default"},
		{name: "explicitly empty mode", setEmptyMode: true},
		{name: "permissive enabled", enabled: "true", mode: "permissive"},
		{name: "strict enabled", enabled: "true", mode: "strict"},
		{
			name: "strict while disabled", enabled: "false", mode: "strict",
			wantError: "OCM_HTTP_SIG_MODE=strict requires OCM_HTTP_SIG_ENABLED=true",
		},
		{
			name: "unknown mode", enabled: "true", mode: "unknown",
			wantError: "invalid OCM_HTTP_SIG_MODE",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.enabled != "" {
				t.Setenv("OCM_HTTP_SIG_ENABLED", tc.enabled)
			}
			if tc.mode != "" || tc.setEmptyMode {
				t.Setenv("OCM_HTTP_SIG_MODE", tc.mode)
			}
			cfg := defaults.DefaultConfig()
			err := ParseConfig(cfg)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.enabled == "true", cfg.HTTPSigEnabled)
			mode := tc.mode
			if mode == "" {
				mode = "permissive"
			}
			require.Equal(t, mode, cfg.HTTPSigMode)
		})
	}
}
