package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/opencloud-eu/opencloud/pkg/config/configlog"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/idm/pkg/config"
	"github.com/opencloud-eu/opencloud/services/idm/pkg/config/parser"

	"github.com/go-ldap/ldap/v3"
	"github.com/libregraph/idm/pkg/ldappassword"
	"github.com/libregraph/idm/pkg/ldbbolt"
	"github.com/libregraph/idm/server"
	"github.com/spf13/cobra"
	bolt "go.etcd.io/bbolt"
	"golang.org/x/term"
)

// ResetPassword is the entrypoint for the resetpassword command
func ResetPassword(cfg *config.Config) *cobra.Command {
	resetPasswordCmd := &cobra.Command{
		Use:   "resetpassword",
		Short: "Reset user password",
		PreRunE: func(cmd *cobra.Command, args []string) error {
			return configlog.ReturnError(parser.ParseConfig(cfg))
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			logger := log.Configure(cfg.Service.Name, cfg.Commons, cfg.LogLevel)
			ctx, cancel := context.WithCancel(cmd.Context())

			defer cancel()
			userNameFlag, _ := cmd.Flags().GetString("user-name")
			userTypeFlag, _ := cmd.Flags().GetString("user-type")
			dn, err := userDN(userNameFlag, userTypeFlag)
			if err != nil {
				return err
			}
			if err := resetPassword(ctx, logger, cfg, dn, getPassword); err != nil {
				return err
			}
			if userTypeFlag == userTypeService {
				printBindPasswordSettings(userNameFlag)
			}
			return nil
		},
	}
	resetPasswordCmd.Flags().StringP(
		"user-name",
		"u",
		"admin",
		"User name",
	)
	resetPasswordCmd.Flags().String(
		"user-type",
		userTypeUser,
		"Type of the account: 'user' for a regular user (ou=users), 'service' for a service user such as libregraph, idp or reva (ou=sysusers)",
	)

	return resetPasswordCmd
}

const (
	idmBaseDN       = "o=libregraph-idm"
	userTypeUser    = "user"
	userTypeService = "service"
)

// serviceUserBindPasswords lists, per service user, the settings that hold its password
var serviceUserBindPasswords = map[string][]string{
	"libregraph": {
		"graph.identity.ldap.bind_password (GRAPH_LDAP_BIND_PASSWORD)",
		"idm.service_user_passwords.idm_password (IDM_SVC_PASSWORD)",
	},
	"idp": {
		"idp.ldap.bind_password (IDP_LDAP_BIND_PASSWORD)",
		"idm.service_user_passwords.idp_password (IDM_IDPSVC_PASSWORD)",
	},
	"reva": {
		"users.drivers.ldap.bind_password (USERS_LDAP_BIND_PASSWORD)",
		"groups.drivers.ldap.bind_password (GROUPS_LDAP_BIND_PASSWORD)",
		"auth_basic.auth_providers.ldap.bind_password (AUTH_BASIC_LDAP_BIND_PASSWORD)",
		"idm.service_user_passwords.reva_password (IDM_REVASVC_PASSWORD)",
	},
}

func userDN(userName, userType string) (string, error) {
	var ou string
	switch userType {
	case userTypeUser:
		ou = "users"
	case userTypeService:
		ou = "sysusers"
	default:
		return "", fmt.Errorf("invalid user type '%s', must be '%s' or '%s'", userType, userTypeUser, userTypeService)
	}
	return fmt.Sprintf("uid=%s,ou=%s,%s", userName, ou, idmBaseDN), nil
}

// bindPasswordSettings returns the settings that hold the password of a service user, nil for an unknown one
func bindPasswordSettings(userName string) []string {
	// uid is case-insensitive in LDAP, so the reset accepts any case
	return serviceUserBindPasswords[strings.ToLower(userName)]
}

// printBindPasswordSettings names the settings to update, the services can't bind to idm until they have the new password
func printBindPasswordSettings(userName string) {
	settings := bindPasswordSettings(userName)
	if len(settings) == 0 {
		fmt.Println("Update the bind password of every service that binds as this user before starting OpenCloud again.")
		return
	}
	fmt.Println("Set the new password in these settings before starting OpenCloud again, the services can't connect to IDM otherwise:")
	for _, s := range settings {
		fmt.Printf("  %s\n", s)
	}
	fmt.Println("OC_LDAP_BIND_PASSWORD, if set, applies to every bind_password above whose service variable is not set.")
}

func resetPassword(_ context.Context, logger log.Logger, cfg *config.Config, userDN string, readPassword func() (string, error)) error {
	servercfg := server.Config{
		Logger:      log.LogrusWrap(logger.Logger),
		LDAPHandler: "boltdb",
		LDAPBaseDN:  idmBaseDN,

		BoltDBFile: cfg.IDM.DatabasePath,
	}

	fmt.Printf("Resetting password for user '%s'.\n", userDN)
	if _, err := os.Stat(servercfg.BoltDBFile); errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(os.Stderr, "IDM database does not exist.\n")
		return err
	}

	newPw, err := readPassword()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error reading password: %v\n", err)
		return err
	}

	bdb := &ldbbolt.LdbBolt{}

	opts := bolt.Options{
		Timeout: 1 * time.Millisecond,
	}
	if err := bdb.Configure(servercfg.Logger, servercfg.LDAPBaseDN, servercfg.BoltDBFile, &opts); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to open database: '%s'. Please stop any running OpenCloud idm instance, as this tool requires exclusive access to the database.\n", err)
		return err
	}
	defer bdb.Close()

	if err := bdb.Initialize(); err != nil {
		return err
	}

	// the database stores what it gets, hashing happens in the ldap server, which this tool bypasses
	hashedPw, err := ldappassword.Hash(newPw, "{ARGON2}")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to hash password: %v\n", err)
		return err
	}

	pwRequest := ldap.NewPasswordModifyRequest(userDN, "", hashedPw)
	if err := bdb.UpdatePassword(pwRequest); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to update user password: %v\n", err)
		return err
	}
	fmt.Printf("Password for user '%s' updated.\n", userDN)
	return nil
}

func getPassword() (string, error) {
	fmt.Print("Enter new password: ")
	bytePassword, err := term.ReadPassword(syscall.Stdin)
	if err != nil {
		return "", err
	}
	fmt.Println("")
	fmt.Print("Re-enter new password: ")
	bytePasswordVerify, err := term.ReadPassword(syscall.Stdin)
	if err != nil {
		return "", err
	}
	fmt.Println("")

	password := string(bytePassword)
	passwordVerify := string(bytePasswordVerify)

	if password != passwordVerify {
		return "", errors.New("Passwords do not match")
	}
	return password, nil
}
