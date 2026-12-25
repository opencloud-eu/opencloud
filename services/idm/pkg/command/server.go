package command

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/opencloud-eu/opencloud/pkg/config/configlog"
	"github.com/opencloud-eu/opencloud/pkg/config/defaults"
	"github.com/opencloud-eu/opencloud/pkg/crypto"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/pkg/runner"
	"github.com/opencloud-eu/opencloud/services/idm"
	"github.com/opencloud-eu/opencloud/services/idm/pkg/config"
	"github.com/opencloud-eu/opencloud/services/idm/pkg/config/parser"
	"github.com/opencloud-eu/opencloud/services/idm/pkg/server/debug"

	"github.com/go-ldap/ldif"
	"github.com/libregraph/idm/pkg/ldappassword"
	"github.com/libregraph/idm/pkg/ldbbolt"
	"github.com/libregraph/idm/server"
	"github.com/spf13/cobra"
	bolt "go.etcd.io/bbolt"
)

// Server is the entrypoint for the server command.
func Server(cfg *config.Config) *cobra.Command {
	return &cobra.Command{
		Use:   "server",
		Short: fmt.Sprintf("start the %s service without runtime (unsupervised mode)", cfg.Service.Name),
		PreRunE: func(cmd *cobra.Command, args []string) error {
			return configlog.ReturnError(parser.ParseConfig(cfg))
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			var cancel context.CancelFunc
			if cfg.Context == nil {
				cfg.Context, cancel = signal.NotifyContext(context.Background(), runner.StopSignals...)
				defer cancel()
			}
			ctx := cfg.Context

			logger := log.Configure(cfg.Service.Name, cfg.Commons, cfg.LogLevel)

			gr := runner.NewGroup()
			{
				servercfg := server.Config{
					Logger:         log.LogrusWrap(logger.Logger),
					LDAPHandler:    "boltdb",
					LDAPListenAddr: cfg.IDM.LDAPAddr,
					LDAPBaseDN:     "o=libregraph-idm",
					LDAPAdminDN:    "uid=libregraph,ou=sysusers,o=libregraph-idm",

					BoltDBFile: cfg.IDM.DatabasePath,
				}

				if cfg.IDM.LDAPSAddr != "" {
					servercfg.LDAPSListenAddr = cfg.IDM.LDAPSAddr
					servercfg.TLSCertFile = cfg.IDM.Cert
					servercfg.TLSKeyFile = cfg.IDM.Key
				}

				if err := os.MkdirAll(path.Join(defaults.BaseDataPath(), "idm"), 0700); err != nil {
					return fmt.Errorf("could not create data directory for idm: %w", err)
				}

				if err := initDatabase(logger, cfg, servercfg); err != nil {
					return fmt.Errorf("could not initialize idm database: %w", err)
				}

				svc, err := server.NewServer(&servercfg)
				if err != nil {
					return err
				}

				// we need an additional context for the idm server in order to
				// cancel it anytime
				svcCtx, svcCancel := context.WithCancel(ctx)
				defer svcCancel()

				gr.Add(runner.New(cfg.Service.Name+".svc", func() error {
					return svc.Serve(svcCtx)
				}, func() {
					svcCancel()
				}))
			}

			{
				debugServer, err := debug.Server(
					debug.Logger(logger),
					debug.Context(ctx),
					debug.Config(cfg),
				)
				if err != nil {
					logger.Info().Err(err).Str("server", "debug").Msg("Failed to initialize server")
					return err
				}

				gr.Add(runner.NewGolangHttpServerRunner(cfg.Service.Name+".debug", debugServer))
			}

			grResults := gr.Run(ctx)

			// return the first non-nil error found in the results
			for _, grResult := range grResults {
				if grResult.RunnerError != nil {
					return grResult.RunnerError
				}
			}
			return nil
		},
	}
}

// bootstrapSuffix marks the temporary files that the database is bootstrapped in.
const bootstrapSuffix = ".bootstrap-"

// initDatabase bootstraps the IDM database unless it exists and holds entries.
func initDatabase(logger log.Logger, cfg *config.Config, srvcfg server.Config) error {
	// The IDM server hashes passwords with ldappassword.Argon2DefaultParams.
	ldappassword.Argon2DefaultParams = crypto.Argon2Params

	db, err := resolveSymlinks(srvcfg.BoltDBFile)
	if err != nil {
		return fmt.Errorf("could not resolve idm database path: %w", err)
	}
	srvcfg.BoltDBFile = db
	removeStaleBootstrapFiles(logger, db)

	if _, err := os.Stat(db); err == nil {
		blank, err := isBlankDatabase(db)
		if err != nil {
			return fmt.Errorf("could not read idm database: %w", err)
		}
		if !blank {
			return nil
		}
		// Earlier versions left a blank database behind when bootstrapping
		// failed. Keep it, but out of the way.
		broken := db + ".broken-" + time.Now().UTC().Format("20060102T150405Z")
		if err := os.Rename(db, broken); err != nil {
			return fmt.Errorf("could not move blank idm database aside: %w", err)
		}
		logger.Warn().Str("file", broken).Msg("Moved blank idm database aside")
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("could not stat idm database: %w", err)
	}

	logger.Debug().Msg("Bootstrapping IDM database")
	return bootstrapDatabase(logger, cfg, srvcfg)
}

// resolveSymlinks follows the symlinks at path, also to a target that does not
// exist yet.
func resolveSymlinks(path string) (string, error) {
	for range 40 {
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) || (err == nil && info.Mode()&os.ModeSymlink == 0) {
			return path, nil
		}
		if err != nil {
			return "", err
		}
		target, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}
		path = target
	}
	return "", fmt.Errorf("too many levels of symlinks: %s", path)
}

// removeStaleBootstrapFiles removes the temporary files that a process killed
// while bootstrapping leaves behind.
func removeStaleBootstrapFiles(logger log.Logger, db string) {
	dir, prefix := filepath.Dir(db), filepath.Base(db)+bootstrapSuffix
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		logger.Warn().Err(err).Str("dir", dir).Msg("could not look for stale idm bootstrap files")
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		f := filepath.Join(dir, e.Name())
		if err := os.Remove(f); err != nil {
			logger.Warn().Err(err).Str("file", f).Msg("could not remove stale idm bootstrap file")
		}
	}
}

// isBlankDatabase reports whether the bolt database at path holds no data.
func isBlankDatabase(path string) (bool, error) {
	if info, err := os.Stat(path); err != nil || info.Size() == 0 {
		return err == nil, err
	}
	// The file exists and is opened read-only, so the mode is not used.
	db, err := bolt.Open(path, 0, &bolt.Options{ReadOnly: true})
	if err != nil {
		return false, err
	}
	defer db.Close()

	blank := true
	err = db.View(func(tx *bolt.Tx) error {
		return tx.ForEach(func(_ []byte, b *bolt.Bucket) error {
			if k, _ := b.Cursor().First(); k != nil {
				blank = false
			}
			return nil
		})
	})
	return blank, err
}

// bootstrapDatabase bootstraps the database in a temporary file next to it and
// moves that into place only once bootstrapping has completed, so that the
// database never exists incomplete, also when the process dies.
func bootstrapDatabase(logger log.Logger, cfg *config.Config, srvcfg server.Config) error {
	db := srvcfg.BoltDBFile
	f, err := os.CreateTemp(filepath.Dir(db), filepath.Base(db)+bootstrapSuffix+"*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	// Also on a panic. After a link the temporary file is a second name only.
	defer func() { _ = os.Remove(tmp) }()
	if err := f.Close(); err != nil {
		return err
	}

	srvcfg.BoltDBFile = tmp
	if err := bootstrap(logger, cfg, srvcfg); err != nil {
		return err
	}

	err = os.Link(tmp, db)
	if err == nil || errors.Is(err, os.ErrExist) {
		return err
	}
	// The file system does not support hard links.
	return os.Rename(tmp, db)
}

func bootstrap(logger log.Logger, cfg *config.Config, srvcfg server.Config) error {
	// Hash password if the config does not supply a hash already
	var err error

	type svcUser struct {
		Name     string
		Password string
		ID       string
		Issuer   string
	}

	serviceUsers := []svcUser{
		{
			Name:     "libregraph",
			Password: cfg.ServiceUserPasswords.Idm,
		},
		{
			Name:     "idp",
			Password: cfg.ServiceUserPasswords.Idp,
		},
		{
			Name:     "reva",
			Password: cfg.ServiceUserPasswords.Reva,
		},
	}

	if cfg.AdminUserID != "" {
		serviceUsers = append(serviceUsers, svcUser{
			Name:     "admin",
			Password: cfg.ServiceUserPasswords.OCAdmin,
			ID:       cfg.AdminUserID,
			Issuer:   cfg.DemoUsersIssuerUrl,
		})
	}

	bdb := &ldbbolt.LdbBolt{}

	if err := bdb.Configure(srvcfg.Logger, srvcfg.LDAPBaseDN, srvcfg.BoltDBFile, nil); err != nil {
		return err
	}
	defer bdb.Close()

	if err := bdb.Initialize(); err != nil {
		return err
	}

	// Prepare the initial Data from template. To be able to set the
	// supplied service user passwords
	tmpl, err := template.New("baseldif").Parse(idm.BaseLDIF)
	if err != nil {
		return err
	}

	for i := range serviceUsers {
		if strings.HasPrefix(serviceUsers[i].Password, "$argon2id$") {
			// password is alread hashed
			serviceUsers[i].Password = "{ARGON2}" + serviceUsers[i].Password
		} else {
			if serviceUsers[i].Password, err = ldappassword.Hash(serviceUsers[i].Password, "{ARGON2}"); err != nil {
				return err
			}
		}
		// We need to treat the hash as binary in the LDIF template to avoid
		// go-ldap/ldif to do any fancy escaping
		serviceUsers[i].Password = base64.StdEncoding.EncodeToString([]byte(serviceUsers[i].Password))
	}
	var tmplWriter strings.Builder
	err = tmpl.Execute(&tmplWriter, serviceUsers)
	if err != nil {
		return err
	}

	bootstrapData := tmplWriter.String()
	if cfg.CreateDemoUsers {
		demoUsersTmpl, err := template.New("demousers").Parse(idm.DemoUsersLDIF)
		if err != nil {
			return err
		}
		var demoUsersWriter strings.Builder
		err = demoUsersTmpl.Execute(&demoUsersWriter, cfg.DemoUsersIssuerUrl)
		if err != nil {
			return err
		}
		bootstrapData = bootstrapData + "\n" + demoUsersWriter.String()
	}

	s := strings.NewReader(bootstrapData)
	lf := &ldif.LDIF{}
	err = ldif.Unmarshal(s, lf)
	if err != nil {
		return err
	}

	for _, entry := range lf.AllEntries() {
		logger.Debug().Str("dn", entry.DN).Msg("Adding entry")
		if err := bdb.EntryPut(entry); err != nil {
			return fmt.Errorf("error adding Entry '%s': %w", entry.DN, err)
		}
	}

	return nil
}
