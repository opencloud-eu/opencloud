package parser

import (
	"os"
	"testing"

	"github.com/opencloud-eu/opencloud/services/ocm/pkg/config/defaults"
	"github.com/stretchr/testify/require"
)

func TestParseNotificationConfig(t *testing.T) {
	t.Setenv("OC_CONFIG_DIR", t.TempDir())
	t.Setenv("OC_SERVICE_ACCOUNT_ID", "test-id")
	t.Setenv("OC_SERVICE_ACCOUNT_SECRET", "test-secret")
	for _, name := range []string{"OCM_OCMD_STANDARD_NOTIFICATIONS", "OCM_OCMD_NOTIFICATIONS_SIGNATURE_MODE"} {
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
			name: "strict without standard notifications", enabled: "false", mode: "strict",
			wantError: "OCM_OCMD_NOTIFICATIONS_SIGNATURE_MODE=strict requires OCM_OCMD_STANDARD_NOTIFICATIONS=true",
		},
		{
			name: "unknown mode", enabled: "true", mode: "unknown",
			wantError: "invalid OCM_OCMD_NOTIFICATIONS_SIGNATURE_MODE",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.enabled != "" {
				t.Setenv("OCM_OCMD_STANDARD_NOTIFICATIONS", tc.enabled)
			}
			if tc.mode != "" || tc.setEmptyMode {
				t.Setenv("OCM_OCMD_NOTIFICATIONS_SIGNATURE_MODE", tc.mode)
			}
			cfg := defaults.DefaultConfig()
			err := ParseConfig(cfg)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.enabled == "true", cfg.OCMD.StandardNotifications)
			mode := tc.mode
			if mode == "" {
				mode = "permissive"
			}
			require.Equal(t, mode, cfg.OCMD.NotificationsSignatureMode)
		})
	}
}
