package command

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/rs/zerolog"
	"github.com/spf13/cobra"

	"github.com/opencloud-eu/opencloud/opencloud/pkg/register"
	"github.com/opencloud-eu/opencloud/pkg/clihelper"
	"github.com/opencloud-eu/opencloud/pkg/config"
	oclog "github.com/opencloud-eu/opencloud/pkg/log"
)

// Execute is the entry point for the opencloud command.
func Execute() error {
	cfg := config.DefaultConfig()

	app := clihelper.DefaultApp(&cobra.Command{
		Use:   "opencloud",
		Short: "opencloud",
	})

	for _, commandFactory := range register.Commands {
		command := commandFactory(cfg)

		if command.GroupID != "" && !app.ContainsGroup(command.GroupID) {
			app.AddGroup(&cobra.Group{
				ID:    command.GroupID,
				Title: command.GroupID,
			})
		}

		app.AddCommand(command)
	}
	app.SetArgs(os.Args[1:])
	ctx, stop := signalContext()
	defer stop()
	return app.ExecuteContext(ctx)
}

// signalContext returns the context of a command, cancelled when one of stopSignals arrives.
func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), stopSignals(signal.Ignored(syscall.SIGHUP))...)
}

// stopSignals returns the signals that cancel the context of a command. SIGHUP is left out
// when it is ignored, e.g. under nohup: listening to it would undo that.
func stopSignals(hupIgnored bool) []os.Signal {
	signals := []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT}
	if !hupIgnored {
		signals = append(signals, syscall.SIGHUP)
	}
	return signals
}

// logLevelFlagName is the flag that sets the log level of a CLI command, see addLogLevelFlag.
const logLevelFlagName = "log-level"

// logLevels are the values the log level flag takes, in the order of the help text.
var logLevels = []string{"panic", "fatal", "error", "warn", "info", "debug", "trace"}

// addLogLevelFlag adds the --log-level flag to a CLI command that logs through logger.
func addLogLevelFlag(cmd *cobra.Command) {
	cmd.Flags().String(logLevelFlagName, "", "The log level: '"+strings.Join(logLevels, "', '")+"'. Defaults to 'info', whatever the configured log level (OC_LOG_LEVEL) is.")
}

// logger returns the logger of a CLI command, for the messages of the code it runs, e.g. the
// storage driver of posixfs scan. Its level comes from the --log-level flag of cmd (see
// addLogLevelFlag), else it is "info". The configured log level (OC_LOG_LEVEL) is meant for
// the server and doesn't apply: the commands report what they do at info level, which a
// server running at "warn" or "error" would hide. It also sets the global zerolog level to
// it, which caps the loggers that the code creates on its own.
func logger(cmd *cobra.Command, name string) (zerolog.Logger, error) {
	level := "info"
	if f := cmd.Flags().Lookup(logLevelFlagName); f != nil && f.Changed {
		level = f.Value.String()
	}
	level = strings.ToLower(level)
	if !slices.Contains(logLevels, level) {
		return zerolog.Logger{}, fmt.Errorf("invalid log level %q, valid levels are: %s", level, strings.Join(logLevels, ", "))
	}

	l := oclog.NewLogger(
		oclog.Name(name),
		oclog.Level(level),
		oclog.Pretty(true),
		oclog.Color(true)).Logger
	// NewLogger resets the global level to trace, so only set it now
	globalLevel, err := zerolog.ParseLevel(level)
	if err != nil {
		return zerolog.Logger{}, err
	}
	zerolog.SetGlobalLevel(globalLevel)
	return l, nil
}
