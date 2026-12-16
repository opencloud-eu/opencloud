package decomposedfs_test

import (
	"context"
	"path"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	ocsconv "github.com/opencloud-eu/opencloud/reva/pkg/conversions"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	posixhelpers "github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/testhelpers"
	helpers "github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/testhelpers"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/stretchr/testify/mock"
)

var _ = Describe("Node grant index", func() {
	var (
		env    helpers.TestEnv
		bundle string
		song   string
	)

	ref := func(p string) *provider.Reference {
		return &provider.Reference{ResourceId: env.GetSpaceRootRes(), Path: p}
	}
	space := func() *provider.Reference {
		return &provider.Reference{ResourceId: env.GetSpaceRootRes()}
	}
	withSlot := func() context.Context {
		return storagespace.ContextRegisterNodeGrantsSlot(env.GetCtx())
	}
	trash := func(p string) []string {
		ctx := withSlot()
		_, err := env.GetFs().Delete(ctx, ref(p))
		Expect(err).ToNot(HaveOccurred())
		return targetsOf(ctx)
	}
	trashKey := func(name string) string {
		items, err := env.GetFs().ListRecycle(env.GetCtx(), space(), "", "")
		Expect(err).ToNot(HaveOccurred())
		for _, item := range items {
			if path.Base(item.GetRef().GetPath()) == name {
				return item.GetKey()
			}
		}
		Fail("not in the trash: " + name)
		return ""
	}
	restore := func(key, relativePath string, to *provider.Reference) []string {
		ctx := withSlot()
		_, err := env.GetFs().RestoreRecycleItem(ctx, space(), key, relativePath, to)
		Expect(err).ToNot(HaveOccurred())
		return targetsOf(ctx)
	}
	purge := func(key string) []string {
		ctx := withSlot()
		Expect(env.GetFs().PurgeRecycleItem(ctx, space(), key, "")).To(Succeed())
		return targetsOf(ctx)
	}

	AssertBehavior := func() {
		BeforeEach(func() {
			registerPermissions(env.GetPermissions(), "", &provider.ResourcePermissions{
				Stat:               true,
				AddGrant:           true,
				RemoveGrant:        true,
				ListGrants:         true,
				InitiateFileUpload: true,
				CreateContainer:    true,
				Delete:             true,
				ListRecycle:        true,
				PurgeRecycle:       true,
				RestoreRecycleItem: true,
			})
			env.GetBlobstore().On("Delete", mock.Anything).Return(nil)

			subdir, err := env.GetFs().GetMD(env.GetCtx(), ref("/dir1/subdir1"), nil, nil)
			Expect(err).ToNot(HaveOccurred())
			n, err := env.CreateTestFile("song", "blob-song", subdir.GetId().GetOpaqueId(), subdir.GetId().GetSpaceId(), 1)
			Expect(err).ToNot(HaveOccurred())
			song = n.ID

			target, err := env.GetFs().GetMD(env.GetCtx(), ref("/dir1/file1"), nil, nil)
			Expect(err).ToNot(HaveOccurred())
			bundle = storagespace.FormatResourceID(target.GetId())
			grant := &provider.Grant{Permissions: ocsconv.NewViewerRole().CS3ResourcePermissions()}
			Expect(env.GetFs().AddGrant(ctxpkg.ContextSetNodeGrant(env.GetCtx(), bundle), ref("/dir1/subdir1/song"), grant)).To(Succeed())
		})

		It("reports the targets of the node grants of a trashed item", func() {
			Expect(trash("/dir1/subdir1/song")).To(Equal([]string{bundle}))
		})

		It("reports the node grants below a trashed folder", func() {
			ctx := withSlot()
			_, err := env.GetFs().Delete(ctx, ref("/dir1/subdir1"))
			Expect(err).ToNot(HaveOccurred())
			grants := storagespace.ContextGetNodeGrants(ctx)
			Expect(grants).To(HaveLen(1))
			Expect(grants[0].Item.GetOpaqueId()).To(Equal(song))
			Expect(grants[0].Target).To(Equal(bundle))
		})

		It("reports nothing for a trashed item without node grants below it", func() {
			Expect(trash("/dir1/file1")).To(BeEmpty())
		})

		It("reports the targets again when the item is restored", func() {
			Expect(trash("/dir1/subdir1")).To(Equal([]string{bundle}))
			Expect(restore(trashKey("subdir1"), "", nil)).To(Equal([]string{bundle}))
			Expect(trash("/dir1/subdir1/song")).To(Equal([]string{bundle}), "the restored item is indexed as being in the space")
		})

		It("reports the targets when an item below a trashed folder is restored", func() {
			Expect(trash("/dir1")).To(Equal([]string{bundle}))
			key := trashKey("dir1")
			Expect(restore(key, "/file1", ref("/file1"))).To(BeEmpty())
			Expect(restore(key, "/subdir1/song", ref("/song"))).To(Equal([]string{bundle}))
			Expect(trash("/song")).To(Equal([]string{bundle}), "the restored item is indexed as being in the space")
		})

		It("reports the node grants several levels below a trashed folder", func() {
			parent := "/dir1/subdir1"
			for _, name := range []string{"a", "b", "c"} {
				_, err := env.GetFs().CreateDir(env.GetCtx(), ref(parent+"/"+name))
				Expect(err).ToNot(HaveOccurred())
				parent += "/" + name
			}
			dir, err := env.GetFs().GetMD(env.GetCtx(), ref(parent), nil, nil)
			Expect(err).ToNot(HaveOccurred())
			_, err = env.CreateTestFile("deep", "blob-deep", dir.GetId().GetOpaqueId(), dir.GetId().GetSpaceId(), 1)
			Expect(err).ToNot(HaveOccurred())
			grant := &provider.Grant{Permissions: ocsconv.NewViewerRole().CS3ResourcePermissions()}
			Expect(env.GetFs().AddGrant(ctxpkg.ContextSetNodeGrant(env.GetCtx(), bundle), ref(parent+"/deep"), grant)).To(Succeed())
			Expect(env.GetFs().RemoveGrant(ctxpkg.ContextSetNodeGrant(env.GetCtx(), bundle), ref("/dir1/subdir1/song"), &provider.Grant{})).To(Succeed())

			Expect(trash("/dir1")).To(Equal([]string{bundle}))
			key := trashKey("dir1")
			Expect(restore(key, "/subdir1/a/b", ref("/b"))).To(Equal([]string{bundle}), "the item is restored with b")
			Expect(trash("/b")).To(Equal([]string{bundle}))
			Expect(restore(trashKey("b"), "", nil)).To(Equal([]string{bundle}))
			Expect(purge(key)).To(BeEmpty(), "the item is no longer in the trashed dir1")
		})

		It("reports the targets of a purged item and forgets it", func() {
			Expect(trash("/dir1/subdir1")).To(Equal([]string{bundle}))
			Expect(purge(trashKey("subdir1"))).To(Equal([]string{bundle}))

			ctx := withSlot()
			Expect(env.GetFs().EmptyRecycle(ctx, space())).To(Succeed())
			Expect(targetsOf(ctx)).To(BeEmpty())
		})

		It("reports the targets of everything in an emptied trash", func() {
			Expect(trash("/dir1/subdir1")).To(Equal([]string{bundle}))
			ctx := withSlot()
			Expect(env.GetFs().EmptyRecycle(ctx, space())).To(Succeed())
			Expect(targetsOf(ctx)).To(Equal([]string{bundle}))
		})

		It("forgets a removed node grant", func() {
			Expect(env.GetFs().RemoveGrant(ctxpkg.ContextSetNodeGrant(env.GetCtx(), bundle), ref("/dir1/subdir1/song"), &provider.Grant{})).To(Succeed())
			Expect(trash("/dir1/subdir1")).To(BeEmpty())
		})
	}

	AfterEach(func() {
		if env != nil {
			env.Cleanup()
		}
	})

	Context("with a decomposed env", func() {
		BeforeEach(func() {
			var err error
			env, err = helpers.NewTestEnv(nil)
			Expect(err).ToNot(HaveOccurred())
		})
		AssertBehavior()
	})

	Context("with a posix env", func() {
		BeforeEach(func() {
			var err error
			env, err = posixhelpers.NewTestEnv(nil)
			Expect(err).ToNot(HaveOccurred())
		})
		AssertBehavior()
	})
})

func targetsOf(ctx context.Context) []string {
	targets := []string{}
	for _, g := range storagespace.ContextGetNodeGrants(ctx) {
		targets = append(targets, g.Target)
	}
	return targets
}
