// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package grpc_test

import (
	"context"
	"io"
	"path"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpcv1beta1 "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	storagep "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/auth/scope"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/decomposed"
	jwt "github.com/opencloud-eu/opencloud/reva/pkg/token/manager/jwt"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/opencloud-eu/opencloud/reva/tests/helpers"
	"github.com/rs/zerolog"
	"google.golang.org/grpc/metadata"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// moved through the gateway, from the personal space into a project space
var crossSpaceTree = helpers.Folder{
	"a.txt": helpers.File{Content: "the content of a"},
	"sub": helpers.Folder{
		"b.txt":  helpers.File{Content: "the content of b, a bit longer than the one of a"},
		"deeper": helpers.Folder{"c.txt": helpers.File{Content: "c"}},
		"empty":  helpers.Folder{},
	},
}

var _ = Describe("Moves across spaces", func() {
	var (
		dependencies []RevadConfig
		revads       map[string]*Revad
		ctx          context.Context
		gw           gateway.GatewayAPIClient
		user         = &userpb.User{
			Id: &userpb.UserId{
				Idp:      "http://localhost:20080",
				OpaqueId: "4c510ada-c86b-4815-8820-42cdf82c3d51",
				TenantId: "c239389d-c249-499d-ae80-07558429769a",
				Type:     userpb.UserType_USER_TYPE_PRIMARY,
			},
			Username: "einstein",
		}
		home    *storagep.ResourceId
		project *storagep.ResourceId
		// the storages of the personal and the project space, opened on their files, to
		// write and read content without the data gateway
		homeFS    storage.FS
		projectFS storage.FS
		// the name of the revad that holds the project space
		projectStorage string
	)

	openFS := func(name string) storage.FS {
		fs, err := decomposed.New(map[string]any{
			"root":                revads[name].StorageRoot,
			"permissionssvc":      revads["permissions"].GrpcAddress,
			"treesize_accounting": true,
			"treetime_accounting": true,
			"filemetadatacache":   map[string]any{"cache_store": "noop"},
		}, nil, &zerolog.Logger{})
		Expect(err).ToNot(HaveOccurred())
		return fs
	}

	var create func(fs storage.FS, root *storagep.ResourceId, p string, tree helpers.Resource)
	create = func(fs storage.FS, root *storagep.ResourceId, p string, tree helpers.Resource) {
		GinkgoHelper()
		switch r := tree.(type) {
		case helpers.Folder:
			_, err := fs.CreateDir(ctx, &storagep.Reference{ResourceId: root, Path: "./" + p})
			Expect(err).ToNot(HaveOccurred(), "creating %s", p)
			for name, child := range r {
				create(fs, root, path.Join(p, name), child)
			}
		case helpers.File:
			Expect(helpers.Upload(ctx, fs, &storagep.Reference{ResourceId: root, Path: "./" + p}, []byte(r.Content))).To(Succeed(), "uploading %s", p)
		}
	}

	ref := func(root *storagep.ResourceId, p string) *storagep.Reference {
		return &storagep.Reference{ResourceId: root, Path: "./" + p}
	}

	// expectTree checks through the gateway that the tree is below root, and on the storage
	// that the files have its content
	var expectTree func(fs storage.FS, root *storagep.ResourceId, p string, tree helpers.Resource)
	expectTree = func(fs storage.FS, root *storagep.ResourceId, p string, tree helpers.Resource) {
		GinkgoHelper()
		switch r := tree.(type) {
		case helpers.Folder:
			res, err := gw.ListContainer(ctx, &storagep.ListContainerRequest{Ref: ref(root, p)})
			Expect(err).ToNot(HaveOccurred())
			Expect(res.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK), "listing %s", p)
			Expect(res.GetInfos()).To(HaveLen(len(r)), "the children of %s", p)
			for name, child := range r {
				expectTree(fs, root, path.Join(p, name), child)
			}
		case helpers.File:
			_, rc, err := fs.Download(ctx, ref(root, p), func(*storagep.ResourceInfo) bool { return true })
			Expect(err).ToNot(HaveOccurred(), "downloading %s", p)
			defer rc.Close()
			b, err := io.ReadAll(rc)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(b)).To(Equal(r.Content), "the content of %s", p)
		}
	}

	JustBeforeEach(func() {
		ctx = context.Background()
		tokenManager, err := jwt.New(map[string]interface{}{"secret": "changemeplease"})
		Expect(err).ToNot(HaveOccurred())
		s, err := scope.AddOwnerScope(nil)
		Expect(err).ToNot(HaveOccurred())
		t, err := tokenManager.MintToken(ctx, user, s)
		Expect(err).ToNot(HaveOccurred())
		ctx = ctxpkg.ContextSetToken(ctx, t)
		ctx = metadata.AppendToOutgoingContext(ctx, ctxpkg.TokenHeader, t)
		ctx = ctxpkg.ContextSetUser(ctx, user)

		revads, err = startRevads(dependencies, map[string]string{})
		Expect(err).ToNot(HaveOccurred())
		gw, err = pool.GetGatewayServiceClient(revads["gateway"].GrpcAddress)
		Expect(err).ToNot(HaveOccurred())

		r, err := gw.CreateHome(ctx, &storagep.CreateHomeRequest{})
		Expect(err).ToNot(HaveOccurred())
		Expect(r.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK))
		home = &storagep.ResourceId{SpaceId: user.GetId().GetOpaqueId(), OpaqueId: user.GetId().GetOpaqueId()}

		res, err := gw.CreateStorageSpace(ctx, &storagep.CreateStorageSpaceRequest{Type: "project", Name: "project", Owner: user})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK))
		project = res.GetStorageSpace().GetRoot()

		homeFS = openFS("storage")
		projectFS = openFS(projectStorage)
		create(homeFS, home, "src", crossSpaceTree)
	})

	AfterEach(func() {
		for _, r := range revads {
			Expect(r.Cleanup(CurrentSpecReport().Failed())).To(Succeed())
		}
	})

	Context("when both spaces are on the same storage provider", func() {
		BeforeEach(func() {
			dependencies = []RevadConfig{
				{Name: "gateway", Config: "gateway-single-storage.toml"},
				{Name: "users", Config: "userprovider-json.toml"},
				{Name: "storage", Config: "storageprovider-decomposed.toml"},
				{Name: "storage_publiclink", Config: "storage-publiclink.toml"},
				{Name: "permissions", Config: "permissions-opencloud-ci.toml"},
				{Name: "shares", Config: "shares.toml"},
			}
			projectStorage = "storage"
		})

		It("moves a tree with all its content into the other space", func() {
			before, err := gw.Stat(ctx, &storagep.StatRequest{Ref: ref(home, "src/sub/b.txt")})
			Expect(err).ToNot(HaveOccurred())
			Expect(before.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK))

			mv, err := gw.Move(ctx, &storagep.MoveRequest{Source: ref(home, "src"), Destination: ref(project, "moved")})
			Expect(err).ToNot(HaveOccurred())
			Expect(mv.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK), mv.GetStatus().GetMessage())

			expectTree(projectFS, project, "moved", crossSpaceTree)
			gone, err := gw.Stat(ctx, &storagep.StatRequest{Ref: ref(home, "src")})
			Expect(err).ToNot(HaveOccurred())
			Expect(gone.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_NOT_FOUND))

			byID, err := gw.Stat(ctx, &storagep.StatRequest{Ref: &storagep.Reference{ResourceId: &storagep.ResourceId{
				StorageId: project.GetStorageId(), SpaceId: project.GetSpaceId(), OpaqueId: before.GetInfo().GetId().GetOpaqueId(),
			}}})
			Expect(err).ToNot(HaveOccurred())
			Expect(byID.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK), "the moved file keeps its id in the new space")
			Expect(byID.GetInfo().GetChecksum().GetSum()).To(Equal(before.GetInfo().GetChecksum().GetSum()))
		})

		It("refuses to move a folder into the other space while an upload below it receives bytes", func() {
			up, err := gw.InitiateFileUpload(ctx, &storagep.InitiateFileUploadRequest{
				Ref:    ref(home, "src/sub/new.txt"),
				Opaque: utils.AppendPlainToOpaque(nil, "Upload-Length", "1000"),
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(up.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK), up.GetStatus().GetMessage())

			mv, err := gw.Move(ctx, &storagep.MoveRequest{Source: ref(home, "src"), Destination: ref(project, "moved")})
			Expect(err).ToNot(HaveOccurred())
			Expect(mv.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_TOO_EARLY), mv.GetStatus().GetMessage())
			expectTree(homeFS, home, "src", crossSpaceTree)

			mv, err = gw.Move(ctx, &storagep.MoveRequest{Source: ref(home, "src"), Destination: ref(home, "renamed")})
			Expect(err).ToNot(HaveOccurred())
			Expect(mv.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK), mv.GetStatus().GetMessage())
		})

		It("replaces an existing destination when asked to, and keeps it in the trash", func() {
			create(projectFS, project, "moved", helpers.File{Content: "the old destination"})

			mv, err := gw.Move(ctx, &storagep.MoveRequest{Source: ref(home, "src"), Destination: ref(project, "moved")})
			Expect(err).ToNot(HaveOccurred())
			Expect(mv.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_ALREADY_EXISTS))
			expectTree(homeFS, home, "src", crossSpaceTree)

			mv, err = gw.Move(ctx, &storagep.MoveRequest{
				Opaque:      utils.AppendPlainToOpaque(nil, ctxpkg.MoveOverwriteOpaqueKey, "true"),
				Source:      ref(home, "src"),
				Destination: ref(project, "moved"),
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(mv.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK), mv.GetStatus().GetMessage())
			expectTree(projectFS, project, "moved", crossSpaceTree)

			trash, err := gw.ListRecycle(ctx, &storagep.ListRecycleRequest{Ref: ref(project, ".")})
			Expect(err).ToNot(HaveOccurred())
			Expect(trash.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK))
			Expect(trash.GetRecycleItems()).To(HaveLen(1))
			Expect(trash.GetRecycleItems()[0].GetRef().GetPath()).To(HaveSuffix("moved"))
		})
	})

	Context("when the spaces are on different storage providers", func() {
		BeforeEach(func() {
			dependencies = []RevadConfig{
				{Name: "gateway", Config: "gateway.toml"},
				{Name: "users", Config: "userprovider-json.toml"},
				{Name: "storage", Config: "storageprovider-decomposed.toml"},
				{Name: "storage2", Config: "storageprovider-decomposed.toml"},
				{Name: "storage_publiclink", Config: "storage-publiclink.toml"},
				{Name: "permissions", Config: "permissions-opencloud-ci.toml"},
				{Name: "shares", Config: "shares.toml"},
			}
			projectStorage = "storage2"
		})

		It("refuses the move and leaves both spaces as they were", func() {
			mv, err := gw.Move(ctx, &storagep.MoveRequest{Source: ref(home, "src"), Destination: ref(project, "moved")})
			Expect(err).ToNot(HaveOccurred())
			Expect(mv.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_UNIMPLEMENTED))

			expectTree(homeFS, home, "src", crossSpaceTree)
			res, err := gw.ListContainer(ctx, &storagep.ListContainerRequest{Ref: ref(project, ".")})
			Expect(err).ToNot(HaveOccurred())
			Expect(res.GetInfos()).To(BeEmpty())
		})
	})
})
