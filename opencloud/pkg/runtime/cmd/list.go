package cmd

import (
	"fmt"
	"net"
	"net/rpc"

	"github.com/opencloud-eu/opencloud/opencloud/pkg/runtime/config"
	"github.com/spf13/cobra"
)

// List running service.
func List(cfg *config.Config) *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"r"},
		Short:   "List running services",
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := rpc.DialHTTP("tcp", net.JoinHostPort(cfg.Hostname, cfg.Port))
			if err != nil {
				return fmt.Errorf("dialing: %w", err)
			}

			var arg1 string

			if err := client.Call("Service.List", struct{}{}, &arg1); err != nil {
				return err
			}

			fmt.Println(arg1)
			return nil
		},
	}
}
