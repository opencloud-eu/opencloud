// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

// Package decomposedenv is the Env of the conformance suite for moves for the drivers that
// keep their metadata in decomposedfs, with a blobstore of their choice.
package decomposedenv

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

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	cs3permissions "github.com/cs3org/go-cs3apis/cs3/permissions/v1beta1"
	v1beta11 "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	ruser "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/aspects"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/lookup"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/movetx"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/movetx/movetest"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/options"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/permissions"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/permissions/mocks"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/timemanager"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/tree"
	"github.com/opencloud-eu/opencloud/reva/pkg/store"
	uploadcoordinator "github.com/opencloud-eu/opencloud/reva/pkg/upload"
	"github.com/opencloud-eu/opencloud/reva/tests/helpers"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/mock"
	"github.com/vmihailenco/msgpack/v5"
	"google.golang.org/grpc"

	. "github.com/onsi/gomega" //nolint:staticcheck
)

// Blobs is the blobstore of an Env.
type Blobs struct {
	node.Blobstore
	// Files lists the files or objects that hold the blob, none if it is not stored
	Files func(spaceID, blobID string) []string
	// Cleanup removes the blobs, it may be nil
	Cleanup func()
}

type moveEnv struct {
	blobstore Blobs
	root      string
	o         *options.Options
	fs        storage.FS
	tree      *tree.Tree
	coord     uploadcoordinator.Coordinator
	ctx       context.Context
	owner     *userpb.User
	perms     movetest.PermissionsFunc
	hook      movetx.Hook
	spaces    []string
	events    *movetest.RecordingStream
}

// New returns a decomposedfs in a new directory, with the blobstore newBlobs returns for it.
func New(newBlobs func(root string) Blobs) movetest.Env {
	root, err := helpers.TempDir("reva-unit-tests-*-root")
	Expect(err).ToNot(HaveOccurred())
	owner := &userpb.User{
		Id:       &userpb.UserId{Idp: "idp", OpaqueId: "25b69780-5f39-43be-a7ac-a9b9e9fe4230", Type: userpb.UserType_USER_TYPE_PRIMARY},
		Username: "owner",
	}
	e := &moveEnv{root: root, owner: owner, ctx: ruser.ContextSetUser(context.Background(), owner), events: &movetest.RecordingStream{}}
	e.blobstore = newBlobs(root)
	e.start()
	return e
}

func (e *moveEnv) start() {
	o, err := options.New(map[string]any{
		"root":                e.root,
		"treetime_accounting": true,
		"treesize_accounting": true,
		"filemetadatacache": map[string]any{
			"cache_database": e.root,
		},
	})
	Expect(err).ToNot(HaveOccurred())
	e.o = o
	lu := lookup.New(metadata.NewMessagePackBackend(o.FileMetadataCache), o, &timemanager.Manager{})
	bs := e.blobstore.Blobstore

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

	e.tree = tree.New(lu, bs, o, permissions.Permissions{}, store.Create(), &zerolog.Logger{})
	e.tree.SetMoveHook(e.hook)
	e.fs, err = decomposedfs.New(o, aspects.Aspects{
		Lookup:      lu,
		Tree:        e.tree,
		Permissions: permissions.NewPermissions(pmock, permissionsSelector),
		Trashbin:    &decomposedfs.DecomposedfsTrashbin{},
		EventStream: e.events,
	}, &zerolog.Logger{})
	Expect(err).ToNot(HaveOccurred())

	sessionStore := uploadcoordinator.NewFileStore(o.UploadDirectory, uploadcoordinator.TokenOptions{
		DownloadEndpoint:     "http://localhost/data",
		TransferSharedSecret: "transfer-secret",
		TransferExpires:      60,
	}, &zerolog.Logger{})
	Expect(sessionStore.Setup()).To(Succeed())
	e.coord = uploadcoordinator.NewCoordinator(e.fs, sessionStore, "", nil)
}

func (e *moveEnv) FS() storage.FS       { return e.fs }
func (e *moveEnv) Ctx() context.Context { return e.ctx }

func (e *moveEnv) Unshared() []*provider.ResourceId { return e.events.Unshared() }

func (e *moveEnv) Cleanup() {
	_ = e.fs.Shutdown(context.Background())
	if e.blobstore.Cleanup != nil {
		e.blobstore.Cleanup()
	}
	_ = os.RemoveAll(e.root)
}

func (e *moveEnv) PendingMoves() []string { return listDir(filepath.Join(e.root, "moves")) }

func (e *moveEnv) SetPermissions(f movetest.PermissionsFunc) { e.perms = f }

func (e *moveEnv) SetMoveHook(h movetx.Hook) {
	e.hook = h
	e.tree.SetMoveHook(h)
}

func (e *moveEnv) Restart() {
	Expect(e.fs.Shutdown(context.Background())).To(Succeed())
	e.start()
}

func (e *moveEnv) CreateSpace(typ string, quota uint64) *provider.ResourceId {
	req := &provider.CreateStorageSpaceRequest{Type: typ, Name: fmt.Sprintf("%s %d", typ, len(e.spaces))}
	if typ == "personal" {
		req.Owner = e.owner
	}
	if quota > 0 {
		req.Quota = &provider.Quota{QuotaMaxBytes: quota}
	}
	res, err := e.fs.CreateStorageSpace(e.ctx, req)
	Expect(err).ToNot(HaveOccurred())
	Expect(res.GetStatus().GetCode()).To(Equal(v1beta11.Code_CODE_OK))
	e.spaces = append(e.spaces, res.GetStorageSpace().GetRoot().GetSpaceId())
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

// Raw describes all files below the root, except the caches, the uploads and the lock files,
// which change without changing what the storage holds
func (e *moveEnv) Raw() map[string]string {
	raw := map[string]string{}
	Expect(filepath.WalkDir(e.root, func(p string, d os.DirEntry, err error) error {
		Expect(err).ToNot(HaveOccurred())
		rel, _ := filepath.Rel(e.root, p)
		switch {
		case rel == ".":
			return nil
		case rel == "uploads" || rel == "moves" || strings.HasSuffix(rel, ".mlock") || strings.HasSuffix(rel, ".flock"):
			if d.IsDir() && rel == "uploads" {
				return filepath.SkipDir
			}
			return nil
		case !strings.HasPrefix(rel, "spaces") && !strings.HasPrefix(rel, "indexes") && !strings.HasPrefix(rel, "moves"):
			// caches of metadata and ids
			if d.IsDir() {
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
			raw[rel] = "dir"
		default:
			b, err := os.ReadFile(p)
			Expect(err).ToNot(HaveOccurred())
			if strings.HasSuffix(rel, ".mpk") {
				raw[rel] = describeAttributes(b)
			} else {
				sum := sha256.Sum256(b)
				raw[rel] = "file:" + hex.EncodeToString(sum[:])
			}
		}
		return nil
	})).To(Succeed())
	return raw
}

func describeAttributes(b []byte) string {
	attribs := map[string][]byte{}
	Expect(msgpack.Unmarshal(b, &attribs)).To(Succeed())
	keys := make([]string, 0, len(attribs))
	for k := range attribs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&sb, "%s=%q;", k, attribs[k])
	}
	return "attrs:" + sb.String()
}

func (e *moveEnv) NodeFiles(spaceID, nodeID string) []string {
	space := filepath.Join(e.root, "spaces", lookup.Pathify(spaceID, 1, 2))
	files, err := filepath.Glob(filepath.Join(space, "nodes", lookup.Pathify(nodeID, 4, 2)) + "*")
	Expect(err).ToNot(HaveOccurred())
	for _, f := range files {
		if !strings.HasSuffix(f, ".mpk") {
			continue
		}
		b, err := os.ReadFile(f)
		Expect(err).ToNot(HaveOccurred())
		attribs := map[string][]byte{}
		Expect(msgpack.Unmarshal(b, &attribs)).To(Succeed())
		if blobID := string(attribs[prefixes.BlobIDAttr]); blobID != "" {
			files = append(files, e.blobstore.Files(spaceID, blobID)...)
		}
	}
	return files
}
