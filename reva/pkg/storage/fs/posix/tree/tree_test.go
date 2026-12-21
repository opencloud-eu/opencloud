package tree_test

import (
	"crypto/rand"
	"os"
	"os/exec"
	"strconv"
	"time"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/pkg/xattr"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func generateRandomString(length int) (string, error) {
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	charsetLength := len(charset)

	randomBytes := make([]byte, length)
	_, err := rand.Read(randomBytes)
	if err != nil {
		return "", err
	}

	for i := 0; i < length; i++ {
		randomBytes[i] = charset[int(randomBytes[i])%charsetLength]
	}

	return string(randomBytes), nil
}

var _ = Describe("Watching tree", func() {
	var (
		subtree string
	)

	// mkdirWatched creates the directory path below the subtree and waits until it is
	// watched. Files created in a new directory before inotifywait watches it cause no
	// events at all (see BUGS in inotifywait(1)), and on a busy machine that can take
	// a while, so a fixed sleep isn't enough.
	mkdirWatched := func(path string) {
		Expect(os.Mkdir(root+path, 0700)).To(Succeed())

		// The directory is picked up by the scan that its creation triggers ...
		Eventually(func(g Gomega) {
			n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
				ResourceId: env.SpaceRootRes,
				Path:       subtree + path,
			})
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(n.Exists).To(BeTrue())
		}).Should(Succeed())

		// ... then wait for a file created after that to be picked up too. Usually the
		// watch does that, which shows that the directory is watched, but the walk that
		// follows the assimilation of the directory can also pick it up, so this narrows
		// the window rather than closing it. Each attempt uses a new file, in case the
		// event for the previous one was missed.
		// The files are empty, so they don't change the tree sizes the specs check.
		Eventually(func(g Gomega) {
			name, err := generateRandomString(10)
			g.Expect(err).ToNot(HaveOccurred())
			probe := path + "/probe-" + name
			g.Expect(os.WriteFile(root+probe, nil, 0600)).To(Succeed())

			g.Eventually(func(g Gomega) {
				n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
					ResourceId: env.SpaceRootRes,
					Path:       subtree + probe,
				})
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(n.Exists).To(BeTrue())
			}).WithTimeout(2 * time.Second).ProbeEvery(100 * time.Millisecond).Should(Succeed())
		}).Should(Succeed())
	}

	BeforeEach(func() {
		SetDefaultEventuallyTimeout(watchTimeout)

		var err error
		subtree, err = generateRandomString(10)
		Expect(err).ToNot(HaveOccurred())
		subtree = "/" + subtree
		root = env.Root + "/users/" + env.Owner.Username + subtree
		Expect(os.Mkdir(root, 0700)).To(Succeed())

		Eventually(func(g Gomega) {
			n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
				ResourceId: env.SpaceRootRes,
				Path:       subtree,
			})
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(n.Exists).To(BeTrue())
		}).Should(Succeed())
	})

	Describe("assimilation", func() {
		Describe("of files", func() {
			It("handles new files", func() {
				_, err := os.Create(root + "/assimilated.txt")
				Expect(err).ToNot(HaveOccurred())

				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/assimilated.txt",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n).ToNot(BeNil())
					g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_FILE))
					g.Expect(n.ID).ToNot(BeEmpty())
					g.Expect(n.Blobsize).To(Equal(int64(0)))
					g.Expect(n.Xattr(env.Ctx, prefixes.ChecksumPrefix+"adler32")).ToNot(BeEmpty())
				}).ProbeEvery(200 * time.Millisecond).Should(Succeed())
			})

			// https://github.com/opencloud-eu/reva/issues/1207
			It("handles new files with a newline in their name", func() {
				Expect(os.WriteFile(root+"/new\nline.txt", nil, 0600)).To(Succeed())

				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/new\nline.txt",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n.Exists).To(BeTrue())
					g.Expect(n.ID).ToNot(BeEmpty())
				}).ProbeEvery(200 * time.Millisecond).Should(Succeed())
			})

			It("does not ignore .lock files", func() {
				_, err := os.Create(root + "/Composer.lock")
				Expect(err).ToNot(HaveOccurred())

				Consistently(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/Composer.lock",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n.Exists).To(BeFalse())
					g.Expect(n.ID).To(BeEmpty())
				}).ProbeEvery(200 * time.Millisecond).Should(Succeed())
			})

			It("handles new files which are still being written", func() {
				f, err := os.Create(root + "/file.txt")
				Expect(err).ToNot(HaveOccurred())

				// Write initial bytes
				initialContent := []byte("initial data")
				_, err = f.Write(initialContent)
				Expect(err).ToNot(HaveOccurred())
				err = f.Sync()
				Expect(err).ToNot(HaveOccurred())

				By("assimilating the file with the initial content")
				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/file.txt",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n).ToNot(BeNil())
					g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_FILE))
					g.Expect(n.ID).ToNot(BeEmpty())
					g.Expect(n.Blobsize).To(Equal(int64(len(initialContent))))
					g.Expect(n.Xattr(env.Ctx, prefixes.ChecksumPrefix+"adler32")).ToNot(BeEmpty())
				}).ProbeEvery(200 * time.Millisecond).Should(Succeed())

				// Write more data to the file
				additionalContent := []byte(" and more data")
				_, err = f.Write(additionalContent)
				Expect(err).ToNot(HaveOccurred())

				// Close the file
				err = f.Close()
				Expect(err).ToNot(HaveOccurred())

				By("assimilating the file with the final content")
				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/file.txt",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n).ToNot(BeNil())
					g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_FILE))
					g.Expect(n.Blobsize).To(Equal(int64(len(initialContent) + len(additionalContent))))
					checksum, _ := n.Xattr(env.Ctx, prefixes.ChecksumPrefix+"adler32")
					g.Expect(checksum).ToNot(BeEmpty())
				}).Should(Succeed())
			})

			It("handles changed files", func() {
				// Create empty file
				_, err := os.Create(root + "/changed.txt")
				Expect(err).ToNot(HaveOccurred())

				var oldChecksum []byte
				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/changed.txt",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n).ToNot(BeNil())
					g.Expect(n.ID).ToNot(BeEmpty())
					g.Expect(n.Blobsize).To(Equal(int64(0)))
					oldChecksum, _ = n.Xattr(env.Ctx, prefixes.ChecksumPrefix+"adler32")
					g.Expect(oldChecksum).ToNot(BeEmpty())

					root, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree,
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(root.GetTreeSize(env.Ctx)).To(Equal(uint64(0)))
				}).ProbeEvery(200 * time.Millisecond).Should(Succeed())

				// Change file content
				Expect(os.WriteFile(root+"/changed.txt", []byte("hello world"), 0600)).To(Succeed())

				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/changed.txt",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n).ToNot(BeNil())
					g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_FILE))
					g.Expect(n.ID).ToNot(BeEmpty())
					g.Expect(n.Blobsize).To(Equal(int64(11)))
					checksum, _ := n.Xattr(env.Ctx, prefixes.ChecksumPrefix+"adler32")
					g.Expect(checksum).ToNot(Equal(oldChecksum))

					root, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree,
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(root.GetTreeSize(env.Ctx)).To(Equal(uint64(11)))
				}).Should(Succeed())
			})

			Describe("changed by another process", func() {
				// 'opencloud posixfs scan' assimilates with its own metadata cache. The raw
				// xattr writes below do the same: they do not update the cache of this env.
				var (
					dir, path string
					refs      []*provider.Reference // the file, then its parents
				)

				expectSizes := func(size int) {
					Eventually(func(g Gomega) {
						n, err := env.Lookup.NodeFromResource(env.Ctx, refs[0])
						g.Expect(err).ToNot(HaveOccurred())
						g.Expect(n.Blobsize).To(Equal(int64(size)))
						for _, ref := range refs[1:] {
							d, err := env.Lookup.NodeFromResource(env.Ctx, ref)
							g.Expect(err).ToNot(HaveOccurred())
							g.Expect(d.GetTreeSize(env.Ctx)).To(Equal(uint64(size)))
						}
					}).ProbeEvery(200 * time.Millisecond).Should(Succeed())
				}

				// writeLikeScan writes content and the metadata that the scan writes. Then it
				// writes extra, which the scan did not see. Close sends the close_write event.
				writeLikeScan := func(content, extra []byte) {
					f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0600)
					Expect(err).ToNot(HaveOccurred())
					_, err = f.Write(content)
					Expect(err).ToNot(HaveOccurred())
					fi, err := f.Stat()
					Expect(err).ToNot(HaveOccurred())
					Expect(xattr.Set(path, prefixes.MTimeAttr, []byte(fi.ModTime().UTC().Format(time.RFC3339Nano)))).To(Succeed())
					Expect(xattr.Set(path, prefixes.BlobsizeAttr, []byte(strconv.Itoa(len(content))))).To(Succeed())
					for _, d := range []string{dir, root} {
						Expect(xattr.Set(d, prefixes.TreesizeAttr, []byte(strconv.Itoa(len(content))))).To(Succeed())
					}
					if len(extra) > 0 {
						_, err = f.Write(extra)
						Expect(err).ToNot(HaveOccurred())
						// make sure that the mtime differs from the one the scan saw
						Expect(os.Chtimes(path, time.Time{}, fi.ModTime().Add(time.Second))).To(Succeed())
					}
					Expect(f.Close()).To(Succeed())
				}

				BeforeEach(func() {
					dir = root + "/nested"
					path = dir + "/scanned.txt"
					refs = []*provider.Reference{
						{ResourceId: env.SpaceRootRes, Path: subtree + "/nested/scanned.txt"},
						{ResourceId: env.SpaceRootRes, Path: subtree + "/nested"},
						{ResourceId: env.SpaceRootRes, Path: subtree},
					}
					Expect(os.Mkdir(dir, 0700)).To(Succeed())
					Expect(os.WriteFile(path, []byte("hello"), 0600)).To(Succeed())
					expectSizes(5)
				})

				It("drops the stale cache of the file and its parents", func() {
					content := []byte("hello, changed world")
					writeLikeScan(content, nil)
					expectSizes(len(content))
				})

				It("refreshes stale parents when the file cache entry is missing", func() {
					n, err := env.Lookup.NodeFromResource(env.Ctx, refs[0])
					Expect(err).ToNot(HaveOccurred())
					backend := env.Lookup.MetadataBackend()
					Expect(backend.InvalidateCache(env.Ctx, n)).To(Succeed())
					content := []byte("hello, changed world")
					writeLikeScan(content, nil)
					// Read the cached parent first, so the test does not fill the missing file entry.
					Eventually(func(g Gomega) {
						parent, err := env.Lookup.NodeFromResource(env.Ctx, refs[1])
						g.Expect(err).ToNot(HaveOccurred())
						g.Expect(parent.GetTreeSize(env.Ctx)).To(Equal(uint64(len(content))))
					}).Should(Succeed())
					expectSizes(len(content))
				})

				It("counts the change of the other process once when the file changed again", func() {
					content, extra := []byte("hello, changed world"), []byte(", again...")
					writeLikeScan(content, extra)
					expectSizes(len(content) + len(extra))
				})

				It("keeps the cache when the mtime on disk did not change", func() {
					n, err := env.Lookup.NodeFromResource(env.Ctx, refs[0])
					Expect(err).ToNot(HaveOccurred())
					Expect(xattr.Set(path, prefixes.BlobsizeAttr, []byte("99"))).To(Succeed())
					// close_write without a change
					f, err := os.OpenFile(n.InternalPath(), os.O_WRONLY, 0600)
					Expect(err).ToNot(HaveOccurred())
					Expect(f.Close()).To(Succeed())

					Consistently(func(g Gomega) {
						n, err := env.Lookup.NodeFromResource(env.Ctx, refs[0])
						g.Expect(err).ToNot(HaveOccurred())
						g.Expect(n.Blobsize).To(Equal(int64(5)))
					}).WithTimeout(2 * time.Second).ProbeEvery(200 * time.Millisecond).Should(Succeed())
				})
			})

			It("handles deleted files", func() {
				Expect(os.WriteFile(root+"/deleted.txt", []byte("hello world"), 0600)).To(Succeed())

				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/deleted.txt",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n).ToNot(BeNil())
					g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_FILE))
					g.Expect(n.ID).ToNot(BeEmpty())

					root, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree,
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(root.GetTreeSize(env.Ctx)).To(Equal(uint64(11)))
				}).Should(Succeed())

				Expect(os.Remove(root + "/deleted.txt")).To(Succeed())

				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/deleted.txt",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n.Exists).To(BeFalse())

					root, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree,
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(root.GetTreeSize(env.Ctx)).To(Equal(uint64(0)))
				}).Should(Succeed())
			})

			It("handles moved files", func() {
				// Create empty file
				_, err := os.Create(root + "/original.txt")
				Expect(err).ToNot(HaveOccurred())

				fileID := ""
				// Wait for the file to be indexed
				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/original.txt",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n).ToNot(BeNil())
					g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_FILE))
					g.Expect(n.ID).ToNot(BeEmpty())
					fileID = n.ID
					g.Expect(n.Blobsize).To(Equal(int64(0)))
				}).Should(Succeed())

				// Move file
				Expect(os.Rename(root+"/original.txt", root+"/moved.txt")).To(Succeed())

				// Wait for the file to be indexed
				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/original.txt",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n.Exists).To(BeFalse())
				}).Should(Succeed())

				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/moved.txt",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n).ToNot(BeNil())
					g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_FILE))
					g.Expect(n.ID).To(Equal(fileID))
					g.Expect(n.Blobsize).To(Equal(int64(0)))
				}).Should(Succeed())
			})

			It("handles id clashes", func() {
				// Create empty file
				_, err := os.Create(root + "/original.txt")
				Expect(err).ToNot(HaveOccurred())

				fileID := ""
				// Wait for the file to be indexed
				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/original.txt",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n).ToNot(BeNil())
					g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_FILE))
					g.Expect(n.ID).ToNot(BeEmpty())
					fileID = n.ID
					g.Expect(n.Blobsize).To(Equal(int64(0)))
				}).Should(Succeed())

				// cp file
				cmd := exec.Command("cp", "-a", root+"/original.txt", root+"/moved.txt")
				err = cmd.Run()
				Expect(err).ToNot(HaveOccurred())

				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/moved.txt",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n).ToNot(BeNil())
					g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_FILE))
					g.Expect(n.ID).ToNot(BeEmpty())
					g.Expect(n.ID).ToNot(Equal(fileID))
					g.Expect(n.Blobsize).To(Equal(int64(0)))
				}).Should(Succeed())
			})
		})

		Describe("of directories", func() {
			treeSize := func(g Gomega, path string) uint64 {
				n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
					ResourceId: env.SpaceRootRes,
					Path:       path,
				})
				g.Expect(err).ToNot(HaveOccurred())
				size, err := n.GetTreeSize(env.Ctx)
				g.Expect(err).ToNot(HaveOccurred())
				return size
			}

			It("handles new directories", func() {
				Expect(os.Mkdir(root+"/assimilated", 0700)).To(Succeed())

				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/assimilated",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n).ToNot(BeNil())
					g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_CONTAINER))
					g.Expect(n.ID).ToNot(BeEmpty())
				}).Should(Succeed())
			})

			It("handles files in directories", func() {
				mkdirWatched("/assimilated")
				Expect(os.WriteFile(root+"/assimilated/file.txt", []byte("hello world"), 0600)).To(Succeed())

				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/assimilated",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n).ToNot(BeNil())
					g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_CONTAINER))
					g.Expect(n.ID).ToNot(BeEmpty())
					g.Expect(n.GetTreeSize(env.Ctx)).To(Equal(uint64(11)))
				}).Should(Succeed())
			})

			It("handles deleted directories", func() {
				Expect(os.Mkdir(root+"/deleted", 0700)).To(Succeed())

				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/deleted",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n).ToNot(BeNil())
					g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_CONTAINER))
					g.Expect(n.ID).ToNot(BeEmpty())
				}).Should(Succeed())

				Expect(os.Remove(root + "/deleted")).To(Succeed())

				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/deleted",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n.Exists).To(BeFalse())
				}).Should(Succeed())
			})

			It("finds a child by id after its clean parent is moved on disk", func() {
				mkdirWatched("/original")
				Expect(os.WriteFile(root+"/original/file.txt", []byte("hello world"), 0600)).To(Succeed())
				fileID := ""
				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/original/file.txt",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n.ID).ToNot(BeEmpty())
					fileID = n.ID
				}).Should(Succeed())
				// settle like the startup scan does, which leaves every directory clean
				Expect(env.Tree.WarmupIDCache(root, false, false)).To(Succeed())

				Expect(os.Rename(root+"/original", root+"/moved")).To(Succeed())

				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromID(env.Ctx, &provider.ResourceId{
						SpaceId:  env.SpaceRootRes.SpaceId,
						OpaqueId: fileID,
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n.InternalPath()).ToNot(BeEmpty(), "the id cache has no path for the file")
					g.Expect(n.InternalPath()).To(Equal(root + "/moved/file.txt"))
					g.Expect(n.Exists).To(BeTrue())
				}).Should(Succeed())
			})

			It("handles moved directories", func() {
				mkdirWatched("/original")
				Expect(os.WriteFile(root+"/original/file.txt", []byte("hello world"), 0600)).To(Succeed())

				dirId := ""
				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/original",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n).ToNot(BeNil())
					g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_CONTAINER))
					g.Expect(n.ID).ToNot(BeEmpty())
					g.Expect(n.GetTreeSize(env.Ctx)).To(Equal(uint64(11)))
					dirId = n.ID
				}).Should(Succeed())

				Expect(os.Rename(root+"/original", root+"/moved")).To(Succeed())

				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/original",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n.Exists).To(BeFalse())
				}).Should(Succeed())

				Eventually(func(g Gomega) {
					n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
						ResourceId: env.SpaceRootRes,
						Path:       subtree + "/moved",
					})
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(n).ToNot(BeNil())
					g.Expect(n.Exists).To(BeTrue())
					g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_CONTAINER))
					g.Expect(n.ID).To(Equal(dirId))
					g.Expect(n.GetTreeSize(env.Ctx)).To(Equal(uint64(11)))
				}).Should(Succeed())
			})

			It("keeps the tree size of a sibling when a directory is deleted", func() {
				for _, dir := range []string{"/kept", "/deleted"} {
					mkdirWatched(dir)
					Expect(os.WriteFile(root+dir+"/file.txt", []byte("hello world"), 0600)).To(Succeed())
				}
				Eventually(func(g Gomega) {
					g.Expect(treeSize(g, subtree+"/kept")).To(Equal(uint64(11)))
					g.Expect(treeSize(g, subtree)).To(Equal(uint64(22)))
				}).Should(Succeed())

				// settle like the startup scan does, which leaves every directory clean
				Expect(env.Tree.WarmupIDCache(root, false, false)).To(Succeed())

				Expect(os.RemoveAll(root + "/deleted")).To(Succeed())

				Eventually(func(g Gomega) {
					g.Expect(treeSize(g, subtree)).To(Equal(uint64(11)))
				}).Should(Succeed())
				// the parent is scanned again after the delete, which must not reset the clean sibling
				Consistently(func(g Gomega) {
					g.Expect(treeSize(g, subtree+"/kept")).To(Equal(uint64(11)))
					g.Expect(treeSize(g, subtree)).To(Equal(uint64(11)))
				}, 2*time.Second).Should(Succeed())
			})

			It("keeps the tree size of a clean directory when it is moved", func() {
				mkdirWatched("/original")
				Expect(os.WriteFile(root+"/original/file.txt", []byte("hello world"), 0600)).To(Succeed())
				Eventually(func(g Gomega) {
					g.Expect(treeSize(g, subtree+"/original")).To(Equal(uint64(11)))
				}).Should(Succeed())

				// settle like the startup scan does, which leaves every directory clean
				Expect(env.Tree.WarmupIDCache(root, false, false)).To(Succeed())

				Expect(os.Rename(root+"/original", root+"/moved")).To(Succeed())

				Eventually(func(g Gomega) {
					g.Expect(treeSize(g, subtree+"/moved")).To(Equal(uint64(11)))
				}).Should(Succeed())
				// the moved directory is scanned after the move, which must not reset it
				Consistently(func(g Gomega) {
					g.Expect(treeSize(g, subtree+"/moved")).To(Equal(uint64(11)))
					g.Expect(treeSize(g, subtree)).To(Equal(uint64(11)))
				}, 2*time.Second).Should(Succeed())
			})
		})
	})

	Describe("propagation", func() {
		It("propagates new files in a directory", func() {
			mkdirWatched("/assimilated")
			Expect(os.WriteFile(root+"/assimilated/file.txt", []byte("hello world"), 0600)).To(Succeed())

			Eventually(func(g Gomega) {
				n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
					ResourceId: env.SpaceRootRes,

					Path: subtree + "/assimilated",
				})
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(n).ToNot(BeNil())
				g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_CONTAINER))
				g.Expect(n.ID).ToNot(BeEmpty())
				g.Expect(n.GetTreeSize(env.Ctx)).To(Equal(uint64(11)))
			}).Should(Succeed())

			Expect(os.WriteFile(root+"/assimilated/file2.txt", []byte("hello world"), 0600)).To(Succeed())

			Eventually(func(g Gomega) {
				n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
					ResourceId: env.SpaceRootRes,

					Path: subtree + "/assimilated",
				})
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(n).ToNot(BeNil())
				g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_CONTAINER))
				g.Expect(n.ID).ToNot(BeEmpty())
				g.Expect(n.GetTreeSize(env.Ctx)).To(Equal(uint64(22)))
			}).Should(Succeed())
		})

		It("propagates new files in a directory to the parent", func() {
			Expect(env.Tree.WarmupIDCache(env.Root, false, true)).To(Succeed())
			mkdirWatched("/assimilated")
			Expect(os.WriteFile(root+"/assimilated/file.txt", []byte("hello world"), 0600)).To(Succeed())

			Eventually(func(g Gomega) {
				n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
					ResourceId: env.SpaceRootRes,

					Path: subtree + "/assimilated",
				})
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(n).ToNot(BeNil())
				g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_CONTAINER))
				g.Expect(n.ID).ToNot(BeEmpty())
				g.Expect(n.GetTreeSize(env.Ctx)).To(Equal(uint64(11)))
			}).Should(Succeed())

			Eventually(func(g Gomega) {
				n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
					ResourceId: env.SpaceRootRes,

					Path: subtree,
				})
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(n).ToNot(BeNil())
				g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_CONTAINER))
				g.Expect(n.ID).ToNot(BeEmpty())
				g.Expect(n.GetTreeSize(env.Ctx)).To(Equal(uint64(11)))
			}).Should(Succeed())

			Expect(os.WriteFile(root+"/assimilated/file2.txt", []byte("hello world"), 0600)).To(Succeed())

			Eventually(func(g Gomega) {
				n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
					ResourceId: env.SpaceRootRes,

					Path: subtree + "/assimilated",
				})
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(n).ToNot(BeNil())
				g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_CONTAINER))
				g.Expect(n.ID).ToNot(BeEmpty())
				g.Expect(n.GetTreeSize(env.Ctx)).To(Equal(uint64(22)))
			}).Should(Succeed())

			Eventually(func(g Gomega) {
				n, err := env.Lookup.NodeFromResource(env.Ctx, &provider.Reference{
					ResourceId: env.SpaceRootRes,

					Path: subtree,
				})
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(n).ToNot(BeNil())
				g.Expect(n.Type(env.Ctx)).To(Equal(provider.ResourceType_RESOURCE_TYPE_CONTAINER))
				g.Expect(n.ID).ToNot(BeEmpty())
				g.Expect(n.GetTreeSize(env.Ctx)).To(Equal(uint64(22)))
			}).Should(Succeed())
		})

	})
})
