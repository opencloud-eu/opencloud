package command

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/opencloud-eu/opencloud/opencloud/pkg/register"
	"github.com/opencloud-eu/opencloud/pkg/config"
	"github.com/opencloud-eu/opencloud/pkg/config/configlog"
	"github.com/opencloud-eu/opencloud/pkg/config/parser"
	"github.com/opencloud-eu/opencloud/pkg/x/path/filepathx"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/ignore"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/lookup"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/options"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/registry"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/spaceidindex"
	storageUsersParser "github.com/opencloud-eu/opencloud/services/storage-users/pkg/config/parser"
	"github.com/opencloud-eu/opencloud/services/storage-users/pkg/event"
	"github.com/opencloud-eu/opencloud/services/storage-users/pkg/revaconfig"

	"github.com/pkg/xattr"
	"github.com/spf13/cobra"
)

type IDCacher interface {
	WarmupIDCache(root string, assimilate, onlyDirty bool) error
}

// EntryInfo holds information about a directory entry.
type EntryInfo struct {
	Path     string
	ModTime  time.Time
	ParentID string
}

// PosixfsCommand is the entrypoint for the posixfs command.
func PosixfsCommand(cfg *config.Config) *cobra.Command {
	posixCmd := &cobra.Command{
		Use:     "posixfs",
		Short:   `cli tools to inspect and manipulate a posixfs storage.`,
		GroupID: CommandGroupStorage,
	}

	posixCmd.AddCommand(consistencyCmd(cfg))
	posixCmd.AddCommand(indexCmd(cfg))
	posixCmd.AddCommand(scanCmd(cfg))

	return posixCmd
}

func init() {
	register.AddCommand(PosixfsCommand)
}

// scanCmd performs a posixfs id cache warmup scan
func scanCmd(ocCfg *config.Config) *cobra.Command {
	scanCmd := &cobra.Command{
		Use:   "scan [path ...]",
		Short: "Perform a filesystem scan and update the ID and filemetadata cache",
		Long: `Perform a filesystem scan and update the ID and filemetadata cache.

You can specify one or more paths to limit the scope of the scan.
If no path is provided, the whole storage is checked, starting at the storage root directory.

The provided arguments determines the scope of the check:
  - a storage root:   the whole storage (all personal and project spaces) is scanned
  - a space root:     only that space is scanned
  - a file or directory: only that single resource is scanned (and its children, if it is a directory)

Any specified file or directory must be underneath the storage root directory and if that is not the case,
the command is aborted with an error before performing any scanning.`,
		Args: cobra.ArbitraryArgs,
		PreRunE: func(cmd *cobra.Command, args []string) error {
			if err := parser.ParseConfig(ocCfg, true); err != nil {
				return configlog.ReturnError(err)
			}

			// Parse storage users config
			ocCfg.StorageUsers.Commons = ocCfg.Commons

			return configlog.ReturnError(storageUsersParser.ParseConfig(ocCfg.StorageUsers))
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			log, err := logger(cmd, "posixfs")
			if err != nil {
				return err
			}
			cfg := ocCfg.StorageUsers
			if cfg.Driver != "posix" {
				return fmt.Errorf("this command is only available when using the 'posix' driver. Current driver: '%s'", cfg.Driver)
			}

			haltOnError, err := cmd.Flags().GetBool("halt-on-error")
			if err != nil {
				return err
			}

			storageRoot, err := filepath.Abs(cfg.Drivers.Posix.Root)
			if err != nil {
				return fmt.Errorf("failed to make the posixfs root %q absolute: %w", cfg.Drivers.Posix.Root, err)
			}
			paths := []string{storageRoot}
			if len(args) > 0 {
				paths = []string{}
				for _, v := range args {
					path := v
					if !filepath.IsAbs(path) {
						abs, err := filepath.Abs(path)
						if err != nil {
							return fmt.Errorf("failed to make the specified path %q absolute: %w", path, err)
						}
						path = abs
					}
					// checkStorageRoot below makes sure the path is in the configured storage
					path = filepath.Clean(path)
					paths = append(paths, path)
				}
			}

			if err := checkStorageRoot(storageRoot, paths); err != nil {
				return err
			}

			var scan func(path string) error = nil
			var ignorer *ignore.Ignorer
			{
				// We want to initialize the driver but disable scanfs on boot, so we can trigger it manually afterwards
				drivers := revaconfig.StorageProviderDrivers(cfg)
				drivers["posix"] = revaconfig.Posix(cfg, false, false)
				// Clean up revisions without background workers: the command could exit before
				// they are done, and stop the cleanup of a file midway.
				drivers["posix"].(map[string]any)["revisions_cleanup_async"] = false
				opts, err := options.New(drivers["posix"].(map[string]any))
				if err != nil {
					return err
				}

				var fsStream events.Stream
				fsStream, err = event.NewStream(cfg)
				if err != nil {
					return fmt.Errorf("failed to create event stream for posix driver: %w", err)
				}
				ignorer = ignore.NewIgnorer(opts, &log)

				f, ok := registry.NewFuncs["posix"]
				if !ok {
					return errors.New("posix driver not found in registry")
				}

				fs, err := f(drivers["posix"].(map[string]any), fsStream, &log)
				if err != nil {
					fmt.Fprintf(os.Stderr, "Failed to initialize filesystem driver '%s': %v\n", cfg.Driver, err)
					return err
				}

				cacher, ok := fs.(IDCacher)
				if !ok {
					return errors.New("the posix driver does not expose WarmupIDCache")
				}

				scan = func(path string) error {
					err := cacher.WarmupIDCache(path, true, false)
					if err != nil {
						logFailure("Error scanning path '%s': %v", path, err)
					}
					return err
				}
			}

			errs := processPosixFsResources(paths, ignorer, !haltOnError,
				func(path string) error {
					fmt.Printf("Scanning space '%s'...\n", path)
					return scan(path)
				},
				func(path string) error {
					fmt.Printf("Scanning '%s'...\n", path)
					return scan(path)
				},
			)

			if len(errs) == 0 {
				fmt.Println("Scan completed successfully.")
				return nil
			} else {
				plural := "s"
				if len(errs) == 1 {
					plural = ""
				}
				verb := "completed"
				if haltOnError {
					verb = "aborted"
				}
				return fmt.Errorf("scan %s with %d error%s", verb, len(errs), plural)
			}
		},
	}
	scanCmd.Flags().BoolP("halt-on-error", "E", false, "Halt at once when an error occurs when processing one of the paths (default behaviour is to keep going and attempt to process all paths).")
	addLogLevelFlag(scanCmd)
	return scanCmd
}

func indexCmd(ocCfg *config.Config) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "index",
		Short: "Add spaces from the filesystem to the index",
		RunE: func(cmd *cobra.Command, args []string) error {
			return rebuildIndexes(cmd)
		},
	}
	cmd.Flags().StringP("root", "r", "", "Path to the root directory of the posixfs storage")
	cmd.Flags().StringSliceP("dirs", "d", []string{"users", "projects"}, "Subdirectories to scan for spaces")
	cmd.Flags().StringP("space", "s", "", "Only index a specific space, matched by directory name or space ID")
	_ = cmd.MarkFlagRequired("root")
	return cmd
}

func rebuildIndexes(cmd *cobra.Command) error {
	rootPath, _ := cmd.Flags().GetString("root")
	spaceFilter, _ := cmd.Flags().GetString("space")
	indexesDir := filepath.Join(rootPath, "indexes")

	if _, err := os.Stat(indexesDir); err != nil {
		return fmt.Errorf("'%s' is not a posixfs root: %w", rootPath, err)
	}

	userIndex := spaceidindex.New(indexesDir, "by-user-id")
	if err := userIndex.Init(); err != nil {
		return fmt.Errorf("failed to init by-user-id index: %w", err)
	}
	groupIndex := spaceidindex.New(indexesDir, "by-group-id")
	if err := groupIndex.Init(); err != nil {
		return fmt.Errorf("failed to init by-group-id index: %w", err)
	}
	typeIndex := spaceidindex.New(indexesDir, "by-type")
	if err := typeIndex.Init(); err != nil {
		return fmt.Errorf("failed to init by-type index: %w", err)
	}

	userEntries := map[string]map[string]string{}
	groupEntries := map[string]map[string]string{}
	typeEntries := map[string]map[string]string{}

	dirs, _ := cmd.Flags().GetStringSlice("dirs")
	for _, dir := range dirs {
		basePath := filepath.Join(rootPath, dir)
		entries, err := os.ReadDir(basePath)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("failed to read '%s': %w", basePath, err)
		}

		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}

			spacePath := filepath.Join(basePath, entry.Name())

			spaceID, err := xattr.Get(spacePath, prefixes.SpaceIDAttr)
			if err != nil || len(spaceID) == 0 {
				fmt.Fprintf(os.Stderr, "  - Skipping '%s': missing space ID\n", spacePath)
				continue
			}

			sid := string(spaceID)
			if spaceFilter != "" && entry.Name() != spaceFilter && sid != spaceFilter {
				continue
			}

			spaceType, err := xattr.Get(spacePath, prefixes.SpaceTypeAttr)
			if err != nil || len(spaceType) == 0 {
				fmt.Fprintf(os.Stderr, "  - Skipping '%s': missing space type\n", spacePath)
				continue
			}

			stype := string(spaceType)
			fmt.Printf("Collecting space '%s' (%s)\n", sid, stype)

			if typeEntries[stype] == nil {
				typeEntries[stype] = map[string]string{}
			}
			typeEntries[stype][sid] = sid

			ownerType, _ := xattr.Get(spacePath, prefixes.OwnerTypeAttr)
			if string(ownerType) != "spaceowner" {
				ownerID, err := xattr.Get(spacePath, prefixes.OwnerIDAttr)
				if err == nil && len(ownerID) > 0 {
					oid := string(ownerID)
					if userEntries[oid] == nil {
						userEntries[oid] = map[string]string{}
					}
					userEntries[oid][sid] = sid
				}
			}

			attrs, err := xattr.List(spacePath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "  - Failed to list xattrs for '%s': %v\n", spacePath, err)
				continue
			}
			for _, attr := range attrs {
				switch {
				case strings.HasPrefix(attr, "user.oc.grant.u:"):
					grantee := strings.TrimPrefix(attr, "user.oc.grant.u:")
					if userEntries[grantee] == nil {
						userEntries[grantee] = map[string]string{}
					}
					userEntries[grantee][sid] = sid
				case strings.HasPrefix(attr, "user.oc.grant.g:"):
					grantee := strings.TrimPrefix(attr, "user.oc.grant.g:")
					if groupEntries[grantee] == nil {
						groupEntries[grantee] = map[string]string{}
					}
					groupEntries[grantee][sid] = sid
				}
			}
		}
	}

	fmt.Println("Writing indexes...")

	for spaceType, entries := range typeEntries {
		if err := typeIndex.AddAll(spaceType, entries); err != nil {
			fmt.Fprintf(os.Stderr, "  - Failed to write type index '%s': %v\n", spaceType, err)
		}
	}
	for userID, entries := range userEntries {
		if err := userIndex.AddAll(userID, entries); err != nil {
			fmt.Fprintf(os.Stderr, "  - Failed to write user index '%s': %v\n", userID, err)
		}
	}
	for groupID, entries := range groupEntries {
		if err := groupIndex.AddAll(groupID, entries); err != nil {
			fmt.Fprintf(os.Stderr, "  - Failed to write group index '%s': %v\n", groupID, err)
		}
	}

	fmt.Println("Done.")
	return nil
}

// consistencyCmd returns a command to check the consistency of the posixfs storage.
func consistencyCmd(ocCfg *config.Config) *cobra.Command {
	consCmd := &cobra.Command{
		Use:   "consistency [path ...]",
		Short: "Check the consistency of the posixfs storage",
		Long: `Check the consistency of the posixfs storage.

You can specify one or more paths to limit the scope of the check.
If no path is provided, the whole storage is checked.

The provided arguments determines the scope of the check:
  - a storage root:   the whole storage (all personal and project spaces) is checked
  - a space root:     only that space is checked
  - a file or directory: only that single entity is checked (and its children, if it is a directory)`,
		Args: cobra.ArbitraryArgs,
		PreRunE: func(cmd *cobra.Command, args []string) error {

			if err := parser.ParseConfig(ocCfg, true); err != nil {
				return configlog.ReturnError(err)
			}

			// Parse storage users config
			ocCfg.StorageUsers.Commons = ocCfg.Commons

			return configlog.ReturnError(storageUsersParser.ParseConfig(ocCfg.StorageUsers))
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := ocCfg.StorageUsers
			if len(args) == 0 {
				args = []string{cfg.Drivers.Posix.Root}
			}
			for i, arg := range args {
				abs, err := filepath.Abs(arg)
				if err != nil {
					return fmt.Errorf("failed to make the path %q absolute: %w", arg, err)
				}
				args[i] = abs
			}
			if err := checkStorageRoot(cfg.Drivers.Posix.Root, args); err != nil {
				return err
			}
			log, err := logger(cmd, "posixfs")
			if err != nil {
				return err
			}
			recalculateChecksums, err := cmd.Flags().GetBool("fix-checksums")
			if err != nil {
				return err
			}

			drivers := revaconfig.StorageProviderDrivers(cfg)
			drivers["posix"] = revaconfig.Posix(cfg, false, false)
			opts, err := options.New(drivers["posix"].(map[string]any))
			if err != nil {
				return err
			}
			ignorer := ignore.NewIgnorer(opts, &log)

			checker := &consistencyChecker{
				cfg:                  cfg,
				ignorer:              ignorer,
				recalculateChecksums: recalculateChecksums,
			}

			return checker.Check(args)
		},
	}
	consCmd.Flags().Bool("fix-checksums", false, "Recalculate and fix the file checksums. This reads every file and can be slow on large storages.")
	addLogLevelFlag(consCmd)
	return consCmd
}

func logFailure(message string, args ...any) {
	fmt.Fprintf(os.Stderr, message+"\n", args...)
}

// findStorageRoot walks up the directory tree starting at path until it finds a
// directory that contains an "indexes" subdirectory which marks the root of a
// posixfs storage. A user directory inside a space might also be named "indexes",
// so to disambiguate we require that the "indexes" directory is an internal
// directory: the storage's own indexes directory is skipped during assimilation
// and therefore never receives a node ID attribute, whereas a regular user
// directory would have one.
func findStorageRoot(path string) (string, error) {
	current := path
	for {
		if isStorageRoot(current) {
			return current, nil
		}

		parent := filepath.Dir(current)
		if parent == current {
			return "", fmt.Errorf("'%s' does not appear to be inside a posixfs storage (no 'indexes' directory found)", path)
		}
		current = parent
	}
}

func isStorageRoot(dir string) bool {
	indexesPath := filepath.Join(dir, "indexes")
	// the driver creates these indexes, a user directory named indexes has neither
	for _, index := range []string{indexesPath, filepath.Join(indexesPath, "by-type"), filepath.Join(indexesPath, "by-user-id")} {
		if info, err := os.Stat(index); err != nil || !info.IsDir() {
			return false
		}
	}
	id, err := xattr.Get(indexesPath, prefixes.IDAttr)
	return err != nil || len(id) == 0
}

// isStorageInternal reports whether dir is one of the internal directories of
// the storage that hold no spaces. The ignorer owns that list, so ask it.
func isStorageInternal(ignorer *ignore.Ignorer, dir string) bool {
	return ignorer.IsIndex(dir) || ignorer.IsChanges(dir) || ignorer.IsUpload(dir)
}

// isPurgeTombstone reports whether dir is a space root that was renamed to be
// purged. It is about to be deleted, so there is nothing to scan or fix in it.
// IsPurging only knows the default template base directories, so check the
// name as well to cover spaces wherever the templates put them.
func isPurgeTombstone(ignorer *ignore.Ignorer, dir string) bool {
	return strings.HasPrefix(filepath.Base(dir), lookup.PurgeDirPrefix) || ignorer.IsPurging(dir)
}

// checkStorageRoot returns an error if a path is not inside the configured
// posixfs storage, spelled the way the configuration spells it. The commands
// build their ignore rules and the driver from the configured root, and those
// compare plain path strings. A path in another storage, or one reached through
// a symlink, would not have its internal directories (.Trash, .oc-nodes,
// .oc-tmp) recognised, and node attributes would be written onto them. Paths
// must be absolute. Paths outside any storage are left to the caller, which
// reports them.
func checkStorageRoot(configured string, paths []string) error {
	if _, err := os.Stat(configured); err != nil {
		return fmt.Errorf("the configured posixfs root '%s' is not accessible: %w", configured, err)
	}
	configured, err := filepath.Abs(configured)
	if err != nil {
		return err
	}
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			return fmt.Errorf("'%s' is not an absolute path", path)
		}
		root, err := findStorageRoot(path)
		if err != nil {
			continue
		}
		if filepath.Clean(root) != configured {
			return fmt.Errorf("'%s' is not under the configured posixfs root '%s' (it looks like part of a storage at '%s'). "+
				"Pass a path under '%s', or set STORAGE_USERS_POSIX_ROOT to the storage you mean", path, configured, root, configured)
		}
	}
	return nil
}

// isSpaceRoot reports whether the given path is a space root, which is
// identified by the presence of the space ID attribute.
func isSpaceRoot(path string) bool {
	return spaceIDOf(path) != ""
}

// spaceIDOf returns the space ID of the given path if it is a space root, or ""
func spaceIDOf(path string) string {
	spaceID, err := xattr.Get(path, prefixes.SpaceIDAttr)
	if err != nil {
		return ""
	}
	// every node in a space has the space ID, but only the root has it as its node ID
	if id, err := xattr.Get(path, prefixes.IDAttr); err != nil || string(id) != string(spaceID) {
		return ""
	}
	return string(spaceID)
}

// iterates over a list of paths and processes them all, using the appropriate function
// depending on the type of resource
//
// note that whenever an error occurs, it collects that error and continues processing
// subsequent paths, and then returns a slice of errors at the end (or an empty slice
// if no errors occured)
func processPosixFsResources(paths []string,
	ignorer *ignore.Ignorer,
	keepGoing bool,
	spaceRoot func(string) error,
	entity func(string) error,
) []error {
	// no need to guard this with a mutex for now, since the implementation is not parallelized
	errors := []error{}

	for _, path := range paths {
		rootPath, err := findStorageRoot(path)
		if err != nil {
			errors = append(errors, err)
			logFailure("error: %s", err)
			if keepGoing {
				continue
			} else {
				return errors
			}
		}
		path = filepath.Clean(path)
		if _, err := os.Stat(path); err != nil {
			errors = append(errors, err)
			logFailure("error accessing '%s': %w", path, err)
			if keepGoing {
				continue
			} else {
				return errors
			}
		}
		contained, _ := filepathx.IsSameOrContainedBy(rootPath, path)

		switch {
		case path == rootPath:
			// the path templates decide where the spaces are, so look for them
			// instead of assuming the default users/ and projects/ directories.
			// a copy of a space, e.g. in a backup directory, has the same
			// space ID, so collect the spaces first and skip duplicates
			spaceIDs := []string{}
			spacesByID := map[string][]string{}
			// WalkDir does not follow symlinks, so walk a symlinked directory
			// (e.g. users -> /mnt/disk2/users) on its own. Only follow links
			// out of the storage, a link inside it is an alias.
			realRoot, _ := filepath.EvalSymlinks(rootPath)
			seen := map[string]bool{}
			var walk func(dir string) error
			visit := func(p string, d os.DirEntry, err error) error {
				if err != nil {
					logFailure("error reading '%s': %v", p, err)
					errors = append(errors, err)
					if !keepGoing {
						return err
					}
					return nil
				}
				p = filepath.Clean(p)
				if d.Type()&os.ModeSymlink != 0 {
					target, err := filepath.EvalSymlinks(p)
					if err != nil || seen[target] {
						return nil
					}
					if in, _ := filepathx.IsSameOrContainedBy(realRoot, target); in {
						return nil
					}
					if info, err := os.Stat(target); err != nil || !info.IsDir() {
						return nil
					}
					seen[target] = true
					// the trailing separator makes WalkDir follow the link
					return walk(p + string(filepath.Separator))
				}
				if !d.IsDir() {
					return nil
				}
				if p != rootPath && (isStorageInternal(ignorer, p) || isPurgeTombstone(ignorer, p)) {
					return filepath.SkipDir
				}
				if id := spaceIDOf(p); id != "" {
					if spacesByID[id] == nil {
						spaceIDs = append(spaceIDs, id)
					}
					spacesByID[id] = append(spacesByID[id], p)
					return filepath.SkipDir
				}
				// a space can contain a directory named indexes, so look for
				// nested storages only outside of spaces
				if p != rootPath && isStorageRoot(p) {
					return filepath.SkipDir
				}
				// every space keeps its metadata in this directory, so this
				// is a space that lost its space ID
				if info, err := os.Stat(filepath.Join(p, lookup.MetadataDir)); err == nil && info.IsDir() {
					err := fmt.Errorf("the directory '%s' looks like a space root, but it is missing the '%s' attribute", p, prefixes.SpaceIDAttr)
					logFailure(err.Error())
					errors = append(errors, err)
					if !keepGoing {
						return err
					}
					return filepath.SkipDir
				}
				return nil
			}
			walk = func(dir string) error { return filepath.WalkDir(dir, visit) }
			// The trailing separator makes WalkDir follow a symlinked root.
			err := walk(path + string(filepath.Separator))
			if err != nil {
				return errors
			}
			for _, id := range spaceIDs {
				roots := spacesByID[id]
				if len(roots) > 1 {
					err := fmt.Errorf("the space ID '%s' is on more than one directory, skipping all of them: '%s'", id, strings.Join(roots, "', '"))
					logFailure(err.Error())
					errors = append(errors, err)
					if !keepGoing {
						return errors
					}
					continue
				}
				if err := spaceRoot(roots[0]); err != nil {
					errors = append(errors, err)
					if !keepGoing {
						return errors
					}
				}
			}
		case isSpaceRoot(path):
			if err := spaceRoot(path); err != nil {
				errors = append(errors, err)
				if !keepGoing {
					return errors
				}
			}
		case contained:
			if err := entity(path); err != nil {
				errors = append(errors, err)
				if !keepGoing {
					return errors
				}
			}
		default:
			err := fmt.Errorf("error: the provided path '%s' is neither a space root nor contained by the storage root '%s'", path, rootPath)
			errors = append(errors, err)
			logFailure(err.Error())
			if !keepGoing {
				return errors
			}
		}
	}
	return errors
}
