// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package decomposedfs_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/events/stream"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	helpers "github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/testhelpers"
	uploadcoordinator "github.com/opencloud-eu/opencloud/reva/pkg/upload"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/mock"
)

// pathBlobstore keeps blobs in memory. Like the S3 blobstore it opens the staged file by its
// path when the write starts, so the write fails when the file is gone by then.
type pathBlobstore struct {
	mu      sync.Mutex
	blobs   map[string][]byte
	uploads map[string]int
	delay   time.Duration
	// move takes the staged file away like the local blobstore, which renames it into place
	move bool
	// block, when set, holds every write until it is closed, started tells that one is waiting
	block   chan struct{}
	started chan struct{}
	// vanish removes the staged file right before the blobstore opens it
	vanish bool
}

func (b *pathBlobstore) upload(n *node.Node, source, _ string) error {
	if b.block != nil {
		b.started <- struct{}{}
		<-b.block
	}
	if b.vanish {
		if err := os.Remove(source); err != nil {
			return err
		}
	}
	f, err := os.Open(source)
	if err != nil {
		return err
	}
	defer f.Close()
	time.Sleep(b.delay)
	data, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	if b.move {
		if err := os.Remove(source); err != nil {
			return err
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.blobs[n.BlobID] = data
	b.uploads[n.BlobID]++
	return nil
}

func (b *pathBlobstore) delete(n *node.Node) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.blobs, n.BlobID)
	return nil
}

func (b *pathBlobstore) has(blobID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.blobs[blobID]
	return ok
}

func (b *pathBlobstore) writes(blobID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.uploads[blobID]
}

// staleStore returns the same session every time, like for an event whose session was loaded
// before another consumer finished the upload and removed it.
type staleStore struct {
	uploadcoordinator.SessionStore
	mu      sync.Mutex
	session uploadcoordinator.Session
}

func (s *staleStore) Get(ctx context.Context, id string) (uploadcoordinator.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.session == nil {
		session, err := s.SessionStore.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		s.session = session
	}
	return s.session, nil
}

// PostprocessingFinished can be delivered more than once, and several consumers can work on
// the same upload at the same time.
var _ = Describe("Repeated commits of an upload", func() {
	var (
		env *helpers.DecomposedTestEnv
		bs  *pathBlobstore
	)

	BeforeEach(func() {
		var err error
		env, err = helpers.NewTestEnv(nil)
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(env.Cleanup)
		env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything).
			Return(&provider.ResourcePermissions{
				InitiateFileUpload: true,
				Stat:               true,
				GetQuota:           true,
				ListContainer:      true,
				ListFileVersions:   true,
			}, nil)

		bs = &pathBlobstore{blobs: map[string][]byte{}, uploads: map[string]int{}}
		env.Blobstore.EXPECT().Upload(mock.Anything, mock.Anything, mock.Anything).RunAndReturn(bs.upload).Maybe()
		env.Blobstore.EXPECT().Delete(mock.Anything).RunAndReturn(bs.delete).Maybe()
	})

	Context("one after the other", func() {
		var (
			ref    *provider.Reference
			staged string
		)

		commit := func(sessionID string) error {
			// the coordinator opened the file before the driver took the node lock
			return env.Fs.CommitUpload(env.Ctx, ref, sessionID, storage.UploadSource{
				Body:   io.NopCloser(bytes.NewReader([]byte("content"))),
				Path:   staged,
				Length: 7,
			})
		}
		stage := func() {
			Expect(os.WriteFile(staged, []byte("content"), 0600)).To(Succeed())
		}

		BeforeEach(func() {
			ref = &provider.Reference{ResourceId: env.SpaceRootRes, Path: "/dir1/repeated.txt"}
			staged = filepath.Join(env.Root, "staged")
			_, err := env.Fs.TouchFile(env.Ctx, ref, false, "")
			Expect(err).ToNot(HaveOccurred())
			_, err = env.Fs.PrepareUpload(env.Ctx, ref, "session-1", storage.UploadInfo{Size: 7})
			Expect(err).ToNot(HaveOccurred())
			stage()
			Expect(commit("session-1")).To(Succeed())
			Expect(bs.has("session-1")).To(BeTrue())
		})

		It("keeps the blob when the first commit is completely done", func() {
			Expect(env.Fs.MarkProcessing(env.Ctx, ref, false, "session-1")).To(Succeed())
			Expect(os.Remove(staged)).To(Succeed())

			Expect(commit("session-1")).To(Succeed())
			Expect(bs.has("session-1")).To(BeTrue())
		})

		It("keeps the blob when the caller did not remove the processing mark yet", func() {
			// the lock is free between CommitUpload and MarkProcessing
			Expect(os.Remove(staged)).To(Succeed())

			Expect(commit("session-1")).To(Succeed())
			Expect(bs.has("session-1")).To(BeTrue())
		})

		It("keeps the version when a repeated event rolls back the finished upload", func() {
			Expect(env.Fs.MarkProcessing(env.Ctx, ref, false, "session-1")).To(Succeed())
			_, err := env.Fs.PrepareUpload(env.Ctx, ref, "session-2", storage.UploadInfo{NodeExisted: true, Size: 7})
			Expect(err).ToNot(HaveOccurred())

			n, err := env.Lookup.NodeFromResource(env.Ctx, ref)
			Expect(err).ToNot(HaveOccurred())
			before, err := filepath.Glob(env.Lookup.VersionPath(n.SpaceID, n.ID, "*"))
			Expect(err).ToNot(HaveOccurred())
			Expect(before).ToNot(BeEmpty())

			Expect(env.Fs.RollbackUpload(env.Ctx, ref, "session-1", storage.RollbackInfo{NodeExisted: true})).To(Succeed())
			after, err := filepath.Glob(env.Lookup.VersionPath(n.SpaceID, n.ID, "*"))
			Expect(err).ToNot(HaveOccurred())
			Expect(after).To(ContainElements(before))
		})

		It("keeps the blob when the upload is a version by now", func() {
			Expect(env.Fs.MarkProcessing(env.Ctx, ref, false, "session-1")).To(Succeed())
			_, err := env.Fs.PrepareUpload(env.Ctx, ref, "session-2", storage.UploadInfo{NodeExisted: true, Size: 7})
			Expect(err).ToNot(HaveOccurred())
			stage()
			Expect(commit("session-2")).To(Succeed())
			Expect(env.Fs.MarkProcessing(env.Ctx, ref, false, "session-2")).To(Succeed())
			Expect(os.Remove(staged)).To(Succeed())

			Expect(commit("session-1")).To(Succeed())
			Expect(bs.has("session-1")).To(BeTrue())
			Expect(bs.has("session-2")).To(BeTrue())
		})
	})

	Context("when the processing mark of a committed upload could not be removed", func() {
		It("keeps the blob although the staged file is gone", func() {
			ref := &provider.Reference{ResourceId: env.SpaceRootRes, Path: "/dir1/marked.txt"}
			staged := filepath.Join(env.Root, "staged")
			source := storage.UploadSource{Path: staged, Length: 7}
			_, err := env.Fs.TouchFile(env.Ctx, ref, false, "")
			Expect(err).ToNot(HaveOccurred())
			_, err = env.Fs.PrepareUpload(env.Ctx, ref, "session-1", storage.UploadInfo{Size: 7})
			Expect(err).ToNot(HaveOccurred())
			Expect(os.WriteFile(staged, []byte("content"), 0600)).To(Succeed())
			bs.move = true
			Expect(env.Fs.CommitUpload(env.Ctx, ref, "session-1", source)).To(Succeed())
			// the state a failed removal leaves behind
			Expect(env.Fs.MarkProcessing(env.Ctx, ref, true, "session-1")).To(Succeed())

			Expect(env.Fs.CommitUpload(env.Ctx, ref, "session-1", source)).ToNot(Succeed())
			Expect(bs.has("session-1")).To(BeTrue())

			// the caller tries to remove the mark again, then a retry of the commit is fine
			Expect(env.Fs.MarkProcessing(env.Ctx, ref, false, "session-1")).To(Succeed())
			Expect(env.Fs.CommitUpload(env.Ctx, ref, "session-1", source)).To(Succeed())
			Expect(bs.has("session-1")).To(BeTrue())
		})
	})

	Context("when a newer upload took over the node", func() {
		var (
			ref    *provider.Reference
			staged string
			source storage.UploadSource
		)

		revisions := func() []string {
			n, err := env.Lookup.NodeFromResource(env.Ctx, ref)
			Expect(err).ToNot(HaveOccurred())
			paths, err := filepath.Glob(env.Lookup.VersionPath(n.SpaceID, n.ID, "*.mpk"))
			Expect(err).ToNot(HaveOccurred())
			return paths
		}
		stage := func() {
			Expect(os.WriteFile(staged, []byte("content"), 0600)).To(Succeed())
		}

		BeforeEach(func() {
			ref = &provider.Reference{ResourceId: env.SpaceRootRes, Path: "/dir1/superseded.txt"}
			staged = filepath.Join(env.Root, "staged")
			source = storage.UploadSource{Path: staged, Length: 7}
			_, err := env.Fs.TouchFile(env.Ctx, ref, false, "")
			Expect(err).ToNot(HaveOccurred())
			stage()
			for i, id := range []string{"session-0", "session-a", "session-b"} {
				_, err = env.Fs.PrepareUpload(env.Ctx, ref, id, storage.UploadInfo{NodeExisted: i > 0, Size: 7})
				Expect(err).ToNot(HaveOccurred())
				if id != "session-a" {
					Expect(env.Fs.CommitUpload(env.Ctx, ref, id, source)).To(Succeed())
				}
			}
			Expect(revisions()).To(HaveLen(2))
		})

		It("drops the revision of a pending upload that is rolled back after the newer one was committed", func() {
			Expect(env.Fs.RollbackUpload(env.Ctx, ref, "session-a", storage.RollbackInfo{NodeExisted: true})).To(Succeed())

			Expect(revisions()).To(HaveLen(1))
			n, err := env.Lookup.NodeFromResource(env.Ctx, ref)
			Expect(err).ToNot(HaveOccurred())
			Expect(n.BlobID).To(Equal("session-b"))
			Expect(bs.has("session-b")).To(BeTrue())
		})

		It("keeps the blob of a version whose mark was left behind when the staged file vanishes during a repeated commit", func() {
			Expect(env.Fs.CommitUpload(env.Ctx, ref, "session-a", source)).To(Succeed())
			Expect(bs.has("session-a")).To(BeTrue())
			// the state a failed removal of the mark leaves behind
			marked := 0
			for _, p := range revisions() {
				n, err := env.Lookup.NodeFromResource(env.Ctx, ref)
				Expect(err).ToNot(HaveOccurred())
				key := strings.TrimSuffix(strings.TrimPrefix(p, env.Lookup.VersionPath(n.SpaceID, n.ID, "")), ".mpk")
				revision := node.NewBaseNode(n.SpaceID, n.ID+node.RevisionIDDelimiter+key, env.Lookup)
				blobID, err := env.Lookup.MetadataBackend().Get(env.Ctx, revision, prefixes.BlobIDAttr)
				Expect(err).ToNot(HaveOccurred())
				if string(blobID) == "session-a" {
					Expect(env.Lookup.MetadataBackend().Set(env.Ctx, revision, prefixes.StatusPrefix, []byte(node.ProcessingStatus+"session-a"))).To(Succeed())
					marked++
				}
			}
			Expect(marked).To(Equal(1))

			bs.vanish = true
			Expect(env.Fs.CommitUpload(env.Ctx, ref, "session-a", source)).ToNot(Succeed())
			Expect(bs.has("session-a")).To(BeTrue())
		})
	})

	DescribeTable("keeps an upload that is rolled back while its commit is running", func(overwrite bool) {
		ref := &provider.Reference{ResourceId: env.SpaceRootRes, Path: "/dir1/raced.txt"}
		staged := filepath.Join(env.Root, "staged")
		source := storage.UploadSource{Path: staged, Length: 7}
		Expect(os.WriteFile(staged, []byte("content"), 0600)).To(Succeed())
		_, err := env.Fs.TouchFile(env.Ctx, ref, false, "")
		Expect(err).ToNot(HaveOccurred())
		if overwrite {
			_, err = env.Fs.PrepareUpload(env.Ctx, ref, "session-old", storage.UploadInfo{Size: 7})
			Expect(err).ToNot(HaveOccurred())
			Expect(env.Fs.CommitUpload(env.Ctx, ref, "session-old", source)).To(Succeed())
		}
		_, err = env.Fs.PrepareUpload(env.Ctx, ref, "session-new", storage.UploadInfo{NodeExisted: overwrite, Size: 7})
		Expect(err).ToNot(HaveOccurred())

		bs.block, bs.started = make(chan struct{}), make(chan struct{}, 1)
		committed, rolledBack := make(chan error, 1), make(chan error, 1)
		go func() { committed <- env.Fs.CommitUpload(env.Ctx, ref, "session-new", source) }()
		Eventually(bs.started).Should(Receive())
		go func() {
			rolledBack <- env.Fs.RollbackUpload(env.Ctx, ref, "session-new", storage.RollbackInfo{NodeExisted: overwrite, SizeDiff: 7})
		}()
		// the rollback waits for the lock of the commit
		Consistently(rolledBack, "300ms").ShouldNot(Receive())
		close(bs.block)
		Eventually(committed).Should(Receive(BeNil()))
		Eventually(rolledBack).Should(Receive(BeNil()))

		n, err := env.Lookup.NodeFromResource(env.Ctx, ref)
		Expect(err).ToNot(HaveOccurred())
		Expect(n.Exists).To(BeTrue())
		Expect(n.BlobID).To(Equal("session-new"))
		Expect(bs.has("session-new")).To(BeTrue())
	},
		Entry("a new file", false),
		Entry("an overwritten file", true),
	)

	It("doesn't report a committed upload as failed when a repeated event finds no staged file", func() {
		pub, con := make(chan interface{}), make(chan interface{})
		received, ready := make(chan struct{}, 1), make(chan events.UploadReady, 2)
		go func() {
			for ev := range pub {
				switch e := ev.(type) {
				case events.BytesReceived:
					received <- struct{}{}
				case events.UploadReady:
					ready <- e
				}
			}
		}()

		fileStore := uploadcoordinator.NewFileStore(filepath.Join(env.Root, "uploads"), uploadcoordinator.TokenOptions{
			DownloadEndpoint:     "http://localhost/data",
			TransferSharedSecret: "transfer-secret",
			TransferExpires:      60,
		}, &zerolog.Logger{})
		Expect(fileStore.Setup()).To(Succeed())
		coordinator := uploadcoordinator.NewCoordinator(env.Fs, &staleStore{SessionStore: fileStore}, "", stream.Chan{pub, con})
		Expect(coordinator.StartPostprocessing(stream.Chan{pub, con}, uploadcoordinator.AsyncConf{
			ConsumerGroup: "dcfs", NumConsumers: 1, CommitMaxRetries: 1, CommitRetryBackoff: 10 * time.Millisecond,
		})).To(Succeed())

		ref := &provider.Reference{ResourceId: env.SpaceRootRes, Path: "/dir1/stale.txt"}
		res, err := coordinator.InitiateUpload(env.Ctx, ref, 7, map[string]string{})
		Expect(err).ToNot(HaveOccurred())
		_, err = coordinator.Upload(env.Ctx, uploadcoordinator.Request{
			Ref:    &provider.Reference{Path: "/" + res["simple"]},
			Body:   io.NopCloser(bytes.NewReader([]byte("content"))),
			Length: 7,
		}, nil)
		Expect(err).ToNot(HaveOccurred())
		Eventually(received).Should(Receive())

		for range 2 {
			con <- events.PostprocessingFinished{UploadID: res["simple"], Outcome: events.PPOutcomeContinue}
			var ev events.UploadReady
			Eventually(ready).Should(Receive(&ev))
			Expect(ev.Failed).To(BeFalse())
		}
		Expect(bs.has(res["simple"])).To(BeTrue())
	})

	DescribeTable("keeps all blobs with several consumers and repeated events", func(move bool) {
		bs.move = move
		const (
			numUploads   = 40
			numConsumers = 8
			deliveries   = 4
		)
		bs.delay = 20 * time.Millisecond

		pub, con := make(chan interface{}), make(chan interface{})
		failed := 0
		received := make(chan struct{}, numUploads)
		var mu sync.Mutex
		go func() {
			for ev := range pub {
				switch e := ev.(type) {
				case events.BytesReceived:
					received <- struct{}{}
				case events.UploadReady:
					mu.Lock()
					if e.Failed {
						failed++
					}
					mu.Unlock()
				}
			}
		}()

		sessionStore := uploadcoordinator.NewFileStore(filepath.Join(env.Root, "uploads"), uploadcoordinator.TokenOptions{
			DownloadEndpoint:     "http://localhost/data",
			TransferSharedSecret: "transfer-secret",
			TransferExpires:      60,
		}, &zerolog.Logger{})
		Expect(sessionStore.Setup()).To(Succeed())
		coordinator := uploadcoordinator.NewCoordinator(env.Fs, sessionStore, "", stream.Chan{pub, con})
		Expect(coordinator.StartPostprocessing(stream.Chan{pub, con}, uploadcoordinator.AsyncConf{
			ConsumerGroup: "dcfs", NumConsumers: numConsumers, CommitMaxRetries: 1, CommitRetryBackoff: 10 * time.Millisecond,
		})).To(Succeed())

		ids := []string{}
		for i := range numUploads {
			ref := &provider.Reference{ResourceId: env.SpaceRootRes, Path: fmt.Sprintf("/dir1/file-%d.txt", i)}
			res, err := coordinator.InitiateUpload(env.Ctx, ref, 7, map[string]string{})
			Expect(err).ToNot(HaveOccurred())
			_, err = coordinator.Upload(env.Ctx, uploadcoordinator.Request{
				Ref:    &provider.Reference{Path: "/" + res["simple"]},
				Body:   io.NopCloser(bytes.NewReader([]byte("content"))),
				Length: 7,
			}, nil)
			Expect(err).ToNot(HaveOccurred())
			Eventually(received).Should(Receive())
			ids = append(ids, res["simple"])
		}

		for _, id := range ids {
			for range deliveries {
				con <- events.PostprocessingFinished{UploadID: id, Outcome: events.PPOutcomeContinue}
			}
		}
		// an event is handed over when a consumer is free, so this waits for the last ones
		for range numConsumers {
			con <- events.PostprocessingFinished{UploadID: "unknown", Outcome: events.PPOutcomeContinue}
		}
		time.Sleep(time.Second)

		lost, repeated := 0, 0
		for _, id := range ids {
			if !bs.has(id) {
				lost++
			}
			if bs.writes(id) > 1 {
				repeated++
			}
		}
		mu.Lock()
		defer mu.Unlock()
		Expect(lost).To(BeZero(), "uploads without a blob")
		Expect(repeated).To(BeZero(), "uploads with a blob that was written more than once")
		Expect(failed).To(BeZero(), "uploads reported as failed")
	},
		Entry("when the blobstore copies the staged file (S3)", false),
		Entry("when the blobstore moves the staged file (local)", true),
	)
})
