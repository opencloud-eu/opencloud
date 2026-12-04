package command

import (
	"testing"

	"github.com/rs/zerolog"
	"github.com/spf13/cobra"

	"github.com/opencloud-eu/opencloud/pkg/config"
	"github.com/opencloud-eu/opencloud/pkg/shared"
)

func TestLoggerLevel(t *testing.T) {
	tests := []struct {
		name       string
		configured string
		args       []string
		want       zerolog.Level
		wantErr    bool
	}{
		{name: "defaults to info", want: zerolog.InfoLevel},
		{name: "takes the configured level", configured: "warn", want: zerolog.WarnLevel},
		{name: "the flag wins over the configured level", configured: "warn", args: []string{"--log-level", "debug"}, want: zerolog.DebugLevel},
		{name: "ignores the case", args: []string{"--log-level", "TRACE"}, want: zerolog.TraceLevel},
		{name: "rejects an unknown level", args: []string{"--log-level", "verbose"}, wantErr: true},
		{name: "rejects an unknown configured level", configured: "loud", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer zerolog.SetGlobalLevel(zerolog.GlobalLevel())

			cmd := &cobra.Command{}
			addLogLevelFlag(cmd)
			if err := cmd.ParseFlags(tt.args); err != nil {
				t.Fatal(err)
			}
			cfg := &config.Config{Log: &shared.Log{Level: tt.configured}}

			l, err := logger(cmd, "test", cfg)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got a logger at level %v", l.GetLevel())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if l.GetLevel() != tt.want {
				t.Errorf("logger level = %v, want %v", l.GetLevel(), tt.want)
			}
			if zerolog.GlobalLevel() != tt.want {
				t.Errorf("global level = %v, want %v", zerolog.GlobalLevel(), tt.want)
			}
		})
	}
}

func TestLoggerWithoutFlag(t *testing.T) {
	defer zerolog.SetGlobalLevel(zerolog.GlobalLevel())

	// a command without the flag falls back to the configured level
	l, err := logger(&cobra.Command{}, "test", &config.Config{Log: &shared.Log{Level: "error"}})
	if err != nil {
		t.Fatal(err)
	}
	if l.GetLevel() != zerolog.ErrorLevel {
		t.Errorf("logger level = %v, want %v", l.GetLevel(), zerolog.ErrorLevel)
	}
}
