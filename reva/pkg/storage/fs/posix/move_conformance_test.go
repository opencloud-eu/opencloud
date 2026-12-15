// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package posix_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	cs3permissions "github.com/cs3org/go-cs3apis/cs3/permissions/v1beta1"
	v1beta11 "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/nats-io/nats.go/jetstream"
	ruser "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/cache"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/blobstore"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/idcache"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/lookup"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/options"
	posixhelpers "github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/testhelpers"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/timemanager"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/trashbin"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/tree"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/aspects"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/movetx"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/movetx/movetest"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/permissions"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/permissions/mocks"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/usermapper"
	uploadcoordinator "github.com/opencloud-eu/opencloud/reva/pkg/upload"
	"github.com/opencloud-eu/opencloud/reva/tests/helpers"
	"github.com/pkg/xattr"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/mock"
	microevents "go-micro.dev/v4/events"
	"google.golang.org/grpc"

	. "github.com/onsi/gomega"
)

// moveEnv is a posix storage with a blobstore on disk, for the conformance suite of moves. Its
// id cache lives in a NATS server that survives restarts, like the one of a real deployment.
type moveEnv struct {
	root         string
	o            *options.Options
	fs           storage.FS
	tree         *tree.Tree
	lu           *lookup.Lookup
	coord        uploadcoordinator.Coordinator
	ctx          context.Context
	owner        *userpb.User
	perms        movetest.PermissionsFunc
	hook         movetx.Hook
	idCache      *idcache.IDCache
	historyCache *idcache.IDCache
	stopNATS     func()
	spaceGroups  bool
	events       *recordingStream
}

type recordingStream struct {
	mu       sync.Mutex
	unshared []*provider.ResourceId
}

func (r *recordingStream) Publish(_ string, ev interface{}, _ ...microevents.PublishOption) error {
	if u, ok := ev.(events.ResourcesUnshared); ok {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.unshared = append(r.unshared, u.IDs...)
	}
	return nil
}

func (r *recordingStream) Consume(string, ...microevents.ConsumeOption) (<-chan microevents.Event, error) {
	return make(chan microevents.Event), nil
}

func (e *moveEnv) Unshared() []*provider.ResourceId {
	e.events.mu.Lock()
	defer e.events.mu.Unlock()
	return append([]*provider.ResourceId{}, e.events.unshared...)
}

var _ movetest.UnshareRecorder = (*moveEnv)(nil)

func newMoveEnv() movetest.Env {
	return startMoveEnv(false)
}

func startMoveEnv(spaceGroups bool) *moveEnv {
	root, err := helpers.TempDir("reva-unit-tests-*-root")
	Expect(err).ToNot(HaveOccurred())
	owner := &userpb.User{
		Id:       &userpb.UserId{Idp: "idp", OpaqueId: "25b69780-5f39-43be-a7ac-a9b9e9fe4230", Type: userpb.UserType_USER_TYPE_PRIMARY},
		Username: "owner",
	}
	e := &moveEnv{root: root, owner: owner, ctx: ruser.ContextSetUser(context.Background(), owner), spaceGroups: spaceGroups, events: &recordingStream{}}

	_, js, stop, err := posixhelpers.NewInProcessNATSServer()
	Expect(err).ToNot(HaveOccurred())
	e.stopNATS = stop
	kv, err := js.CreateKeyValue(context.Background(), jetstream.KeyValueConfig{Bucket: "ids"})
	Expect(err).ToNot(HaveOccurred())
	e.idCache, err = idcache.NewStoreIDCache(kv)
	Expect(err).ToNot(HaveOccurred())
	historyKv, err := js.CreateKeyValue(context.Background(), jetstream.KeyValueConfig{Bucket: "ids_history", TTL: time.Minute})
	Expect(err).ToNot(HaveOccurred())
	e.historyCache, err = idcache.NewStoreIDCache(historyKv)
	Expect(err).ToNot(HaveOccurred())

	e.start()
	return e
}

func (e *moveEnv) start() {
	o, err := options.New(map[string]any{
		"root":                       e.root,
		"treetime_accounting":        true,
		"treesize_accounting":        true,
		"personalspacepath_template": "users/{{.User.Username}}",
		"generalspacepath_template":  "projects/{{.SpaceId}}",
		"watch_fs":                   false,
		"scan_fs":                    false,
		"use_space_groups":           e.spaceGroups,
		"idcache": map[string]any{
			"cache_store":    "nats-js-kv",
			"cache_database": "ids",
		},
	})
	Expect(err).ToNot(HaveOccurred())
	e.o = o
	logger := zerolog.Nop()
	var um usermapper.Mapper = &usermapper.NullMapper{}
	if e.spaceGroups {
		um, err = usermapper.NewUnixMapper()
		Expect(err).ToNot(HaveOccurred())
	}
	var lu *lookup.Lookup
	lu, err = lookup.New(metadata.NewHybridBackend(1024,
		func(n metadata.MetadataNode) string {
			spaceRoot, _ := lu.IDCache.Get(context.Background(), n.GetSpaceID(), n.GetSpaceID())
			if len(spaceRoot) == 0 {
				return ""
			}
			return filepath.Join(spaceRoot, lookup.MetadataDir)
		},
		cache.Config{Database: e.root}), um, o, &timemanager.Manager{}, e.idCache, e.historyCache, &logger)
	Expect(err).ToNot(HaveOccurred())
	e.lu = lu

	pmock := &mocks.PermissionsChecker{}
	assemble := func(ctx context.Context, n *node.Node) (*provider.ResourcePermissions, error) {
		if e.perms != nil {
			if p := e.perms(n.SpaceID, n.ID, n.ParentID); p != nil {
				return p, nil
			}
		}
		return node.OwnerPermissions(), nil
	}
	pmock.On("AssemblePermissions", mock.Anything, mock.Anything).Return(assemble)
	pmock.On("AssembleTrashPermissions", mock.Anything, mock.Anything).Return(assemble)
	cs3permissionsclient := &mocks.CS3PermissionsClient{}
	cs3permissionsclient.On("CheckPermission", mock.Anything, mock.Anything, mock.Anything).Return(&cs3permissions.CheckPermissionResponse{
		Status: &v1beta11.Status{Code: v1beta11.Code_CODE_OK},
	}, nil)
	pool.RemoveSelector("PermissionsSelector" + "any")
	permissionsSelector := pool.GetSelector[cs3permissions.PermissionsAPIClient](
		"PermissionsSelector",
		"any",
		func(cc grpc.ClientConnInterface) cs3permissions.PermissionsAPIClient {
			return cs3permissionsclient
		},
	)
	p := permissions.NewPermissions(pmock, permissionsSelector)

	tb, err := trashbin.New(o, p, lu, &logger)
	Expect(err).ToNot(HaveOccurred())
	bs, err := blobstore.New(e.root)
	Expect(err).ToNot(HaveOccurred())
	e.tree, err = tree.New(lu, bs, um, tb, permissions.Permissions{}, o, e.events, e.idCache, &logger)
	Expect(err).ToNot(HaveOccurred())
	e.tree.SetMoveHook(e.hook)
	e.fs, err = decomposedfs.New(&o.Options, aspects.Aspects{
		Lookup:           lu,
		Tree:             e.tree,
		Permissions:      p,
		Trashbin:         tb,
		RevisionsCleanup: e.tree.RevisionsCleanup(),
	}, &logger)
	Expect(err).ToNot(HaveOccurred())
	Expect(tb.Setup(e.fs)).To(Succeed())

	sessionStore := uploadcoordinator.NewFileStore(o.UploadDirectory, uploadcoordinator.TokenOptions{
		DownloadEndpoint:     "http://localhost/data",
		TransferSharedSecret: "transfer-secret",
		TransferExpires:      60,
	}, &logger)
	Expect(sessionStore.Setup()).To(Succeed())
	e.coord = uploadcoordinator.NewCoordinator(e.fs, sessionStore, "", nil)
}

func (e *moveEnv) FS() storage.FS                            { return e.fs }
func (e *moveEnv) Ctx() context.Context                      { return e.ctx }
func (e *moveEnv) SetPermissions(f movetest.PermissionsFunc) { e.perms = f }
func (e *moveEnv) PendingMoves() []string                    { return listDir(filepath.Join(e.root, "moves")) }

func (e *moveEnv) Cleanup() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = e.fs.Shutdown(ctx)
	e.stopNATS()
	_ = os.RemoveAll(e.root)
}

func (e *moveEnv) SetMoveHook(h movetx.Hook) {
	e.hook = h
	e.tree.SetMoveHook(h)
}

func (e *moveEnv) Restart() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	Expect(e.fs.Shutdown(ctx)).To(Succeed())
	e.start()
}

func (e *moveEnv) CreateSpace(typ string, quota uint64) *provider.ResourceId {
	req := &provider.CreateStorageSpaceRequest{Type: typ, Name: typ}
	if typ == "personal" {
		req.Owner = e.owner
	}
	if quota > 0 {
		req.Quota = &provider.Quota{QuotaMaxBytes: quota}
	}
	res, err := e.fs.CreateStorageSpace(e.ctx, req)
	Expect(err).ToNot(HaveOccurred())
	Expect(res.GetStatus().GetCode()).To(Equal(v1beta11.Code_CODE_OK))
	return res.GetStorageSpace().GetRoot()
}

func (e *moveEnv) Upload(ref *provider.Reference, content []byte) error {
	ids, err := e.coord.InitiateUpload(e.ctx, ref, int64(len(content)), nil)
	if err != nil {
		return err
	}
	_, err = e.coord.Upload(e.ctx, uploadcoordinator.Request{
		Ref:    &provider.Reference{Path: "/" + ids["simple"]},
		Body:   io.NopCloser(bytes.NewReader(content)),
		Length: int64(len(content)),
	}, nil)
	return err
}

func listDir(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func describeXattrs(p string) string {
	names, err := xattr.LList(p)
	Expect(err).ToNot(HaveOccurred())
	sort.Strings(names)
	var sb strings.Builder
	for _, name := range names {
		v, err := xattr.LGet(p, name)
		Expect(err).ToNot(HaveOccurred())
		fmt.Fprintf(&sb, "%s=%q;", name, v)
	}
	return sb.String()
}

// Raw describes the spaces below the root, with the attributes of each file, except the lock
// files and the trash's own bookkeeping of times
func (e *moveEnv) Raw() map[string]string {
	raw := map[string]string{}
	for _, top := range []string{"users", "projects", "moves"} {
		dir := filepath.Join(e.root, top)
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		Expect(filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			Expect(err).ToNot(HaveOccurred())
			rel, _ := filepath.Rel(e.root, p)
			if rel == "moves" || strings.HasSuffix(rel, ".mlock") || strings.HasSuffix(rel, ".flock") || filepath.Base(rel) == "locks" {
				if d.IsDir() && filepath.Base(rel) == "locks" {
					return filepath.SkipDir
				}
				return nil
			}
			switch {
			case d.Type()&os.ModeSymlink != 0:
				target, err := os.Readlink(p)
				Expect(err).ToNot(HaveOccurred())
				raw[rel] = "link:" + target
			case d.IsDir():
				raw[rel] = "dir;" + describeXattrs(p)
			default:
				b, err := os.ReadFile(p)
				Expect(err).ToNot(HaveOccurred())
				sum := sha256.Sum256(b)
				raw[rel] = "file:" + hex.EncodeToString(sum[:]) + ";" + describeXattrs(p)
			}
			return nil
		})).To(Succeed())
	}
	return raw
}

func (e *moveEnv) NodeFiles(spaceID, nodeID string) []string {
	var files []string
	if p, err := e.idCache.Get(context.Background(), spaceID, nodeID); err == nil && p != "" {
		if _, err := os.Lstat(p); err == nil {
			files = append(files, p)
		}
	}
	if spaceRoot, err := e.idCache.Get(context.Background(), spaceID, spaceID); err == nil && spaceRoot != "" {
		meta, err := filepath.Glob(filepath.Join(spaceRoot, lookup.MetadataDir, lookup.Pathify(nodeID, 4, 2)) + "*")
		Expect(err).ToNot(HaveOccurred())
		files = append(files, meta...)
	}
	return files
}

func (e *moveEnv) diskPath(space *provider.ResourceId, p string) string {
	root, err := e.idCache.Get(context.Background(), space.GetSpaceId(), space.GetSpaceId())
	Expect(err).ToNot(HaveOccurred())
	Expect(root).ToNot(BeEmpty())
	return filepath.Join(root, p)
}

// MoveOnDisk renames the node on disk and scans the whole storage, like at a start without the
// watcher, see movetest.DiskMover
func (e *moveEnv) MoveOnDisk(src *provider.ResourceId, srcPath string, dst *provider.ResourceId, dstPath string) {
	Expect(os.Rename(e.diskPath(src, srcPath), e.diskPath(dst, dstPath))).To(Succeed())
	Expect(e.tree.WarmupIDCache(e.root, true, false)).To(Succeed())
}

var _ movetest.DiskMover = (*moveEnv)(nil)

var _ = movetest.DescribeMoves("Moves in posix", newMoveEnv)
