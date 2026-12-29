package command

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	ocinit "github.com/opencloud-eu/opencloud/opencloud/pkg/init"
	"github.com/opencloud-eu/opencloud/opencloud/pkg/register"
	"github.com/opencloud-eu/opencloud/pkg/config"
	"github.com/opencloud-eu/opencloud/pkg/config/defaults"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// InitCommand is the entrypoint for the init command
func InitCommand(_ *config.Config) *cobra.Command {
	initCmd := &cobra.Command{
		Use:   "init",
		Short: "initialise an OpenCloud config",
		Long: `Create the configuration file opencloud.yaml in the config path, with newly
generated IDs, passwords and secrets.

If the file already exists, the command fails unless one of these flags is set:
  --diff             keep the existing file and write its difference to a new
                     config, which reuses the existing IDs, passwords and
                     secrets, to opencloud.config.patch
  --force-overwrite  back up the existing file as opencloud.yaml.<time>.backup
                     and replace it with a new one

--force-overwrite takes nothing over from the existing file. Among others, these
values change:
  - the passwords of the internal service users (idm, idp and reva)
  - the user ID of the admin, and the admin password unless it is set again with
    --admin-password
  - the service account, the JWT secret and the other secrets and API keys that
    the services share

Only the configuration is replaced, not the data of an instance that has already
been started. The built-in IDM stores the passwords of the service users and the
ID and password of the admin in its database on the first start and does not
update them from the configuration afterwards. With the new configuration the
services can't connect to the IDM, so logins fail, also with the new admin
password. Use --force-overwrite only before the first start or when the data is
discarded as well. To undo it, restore the backup and restart OpenCloud.`,
		GroupID: CommandGroupServer,
		RunE: func(cmd *cobra.Command, args []string) error {
			insecureFlag := viper.GetString("insecure")
			insecure := false
			if insecureFlag == "ask" {
				answer := strings.ToLower(stringPrompt("Do you want to configure OpenCloud with certificate checking disabled?\n This is not recommended for public instances! [yes | no = default]"))
				if answer == "yes" || answer == "y" {
					insecure = true
				}
			} else if insecureFlag == strings.ToLower("true") || insecureFlag == strings.ToLower("yes") || insecureFlag == strings.ToLower("y") {
				insecure = true
			}
			forceOverwriteFlag := viper.GetBool("force-overwrite")
			diffFlag, _ := cmd.Flags().GetBool("diff")
			quietFlag, _ := cmd.Flags().GetBool("quiet")
			configPathFlag := viper.GetString("config-path")
			adminPasswordFlag := viper.GetString("admin-password")
			err := ocinit.CreateConfig(insecure, forceOverwriteFlag, diffFlag, configPathFlag, adminPasswordFlag, quietFlag)
			if err != nil {
				return fmt.Errorf("could not create config: %w", err)
			}
			return nil
		},
	}
	initCmd.Flags().String("insecure", "ask", "Allow insecure OpenCloud config")
	_ = viper.BindEnv("insecure", "OC_INSECURE")
	_ = viper.BindPFlag("insecure", initCmd.Flags().Lookup("insecure"))

	initCmd.Flags().BoolP("diff", "d", false, "Show the difference between the current config and the new one")
	initCmd.Flags().BoolP("quiet", "q", false, "Work quietly. Surpresses and non-error message")

	initCmd.Flags().BoolP("force-overwrite", "f", false, "Force overwrite existing config file")
	_ = viper.BindEnv("force-overwrite", "OC_FORCE_CONFIG_OVERWRITE")
	_ = viper.BindPFlag("force-overwrite", initCmd.Flags().Lookup("force-overwrite"))

	initCmd.Flags().String("config-path", defaults.BaseConfigPath(), "Config path for the OpenCloud runtime")
	_ = viper.BindEnv("config-path", "OC_CONFIG_DIR")
	_ = viper.BindEnv("config-path", "OC_BASE_DATA_PATH")
	_ = viper.BindPFlag("config-path", initCmd.Flags().Lookup("config-path"))

	initCmd.Flags().String("admin-password", "", "Set admin password instead of using a random generated one")
	_ = viper.BindEnv("admin-password", "ADMIN_PASSWORD")
	_ = viper.BindEnv("admin-password", "IDM_ADMIN_PASSWORD")
	_ = viper.BindPFlag("admin-password", initCmd.Flags().Lookup("admin-password"))
	return initCmd
}

func init() {
	register.AddCommand(InitCommand)
}

func stringPrompt(label string) string {
	input := ""
	reader := bufio.NewReader(os.Stdin)
	for {
		_, _ = fmt.Fprint(os.Stderr, label+" ")
		input, _ = reader.ReadString('\n')
		if input != "" {
			break
		}
	}
	return strings.TrimSpace(input)
}
