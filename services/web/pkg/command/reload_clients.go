// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package command

import (
	"errors"
	"fmt"
	"time"

	"github.com/opencloud-eu/opencloud/reva/pkg/events/stream"
	"github.com/spf13/cobra"

	"github.com/opencloud-eu/opencloud/pkg/config/configlog"
	"github.com/opencloud-eu/opencloud/pkg/generators"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/web/pkg/clientreload"
	"github.com/opencloud-eu/opencloud/services/web/pkg/config"
	"github.com/opencloud-eu/opencloud/services/web/pkg/config/parser"
)

// ReloadClients tells all web clients to load the configuration again or to reload the page.
func ReloadClients(cfg *config.Config) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "reload-clients",
		Short: "Tell all web clients to load the configuration again or to reload the page",
		Long: `Tell all web clients to load the configuration again or to reload the page.

Only clients with an open sse connection get the message, i.e. logged in users. Other clients
check the configuration when they get the focus again and every few minutes.

Modes:
  config  the clients load config.json again and apply the changed options
  theme   the clients load theme.json again and apply it, e.g. after the theme
          files were changed on disk
  page    the clients ask the user to reload the page; with --force they reload
          after a countdown

Without --spread, WEB_CLIENT_RELOAD_CONFIG_SPREAD or WEB_CLIENT_RELOAD_PAGE_SPREAD
applies, with WEB_CLIENT_RELOAD_DYNAMIC_SPREAD computed from the open connections.`,
		PreRunE: func(cmd *cobra.Command, args []string) error {
			return configlog.ReturnError(parser.ParseConfig(cfg))
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			modeName, _ := cmd.Flags().GetString("mode")
			force, _ := cmd.Flags().GetBool("force")
			countdown, _ := cmd.Flags().GetDuration("countdown")
			spread, _ := cmd.Flags().GetDuration("spread")

			mode, err := clientreload.ParseMode(modeName)
			if err != nil {
				return err
			}
			if mode == clientreload.ModeAnnouncement {
				return errors.New("the announcement is sent to the clients when it is saved, use the mode 'config' to make the clients load it again")
			}
			if force && mode != clientreload.ModePage {
				return errors.New("--force can only be used with the mode 'page'")
			}
			if countdown < 0 || spread < 0 {
				return errors.New("--countdown and --spread must not be negative")
			}
			if countdown > clientreload.MaxCountdown {
				return fmt.Errorf("--countdown must not be longer than %s", clientreload.MaxCountdown)
			}
			if spread > clientreload.MaxSpread {
				return fmt.Errorf("--spread must not be longer than %s", clientreload.MaxSpread)
			}

			s, err := stream.NatsFromConfig(
				generators.GenerateConnectionName(cfg.Service.Name, generators.NTypeBus),
				false,
				stream.NatsConfig(cfg.Events),
			)
			if err != nil {
				return fmt.Errorf("could not connect to the event bus: %w", err)
			}

			ev := clientreload.Event{
				Mode:      mode,
				Force:     force,
				Countdown: int(countdown / time.Second),
			}
			if cmd.Flags().Changed("spread") {
				ev.Spread = clientreload.Seconds(spread)
			} else {
				logger := log.Configure(cfg.Service.Name, cfg.Commons, cfg.LogLevel)
				policy, closePolicy, err := clientreload.NewSpreadPolicy(cfg, logger)
				if err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "Could not count the open connections, using the fixed spread: %v\n", err)
				}
				defer closePolicy()
				result := policy.Spread(cmd.Context(), mode)
				ev.Spread = clientreload.Seconds(result.Spread)
				if result.Connections >= 0 {
					fmt.Fprintf(cmd.OutOrStdout(), "%d open connections, ", result.Connections)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "spread %s.\n", result.Spread)
			}
			if err := clientreload.NewStreamPublisher(s).Publish(cmd.Context(), ev); err != nil {
				return fmt.Errorf("could not send the event: %w", err)
			}

			fmt.Fprintf(cmd.OutOrStdout(), "Told the web clients to apply the mode %q.\n", mode)
			return nil
		},
	}

	cmd.Flags().String("mode", string(clientreload.ModeConfig), "What the clients do: 'config', 'theme' or 'page'.")
	cmd.Flags().Bool("force", false, "Reload the page after a countdown instead of asking the user. Only with --mode=page.")
	cmd.Flags().Duration("countdown", 0, "How long a forced reload waits, e.g. 60s. 0 uses the default of the client.")
	cmd.Flags().Duration("spread", 0, "The longest random delay before a client acts, so that not all clients act at the same moment, e.g. 2m. 0s makes them act at once. Without the flag, WEB_CLIENT_RELOAD_CONFIG_SPREAD or WEB_CLIENT_RELOAD_PAGE_SPREAD applies.")

	return cmd
}
