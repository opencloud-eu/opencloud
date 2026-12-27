// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package movetx

import (
	"errors"
	"os"
)

// ErrExists is returned by RenameNoReplace when the target exists.
var ErrExists = errors.New("movetx: the target exists")

// RenameNoReplace renames from to to, atomically, and fails with ErrExists instead of
// replacing to if it exists. Where the operating system or the file system cannot rename
// without replacing, it checks for the target first, which leaves a short window in which a
// target created by another process could be replaced.
func RenameNoReplace(from, to string) error {
	err := renameNoReplace(from, to)
	if !errors.Is(err, errNoReplaceUnsupported) {
		return err
	}
	if _, err := os.Lstat(to); err == nil {
		return ErrExists
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.Rename(from, to)
}

var errNoReplaceUnsupported = errors.New("renaming without replacing is not supported")
