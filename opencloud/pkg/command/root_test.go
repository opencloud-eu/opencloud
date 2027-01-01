package command

import (
	"os"
	"slices"
	"syscall"
	"testing"

	"github.com/rs/zerolog"
	"github.com/spf13/cobra"
)

func TestLoggerLevel(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    zerolog.Level
		wantErr bool
	}{
		{name: "defaults to info", want: zerolog.InfoLevel},
		{name: "takes the flag", args: []string{"--log-level", "debug"}, want: zerolog.DebugLevel},
		{name: "ignores the case", args: []string{"--log-level", "TRACE"}, want: zerolog.TraceLevel},
		{name: "rejects an unknown level", args: []string{"--log-level", "verbose"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer zerolog.SetGlobalLevel(zerolog.GlobalLevel())

			cmd := &cobra.Command{}
			addLogLevelFlag(cmd)
			if err := cmd.ParseFlags(tt.args); err != nil {
				t.Fatal(err)
			}
			l, err := logger(cmd, "test")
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

func TestLoggerIgnoresTheConfiguredLevel(t *testing.T) {
	defer zerolog.SetGlobalLevel(zerolog.GlobalLevel())
	t.Setenv("OC_LOG_LEVEL", "error")

	// the commands report what they do at info level, even on a server that logs only errors
	cmd := &cobra.Command{}
	addLogLevelFlag(cmd)
	l, err := logger(cmd, "test")
	if err != nil {
		t.Fatal(err)
	}
	if l.GetLevel() != zerolog.InfoLevel {
		t.Errorf("logger level = %v, want %v", l.GetLevel(), zerolog.InfoLevel)
	}
}

func TestStopSignals(t *testing.T) {
	tests := []struct {
		name       string
		hupIgnored bool
		want       []os.Signal
	}{
		{name: "listens to SIGHUP", want: []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGHUP}},
		{name: "leaves out an ignored SIGHUP", hupIgnored: true, want: []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := stopSignals(tt.hupIgnored); !slices.Equal(got, tt.want) {
				t.Errorf("stopSignals(%v) = %v, want %v", tt.hupIgnored, got, tt.want)
			}
		})
	}
}
