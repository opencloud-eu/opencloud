// Copyright 2018-2021 CERN
// Copyright 2025 OpenCloud GmbH <mail@opencloud.eu>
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

package lookup

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	user "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/google/uuid"
	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/idcache"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/options"
	dfslookup "github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/lookup"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/spaceidindex"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/tree/propagator"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/usermapper"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/utils/templates"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/pkg/errors"
	"github.com/rs/zerolog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
)

var tracer trace.Tracer

const (
	IndexesDir     = dfslookup.IndexesDir
	PurgeDirPrefix = dfslookup.PurgeDirPrefix
	MetadataDir    = ".oc-nodes"
	TrashDir       = ".Trash"
)

var _spaceTypePersonal = "personal"
var _spaceTypeProject = "project"

func init() {
	tracer = otel.Tracer("github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/lookup")
}

// IDCache is a cache for node ids
type IDCache interface {
	Get(ctx context.Context, spaceID, nodeID string) (string, error)
	GetByPath(ctx context.Context, path string) (string, string, error)

	Set(ctx context.Context, spaceID, nodeID, val string) error

	Delete(ctx context.Context, spaceID, nodeID string) error
	DeleteByPath(ctx context.Context, path string) error

	DeletePath(ctx context.Context, path string) error
}

// Lookup implements transformations from filepath to node and back
type Lookup struct {
	Options *options.Options

	IDCache         IDCache
	IDHistoryCache  IDCache
	spaceRootCache  *lru.Cache[string, string]
	metadataBackend metadata.Backend
	userMapper      usermapper.Mapper
	tm              node.TimeManager
	log             *zerolog.Logger

	listDisabledSpaces bool
}

// New returns a new Lookup instance
func New(b metadata.Backend, um usermapper.Mapper, o *options.Options, tm node.TimeManager, cache, historyCache *idcache.IDCache, log *zerolog.Logger) (*Lookup, error) {

	spaceRootCache, _ := lru.New[string, string](1000)

	lu := &Lookup{
		Options:         o,
		metadataBackend: b,
		IDCache:         cache,
		IDHistoryCache:  historyCache,
		spaceRootCache:  spaceRootCache,
		userMapper:      um,
		tm:              tm,
		log:             log,
	}

	return lu, nil
}

// CacheID caches the path for the given space and node id
func (lu *Lookup) CacheID(ctx context.Context, spaceID, nodeID, val string) error {
	if spaceID == nodeID {
		lu.spaceRootCache.Add(spaceID, val)
	}
	return lu.IDCache.Set(ctx, spaceID, nodeID, val)
}

// GetCachedID returns the cached path for the given space and node id
func (lu *Lookup) GetCachedID(ctx context.Context, spaceID, nodeID string) (string, error) {
	if spaceID == nodeID {
		return lu.getSpaceRootPathWithStatus(ctx, spaceID)
	}
	return lu.IDCache.Get(ctx, spaceID, nodeID)
}

func (lu *Lookup) IDsForPath(ctx context.Context, path string) (string, string, error) {
	// IDsForPath returns the space and opaque id for the given path
	spaceID, nodeID, err := lu.IDCache.GetByPath(ctx, path)
	if err != nil {
		return "", "", err
	}
	return spaceID, nodeID, nil
}

// SpacePathFromFSPath resolves a path on disk, as an admin sees it, to the space it is in and its
// path relative to the space root ("" for the space root itself). Relative paths are taken
// relative to the working directory; symlinks are not resolved. The file or folder must be
// known to the id cache, i.e. assimilated.
//
// It checks no permissions, like the other lookups: it only resolves the path.
func (lu *Lookup) SpacePathFromFSPath(ctx context.Context, p string) (string, string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", "", err
	}
	if _, ok := relWithin(lu.InternalRoot(), abs); !ok {
		return "", "", errtypes.BadRequest(fmt.Sprintf("%q is not within the storage root %q", abs, lu.InternalRoot()))
	}
	spaceID, _, err := lu.IDsForPath(ctx, abs)
	if err != nil {
		return "", "", errtypes.NotFound(fmt.Sprintf("%q is not known to the storage: %v", abs, err))
	}
	spaceRoot, err := lu.GetCachedID(ctx, spaceID, spaceID)
	if err != nil {
		return "", "", errors.Wrapf(err, "could not find the root of space %q", spaceID)
	}
	rel, ok := relWithin(spaceRoot, abs)
	if !ok {
		return "", "", errtypes.InternalError(fmt.Sprintf("%q is not within the root %q of its space %q", abs, spaceRoot, spaceID))
	}
	if rel == "." {
		rel = ""
	}
	return spaceID, rel, nil
}

// relWithin returns the path of p relative to root, "." for root itself, and whether p is root
// or within it. Both paths must be absolute.
//
// It relies on filepath.IsLocal rather than on a check for a ".." prefix, which would also
// reject names that only start with "..", e.g. "..foo".
func relWithin(root, p string) (string, bool) {
	rel, err := filepath.Rel(root, p)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	return rel, true
}

// NodeFromPath returns the node for the given path
func (lu *Lookup) NodeIDFromParentAndName(ctx context.Context, parent *node.Node, name string) (string, error) {
	parentPath, err := lu.GetCachedID(ctx, parent.SpaceID, parent.ID)
	if err != nil {
		return "", err
	}

	childPath := filepath.Join(parentPath, name)
	_, childID, err := lu.IDsForPath(ctx, childPath)
	if err != nil {
		return "", err
	}
	return childID, nil
}

// MetadataBackend returns the metadata backend
func (lu *Lookup) MetadataBackend() metadata.Backend {
	return lu.metadataBackend
}

func (lu *Lookup) ReadBlobIDAndSizeAttr(ctx context.Context, n metadata.MetadataNode, _ node.Attributes) (string, int64, error) {
	fi, err := os.Stat(n.InternalPath())
	if err != nil {
		return "", 0, errors.Wrap(err, "error stating file")
	}
	return "", fi.Size(), nil
}

// NodeFromResource takes in a request path or request id and converts it to a Node
func (lu *Lookup) NodeFromResource(ctx context.Context, ref *provider.Reference) (*node.Node, error) {
	ctx, span := tracer.Start(ctx, "NodeFromResource")
	defer span.End()

	if ref.ResourceId != nil {
		// check if a storage space reference is used
		// currently, the decomposed fs uses the root node id as the space id
		n, err := lu.NodeFromID(ctx, ref.ResourceId)
		if err != nil {
			return nil, err
		}
		// is this a relative reference?
		if ref.Path != "" {
			p := filepath.Clean(ref.Path)
			if p != "." && p != "/" {
				// walk the relative path
				n, err = lu.WalkPath(ctx, n, p, false, func(ctx context.Context, n *node.Node) error { return nil })
				if err != nil {
					return nil, err
				}
				n.SpaceID = ref.ResourceId.SpaceId
			}
		}
		if err := node.CheckHiddenAccess(ctx, n, ref.GetPath() == "" || ref.GetPath() == "."); err != nil {
			return nil, err
		}
		return n, nil
	}

	// reference is invalid
	return nil, fmt.Errorf("invalid reference %+v. resource_id must be set", ref)
}

// WithDisabledSpaces returns a lookup that can list disabled spaces
func (lu *Lookup) WithDisabledSpaces() node.PathLookup {
	l := *lu
	l.listDisabledSpaces = true
	return &l
}

// NodeFromID returns the internal path for the id
func (lu *Lookup) NodeFromID(ctx context.Context, id *provider.ResourceId) (n *node.Node, err error) {
	ctx, span := tracer.Start(ctx, "NodeFromID")
	defer span.End()
	if id == nil {
		return nil, fmt.Errorf("invalid resource id %+v", id)
	}
	if id.OpaqueId == "" {
		// The Resource references the root of a space
		return lu.NodeFromSpaceID(ctx, id.SpaceId)
	}
	return lu.nodeFromID(ctx, id.SpaceId, id.OpaqueId, map[string]bool{})
}

// nodeFromID reads a node. If the metadata cache still knows the node but a
// failed id cache write lost its path, it finds the path again below the
// parent, like ListFolder does. visited stops a cycle in the parent ids.
func (lu *Lookup) nodeFromID(ctx context.Context, spaceID, nodeID string, visited map[string]bool) (*node.Node, error) {
	n, err := node.ReadNode(ctx, lu, spaceID, nodeID, "", lu.listDisabledSpaces, nil, false)
	if err != nil || !n.Exists || n.InternalPath() != "" {
		return n, err
	}
	if visited[nodeID] {
		return nil, errtypes.InternalError("cycle in the parent ids of " + nodeID)
	}
	visited[nodeID] = true

	parent, err := lu.nodeFromID(ctx, spaceID, n.ParentID, visited)
	if err != nil {
		return nil, err
	}
	if !parent.Exists {
		return nil, errtypes.NotFound(nodeID)
	}
	path := filepath.Join(parent.InternalPath(), n.Name)
	if !lu.hasID(ctx, path, nodeID) {
		return nil, errtypes.NotFound(nodeID)
	}
	if err := lu.CacheID(ctx, spaceID, nodeID, path); err != nil {
		return nil, errors.Wrap(err, "could not cache the id of "+path)
	}
	// a delete can evict the id after the check above, so check again
	if !lu.hasID(ctx, path, nodeID) {
		_ = lu.IDCache.Delete(ctx, spaceID, nodeID)
		return nil, errtypes.NotFound(nodeID)
	}
	return node.ReadNode(ctx, lu, spaceID, nodeID, "", lu.listDisabledSpaces, nil, false)
}

// hasID reports whether path has the node id. It does not follow a symlink.
func (lu *Lookup) hasID(ctx context.Context, path, nodeID string) bool {
	if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		return false
	}
	_, id, _, _, err := lu.metadataBackend.IdentifyPath(ctx, path)
	return err == nil && id == nodeID
}

// Pathify segments the beginning of a string into depth segments of width length
// Pathify("aabbccdd", 3, 1) will return "a/a/b/bccdd"
func Pathify(id string, depth, width int) string {
	b := strings.Builder{}
	i := 0
	for ; i < depth; i++ {
		if len(id) <= i*width+width {
			break
		}
		b.WriteString(id[i*width : i*width+width])
		b.WriteRune(filepath.Separator)
	}
	b.WriteString(id[i*width:])
	return b.String()
}

// NodeFromSpaceID converts a resource id into a Node
func (lu *Lookup) NodeFromSpaceID(ctx context.Context, spaceID string) (n *node.Node, err error) {
	node, err := node.ReadNode(ctx, lu, spaceID, spaceID, "", lu.listDisabledSpaces, nil, false)
	if err != nil {
		return nil, err
	}

	node.SpaceRoot = node
	return node, nil
}

// Path returns the path for node
func (lu *Lookup) Path(ctx context.Context, n *node.Node, hasPermission node.PermissionFunc) (p string, err error) {
	root := n.SpaceRoot
	for n.ID != root.ID {
		p = filepath.Join(n.Name, p)
		if n, err = n.Parent(ctx); err != nil {
			appctx.GetLogger(ctx).
				Error().Err(err).
				Str("path", p).
				Msg("Path()")
			return
		}

		if !hasPermission(n) {
			break
		}
	}
	p = filepath.Join("/", p)
	return
}

// WalkPath calls n.Child(segment) on every path segment in p starting at the node r.
// If a function f is given it will be executed for every segment node, but not the root node r.
// If followReferences is given the current visited reference node is replaced by the referenced node.
func (lu *Lookup) WalkPath(ctx context.Context, r *node.Node, p string, followReferences bool, f func(ctx context.Context, n *node.Node) error) (*node.Node, error) {
	segments := strings.Split(strings.Trim(p, "/"), "/")
	var err error
	for i := range segments {
		if r, err = r.Child(ctx, segments[i]); err != nil {
			return r, err
		}

		if followReferences {
			if attrBytes, err := r.Xattr(ctx, prefixes.ReferenceAttr); err == nil {
				realNodeID := attrBytes
				ref, err := refFromCS3(realNodeID)
				if err != nil {
					return nil, err
				}

				r, err = lu.NodeFromID(ctx, ref.ResourceId)
				if err != nil {
					return nil, err
				}
			}
		}
		if r.IsSpaceRoot(ctx) {
			r.SpaceRoot = r
		}

		if !r.Exists && i < len(segments)-1 {
			return r, errtypes.NotFound(segments[i])
		}
		if f != nil {
			if err = f(ctx, r); err != nil {
				return r, err
			}
		}
	}
	return r, nil
}

// InternalRoot returns the internal storage root directory
func (lu *Lookup) InternalRoot() string {
	return lu.Options.Root
}

func (lu *Lookup) getSpaceRootPathWithStatus(ctx context.Context, spaceID string) (string, error) {
	if val, ok := lu.spaceRootCache.Get(spaceID); ok {
		return val, nil
	}
	val, err := lu.IDCache.Get(ctx, spaceID, spaceID)
	if err == nil {
		lu.spaceRootCache.Add(spaceID, val)
	}
	return val, err
}

func (lu *Lookup) getSpaceRootPath(ctx context.Context, spaceID string) string {
	val, _ := lu.getSpaceRootPathWithStatus(ctx, spaceID)
	return val
}

// InternalSpaceRoot returns the internal path for a space
func (lu *Lookup) InternalSpaceRoot(spaceID string) string {
	return lu.getSpaceRootPath(context.Background(), spaceID)
}

// InternalPath returns the internal path for a given ID
func (lu *Lookup) InternalPath(spaceID, nodeID string) string {
	if strings.Contains(nodeID, node.RevisionIDDelimiter) || strings.HasSuffix(nodeID, node.CurrentIDDelimiter) {
		spaceRoot := lu.getSpaceRootPath(context.Background(), spaceID)
		if len(spaceRoot) == 0 {
			return ""
		}
		return filepath.Join(spaceRoot, MetadataDir, Pathify(nodeID, 4, 2))
	}

	if spaceID == nodeID {
		return lu.getSpaceRootPath(context.Background(), spaceID)
	}

	path, _ := lu.IDCache.Get(context.Background(), spaceID, nodeID)

	return path
}

// LockfilePaths returns the paths(s) to the lockfile of the node
func (lu *Lookup) LockfilePaths(n *node.Node) []string {
	spaceRoot := lu.getSpaceRootPath(context.Background(), n.SpaceID)
	if len(spaceRoot) == 0 {
		return nil
	}
	paths := []string{filepath.Join(spaceRoot, MetadataDir, Pathify(n.ID, 4, 2)+".lock")}

	if lu.Options.WatchFS {
		nodepath := n.InternalPath()
		if len(nodepath) > 0 {
			paths = append(paths, nodepath+".lock")
		}
	}

	return paths
}

// VersionPath returns the path to the version of the node
func (lu *Lookup) VersionPath(spaceID, nodeID, version string) string {
	spaceRoot := lu.getSpaceRootPath(context.Background(), spaceID)
	if len(spaceRoot) == 0 {
		return ""
	}

	return filepath.Join(spaceRoot, MetadataDir, Pathify(nodeID, 4, 2)+node.RevisionIDDelimiter+version)
}

// VersionPath returns the "current" path of the node
func (lu *Lookup) CurrentPath(spaceID, nodeID string) string {
	spaceRoot := lu.getSpaceRootPath(context.Background(), spaceID)
	if len(spaceRoot) == 0 {
		return ""
	}

	return filepath.Join(spaceRoot, MetadataDir, Pathify(nodeID, 4, 2)+node.CurrentIDDelimiter)
}

// refFromCS3 creates a CS3 reference from a set of bytes. This method should remain private
// and only be called after validation because it can potentially panic.
func refFromCS3(b []byte) (*provider.Reference, error) {
	parts := string(b[4:])
	return &provider.Reference{
		ResourceId: &provider.ResourceId{
			StorageId: strings.Split(parts, "/")[0],
			OpaqueId:  strings.Split(parts, "/")[1],
		},
	}, nil
}

// CopyMetadata copies all extended attributes from source to target. The optional filter
// function can be used to filter by attribute name, e.g. by checking a prefix.
//
// Locking is derived from the nodes: the source's metadata lock is acquired for the duration
// of the read unless the caller already holds it (src.LockHeld()), and the target is write
// locked while its attributes are written unless the caller already holds its lock
func (lu *Lookup) CopyMetadata(ctx context.Context, src, target metadata.MetadataNode, filter func(attributeName string, value []byte) (newValue []byte, copy bool)) (err error) {
	attrs, err := lu.metadataBackend.All(ctx, src)
	if err != nil {
		return err
	}

	newAttrs := make(map[string][]byte, 0)
	for attrName, val := range attrs {
		if filter != nil {
			var ok bool
			if val, ok = filter(attrName, val); !ok {
				continue
			}
		}
		newAttrs[attrName] = val
	}

	return lu.MetadataBackend().SetMultiple(ctx, target, newAttrs)
}

// GenerateSpaceID generates a space id for the given space type and owner
func (lu *Lookup) GenerateSpaceID(spaceType string, owner *user.User) (string, error) {
	switch spaceType {
	case _spaceTypeProject:
		return uuid.New().String(), nil
	case _spaceTypePersonal:
		// the space name and id are not known yet
		relPath := templates.WithSpacePropertiesAndUser(owner, spaceType, "", "", lu.Options.PersonalSpacePathTemplate)
		path := filepath.Join(lu.Options.Root, relPath)

		// do we already know about this space?
		spaceID, _, err := lu.IDsForPath(context.TODO(), path)
		if err != nil {
			// check if the space exists on disk incl. attributes
			spaceID, _, _, _, err := lu.metadataBackend.IdentifyPath(context.TODO(), path)
			switch {
			// the template can render another path than it did when the space
			// was created, or a parent of the space root if it has {{.SpaceId}}
			case metadata.IsNotExist(err) || metadata.IsAttrUnset(err) || (err == nil && spaceID == ""):
				return lu.existingPersonalSpaceID(context.TODO(), owner)
			case err != nil:
				return "", err
			}
			return spaceID, nil
		}
		return spaceID, nil
	default:
		return "", fmt.Errorf("unsupported space type: %s", spaceType)
	}
}

// existingPersonalSpaceID returns the id of the personal space that the owner's
// space index lists, or a new id if the owner has no personal space
func (lu *Lookup) existingPersonalSpaceID(ctx context.Context, owner *user.User) (string, error) {
	index := spaceidindex.New(filepath.Join(lu.Options.Root, IndexesDir), "by-user-id")
	spaceIDs, err := index.Load(utils.NewFSSafeUserID(owner.GetId()).SafeFilename())
	if err != nil && !os.IsNotExist(err) {
		return "", errors.Wrap(err, "error reading user index")
	}
	uncached := map[string]bool{}
	for spaceID := range spaceIDs {
		if p, err := lu.getSpaceRootPathWithStatus(ctx, spaceID); err != nil || p == "" {
			uncached[spaceID] = true
			continue
		}
		if lu.isPersonalSpaceOf(ctx, spaceID, owner) {
			return spaceID, nil
		}
	}
	// the startup scan only caches the roots that the current templates
	// match, so look on disk for the roots it missed
	if len(uncached) > 0 {
		for spaceID := range lu.cacheSpaceRoots(ctx, uncached) {
			if lu.isPersonalSpaceOf(ctx, spaceID, owner) {
				return spaceID, nil
			}
		}
	}
	return uuid.New().String(), nil
}

func (lu *Lookup) isPersonalSpaceOf(ctx context.Context, spaceID string, owner *user.User) bool {
	root, err := node.ReadNode(ctx, lu, spaceID, spaceID, "", true, nil, false)
	if err != nil || !root.Exists || !utils.UserIDEqual(root.Owner(), owner.GetId()) {
		return false
	}
	spaceType, _ := root.XattrString(ctx, prefixes.SpaceTypeAttr)
	return spaceType == _spaceTypePersonal
}

// cacheSpaceRoots walks the storage root for the roots of the given spaces,
// caches their paths and returns the ids it found. It does not walk into
// spaces, only the directories that lead to them.
func (lu *Lookup) cacheSpaceRoots(ctx context.Context, spaceIDs map[string]bool) map[string]bool {
	found := map[string]bool{}
	root := filepath.Clean(lu.Options.Root)
	skip := map[string]bool{
		filepath.Join(root, IndexesDir):            true,
		filepath.Join(root, propagator.ChangesDir): true,
		filepath.Clean(lu.Options.UploadDirectory): true,
	}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil || !d.IsDir():
			return nil
		case skip[path]:
			return filepath.SkipDir
		case path == root:
			return nil
		}
		spaceID, id, _, _, err := lu.metadataBackend.IdentifyPath(ctx, path)
		if err != nil || spaceID == "" {
			return nil
		}
		// a copy of a space root has the space id but is not the root
		if spaceIDs[spaceID] && id == spaceID && !found[spaceID] {
			if err := lu.CacheID(ctx, spaceID, spaceID, path); err == nil {
				found[spaceID] = true
			}
		}
		return filepath.SkipDir
	})
	return found
}

func (lu *Lookup) PurgeNode(n *node.Node) error {
	rerr := os.RemoveAll(n.InternalPath())
	if cerr := lu.IDCache.Delete(context.Background(), n.SpaceID, n.ID); cerr != nil {
		return cerr
	}
	if n.ID == n.SpaceID {
		lu.spaceRootCache.Remove(n.SpaceID)
	}
	return rerr
}

// TimeManager returns the time manager
func (lu *Lookup) TimeManager() node.TimeManager {
	return lu.tm
}
