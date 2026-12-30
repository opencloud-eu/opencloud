package command

import (
	"fmt"
	"path/filepath"

	"github.com/opencloud-eu/opencloud/pkg/config"
	decomposeds3bs "github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/decomposeds3/blobstore"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/lookup"
)

const posixDriver = "posix"

// isPosixStorage tells whether the storage at basePath uses the posix layout.
// The layout is detected from the data on disk, so the CLI works even when
// STORAGE_USERS_DRIVER is not set in the shell it runs in (e.g. it is only
// set in the env file of the service). Only if the layout can't be detected,
// e.g. because the storage is still empty, the configured driver is used.
func isPosixStorage(basePath string, configuredDriver string) bool {
	configured := configuredDriver == posixDriver

	var detected bool
	switch {
	case globMatches(filepath.Join(basePath, "spaces", "*", "*", "nodes")):
		detected = false
	case globMatches(filepath.Join(basePath, "*", "*", lookup.MetadataDir)):
		detected = true
	default:
		return configured
	}

	if detected != configured {
		fmt.Printf("storage at %s uses the %s layout, ignoring configured driver %q\n", basePath, layoutName(detected), configuredDriver)
	}
	return detected
}

func globMatches(pattern string) bool {
	matches, err := filepath.Glob(pattern)
	return err == nil && len(matches) > 0
}

func layoutName(posix bool) string {
	if posix {
		return "posix"
	}
	return "decomposed"
}

// newDecomposedS3Blobstore opens the S3 blobstore of the decomposeds3 driver
// with the settings of the storage-users service, including its SSE-C key.
// The maintenance commands only list and delete blobs, which needs no key,
// but they validate it the same way the service does.
func newDecomposedS3Blobstore(cfg *config.Config) (*decomposeds3bs.Blobstore, error) {
	s3 := cfg.StorageUsers.Drivers.DecomposedS3
	return decomposeds3bs.New(s3.Endpoint, s3.Region, s3.Bucket, s3.AccessKey, s3.SecretKey, s3.SSECKey, decomposeds3bs.Options{})
}
