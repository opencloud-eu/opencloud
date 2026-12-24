package command

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/olekukonko/tablewriter"
	"github.com/olekukonko/tablewriter/tw"
	"github.com/shamaton/msgpack/v2"
	"github.com/spf13/cobra"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/pkg/config/configlog"
	olog "github.com/opencloud-eu/opencloud/pkg/log"
	opencloudstorage "github.com/opencloud-eu/opencloud/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/registry"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/lookup"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/pkg/upload"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/opencloud-eu/opencloud/services/storage-users/pkg/config"
	"github.com/opencloud-eu/opencloud/services/storage-users/pkg/config/parser"
	"github.com/opencloud-eu/opencloud/services/storage-users/pkg/event"
	"github.com/opencloud-eu/opencloud/services/storage-users/pkg/revaconfig"
)

const (
	// Log indentation levels
	LOG_INDENT_L1 = "  " // 2 spaces
	LOG_INDENT_L2 = LOG_INDENT_L1 + LOG_INDENT_L1
)

// Session contains the information of an upload session
type Session struct {
	ID            string         `json:"id"`
	Space         string         `json:"space"`
	Filename      string         `json:"filename"`
	Offset        int64          `json:"offset"`
	Size          int64          `json:"size"`
	Executant     userpb.UserId  `json:"executant"`
	SpaceOwner    *userpb.UserId `json:"spaceowner,omitempty"`
	Expires       time.Time      `json:"expires"`
	Processing    bool           `json:"processing"`
	ScanDate      time.Time      `json:"virus_scan_date"`
	ScanResult    string         `json:"virus_scan_result"`
	Status        string         `json:"status"`
	StatusMessage string         `json:"status_message"`
}

// Uploads is the entry point for the uploads command
func Uploads(cfg *config.Config) *cobra.Command {
	uploadsCmd := &cobra.Command{
		Use:   "uploads",
		Short: "manage unfinished uploads",
	}
	uploadsCmd.AddCommand([]*cobra.Command{
		ListUploadSessions(cfg),
		DeleteStaleProcessingNodes(cfg),
	}...)

	return uploadsCmd

}

// ListUploadSessions prints a list of upload sessiens
func ListUploadSessions(cfg *config.Config) *cobra.Command {
	listUploadSessionsCmd := &cobra.Command{
		Use:   "sessions",
		Short: "Print a list of upload sessions",
		PreRunE: func(cmd *cobra.Command, args []string) error {
			return configlog.ReturnError(parser.ParseConfig(cfg))
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			var err error
			driver := opencloudstorage.EffectiveDriver(cfg.Driver)
			f, ok := registry.NewFuncs[driver]
			if !ok {
				return fmt.Errorf("unknown filesystem driver '%s'", cfg.Driver)
			}
			drivers := revaconfig.StorageProviderDrivers(cfg)
			var fsStream events.Stream
			if cfg.Driver == "posix" {
				// We need to init the posix driver with 'scanfs' disabled
				posixDrivers := revaconfig.Posix(cfg, false, false)
				// Disable async file uploads: this command only lists sessions and publishes
				// events, but with async uploads enabled the driver would join the
				// "dcfs-revisions" JetStream queue group. Events routed to this short-lived
				// CLI member are auto-acked by the nats client and lost when the process
				// exits, so the daemon would miss them. The coordinator built below does not
				// subscribe to postprocessing events, so the clean/restart/resume events
				// published below reach the daemon.
				posixDrivers["asyncfileuploads"] = false
				drivers["posix"] = posixDrivers
				// Also posix refuses to start without an events stream
				fsStream, err = event.NewStream(cfg)
				if err != nil {
					return fmt.Errorf("failed to create event stream for posix driver: %w", err)
				}
			}

			driverConf, ok := drivers[driver].(map[string]any)
			if !ok {
				return fmt.Errorf("no configuration found for filesystem driver '%s'", cfg.Driver)
			}
			// Clean up revisions without background workers: the command could exit before
			// they are done, and stop the cleanup of a file midway.
			driverConf["revisions_cleanup_async"] = false
			fs, err := f(driverConf, fsStream, nil)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Failed to initialize filesystem driver '%s'\n", cfg.Driver)
				return err
			}

			logger := olog.Configure(cfg.Service.Name, cfg.Commons, cfg.LogLevel)
			coord, err := upload.NewCoordinatorFromConfig("", driverConf, fs, nil, &logger.Logger, false)
			if err != nil {
				return fmt.Errorf("failed to initialize the upload coordinator: %w", err)
			}

			restart, _ := cmd.Flags().GetBool("restart")
			resume, _ := cmd.Flags().GetBool("resume")
			clean, _ := cmd.Flags().GetBool("clean")
			renderJson, _ := cmd.Flags().GetBool("json")

			var stream events.Stream
			if restart || resume || clean {
				stream, err = event.NewStream(cfg)
				if err != nil {
					return fmt.Errorf("failed to create event stream: %w", err)
				}
			}

			filter := buildFilter(cmd)
			uploads, err := coord.ListUploadSessions(cmd.Context(), filter)
			if err != nil {
				return err
			}

			var table *tablewriter.Table
			raw := []*Session{}

			if !renderJson {
				fmt.Println(buildInfo(filter))

				table = tablewriter.NewTable(os.Stdout, tablewriter.WithHeaderAutoFormat(tw.Off))
				table.Header([]string{"Space", "Upload Id", "Name", "Status", "Message", "Offset", "Size", "Executant", "Owner", "Expires", "Scan Date", "Scan Result"})
			}

			for _, u := range uploads {
				ref := u.Reference()
				sr, sd := u.ScanData()

				session := Session{
					Space:         ref.GetResourceId().GetSpaceId(),
					ID:            u.ID(),
					Filename:      u.Filename(),
					Offset:        u.Offset(),
					Size:          u.Size(),
					Executant:     u.Executant(),
					SpaceOwner:    u.SpaceOwner(),
					Expires:       u.Expires(),
					ScanDate:      sd,
					ScanResult:    sr,
					Status:        string(u.Status()),
					StatusMessage: u.StatusMessage(),
				}

				if renderJson {
					raw = append(raw, &session)
				} else {
					table.Append([]string{
						session.Space,
						session.ID,
						session.Filename,
						session.Status,
						session.StatusMessage,
						strconv.FormatInt(session.Offset, 10),
						strconv.FormatInt(session.Size, 10),
						session.Executant.OpaqueId,
						session.SpaceOwner.GetOpaqueId(),
						session.Expires.Format(time.RFC3339),
						session.ScanDate.Format(time.RFC3339),
						session.ScanResult,
					})
				}

				switch {
				case restart:
					if err := events.Publish(context.Background(), stream, events.RestartPostprocessing{
						UploadID:  u.ID(),
						Timestamp: utils.TSNow(),
					}); err != nil {
						// if publishing fails there is no need to try publishing other events - they will fail too.
						return fmt.Errorf("failed to send restart event for upload session '%s': %w", u.ID(), err)
					}

				case resume:
					if err := events.Publish(context.Background(), stream, events.ResumePostprocessing{
						UploadID:  u.ID(),
						Timestamp: utils.TSNow(),
					}); err != nil {
						// if publishing fails there is no need to try publishing other events - they will fail too.
						return fmt.Errorf("failed to send resume event for upload session '%s': %w", u.ID(), err)
					}

				case clean:
					if err := events.Publish(context.Background(), stream, events.CleanUpload{
						UploadID:  u.ID(),
						Timestamp: utils.TSNow(),
					}); err != nil {
						// if publishing fails there is no need to try publishing other events - they will fail too.
						return fmt.Errorf("failed to send clean upload event for upload session '%s': %w", u.ID(), err)
					}
				}

			}

			if !renderJson {
				table.Render()
				return nil
			}

			j, err := json.Marshal(raw)
			if err != nil {
				fmt.Println(err)
				return err
			}
			fmt.Println(string(j))
			return nil
		},
	}
	listUploadSessionsCmd.Flags().String("id", "", "filter sessions by upload session id")
	listUploadSessionsCmd.Flags().Bool("processing", false, "filter sessions by processing status")
	listUploadSessionsCmd.Flags().Bool("expired", false, "filter sessions by expired status")
	listUploadSessionsCmd.Flags().Bool("has-virus", false, "filter sessions by virus scan result")
	listUploadSessionsCmd.Flags().Bool("orphaned", false, "filter sessions by whether their node metadata is unreadable. Such sessions can never finish processing and can be removed with --clean")
	listUploadSessionsCmd.Flags().Bool("json", false, "output as json")
	listUploadSessionsCmd.Flags().Bool("restart", false, "send restart event for all listed sessions. Only one of resume/restart/clean can be set.")
	listUploadSessionsCmd.Flags().Bool("resume", false, "send resume event for all listed sessions. Only one of resume/restart/clean can be set.")
	listUploadSessionsCmd.Flags().Bool("clean", false, "remove uploads for all listed sessions. Only one of resume/restart/clean can be set.")
	return listUploadSessionsCmd
}

func buildFilter(cmd *cobra.Command) storage.UploadSessionFilter {
	filter := storage.UploadSessionFilter{}
	if cmd.Flag("processing").Changed {
		processingValue, _ := cmd.Flags().GetBool("processing")
		filter.Processing = &processingValue
	}
	if cmd.Flag("expired").Changed {
		expiredValue, _ := cmd.Flags().GetBool("expired")
		filter.Expired = &expiredValue
	}
	if cmd.Flag("has-virus").Changed {
		infectedValue, _ := cmd.Flags().GetBool("has-virus")
		filter.HasVirus = &infectedValue
	}
	if cmd.Flag("orphaned").Changed {
		orphanedValue, _ := cmd.Flags().GetBool("orphaned")
		filter.Orphaned = &orphanedValue
	}
	if cmd.Flag("id").Changed {
		idValue, _ := cmd.Flags().GetString("id")
		if idValue != "" {
			filter.ID = &idValue
		}
	}
	return filter
}

func buildInfo(filter storage.UploadSessionFilter) string {
	var b strings.Builder
	if filter.Processing != nil {
		if !*filter.Processing {
			b.WriteString("Not ")
		}
		if b.Len() == 0 {
			b.WriteString("Processing")
		} else {
			b.WriteString("processing")
		}
	}

	if filter.Expired != nil {
		if b.Len() != 0 {
			b.WriteString(", ")
		}
		if !*filter.Expired {
			if b.Len() == 0 {
				b.WriteString("Not ")
			} else {
				b.WriteString("not ")
			}
		}
		if b.Len() == 0 {
			b.WriteString("Expired")
		} else {
			b.WriteString("expired")
		}
	}

	if filter.HasVirus != nil {
		if b.Len() != 0 {
			b.WriteString(", ")
		}
		if !*filter.HasVirus {
			if b.Len() == 0 {
				b.WriteString("Not ")
			} else {
				b.WriteString("not ")
			}
		}
		if b.Len() == 0 {
			b.WriteString("Virusinfected")
		} else {
			b.WriteString("virusinfected")
		}
	}

	if filter.Orphaned != nil {
		if b.Len() != 0 {
			b.WriteString(", ")
		}
		if !*filter.Orphaned {
			if b.Len() == 0 {
				b.WriteString("Not ")
			} else {
				b.WriteString("not ")
			}
		}
		if b.Len() == 0 {
			b.WriteString("Orphaned")
		} else {
			b.WriteString("orphaned")
		}
	}

	if b.Len() == 0 {
		b.WriteString("Session")
	} else {
		b.WriteString(" session")
	}

	if filter.ID != nil {
		b.WriteString(" with id '" + *filter.ID + "'")
	} else {
		// to make `session` plural
		b.WriteString("s")
	}

	b.WriteString(":")
	return b.String()
}

// DeleteStaleProcessingNodes is the entry point for the delete-stale-nodes command
func DeleteStaleProcessingNodes(cfg *config.Config) *cobra.Command {
	deleteStaleNodesCmd := &cobra.Command{
		Use:   "delete-stale-nodes",
		Short: "Delete (or revert) all nodes in processing state that are not referenced by any upload session",
		PreRunE: func(cmd *cobra.Command, args []string) error {
			return configlog.ReturnError(parser.ParseConfig(cfg))
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			root, prefix, err := staleNodesStorage(cfg)
			if err != nil {
				return err
			}
			// the command reads the node metadata itself, without starting the driver that sets the prefix
			if err := prefixes.SetOcPrefix(prefix); err != nil {
				return err
			}

			spaceIDs := []string{}
			dryRun, _ := cmd.Flags().GetBool("dry-run")
			verbose, _ := cmd.Flags().GetBool("verbose")
			start := time.Now()

			// Check if specific space ID provided
			if cmd.Flags().Changed("spaceid") {
				spaceID, _ := cmd.Flags().GetString("spaceid")
				spaceIDs = append(spaceIDs, spaceID)
			} else {
				fmt.Println("Scanning all spaces for stale processing nodes...")
				spaceIDs = globSpaceIDs(root)
			}

			if verbose {
				fmt.Printf("Spaces to cleanup: %d\n", len(spaceIDs))
				for _, spaceID := range spaceIDs {
					fmt.Printf("  - %s\n", spaceID)
				}
			}

			var stream events.Stream
			if !dryRun {
				s, err := event.NewStream(cfg)
				if err != nil {
					return fmt.Errorf("failed to create event stream: %w", err)
				}
				stream = s
			}

			staleCount := 0
			for _, spaceID := range spaceIDs {
				n, err := deleteStaleUploads(root, spaceID, dryRun, verbose, stream)
				staleCount += n
				if err != nil {
					return err
				}
			}

			if verbose {
				fmt.Printf("Took %ds\n", int(time.Since(start).Seconds()))
			}
			fmt.Printf("Total stale nodes: %d\n", staleCount)

			return nil
		},
	}
	deleteStaleNodesCmd.Flags().String("spaceid", "", "Space ID to check for processing nodes (omit to check all spaces)")
	deleteStaleNodesCmd.Flags().Bool("dry-run", true, "Only show what would be deleted without actually deleting")
	deleteStaleNodesCmd.Flags().Bool("verbose", false, "Enable verbose logging")
	return deleteStaleNodesCmd
}

// staleNodesStorage selects the on-disk metadata location and namespace for the configured driver.
func staleNodesStorage(cfg *config.Config) (string, string, error) {
	switch cfg.Driver {
	case "decomposed":
		return cfg.Drivers.Decomposed.Root, cfg.Drivers.Decomposed.MetadataPrefix, nil
	case "decomposeds3":
		return cfg.Drivers.DecomposedS3.Root, cfg.Drivers.DecomposedS3.MetadataPrefix, nil
	case "ocis":
		return cfg.Drivers.Decomposed.Root, opencloudstorage.LegacyMetadataPrefix(), nil
	case "s3ng":
		return cfg.Drivers.DecomposedS3.Root, opencloudstorage.LegacyMetadataPrefix(), nil
	default:
		return "", "", fmt.Errorf("stale node cleanup is not supported for driver %q", cfg.Driver)
	}
}

// globSpaceIDs returns a list of all space IDs in the storage root
func globSpaceIDs(root string) []string {
	fsys := os.DirFS(root)
	dirs, err := fs.Glob(fsys, "spaces/*/*/nodes")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error globbing spaces root directory %s: %v\n", root, err)
		return []string{}
	}

	spaceIDs := []string{}
	for _, dir := range dirs {
		// For dir i.e. spaces/9d/408cec-8f0a-4d33-8715-89df1217a10c/nodes
		// spaceID is 9d408cec-8f0a-4d33-8715-89df1217a10c
		spaceIDs = append(spaceIDs, strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(dir, "spaces/"), "/nodes"), "/", ""))
	}
	return spaceIDs
}

// delete stale processing nodes for a given spaceID
func deleteStaleUploads(root string, spaceID string, dryRun bool, verbose bool, stream events.Stream) (int, error) {
	if verbose {
		fmt.Printf("\nDeleting stale processing nodes for space: %s\n", spaceID)
	}

	// Find .mpk files in space directory
	spaceRoot := filepath.Join(root, "spaces", lookup.Pathify(spaceID, 1, 2))
	mpkFiles := []string{}
	err := filepath.Walk(spaceRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error accessing path %s: %s\n", path, err)
			return filepath.SkipDir
		}
		if !info.IsDir() && strings.HasSuffix(path, ".mpk") {
			mpkFiles = append(mpkFiles, path)
		}
		return nil
	})

	if err != nil {
		fmt.Fprintf(os.Stderr, "Error walking space directory %s: %s\n", spaceRoot, err)
		return 0, nil
	}

	if verbose {
		fmt.Printf("%sFound total %d .mpk files\n", LOG_INDENT_L1, len(mpkFiles))
	}

	staleCount := 0
	for _, path := range mpkFiles {
		n, err := deleteStaleNode(root, path, dryRun, verbose, stream)
		if err != nil {
			return staleCount, err
		}
		staleCount += n
	}

	if verbose {
		fmt.Printf("%sFound total %d stale nodes\n", LOG_INDENT_L1, staleCount)
	}

	return staleCount, nil
}

// deleteStaleNode deletes a stale node: if it is not referenced by any upload session
// returns 1 if the node stale node was detected for deletion, 0 otherwise, for counting purposes
func deleteStaleNode(root string, path string, dryRun bool, verbose bool, stream events.Stream) (int, error) {
	nodeDir := filepath.Dir(path)

	// Read .mpk file to get processing info
	b, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error reading file %s: %s\n", path, err)
		return 0, nil
	}
	var mpkData map[string]any
	if err := msgpack.Unmarshal(b, &mpkData); err != nil {
		fmt.Fprintf(os.Stderr, "Error unmarshaling file %s: %s\n", path, err)
		return 0, nil
	}

	processingID := extractProcessingID(mpkData)
	if processingID == "" {
		return 0, nil
	}

	// Construct path to upload info file:
	// i.e. ~/.ocis/storage/users/uploads/5329c14b-b786-4b27-8f7d-7429f03009d7.info
	// And pass only the .info file not exists: err is ErrNotExist
	pathUploadInfo := filepath.Join(root, "uploads", processingID) + ".info"
	_, infoStatErr := os.Stat(pathUploadInfo)
	if infoStatErr == nil {
		return 0, nil
	}
	if !os.IsNotExist(infoStatErr) {
		// Tere was an error other than file not existing, log and return
		fmt.Fprintf(os.Stderr, "Error checking upload info %s: %s\n", pathUploadInfo, infoStatErr)
		return 0, nil
	}

	if verbose {
		fmt.Printf("%sFound stale upload at %s (Processing ID: %s)\n", LOG_INDENT_L1, path, processingID)
		fmt.Printf("%sUpload info missing at: %s\n", LOG_INDENT_L2, pathUploadInfo)
	}

	if dryRun {
		return 1, nil
	}

	rid := extractResourceID(strings.TrimSuffix(path, ".mpk"))
	if rid == nil {
		fmt.Fprintf(os.Stderr, "Failed to extract resource ID from path %s\n", path)
		return 0, nil
	}

	// A nil Timestamp targets the node's current revision: the driver reverts the
	// node to its previous version, or purges it if there is none, and clears the
	// processing flag. A non-nil timestamp would instead delete the revision with
	// that exact timestamp, which never matches the one stuck in processing.
	if err := events.Publish(context.Background(), stream, events.DeleteRevision{
		ResourceID: rid,
	}); err != nil {
		// if publishing fails there is no need to try publishing other events - they will fail too.
		return 0, fmt.Errorf("failed to send delete revision event for node '%s': %w", path, err)
	}

	if verbose {
		fmt.Printf("%sDeleted stale node: %s\n", LOG_INDENT_L2, nodeDir)
	}

	return 1, nil
}

func extractProcessingID(mpkData map[string]any) string {
	processingID := ""
	for k, v := range mpkData {
		vStr := string(v.([]byte))
		if k == prefixes.StatusPrefix && strings.Contains(vStr, node.ProcessingStatus) {
			processingID = strings.Split(vStr, ":")[1]
			break
		}
	}
	return processingID
}

func extractResourceID(path string) *provider.ResourceId {
	// path looks like /.../storage/users/spaces/f2/06bccf-0f10-4070-9e63-40943f060667/nodes/5b/ba/1e/a7/-f185-4f31-8342-ed4b5743f096
	parts := strings.Split(path, "spaces")
	if len(parts) < 2 {
		return nil
	}

	spaceParts := strings.Split(parts[1], "nodes")
	if len(spaceParts) < 2 {
		return nil
	}

	return &provider.ResourceId{
		SpaceId:  strings.ReplaceAll(spaceParts[0], "/", ""),
		OpaqueId: strings.ReplaceAll(spaceParts[1], "/", ""),
	}
}
