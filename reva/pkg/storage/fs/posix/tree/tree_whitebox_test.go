// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/ignore"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/mock"

	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/options"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/tree/mocks"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	decomposedoptions "github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/options"
)

// fakePathLookup is a node.PathLookup that only knows how to answer
// InternalPath. Any other method panics, which keeps the spec honest about
// the code path it exercises.
type fakePathLookup struct {
	node.PathLookup
	internalPath string
}

func (f fakePathLookup) InternalPath(_, _ string) string { return f.internalPath }

var _ = Describe("Tree", func() {
	Describe("ListFolder", func() {
		var (
			ctx        context.Context
			resolver   *mocks.IDResolver
			t          *Tree
			folder     *node.Node
			assimilate bool
			// the error returned by the assimilation seam, configurable per spec
			assimilateErr error
		)

		BeforeEach(func() {
			ctx = context.Background()
			resolver = mocks.NewIDResolver(GinkgoT())

			dir, err := os.MkdirTemp("", "listfolder-*")
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(func() { _ = os.RemoveAll(dir) })
			Expect(os.WriteFile(filepath.Join(dir, "entry.txt"), []byte("data"), 0600)).To(Succeed())

			assimilate = false
			assimilateErr = nil

			logger := zerolog.Nop()
			t = &Tree{
				idResolver: resolver,
				assimilateFunc: func(item scanItem) error {
					assimilate = true
					return assimilateErr
				},
				log: &logger,
				options: &options.Options{
					Options: decomposedoptions.Options{
						Root:                      dir,
						MaxConcurrency:            1,
						PersonalSpacePathTemplate: "users/{{.User.Id.OpaqueId}}",
						GeneralSpacePathTemplate:  "shares/{{.SpaceId}}",
						UploadDirectory:           filepath.Join(dir, "uploads"),
					},
				},
			}
			t.Ignorer = ignore.NewIgnorer(t.options, t.log)
			folder = node.New("spaceid", "nodeid", "parentid", "dir", 0, "",
				provider.ResourceType_RESOURCE_TYPE_CONTAINER, nil, fakePathLookup{internalPath: dir})
		})

		When("IDsForPath returns a non-NotFound error", func() {
			It("returns the error and does not attempt assimilation", func() {
				backendErr := errors.New("id cache backend unavailable")
				resolver.EXPECT().IDsForPath(mock.Anything, mock.Anything).Return("", "", backendErr)

				_, err := t.ListFolder(ctx, folder)

				Expect(err).To(MatchError(backendErr))
				Expect(assimilate).To(BeFalse(), "must not assimilate for a non-NotFound error")
			})
		})

		When("IDsForPath returns a NotFound error", func() {
			It("routes the entry to assimilation and does not fail", func() {
				resolver.EXPECT().IDsForPath(mock.Anything, mock.Anything).
					Return("", "", errtypes.NotFound("path not found in cache"))
				// make assimilation fail so the entry is skipped; a NotFound from
				// IDsForPath must still not surface as a ListFolder error.
				assimilateErr = errors.New("assimilation failed")

				nodes, err := t.ListFolder(ctx, folder)

				Expect(err).ToNot(HaveOccurred())
				Expect(nodes).To(BeEmpty())
				Expect(assimilate).To(BeTrue(), "a NotFound error must route to assimilation")
			})
		})
	})
})

var _ = Describe("Tree.WaitUntilWatching", func() {
	var t *Tree

	BeforeEach(func() {
		t = &Tree{watcherDone: make(chan struct{}), watching: make(chan struct{})}
	})

	It("returns nil without a watcher", func() {
		Expect((&Tree{}).WaitUntilWatching(context.Background())).To(Succeed())
	})

	It("returns nil once the watcher is watching", func() {
		go close(t.watching)
		Expect(t.WaitUntilWatching(context.Background())).To(Succeed())
	})

	It("returns nil if the watcher was watching before it stopped", func() {
		close(t.watching)
		close(t.watcherDone)
		for range 100 {
			Expect(t.WaitUntilWatching(context.Background())).To(Succeed())
		}
	})

	It("fails if the watcher stops before it is watching", func() {
		go close(t.watcherDone)
		Expect(t.WaitUntilWatching(context.Background())).To(MatchError(ContainSubstring("stopped before it was watching")))
	})

	It("fails when ctx is done", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		Expect(t.WaitUntilWatching(ctx)).To(MatchError(context.Canceled))
	})
})
