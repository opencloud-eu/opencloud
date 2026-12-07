// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package tree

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
