// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/pkg/xattr"
	"github.com/stretchr/testify/require"
)

func TestCollectMovedNodes(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(file, nil, 0600))
	fileFails := func(errno syscall.Errno) func(path, name string) ([]byte, error) {
		return func(path, name string) ([]byte, error) {
			if path == file {
				return nil, &xattr.Error{Op: "xattr.LGet", Path: path, Name: name, Err: errno}
			}
			return []byte("folder-id"), nil
		}
	}

	t.Run("leaves out a file that has no id", func(t *testing.T) {
		nodes, err := collectMovedNodes(dir, fileFails(xattr.ENOATTR))
		require.NoError(t, err)
		require.Equal(t, []movedNode{{id: "folder-id", dir: true}}, nodes)
	})

	t.Run("fails if it cannot tell whether a file has an id", func(t *testing.T) {
		_, err := collectMovedNodes(dir, fileFails(syscall.EIO))
		require.ErrorIs(t, err, syscall.EIO)
	})
}
