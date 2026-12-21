// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package tus

import (
	"context"
	"errors"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	typesv1beta1 "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/rs/zerolog"
	tusd "github.com/tus/tusd/v2/pkg/handler"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/reva/internal/http/services/owncloud/ocdav/net"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/upload"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

// fakeResolver implements storage.UploadSessionResolver. Embedding storage.FS satisfies the
// rest of that interface (those methods are never called by the callback under test). It
// records the upload info it was called with and returns a preconfigured resource, context
// and error, so the tests can drive the callback without a real storage backend.
type fakeResolver struct {
	storage.FS
	ri      *provider.ResourceInfo
	ctx     context.Context
	err     error
	gotInfo tusd.FileInfo
}

func (f *fakeResolver) ResolveUpload(ctx context.Context, info tusd.FileInfo) (*provider.ResourceInfo, context.Context, error) {
	f.gotInfo = info
	rctx := f.ctx
	if rctx == nil {
		rctx = ctx
	}
	return f.ri, rctx, f.err
}

// plainFS implements only storage.FS, not the resolver, so the callback takes its no-op path.
type plainFS struct{ storage.FS }

// testManager builds a manager with a no-op logger, the way New sets one in production, so the
// callback's warn path does not dereference a nil logger.
func testManager() *manager {
	l := zerolog.Nop()
	return &manager{log: &l}
}

var _ = Describe("preFinishResponseCallback", func() {
	executant := &userpb.UserId{Idp: "https://idp.example", OpaqueId: "executant-1"}
	asExecutant := ctxpkg.ContextSetUser(context.Background(), &userpb.User{Id: executant})

	// a resource the executant may edit; owned by someone else unless overridden
	editable := func(etag, ownerID string) *provider.ResourceInfo {
		return &provider.ResourceInfo{
			Etag:  etag,
			Type:  provider.ResourceType_RESOURCE_TYPE_FILE,
			Owner: &userpb.UserId{Idp: "https://idp.example", OpaqueId: ownerID},
			PermissionSet: &provider.ResourcePermissions{
				Stat: true, ListContainer: true, InitiateFileDownload: true,
				InitiateFileUpload: true, Move: true, Delete: true,
			},
		}
	}

	hook := tusd.HookEvent{
		Context: context.Background(),
		Upload:  tusd.FileInfo{ID: "upload-1", Storage: map[string]string{string(upload.StorageKeyNodeID): "node-1"}},
	}

	It("resolves the finished upload and sets etag and permissions", func() {
		fs := &fakeResolver{ri: editable(`"abc123"`, "other-owner"), ctx: asExecutant}

		resp, err := testManager().preFinishResponseCallback(fs)(hook)

		Expect(err).ToNot(HaveOccurred())
		// the in-hand tus info is handed to the resolver, not looked up by id in the session store
		Expect(fs.gotInfo.ID).To(Equal("upload-1"))
		// etag mirrored into both headers
		Expect(resp.Header[net.HeaderOCETag]).To(Equal(`"abc123"`))
		Expect(resp.Header[net.HeaderETag]).To(Equal(`"abc123"`))
		// resolved as a user who does not own the resource -> shared -> permissions lead with S
		Expect(resp.Header[net.HeaderOCPermissions]).To(HavePrefix("S"))
	})

	It("sets the file id and mtime of the finished upload", func() {
		ri := editable(`"abc123"`, "other-owner")
		ri.Id = &provider.ResourceId{SpaceId: "space-1", OpaqueId: "node-1"}
		ri.Mtime = &typesv1beta1.Timestamp{Seconds: 1565237893}
		fs := &fakeResolver{ri: ri, ctx: asExecutant}
		h := hook
		h.Upload.MetaData = tusd.MetaData{"providerID": "provider-1"}

		resp, err := testManager().preFinishResponseCallback(fs)(h)

		Expect(err).ToNot(HaveOccurred())
		// the storage driver does not know the provider id, it comes from the session
		Expect(resp.Header[net.HeaderOCFileID]).To(Equal("provider-1$space-1!node-1"))
		Expect(resp.Header[net.HeaderLastModified]).To(Equal("Thu, 08 Aug 2019 04:18:13 +0000"))
	})

	It("omits the file id and mtime when the resource has none", func() {
		fs := &fakeResolver{ri: editable(`"abc123"`, "other-owner"), ctx: asExecutant}

		resp, err := testManager().preFinishResponseCallback(fs)(hook)

		Expect(err).ToNot(HaveOccurred())
		Expect(resp.Header).ToNot(HaveKey(net.HeaderOCFileID))
		Expect(resp.Header).ToNot(HaveKey(net.HeaderLastModified))
	})

	It("omits the shared marker when the resource is owned by the resolving user", func() {
		fs := &fakeResolver{ri: editable(`"abc123"`, "executant-1"), ctx: asExecutant}

		resp, err := testManager().preFinishResponseCallback(fs)(hook)

		Expect(err).ToNot(HaveOccurred())
		Expect(resp.Header[net.HeaderOCPermissions]).ToNot(BeEmpty())
		Expect(resp.Header[net.HeaderOCPermissions]).ToNot(HavePrefix("S"))
	})

	// public link and OCM auth log in as the user who shared the resource and
	// record the real actor as the impersonating user
	It("omits the permissions of an upload through a public link", func() {
		owner := &userpb.User{
			Id:     &userpb.UserId{Idp: "https://idp.example", OpaqueId: "owner"},
			Opaque: utils.AppendJSONToOpaque(nil, "impersonating-user", &userpb.User{Username: "public"}),
		}
		fs := &fakeResolver{ri: editable(`"abc123"`, "owner"), ctx: ctxpkg.ContextSetUser(context.Background(), owner)}

		resp, err := testManager().preFinishResponseCallback(fs)(hook)

		Expect(err).ToNot(HaveOccurred())
		Expect(resp.Header).ToNot(HaveKey(net.HeaderOCPermissions))
		Expect(resp.Header[net.HeaderOCETag]).To(Equal(`"abc123"`))
	})

	It("is best-effort: no headers and no error when the resolve fails", func() {
		fs := &fakeResolver{err: errors.New("not found"), ctx: asExecutant}

		resp, err := testManager().preFinishResponseCallback(fs)(hook)

		Expect(err).ToNot(HaveOccurred())
		Expect(resp.Header).ToNot(HaveKey(net.HeaderOCETag))
		Expect(resp.Header).ToNot(HaveKey(net.HeaderETag))
		Expect(resp.Header).ToNot(HaveKey(net.HeaderOCPermissions))
	})

	It("is best-effort: no headers and no error when the resolve returns no resource", func() {
		fs := &fakeResolver{ri: nil, ctx: asExecutant}

		resp, err := testManager().preFinishResponseCallback(fs)(hook)

		Expect(err).ToNot(HaveOccurred())
		Expect(resp.Header).ToNot(HaveKey(net.HeaderOCPermissions))
		Expect(resp.Header).ToNot(HaveKey(net.HeaderOCETag))
	})

	It("omits the etag header when the resource has none", func() {
		fs := &fakeResolver{ri: editable("", "other-owner"), ctx: asExecutant}

		resp, err := testManager().preFinishResponseCallback(fs)(hook)

		Expect(err).ToNot(HaveOccurred())
		Expect(resp.Header).ToNot(HaveKey(net.HeaderOCETag))
		Expect(resp.Header).To(HaveKey(net.HeaderOCPermissions))
	})

	It("does nothing when the storage driver cannot resolve uploads", func() {
		resp, err := testManager().preFinishResponseCallback(plainFS{})(hook)

		Expect(err).ToNot(HaveOccurred())
		Expect(resp.Header).ToNot(HaveKey(net.HeaderOCETag))
		Expect(resp.Header).ToNot(HaveKey(net.HeaderOCPermissions))
	})
})

var _ = Describe("fileID", func() {
	info := func(nodeExists string) tusd.FileInfo {
		return tusd.FileInfo{
			MetaData: tusd.MetaData{"providerID": "provider"},
			Storage:  map[string]string{string(upload.StorageKeySpaceRoot): "space", string(upload.StorageKeyNodeID): "node", string(upload.StorageKeyNodeExists): nodeExists},
		}
	}

	It("names an existing file", func() {
		Expect(fileID(info("true"), false)).To(Equal("provider$space!node"))
	})

	It("names nothing for a new file whose id the commit decides", func() {
		Expect(fileID(info(""), false)).To(BeEmpty())
	})

	It("names a new file the driver creates under the initiate id", func() {
		Expect(fileID(info(""), true)).To(Equal("provider$space!node"))
	})
})
