package node_test

import (
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	ocsconv "github.com/opencloud-eu/opencloud/reva/pkg/conversions"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	helpers "github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/testhelpers"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/stretchr/testify/mock"
)

var _ = Describe("Node grants", func() {
	var (
		env    *helpers.DecomposedTestEnv
		song   *node.Node
		bundle *node.Node
		other  *node.Node
		reader *userpb.User
	)

	ref := func(n *node.Node) *provider.Reference {
		return &provider.Reference{ResourceId: &provider.ResourceId{StorageId: env.SpaceRootRes.StorageId, SpaceId: n.SpaceID, OpaqueId: n.ID}}
	}
	target := func(n *node.Node) string {
		return storagespace.FormatResourceID(ref(n).GetResourceId())
	}
	userGrant := func(u *userpb.User) *provider.Grant {
		return &provider.Grant{
			Grantee:     &provider.Grantee{Type: provider.GranteeType_GRANTEE_TYPE_USER, Id: &provider.Grantee_UserId{UserId: u.GetId()}},
			Permissions: ocsconv.NewViewerRole().CS3ResourcePermissions(),
		}
	}
	nodeGrant := &provider.Grant{Permissions: ocsconv.NewEditorRole().CS3ResourcePermissions()}
	permsOf := func(u *userpb.User, n *node.Node) *provider.ResourcePermissions {
		p, err := node.NewPermissions(env.Lookup).AssemblePermissions(ctxpkg.ContextSetUser(env.Ctx, u), n)
		Expect(err).ToNot(HaveOccurred())
		return p
	}

	BeforeEach(func() {
		var err error
		env, err = helpers.NewTestEnv(nil)
		Expect(err).ToNot(HaveOccurred())
		reader = &userpb.User{Id: &userpb.UserId{OpaqueId: "reader", Type: userpb.UserType_USER_TYPE_PRIMARY}}

		dir1, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{ResourceId: env.SpaceRootRes, Path: "/dir1"})
		Expect(err).ToNot(HaveOccurred())
		song, err = env.CreateTestFile("song", "blob-song", dir1.ID, dir1.SpaceID, 1)
		Expect(err).ToNot(HaveOccurred())
		bundle, err = env.CreateTestFile("bundle", "blob-bundle", dir1.ID, dir1.SpaceID, 1)
		Expect(err).ToNot(HaveOccurred())
		other, err = env.CreateTestFile("other", "blob-other", dir1.ID, dir1.SpaceID, 1)
		Expect(err).ToNot(HaveOccurred())

		env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything).Return(&provider.ResourcePermissions{
			Stat: true, AddGrant: true, RemoveGrant: true, ListGrants: true,
		}, nil)
		Expect(env.Fs.AddGrant(ctxpkg.ContextSetNodeGrant(env.Ctx, target(bundle)), ref(song), nodeGrant)).To(Succeed())
	})

	AfterEach(func() {
		if env != nil {
			env.Cleanup()
		}
	})

	It("grants nothing while the target is not readable", func() {
		Expect(permsOf(reader, song).GetStat()).To(BeFalse())
	})

	It("grants read access to everyone who can stat the target", func() {
		Expect(env.Fs.AddGrant(env.Ctx, ref(bundle), userGrant(reader))).To(Succeed())

		p := permsOf(reader, song)
		Expect(p.GetStat()).To(BeTrue())
		Expect(p.GetInitiateFileDownload()).To(BeTrue())
		Expect(p.GetGetPath()).To(BeFalse())
		Expect(p.GetInitiateFileUpload()).To(BeFalse())
		Expect(p.GetDelete()).To(BeFalse())
		Expect(p.GetAddGrant()).To(BeFalse())
		Expect(permsOf(reader, other).GetStat()).To(BeFalse())
	})

	It("stops granting when access to the target is removed", func() {
		Expect(env.Fs.AddGrant(env.Ctx, ref(bundle), userGrant(reader))).To(Succeed())
		Expect(env.Fs.RemoveGrant(env.Ctx, ref(bundle), userGrant(reader))).To(Succeed())
		Expect(permsOf(reader, song).GetStat()).To(BeFalse())
	})

	It("stops granting when the node grant is removed", func() {
		Expect(env.Fs.AddGrant(env.Ctx, ref(bundle), userGrant(reader))).To(Succeed())
		Expect(env.Fs.RemoveGrant(ctxpkg.ContextSetNodeGrant(env.Ctx, target(bundle)), ref(song), nodeGrant)).To(Succeed())
		Expect(permsOf(reader, song).GetStat()).To(BeFalse())
	})

	It("does not follow node grants on the target", func() {
		Expect(env.Fs.AddGrant(env.Ctx, ref(other), userGrant(reader))).To(Succeed())
		Expect(env.Fs.AddGrant(ctxpkg.ContextSetNodeGrant(env.Ctx, target(other)), ref(bundle), nodeGrant)).To(Succeed())
		Expect(permsOf(reader, bundle).GetStat()).To(BeTrue())
		Expect(permsOf(reader, song).GetStat()).To(BeFalse())
	})

	It("rejects a second node grant for the same target", func() {
		err := env.Fs.AddGrant(ctxpkg.ContextSetNodeGrant(env.Ctx, target(bundle)), ref(song), nodeGrant)
		Expect(err).To(MatchError(ContainSubstring("exists")))
	})

	It("rejects a target outside the storage", func() {
		err := env.Fs.AddGrant(ctxpkg.ContextSetNodeGrant(env.Ctx, "other-storage$missing!missing"), ref(other), nodeGrant)
		Expect(err).To(HaveOccurred())
	})

	It("reports node grant targets on stat when asked", func() {
		ri, err := env.Fs.GetMD(env.Ctx, ref(song), []string{node.NodeGrantsKey}, nil)
		Expect(err).ToNot(HaveOccurred())
		var targets []string
		Expect(utils.ReadJSONFromOpaque(ri.GetOpaque(), "nodegrants", &targets)).To(Succeed())
		Expect(targets).To(Equal([]string{target(bundle)}))

		ri, err = env.Fs.GetMD(env.Ctx, ref(song), nil, nil)
		Expect(err).ToNot(HaveOccurred())
		Expect(utils.ReadPlainFromOpaque(ri.GetOpaque(), "nodegrants")).To(BeEmpty())
	})

	It("keeps node grants out of the grant lists", func() {
		grants, err := song.ListGrants(env.Ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(grants).To(BeEmpty())

		listed, err := env.Fs.ListGrants(env.Ctx, ref(song))
		Expect(err).ToNot(HaveOccurred())
		Expect(listed).To(BeEmpty())

		nodeGrants, err := env.Fs.ListGrants(ctxpkg.ContextSetNodeGrant(env.Ctx, "*"), ref(song))
		Expect(err).ToNot(HaveOccurred())
		Expect(nodeGrants).To(HaveLen(1))
	})
})

var _ = Describe("Hidden containers", func() {
	var env *helpers.DecomposedTestEnv

	BeforeEach(func() {
		var err error
		env, err = helpers.NewTestEnv(nil)
		Expect(err).ToNot(HaveOccurred())
		env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything).Return(&provider.ResourcePermissions{
			Stat: true, CreateContainer: true, ListContainer: true,
		}, nil)
	})

	AfterEach(func() {
		if env != nil {
			env.Cleanup()
		}
	})

	It("leaves hidden containers out of listings and only lets their children be looked up by id", func() {
		hidden := &provider.Reference{ResourceId: env.SpaceRootRes, Path: "./.hidden"}
		_, err := env.Fs.CreateDir(ctxpkg.ContextSetHidden(env.Ctx), hidden)
		Expect(err).ToNot(HaveOccurred())
		_, err = env.Fs.CreateDir(env.Ctx, &provider.Reference{ResourceId: env.SpaceRootRes, Path: "./visible"})
		Expect(err).ToNot(HaveOccurred())

		infos, err := env.Fs.ListFolder(env.Ctx, &provider.Reference{ResourceId: env.SpaceRootRes, Path: "."}, nil, nil)
		Expect(err).ToNot(HaveOccurred())
		names := []string{}
		for _, i := range infos {
			names = append(names, i.GetPath())
		}
		Expect(names).To(ContainElement(ContainSubstring("visible")))
		Expect(names).ToNot(ContainElement(ContainSubstring(".hidden")))

		_, err = env.Fs.GetMD(env.Ctx, hidden, nil, nil)
		Expect(err).To(MatchError(ContainSubstring("not found")))

		access := ctxpkg.ContextSetHiddenAccess(env.Ctx)
		_, err = env.Fs.GetMD(access, hidden, nil, nil)
		Expect(err).ToNot(HaveOccurred())
		_, err = env.Fs.CreateDir(access, &provider.Reference{ResourceId: env.SpaceRootRes, Path: "./.hidden/inner"})
		Expect(err).ToNot(HaveOccurred())

		inner := &provider.Reference{ResourceId: env.SpaceRootRes, Path: "./.hidden/inner"}
		_, err = env.Fs.GetMD(env.Ctx, inner, nil, nil)
		Expect(err).To(MatchError(ContainSubstring("not found")))
		ri, err := env.Fs.GetMD(access, inner, nil, nil)
		Expect(err).ToNot(HaveOccurred())
		byID := &provider.Reference{ResourceId: ri.GetId(), Path: "."}
		info, err := env.Fs.GetMD(env.Ctx, byID, []string{ctxpkg.HiddenContentKey}, nil)
		Expect(err).ToNot(HaveOccurred())
		Expect(utils.ReadPlainFromOpaque(info.GetOpaque(), "hiddencontent")).To(Equal("1"))
		_, err = env.Fs.GetMD(env.Ctx, &provider.Reference{ResourceId: ri.GetId(), Path: "./x"}, nil, nil)
		Expect(err).To(MatchError(ContainSubstring("not found")))

		_, err = env.Fs.Move(env.Ctx, byID, &provider.Reference{ResourceId: env.SpaceRootRes, Path: "./moved"})
		Expect(err).To(MatchError(ContainSubstring("permission denied")))
		_, err = env.Fs.SetArbitraryMetadata(env.Ctx, byID, &provider.ArbitraryMetadata{Metadata: map[string]string{"oc.bundle.name": "x"}})
		Expect(err).To(MatchError(ContainSubstring("permission denied")))
		_, err = env.Fs.ListRevisions(env.Ctx, byID)
		Expect(err).To(MatchError(ContainSubstring("permission denied")))
		_, err = env.Fs.SetArbitraryMetadata(access, byID, &provider.ArbitraryMetadata{Metadata: map[string]string{"oc.bundle.name": "x"}})
		Expect(err).ToNot(HaveOccurred())
	})
})
