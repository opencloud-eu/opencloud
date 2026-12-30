package upload

import (
	"context"
	"os"
	"path/filepath"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/rs/zerolog"
	tusd "github.com/tus/tusd/v2/pkg/handler"

	"github.com/opencloud-eu/opencloud/reva/pkg/audit"
)

func nopLog() *zerolog.Logger {
	l := zerolog.Nop()
	return &l
}

var _ = Describe("FileStore", func() {
	var (
		ctx       context.Context
		uploadDir string
		fs        *FileStore
	)

	BeforeEach(func() {
		ctx = context.Background()
		uploadDir = filepath.Join(GinkgoT().TempDir(), "uploads")
		fs = NewFileStore(uploadDir, TokenOptions{}, nopLog())
	})

	Describe("Setup", func() {
		It("creates the upload directory", func() {
			Expect(fs.Setup()).To(Succeed())

			info, err := os.Stat(uploadDir)
			Expect(err).ToNot(HaveOccurred())
			Expect(info.IsDir()).To(BeTrue())
		})

		It("is idempotent", func() {
			Expect(fs.Setup()).To(Succeed())
			Expect(fs.Setup()).To(Succeed())
		})
	})

	// The drivers stage their own files alongside ours in this directory.
	Describe("UploadDir", func() {
		It("is the directory sessions are staged in", func() {
			Expect(fs.UploadDir()).To(Equal(uploadDir))
		})
	})

	Describe("New", func() {
		BeforeEach(func() {
			Expect(fs.Setup()).To(Succeed())
		})

		It("allocates a non-empty id", func() {
			Expect(fs.New(ctx).ID()).ToNot(BeEmpty())
		})

		It("allocates unique ids", func() {
			Expect(fs.New(ctx).ID()).ToNot(Equal(fs.New(ctx).ID()))
		})

		It("stamps the storage type", func() {
			info, err := fs.New(ctx).GetInfo(ctx)
			Expect(err).ToNot(HaveOccurred())
			// Deliberately OcisStore's value, for a rolling deploy to stay readable.
			Expect(info.Storage[string(StorageKeyType)]).To(Equal("OCISStore"))
		})

		It("initialises the metadata map", func() {
			info, err := fs.New(ctx).GetInfo(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(info.MetaData).ToNot(BeNil())
		})
	})

	Describe("Get", func() {
		BeforeEach(func() {
			Expect(fs.Setup()).To(Succeed())
		})

		It("loads a persisted session", func() {
			s := fs.New(ctx).(*FileSession)
			Expect(s.TouchBin()).To(Succeed())
			Expect(s.Persist(ctx)).To(Succeed())

			got, err := fs.Get(ctx, s.ID())
			Expect(err).ToNot(HaveOccurred())
			Expect(got.ID()).To(Equal(s.ID()))

			info, err := got.GetInfo(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(info.Storage[string(StorageKeyType)]).To(Equal("OCISStore"))
		})

		// The keys are the on-disk format of the .info files, written by earlier
		// releases too: they are spelled out here instead of using the constants,
		// so that a renamed constant value fails this spec.
		It("reads every storage key of an info file in the on-disk format", func() {
			const id = "6f1c7d2e-0000-4000-8000-000000000001"
			info := `{
				"ID": "` + id + `",
				"Size": 11,
				"MetaData": {"providerID": "provider-1"},
				"Storage": {
					"Type": "OCISStore",
					"NodeName": "report.txt",
					"Dir": "/projects/q4",
					"Chunk": "report.txt-chunking-42-3-0",
					"SpaceRoot": "space-1",
					"SpaceGid": "1000",
					"NodeId": "node-1",
					"NodeParentId": "parent-1",
					"NodeExists": "true",
					"SpaceOwnerOrManager": "owner-1",
					"SpaceOwnerIdp": "https://idp.example.com",
					"SpaceOwnerType": "secondary",
					"SpaceOwnerTenantId": "tenant-owner",
					"Idp": "https://idp.example.org",
					"UserId": "user-1",
					"UserTenantId": "tenant-user",
					"UserType": "primary",
					"UserName": "einstein",
					"UserDisplayName": "Albert Einstein",
					"UserOpaque": "{\"map\":{\"k\":{\"decoder\":\"plain\",\"value\":\"dg==\"}}}",
					"UserGroups": "[\"physics\",\"sailing\"]",
					"AuditRequest": "am=oidc&cid=web&ip=192.0.2.1&sid=session-1&ua=curl",
					"AuditPublicShareID": "share-1"
				}
			}`
			Expect(os.WriteFile(filepath.Join(uploadDir, id+".info"), []byte(info), 0600)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(uploadDir, id), nil, 0600)).To(Succeed())

			got, err := fs.Get(ctx, id)
			Expect(err).ToNot(HaveOccurred())
			s := got.(*FileSession)

			gotInfo, err := s.GetInfo(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(gotInfo.Storage["Type"]).To(Equal("OCISStore"))

			Expect(s.Filename()).To(Equal("report.txt"))
			Expect(s.Dir()).To(Equal("/projects/q4"))
			Expect(s.Chunk()).To(Equal("report.txt-chunking-42-3-0"))
			Expect(s.SpaceID()).To(Equal("space-1"))
			Expect(s.SpaceGid()).To(Equal("1000"))
			Expect(s.NodeID()).To(Equal("node-1"))
			Expect(s.NodeParentID()).To(Equal("parent-1"))
			Expect(s.NodeExists()).To(BeTrue())
			Expect(s.Metadata()).To(HaveKeyWithValue("nodeExists", "true"))

			ref := s.Reference()
			Expect(ref.GetResourceId().GetSpaceId()).To(Equal("space-1"))
			Expect(ref.GetResourceId().GetOpaqueId()).To(Equal("node-1"))

			owner := s.SpaceOwner()
			Expect(owner.GetOpaqueId()).To(Equal("owner-1"))
			Expect(owner.GetIdp()).To(Equal("https://idp.example.com"))
			Expect(owner.GetType()).To(Equal(userpb.UserType_USER_TYPE_SECONDARY))
			Expect(owner.GetTenantId()).To(Equal("tenant-owner"))

			executant := s.Executant()
			Expect(executant.GetOpaqueId()).To(Equal("user-1"))
			Expect(executant.GetIdp()).To(Equal("https://idp.example.org"))
			Expect(executant.GetType()).To(Equal(userpb.UserType_USER_TYPE_PRIMARY))
			Expect(executant.GetTenantId()).To(Equal("tenant-user"))

			user := s.ExecutantUser()
			Expect(user.GetId().GetOpaqueId()).To(Equal("user-1"))
			Expect(user.GetId().GetTenantId()).To(Equal("tenant-user"))
			Expect(user.GetUsername()).To(Equal("einstein"))
			Expect(user.GetDisplayName()).To(Equal("Albert Einstein"))
			Expect(user.GetOpaque().GetMap()).To(HaveKey("k"))
			Expect(user.GetOpaque().GetMap()["k"].GetValue()).To(Equal([]byte("v")))
			Expect(user.GetGroups()).To(Equal([]string{"physics", "sailing"}))

			rc, publicShareID := s.AuditOrigin()
			Expect(rc).To(Equal(audit.RequestContext{
				ClientAddress: "192.0.2.1",
				SessionID:     "session-1",
				AuthMethod:    "oidc",
				ClientID:      "web",
				UserAgent:     "curl",
			}))
			Expect(publicShareID).To(Equal("share-1"))
		})

		It("takes the offset from the staged binary size", func() {
			s := fs.New(ctx).(*FileSession)
			Expect(s.TouchBin()).To(Succeed())
			Expect(s.Persist(ctx)).To(Succeed())

			payload := []byte("hello world")
			Expect(os.WriteFile(s.binPath(), payload, 0600)).To(Succeed())

			got, err := fs.Get(ctx, s.ID())
			Expect(err).ToNot(HaveOccurred())
			Expect(got.Offset()).To(Equal(int64(len(payload))))
		})

		It("reports a missing info file as not found", func() {
			_, err := fs.Get(ctx, "no-such-id")
			Expect(err).To(MatchError(tusd.ErrNotFound))
		})

		It("reports corrupt info as an error, not as not found", func() {
			s := fs.New(ctx).(*FileSession)
			Expect(s.TouchBin()).To(Succeed())
			Expect(s.Persist(ctx)).To(Succeed())

			// Overwrite the .info with garbage JSON.
			Expect(os.WriteFile(s.infoPath(), []byte("{not valid json"), 0600)).To(Succeed())

			_, err := fs.Get(ctx, s.ID())
			Expect(err).To(HaveOccurred())
			Expect(err).ToNot(MatchError(tusd.ErrNotFound))
		})

		It("reports a missing staged binary as not found", func() {
			s := fs.New(ctx).(*FileSession)
			// Write .info but do NOT create the .bin file.
			Expect(s.Persist(ctx)).To(Succeed())

			_, err := fs.Get(ctx, s.ID())
			Expect(err).To(MatchError(tusd.ErrNotFound))
		})

		// Not found makes tusd answer 404, which restarts the client's upload.
		It("reports an unreadable info file as an error, not as not found", func() {
			s := fs.New(ctx).(*FileSession)
			Expect(os.MkdirAll(s.infoPath(), 0700)).To(Succeed())

			_, err := fs.Get(ctx, s.ID())
			Expect(err).To(HaveOccurred())
			Expect(err).ToNot(MatchError(tusd.ErrNotFound))
		})

		It("reports an unreadable staged binary as an error, not as not found", func() {
			s := fs.New(ctx).(*FileSession)
			Expect(s.Persist(ctx)).To(Succeed())
			// A symlink to itself resolves to neither a file nor a missing one.
			Expect(os.Symlink(s.binPath(), s.binPath())).To(Succeed())

			_, err := fs.Get(ctx, s.ID())
			Expect(err).To(HaveOccurred())
			Expect(err).ToNot(MatchError(tusd.ErrNotFound))
		})
	})

	Describe("List", func() {
		BeforeEach(func() {
			Expect(fs.Setup()).To(Succeed())
		})

		It("is empty on a fresh store", func() {
			sessions, err := fs.List(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(sessions).To(BeEmpty())
		})

		It("returns every persisted session", func() {
			s1 := fs.New(ctx).(*FileSession)
			Expect(s1.TouchBin()).To(Succeed())
			Expect(s1.Persist(ctx)).To(Succeed())

			s2 := fs.New(ctx).(*FileSession)
			Expect(s2.TouchBin()).To(Succeed())
			Expect(s2.Persist(ctx)).To(Succeed())

			sessions, err := fs.List(ctx)
			Expect(err).ToNot(HaveOccurred())

			ids := make([]string, 0, len(sessions))
			for _, s := range sessions {
				ids = append(ids, s.ID())
			}
			Expect(ids).To(ConsistOf(s1.ID(), s2.ID()))
		})

		// A bracket in the directory makes the glob pattern malformed.
		It("reports an upload directory it cannot match against", func() {
			bracketed := NewFileStore(filepath.Join(GinkgoT().TempDir(), "up[loads"), TokenOptions{}, nopLog())

			_, err := bracketed.List(ctx)

			Expect(err).To(MatchError(filepath.ErrBadPattern))
		})

		It("skips a session whose staged binary is gone", func() {
			good := fs.New(ctx).(*FileSession)
			Expect(good.TouchBin()).To(Succeed())
			Expect(good.Persist(ctx)).To(Succeed())

			bad := fs.New(ctx).(*FileSession)
			Expect(bad.TouchBin()).To(Succeed())
			Expect(bad.Persist(ctx)).To(Succeed())
			Expect(os.Remove(bad.binPath())).To(Succeed())

			sessions, err := fs.List(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(sessions).To(HaveLen(1))
			Expect(sessions[0].ID()).To(Equal(good.ID()))
		})
	})
})

var _ = Describe("FileStoreFromDriverConf", func() {
	It("returns nil for a nil config", func() {
		Expect(FileStoreFromDriverConf(nil, nopLog())).To(BeNil())
	})

	// The layout OcisStore uses (decomposedfs.go:258 joins o.Root itself).
	It("stages uploads below the root key", func() {
		root := GinkgoT().TempDir()
		fs := FileStoreFromDriverConf(map[string]interface{}{"root": root}, nopLog())

		Expect(fs).ToNot(BeNil())
		Expect(fs.uploadDir).To(Equal(filepath.Join(root, "uploads")))
	})

	// The ocm driver's spelling of root (ocm/storage/received/upload.go:212).
	It("stages uploads below the storage_root key", func() {
		root := GinkgoT().TempDir()
		fs := FileStoreFromDriverConf(map[string]interface{}{"storage_root": root}, nopLog())

		Expect(fs).ToNot(BeNil())
		Expect(fs.uploadDir).To(Equal(filepath.Join(root, "uploads")))
	})

	// Read this way by decomposedfs (options.go:172, posix tree.go:168).
	It("takes upload_directory as the upload directory itself", func() {
		dir := GinkgoT().TempDir()
		fs := FileStoreFromDriverConf(map[string]interface{}{"upload_directory": dir}, nopLog())

		Expect(fs).ToNot(BeNil())
		Expect(fs.uploadDir).To(Equal(dir))
	})

	It("prefers upload_directory over root", func() {
		root := GinkgoT().TempDir()
		uploadDir := GinkgoT().TempDir()
		fs := FileStoreFromDriverConf(map[string]interface{}{
			"root":             root,
			"upload_directory": uploadDir,
		}, nopLog())

		Expect(fs).ToNot(BeNil())
		Expect(fs.uploadDir).To(Equal(uploadDir))
	})

	It("returns nil when no root key is present", func() {
		Expect(FileStoreFromDriverConf(map[string]interface{}{"some_other_key": "value"}, nopLog())).To(BeNil())
	})
})

var _ = Describe("NewFileStoreFromConfig", func() {
	// The service-level value already names the upload directory.
	It("uses the service-level upload dir when set", func() {
		uploadDir := GinkgoT().TempDir()
		fs := NewFileStoreFromConfig(uploadDir, map[string]interface{}{"root": "/ignored"}, nopLog())

		Expect(fs).ToNot(BeNil())
		Expect(fs.uploadDir).To(Equal(uploadDir))
	})

	It("falls back to the driver config", func() {
		root := GinkgoT().TempDir()
		fs := NewFileStoreFromConfig("", map[string]interface{}{"root": root}, nopLog())

		Expect(fs).ToNot(BeNil())
		Expect(fs.uploadDir).To(Equal(filepath.Join(root, "uploads")))
	})

	It("returns nil when neither source resolves", func() {
		Expect(NewFileStoreFromConfig("", nil, nopLog())).To(BeNil())
	})

	// The tokens sign the transfer URL postprocessing downloads the bytes from.
	It("keeps the driver tokens when the upload dir comes from the service", func() {
		uploadDir := GinkgoT().TempDir()
		fs := NewFileStoreFromConfig(uploadDir, map[string]interface{}{
			"root": "/ignored",
			"tokens": map[string]interface{}{
				"transfer_shared_secret": "s3cret",
				"download_endpoint":      "https://dl.example.com/data/",
			},
		}, nopLog())

		Expect(fs).ToNot(BeNil())
		Expect(fs.uploadDir).To(Equal(uploadDir))
		Expect(fs.opts.TransferSharedSecret).To(Equal("s3cret"))
		Expect(fs.opts.DownloadEndpoint).To(Equal("https://dl.example.com/data/"))
	})
})
