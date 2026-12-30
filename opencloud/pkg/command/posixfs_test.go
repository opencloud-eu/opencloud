package command

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/ignore"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/options"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	storageUsersConfig "github.com/opencloud-eu/opencloud/services/storage-users/pkg/config"
	"github.com/pkg/xattr"
	"github.com/rs/zerolog"
	"github.com/shamaton/msgpack/v2"
	"github.com/test-go/testify/require"
)

func newStorage(t *testing.T, root string) string {
	t.Helper()
	for _, dir := range []string{"indexes/by-type", "indexes/by-user-id", "users/space1/docs"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, dir), 0o700))
	}
	return root
}

// setSpaceRoot gives dir the attributes of a space root
func setSpaceRoot(t *testing.T, dir, spaceID string) {
	t.Helper()
	require.NoError(t, xattr.Set(dir, prefixes.SpaceIDAttr, []byte(spaceID)))
	require.NoError(t, xattr.Set(dir, prefixes.IDAttr, []byte(spaceID)))
}

func TestCheckStorageRoot(t *testing.T) {
	configured := newStorage(t, t.TempDir())
	other := newStorage(t, t.TempDir())
	nested := newStorage(t, filepath.Join(configured, "users/space1/docs/nested"))
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(configured, link))

	tests := []struct {
		name       string
		configured string
		paths      []string
		wantErr    string
	}{
		{"path in the configured storage", configured, []string{filepath.Join(configured, "users/space1/docs")}, ""},
		{"the configured root itself", configured, []string{configured}, ""},
		{"path outside any storage", configured, []string{t.TempDir()}, ""},
		{"path in another storage", configured, []string{filepath.Join(other, "users/space1")}, "not under the configured posixfs root"},
		{"a later path in another storage", configured, []string{configured, filepath.Join(other, "users")}, other},
		{"path in a storage nested inside the configured one", configured, []string{filepath.Join(nested, "users")}, nested},
		// the ignore rules compare strings, so a symlink in either path must be refused
		{"configured root through a symlink", link, []string{filepath.Join(configured, "users/space1")}, "not under the configured posixfs root"},
		{"path through a symlink", configured, []string{filepath.Join(link, "users/space1")}, "not under the configured posixfs root"},
		{"relative path", configured, []string{"users/space1"}, "not an absolute path"},
		// a user directory named indexes does not make a storage
		{"path below a directory named indexes", configured, []string{filepath.Join(configured, "users/space1/docs")}, ""},
		{"configured root that doesn't exist", filepath.Join(configured, "missing"), []string{configured}, "not accessible"},
	}
	require.NoError(t, os.MkdirAll(filepath.Join(configured, "users/space1/indexes"), 0o700))
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := checkStorageRoot(tc.configured, tc.paths)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantErr)
		})
	}

	t.Run("relative configured root", func(t *testing.T) {
		t.Chdir(filepath.Dir(configured))
		require.NoError(t, checkStorageRoot(filepath.Base(configured), []string{filepath.Join(configured, "users/space1")}))
	})
}

func newOptions(t *testing.T, root string) *options.Options {
	t.Helper()
	opts, err := options.New(map[string]any{"root": root})
	require.NoError(t, err)
	return opts
}

func TestProcessPosixFsResourcesFindsSpaces(t *testing.T) {
	root := t.TempDir()
	spaces := []string{
		"users/space1",                   // default layout
		"personal/alice-123",             // personal/{{.User.Username}}-{{.Id.OpaqueId}}
		"project/Team Space/456-spaceid", // {{.SpaceType}}/{{.SpaceName}}/{{.Id.OpaqueId}}-{{.SpaceId}}
	}
	// users/space1/indexes is a user directory without a node ID, not a nested storage
	for _, dir := range append([]string{"indexes/by-type", "indexes/by-user-id", "users/space1/docs", "users/space1/indexes", "project/Team Space/plain"}, spaces...) {
		require.NoError(t, os.MkdirAll(filepath.Join(root, dir), 0o700))
	}
	for _, s := range spaces {
		setSpaceRoot(t, filepath.Join(root, s), s)
	}
	// a space ID below a space root belongs to that space and is not a space of its own
	setSpaceRoot(t, filepath.Join(root, "users/space1/docs"), "space1")
	// the internal directories of the storage and a storage nested in it are not searched
	for _, dir := range []string{"indexes/by-type/x", "uploads/x", "changes/x", "backup/indexes", "backup/users/x"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, dir), 0o700))
		setSpaceRoot(t, filepath.Join(root, dir), dir)
	}
	require.NoError(t, os.RemoveAll(filepath.Join(root, "backup/indexes")))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "backup/indexes/by-type"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "backup/indexes/by-user-id"), 0o700))
	// a project space named indexes is a space, not a nested storage
	require.NoError(t, os.MkdirAll(filepath.Join(root, "project/indexes/789-spaceid"), 0o700))
	setSpaceRoot(t, filepath.Join(root, "project/indexes/789-spaceid"), "789-spaceid")
	// a directory copied out of a space keeps the space ID, but it is not a space root
	require.NoError(t, os.MkdirAll(filepath.Join(root, "restore/docs"), 0o700))
	require.NoError(t, xattr.Set(filepath.Join(root, "restore/docs"), prefixes.SpaceIDAttr, []byte("space1")))
	// the scan follows a symlinked layout directory outside the storage
	outside := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(outside, "carol-321"), 0o700))
	setSpaceRoot(t, filepath.Join(outside, "carol-321"), "carol-321")
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "external")))
	// a symlink back into the storage would list a space twice
	require.NoError(t, os.Symlink(filepath.Join(root, "users"), filepath.Join(root, "users-alias")))
	// purge tombstones keep their space ID and metadata directory, but are
	// skipped, both below the default template base and in a custom layout
	for _, dir := range []string{"users/.oc-purge-space2-uuid", "personal/.oc-purge-carol-456-uuid"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, dir, ".oc-nodes"), 0o700))
		setSpaceRoot(t, filepath.Join(root, dir), dir)
	}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "personal/.oc-purge-dave-uuid/.oc-nodes"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "personal/file"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "project/.oc-nodes"), nil, 0o600))
	// a space root that lost its space ID still has its metadata directory
	require.NoError(t, os.MkdirAll(filepath.Join(root, "personal/bob-789/.oc-nodes"), 0o700))

	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(root, link))
	for _, r := range []string{root, link} {
		found := []string{}
		log := zerolog.Nop()
		errs := processPosixFsResources([]string{r}, ignore.NewIgnorer(newOptions(t, r), &log), true,
			func(path string) error { found = append(found, path); return nil },
			func(path string) error { t.Errorf("unexpected entity %s", path); return nil },
		)
		require.Len(t, errs, 1)
		require.Contains(t, errs[0].Error(), filepath.Join(r, "personal/bob-789"))
		want := []string{}
		for _, s := range []string{"external/carol-321", "personal/alice-123", "project/Team Space/456-spaceid", "project/indexes/789-spaceid", "users/space1"} {
			want = append(want, filepath.Join(r, s))
		}
		require.Equal(t, want, found)
	}
}

func TestProcessPosixFsResourcesSkipsDuplicateSpaceIDs(t *testing.T) {
	root := newStorage(t, t.TempDir())
	spaces := map[string]string{
		"users/alice":       "alice",
		"backup/alice-old":  "alice", // a copy of alice's space
		"users/bob":         "bob",
		"project/.snapshot": "",
	}
	for dir, id := range spaces {
		require.NoError(t, os.MkdirAll(filepath.Join(root, dir), 0o700))
		if id != "" {
			setSpaceRoot(t, filepath.Join(root, dir), id)
		}
	}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "project/.snapshot/daily/bob"), 0o700))
	setSpaceRoot(t, filepath.Join(root, "project/.snapshot/daily/bob"), "bob")

	for _, keepGoing := range []bool{true, false} {
		found := []string{}
		log := zerolog.Nop()
		errs := processPosixFsResources([]string{root}, ignore.NewIgnorer(newOptions(t, root), &log), keepGoing,
			func(path string) error { found = append(found, path); return nil },
			func(path string) error { t.Errorf("unexpected entity %s", path); return nil },
		)
		// neither copy of a space ID is processed
		require.Empty(t, found)
		if keepGoing {
			require.Len(t, errs, 2)
			require.Contains(t, errs[1].Error(), filepath.Join(root, "project/.snapshot/daily/bob"))
			require.Contains(t, errs[1].Error(), filepath.Join(root, "users/bob"))
		} else {
			require.Len(t, errs, 1)
		}
		require.Contains(t, errs[0].Error(), filepath.Join(root, "backup/alice-old"))
		require.Contains(t, errs[0].Error(), filepath.Join(root, "users/alice"))
	}
}

func TestConsistencyIgnoresSpaceInternals(t *testing.T) {
	root := t.TempDir()
	space := filepath.Join(root, "personal/alice-123")
	for _, dir := range []string{".Trash/x", ".oc-nodes", ".oc-tmp", "docs/.Trash"} {
		require.NoError(t, os.MkdirAll(filepath.Join(space, dir), 0o700))
	}
	require.NoError(t, xattr.Set(space, prefixes.IDAttr, []byte("alice")))
	require.NoError(t, xattr.Set(space, prefixes.SpaceIDAttr, []byte("alice")))
	// a directory created through the API has the space ID as well
	require.NoError(t, xattr.Set(filepath.Join(space, "docs"), prefixes.IDAttr, []byte("docs")))
	require.NoError(t, xattr.Set(filepath.Join(space, "docs"), prefixes.SpaceIDAttr, []byte("alice")))
	log := zerolog.Nop()
	c := &consistencyChecker{ignorer: ignore.NewIgnorer(newOptions(t, root), &log)}

	for _, p := range []string{".Trash", ".Trash/x", ".oc-nodes", ".oc-tmp"} {
		require.True(t, c.isIgnored(filepath.Join(space, p)), p)
	}
	for _, p := range []string{filepath.Join(space, "docs"), filepath.Join(space, "docs/.Trash")} {
		require.False(t, c.isIgnored(p), p)
	}
}

func TestUpdateOwnerIndexFileStaysInIndexDir(t *testing.T) {
	root := t.TempDir()
	indexDir := filepath.Join(root, "indexes/by-user-id")
	space := filepath.Join(root, "users/alice")
	for _, dir := range []string{indexDir, space} {
		require.NoError(t, os.MkdirAll(dir, 0o700))
	}
	index, err := msgpack.Marshal(map[string]string{"old": "old", "keep": "keep"})
	require.NoError(t, err)
	for _, f := range []string{filepath.Join(indexDir, "alice.mpk"), filepath.Join(root, "outside.mpk")} {
		require.NoError(t, os.WriteFile(f, index, 0o600))
	}
	c := &consistencyChecker{cfg: &storageUsersConfig.Config{}}
	c.cfg.Drivers.Posix.Root = root

	require.NoError(t, xattr.Set(space, prefixes.OwnerIDAttr, []byte("alice")))
	require.NoError(t, c.updateOwnerIndexFile(space, []string{"old"}))
	rootDir, err := os.OpenRoot(root)
	require.NoError(t, err)
	defer rootDir.Close()
	data, err := rootDir.ReadFile("indexes/by-user-id/alice.mpk")
	require.NoError(t, err)
	var got map[string]string
	require.NoError(t, msgpack.Unmarshal(data, &got))
	require.Equal(t, map[string]string{"keep": "keep"}, got)

	// an owner ID that points out of the index directory is refused
	require.NoError(t, xattr.Set(space, prefixes.OwnerIDAttr, []byte("../../outside")))
	require.Error(t, c.updateOwnerIndexFile(space, []string{"old"}))
	data, err = rootDir.ReadFile("outside.mpk")
	require.NoError(t, err)
	require.Equal(t, index, data)
}
