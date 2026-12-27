// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package decomposedfs_test

import (
	"bytes"
	"io"
	"path/filepath"
	"time"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/gofrs/flock"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/mock"

	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/movetx"
	helpers "github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/testhelpers"
)

var _ = Describe("CommitUpload with a synchronous revision cleanup", func() {
	var env *helpers.DecomposedTestEnv

	BeforeEach(func() {
		var err error
		env, err = helpers.NewTestEnv(map[string]interface{}{
			"revisions_cleanup_strategy": "10",
			"revisions_cleanup_async":    false,
		})
		Expect(err).ToNot(HaveOccurred())
		env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything).Return(&provider.ResourcePermissions{
			InitiateFileUpload: true,
			Stat:               true,
			ListFileVersions:   true,
		}, nil)
	})

	AfterEach(func() {
		env.Cleanup()
	})

	It("does not wait for a move that waits for the space", func() {
		ref := &provider.Reference{ResourceId: env.SpaceRootRes, Path: "/dir1/file.txt"}
		body := []byte("staged upload")
		_, err := env.Fs.TouchFile(env.Ctx, ref, false, "")
		Expect(err).ToNot(HaveOccurred())
		for _, s := range []struct {
			id      string
			existed bool
		}{{"session-a", false}, {"session-b", true}} {
			_, err := env.Fs.PrepareUpload(env.Ctx, ref, s.id, storage.UploadInfo{NodeExisted: s.existed, Size: int64(len(body))})
			Expect(err).ToNot(HaveOccurred())
		}

		lockDir := filepath.Join(env.Root, "locks", "spaces")
		spaceID := env.SpaceRootRes.GetSpaceId()
		mover := make(chan error, 1)
		env.Blobstore.On("UploadFromReader", mock.Anything, mock.Anything, int64(len(body))).Run(func(mock.Arguments) {
			go func() {
				unlock, err := movetx.NewSpaceLocks(lockDir, 5*time.Second).Lock([]string{spaceID}, nil)
				if err == nil {
					_ = unlock()
				}
				mover <- err
			}()
			gate := flock.New(filepath.Join(lockDir, spaceID+".gate"))
			Eventually(func() bool {
				ok, _ := gate.TryLock()
				if ok {
					_ = gate.Unlock()
				}
				return ok
			}).Should(BeFalse(), "the mover does not wait for the space")
		}).Return(nil).Once()

		start := time.Now()
		Expect(env.Fs.CommitUpload(env.Ctx, ref, "session-a", storage.UploadSource{
			Body:   io.NopCloser(bytes.NewReader(body)),
			Length: int64(len(body)),
		})).To(Succeed())
		Expect(time.Since(start)).To(BeNumerically("<", 3*time.Second))
		Eventually(mover).Should(Receive(BeNil()))
	})
})
