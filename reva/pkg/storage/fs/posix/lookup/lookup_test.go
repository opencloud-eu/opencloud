package lookup_test

import (
	"os"
	"path/filepath"

	cs3permissions "github.com/cs3org/go-cs3apis/cs3/permissions/v1beta1"
	rpcv1beta1 "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	providerv1beta1 "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/test-go/testify/mock"

	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	mocks "github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/lookup/mocks"
	helpers "github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/testhelpers"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
)

var _ = Describe("Lookup", func() {
	var (
		env       *helpers.TestEnv
		mockCache *mocks.IDCache

		spaceID string
	)

	BeforeEach(func() {
		var err error
		env, err = helpers.NewTestEnv(map[string]any{})
		Expect(err).ToNot(HaveOccurred())

		mockCache = mocks.NewIDCache(GinkgoT())
		env.Lookup.IDCache = mockCache

		mockCache.EXPECT().GetByPath(mock.Anything, mock.Anything).Return("", "", errtypes.NotFound("cache miss"))
		spaceID, err = env.Lookup.GenerateSpaceID("personal", env.Owner)
		Expect(err).ToNot(HaveOccurred())
		Expect(spaceID).ToNot(BeEmpty())
	})

	Describe("GenerateSpaceId", func() {
		Context("with project spaces", func() {
			It("should generate a project space id", func() {
				spaceID, err := env.Lookup.GenerateSpaceID("project", env.Owner)
				Expect(err).ToNot(HaveOccurred())
				Expect(spaceID).ToNot(BeEmpty())
			})

			It("should not reuse existing ids", func() {
				spaceID, err := env.Lookup.GenerateSpaceID("project", env.Owner)
				Expect(err).ToNot(HaveOccurred())
				Expect(spaceID).ToNot(BeEmpty())

				spaceID2, err := env.Lookup.GenerateSpaceID("project", env.Owner)
				Expect(err).ToNot(HaveOccurred())
				Expect(spaceID2).ToNot(BeEmpty())
				Expect(spaceID).ToNot(Equal(spaceID2))
			})
		})

		Context("with personal spaces", func() {
			It("should reuse existing ids", func() {
				spaceID2, err := env.Lookup.GenerateSpaceID("personal", env.Owner)
				Expect(err).ToNot(HaveOccurred())
				Expect(spaceID2).ToNot(BeEmpty())
				Expect(spaceID).To(Equal(spaceID2))
			})

			It("should not generate a new id but pick up the one from disk instead when reading from the cache fails", func() {
				mockCache.EXPECT().GetByPath(mock.Anything, mock.Anything).Return("", "", errtypes.NotFound("cache miss"))

				spaceID2, err := env.Lookup.GenerateSpaceID("personal", env.Owner)
				Expect(err).ToNot(HaveOccurred())
				Expect(spaceID2).ToNot(BeEmpty())
				Expect(spaceID).To(Equal(spaceID2))
			})
		})
	})

	Describe("LockfilePaths", func() {
		var (
			n         *node.Node
			spaceRoot = "/path/to/space"
		)

		BeforeEach(func() {
			n = node.New(spaceID, "node-1", "", "", 0, "", providerv1beta1.ResourceType_RESOURCE_TYPE_FILE, nil, env.Lookup)
		})

		Context("with scan_fs disabled", func() {
			It("returns the lock file paths for a given node", func() {
				lockPaths := env.Lookup.LockfilePaths(n)
				Expect(lockPaths).To(HaveLen(1))
				Expect(lockPaths[0]).To(ContainSubstring("/.oc-nodes/no/de/-1.lock"))
			})
		})

		Context("with scan_fs ensabled", func() {
			BeforeEach(func() {
				env.Options.WatchFS = true
			})

			It("returns the lock file paths for a given node", func() {
				mockCache.EXPECT().Get(mock.Anything, spaceID, n.ID).Return(filepath.Join(spaceRoot, "file"), nil)

				lockPaths := env.Lookup.LockfilePaths(n)
				Expect(lockPaths).To(HaveLen(2))
				Expect(lockPaths[0]).To(ContainSubstring("/.oc-nodes/no/de/-1.lock"))
				Expect(lockPaths[1]).To(Equal("/path/to/space/file.lock"))
			})

			It("only returns the new lock file path in .oc-nodes if the internal path cannot be found", func() {
				n.ID = "node-that-does-not-exist"

				mockCache.EXPECT().Get(mock.Anything, spaceID, n.ID).Return("", errtypes.NotFound("node not found"))

				lockPaths := env.Lookup.LockfilePaths(n)
				Expect(lockPaths).To(HaveLen(1))
				Expect(lockPaths[0]).To(ContainSubstring("/.oc-nodes/no/de/-t/ha/t-does-not-exist.lock"))
			})
		})
	})
})

var _ = Describe("GenerateSpaceID", func() {
	DescribeTable("finds the personal space after the personal space path template changed", func(template string) {
		env, err := helpers.NewTestEnv(map[string]any{})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(env.Cleanup)

		env.Options.PersonalSpacePathTemplate = template
		spaceID, err := env.Lookup.GenerateSpaceID("personal", env.Owner)
		Expect(err).ToNot(HaveOccurred())
		Expect(spaceID).To(Equal(env.SpaceRootRes.SpaceId))

		env.PermissionsClient.On("CheckPermission", mock.Anything, mock.Anything, mock.Anything).Return(&cs3permissions.CheckPermissionResponse{
			Status: &rpcv1beta1.Status{Code: rpcv1beta1.Code_CODE_OK},
		}, nil)
		_, err = env.Fs.CreateStorageSpace(env.Ctx, &providerv1beta1.CreateStorageSpaceRequest{Owner: env.Owner, Type: "personal"})
		Expect(err).To(BeAssignableToTypeOf(errtypes.AlreadyExists("")))
	},
		Entry("to another directory", "users/moved/{{.User.Username}}"),
		Entry("to one with the space type", "spaces/{{.SpaceType}}/{{.User.Username}}"),
		Entry("to one with another depth", "users/{{.User.Id.Idp}}/{{.User.Username}}"),
	)

	It("finds the personal space when the template renders a directory without a space id", func() {
		env, err := helpers.NewTestEnv(map[string]any{})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(env.Cleanup)

		// the space id is not known yet, so this renders the parent of the space root
		env.Options.PersonalSpacePathTemplate = "spaces/{{.User.Username}}/{{.SpaceId}}"
		Expect(os.MkdirAll(filepath.Join(env.Root, "spaces", env.Owner.Username), 0o700)).To(Succeed())
		spaceID, err := env.Lookup.GenerateSpaceID("personal", env.Owner)
		Expect(err).ToNot(HaveOccurred())
		Expect(spaceID).To(Equal(env.SpaceRootRes.SpaceId))
	})

	It("finds the personal space after the template changed and the id cache is cold", func() {
		env, err := helpers.NewTestEnv(map[string]any{})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(env.Cleanup)

		Expect(env.Lookup.ForgetSpaceRoot(env.SpaceRootRes.SpaceId)).To(Succeed())
		env.Options.PersonalSpacePathTemplate = "users/{{.User.Id.Idp}}/{{.User.Username}}"
		spaceID, err := env.Lookup.GenerateSpaceID("personal", env.Owner)
		Expect(err).ToNot(HaveOccurred())
		Expect(spaceID).To(Equal(env.SpaceRootRes.SpaceId))
	})
})
