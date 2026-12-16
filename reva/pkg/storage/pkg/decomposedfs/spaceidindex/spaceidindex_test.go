// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package spaceidindex

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIndexes(t *testing.T) {
	i := New(t.TempDir(), "by-type")
	require.NoError(t, i.Init())

	names, err := i.Indexes()
	require.NoError(t, err)
	require.Empty(t, names)

	require.NoError(t, i.Add("project", "p1", "../../spaces/p1"))
	require.NoError(t, i.Add("custom", "c1", "../../spaces/c1"))
	require.NoError(t, i.Add("personal", "u1", "../../spaces/u1"))
	// only the indexes count, not lock files or anything else
	require.NoError(t, os.WriteFile(filepath.Join(i.root, i.name, "custom.mpk.mlock"), nil, 0600))
	require.NoError(t, os.Mkdir(filepath.Join(i.root, i.name, "folder.mpk"), 0700))

	names, err = i.Indexes()
	require.NoError(t, err)
	require.Equal(t, []string{"custom", "personal", "project"}, names)
}

func TestRemoveChangesNothingWithoutTheEntry(t *testing.T) {
	i := New(t.TempDir(), "by-type")
	require.NoError(t, i.Init())

	// an index that doesn't exist isn't created, nor its lock file
	require.NoError(t, i.Remove("share", "s1"))
	entries, err := os.ReadDir(filepath.Join(i.root, i.name))
	require.NoError(t, err)
	require.Empty(t, entries)

	// an index without the entry isn't rewritten
	require.NoError(t, i.Add("project", "p1", "../../spaces/p1"))
	indexPath := filepath.Join(i.root, i.name, "project.mpk")
	before, err := os.Stat(indexPath)
	require.NoError(t, err)
	require.NoError(t, i.Remove("project", "p2"))
	after, err := os.Stat(indexPath)
	require.NoError(t, err)
	// renameio replaces the file on every write, so a rewrite would show as another inode
	require.True(t, os.SameFile(before, after))

	require.NoError(t, i.Remove("project", "p1"))
	m, err := i.Load("project")
	require.NoError(t, err)
	require.Empty(t, m)
}
