// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/gofrs/flock"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	tusd "github.com/tus/tusd/v2/pkg/handler"
	"github.com/tus/tusd/v2/pkg/memorylocker"

	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
)

// capturingFS keeps the bytes handed to CommitUpload.
type capturingFS struct {
	*fakeFS

	mu        sync.Mutex
	committed []byte
}

func (f *capturingFS) CommitUpload(ctx context.Context, ref *provider.Reference, uploadID string, source storage.UploadSource) error {
	data, err := io.ReadAll(source.Body)
	_ = source.Body.Close()
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.committed = data
	f.mu.Unlock()
	return f.fakeFS.CommitUpload(ctx, ref, uploadID, source)
}

func (f *capturingFS) committedBytes() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.committed
}

var _ = Describe("concurrent requests for one upload", func() {
	var (
		ctx   context.Context
		store *FileStore
		fs    *capturingFS
		c     *coordinator
	)

	// emptySession primes a session the way InitiateUpload leaves one, no bytes staged yet.
	emptySession := func(size int64) Session {
		session := stagedSession(ctx, store, false)
		Expect(os.Truncate(session.BinPath(), 0)).To(Succeed())
		session.SetSize(size)
		Expect(session.Persist(ctx)).To(Succeed())
		return session
	}

	BeforeEach(func() {
		ctx = ctxpkg.ContextSetUser(context.Background(), &userpb.User{
			Id: &userpb.UserId{OpaqueId: "alice", Idp: "idp.example.com"},
		})
		store = NewFileStore(filepath.Join(GinkgoT().TempDir(), "uploads"), TokenOptions{}, nopLog())
		Expect(store.Setup()).To(Succeed())

		fs = &capturingFS{fakeFS: &fakeFS{
			touched: &provider.ResourceId{StorageId: mountID, SpaceId: spaceID, OpaqueId: nodeID},
			md: &provider.ResourceInfo{
				Id:   &provider.ResourceId{StorageId: mountID, SpaceId: spaceID, OpaqueId: nodeID},
				Etag: "etag-after-commit",
			},
		}}
		c = NewCoordinator(fs, store, "", nil)
	})

	Describe("the store interface", func() {
		It("registers a locker", func() {
			composer := tusd.NewStoreComposer()

			c.UseIn(composer)

			Expect(composer.UsesLocker).To(BeTrue())
		})

		It("keeps a locker that is already registered", func() {
			composer := tusd.NewStoreComposer()
			locker := memorylocker.New()
			locker.UseIn(composer)

			c.UseIn(composer)

			Expect(composer.Locker).To(BeIdenticalTo(tusd.Locker(locker)))
		})
	})

	Describe("writing a chunk", func() {
		It("refuses an offset the staged file has moved past", func() {
			session := emptySession(10)

			n, err := session.WriteChunk(ctx, 0, strings.NewReader("01234"))
			Expect(err).ToNot(HaveOccurred())
			Expect(n).To(Equal(int64(5)))

			// a second request that still believes the upload is at offset 0 must not append
			n, err = session.WriteChunk(ctx, 0, strings.NewReader("01234"))
			Expect(err).To(MatchError(tusd.ErrMismatchOffset))
			Expect(n).To(BeZero())
			Expect(os.ReadFile(session.BinPath())).To(Equal([]byte("01234")))

			// resuming from the actual offset still works
			n, err = session.WriteChunk(ctx, 5, strings.NewReader("56789"))
			Expect(err).ToNot(HaveOccurred())
			Expect(n).To(Equal(int64(5)))
			Expect(os.ReadFile(session.BinPath())).To(Equal([]byte("0123456789")))
		})

		// another process handling a request for the same upload holds the file lock
		It("refuses to write while another request holds the file lock", func() {
			session := emptySession(10)
			other := flock.New(session.BinPath())
			locked, err := other.TryLock()
			Expect(err).ToNot(HaveOccurred())
			Expect(locked).To(BeTrue())

			n, err := session.WriteChunk(ctx, 0, strings.NewReader("01234"))
			Expect(err).To(MatchError(tusd.ErrFileLocked))
			Expect(n).To(BeZero())
			Expect(os.ReadFile(session.BinPath())).To(BeEmpty())

			Expect(other.Unlock()).To(Succeed())
			n, err = session.WriteChunk(ctx, 0, strings.NewReader("01234"))
			Expect(err).ToNot(HaveOccurred())
			Expect(n).To(Equal(int64(5)))
		})

		It("releases the file lock when the chunk is written", func() {
			session := emptySession(10)

			_, err := session.WriteChunk(ctx, 0, strings.NewReader("01234"))
			Expect(err).ToNot(HaveOccurred())

			other := flock.New(session.BinPath())
			locked, err := other.TryLock()
			Expect(err).ToNot(HaveOccurred())
			Expect(locked).To(BeTrue())
			Expect(other.Unlock()).To(Succeed())
		})
	})

	Describe("finishing an upload", func() {
		It("discards an upload whose staged file does not have the declared size", func() {
			session := emptySession(10)
			Expect(os.WriteFile(session.BinPath(), []byte("0123456789abcde"), 0600)).To(Succeed())

			err := (&tusAdapter{session: session, coord: c}).FinishUpload(ctx)

			var tusErr tusd.Error
			Expect(errors.As(err, &tusErr)).To(BeTrue(), "expected a tusd error, got %v", err)
			Expect(tusErr.ErrorCode).To(Equal("ERR_CHECKSUM_MISMATCH"))
			Expect(err.Error()).To(ContainSubstring("15 bytes instead of 10"))
			Expect(fs.calls).To(BeEmpty())
			Expect(session.BinPath()).ToNot(BeAnExistingFile())
			_, err = store.Get(ctx, session.ID())
			Expect(err).To(HaveOccurred())
		})
	})

	Describe("over HTTP", func() {
		const (
			size = 64 * 1024
			half = 16 * 1024
		)

		var (
			srv *httptest.Server
			src []byte
			url string
			bin string
		)

		tryPatch := func(offset int64, body io.Reader, length int64) (*http.Response, error) {
			req, err := http.NewRequest(http.MethodPatch, url, body)
			if err != nil {
				return nil, err
			}
			req.ContentLength = length
			req.Header.Set("Tus-Resumable", "1.0.0")
			req.Header.Set("Content-Type", "application/offset+octet-stream")
			req.Header.Set("Upload-Offset", strconv.FormatInt(offset, 10))
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				return nil, err
			}
			_ = res.Body.Close()
			return res, nil
		}

		patch := func(offset int64, body io.Reader, length int64) int {
			res, err := tryPatch(offset, body, length)
			Expect(err).ToNot(HaveOccurred())
			return res.StatusCode
		}

		head := func() int64 {
			req, err := http.NewRequest(http.MethodHead, url, nil)
			Expect(err).ToNot(HaveOccurred())
			req.Header.Set("Tus-Resumable", "1.0.0")
			res, err := http.DefaultClient.Do(req)
			Expect(err).ToNot(HaveOccurred())
			_ = res.Body.Close()
			Expect(res.StatusCode).To(Equal(http.StatusOK))
			offset, err := strconv.ParseInt(res.Header.Get("Upload-Offset"), 10, 64)
			Expect(err).ToNot(HaveOccurred())
			return offset
		}

		stagedSize := func() int64 {
			fi, err := os.Stat(bin)
			if err != nil {
				return -1
			}
			return fi.Size()
		}

		BeforeEach(func() {
			composer := tusd.NewStoreComposer()
			c.UseIn(composer)
			h, err := tusd.NewHandler(tusd.Config{BasePath: "/files/", StoreComposer: composer})
			Expect(err).ToNot(HaveOccurred())
			srv = httptest.NewServer(http.StripPrefix("/files", h))
			DeferCleanup(srv.Close)

			src = make([]byte, size)
			_, err = rand.Read(src)
			Expect(err).ToNot(HaveOccurred())

			session := emptySession(size)
			url = srv.URL + "/files/" + session.ID()
			bin = session.BinPath()
		})

		It("rejects both initial and resumed PATCH requests for a deferred PUT", func() {
			session := emptySession(-1)
			session.SetSizeIsDeferred(true)
			Expect(session.Persist(ctx)).To(Succeed())
			url = srv.URL + "/files/" + session.ID()
			bin = session.BinPath()

			Expect(patch(0, bytes.NewReader(src[:half]), half)).To(Equal(http.StatusNotFound))
			Expect(stagedSize()).To(BeZero())
			_, err := session.WriteChunk(ctx, 0, bytes.NewReader(src[:half]))
			Expect(err).NotTo(HaveOccurred())
			Expect(patch(half, bytes.NewReader(src[half:]), size-half)).To(Equal(http.StatusNotFound))
			Expect(stagedSize()).To(Equal(int64(half)))
		})

		It("resumes from the offset HEAD returns", func() {
			Expect(patch(0, bytes.NewReader(src[:half]), half)).To(Equal(http.StatusNoContent))
			offset := head()
			Expect(offset).To(Equal(int64(half)))
			Expect(patch(offset, bytes.NewReader(src[offset:]), size-offset)).To(Equal(http.StatusNoContent))

			Expect(fs.committedBytes()).To(Equal(src))
		})

		It("does not interleave bytes when a retry overlaps a stalled PATCH", func() {
			// The first PATCH sends part of its body and then stalls, as if a proxy or a
			// slow network were holding it open.
			pr, pw := io.Pipe()
			firstDone := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				// the client sees this request fail, its body is cut short below
				_, _ = tryPatch(0, pr, size)
				close(firstDone)
			}()
			_, err := pw.Write(src[:half])
			Expect(err).ToNot(HaveOccurred())
			Eventually(stagedSize).Should(Equal(int64(half)))

			// The client times out and retries: HEAD, then PATCH from the returned offset.
			offset := head()
			Expect(offset).To(Equal(int64(half)))
			Expect(patch(offset, bytes.NewReader(src[offset:2*half]), half)).To(Equal(http.StatusNoContent))

			// The stalled first request wakes up and keeps sending its body.
			go func() { _, _ = pw.Write(src[half : 2*half]) }()
			time.Sleep(200 * time.Millisecond)
			_ = pw.CloseWithError(io.ErrUnexpectedEOF)
			Eventually(firstDone, 10*time.Second).Should(BeClosed())
			_ = pr.Close()

			// Whatever was staged must be an exact prefix of the source.
			staged, err := os.ReadFile(bin)
			Expect(err).ToNot(HaveOccurred())
			Expect(len(staged)).To(BeNumerically("<=", size))
			Expect(bytes.Equal(staged, src[:len(staged)])).To(BeTrue(), "the staged file holds %d bytes that are not a prefix of the source", len(staged))

			// Completing the upload from the server's offset yields the source byte for byte.
			offset = head()
			Expect(patch(offset, bytes.NewReader(src[offset:]), size-offset)).To(Equal(http.StatusNoContent))
			Expect(fs.committedBytes()).To(Equal(src))
		})
	})
})
