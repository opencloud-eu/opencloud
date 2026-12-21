package command

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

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

// TestSignalContext sends real signals, so each case runs in a child process and the test
// process keeps its signal handling.
func TestSignalContext(t *testing.T) {
	if c := os.Getenv("TEST_SIGNAL_CONTEXT_CHILD"); c != "" {
		signalContextChild(c)
		return
	}
	tests := []struct {
		name  string
		nohup bool
		then  syscall.Signal // sent after SIGHUP, 0 for none
		want  string
	}{
		{name: "nohup ignores SIGHUP, SIGTERM cancels", nohup: true, then: syscall.SIGTERM, want: "terminated signal received"},
		{name: "nohup ignores SIGHUP, SIGINT cancels", nohup: true, then: syscall.SIGINT, want: "interrupt signal received"},
		{name: "SIGHUP cancels", want: "hangup signal received"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !tt.nohup && signal.Ignored(syscall.SIGHUP) {
				t.Skip("SIGHUP is ignored, e.g. under nohup")
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestSignalContext$")
			cmd.Env = append(os.Environ(), fmt.Sprintf("TEST_SIGNAL_CONTEXT_CHILD=%t %d", tt.nohup, int(tt.then)))
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "cause: "+tt.want+"\n") {
				t.Errorf("child: %v\n%s\nwant cause %q", err, out, tt.want)
			}
		})
	}
}

// signalContextChild ignores SIGHUP like nohup if asked, sends SIGHUP and then, if that did
// not cancel the context, the other signal to its own process, and prints why the context of
// signalContext was cancelled.
func signalContextChild(c string) {
	var nohup bool
	var then int
	if _, err := fmt.Sscanf(c, "%t %d", &nohup, &then); err != nil {
		fmt.Println(err)
		return
	}
	if nohup {
		signal.Ignore(syscall.SIGHUP)
	}
	ctx, stop := signalContext()
	defer stop()
	// listening to SIGHUP would undo the ignore
	if nohup && !signal.Ignored(syscall.SIGHUP) {
		fmt.Println("SIGHUP is no longer ignored")
		return
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		fmt.Println(err)
		return
	}
	// give SIGHUP time to cancel the context before the other signal could
	select {
	case <-ctx.Done():
	case <-time.After(100 * time.Millisecond):
		if then != 0 {
			if err := syscall.Kill(os.Getpid(), syscall.Signal(then)); err != nil {
				fmt.Println(err)
				return
			}
		}
	}
	select {
	case <-ctx.Done():
		fmt.Printf("cause: %v\n", context.Cause(ctx))
	case <-time.After(10 * time.Second):
		fmt.Println("context not cancelled")
	}
}
