// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package tree

import "github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/usermapper"

// AssimilateForTest assimilates the given path like the watcher would after a change, for tests only.
//
// Tests that need changes on disk to be picked up can start a watching test env of their
// own, or use this in a non-watching env: there, ListFolder only assimilates nodes it does
// not know yet, modifications of known files are not picked up.
//
// This file is part of package tree but only compiled for tests, so the method is
// available to the external tree_test package without being part of the API.
func (t *Tree) AssimilateForTest(path string) error {
	return t.assimilate(scanItem{Path: path})
}

// SetUserMapperForTest replaces the user mapper of the tree, for tests only: the test helpers
// always use a usermapper.NullMapper, which can't tell whether the tree switched to a group.
func (t *Tree) SetUserMapperForTest(um usermapper.Mapper) {
	t.userMapper = um
}

// SetXattrSetForTest replaces the function with which the restore of a revision sets the xattrs it
// keeps on the new file, for tests only: e.g. to fail setting an ACL, which needs a file system
// that refuses it otherwise.
func (t *Tree) SetXattrSetForTest(set func(path, name string, value []byte) error) {
	t.xattrSet = set
}
