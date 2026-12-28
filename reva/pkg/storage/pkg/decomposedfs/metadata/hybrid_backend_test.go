package metadata_test

import (
	"context"
	"os"
	"path"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/cache"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/pkg/xattr"
	"github.com/vmihailenco/msgpack/v5"
)

var _ = Describe("HybridBackend", func() {
	var (
		tmpdir string
		n      *testNode

		backend metadata.Backend

		keySmall          = prefixes.GrantUserAcePrefix + "1"
		dataSmall         = []byte("1")
		keySmall2         = prefixes.MetadataPrefix + "2"
		dataSmall2        = []byte("2")
		keyBig            = prefixes.GrantUserAcePrefix + "100"
		dataBig           = []byte("fooooooothosearetoomanybytes")
		nonOffloadingKey  = "user.foo"
		nonOffloadingData = []byte("bar")
	)

	BeforeEach(func() {
		var err error
		tmpdir, err = os.MkdirTemp(os.TempDir(), "HybridBackendTest-")
		Expect(err).ToNot(HaveOccurred())

		offloadLimit := len(prefixes.GrantUserAcePrefix) + 2
		backend = metadata.NewHybridBackend(offloadLimit,
			func(n metadata.MetadataNode) string {
				return n.InternalPath() + ".mpk"
			},
			cache.Config{
				Database: tmpdir,
			})
	})

	JustBeforeEach(func() {
		n = &testNode{
			spaceID: "123",
			id:      "456",
			path:    path.Join(tmpdir, "file"),
		}
		_, err := os.Create(n.InternalPath())
		Expect(err).ToNot(HaveOccurred())
	})

	AfterEach(func() {
		if tmpdir != "" {
			os.RemoveAll(tmpdir)
		}
	})

	Describe("Set", func() {
		It("sets an attribute", func() {
			data := []byte(`bar\`)
			err := backend.Set(context.Background(), n, "user.foo", data)
			Expect(err).ToNot(HaveOccurred())

			readData, err := backend.Get(context.Background(), n, "user.foo")
			Expect(err).ToNot(HaveOccurred())
			Expect(readData).To(Equal(data))
		})

		It("doesn't offload metadata if size is not exceeded", func() {
			err := backend.Set(context.Background(), n, keySmall, dataSmall)
			Expect(err).ToNot(HaveOccurred())

			readData, err := xattr.Get(n.InternalPath(), keySmall)
			Expect(err).ToNot(HaveOccurred())
			Expect(readData).To(Equal(dataSmall))

			messagepackPath := backend.MetadataPath(n)
			_, err = os.Stat(messagepackPath)
			Expect(err).To(HaveOccurred())
		})

		It("offloads metadata if size is exceeded", func() {
			err := backend.Set(context.Background(), n, keyBig, dataBig)
			Expect(err).ToNot(HaveOccurred())

			By("not adding the metadata to the xattrs")
			_, err = xattr.Get(n.InternalPath(), keyBig)
			Expect(err).To(HaveOccurred())

			By("adding the metadata to the messagepack file")
			messagepackPath := backend.MetadataPath(n)
			_, err = os.Stat(messagepackPath)
			Expect(err).ToNot(HaveOccurred())

			msgBytes, err := os.ReadFile(messagepackPath)
			Expect(err).ToNot(HaveOccurred())

			attribs := map[string][]byte{}
			err = msgpack.Unmarshal(msgBytes, &attribs)
			Expect(err).ToNot(HaveOccurred())
			Expect(attribs[keyBig]).To(Equal(dataBig))
		})

		It("offloads when the written attribute is small but the total exceeds the size", func() {
			err := backend.Set(context.Background(), n, keySmall, dataSmall)
			Expect(err).ToNot(HaveOccurred())
			err = backend.Set(context.Background(), n, keySmall2, dataSmall2)
			Expect(err).ToNot(HaveOccurred())

			By("not adding the metadata to the xattrs")
			_, err = xattr.Get(n.InternalPath(), keySmall)
			Expect(err).To(HaveOccurred())
			_, err = xattr.Get(n.InternalPath(), keySmall2)
			Expect(err).To(HaveOccurred())

			By("adding the metadata to the messagepack file")
			messagepackPath := backend.MetadataPath(n)
			_, err = os.Stat(messagepackPath)
			Expect(err).ToNot(HaveOccurred())

			msgBytes, err := os.ReadFile(messagepackPath)
			Expect(err).ToNot(HaveOccurred())

			attribs := map[string][]byte{}
			err = msgpack.Unmarshal(msgBytes, &attribs)
			Expect(err).ToNot(HaveOccurred())
			Expect(attribs[keySmall]).To(Equal(dataSmall))
			Expect(attribs[keySmall2]).To(Equal(dataSmall2))
		})

		It("offloads existing metadata as well when offloading", func() {
			// The first grant will not trigger offloading
			err := backend.Set(context.Background(), n, keySmall, dataSmall)
			Expect(err).ToNot(HaveOccurred())
			messagepackPath := backend.MetadataPath(n)
			_, err = os.Stat(messagepackPath)
			Expect(err).To(HaveOccurred())

			By("triggering offloading")
			err = backend.Set(context.Background(), n, keyBig, dataBig)
			Expect(err).ToNot(HaveOccurred())

			By("Removing all grants from the xattrs")
			_, err = xattr.Get(n.InternalPath(), keySmall)
			Expect(err).To(HaveOccurred())
			_, err = xattr.Get(n.InternalPath(), keyBig)
			Expect(err).To(HaveOccurred())

			By("adding all grants to the messagepack file")
			_, err = os.Stat(messagepackPath)
			Expect(err).ToNot(HaveOccurred())

			msgBytes, err := os.ReadFile(messagepackPath)
			Expect(err).ToNot(HaveOccurred())

			attribs := map[string][]byte{}
			err = msgpack.Unmarshal(msgBytes, &attribs)
			Expect(err).ToNot(HaveOccurred())
			Expect(attribs[keySmall]).To(Equal(dataSmall))
			Expect(attribs[keyBig]).To(Equal(dataBig))
		})

		It("still writes non-offloading metadata to the xattrs, even when offloading", func() {
			err := backend.Set(context.Background(), n, keyBig, dataBig)
			Expect(err).ToNot(HaveOccurred())
			err = backend.Set(context.Background(), n, nonOffloadingKey, nonOffloadingData)
			Expect(err).ToNot(HaveOccurred())

			By("not adding the offloading key to the xattrs")
			_, err = xattr.Get(n.InternalPath(), keyBig)
			Expect(err).To(HaveOccurred())
			By("adding the non-offloading key to the xattrs")
			b, err := xattr.Get(n.InternalPath(), nonOffloadingKey)
			Expect(err).ToNot(HaveOccurred())
			Expect(b).To(Equal(nonOffloadingData))

			By("adding the metadata to the messagepack file")
			messagepackPath := backend.MetadataPath(n)
			_, err = os.Stat(messagepackPath)
			Expect(err).ToNot(HaveOccurred())

			msgBytes, err := os.ReadFile(messagepackPath)
			Expect(err).ToNot(HaveOccurred())

			attribs := map[string][]byte{}
			err = msgpack.Unmarshal(msgBytes, &attribs)
			Expect(err).ToNot(HaveOccurred())
			Expect(attribs[keyBig]).To(Equal(dataBig))

			By("not adding the non-offloading metadata to the messagepack file")
			Expect(attribs[nonOffloadingKey]).To(BeEmpty())
		})

		It("offloads the type of a metadata value with the value", func() {
			valueKey := prefixes.MetadataPrefix + "priority"
			typeKey := prefixes.MetadataTypePrefix + "priority"
			err := backend.Set(context.Background(), n, keyBig, dataBig)
			Expect(err).ToNot(HaveOccurred())
			err = backend.SetMultiple(context.Background(), n, map[string][]byte{
				valueKey: []byte("5"),
				typeKey:  []byte("double"),
			})
			Expect(err).ToNot(HaveOccurred())

			_, err = xattr.Get(n.InternalPath(), typeKey)
			Expect(err).To(HaveOccurred())

			msgBytes, err := os.ReadFile(backend.MetadataPath(n))
			Expect(err).ToNot(HaveOccurred())
			attribs := map[string][]byte{}
			Expect(msgpack.Unmarshal(msgBytes, &attribs)).To(Succeed())
			Expect(attribs[valueKey]).To(Equal([]byte("5")))
			Expect(attribs[typeKey]).To(Equal([]byte("double")))

			Expect(backend.Remove(context.Background(), n, typeKey)).To(Succeed())
			all, err := backend.All(context.Background(), n)
			Expect(err).ToNot(HaveOccurred())
			Expect(all).To(HaveKey(valueKey))
			Expect(all).ToNot(HaveKey(typeKey))
		})
	})

	Describe("Get", func() {
		Context("with unoffloaded grants", func() {
			JustBeforeEach(func() {
				err := backend.Set(context.Background(), n, keySmall, dataSmall)
				Expect(err).ToNot(HaveOccurred())
			})

			It("returns ENOATTR if the requested non-offloading attribute does not exist", func() {
				_, err := backend.Get(context.Background(), n, "user.oc.idonotexist")
				Expect(err).To(HaveOccurred())
				Expect(err.(*xattr.Error).Err).To(Equal(xattr.ENOATTR))
			})

			It("reads the grants", func() {
				readData, err := backend.Get(context.Background(), n, keySmall)
				Expect(err).ToNot(HaveOccurred())
				Expect(readData).To(Equal(dataSmall))
			})
		})

		Context("with offloaded metadata", func() {
			JustBeforeEach(func() {
				err := backend.SetMultiple(context.Background(), n, map[string][]byte{
					keySmall:         dataSmall,
					keyBig:           dataBig,
					nonOffloadingKey: nonOffloadingData,
				})
				Expect(err).ToNot(HaveOccurred())
			})

			It("returns ENOATTR if the requested offloading attribute does not exist", func() {
				_, err := backend.Get(context.Background(), n, "user.oc.md.idonotexist")
				Expect(err).To(HaveOccurred())
				Expect(err.(*xattr.Error).Err).To(Equal(xattr.ENOATTR))
			})

			It("reads offloaded metadata", func() {
				readData, err := backend.Get(context.Background(), n, keySmall)
				Expect(err).ToNot(HaveOccurred())
				Expect(readData).To(Equal(dataSmall))

				readData, err = backend.Get(context.Background(), n, keyBig)
				Expect(err).ToNot(HaveOccurred())
				Expect(readData).To(Equal(dataBig))
			})

			It("reads non-offloaded metadata", func() {
				readData, err := backend.Get(context.Background(), n, nonOffloadingKey)
				Expect(err).ToNot(HaveOccurred())
				Expect(readData).To(Equal(nonOffloadingData))
			})
		})
	})

	Describe("Remove", func() {
		It("removes non-offloaded metadata", func() {
			err := backend.Set(context.Background(), n, nonOffloadingKey, nonOffloadingData)
			Expect(err).ToNot(HaveOccurred())
			readData, err := backend.Get(context.Background(), n, nonOffloadingKey)
			Expect(err).ToNot(HaveOccurred())
			Expect(readData).To(Equal(nonOffloadingData))

			err = backend.Remove(context.Background(), n, nonOffloadingKey)
			Expect(err).ToNot(HaveOccurred())

			_, err = backend.Get(context.Background(), n, nonOffloadingKey)
			Expect(err).To(HaveOccurred())
		})

		It("removes offloaded metadata", func() {
			err := backend.Set(context.Background(), n, keyBig, dataBig)
			Expect(err).ToNot(HaveOccurred())
			readData, err := backend.Get(context.Background(), n, keyBig)
			Expect(err).ToNot(HaveOccurred())
			Expect(readData).To(Equal(dataBig))

			err = backend.Remove(context.Background(), n, keyBig)
			Expect(err).ToNot(HaveOccurred())

			_, err = backend.Get(context.Background(), n, keyBig)
			Expect(err).To(HaveOccurred())
		})

		It("removes non-offloaded metadata in the offloading case", func() {
			err := backend.SetMultiple(context.Background(), n, map[string][]byte{
				keySmall:         dataSmall,
				keyBig:           dataBig,
				nonOffloadingKey: nonOffloadingData,
			})
			Expect(err).ToNot(HaveOccurred())
			readData, err := backend.Get(context.Background(), n, keyBig)
			Expect(err).ToNot(HaveOccurred())
			Expect(readData).To(Equal(dataBig))
			readData, err = backend.Get(context.Background(), n, nonOffloadingKey)
			Expect(err).ToNot(HaveOccurred())
			Expect(readData).To(Equal(nonOffloadingData))

			err = backend.Remove(context.Background(), n, nonOffloadingKey)
			Expect(err).ToNot(HaveOccurred())

			_, err = backend.Get(context.Background(), n, nonOffloadingKey)
			Expect(err).To(HaveOccurred())
		})
	})

	// https://github.com/opencloud-eu/reva/pull/1074#discussion_r4693431860
	Describe("a failed read that refreshes the cache", func() {
		It("drops the cached attributes", func() {
			err := backend.Set(context.Background(), n, nonOffloadingKey, nonOffloadingData)
			Expect(err).ToNot(HaveOccurred())
			Expect(backend.All(context.Background(), n)).To(HaveKeyWithValue(nonOffloadingKey, nonOffloadingData))

			// SetMultiple and Remove refresh the cache with the same read after a change on
			// storage; a removed file makes that read fail
			Expect(os.Remove(n.InternalPath())).To(Succeed())
			n.SetLockHeld(true)
			_, err = backend.Reload(context.Background(), n)
			Expect(err).To(HaveOccurred())

			_, err = backend.All(context.Background(), n)
			Expect(err).To(HaveOccurred())
		})
	})

	Describe("InvalidateCache", func() {
		It("makes the next read see changes made on disk by another process", func() {
			err := backend.Set(context.Background(), n, nonOffloadingKey, []byte("old"))
			Expect(err).ToNot(HaveOccurred())
			_, err = backend.All(context.Background(), n)
			Expect(err).ToNot(HaveOccurred())

			// another process writes the attribute without touching our cache
			Expect(xattr.Set(n.InternalPath(), nonOffloadingKey, []byte("new"))).To(Succeed())
			readData, err := backend.Get(context.Background(), n, nonOffloadingKey)
			Expect(err).ToNot(HaveOccurred())
			Expect(readData).To(Equal([]byte("old")))

			Expect(backend.InvalidateCache(context.Background(), n)).To(Succeed())

			readData, err = backend.Get(context.Background(), n, nonOffloadingKey)
			Expect(err).ToNot(HaveOccurred())
			Expect(readData).To(Equal([]byte("new")))
			attribs, err := backend.All(context.Background(), n)
			Expect(err).ToNot(HaveOccurred())
			Expect(attribs[nonOffloadingKey]).To(Equal([]byte("new")))
		})

		It("does not fail when nothing is cached", func() {
			Expect(backend.InvalidateCache(context.Background(), n)).To(Succeed())
		})
	})

	Describe("Lock", func() {
		It("acquires a lock", func() {
			unlock, err := backend.Lock(n)
			Expect(err).ToNot(HaveOccurred())
			defer func() {
				err = unlock()
				Expect(err).ToNot(HaveOccurred())
			}()

			attribs, err := backend.All(context.Background(), n)
			Expect(err).ToNot(HaveOccurred())
			Expect(attribs).ToNot(BeNil())
		})

		It("is a no-op when the node's lock is already held", func() {
			unlock, err := backend.Lock(n)
			Expect(err).ToNot(HaveOccurred())
			Expect(n.LockHeld()).To(BeTrue())
			defer func() {
				Expect(unlock()).ToNot(HaveOccurred())
			}()

			// Locking the same, already-locked node must not block or deadlock.
			// It returns a no-op unlock that must not release the real lock.
			unlock2, err := backend.Lock(n)
			Expect(err).ToNot(HaveOccurred())
			Expect(unlock2()).ToNot(HaveOccurred())

			// the real lock (and its held state) survives the no-op unlock
			Expect(n.LockHeld()).To(BeTrue())
		})

		It("releases the lock after unlock is called", func() {
			unlock1, err := backend.Lock(n)
			Expect(err).ToNot(HaveOccurred())
			err = unlock1()
			Expect(err).ToNot(HaveOccurred())

			unlock2, err := backend.Lock(n)
			Expect(err).ToNot(HaveOccurred())
			err = unlock2()
			Expect(err).ToNot(HaveOccurred())
		})

		It("does not create the space base directory when the space does not exist", func() {
			missingSpaceRoot := path.Join(tmpdir, "missing-space")
			missing := &testNode{
				spaceID: "123",
				id:      "456",
				path:    path.Join(missingSpaceRoot, "file"),
			}

			_, err := backend.Lock(missing)
			Expect(err).To(HaveOccurred())
			Expect(metadata.IsNotExist(err)).To(BeTrue())

			By("not resurrecting the space base directory")
			_, err = os.Stat(missingSpaceRoot)
			Expect(os.IsNotExist(err)).To(BeTrue())
		})

		It("creates the metadata directories when the space exists", func() {
			existingSpaceRoot := path.Join(tmpdir, "existing-space")
			Expect(os.MkdirAll(existingSpaceRoot, 0700)).To(Succeed())
			existing := &testNode{
				spaceID: "123",
				id:      "456",
				path:    path.Join(existingSpaceRoot, "file"),
			}

			unlock, err := backend.Lock(existing)
			Expect(err).ToNot(HaveOccurred())
			Expect(unlock()).To(Succeed())

			_, err = os.Stat(backend.LockfilePath(existing))
			Expect(err).ToNot(HaveOccurred())
		})
	})

	Describe("with metadata in the legacy xattrs format", func() {
		var (
			legacyMTime = time.Date(2024, 1, 2, 3, 4, 5, 6, time.UTC)
		)

		// Nodes written by the legacy XattrsBackend store every attribute as a
		// plain extended attribute, without a metadata_offloaded marker or a
		// messagepack file.
		JustBeforeEach(func() {
			legacy := map[string][]byte{
				prefixes.SpaceIDAttr:  []byte("123"),
				prefixes.IDAttr:       []byte("456"),
				prefixes.ParentidAttr: []byte("789"),
				prefixes.MTimeAttr:    []byte(legacyMTime.Format(time.RFC3339Nano)),
				keySmall:              dataSmall,
				nonOffloadingKey:      nonOffloadingData,
			}
			for k, v := range legacy {
				Expect(xattr.Set(n.InternalPath(), k, v)).To(Succeed())
			}
			Expect(backend.MetadataPath(n)).ToNot(BeAnExistingFile())
		})

		Describe("Get", func() {
			It("reads legacy attributes", func() {
				readData, err := backend.Get(context.Background(), n, keySmall)
				Expect(err).ToNot(HaveOccurred())
				Expect(readData).To(Equal(dataSmall))

				readData, err = backend.Get(context.Background(), n, nonOffloadingKey)
				Expect(err).ToNot(HaveOccurred())
				Expect(readData).To(Equal(nonOffloadingData))
			})
		})

		Describe("All", func() {
			It("returns all legacy attributes", func() {
				attribs, err := backend.All(context.Background(), n)
				Expect(err).ToNot(HaveOccurred())
				Expect(attribs).To(HaveKeyWithValue(prefixes.SpaceIDAttr, []byte("123")))
				Expect(attribs).To(HaveKeyWithValue(prefixes.IDAttr, []byte("456")))
				Expect(attribs).To(HaveKeyWithValue(keySmall, dataSmall))
				Expect(attribs).To(HaveKeyWithValue(nonOffloadingKey, nonOffloadingData))
			})
		})

		Describe("IdentifyPath", func() {
			It("identifies the node from legacy attributes", func() {
				spaceID, id, parentID, mtime, err := backend.IdentifyPath(context.Background(), n.InternalPath())
				Expect(err).ToNot(HaveOccurred())
				Expect(spaceID).To(Equal("123"))
				Expect(id).To(Equal("456"))
				Expect(parentID).To(Equal("789"))
				Expect(mtime).To(BeTemporally("==", legacyMTime))
			})
		})

		Describe("SetMultiple", func() {
			It("updates legacy attributes in place without offloading", func() {
				newMTime := legacyMTime.Add(time.Hour)
				err := backend.SetMultiple(context.Background(), n, map[string][]byte{
					nonOffloadingKey:   []byte("baz"),
					prefixes.MTimeAttr: []byte(newMTime.Format(time.RFC3339Nano)),
				})
				Expect(err).ToNot(HaveOccurred())

				// still stored as plain xattrs, i.e. in the legacy format
				Expect(xattr.Get(n.InternalPath(), nonOffloadingKey)).To(Equal([]byte("baz")))
				Expect(xattr.Get(n.InternalPath(), keySmall)).To(Equal(dataSmall))
				Expect(backend.MetadataPath(n)).ToNot(BeAnExistingFile())
				_, err = xattr.Get(n.InternalPath(), prefixes.OcPrefix+"metadata_offloaded")
				Expect(err).To(HaveOccurred())

				_, _, _, mtime, err := backend.IdentifyPath(context.Background(), n.InternalPath())
				Expect(err).ToNot(HaveOccurred())
				Expect(mtime).To(BeTemporally("==", newMTime))
			})

			It("offloads legacy grants once the limit is exceeded and keeps the node identifiable", func() {
				err := backend.SetMultiple(context.Background(), n, map[string][]byte{
					keyBig: dataBig,
				})
				Expect(err).ToNot(HaveOccurred())

				By("moving the legacy grant into the messagepack file")
				_, err = xattr.Get(n.InternalPath(), keySmall)
				Expect(err).To(HaveOccurred())
				Expect(xattr.Get(n.InternalPath(), prefixes.OcPrefix+"metadata_offloaded")).To(Equal([]byte("1")))

				msgBytes, err := os.ReadFile(backend.MetadataPath(n))
				Expect(err).ToNot(HaveOccurred())
				attribs := map[string][]byte{}
				err = msgpack.Unmarshal(msgBytes, &attribs)
				Expect(err).ToNot(HaveOccurred())
				Expect(attribs).To(HaveKeyWithValue(keySmall, dataSmall))
				Expect(attribs).To(HaveKeyWithValue(keyBig, dataBig))

				By("keeping legacy grants readable through the backend")
				Expect(backend.Get(context.Background(), n, keySmall)).To(Equal(dataSmall))
				Expect(backend.Get(context.Background(), n, keyBig)).To(Equal(dataBig))

				By("keeping identity attributes as plain xattrs")
				spaceID, id, parentID, _, err := backend.IdentifyPath(context.Background(), n.InternalPath())
				Expect(err).ToNot(HaveOccurred())
				Expect([]string{spaceID, id, parentID}).To(Equal([]string{"123", "456", "789"}))
				Expect(xattr.Get(n.InternalPath(), nonOffloadingKey)).To(Equal(nonOffloadingData))
			})
		})

		Describe("Remove", func() {
			It("removes legacy attributes without offloading", func() {
				Expect(backend.Remove(context.Background(), n, keySmall)).To(Succeed())
				Expect(backend.Remove(context.Background(), n, nonOffloadingKey)).To(Succeed())

				_, err := xattr.Get(n.InternalPath(), keySmall)
				Expect(err).To(HaveOccurred())
				_, err = xattr.Get(n.InternalPath(), nonOffloadingKey)
				Expect(err).To(HaveOccurred())
				_, err = backend.Get(context.Background(), n, keySmall)
				Expect(err).To(HaveOccurred())

				Expect(backend.MetadataPath(n)).ToNot(BeAnExistingFile())
				Expect(xattr.Get(n.InternalPath(), prefixes.IDAttr)).To(Equal([]byte("456")))
			})
		})
	})
})
