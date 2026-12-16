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

// Package decomposedfs is the shared core of the decomposed, decomposeds3 and posix
// storage drivers. Each driver supplies its storage layout through aspects.Aspects,
// see README.md in this directory for how the drivers are built and how they
// delegate to and override the shared code.
package decomposedfs

import (
	"context"
	stderrors "errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	user "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpcv1beta1 "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/jellydator/ttlcache/v2"
	"github.com/pkg/errors"
	"github.com/rs/zerolog"
	microstore "go-micro.dev/v4/store"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"

	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/aspects"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/lookup"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/movetx"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/options"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/permissions"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/revisioncleanup"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/spaceidindex"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/timemanager"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/trashbin"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/tree"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/usermapper"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/utils/filelocks"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/utils/templates"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/opencloud-eu/opencloud/reva/pkg/store"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

type CtxKey int

const (
	CtxKeySpaceGID CtxKey = iota
)

// maxDownloadAttempts is the number of times Download tries to open the blob of a node
// whose blob id changed in the meantime.
const maxDownloadAttempts = 3

var (
	tracer trace.Tracer

	_registeredEvents = []events.Unmarshaller{
		events.DeleteRevision{},
	}
)

func init() {
	tracer = otel.Tracer("github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs")
}

type IDCachingTree interface {
	WarmupIDCache(root string, assimilate, onlyDirty bool) error
}

// Decomposedfs provides the base for decomposed filesystem implementations
type Decomposedfs struct {
	lu       node.PathLookup
	tp       node.Tree
	trashbin trashbin.Trashbin
	o        *options.Options
	p        permissions.Permissions
	um       usermapper.Mapper
	stream   events.Stream
	// separateBlobs is set when the blobstore keeps blobs apart from the nodes
	separateBlobs bool

	// deletes old revisions after uploads and restores created new ones, disabled
	// without a strategy, see aspects.Aspects.
	revisionsCleanup *revisioncleanup.Service

	UserCache       *ttlcache.Cache
	userSpaceIndex  *spaceidindex.Index
	groupSpaceIndex *spaceidindex.Index
	mailSpaceIndex  *spaceidindex.Index
	spaceTypeIndex  *spaceidindex.Index

	spaceLocks *movetx.SpaceLocks

	log *zerolog.Logger
}

// NewDefault returns an instance with default components
func NewDefault(m map[string]interface{}, bs node.Blobstore, es events.Stream, log *zerolog.Logger) (storage.FS, error) {
	if log == nil {
		log = &zerolog.Logger{}
	}

	o, err := options.New(m)
	if err != nil {
		return nil, err
	}

	if err := prefixes.SetOcPrefix(o.MetadataPrefix); err != nil {
		return nil, err
	}

	var lu *lookup.Lookup
	switch o.MetadataBackend {
	case "messagepack":
		lu = lookup.New(metadata.NewMessagePackBackend(o.FileMetadataCache), o, &timemanager.Manager{})
	default:
		return nil, fmt.Errorf("unknown metadata backend %s, only 'messagepack' (default) supported", o.MetadataBackend)
	}

	permissionsSelector, err := pool.PermissionsSelector(o.PermissionsSVC, pool.WithTLSMode(o.PermTLSMode))
	if err != nil {
		return nil, err
	}
	p := permissions.NewPermissions(node.NewPermissions(lu), permissionsSelector)

	tp := tree.New(lu, bs, o, p, store.Create(
		store.Store(o.IDCache.Store),
		store.TTL(o.IDCache.TTL),
		store.Size(o.IDCache.Size),
		microstore.Nodes(o.IDCache.Nodes...),
		microstore.Database(o.IDCache.Database),
		microstore.Table(o.IDCache.Table),
		store.DisablePersistence(o.IDCache.DisablePersistence),
		store.Authentication(o.IDCache.AuthUsername, o.IDCache.AuthPassword),
		store.TLSEnabled(o.IDCache.TLSEnabled),
		store.TLSInsecure(o.IDCache.TLSInsecure),
		store.TLSRootCA(o.IDCache.TLSRootCACertificate),
	), log)

	// fail at startup on an invalid strategy or async settings rather than silently keeping
	// or deleting revisions the admin did not expect. The posix driver does the same in tree.New.
	revisionsCleanup, err := revisioncleanup.NewServiceFromOptions(o, lu, tp, log)
	if err != nil {
		return nil, errors.Wrap(err, "invalid revisions cleanup configuration")
	}

	aspects := aspects.Aspects{
		Lookup:           lu,
		Tree:             tp,
		Permissions:      p,
		EventStream:      es,
		Trashbin:         &DecomposedfsTrashbin{},
		SeparateBlobs:    true,
		RevisionsCleanup: revisionsCleanup,
	}

	fs, err := New(o, aspects, log)
	if err != nil {
		// stop the workers of the revision cleanup again
		_ = revisionsCleanup.Shutdown(context.Background())
		return nil, err
	}
	return fs, nil
}

// New returns an implementation of the storage.FS interface that talks to
// a local filesystem.
func New(o *options.Options, aspects aspects.Aspects, log *zerolog.Logger) (storage.FS, error) {
	if log == nil {
		log = &zerolog.Logger{}
	}

	err := aspects.Tree.Setup()
	if err != nil {
		log.Error().Err(err).Msg("could not setup tree")
		return nil, errors.Wrap(err, "could not setup tree")
	}

	if o.MaxAcquireLockCycles != 0 {
		filelocks.SetMaxLockCycles(o.MaxAcquireLockCycles)
	}

	if o.LockCycleDurationFactor != 0 {
		filelocks.SetLockCycleDurationFactor(o.LockCycleDurationFactor)
	}
	userSpaceIndex := spaceidindex.New(filepath.Join(o.Root, lookup.IndexesDir), "by-user-id")
	err = userSpaceIndex.Init()
	if err != nil {
		return nil, err
	}
	groupSpaceIndex := spaceidindex.New(filepath.Join(o.Root, lookup.IndexesDir), "by-group-id")
	err = groupSpaceIndex.Init()
	if err != nil {
		return nil, err
	}
	mailSpaceIndex := spaceidindex.New(filepath.Join(o.Root, lookup.IndexesDir), "by-mail")
	err = mailSpaceIndex.Init()
	if err != nil {
		return nil, err
	}
	spaceTypeIndex := spaceidindex.New(filepath.Join(o.Root, lookup.IndexesDir), "by-type")
	err = spaceTypeIndex.Init()
	if err != nil {
		return nil, err
	}

	if aspects.Trashbin == nil {
		return nil, errors.New("need trashbin")
	}
	// set a null usermapper if we don't have one
	if aspects.UserMapper == nil {
		aspects.UserMapper = &usermapper.NullMapper{}
	}

	fs := &Decomposedfs{
		tp:               aspects.Tree,
		lu:               aspects.Lookup,
		trashbin:         aspects.Trashbin,
		o:                o,
		p:                aspects.Permissions,
		um:               aspects.UserMapper,
		stream:           aspects.EventStream,
		separateBlobs:    aspects.SeparateBlobs,
		UserCache:        ttlcache.NewCache(),
		revisionsCleanup: aspects.RevisionsCleanup,
		userSpaceIndex:   userSpaceIndex,
		groupSpaceIndex:  groupSpaceIndex,
		mailSpaceIndex:   mailSpaceIndex,
		spaceTypeIndex:   spaceTypeIndex,
		spaceLocks:       movetx.NewSpaceLocks(movetx.SpaceLocksDir(o.Root), movetx.DefaultSpaceLockTimeout),
		log:              log,
	}
	if fs.revisionsCleanup != nil {
		fs.revisionsCleanup.SetSpaceLocker(fs.lockSpace)
	}
	if err = fs.trashbin.Setup(fs); err != nil {
		return nil, err
	}

	if o.AsyncFileUploads {
		if fs.stream == nil {
			log.Error().Msg("need event stream for async file processing")
			return nil, errors.New("need nats for async file processing")
		}

		// a group of its own: the upload coordinator holds the "dcfs" group, and one
		// group gets one copy of each event
		ch, err := events.Consume(fs.stream, "dcfs-revisions", _registeredEvents...)
		if err != nil {
			return nil, err
		}

		if o.Events.NumConsumers <= 0 {
			o.Events.NumConsumers = 1
		}

		for i := 0; i < o.Events.NumConsumers; i++ {
			go fs.ConsumeRevisionEvents(ch)
		}
	}

	return fs, nil
}

// ConsumeRevisionEvents starts the revision event collector. Upload postprocessing
// results are consumed by the upload coordinator.
func (fs *Decomposedfs) ConsumeRevisionEvents(ch <-chan events.Event) {
	for event := range ch {
		// derive a per-event context from the event's W3C trace context so the
		// work is linked to the originating request
		ctx := event.GetTraceContext(context.Background())
		ctx = ctxpkg.ContextSetInitiator(ctx, event.InitiatorID)
		fs.handleRevisionEvent(ctx, event)
	}
}

// handleRevisionEvent processes a single revision event under a span scoped to
// that event's trace context.
func (fs *Decomposedfs) handleRevisionEvent(ctx context.Context, event events.Event) {
	ctx, span := tracer.Start(ctx, "ConsumeRevisionEvents/"+event.Type)
	defer span.End()
	log := fs.log
	switch ev := event.Event.(type) {
	case events.DeleteRevision:
		sublog := log.With().Str("event", "DeleteRevision").Interface("nodeid", ev.ResourceID).Logger()
		n, err := fs.lu.NodeFromID(ctx, ev.ResourceID)
		if err != nil {
			sublog.Error().Err(err).Msg("Failed to get node")
			return
		}
		unlockSpace, err := fs.lockSpace(n.SpaceID)
		if err != nil {
			sublog.Error().Err(err).Msg("Failed to lock the space")
			return
		}
		defer unlockSpace()

		var deleteErr error
		if ev.Timestamp == nil {
			// the node's current revision is targeted - revert to the pre-upload
			// state. Only stuck nodes are targeted: a reverted node has its
			// processing flag removed, so a redelivered event is a no-op.
			if !n.IsProcessing(ctx) {
				sublog.Debug().Msg("node is not stuck, ignoring")
				return
			}
			_, deleteErr = n.DeleteRevisionUnchecked(ctx, "")
		} else {
			versionID := time.Unix(int64(ev.Timestamp.Seconds), int64(ev.Timestamp.Nanos)).UTC().Format(time.RFC3339Nano)
			deleteErr = fs.deleteRevisionFile(ctx, n, n.ID+node.RevisionIDDelimiter+versionID)
		}
		if deleteErr != nil {
			sublog.Error().Err(deleteErr).Msg("Failed to delete revision")
		}
	default:
		log.Error().Interface("event", ev).Msg("Unknown event")
	}
}

// WithDisabledSpaces returns a filesystem that can list disabled spaces
func (fs *Decomposedfs) WithDisabledSpaces() storage.FS {
	f := *fs
	f.lu = f.lu.WithDisabledSpaces()
	return &f
}

// Shutdown shuts down the storage
func (fs *Decomposedfs) Shutdown(ctx context.Context) error {
	// stop the background work of the tree first, e.g. the posix watcher, whose assimilation can create revisions, so
	// that it picks up no new changes. An assimilation that is already running may still create a revision after the
	// revision cleanup has stopped: its cleanup then waits for the next change of the node.
	treeErr := fs.tp.Shutdown(ctx)
	// stop the background revision cleanup workers, see revisioncleanup.Service.Shutdown
	return stderrors.Join(treeErr, fs.revisionsCleanup.Shutdown(ctx))
}

// Capabilities declares decomposedfs fully writeable, stated explicitly so it is
// a decision here and not an inherited default.
func (fs *Decomposedfs) Capabilities(_ context.Context) storage.Capabilities {
	return storage.FullCapabilities()
}

// GetQuota returns the quota available
// TODO Document in the cs3 should we return quota or free space?
func (fs *Decomposedfs) GetQuota(ctx context.Context, ref *provider.Reference) (total uint64, inUse uint64, remaining uint64, err error) {
	ctx, span := tracer.Start(ctx, "GetQuota")
	defer span.End()
	var n *node.Node
	if ref == nil {
		err = errtypes.BadRequest("no space given")
		return 0, 0, 0, err
	}
	if n, err = fs.lu.NodeFromResource(ctx, ref); err != nil {
		return 0, 0, 0, err
	}

	if !n.Exists {
		err = errtypes.NotFound(filepath.Join(n.ParentID, n.Name))
		return 0, 0, 0, err
	}

	rp, err := fs.p.AssemblePermissions(ctx, n)
	switch {
	case err != nil:
		return 0, 0, 0, err
	case !rp.GetQuota && !fs.canListAllSpaces(ctx, n):
		f, _ := storagespace.FormatReference(ref)
		if rp.Stat {
			return 0, 0, 0, errtypes.PermissionDenied(f)
		}
		return 0, 0, 0, errtypes.NotFound(f)
	}

	// FIXME move treesize & quota to fieldmask
	ri, err := n.AsResourceInfo(ctx, rp, []string{"treesize", "quota"}, []string{}, true)
	if err != nil {
		return 0, 0, 0, err
	}

	quotaStr := node.QuotaUnknown
	if ri.Opaque != nil && ri.Opaque.Map != nil && ri.Opaque.Map["quota"] != nil && ri.Opaque.Map["quota"].Decoder == "plain" {
		quotaStr = string(ri.Opaque.Map["quota"].Value)
	}

	return fs.calculateTotalUsedRemaining(quotaStr, ri.Size)
}

func (fs *Decomposedfs) calculateTotalUsedRemaining(quotaStr string, inUse uint64) (uint64, uint64, uint64, error) {
	var err error
	var total uint64

	remaining := uint64(math.MaxUint64)
	switch quotaStr {
	case node.QuotaUncalculated, node.QuotaUnknown:
		// best we can do is return current total
		// TODO indicate unlimited total? -> in opaque data?
	case node.QuotaUnlimited:
		total = 0
	default:
		total, err = strconv.ParseUint(quotaStr, 10, 64)
		if err != nil {
			return 0, 0, 0, err
		}

		switch {
		case total > inUse:
			remaining = total - inUse
		case total <= inUse:
			remaining = 0
		}

	}
	return total, inUse, remaining, nil
}

// CreateHome creates a new home node for the given user
func (fs *Decomposedfs) CreateHome(ctx context.Context) (err error) {
	ctx, span := tracer.Start(ctx, "CreateHome")
	defer span.End()
	if fs.o.UserLayout == "" {
		return errtypes.NotSupported("Decomposedfs: CreateHome() home supported disabled")
	}

	u := ctxpkg.ContextMustGetUser(ctx)
	res, err := fs.CreateStorageSpace(ctx, &provider.CreateStorageSpaceRequest{
		Type:  _spaceTypePersonal,
		Owner: u,
	})
	if err != nil {
		return err
	}
	if res.Status.Code != rpcv1beta1.Code_CODE_OK {
		return errtypes.NewErrtypeFromStatus(res.Status)
	}
	return nil
}

// GetHome is called to look up the home path for a user
// It is NOT supposed to return the internal path but the external path
func (fs *Decomposedfs) GetHome(ctx context.Context) (string, error) {
	ctx, span := tracer.Start(ctx, "GetHome")
	defer span.End()
	if fs.o.UserLayout == "" {
		return "", errtypes.NotSupported("Decomposedfs: GetHome() home supported disabled")
	}
	u := ctxpkg.ContextMustGetUser(ctx)
	layout := templates.WithUser(u, fs.o.UserLayout)
	return filepath.Join(fs.o.Root, layout), nil // TODO use a namespace?
}

// GetPathByID returns the fn pointed by the file id, without the internal namespace
func (fs *Decomposedfs) GetPathByID(ctx context.Context, id *provider.ResourceId) (string, error) {
	ctx, span := tracer.Start(ctx, "GetPathByID")
	defer span.End()
	n, err := fs.lu.NodeFromID(ctx, id)
	if err != nil {
		return "", err
	}
	rp, err := fs.p.AssemblePermissions(ctx, n)
	switch {
	case err != nil:
		return "", err
	case !rp.GetPath:
		f := storagespace.FormatResourceID(id)
		if rp.Stat {
			return "", errtypes.PermissionDenied(f)
		}
		return "", errtypes.NotFound(f)
	}

	hp := func(n *node.Node) bool {
		perms, err := fs.p.AssemblePermissions(ctx, n)
		if err != nil {
			return false
		}
		return perms.GetPath
	}
	return fs.lu.Path(ctx, n, hp)
}

// CreateDir creates the specified directory
func (fs *Decomposedfs) CreateDir(ctx context.Context, ref *provider.Reference) (_ *storage.CreateDirResult, err error) {
	unlockSpace, lockErr := fs.lockSpaces(ref)
	if lockErr != nil {
		return nil, lockErr
	}
	defer unlockSpace()

	ctx, span := tracer.Start(ctx, "CreateDir")
	defer span.End()

	name := path.Base(ref.Path)
	if name == "" || name == "." || name == "/" {
		return nil, errtypes.BadRequest("Invalid path: " + ref.Path)
	}

	parentRef := &provider.Reference{
		ResourceId: ref.ResourceId,
		Path:       path.Dir(ref.Path),
	}

	// verify parent exists
	var n *node.Node
	if n, err = fs.lu.NodeFromResource(ctx, parentRef); err != nil {
		if e, ok := err.(errtypes.NotFound); ok {
			return nil, errtypes.PreconditionFailed(e.Error())
		}
		return nil, err
	}
	// TODO check if user has access to root / space
	if !n.Exists {
		return nil, errtypes.PreconditionFailed(parentRef.Path)
	}

	rp, err := fs.p.AssemblePermissions(ctx, n)
	switch {
	case err != nil:
		return nil, err
	case !rp.CreateContainer:
		f, _ := storagespace.FormatReference(ref)
		if rp.Stat {
			return nil, errtypes.PermissionDenied(f)
		}
		return nil, errtypes.NotFound(f)
	}

	spaceOwner := n.SpaceOwnerOrManager(ctx)

	// check lock
	if err := n.CheckLock(ctx); err != nil {
		return nil, err
	}

	// verify child does not exist, yet
	if n, err = n.Child(ctx, name); err != nil {
		return nil, err
	}
	if n.Exists {
		return nil, errtypes.AlreadyExists(ref.Path)
	}

	if err = fs.tp.CreateDir(ctx, n); err != nil {
		return nil, err
	}
	setAuditItem(ctx, n)
	fs.setAuditPath(ctx, n, ref)

	return &storage.CreateDirResult{SpaceOwner: spaceOwner, SpaceID: n.SpaceID, ResourceID: &provider.ResourceId{OpaqueId: n.ID, SpaceId: n.SpaceID}}, nil
}

// TouchFile as defined in the storage.FS interface
func (fs *Decomposedfs) TouchFile(ctx context.Context, ref *provider.Reference, markprocessing bool, mtime string) (*storage.TouchFileResult, error) {
	unlockSpace, lockErr := fs.lockSpaces(ref)
	if lockErr != nil {
		return nil, lockErr
	}
	defer unlockSpace()

	ctx, span := tracer.Start(ctx, "TouchFile")
	defer span.End()
	parentRef := &provider.Reference{
		ResourceId: ref.ResourceId,
		Path:       path.Dir(ref.Path),
	}

	// verify parent exists
	parent, err := fs.lu.NodeFromResource(ctx, parentRef)
	if err != nil {
		return nil, errtypes.InternalError(err.Error())
	}
	if !parent.Exists {
		return nil, errtypes.NotFound(parentRef.Path)
	}

	n, err := fs.lu.NodeFromResource(ctx, ref)
	if err != nil {
		return nil, errtypes.InternalError(err.Error())
	}

	// new file: check write permission on parent, not the not-yet-existing node
	permNode := n
	if !n.Exists {
		permNode = parent
	}
	rp, err := fs.p.AssemblePermissions(ctx, permNode)
	switch {
	case err != nil:
		return nil, err
	case !rp.InitiateFileUpload:
		f, _ := storagespace.FormatReference(ref)
		if rp.Stat {
			return nil, errtypes.PermissionDenied(f)
		}
		return nil, errtypes.NotFound(f)
	}

	spaceOwner := n.SpaceOwnerOrManager(ctx)

	// check lock
	if err := n.CheckLock(ctx); err != nil {
		return nil, err
	}
	if err := fs.tp.TouchFile(ctx, n, markprocessing, mtime); err != nil {
		return nil, err
	}
	return &storage.TouchFileResult{SpaceOwner: spaceOwner, SpaceID: n.SpaceID, ResourceID: &provider.ResourceId{OpaqueId: n.ID, SpaceId: n.SpaceID}}, nil
}

// CreateReference creates a reference as a node folder with the target stored in extended attributes
// There is no difference between the /Shares folder and normal nodes because the storage is not supposed to be accessible
// without the storage provider. In effect everything is a shadow namespace.
// FIXME: This comment should explain briefly what a reference is in this context.
func (fs *Decomposedfs) CreateReference(ctx context.Context, p string, targetURI *url.URL) (err error) {
	return errtypes.NotSupported("not implemented")
}

// Move moves a resource from one reference to another
func (fs *Decomposedfs) Move(ctx context.Context, oldRef, newRef *provider.Reference) (*storage.MoveResult, error) {
	ctx, span := tracer.Start(ctx, "Move")
	defer span.End()
	var oldNode, newNode *node.Node
	var err error
	if oldNode, err = fs.lu.NodeFromResource(ctx, oldRef); err != nil {
		return nil, err
	}

	if !oldNode.Exists {
		return nil, errtypes.NotFound(filepath.Join(oldNode.ParentID, oldNode.Name))
	}
	setAuditItem(ctx, oldNode)
	fs.setAuditPath(ctx, oldNode, oldRef)

	orp, err := fs.p.AssemblePermissions(ctx, oldNode)
	switch {
	case err != nil:
		return nil, err
	case !orp.Move:
		f, _ := storagespace.FormatReference(oldRef)
		if orp.Stat {
			return nil, errtypes.PermissionDenied(f)
		}
		return nil, errtypes.NotFound(f)
	}
	parentAllowsMove := func(parentPerms *provider.ResourcePermissions) bool {
		return parentPerms.GetMove()
	}
	if err := fs.checkParentPermission(ctx, oldNode, oldRef, parentAllowsMove); err != nil {
		return nil, err
	}

	if newNode, err = fs.lu.NodeFromResource(ctx, newRef); err != nil {
		return nil, err
	}
	if err := fs.checkDestination(ctx, oldNode, newNode, newRef); err != nil {
		return nil, err
	}

	nrp, err := fs.p.AssemblePermissions(ctx, newNode)
	switch {
	case err != nil:
		return nil, err
	case oldNode.IsDir(ctx) && !nrp.CreateContainer:
		f, _ := storagespace.FormatReference(newRef)
		if nrp.Stat {
			return nil, errtypes.PermissionDenied(f)
		}
		return nil, errtypes.NotFound(f)
	case !oldNode.IsDir(ctx) && !nrp.InitiateFileUpload:
		f, _ := storagespace.FormatReference(newRef)
		if nrp.Stat {
			return nil, errtypes.PermissionDenied(f)
		}
		return nil, errtypes.NotFound(f)
	}

	// Set space owner in context
	storagespace.ContextSetSpaceOwner(ctx, newNode.SpaceOwnerOrManager(ctx))

	if err := fs.checkSource(ctx, oldNode, oldRef); err != nil {
		return nil, err
	}

	crossSpace := oldNode.SpaceID != newNode.SpaceID
	var exclusive []string
	if crossSpace {
		exclusive = []string{oldNode.SpaceID}
		if !orp.Delete {
			f, _ := storagespace.FormatReference(oldRef)
			return nil, errtypes.PermissionDenied(f)
		}
		parentAllowsDelete := func(parentPerms *provider.ResourcePermissions) bool {
			return parentPerms.GetDelete()
		}
		if err := fs.checkParentPermission(ctx, oldNode, oldRef, parentAllowsDelete); err != nil {
			return nil, err
		}
		if err := fs.checkMovableAcrossSpaces(ctx, oldNode, newNode); err != nil {
			return nil, err
		}
		if stager, ok := fs.tp.(moveStager); ok {
			st, err := stager.StageMove(ctx, oldNode, newNode)
			if err != nil {
				return nil, err
			}
			if st != nil {
				defer st.Discard(context.WithoutCancel(ctx))
				ctx = movetx.ContextWithStage(ctx, st)
			}
		}
	}
	unlock, err := fs.spaceLocks.Lock(exclusive, []string{oldNode.SpaceID, newNode.SpaceID})
	if err != nil {
		return nil, err
	}
	defer func() { _ = unlock() }()

	if oldNode, err = fs.relookup(ctx, oldRef, oldNode); err != nil {
		return nil, err
	}
	if err := fs.checkSource(ctx, oldNode, oldRef); err != nil {
		return nil, err
	}
	if newNode, err = fs.lu.NodeFromResource(ctx, newRef); err != nil {
		return nil, err
	}
	if err := fs.checkDestination(ctx, oldNode, newNode, newRef); err != nil {
		return nil, err
	}
	if crossSpace {
		if err := fs.checkMovableAcrossSpaces(ctx, oldNode, newNode); err != nil {
			return nil, err
		}
	}

	unshared, err := fs.tp.Move(ctx, oldNode, newNode)
	if err != nil {
		return nil, err
	}
	unsharedAt := time.Now()
	for _, id := range unshared {
		id.StorageId = oldRef.GetResourceId().GetStorageId()
	}

	log := appctx.GetLogger(ctx)
	newResolved := newRef
	if nref, err := fs.refFromNode(ctx, newNode, newRef.GetResourceId().GetStorageId(), nrp); err == nil {
		newResolved = nref
	} else {
		log.Error().Err(err).Msg("move: failed to resolve new reference")
	}
	oldResolved := oldRef
	if oref, err := fs.refFromNode(ctx, oldNode, oldRef.GetResourceId().GetStorageId(), orp); err == nil {
		oldResolved = oref
	} else {
		log.Error().Err(err).Msg("move: failed to resolve old reference")
	}
	return &storage.MoveResult{
		SpaceOwner:   newNode.SpaceOwnerOrManager(ctx),
		OldReference: oldResolved,
		NewReference: newResolved,
		UnsharedIDs:  unshared,
		UnsharedAt:   unsharedAt,
	}, nil
}

// GetMD returns the metadata for the specified resource
func (fs *Decomposedfs) GetMD(ctx context.Context, ref *provider.Reference, mdKeys []string, fieldMask []string) (ri *provider.ResourceInfo, err error) {
	ctx, span := tracer.Start(ctx, "GetMD")
	defer span.End()
	var node *node.Node
	if node, err = fs.lu.NodeFromResource(ctx, ref); err != nil {
		return
	}

	if !node.Exists {
		err = errtypes.NotFound(filepath.Join(node.ParentID, node.Name))
		return
	}

	rp, err := fs.p.AssemblePermissions(ctx, node)
	switch {
	case err != nil:
		return nil, err
	case !rp.Stat:
		f, _ := storagespace.FormatReference(ref)
		return nil, errtypes.NotFound(f)
	}

	md, err := node.AsResourceInfo(ctx, rp, mdKeys, fieldMask, utils.IsRelativeReference(ref))
	if err != nil {
		return nil, err
	}

	addSpace := len(fieldMask) == 0
	for _, p := range fieldMask {
		if p == "space" || p == "*" {
			addSpace = true
			break
		}
	}
	if addSpace {
		if md.Space, err = fs.StorageSpaceFromNode(ctx, node, true); err != nil {
			return nil, err
		}
	}

	return md, nil
}

// ListFolder returns a list of resources in the specified folder
func (fs *Decomposedfs) ListFolder(ctx context.Context, ref *provider.Reference, mdKeys []string, fieldMask []string) ([]*provider.ResourceInfo, error) {
	ctx, span := tracer.Start(ctx, "ListFolder")
	defer span.End()
	n, err := fs.lu.NodeFromResource(ctx, ref)
	if err != nil {
		return nil, err
	}

	if !n.Exists {
		return nil, errtypes.NotFound(filepath.Join(n.ParentID, n.Name))
	}

	rp, err := fs.p.AssemblePermissions(ctx, n)
	switch {
	case err != nil:
		return nil, err
	case !rp.ListContainer:
		f, _ := storagespace.FormatReference(ref)
		if rp.Stat {
			return nil, errtypes.PermissionDenied(f)
		}
		return nil, errtypes.NotFound(f)
	}

	children, err := fs.tp.ListFolder(ctx, n)
	if err != nil {
		return nil, err
	}

	numWorkers := fs.o.MaxConcurrency
	if len(children) < numWorkers {
		numWorkers = len(children)
	}
	work := make(chan *node.Node, len(children))
	results := make(chan *provider.ResourceInfo, len(children))

	g, ctx := errgroup.WithContext(ctx)

	// Distribute work
	g.Go(func() error {
		defer close(work)
		for _, child := range children {
			select {
			case work <- child:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	})

	// Spawn workers that'll concurrently work the queue
	for i := 0; i < numWorkers; i++ {
		g.Go(func() error {
			for child := range work {
				// copy the parent's permissions: the workers must not share them
				np := proto.Clone(rp).(*provider.ResourcePermissions)
				// add this childs permissions
				pset, _ := child.PermissionSet(ctx)
				node.AddPermissions(np, pset)
				ri, err := child.AsResourceInfo(ctx, np, mdKeys, fieldMask, utils.IsRelativeReference(ref))
				if err != nil {
					return errtypes.InternalError(err.Error())
				}
				select {
				case results <- ri:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		})
	}

	// Wait for things to settle down, then close results chan
	go func() {
		_ = g.Wait() // error is checked later
		close(results)
	}()

	finfos := make([]*provider.ResourceInfo, len(children))
	i := 0
	for fi := range results {
		finfos[i] = fi
		i++
	}

	if err := g.Wait(); err != nil {
		return nil, err
	}

	return finfos, nil
}

// AddLabel adds a favorite
func (fs *Decomposedfs) AddLabel(ctx context.Context, ref *provider.Reference, uid *user.UserId, label string) error {
	unlockSpace, lockErr := fs.lockSpaces(ref)
	if lockErr != nil {
		return lockErr
	}
	defer unlockSpace()

	if label != "favorite" {
		return errtypes.BadRequest("unsupported label: " + label)
	}

	ctx, span := tracer.Start(ctx, "AddLabel")
	defer span.End()
	n, err := fs.lu.NodeFromResource(ctx, ref)
	if err != nil {
		return err
	}
	if !n.Exists {
		return errtypes.NotFound(filepath.Join(n.ParentID, n.Name))
	}

	rp, err := fs.p.AssemblePermissions(ctx, n)
	if err != nil {
		return err
	}
	if !rp.Stat {
		return errtypes.PermissionDenied("stat")
	}

	return n.SetFavorite(ctx, uid)
}

// RemoveLabel removes a favorite
func (fs *Decomposedfs) RemoveLabel(ctx context.Context, ref *provider.Reference, uid *user.UserId, label string) error {
	unlockSpace, lockErr := fs.lockSpaces(ref)
	if lockErr != nil {
		return lockErr
	}
	defer unlockSpace()

	if label != "favorite" {
		return errtypes.BadRequest("unsupported label: " + label)
	}

	ctx, span := tracer.Start(ctx, "RemoveLabel")
	defer span.End()
	n, err := fs.lu.NodeFromResource(ctx, ref)
	if err != nil {
		return err
	}
	if !n.Exists {
		return errtypes.NotFound(filepath.Join(n.ParentID, n.Name))
	}

	rp, err := fs.p.AssemblePermissions(ctx, n)
	if err != nil {
		return err
	}
	if !rp.Stat {
		return errtypes.PermissionDenied("stat")
	}

	return n.UnsetFavorite(ctx, uid)
}

// Delete deletes the specified resource
func (fs *Decomposedfs) Delete(ctx context.Context, ref *provider.Reference) (dr *storage.DeleteResult, err error) {
	unlockSpace, lockErr := fs.lockSpaces(ref)
	if lockErr != nil {
		return nil, lockErr
	}
	defer unlockSpace()

	ctx, span := tracer.Start(ctx, "Delete")
	defer span.End()
	var node *node.Node
	if node, err = fs.lu.NodeFromResource(ctx, ref); err != nil {
		return nil, err
	}
	if !node.Exists {
		return nil, errtypes.NotFound(filepath.Join(node.ParentID, node.Name))
	}

	if node.IsProcessing(ctx) {
		return nil, errtypes.TooEarly("file is processing")
	}
	setAuditItem(ctx, node)
	fs.setAuditPath(ctx, node, ref)

	rp, err := fs.p.AssemblePermissions(ctx, node)
	switch {
	case err != nil:
		return nil, err
	case !rp.Delete:
		f, _ := storagespace.FormatReference(ref)
		if rp.Stat {
			return nil, errtypes.PermissionDenied(f)
		}
		return nil, errtypes.NotFound(f)
	}
	parentAllowsDelete := func(parentPerms *provider.ResourcePermissions) bool {
		return parentPerms.GetDelete()
	}
	if err := fs.checkParentPermission(ctx, node, ref, parentAllowsDelete); err != nil {
		return nil, err
	}

	if err := node.CheckLock(ctx); err != nil {
		return nil, err
	}
	if node.IsProcessing(ctx) {
		return nil, errtypes.ResourceProcessing(ref.String())
	}

	if err := fs.tp.Delete(ctx, node); err != nil {
		return nil, err
	}
	return &storage.DeleteResult{
		SpaceOwner: node.SpaceOwnerOrManager(ctx),
		ResourceId: &provider.ResourceId{
			SpaceId:  node.SpaceID,
			OpaqueId: node.ID,
		},
	}, nil
}

// Download returns a reader to the specified resource
func (fs *Decomposedfs) Download(ctx context.Context, ref *provider.Reference, openReaderFunc func(md *provider.ResourceInfo) bool) (*provider.ResourceInfo, io.ReadCloser, error) {
	ctx, span := tracer.Start(ctx, "Download")
	defer span.End()
	// check if we are trying to download a revision
	// TODO the CS3 api should allow initiating a revision download
	if ref.ResourceId != nil && strings.Contains(ref.ResourceId.OpaqueId, node.RevisionIDDelimiter) {
		return fs.DownloadRevision(ctx, ref, ref.ResourceId.OpaqueId, openReaderFunc)
	}

	n, err := fs.lu.NodeFromResource(ctx, ref)
	if err != nil {
		return nil, nil, err
	}

	if !n.Exists {
		err = errtypes.NotFound(filepath.Join(n.ParentID, n.Name))
		return nil, nil, err
	}

	if n.IsProcessing(ctx) && !fs.recoverInterruptedUpload(ctx, n) {
		return nil, nil, errtypes.TooEarly("file is still being processed")
	}

	rp, err := fs.p.AssemblePermissions(ctx, n)
	switch {
	case err != nil:
		return nil, nil, err
	case !rp.InitiateFileDownload:
		f, _ := storagespace.FormatReference(ref)
		if rp.Stat {
			return nil, nil, errtypes.PermissionDenied(f)
		}
		return nil, nil, errtypes.NotFound(f)
	}

	ri, err := n.AsResourceInfo(ctx, rp, nil, []string{"size", "mimetype", "etag"}, true)
	if err != nil {
		return nil, nil, err
	}
	if openReaderFunc(ri) {
		// A concurrent upload finalization can replace and delete the blob between resolving
		// the node and opening the blob. If opening fails and the blob id of the node has
		// changed, retry with the new blob.
		log := appctx.GetLogger(ctx)
		for attempt := 1; ; attempt++ {
			reader, err := fs.tp.ReadBlob(n)
			if err == nil {
				return ri, reader, nil
			}
			err = errors.Wrap(err, "Decomposedfs: error download blob '"+n.ID+"'")
			if attempt == maxDownloadAttempts {
				return nil, nil, err
			}

			currentNode, readErr := node.ReadNode(ctx, fs.lu, n.SpaceID, n.ID, "", true, n.SpaceRoot, false)
			if readErr != nil {
				log.Warn().Err(readErr).AnErr("blobError", err).Str("nodeid", n.ID).Msg("could not re-read node after failing to open blob")
				return nil, nil, err
			}
			if !currentNode.Exists {
				return nil, nil, errtypes.NotFound(filepath.Join(n.ParentID, n.Name))
			}
			// a newer upload may have marked the node as processing, its blob is not written yet.
			if currentNode.IsProcessing(ctx) {
				return nil, nil, errtypes.TooEarly("file is still being processed")
			}
			if currentNode.BlobID != n.BlobID {
				// the blob was replaced: retry with the new one
				refreshed, riErr := currentNode.AsResourceInfo(ctx, rp, nil, []string{"size", "mimetype", "etag"}, true)
				if riErr != nil {
					log.Warn().Err(err).Str("nodeid", n.ID).Msg("dropped blob error, could not refresh resource info of replaced blob")
					return nil, nil, riErr
				}
				log.Debug().
					Err(err).
					Str("nodeid", n.ID).
					Str("oldblobid", n.BlobID).
					Str("newblobid", currentNode.BlobID).
					Int("attempt", attempt).
					Msg("blob was replaced while opening it, retrying")
				n, ri = currentNode, refreshed
				continue
			}
			return nil, nil, err
		}
	}
	return ri, nil, nil
}

// GetLock returns an existing lock on the given reference
func (fs *Decomposedfs) GetLock(ctx context.Context, ref *provider.Reference) (*provider.Lock, error) {
	ctx, span := tracer.Start(ctx, "GetLock")
	defer span.End()
	node, err := fs.lu.NodeFromResource(ctx, ref)
	if err != nil {
		return nil, errors.Wrap(err, "Decomposedfs: error resolving ref")
	}

	if !node.Exists {
		err = errtypes.NotFound(filepath.Join(node.ParentID, node.Name))
		return nil, err
	}

	rp, err := fs.p.AssemblePermissions(ctx, node)
	switch {
	case err != nil:
		return nil, err
	case !rp.InitiateFileDownload:
		f, _ := storagespace.FormatReference(ref)
		if rp.Stat {
			return nil, errtypes.PermissionDenied(f)
		}
		return nil, errtypes.NotFound(f)
	}

	return node.ReadLock(ctx, false)
}

// SetLock puts a lock on the given reference
func (fs *Decomposedfs) SetLock(ctx context.Context, ref *provider.Reference, lock *provider.Lock) (*storage.SetLockResult, error) {
	unlockSpace, lockErr := fs.lockSpaces(ref)
	if lockErr != nil {
		return nil, lockErr
	}
	defer unlockSpace()

	ctx, span := tracer.Start(ctx, "SetLock")
	defer span.End()
	node, err := fs.lu.NodeFromResource(ctx, ref)
	if err != nil {
		return nil, errors.Wrap(err, "Decomposedfs: error resolving ref")
	}

	if !node.Exists {
		return nil, errtypes.NotFound(filepath.Join(node.ParentID, node.Name))
	}

	setAuditItem(ctx, node)
	fs.setAuditPath(ctx, node, ref)

	rp, err := fs.p.AssemblePermissions(ctx, node)
	switch {
	case err != nil:
		return nil, err
	case !rp.InitiateFileUpload:
		f, _ := storagespace.FormatReference(ref)
		if rp.Stat {
			return nil, errtypes.PermissionDenied(f)
		}
		return nil, errtypes.NotFound(f)
	}

	spaceOwner := node.SpaceOwnerOrManager(ctx)

	if err := node.SetLock(ctx, lock); err != nil {
		return nil, err
	}
	return &storage.SetLockResult{SpaceOwner: spaceOwner, SpaceID: node.SpaceID}, nil
}

// RefreshLock refreshes an existing lock on the given reference
func (fs *Decomposedfs) RefreshLock(ctx context.Context, ref *provider.Reference, lock *provider.Lock, existingLockID string) error {
	unlockSpace, lockErr := fs.lockSpaces(ref)
	if lockErr != nil {
		return lockErr
	}
	defer unlockSpace()

	ctx, span := tracer.Start(ctx, "RefreshLock")
	defer span.End()
	if lock.LockId == "" {
		return errtypes.BadRequest("missing lockid")
	}

	node, err := fs.lu.NodeFromResource(ctx, ref)
	if err != nil {
		return errors.Wrap(err, "Decomposedfs: error resolving ref")
	}

	if !node.Exists {
		return errtypes.NotFound(filepath.Join(node.ParentID, node.Name))
	}

	rp, err := fs.p.AssemblePermissions(ctx, node)
	switch {
	case err != nil:
		return err
	case !rp.InitiateFileUpload:
		f, _ := storagespace.FormatReference(ref)
		if rp.Stat {
			return errtypes.PermissionDenied(f)
		}
		return errtypes.NotFound(f)
	}

	return node.RefreshLock(ctx, lock, existingLockID)
}

// Unlock removes an existing lock from the given reference
func (fs *Decomposedfs) Unlock(ctx context.Context, ref *provider.Reference, lock *provider.Lock) (*storage.UnlockResult, error) {
	unlockSpace, lockErr := fs.lockSpaces(ref)
	if lockErr != nil {
		return nil, lockErr
	}
	defer unlockSpace()

	ctx, span := tracer.Start(ctx, "Unlock")
	defer span.End()
	if lock.LockId == "" {
		return nil, errtypes.BadRequest("missing lockid")
	}

	node, err := fs.lu.NodeFromResource(ctx, ref)
	if err != nil {
		return nil, errors.Wrap(err, "Decomposedfs: error resolving ref")
	}

	if !node.Exists {
		return nil, errtypes.NotFound(filepath.Join(node.ParentID, node.Name))
	}

	setAuditItem(ctx, node)
	fs.setAuditPath(ctx, node, ref)

	rp, err := fs.p.AssemblePermissions(ctx, node)
	switch {
	case err != nil:
		return nil, err
	case !rp.InitiateFileUpload: // TODO do we need a dedicated permission?
		f, _ := storagespace.FormatReference(ref)
		if rp.Stat {
			return nil, errtypes.PermissionDenied(f)
		}
		return nil, errtypes.NotFound(f)
	}

	spaceOwner := node.SpaceOwnerOrManager(ctx)

	if err := node.Unlock(ctx, lock); err != nil {
		return nil, err
	}
	return &storage.UnlockResult{SpaceOwner: spaceOwner, SpaceID: node.SpaceID}, nil
}

func (fs *Decomposedfs) ListRecycle(ctx context.Context, space *provider.Reference, key, relativePath string) ([]*provider.RecycleItem, error) {
	_, span := tracer.Start(ctx, "ListRecycle")
	defer span.End()

	spaceID := space.GetResourceId().GetSpaceId()
	if spaceID == "" {
		return nil, errtypes.BadRequest("missing space reference, needs a space id")
	}
	if key == "" && relativePath != "" {
		return nil, errtypes.BadRequest("key is required when navigating with a path")
	}

	// check permissions
	trashnode, err := fs.lu.NodeFromSpaceID(ctx, spaceID)
	if err != nil {
		return nil, err
	}
	rp, err := fs.p.AssembleTrashPermissions(ctx, trashnode)
	switch {
	case err != nil:
		return nil, err
	case !rp.ListRecycle:
		if rp.Stat {
			return nil, errtypes.PermissionDenied(key)
		}
		return nil, errtypes.NotFound(key)
	}

	return fs.trashbin.ListRecycle(ctx, spaceID, key, relativePath)
}

// RestoreRecycleItem restores a recycle item
// The ref is used to determine the space
// The key is used to determine the recycle item. It is the node id of the recycle item, returned by ListRecycle
// The relativePath is the path is the path relative to the recycle item in case a child should be restored
// The restoreRef is the reference where the item should be restored to
func (fs *Decomposedfs) RestoreRecycleItem(ctx context.Context, space *provider.Reference, key, relativePath string, restoreRef *provider.Reference) (*storage.RestoreRecycleItemResult, error) {
	unlockSpace, lockErr := fs.lockSpaces(space, restoreRef)
	if lockErr != nil {
		return nil, lockErr
	}
	defer unlockSpace()

	_, span := tracer.Start(ctx, "RestoreRecycleItem")
	defer span.End()

	spaceID := space.GetResourceId().GetSpaceId()
	if spaceID == "" {
		return nil, errtypes.BadRequest("missing space reference, needs a space id")
	}
	if key == "" && relativePath != "" {
		return nil, errtypes.BadRequest("key is required when navigating with a path")
	}

	trashItem := &provider.ResourceId{
		SpaceId:  spaceID,
		OpaqueId: key,
	}

	restoreBaseNode, err := fs.lu.NodeFromID(ctx, trashItem)
	if err != nil {
		return nil, err
	}

	// check permissions of deleted node
	rp, err := fs.p.AssembleTrashPermissions(ctx, restoreBaseNode)
	switch {
	case err != nil:
		return nil, err
	case !rp.RestoreRecycleItem:
		if rp.Stat {
			return nil, errtypes.PermissionDenied(key)
		}
		return nil, errtypes.NotFound(key)
	}

	restoredNode, err := fs.trashbin.RestoreRecycleItem(ctx, spaceID, key, relativePath, restoreRef)
	if err != nil {
		return nil, err
	}

	var sizeDiff int64
	if restoredNode.IsDir(ctx) {
		treeSize, err := restoredNode.GetTreeSize(ctx)
		if err != nil {
			return nil, err
		}
		sizeDiff = int64(treeSize)

		// Warmup posix IDCache if restored path is a directory
		if cachingTree, ok := fs.tp.(IDCachingTree); ok {
			_ = cachingTree.WarmupIDCache(restoredNode.InternalPath(), true, false)
		}
	} else {
		sizeDiff = restoredNode.Blobsize
	}

	if err := fs.tp.Propagate(ctx, restoredNode, sizeDiff); err != nil {
		return nil, err
	}
	return &storage.RestoreRecycleItemResult{SpaceOwner: restoredNode.SpaceOwnerOrManager(ctx), SpaceID: restoredNode.SpaceID}, nil
}

func (fs *Decomposedfs) PurgeRecycleItem(ctx context.Context, space *provider.Reference, key, relativePath string) error {
	unlockSpace, lockErr := fs.lockSpaces(space)
	if lockErr != nil {
		return lockErr
	}
	defer unlockSpace()

	_, span := tracer.Start(ctx, "PurgeRecycleItem")
	defer span.End()

	spaceID := space.GetResourceId().GetSpaceId()
	if spaceID == "" {
		return errtypes.BadRequest("missing space reference, needs a space id")
	}
	if key == "" && relativePath != "" {
		return errtypes.BadRequest("key is required when navigating with a path")
	}

	trashItem := &provider.ResourceId{
		SpaceId:  spaceID,
		OpaqueId: key,
	}

	trashBaseNode, err := fs.lu.NodeFromID(ctx, trashItem)
	if err != nil {
		return err
	}

	// check permissions of deleted node
	rp, err := fs.p.AssembleTrashPermissions(ctx, trashBaseNode)
	switch {
	case err != nil:
		return err
	case !rp.PurgeRecycle:
		if rp.Stat {
			return errtypes.PermissionDenied(key)
		}
		return errtypes.NotFound(key)
	}

	return fs.trashbin.PurgeRecycleItem(ctx, spaceID, key, relativePath)
}

func (fs *Decomposedfs) EmptyRecycle(ctx context.Context, space *provider.Reference) error {
	unlockSpace, lockErr := fs.lockSpaces(space)
	if lockErr != nil {
		return lockErr
	}
	defer unlockSpace()

	_, span := tracer.Start(ctx, "EmptyRecycle")
	defer span.End()

	spaceID := space.GetResourceId().GetSpaceId()
	if spaceID == "" {
		return errtypes.BadRequest("missing space reference, needs a space id")
	}

	trashItem := &provider.ResourceId{
		SpaceId:  spaceID,
		OpaqueId: spaceID,
	}
	trashBaseNode, err := fs.lu.NodeFromID(ctx, trashItem)
	if err != nil {
		return err
	}
	// check permissions of space: emptying the trash bin permanently deletes
	// every item in it, so it requires the same permission as purging a
	// single item. Being able to list the trash bin is not enough.
	rp, err := fs.p.AssembleTrashPermissions(ctx, trashBaseNode)
	switch {
	case err != nil:
		return err
	case !rp.PurgeRecycle:
		if rp.Stat {
			return errtypes.PermissionDenied(spaceID)
		}
		return errtypes.NotFound(spaceID)
	}
	return fs.trashbin.EmptyRecycle(ctx, spaceID)
}

// checkParentPermission checks the permission to take n out of its parent, by
// deleting or moving it. A grant on n itself, like a share, does not allow
// that, the permission has to come from the parent or above.
func (fs *Decomposedfs) checkParentPermission(ctx context.Context, n *node.Node, ref *provider.Reference, allowed func(*provider.ResourcePermissions) bool) error {
	if n.IsSpaceRoot(ctx) {
		return nil
	}
	parent, err := n.Parent(ctx)
	if err != nil {
		return err
	}
	pp, err := fs.p.AssemblePermissions(ctx, parent)
	if err != nil {
		return err
	}
	if !allowed(pp) {
		f, _ := storagespace.FormatReference(ref)
		return errtypes.PermissionDenied(f)
	}
	return nil
}

func (fs *Decomposedfs) getNodePath(ctx context.Context, n *node.Node, perms *provider.ResourcePermissions) (string, error) {
	hp := func(n *node.Node) bool {
		return perms.GetGetPath()
	}
	return fs.lu.Path(ctx, n, hp)
}

func (fs *Decomposedfs) refFromNode(ctx context.Context, n *node.Node, storageId string, perms *provider.ResourcePermissions) (*provider.Reference, error) {
	var err error
	if perms == nil {
		perms, err = fs.p.AssemblePermissions(ctx, n)
		if err != nil {
			return nil, err
		}
	}
	path, err := fs.getNodePath(ctx, n, perms)
	if err != nil {
		return nil, err
	}
	return &provider.Reference{
		ResourceId: &provider.ResourceId{
			StorageId: storageId,
			OpaqueId:  n.SpaceID,
			SpaceId:   n.SpaceID,
		},
		Path: path,
	}, nil
}

// setAuditPath tells the events middleware the path of n in its space when
// the request does not start at the space root, e.g. a request through a
// share, a link or by ID: its path is relative to another node. The permission
// check walks the same parents, so their metadata is cached.
func (fs *Decomposedfs) setAuditPath(ctx context.Context, n *node.Node, ref *provider.Reference) {
	if !storagespace.ContextWantsItem(ctx) || utils.IsSpaceRootedReference(ref) {
		return
	}
	if p, err := fs.lu.Path(ctx, n, node.NoCheck); err == nil {
		storagespace.ContextSetItemPath(ctx, p)
	}
}

// setAuditItem tells the events middleware which item a call acts on. A
// trashed node keeps the ID it had before it was deleted.
func setAuditItem(ctx context.Context, n *node.Node) {
	if !storagespace.ContextWantsItem(ctx) {
		return
	}
	id, _, _ := strings.Cut(n.ID, node.TrashIDDelimiter)
	storagespace.ContextSetItem(ctx, n.Type(ctx), &provider.ResourceId{SpaceId: n.SpaceID, OpaqueId: id}, n.Name)
}
