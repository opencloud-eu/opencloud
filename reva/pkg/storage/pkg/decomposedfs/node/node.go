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

package node

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"hash/adler32"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	types "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/google/uuid"
	"github.com/opencloud-eu/opencloud/reva/internal/grpc/services/storageprovider"
	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/conversions"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/mime"
	"github.com/opencloud-eu/opencloud/reva/pkg/rhttp/datatx/metrics"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/internal/goroutinelock"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/utils/ace"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/utils/grants"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/pkg/errors"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
)

var tracer trace.Tracer

// ErrMissingParentID is returned when a node exists on disk but has no parent id,
// which means its metadata is gone and the node can no longer be resolved.
var ErrMissingParentID = errtypes.InternalError("Missing parent ID on node")

func init() {
	tracer = otel.Tracer("github.com/opencloud-eu/opencloud/reva/pkg/storage/utils/decomposedfs/node")
}

// Define keys and values used in the node metadata
const (
	LockdiscoveryKey = "lockdiscovery"
	FavoriteKey      = "http://owncloud.org/ns/favorite"
	ShareTypesKey    = "http://owncloud.org/ns/share-types"
	ChecksumsKey     = "http://owncloud.org/ns/checksums"
	UserShareType    = "0"
	QuotaKey         = "quota"

	QuotaUnlimited    = "0"
	QuotaUncalculated = "-1"
	QuotaUnknown      = "-2"

	// TrashIDDelimiter represents the characters used to separate the nodeid and the deletion time.
	TrashIDDelimiter    = ".T."
	RevisionIDDelimiter = ".REV."
	CurrentIDDelimiter  = ".CURRENT"

	// RootID defines the root node's ID
	RootID = "root"

	// ProcessingStatus is the name of the status when processing a file
	ProcessingStatus = "processing:"
)

// Blobstore defines an interface for storing blobs in a blobstore
type Blobstore interface {
	Upload(node *Node, source, copyTarget string) error
	UploadFromReader(node *Node, r io.Reader, size int64) error
	Download(node *Node) (io.ReadCloser, error)
	Delete(node *Node) error
}

// SpaceBlobstore is a Blobstore that keeps the blobs of each space apart and can copy a blob
// into another space, for moves across spaces. The copy must not change the original, nor a
// blob the other space has already: then it returns errtypes.AlreadyExists.
type SpaceBlobstore interface {
	CopyToSpace(n *Node, spaceID string) error
}

type TimeManager interface {
	// OverrideMTime overrides the mtime of the node, either on the node itself or in the given attributes, depending on the implementation
	OverrideMtime(ctx context.Context, n *Node, attrs *Attributes, mtime time.Time) error

	// MTime returns the mtime of the node
	MTime(ctx context.Context, n *Node) (time.Time, error)
	// SetMTime sets the mtime of the node
	SetMTime(ctx context.Context, n *Node, mtime *time.Time) error

	// TMTime returns the tmtime of the node
	TMTime(ctx context.Context, n *Node) (time.Time, error)
	// SetTMTime sets the tmtime of the node
	SetTMTime(ctx context.Context, n *Node, tmtime *time.Time) error

	// DTime returns the deletion time of the node
	DTime(ctx context.Context, n *Node) (time.Time, error)
	// SetDTime sets the deletion time of the node
	SetDTime(ctx context.Context, n *Node, mtime *time.Time) error
}

// Tree is used to manage a tree hierarchy
type Tree interface {
	Setup() error

	GetMD(ctx context.Context, node *Node) (os.FileInfo, error)
	ListFolder(ctx context.Context, node *Node) ([]*Node, error)
	// CreateHome(owner *userpb.UserId) (n *Node, err error)
	CreateDir(ctx context.Context, node *Node) (err error)
	TouchFile(ctx context.Context, node *Node, markprocessing bool, mtime string) error
	// CreateReference(ctx context.Context, node *Node, targetURI *url.URL) error
	Move(ctx context.Context, oldNode *Node, newNode *Node) (unshared []*provider.ResourceId, err error)
	Delete(ctx context.Context, node *Node) (err error)

	InitNewNode(ctx context.Context, n *Node, fsize uint64) (metadata.UnlockFunc, error)
	RestoreRevision(ctx context.Context, source, target metadata.MetadataNode, mtime time.Time) (err error)

	WriteBlob(node *Node, source string) error
	WriteBlobFromReader(node *Node, r io.Reader, size int64) error
	ReadBlob(node *Node) (io.ReadCloser, error)
	DeleteBlob(node *Node) error

	BuildSpaceIDIndexEntry(spaceID string) string
	ResolveSpaceIDIndexEntry(spaceID string) (string, error)

	CreateRevision(ctx context.Context, n *Node, version string) (string, error)
	// ListRevisions and DownloadRevision check no permissions: Decomposedfs checks them for the
	// requests of users, and the revision cleanup (see package revisioncleanup) lists
	// revisions on behalf of the system, e.g. in async postprocessing, where the context has
	// no user with suitable permissions.
	ListRevisions(ctx context.Context, n *Node) ([]*provider.FileVersion, error)
	// DownloadRevision gets the permissions of the user on n in rp, for the resource info.
	DownloadRevision(ctx context.Context, n *Node, revisionKey string, rp *provider.ResourcePermissions, openReaderFunc func(md *provider.ResourceInfo) bool) (*provider.ResourceInfo, io.ReadCloser, error)

	Propagate(ctx context.Context, node *Node, sizeDiff int64) (err error)

	// Shutdown stops the background work of the tree, e.g. a watcher of changes on disk, so that it starts no new
	// work, waiting at most until ctx is done. Work that is already running may still finish afterwards.
	// Decomposedfs.Shutdown calls it.
	Shutdown(ctx context.Context) error
}

// ValidateRevisionKey makes sure that revisionKey denotes a revision of n.
//
// Callers that turn a full revision key into a version for Node.DeleteRevisionUnchecked, like
// revisioncleanup.PurgeRevisionUnchecked, use it to guard against keys that would hit something
// else, as Node.DeleteRevisionUnchecked does not check permissions:
//   - a key of another node, which would delete that node's revision
//   - the bare '<nodeid>.REV.' prefix, or the node id itself: they would turn into an
//     empty version, for which Node.DeleteRevisionUnchecked deletes the node's *current* revision,
//     i.e. reverts the node to its latest revision or purges the node if there is none
//   - path separators, as the key is turned into a file path
func ValidateRevisionKey(n *Node, revisionKey string) error {
	if !strings.HasPrefix(revisionKey, n.ID+RevisionIDDelimiter) ||
		len(revisionKey) == len(n.ID+RevisionIDDelimiter) ||
		strings.ContainsAny(revisionKey, `/\`) {
		return errtypes.BadRequest(fmt.Sprintf("invalid revision key %q for node %q", revisionKey, n.ID))
	}
	return nil
}

// PathLookup defines the interface for the lookup component
type PathLookup interface {
	WithDisabledSpaces() PathLookup
	NodeFromSpaceID(ctx context.Context, spaceID string) (n *Node, err error)
	NodeFromResource(ctx context.Context, ref *provider.Reference) (*Node, error)
	NodeFromID(ctx context.Context, id *provider.ResourceId) (n *Node, err error)

	NodeIDFromParentAndName(ctx context.Context, n *Node, name string) (string, error)

	GenerateSpaceID(spaceType string, owner *userpb.User) (string, error)

	InternalRoot() string
	InternalSpaceRoot(spaceID string) string
	InternalPath(spaceID, nodeID string) string
	LockfilePaths(n *Node) []string
	VersionPath(spaceID, nodeID, version string) string
	Path(ctx context.Context, n *Node, hasPermission PermissionFunc) (path string, err error)
	MetadataBackend() metadata.Backend
	TimeManager() TimeManager
	ReadBlobIDAndSizeAttr(ctx context.Context, n metadata.MetadataNode, attrs Attributes) (string, int64, error)
	CopyMetadata(ctx context.Context, sourceNode, targetNode metadata.MetadataNode, filter func(attributeName string, value []byte) (newValue []byte, copy bool)) (err error)

	PurgeNode(n *Node) error
}

type IDCacher interface {
	CacheID(ctx context.Context, spaceID, nodeID, val string) error
	GetCachedID(ctx context.Context, spaceID, nodeID string) (string, error)
}

type BaseNode struct {
	SpaceID string
	ID      string

	// lock records which goroutine (if any) holds this node's metadata lock, so the
	// metadata backend must not (re-)acquire it when reading attributes. Ownership is
	// scoped to the acquiring goroutine: a node leaked into another goroutine reports
	// LockHeld() == false there and takes its own lock rather than riding a stale flag.
	lock goroutinelock.Lock

	lu             PathLookup
	internalPathID string
	internalPath   string
}

func NewBaseNode(spaceID, nodeID string, lu PathLookup) *BaseNode {
	return &BaseNode{
		SpaceID: spaceID,
		ID:      nodeID,
		lu:      lu,
	}
}

func (n *BaseNode) GetSpaceID() string { return n.SpaceID }
func (n *BaseNode) GetID() string      { return n.ID }

// LockHeld reports whether the calling goroutine holds this node's metadata lock.
func (n *BaseNode) LockHeld() bool { return n.lock.Held() }

// SetLockHeld records whether the calling goroutine holds this node's metadata
// lock
func (n *BaseNode) SetLockHeld(held bool) {
	if held {
		n.lock.Hold()
		return
	}
	n.lock.Release()
}

// InternalPath returns the internal path of the Node
func (n *BaseNode) InternalPath() string {
	if len(n.internalPath) > 0 && n.ID == n.internalPathID {
		return n.internalPath
	}

	n.internalPath = n.lu.InternalPath(n.SpaceID, n.ID)
	n.internalPathID = n.ID
	return n.internalPath
}

// Node represents a node in the tree and provides methods to get a Parent or Child instance
type Node struct {
	BaseNode
	ParentID  string
	Name      string
	Blobsize  int64
	BlobID    string
	owner     *userpb.UserId
	Exists    bool
	SpaceRoot *Node

	xattrsCache map[string][]byte
	disabled    *bool
	nodeType    *provider.ResourceType
}

// New returns a new instance of Node
func New(spaceID, id, parentID, name string, blobsize int64, blobID string, t provider.ResourceType, owner *userpb.UserId, lu PathLookup) *Node {
	if blobID == "" {
		blobID = uuid.New().String()
	}
	return &Node{
		BaseNode: BaseNode{
			SpaceID: spaceID,
			ID:      id,
			lu:      lu,
		},
		ParentID: parentID,
		Name:     name,
		Blobsize: blobsize,
		owner:    owner,
		BlobID:   blobID,
		nodeType: &t,
	}
}

func (n *Node) MarshalJSON() ([]byte, error) {
	return json.Marshal(&struct {
		Name     string `json:"name"`
		ID       string `json:"id"`
		SpaceID  string `json:"spaceID"`
		ParentID string `json:"parentID"`
		BlobID   string `json:"blobID"`
		BlobSize int64  `json:"blobSize"`
		Exists   bool   `json:"exists"`
	}{
		Name:     n.Name,
		ID:       n.ID,
		SpaceID:  n.SpaceID,
		ParentID: n.ParentID,
		BlobID:   n.BlobID,
		BlobSize: n.Blobsize,
		Exists:   n.Exists,
	})
}

// Type returns the node's resource type
func (n *Node) Type(ctx context.Context) provider.ResourceType {
	_, span := tracer.Start(ctx, "Type")
	defer span.End()
	if n.nodeType != nil {
		return *n.nodeType
	}

	t := provider.ResourceType_RESOURCE_TYPE_INVALID

	// Try to read from xattrs
	typeAttr, err := n.XattrInt32(ctx, prefixes.TypeAttr)
	if err == nil {
		t = provider.ResourceType(typeAttr)
		n.nodeType = &t
		return t
	}

	// Fall back to checking on disk
	fi, err := os.Lstat(n.InternalPath())
	if err != nil {
		return t
	}

	switch {
	case fi.IsDir():
		if _, err = n.Xattr(ctx, prefixes.ReferenceAttr); err == nil {
			t = provider.ResourceType_RESOURCE_TYPE_REFERENCE
		} else {
			t = provider.ResourceType_RESOURCE_TYPE_CONTAINER
		}
	case fi.Mode().IsRegular():
		t = provider.ResourceType_RESOURCE_TYPE_FILE
	case fi.Mode()&os.ModeSymlink != 0:
		t = provider.ResourceType_RESOURCE_TYPE_SYMLINK
		// TODO reference using ext attr on a symlink
		// nodeType = provider.ResourceType_RESOURCE_TYPE_REFERENCE
	}
	n.nodeType = &t
	return t
}

// SetType sets the type of the node.
func (n *Node) SetType(t provider.ResourceType) {
	n.nodeType = &t
}

// NodeMetadata writes the Node metadata to disk and allows passing additional attributes
func (n *Node) NodeMetadata(ctx context.Context) Attributes {
	attribs := Attributes{}
	attribs.SetInt64(prefixes.TypeAttr, int64(n.Type(ctx)))
	attribs.SetString(prefixes.ParentidAttr, n.ParentID)
	attribs.SetString(prefixes.NameAttr, n.Name)
	if n.Type(ctx) == provider.ResourceType_RESOURCE_TYPE_FILE {
		attribs.SetString(prefixes.BlobIDAttr, n.BlobID)
		attribs.SetInt64(prefixes.BlobsizeAttr, n.Blobsize)
	}
	return attribs
}

// SetOwner sets the space owner on the node
func (n *Node) SetOwner(owner *userpb.UserId) {
	n.SpaceRoot.owner = owner
}

// SpaceOwnerOrManager returns the space owner of the space. If no owner is set
// one of the space managers is returned instead.
func (n *Node) SpaceOwnerOrManager(ctx context.Context) *userpb.UserId {
	owner := n.Owner()
	if owner != nil && owner.Type != userpb.UserType_USER_TYPE_SPACE_OWNER {
		return owner
	}

	// We don't have an owner set. Find a manager instead.
	grants, err := n.SpaceRoot.ListGrants(ctx)
	if err != nil {
		return nil
	}
	for _, grant := range grants {
		if grant.Permissions.Stat && grant.Permissions.ListContainer && grant.Permissions.InitiateFileDownload {
			return grant.GetGrantee().GetUserId()
		}
	}

	return nil
}

func LockAndReadNode(ctx context.Context, lu PathLookup, spaceID, nodeID, internalPath string, canListDisabledSpace bool, spaceRoot *Node, skipParentCheck bool) (*Node, metadata.UnlockFunc, error) {
	ctx, span := tracer.Start(ctx, "LockAndReadNode")
	defer span.End()

	// validate before the lock file is created from the ids
	if !IsValidID(spaceID) || !IsValidID(nodeID) {
		return nil, nil, errtypes.NotFound(nodeID)
	}

	_, subspan := tracer.Start(ctx, "MetadataBackend.Lock")
	bn := NewBaseNode(spaceID, nodeID, lu)
	unlock, err := lu.MetadataBackend().Lock(bn)
	subspan.End()
	if err != nil {
		return nil, nil, err
	}

	// Callers lock a node to read, modify and write its metadata. Drop its cache
	// entry, because another process (e.g. 'opencloud posixfs scan') can have
	// changed the metadata on disk without updating our cache. A spaceRoot
	// passed in by the caller keeps its own node-level xattrs cache.
	if err := lu.MetadataBackend().InvalidateCache(ctx, bn); err != nil {
		appctx.GetLogger(ctx).Warn().Err(err).Str("spaceid", spaceID).Str("nodeid", nodeID).Msg("could not invalidate the metadata cache of a locked node")
	}

	n, err := readNode(ctx, lu, spaceID, nodeID, internalPath, canListDisabledSpace, spaceRoot, skipParentCheck, true)
	if err != nil {
		_ = unlock()
		return nil, nil, err
	}
	if !n.Exists {
		_ = unlock()
		return n, nil, errtypes.NotFound(filepath.Join(n.ParentID, n.Name))
	}

	n.SetLockHeld(true)
	return n, func() error {
		n.SetLockHeld(false)
		return unlock()
	}, nil
}

// IsValidID returns false for ids that cannot be turned into a path below the
// space root: ids containing a path separator, a NUL byte or "..". Ids are
// opaque but come from the client, e.g. as the parent of a new file, and the
// revision suffix after RevisionIDDelimiter is appended to the node path as is.
func IsValidID(id string) bool {
	return !strings.ContainsAny(id, "/\x00") && !strings.Contains(id, "..")
}

// ReadNode creates a new instance from an id and checks if it exists
func ReadNode(ctx context.Context, lu PathLookup, spaceID, nodeID, internalPath string, canListDisabledSpace bool, spaceRoot *Node, skipParentCheck bool) (*Node, error) {
	return readNode(ctx, lu, spaceID, nodeID, internalPath, canListDisabledSpace, spaceRoot, skipParentCheck, false)
}

// readNode reads a node by its id. When alreadyLocked is true the caller already
// holds the node's metadata lock, so the attributes are read without re-acquiring it
// (which would dead-lock e.g. the hybrid backend).
func readNode(ctx context.Context, lu PathLookup, spaceID, nodeID, internalPath string, canListDisabledSpace bool, spaceRoot *Node, skipParentCheck bool, alreadyLocked bool) (*Node, error) {
	ctx, span := tracer.Start(ctx, "ReadNode")
	defer span.End()
	var err error

	// the ids become path segments below the space root, a separator in them
	// would make the path leave the node directory while the permissions are
	// checked on the node named before the revision delimiter
	if !IsValidID(spaceID) || !IsValidID(nodeID) {
		return nil, errtypes.NotFound(nodeID)
	}

	if spaceRoot == nil {
		// read space root
		spaceRoot = &Node{
			BaseNode: BaseNode{
				SpaceID: spaceID,
				lu:      lu,
				ID:      spaceID,
			},
		}
		spaceRoot.SpaceRoot = spaceRoot
		if alreadyLocked && nodeID == spaceID {
			spaceRoot.SetLockHeld(true)
		}

		// If we hold the lock on the space root itself, prime its attribute cache
		// through the no-lock path so the owner/name/disabled reads below do not try
		// to re-acquire the already-held lock and self-deadlock.
		if alreadyLocked && nodeID == spaceID {
			_, err = spaceRoot.Xattrs(ctx)
			switch {
			case metadata.IsNotExist(err):
				return spaceRoot, nil // swallow not found, the node defaults to exists = false
			case err != nil:
				return nil, err
			}
		}

		spaceRoot.owner, err = spaceRoot.readOwner(ctx)
		switch {
		case metadata.IsNotExist(err):
			return spaceRoot, nil // swallow not found, the node defaults to exists = false
		case err != nil:
			return nil, err
		}
		spaceRoot.Exists = true

		// lookup name in extended attributes
		spaceRoot.Name, err = spaceRoot.XattrString(ctx, prefixes.NameAttr)
		if err != nil {
			return nil, err
		}
	}

	// TODO ReadNode should not check permissions
	if !canListDisabledSpace && spaceRoot.IsDisabled(ctx) {
		// no permission = not found
		return nil, errtypes.NotFound(spaceID)
	}

	// if current user cannot stat the root return not found?
	// no for shares the root might be a different resource

	// check if this is a space root
	if spaceID == nodeID {
		return spaceRoot, nil
	}

	// are we reading a revision?
	revisionSuffix := ""
	if strings.Contains(nodeID, RevisionIDDelimiter) {
		// verify revision key format
		kp := strings.SplitN(nodeID, RevisionIDDelimiter, 2)
		if len(kp) == 2 {
			// use the actual node for the metadata lookup
			nodeID = kp[0]
			// remember revision for blob metadata
			revisionSuffix = kp[1]
		}
	}

	// read node
	n := &Node{
		BaseNode: BaseNode{
			SpaceID: spaceID,
			lu:      lu,
			ID:      nodeID,
		},
		SpaceRoot: spaceRoot,
	}
	if alreadyLocked {
		n.SetLockHeld(true)
	}
	if internalPath != "" {
		n.internalPath = internalPath
	}

	// append back revision to nodeid, even when returning a not existing node
	defer func() {
		// when returning errors n is nil
		if n != nil && revisionSuffix != "" {
			n.ID += RevisionIDDelimiter + revisionSuffix
		}
	}()

	var attrs Attributes
	attrs, err = n.Xattrs(ctx)
	switch {
	case metadata.IsNotExist(err):
		return n, nil // swallow not found, the node defaults to exists = false
	case err != nil:
		return nil, err
	}
	n.Exists = true

	n.Name = attrs.String(prefixes.NameAttr)
	n.ParentID = attrs.String(prefixes.ParentidAttr)
	if n.ParentID == "" {
		d, _ := os.ReadFile(lu.MetadataBackend().MetadataPath(n))
		if _, ok := lu.MetadataBackend().(metadata.MessagePackBackend); ok {
			appctx.GetLogger(ctx).Error().Str("path", n.InternalPath()).Str("nodeid", n.ID).Interface("attrs", attrs).Bytes("messagepack", d).Msg("missing parent id")
		}
		return nil, ErrMissingParentID
	}

	if n.Type(ctx) == provider.ResourceType_RESOURCE_TYPE_FILE {
		if revisionSuffix == "" {
			var (
				idOk, sizeOk bool
				d            []byte
				err          error
			)

			if d, idOk = attrs[prefixes.BlobIDAttr]; idOk {
				n.BlobID = string(d)
			}
			if d, sizeOk = attrs[prefixes.BlobsizeAttr]; sizeOk {
				n.Blobsize, err = strconv.ParseInt(string(d), 10, 64)
			}
			if err != nil || !idOk || !sizeOk {
				n.BlobID, n.Blobsize, err = lu.ReadBlobIDAndSizeAttr(ctx, n, attrs)
				if err != nil {
					return nil, err
				}
			}
		} else {
			versionNode := NewBaseNode(spaceID, nodeID+RevisionIDDelimiter+revisionSuffix, lu)
			n.BlobID, n.Blobsize, err = lu.ReadBlobIDAndSizeAttr(ctx, versionNode, nil)
			if err != nil {
				return nil, err
			}
		}
	}

	return n, nil
}

// Child returns the child node with the given name
func (n *Node) Child(ctx context.Context, name string) (*Node, error) {
	ctx, span := tracer.Start(ctx, "Child")
	defer span.End()

	spaceID := n.SpaceID
	if spaceID == "" && n.ParentID == "root" {
		spaceID = n.ID
	} else if n.SpaceRoot != nil {
		spaceID = n.SpaceRoot.ID
	}
	c := &Node{
		BaseNode: BaseNode{
			SpaceID: spaceID,
			lu:      n.lu,
		},
		ParentID:  n.ID,
		Name:      name,
		SpaceRoot: n.SpaceRoot,
	}

	nodeID, err := n.lu.NodeIDFromParentAndName(ctx, n, name)
	switch {
	case metadata.IsNotExist(err) || metadata.IsNotDir(err):
		return c, nil // if the file does not exist we return a node that has Exists = false
	case err != nil:
		return nil, err
	}

	readNode, err := ReadNode(ctx, n.lu, spaceID, nodeID, filepath.Join(n.internalPath, name), false, n.SpaceRoot, true)
	if err != nil {
		return nil, errors.Wrap(err, "could not read child node")
	}
	if !readNode.Exists {
		// if the node does not exist we return the manually crafted node instead which contains more
		// information than the read node, e.g. the parent id and the name
		return c, nil
	}

	return readNode, nil
}

// Parent returns the parent node
func (n *Node) Parent(ctx context.Context) (*Node, error) {
	_, span := tracer.Start(ctx, "Parent")
	defer span.End()
	if n.ParentID == "" {
		return nil, fmt.Errorf("decomposedfs: root has no parent")
	}
	p := &Node{
		BaseNode: BaseNode{
			SpaceID: n.SpaceID,
			lu:      n.lu,
			ID:      n.ParentID,
		},
		SpaceRoot: n.SpaceRoot,
	}

	attrs, err := p.Xattrs(ctx)
	switch {
	case metadata.IsNotExist(err):
		return p, nil // swallow not found, the node defaults to exists = false
	case err != nil:
		return nil, err
	}
	p.Exists = true

	p.Name = attrs.String(prefixes.NameAttr)
	p.ParentID = attrs.String(prefixes.ParentidAttr)

	return p, err
}

// Owner returns the space owner
func (n *Node) Owner() *userpb.UserId {
	return n.SpaceRoot.owner
}

// readOwner reads the owner from the extended attributes of the space root
// in case either owner id or owner idp are unset we return an error and an empty owner object
func (n *Node) readOwner(ctx context.Context) (*userpb.UserId, error) {
	owner := &userpb.UserId{}

	// lookup parent id in extended attributes
	var attr string
	var err error
	// lookup ID in extended attributes
	attr, err = n.SpaceRoot.XattrString(ctx, prefixes.OwnerIDAttr)
	switch {
	case err == nil:
		owner.OpaqueId = attr
	case metadata.IsAttrUnset(err):
		// ignore
	default:
		return nil, err
	}

	// lookup IDP in extended attributes
	attr, err = n.SpaceRoot.XattrString(ctx, prefixes.OwnerIDPAttr)
	switch {
	case err == nil:
		owner.Idp = attr
	case metadata.IsAttrUnset(err):
		// ignore
	default:
		return nil, err
	}

	// lookup Tenant in extended attributes
	attr, err = n.SpaceRoot.XattrString(ctx, prefixes.SpaceTenantIDAttr)
	switch {
	case err == nil:
		owner.TenantId = attr
	case metadata.IsAttrUnset(err):
		// ignore
	default:
		return nil, err
	}

	// lookup type in extended attributes
	attr, err = n.SpaceRoot.XattrString(ctx, prefixes.OwnerTypeAttr)
	switch {
	case err == nil:
		owner.Type = utils.UserTypeMap(attr)
	case metadata.IsAttrUnset(err):
		// ignore
	default:
		return nil, err
	}

	// owner is an optional property
	if owner.Idp == "" && owner.OpaqueId == "" {
		return nil, nil
	}
	return owner, nil
}

// PermissionSet returns the permission set and an accessDenied flag
// for the current user
// the parent nodes are not taken into account
// accessDenied is separate from the resource permissions
// because we only support full denials
func (n *Node) PermissionSet(ctx context.Context) (*provider.ResourcePermissions, bool) {
	u, ok := ctxpkg.ContextGetUser(ctx)
	if !ok {
		appctx.GetLogger(ctx).Debug().Str("spaceid", n.SpaceID).Str("nodeid", n.ID).Msg("no user in context, returning default permissions")
		return NoPermissions(), false
	}
	if utils.UserEqual(u.Id, n.SpaceRoot.Owner()) {
		return OwnerPermissions(), false
	}
	// read the permissions for the current user from the acls of the current node
	if np, accessDenied, err := n.ReadUserPermissions(ctx, u); err == nil {
		return np, accessDenied
	}
	// be defensive, we could have access via another grant
	return NoPermissions(), true
}

// ParentPath returns the internal path of the parent of the current node
func (n *Node) ParentPath() string {
	return n.lu.InternalPath(n.SpaceID, n.ParentID)
}

// LockfilePaths returns the paths(s) to the lockfile of the node
// Returning multiple paths allows for supporting legacy lockfiles
// while migrating to a new lockfile scheme. The first element is always the
// path to use for new locks.
// In the future only one path should remain at which point the function can return a single string.
func (n *Node) LockFilePaths() []string {
	return n.lu.LockfilePaths(n)
}

// CalculateEtag returns a hash of fileid + tmtime (or mtime)
func CalculateEtag(id string, tmTime time.Time) (string, error) {
	h := md5.New()
	if _, err := io.WriteString(h, id); err != nil {
		return "", err
	}
	/* TODO we could strengthen the etag by adding the blobid, but then all etags would change. we would need a legacy etag check as well
	if _, err := io.WriteString(h, n.BlobID); err != nil {
		return "", err
	}
	*/
	if tb, err := tmTime.UTC().MarshalBinary(); err == nil {
		if _, err := h.Write(tb); err != nil {
			return "", err
		}
	} else {
		return "", err
	}
	return fmt.Sprintf(`"%x"`, h.Sum(nil)), nil
}

// SetMtimeString sets the mtime and atime of a node to the unixtime parsed from the given string
func (n *Node) SetMtimeString(ctx context.Context, mtime string) error {
	mt, err := utils.MTimeToTime(mtime)
	if err != nil {
		return err
	}
	return n.SetMtime(ctx, &mt)
}

// SetMTime writes the UTC mtime to the extended attributes or removes the attribute if nil is passed
func (n *Node) SetMtime(ctx context.Context, t *time.Time) (err error) {
	if t == nil {
		return n.RemoveXattr(ctx, prefixes.MTimeAttr)
	}
	return n.SetXattrString(ctx, prefixes.MTimeAttr, t.UTC().Format(time.RFC3339Nano))
}

// SetEtag sets the temporary etag of a node if it differs from the current etag
func (n *Node) SetEtag(ctx context.Context, val string) (err error) {
	sublog := appctx.GetLogger(ctx).With().Str("spaceid", n.SpaceID).Str("nodeid", n.ID).Logger()
	var tmTime time.Time
	if tmTime, err = n.GetTMTime(ctx); err != nil {
		return
	}
	var etag string
	if etag, err = CalculateEtag(n.ID, tmTime); err != nil {
		return
	}

	// sanitize etag
	val = fmt.Sprintf("\"%s\"", strings.Trim(val, "\""))
	if etag == val {
		sublog.Debug().
			Str("etag", val).
			Msg("ignoring request to update identical etag")
		return nil
	}
	// etag is only valid until the calculated etag changes, is part of propagation
	return n.SetXattrString(ctx, prefixes.TmpEtagAttr, val)
}

// SetFavorite sets the favorite for the current user
func (n *Node) SetFavorite(ctx context.Context, uid *userpb.UserId) error {
	// the favorite flag is specific to the user, so we need to incorporate the userid
	fa := prefixes.FavoriteKey(uid)
	return n.SetXattrString(ctx, fa, "1")
}

// UnsetFavorite unsets the favorite for the current user
func (n *Node) UnsetFavorite(ctx context.Context, uid *userpb.UserId) error {
	// the favorite flag is specific to the user, so we need to incorporate the userid
	fa := prefixes.FavoriteKey(uid)
	return n.RemoveXattr(ctx, fa)
}

// IsDir returns true if the node is a directory
func (n *Node) IsDir(ctx context.Context) bool {
	attr, _ := n.XattrInt32(ctx, prefixes.TypeAttr)
	return attr == int32(provider.ResourceType_RESOURCE_TYPE_CONTAINER)
}

// AsResourceInfo return the node as CS3 ResourceInfo
func (n *Node) AsResourceInfo(ctx context.Context, rp *provider.ResourcePermissions, mdKeys, fieldMask []string, returnBasename bool) (ri *provider.ResourceInfo, err error) {
	sublog := appctx.GetLogger(ctx).With().Str("spaceid", n.SpaceID).Str("nodeid", n.ID).Logger()

	var fn string
	nodeType := n.Type(ctx)

	var target string
	if nodeType == provider.ResourceType_RESOURCE_TYPE_REFERENCE {
		target, _ = n.XattrString(ctx, prefixes.ReferenceAttr)
	}

	id := &provider.ResourceId{SpaceId: n.SpaceID, OpaqueId: n.ID}

	switch {
	case n.IsSpaceRoot(ctx):
		fn = "." // space roots do not have a path as they are referencing themselves
	case returnBasename:
		fn = n.Name
	default:
		fn, err = n.lu.Path(ctx, n, NoCheck)
		if err != nil {
			return nil, err
		}
	}

	ri = &provider.ResourceInfo{
		Id:            id,
		Path:          fn,
		Type:          nodeType,
		MimeType:      mime.Detect(nodeType == provider.ResourceType_RESOURCE_TYPE_CONTAINER, fn),
		Size:          uint64(n.Blobsize),
		Target:        target,
		PermissionSet: rp,
		Owner:         n.Owner(),
		ParentId: &provider.ResourceId{
			SpaceId:  n.SpaceID,
			OpaqueId: n.ParentID,
		},
		Name: n.Name,
	}

	if n.IsProcessing(ctx) {
		ri.Opaque = utils.AppendPlainToOpaque(ri.Opaque, "status", "processing")
	}

	if nodeType == provider.ResourceType_RESOURCE_TYPE_CONTAINER {
		ts, err := n.GetTreeSize(ctx)
		if err == nil {
			ri.Size = ts
		} else {
			ri.Size = 0 // make dirs always return 0 if it is unknown
			sublog.Debug().Err(err).Msg("could not read treesize")
		}
	}

	// TODO make etag of files use fileid and checksum

	var tmTime time.Time
	if tmTime, err = n.GetTMTime(ctx); err != nil {
		sublog.Debug().Err(err).Msg("could not get tmtime")
	}

	// use temporary etag if it is set
	if b, err := n.XattrString(ctx, prefixes.TmpEtagAttr); err == nil && b != "" {
		ri.Etag = fmt.Sprintf(`"%x"`, b)
	} else if ri.Etag, err = CalculateEtag(n.ID, tmTime); err != nil {
		sublog.Debug().Err(err).Msg("could not calculate etag")
	}

	// mtime uses tmtime if present
	// TODO expose mtime and tmtime separately?
	un := tmTime.UnixNano()
	ri.Mtime = &types.Timestamp{
		Seconds: uint64(un / 1000000000),
		Nanos:   uint32(un % 1000000000),
	}

	mdKeysMap := make(map[string]struct{})
	for _, k := range mdKeys {
		mdKeysMap[k] = struct{}{}
	}

	var returnAllMetadata bool
	if _, ok := mdKeysMap["*"]; len(mdKeys) == 0 || ok {
		returnAllMetadata = true
	}

	metadata := map[string]string{}

	fieldMaskKeysMap := make(map[string]struct{})
	for _, k := range fieldMask {
		fieldMaskKeysMap[k] = struct{}{}
	}

	var returnAllFields bool
	if _, ok := fieldMaskKeysMap["*"]; len(fieldMask) == 0 || ok {
		returnAllFields = true
	}

	// read favorite flag for the current user
	if _, ok := mdKeysMap[FavoriteKey]; returnAllMetadata || ok {
		if u, ok := ctxpkg.ContextGetUser(ctx); ok {
			// the favorite flag is specific to the user, so we need to incorporate the userid
			if uid := u.GetId(); uid != nil {
				fa := prefixes.FavoriteKey(uid)
				if val, err := n.XattrString(ctx, fa); err == nil && val == "1" {
					sublog.Debug().
						Str("favorite", fa).
						Msg("found favorite flag")
					metadata[FavoriteKey] = val
				}
			} else {
				sublog.Error().Err(errtypes.UserRequired("userrequired")).Msg("user has no id")
			}
		} else {
			sublog.Error().Err(errtypes.UserRequired("userrequired")).Msg("error getting user from ctx")
		}
	}

	// read favorites
	if err = readFavoritesIntoOpaque(ctx, n, ri); err != nil {
		sublog.Debug().Err(err).Msg("error reading favorites")
	}

	// read locks
	// FIXME move to fieldmask
	if _, ok := mdKeysMap[LockdiscoveryKey]; returnAllMetadata || ok {
		if n.hasLocks(ctx) {
			err = readLocksIntoOpaque(ctx, n, ri)
			if err != nil {
				sublog.Debug().Err(errtypes.InternalError("lockfail")).Msg("error reading locks")
			}
		}
	}

	// share indicator
	if _, ok := fieldMaskKeysMap["share-types"]; returnAllFields || ok {
		granteeTypes, hasGuestShares := n.getGranteeTypes(ctx)
		if len(granteeTypes) > 0 || hasGuestShares {
			// TODO add optional property to CS3 ResourceInfo to transport grants?
			var s strings.Builder
			first := true
			for _, t := range granteeTypes {
				if !first {
					s.WriteString(",")
				} else {
					first = false
				}
				s.WriteString(strconv.Itoa(int(t)))
			}
			if hasGuestShares {
				if !first {
					s.WriteString(",")
				}
				s.WriteString(strconv.Itoa(int(conversions.ShareTypeEmail)))
			}
			ri.Opaque = utils.AppendPlainToOpaque(ri.Opaque, "share-types", s.String())
		}
	}

	// grants on the node and its ancestors, which tell who has access to it through a share.
	// Only service accounts get them, users must not learn about grants on ancestors.
	if _, ok := fieldMaskKeysMap[utils.AncestorGrantsKey]; ok && isServiceAccount(ctx) {
		if grants, err := n.ancestorGrants(ctx); err != nil {
			sublog.Error().Err(err).Msg("could not read ancestor grants")
		} else if ri.Opaque, err = utils.AppendGrantsToOpaque(ri.Opaque, utils.AncestorGrantsKey, grants); err != nil {
			sublog.Error().Err(err).Msg("could not add ancestor grants")
		}
	}

	// checksums
	// FIXME move to fieldmask
	if _, ok := mdKeysMap[ChecksumsKey]; (nodeType == provider.ResourceType_RESOURCE_TYPE_FILE) && (returnAllMetadata || ok) {
		// TODO which checksum was requested? sha1 adler32 or md5? for now hardcode sha1?
		// TODO make ResourceInfo carry multiple checksums
		n.readChecksumIntoResourceChecksum(ctx, storageprovider.XSSHA1, ri)
		n.readChecksumIntoOpaque(ctx, storageprovider.XSMD5, ri)
		n.readChecksumIntoOpaque(ctx, storageprovider.XSAdler32, ri)
	}
	// quota
	// FIXME move to fieldmask
	if _, ok := mdKeysMap[QuotaKey]; (nodeType == provider.ResourceType_RESOURCE_TYPE_CONTAINER) && returnAllMetadata || ok {
		if n.SpaceRoot != nil && n.SpaceRoot.InternalPath() != "" {
			n.SpaceRoot.readQuotaIntoOpaque(ctx, ri)
		}
	}

	// only read the requested metadata attributes
	attrs, err := n.Xattrs(ctx)
	if err != nil {
		sublog.Error().Err(err).Msg("error getting list of extended attributes")
	} else {
		for key, value := range attrs {
			// filter out non-custom properties
			if !strings.HasPrefix(key, prefixes.MetadataPrefix) {
				continue
			}
			// only read when key was requested
			k := key[len(prefixes.MetadataPrefix):]
			if _, ok := mdKeysMap[k]; returnAllMetadata || ok {
				metadata[k] = string(value)
			}

		}
	}
	ri.ArbitraryMetadata = &provider.ArbitraryMetadata{
		Metadata: metadata,
	}

	// add virusscan information
	if scanned, _, date := n.ScanData(ctx); scanned {
		ri.Opaque = utils.AppendPlainToOpaque(ri.Opaque, "scantime", date.Format(time.RFC3339Nano))
	}

	sublog.Trace().
		Interface("ri", ri).
		Msg("AsResourceInfo")

	return ri, nil
}

func (n *Node) readChecksumIntoResourceChecksum(ctx context.Context, algo string, ri *provider.ResourceInfo) {
	v, err := n.Xattr(ctx, prefixes.ChecksumPrefix+algo)
	switch {
	case err == nil:
		ri.Checksum = &provider.ResourceChecksum{
			Type: storageprovider.PKG2GRPCXS(algo),
			Sum:  hex.EncodeToString(v),
		}
	case metadata.IsAttrUnset(err):
		appctx.GetLogger(ctx).Debug().Str("spaceid", n.SpaceID).Str("nodeid", n.ID).Str("nodepath", n.InternalPath()).Str("algorithm", algo).Msg("checksum not set")
	default:
		appctx.GetLogger(ctx).Error().Err(err).Str("spaceid", n.SpaceID).Str("nodeid", n.ID).Str("nodepath", n.InternalPath()).Str("algorithm", algo).Msg("could not read checksum")
	}
}

func (n *Node) readChecksumIntoOpaque(ctx context.Context, algo string, ri *provider.ResourceInfo) {
	v, err := n.Xattr(ctx, prefixes.ChecksumPrefix+algo)
	switch {
	case err == nil:
		if ri.Opaque == nil {
			ri.Opaque = &types.Opaque{
				Map: map[string]*types.OpaqueEntry{},
			}
		}
		ri.Opaque.Map[algo] = &types.OpaqueEntry{
			Decoder: "plain",
			Value:   []byte(hex.EncodeToString(v)),
		}
	case metadata.IsAttrUnset(err):
		appctx.GetLogger(ctx).Debug().Str("spaceid", n.SpaceID).Str("nodeid", n.ID).Str("nodepath", n.InternalPath()).Str("algorithm", algo).Msg("checksum not set")
	default:
		appctx.GetLogger(ctx).Error().Err(err).Str("spaceid", n.SpaceID).Str("nodeid", n.ID).Str("nodepath", n.InternalPath()).Str("algorithm", algo).Msg("could not read checksum")
	}
}

// quota is always stored on the root node
func (n *Node) readQuotaIntoOpaque(ctx context.Context, ri *provider.ResourceInfo) {
	v, err := n.XattrString(ctx, prefixes.QuotaAttr)
	switch {
	case err == nil:
		// make sure we have a proper signed int
		// we use the same magic numbers to indicate:
		// -1 = uncalculated
		// -2 = unknown
		// -3 = unlimited
		if _, err := strconv.ParseInt(v, 10, 64); err == nil {
			if ri.Opaque == nil {
				ri.Opaque = &types.Opaque{
					Map: map[string]*types.OpaqueEntry{},
				}
			}
			ri.Opaque.Map[QuotaKey] = &types.OpaqueEntry{
				Decoder: "plain",
				Value:   []byte(v),
			}
		} else {
			appctx.GetLogger(ctx).Error().Err(err).Str("spaceid", n.SpaceID).Str("nodeid", n.ID).Str("nodepath", n.InternalPath()).Str("quota", v).Msg("malformed quota")
		}
	case metadata.IsAttrUnset(err):
		appctx.GetLogger(ctx).Trace().Str("spaceid", n.SpaceID).Str("nodeid", n.ID).Str("nodepath", n.InternalPath()).Msg("quota not set")
	default:
		appctx.GetLogger(ctx).Error().Err(err).Str("spaceid", n.SpaceID).Str("nodeid", n.ID).Str("nodepath", n.InternalPath()).Msg("could not read quota")
	}
}

// HasPropagation checks if the propagation attribute exists and is set to "1"
func (n *Node) HasPropagation(ctx context.Context) (propagation bool) {
	if b, err := n.XattrString(ctx, prefixes.PropagationAttr); err == nil {
		return b == "1"
	}
	return false
}

// IsDisabled returns true when the node has a dmtime attribute set
// only used to check if a space is disabled
// FIXME confusing with the trash logic
func (n *Node) IsDisabled(ctx context.Context) bool {
	if n.disabled != nil {
		return *n.disabled
	}
	if _, err := n.GetDTime(ctx); err == nil {
		v := true
		n.disabled = &v
	} else {
		v := false
		n.disabled = &v
	}
	return *n.disabled
}

// GetTreeSize reads the treesize from the extended attributes
func (n *Node) GetTreeSize(ctx context.Context) (treesize uint64, err error) {
	ctx, span := tracer.Start(ctx, "GetTreeSize")
	defer span.End()
	s, err := n.XattrUint64(ctx, prefixes.TreesizeAttr)
	if err != nil {
		return 0, err
	}
	return s, nil
}

// SetTreeSize writes the treesize to the extended attributes
func (n *Node) SetTreeSize(ctx context.Context, ts uint64) (err error) {
	return n.SetXattrString(ctx, prefixes.TreesizeAttr, strconv.FormatUint(ts, 10))
}

// GetBlobSize reads the blobsize from the extended attributes
func (n *Node) GetBlobSize(ctx context.Context) (treesize uint64, err error) {
	s, err := n.XattrInt64(ctx, prefixes.BlobsizeAttr)
	if err != nil {
		return 0, err
	}
	return uint64(s), nil
}

func isGrantExpired(g *provider.Grant) bool {
	if g == nil || g.Expiration == nil {
		return false
	}
	return time.Now().After(time.Unix(int64(g.Expiration.Seconds), int64(g.Expiration.Nanos)))
}

// ReadUserPermissions will assemble the permissions for the current user on the given node without parent nodes
// we indicate if the access was denied by setting a grant with no permissions
func (n *Node) ReadUserPermissions(ctx context.Context, u *userpb.User) (ap *provider.ResourcePermissions, accessDenied bool, err error) {
	// check if the current user is the owner
	if utils.UserEqual(u.Id, n.Owner()) {
		appctx.GetLogger(ctx).Debug().Str("spaceid", n.SpaceID).Str("nodeid", n.ID).Msg("user is owner, returning owner permissions")
		return OwnerPermissions(), false, nil
	}

	ap = &provider.ResourcePermissions{}

	// for an efficient group lookup convert the list of groups to a map
	// groups are just strings ... groupnames ... or group ids ??? AAARGH !!!
	groupsMap := make(map[string]bool, len(u.Groups))
	for i := range u.Groups {
		groupsMap[u.Groups[i]] = true
	}

	var g *provider.Grant

	// we read all grantees from the node
	var grantees []string
	if grantees, err = n.ListGrantees(ctx); err != nil {
		appctx.GetLogger(ctx).Error().Err(err).Str("spaceid", n.SpaceID).Str("nodeid", n.ID).Msg("error listing grantees")
		return NoPermissions(), true, err
	}

	// instead of making n getxattr syscalls we are going to list the acls and filter them here
	// we have two options here:
	// 1. we can start iterating over the acls / grants on the node or
	// 2. we can iterate over the number of groups
	// The current implementation tries to be defensive for cases where users have hundreds or thousands of groups, so we iterate over the existing acls.
	userace := prefixes.GrantPrefix + ace.UserAce(u.Id)
	userFound := false
	for i := range grantees {
		switch {
		// we only need to find the user once
		case !userFound && grantees[i] == userace:
			g, err = n.ReadGrant(ctx, grantees[i])
		case strings.HasPrefix(grantees[i], prefixes.GrantGroupAcePrefix): // only check group grantees
			gr := strings.TrimPrefix(grantees[i], prefixes.GrantGroupAcePrefix)
			if groupsMap[gr] {
				g, err = n.ReadGrant(ctx, grantees[i])
			} else {
				// no need to check attribute
				continue
			}
		default:
			// no need to check attribute
			continue
		}

		switch {
		case err == nil:
			if isGrantExpired(g) {
				continue
			}

			// If all permissions are set to false we have a deny grant
			if grants.PermissionsEqual(g.Permissions, &provider.ResourcePermissions{}) {
				return NoPermissions(), true, nil
			}
			AddPermissions(ap, g.GetPermissions())
		case metadata.IsAttrUnset(err):
			appctx.GetLogger(ctx).Error().Err(err).Str("spaceid", n.SpaceID).Str("nodeid", n.ID).Str("path", n.InternalPath()).Str("grant", grantees[i]).Interface("grantees", grantees).Msg("grant vanished from node after listing")
			// continue with next segment
		default:
			// We cannot tell whether an unreadable grant is a denial, so fail
			// closed. Returning the error would not deny anything: callers log it
			// and continue with the next segment.
			appctx.GetLogger(ctx).Error().Err(err).Str("spaceid", n.SpaceID).Str("nodeid", n.ID).Str("path", n.InternalPath()).Str("grant", grantees[i]).Msg("error reading permissions, denying access")
			return NoPermissions(), true, nil
		}
	}

	appctx.GetLogger(ctx).Trace().Interface("permissions", ap).Str("spaceid", n.SpaceID).Str("nodeid", n.ID).Interface("user", u).Msg("returning aggregated permissions")
	return ap, false, nil
}

// IsDenied checks if the node was denied to that user
func (n *Node) IsDenied(ctx context.Context) bool {
	gs, err := n.ListGrants(ctx)
	if err != nil {
		// be paranoid, resource is denied
		return true
	}

	u := ctxpkg.ContextMustGetUser(ctx)
	isExecutant := func(g *provider.Grantee) bool {
		switch g.GetType() {
		case provider.GranteeType_GRANTEE_TYPE_USER:
			return utils.UserIDEqual(g.GetUserId(), u.GetId())
		case provider.GranteeType_GRANTEE_TYPE_GROUP:
			// check gid
			gid := g.GetGroupId().GetOpaqueId()
			for _, group := range u.Groups {
				if gid == group {
					return true
				}

			}
			return false
		default:
			return false
		}

	}

	for _, g := range gs {
		if !isExecutant(g.Grantee) {
			continue
		}

		if grants.PermissionsEqual(g.Permissions, &provider.ResourcePermissions{}) {
			// resource is denied
			return true
		}
	}

	// no deny grants
	return false
}

// ListGrantees lists the grantees of the current node
// We don't want to wast time and memory by creating grantee objects.
// The function will return a list of opaque strings that can be used to make a ReadGrant call
func (n *Node) ListGrantees(ctx context.Context) (grantees []string, err error) {
	attrs, err := n.Xattrs(ctx)
	if err != nil {
		appctx.GetLogger(ctx).Error().Err(err).Str("spaceid", n.SpaceID).Str("nodeid", n.ID).Msg("error listing attributes")
		return nil, err
	}
	for name := range attrs {
		if strings.HasPrefix(name, prefixes.GrantPrefix) {
			grantees = append(grantees, name)
		}
	}
	return
}

// ReadGrant reads a CS3 grant
func (n *Node) ReadGrant(ctx context.Context, grantee string) (g *provider.Grant, err error) {
	xattr, err := n.Xattr(ctx, grantee)
	if err != nil {
		return nil, err
	}
	var e *ace.ACE
	if e, err = ace.Unmarshal(strings.TrimPrefix(grantee, prefixes.GrantPrefix), xattr); err != nil {
		return nil, err
	}
	return e.Grant(), nil
}

// DeleteGrant reads a CS3 grant
func (n *Node) DeleteGrant(ctx context.Context, g *provider.Grant) (err error) {

	var attr string
	switch g.Grantee.Type {
	case provider.GranteeType_GRANTEE_TYPE_GROUP:
		attr = prefixes.GrantGroupAcePrefix + g.Grantee.GetGroupId().OpaqueId
	case provider.GranteeType_GRANTEE_TYPE_USER:
		attr = prefixes.GrantPrefix + ace.UserAce(g.Grantee.GetUserId())
	default:
		// Note: We shouldn't actually get here as this is already caught in the upper
		// layers (e.g. the storage provider)
		return errors.New("grantee type is invalid")
	}

	if err = n.RemoveXattr(ctx, attr); err != nil {
		return err
	}

	return nil
}

// Purge removes a node from disk. It does not move it to the trash
func (n *Node) Purge(ctx context.Context) error {
	if err := n.lu.PurgeNode(n); err != nil {
		return err
	}

	// remove .mpk and .mlock files
	return n.lu.MetadataBackend().Purge(ctx, n)
}

// ListGrants lists all grants of the current node.
func (n *Node) ListGrants(ctx context.Context) ([]*provider.Grant, error) {
	grantees, err := n.ListGrantees(ctx)
	if err != nil {
		return nil, err
	}

	grants := make([]*provider.Grant, 0, len(grantees))
	for _, g := range grantees {
		grant, err := n.ReadGrant(ctx, g)
		if err != nil {
			appctx.GetLogger(ctx).
				Error().
				Err(err).
				Str("spaceid", n.SpaceID).
				Str("nodeid", n.ID).
				Str("grantee", g).
				Msg("error reading grant")
			continue
		}
		grants = append(grants, grant)
	}
	return grants, nil
}

// getGranteeTypes returns the grantee types of the node's grants. The second
// return value reports whether the node has guest shares, which are stored as
// user grants with a mail ACE prefix.
func (n *Node) getGranteeTypes(ctx context.Context) ([]provider.GranteeType, bool) {
	types := []provider.GranteeType{}
	hasGuestShares := false
	if g, err := n.ListGrantees(ctx); err == nil {
		hasUserShares, hasGroupShares := false, false
		for i := range g {
			switch {
			case !hasGuestShares && strings.HasPrefix(g[i], prefixes.GrantMailAcePrefix):
				hasGuestShares = true
			case !hasUserShares && strings.HasPrefix(g[i], prefixes.GrantUserAcePrefix):
				hasUserShares = true
			case !hasGroupShares && strings.HasPrefix(g[i], prefixes.GrantGroupAcePrefix):
				hasGroupShares = true
			}

			if hasUserShares && hasGroupShares && hasGuestShares {
				break
			}
		}
		if hasUserShares {
			types = append(types, provider.GranteeType_GRANTEE_TYPE_USER)
		}
		if hasGroupShares {
			types = append(types, provider.GranteeType_GRANTEE_TYPE_GROUP)
		}
	}
	return types, hasGuestShares
}

// ancestorGrants returns the active grants on the node and all its ancestors. The grants on the
// space root are not included, they are the space memberships.
func (n *Node) ancestorGrants(ctx context.Context) ([]*provider.Grant, error) {
	grants := []*provider.Grant{}
	for cn := n; !cn.IsSpaceRoot(ctx); {
		gs, err := cn.ListGrants(ctx)
		if err != nil {
			return nil, err
		}
		for _, g := range gs {
			if !isGrantExpired(g) {
				grants = append(grants, g)
			}
		}

		if cn, err = cn.Parent(ctx); err != nil {
			return nil, err
		}
	}
	return grants, nil
}

func isServiceAccount(ctx context.Context) bool {
	u, ok := ctxpkg.ContextGetUser(ctx)
	return ok && u.GetId().GetType() == userpb.UserType_USER_TYPE_SERVICE
}

// FindStorageSpaceRoot calls n.Parent() and climbs the tree
// until it finds the space root node and adds it to the node
func (n *Node) FindStorageSpaceRoot(ctx context.Context) error {
	if n.SpaceRoot != nil {
		return nil
	}
	var err error
	// remember the node we ask for and use parent to climb the tree
	parent := n
	for {
		if parent.IsSpaceRoot(ctx) {
			n.SpaceRoot = parent
			break
		}
		if parent, err = parent.Parent(ctx); err != nil {
			return err
		}
	}
	return nil
}

// UnmarkProcessing removes the processing flag from the node
func (n *Node) UnmarkProcessing(ctx context.Context, uploadID string) error {
	// we currently have to decrease the counter for every processing run to match the incrases
	metrics.UploadProcessing.Sub(1)

	v, _ := n.XattrString(ctx, prefixes.StatusPrefix)
	if v != ProcessingStatus+uploadID {
		// file started another postprocessing later - do not remove
		return nil
	}
	return n.RemoveXattr(ctx, prefixes.StatusPrefix)
}

// IsProcessing returns true if the node is currently being processed
func (n *Node) IsProcessing(ctx context.Context) bool {
	v, err := n.XattrString(ctx, prefixes.StatusPrefix)
	return err == nil && strings.HasPrefix(v, ProcessingStatus)
}

// ProcessingID returns the latest upload session id
func (n *Node) ProcessingID(ctx context.Context) (string, error) {
	v, err := n.XattrString(ctx, prefixes.StatusPrefix)
	return strings.TrimPrefix(v, ProcessingStatus), err
}

// IsSpaceRoot checks if the node is a space root
func (n *Node) IsSpaceRoot(ctx context.Context) bool {
	return n.ID == n.SpaceID
}

// SetScanData sets the virus scan info to the node
func (n *Node) SetScanData(ctx context.Context, info string, date time.Time) error {
	attribs := Attributes{}
	attribs.SetString(prefixes.ScanStatusPrefix, info)
	attribs.SetString(prefixes.ScanDatePrefix, date.Format(time.RFC3339Nano))
	return n.SetXattrsWithContext(ctx, attribs)
}

// ScanData returns scanning information of the node
func (n *Node) ScanData(ctx context.Context) (scanned bool, virus string, scantime time.Time) {
	ti, _ := n.XattrString(ctx, prefixes.ScanDatePrefix)
	if ti == "" {
		return // not scanned yet
	}

	t, err := time.Parse(time.RFC3339Nano, ti)
	if err != nil {
		return
	}

	i, err := n.XattrString(ctx, prefixes.ScanStatusPrefix)
	if err != nil {
		return
	}

	return true, i, t
}

// CheckQuota checks if both disk space and available quota are sufficient
// Overwrite must be set to true if the new file replaces the old file e.g.
// when creating a new file version. In such a case the function will
// reduce the used bytes by the old file size and then add the new size.
// If overwrite is false oldSize will be ignored.
var CheckQuota = func(ctx context.Context, spaceRoot *Node, overwrite bool, oldSize, newSize uint64) (quotaSufficient bool, err error) {
	if !enoughDiskSpace(spaceRoot.InternalPath(), newSize) {
		return false, errtypes.InsufficientStorage("disk full")
	}
	return CheckSpaceQuota(ctx, spaceRoot, overwrite, oldSize, newSize)
}

// CheckSpaceQuota checks the quota of the space like CheckQuota, but not the free space on
// the disk, for changes that take no new space on it, like a move.
func CheckSpaceQuota(ctx context.Context, spaceRoot *Node, overwrite bool, oldSize, newSize uint64) (quotaSufficient bool, err error) {
	used, _ := spaceRoot.GetTreeSize(ctx)
	quotaByteStr, _ := spaceRoot.XattrString(ctx, prefixes.QuotaAttr)
	switch quotaByteStr {
	case "":
		// if quota is not set, it means unlimited
		return true, nil
	case QuotaUnlimited:
		return true, nil
	case QuotaUncalculated:
		// treat it as unlimited
		return true, nil
	case QuotaUnknown:
		// treat it as unlimited
		return true, nil
	}
	quotaByte, _ := strconv.ParseUint(quotaByteStr, 10, 64)
	if overwrite {
		if quotaByte < used-oldSize+newSize {
			return false, errtypes.InsufficientStorage("quota exceeded")
		}
		// if total is smaller than used, total-used could overflow and be bigger than fileSize
	} else if newSize > quotaByte-used || quotaByte < used {
		return false, errtypes.InsufficientStorage("quota exceeded")
	}
	return true, nil
}

func enoughDiskSpace(path string, fileSize uint64) bool {
	avalB, err := GetAvailableSize(path)
	if err != nil {
		return false
	}
	return avalB > fileSize
}

// CalculateChecksums calculates the sha1, md5 and adler32 checksums of a file
func CalculateChecksums(ctx context.Context, path string) (hash.Hash, hash.Hash, hash.Hash32, error) {
	sha1h := sha1.New()
	md5h := md5.New()
	adler32h := adler32.New()

	_, subspan := tracer.Start(ctx, "os.Open")
	f, err := os.Open(path)
	subspan.End()
	if err != nil {
		return nil, nil, nil, err
	}
	defer f.Close()

	r1 := io.TeeReader(f, sha1h)
	r2 := io.TeeReader(r1, md5h)

	_, subspan = tracer.Start(ctx, "io.Copy")
	_, err = io.Copy(adler32h, r2)
	subspan.End()
	if err != nil {
		return nil, nil, nil, err
	}

	return sha1h, md5h, adler32h, nil
}

// GetMTime reads the mtime from the extended attributes
func (n *Node) GetMTime(ctx context.Context) (time.Time, error) {
	return n.lu.TimeManager().MTime(ctx, n)
}

// GetTMTime reads the tmtime from the extended attributes
func (n *Node) GetTMTime(ctx context.Context) (time.Time, error) {
	return n.lu.TimeManager().TMTime(ctx, n)
}

// SetTMTime writes the UTC tmtime to the extended attributes or removes the attribute if nil is passed
func (n *Node) SetTMTime(ctx context.Context, t *time.Time) (err error) {
	return n.lu.TimeManager().SetTMTime(ctx, n, t)
}

// GetDTime reads the dmtime from the extended attributes
func (n *Node) GetDTime(ctx context.Context) (time.Time, error) {
	return n.lu.TimeManager().DTime(ctx, n)
}

// SetDTime writes the UTC dmtime to the extended attributes or removes the attribute if nil is passed
func (n *Node) SetDTime(ctx context.Context, t *time.Time) (err error) {
	return n.lu.TimeManager().SetDTime(ctx, n, t)
}

// RevertUpload reverts the upload that created the given revision: it
// restores the revision onto the node and removes the revision, including its
// metadata sidecars. The node's metadata lock is held for the duration of the
// operation.
func (n *Node) RevertUpload(ctx context.Context, versionID string) error {
	if versionID == "" {
		return errors.New("empty versionID")
	}

	unlock, err := n.lu.MetadataBackend().Lock(n)
	if err != nil {
		return err
	}
	defer func() {
		_ = unlock()
	}()

	revisionNode := NewBaseNode(n.SpaceID, n.ID+RevisionIDDelimiter+versionID, n.lu)
	revisionPath := revisionNode.InternalPath()
	if _, err := os.Stat(revisionPath); err != nil {
		appctx.GetLogger(ctx).Error().Str("versionpath", revisionPath).Err(err).Msg("revision does not exist")
		return err
	}

	if err := n.lu.CopyMetadata(ctx, revisionNode, n, func(attributeName string, value []byte) (newValue []byte, copy bool) {
		return value, strings.HasPrefix(attributeName, prefixes.ChecksumPrefix) ||
			attributeName == prefixes.TypeAttr ||
			attributeName == prefixes.BlobIDAttr ||
			attributeName == prefixes.BlobsizeAttr ||
			attributeName == prefixes.MTimeAttr
	}); err != nil {
		appctx.GetLogger(ctx).Info().Str("versionpath", revisionPath).Str("nodepath", n.InternalPath()).Err(err).Msg("restoring revision metadata failed")
		return err
	}

	if err := os.RemoveAll(revisionPath); err != nil {
		appctx.GetLogger(ctx).Info().Str("versionpath", revisionPath).Str("nodepath", n.InternalPath()).Err(err).Msg("error removing version")
		return err
	}

	// remove the revision's metadata sidecars
	if err := os.Remove(n.lu.MetadataBackend().MetadataPath(revisionNode)); err != nil {
		appctx.GetLogger(ctx).Warn().Err(err).Str("versionpath", revisionPath).Msg("could not delete revision metadata, continuing")
	}
	if err := os.Remove(n.lu.MetadataBackend().LockfilePath(revisionNode)); err != nil {
		appctx.GetLogger(ctx).Warn().Err(err).Str("versionpath", revisionPath).Msg("could not delete revision metadata lockfile, continuing")
	}
	if err := n.lu.MetadataBackend().Purge(ctx, revisionNode); err != nil {
		appctx.GetLogger(ctx).Warn().Err(err).Str("versionpath", revisionPath).Msg("could not purge revision from cache, continuing")
	}
	return nil
}

// DeleteRevisionUnchecked deletes a revision of the node and returns the blob id of the
// deleted revision, so that the caller can delete the blob. If versionID is
// empty the node's current revision is deleted: the latest stored revision is
// restored onto the node (or the node is purged when there is none) and the
// processing flag is removed, unstalling the node. No blob is returned in that
// case.
//
// It checks no permissions, Decomposedfs.DeleteRevision is the variant that does.
func (n *Node) DeleteRevisionUnchecked(ctx context.Context, versionID string) (string, error) {
	if versionID != "" {
		return n.deleteRevision(ctx, n.ID+RevisionIDDelimiter+versionID)
	}

	reverted, err := n.RevertLatestRevision(ctx)
	if err != nil {
		return "", err
	}

	if !reverted {
		// there is no revision - delete the node
		unlock, err := n.lu.MetadataBackend().Lock(n)
		if err != nil {
			return "", err
		}
		defer func() {
			_ = unlock()
		}()
		if err := n.Purge(ctx); err != nil {
			appctx.GetLogger(ctx).Info().Str("nodepath", n.InternalPath()).Err(err).Msg("error purging node")
			return "", err
		}
		return "", nil
	}

	// we just deleted the current revision - remove processing flag if set
	if uploadid, err := n.ProcessingID(ctx); err == nil {
		return "", n.UnmarkProcessing(ctx, uploadid)
	}
	return "", nil
}

// deleteRevision deletes the revision node identified by revisionID (the node's
// ID + RevisionIDDelimiter + timestamp) together with its metadata sidecars
// and returns its blob id. It is a no-op if the revision does not exist.
func (n *Node) deleteRevision(ctx context.Context, revisionID string) (string, error) {
	log := appctx.GetLogger(ctx)

	revisionNode := NewBaseNode(n.SpaceID, revisionID, n.lu)
	revisionPath := revisionNode.InternalPath()
	if _, err := os.Stat(revisionPath); err != nil {
		log.Warn().Str("nodeid", n.ID).Str("revisionid", revisionID).Msg("revision does not exist, nothing to delete")
		return "", nil
	}

	unlock, err := n.lu.MetadataBackend().Lock(n)
	if err != nil {
		return "", err
	}
	defer func() {
		_ = unlock()
	}()

	blobID, _, err := n.lu.ReadBlobIDAndSizeAttr(ctx, revisionNode, nil)
	if err != nil {
		return "", err
	}

	if err := os.RemoveAll(revisionPath); err != nil {
		return "", err
	}

	if err := os.Remove(n.lu.MetadataBackend().MetadataPath(revisionNode)); err != nil {
		log.Warn().Err(err).Str("nodeid", n.ID).Str("revisionid", revisionID).Msg("could not delete revision metadata, continuing")
	}
	if err := os.Remove(n.lu.MetadataBackend().LockfilePath(revisionNode)); err != nil {
		log.Warn().Err(err).Str("nodeid", n.ID).Str("revisionid", revisionID).Msg("could not delete revision metadata lockfile, continuing")
	}
	if err := n.lu.MetadataBackend().Purge(ctx, revisionNode); err != nil {
		log.Warn().Err(err).Str("nodeid", n.ID).Str("revisionid", revisionID).Msg("could not purge revision from cache, continuing")
	}

	return blobID, nil
}

// PurgeOnRestoreAttr marks a revision kept for an upload that created the file and was
// rolled back while a newer upload was processing: restoring it removes the file.
var PurgeOnRestoreAttr = prefixes.OcPrefix + "purgeonrestore"

// UploadSnapshotAttr marks a revision PrepareUpload kept with versioning disabled, only so
// that a rollback can hand the node back to the upload it superseded. It is not a version.
var UploadSnapshotAttr = prefixes.OcPrefix + "uploadsnapshot"

// KeepAfterRestoreAttr marks the revision a restore created of the content it replaced. Its
// value is the blob id of the restored content: while the file still has it, the revision
// cleanup keeps the revision, so that the content the user just replaced can't be lost.
var KeepAfterRestoreAttr = prefixes.OcPrefix + "keepafterrestore"

// RevisionCreatedAttr records when a revision was created, i.e. when the content it holds was
// replaced, as the time of the server in RFC 3339 format with nanoseconds (UTC). The name of a
// revision is the modification time of its content instead, which whoever writes the file can
// choose (X-OC-Mtime, or the mtime of a change on disk with posix). The revision cleanup orders
// revisions and measures their age by this attribute, so that nobody can date a revision such
// that the cleanup deletes other ones. Revisions created before it was introduced don't have it,
// see revisioncleanup.
// Write and read it with SetRevisionCreated and RevisionCreated, which decide how the time is
// stored.
var RevisionCreatedAttr = prefixes.OcPrefix + "revision.created"

// SetRevisionCreated records t as the time revision was created, see RevisionCreatedAttr.
func SetRevisionCreated(ctx context.Context, backend metadata.Backend, revision metadata.MetadataNode, t time.Time) error {
	return backend.Set(ctx, revision, RevisionCreatedAttr, []byte(t.UTC().Format(time.RFC3339Nano)))
}

// RevisionCreated returns the time revision was created, see RevisionCreatedAttr. It fails for
// a revision created before that time was recorded.
func RevisionCreated(ctx context.Context, backend metadata.Backend, revision metadata.MetadataNode) (time.Time, error) {
	created, err := backend.Get(ctx, revision, RevisionCreatedAttr)
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339Nano, string(created))
}

// KeptForRollback reports whether a revision exists only for a rollback, rather than as a
// version (see PurgeOnRestoreAttr and UploadSnapshotAttr).
func KeptForRollback(ctx context.Context, backend metadata.Backend, revision metadata.MetadataNode) bool {
	for _, attr := range []string{PurgeOnRestoreAttr, UploadSnapshotAttr} {
		if _, err := backend.Get(ctx, revision, attr); err == nil {
			return true
		}
	}
	return false
}

// RevertLatestRevision reverts the upload that created the node's latest
// revision: the revision is restored onto the node and removed. Unlike
// DeleteRevision it neither purges the node when there is no revision nor
// touches the processing flag. It returns false if there is no revision to
// restore.
func (n *Node) RevertLatestRevision(ctx context.Context) (bool, error) {
	revisionPath, err := n.getLatestRevision(ctx)
	if err != nil {
		return false, err
	}
	if revisionPath == "" {
		return false, nil
	}
	return true, n.RevertUpload(ctx, strings.TrimPrefix(revisionPath, n.lu.VersionPath(n.SpaceID, n.ID, "")))
}

// LatestRevisionKey returns the version key of the node's latest revision, or "" if it has
// none.
func (n *Node) LatestRevisionKey(ctx context.Context) (string, error) {
	revisionPath, err := n.getLatestRevision(ctx)
	if err != nil || revisionPath == "" {
		return "", err
	}
	return strings.TrimPrefix(revisionPath, n.lu.VersionPath(n.SpaceID, n.ID, "")), nil
}

func (n *Node) getLatestRevision(ctx context.Context) (string, error) {
	revPrefix := n.lu.VersionPath(n.SpaceID, n.ID, "")
	revisions, err := filepath.Glob(n.lu.VersionPath(n.SpaceID, n.ID, "*"))
	if err != nil {
		appctx.GetLogger(ctx).Error().Str("nodepath", n.InternalPath()).Err(err).Msg("error reading revisions")
		return "", err
	}

	revPath, latest := "", time.Time{}
	for _, rev := range revisions {
		if strings.HasSuffix(rev, ".mpk") || strings.HasSuffix(rev, ".mlock") {
			continue
		}
		revDate, err := time.Parse(time.RFC3339Nano, strings.TrimPrefix(rev, revPrefix))
		if err != nil {
			appctx.GetLogger(ctx).Error().Str("nodepath", n.InternalPath()).Err(err).Msg("error parsing revision date")
			continue
		}

		if revDate.After(latest) {
			latest = revDate
			revPath = rev
		}
	}
	return revPath, nil
}

// ReadChildNodeFromLink reads the child node id from a link
func ReadChildNodeFromLink(ctx context.Context, path string) (string, error) {
	_, span := tracer.Start(ctx, "readChildNodeFromLink")
	defer span.End()
	link, err := os.Readlink(path)
	if err != nil {
		return "", err
	}
	nodeID := strings.TrimLeft(link, "/.")
	nodeID = strings.ReplaceAll(nodeID, "/", "")
	return nodeID, nil
}

func readFavoritesIntoOpaque(ctx context.Context, n *Node, ri *provider.ResourceInfo) error {
	attrs, err := n.Xattrs(ctx)
	if err != nil {
		return err
	}

	favorites := []string{}
	for key, value := range attrs {
		if string(value) == "1" && strings.HasPrefix(key, prefixes.FavPrefix) {
			favorites = append(favorites, key[len(prefixes.FavPrefix):])
		}
	}

	var b []byte
	if b, err = json.Marshal(favorites); err != nil {
		appctx.GetLogger(ctx).Error().Err(err).Msg("Decomposedfs: could not marshal favorites")
	}
	if ri.Opaque == nil {
		ri.Opaque = &types.Opaque{
			Map: map[string]*types.OpaqueEntry{},
		}
	}
	ri.Opaque.Map["favorites"] = &types.OpaqueEntry{
		Decoder: "json",
		Value:   b,
	}
	return nil
}
