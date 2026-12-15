// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

// Package movetest holds the conformance suite for moves in the storage drivers built on
// decomposedfs. Each driver runs it with an Env of its own, see DescribeMoves.
package movetest

import (
	"context"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/movetx"
)

// PermissionsFunc returns the permissions of the user on a node, or nil for the default, the
// permissions of an owner. For a node that does not exist yet, nodeID is empty.
type PermissionsFunc func(spaceID, nodeID, parentID string) *provider.ResourcePermissions

// Env is a storage of one driver, set up for the suite.
type Env interface {
	// FS is the storage. Restart replaces it.
	FS() storage.FS
	// Ctx is the context of the user that owns the personal space and manages the others.
	Ctx() context.Context
	// CreateSpace creates a space of the given type ("personal" or "project"), with the quota
	// in bytes, 0 for none, and returns the id of its root.
	CreateSpace(typ string, quota uint64) *provider.ResourceId
	// Upload stores content in the file at ref, completely, including postprocessing. An
	// upload to an existing file creates a revision.
	Upload(ref *provider.Reference, content []byte) error
	// SetPermissions changes the permissions the user gets, nil goes back to the default.
	SetPermissions(f PermissionsFunc)
	// SetMoveHook sets the hook that is called before each step of a move.
	SetMoveHook(h movetx.Hook)
	// Restart stops the storage and starts it again on the same files, like a restart of the
	// process, so that it recovers from moves that stopped in the middle.
	Restart()
	// Raw lists all files and directories of the storage that make up its state, keyed by
	// their path, with a description of their content and attributes. It leaves out the ones
	// that may change without changing the state, e.g. caches or lock files.
	Raw() map[string]string
	// NodeFiles lists the files of the storage that belong to the node in the space: its
	// metadata, revisions and blobs.
	NodeFiles(spaceID, nodeID string) []string
	// PendingMoves lists the moves that have not been completed or undone yet, e.g. the
	// journals of moves that stopped in the middle.
	PendingMoves() []string
	// Cleanup removes the storage.
	Cleanup()
}

// DiskMover is implemented by the Envs of the drivers that pick up changes made on disk,
// past the storage, like posix.
type DiskMover interface {
	// MoveOnDisk renames the node on disk, like a user of the file system would, and then
	// lets the storage pick up the change, waiting until it has.
	MoveOnDisk(src *provider.ResourceId, srcPath string, dst *provider.ResourceId, dstPath string)
}

// UnshareRecorder is implemented by the Envs that record the resources of the ResourcesUnshared
// events the storage publishes itself, e.g. for a move on disk, past the storage.
type UnshareRecorder interface {
	// Unshared lists the resources of all ResourcesUnshared events published so far.
	Unshared() []*provider.ResourceId
}
