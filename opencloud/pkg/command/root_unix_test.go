//go:build unix

package command

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"
)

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
