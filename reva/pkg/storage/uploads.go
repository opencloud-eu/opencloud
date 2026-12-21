// Copyright 2018-2021 CERN
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// In applying this license, CERN does not waive the privileges and immunities
// granted to it by virtue of its status as an Intergovernmental Organization
// or submit itself to any jurisdiction.

package storage

import (
	"context"
	"time"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	tusd "github.com/tus/tusd/v2/pkg/handler"
)

type OpenUpload struct {
	SpaceID  string
	NodeID   string
	ParentID string
}

type OpenUploadsFunc func(ctx context.Context) ([]OpenUpload, error)

type openUploadsKey struct{}

func ContextSetOpenUploads(ctx context.Context, f OpenUploadsFunc) context.Context {
	return context.WithValue(ctx, openUploadsKey{}, f)
}

func ContextGetOpenUploads(ctx context.Context) OpenUploadsFunc {
	f, _ := ctx.Value(openUploadsKey{}).(OpenUploadsFunc)
	return f
}

type skipTouchPropagationKey struct{}

// ContextSkipTouchPropagation tells TouchFile not to propagate.
func ContextSkipTouchPropagation(ctx context.Context) context.Context {
	return context.WithValue(ctx, skipTouchPropagationKey{}, true)
}

// SkipTouchPropagation reports whether TouchFile should skip propagation.
func SkipTouchPropagation(ctx context.Context) bool {
	skip, _ := ctx.Value(skipTouchPropagationKey{}).(bool)
	return skip
}

// UploadSessionResolver defines the interface for FS implementations that can resolve a finished
// upload to the resource it produced, read as the upload's executant. The tus data path is
// authenticated by a transfer token that carries no user identity, so a caller there cannot stat
// the resource itself; this lets the storage driver, which knows the upload's executant, do it.
// https://github.com/opencloud-eu/opencloud/issues/2409
type UploadSessionResolver interface {
	// ResolveUpload stats the resource produced by the given finished upload and returns it
	// together with a context carrying the upload's executant identity, so the caller can derive
	// identity dependent values such as the WebDAV permissions. The upload is identified by the
	// given tus FileInfo rather than a session store lookup, so the call still works after a
	// synchronous upload has cleaned up its session.
	ResolveUpload(ctx context.Context, info tusd.FileInfo) (*provider.ResourceInfo, context.Context, error)
}

// OrphanChecker defines the interface for FS implementations that can resolve a resource's metadata.
type OrphanChecker interface {
	// IsOrphaned reports whether the referenced resource exists but its metadata is unreadable.
	IsOrphaned(ctx context.Context, ref *provider.Reference) bool
}

// NodeCreator defines the interface for FS implementations whose PrepareUpload
// creates a new file's node from UploadInfo.ParentID and Name, so an upload need
// not TouchFile it first.
type NodeCreator interface {
	// PrepareCreatesNode reports whether PrepareUpload creates a missing node.
	PrepareCreatesNode() bool
}

// UploadFinishedHandler defines the interface for FS implementations that act once an
// upload has finished: its content is committed and the node no longer marked as being
// processed by it. The coordinator calls it for every successful upload, inline or after
// postprocessing, never for one that was rolled back.
type UploadFinishedHandler interface {
	// HandleUploadFinished is called once the upload sessionID to ref has finished.
	// versionCreated reports whether the upload superseded existing content, keeping it
	// as a revision. It must not fail the upload, so it returns nothing.
	HandleUploadFinished(ctx context.Context, ref *provider.Reference, sessionID string, versionCreated bool)
}

// UploadSession is the interface that storage drivers need to return whan listing upload sessions.
type UploadSession interface {
	// ID returns the upload id
	ID() string
	// Filename returns the filename of the file
	Filename() string
	// Size returns the size of the upload
	Size() int64
	// Offset returns the current offset
	Offset() int64
	// Reference returns a reference for the file being uploaded. May be absolute id based or relative to e.g. a space root
	Reference() provider.Reference
	// Executant returns the userid of the user that created the upload
	Executant() userpb.UserId
	// SpaceOwner returns the owner of a space if set. optional
	SpaceOwner() *userpb.UserId
	// Expires returns the time when the upload can no longer be used
	Expires() time.Time

	// IsProcessing returns true if postprocessing has not finished, yet
	// The actual postprocessing state is tracked in the postprocessing service.
	IsProcessing() bool

	// Purge allows completely removing an upload.
	Purge(ctx context.Context)

	// ScanData returns the scan data for the UploadSession
	ScanData() (string, time.Time)

	// Status returns the status for the UploadSession
	Status() string
	// StatusMessage returns the status message for the UploadSession
	StatusMessage() string
}

// UploadSessionFilter can be used to filter upload sessions
type UploadSessionFilter struct {
	ID         *string
	Processing *bool
	Expired    *bool
	HasVirus   *bool
	// Orphaned filters sessions by whether their target node can still be
	// resolved. Evaluating it requires reading the node metadata of every
	// session, so it is only evaluated when set.
	Orphaned *bool
}
