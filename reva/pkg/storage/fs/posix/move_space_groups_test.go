// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package posix_test

import (
	"context"
	"os"
	"path/filepath"
	"syscall"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	ruser "github.com/opencloud-eu/opencloud/reva/pkg/ctx"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Moves in posix with space groups", func() {
	const personalGID, projectGID = 4241, 4242

	var (
		e                 *moveEnv
		personal, project *provider.ResourceId
	)

	at := func(root *provider.ResourceId, p string) *provider.Reference {
		return &provider.Reference{ResourceId: root, Path: "./" + p}
	}

	gid := func(p string) uint32 {
		fi, err := os.Lstat(p)
		Expect(err).ToNot(HaveOccurred())
		return fi.Sys().(*syscall.Stat_t).Gid
	}

	BeforeEach(func() {
		if os.Geteuid() != 0 {
			Skip("changing the group of a file to any group needs root")
		}
		e = startMoveEnv(true)
		DeferCleanup(e.Cleanup)
		personal = e.CreateSpace("personal", 0)
		project = e.CreateSpace("project", 0)
		Expect(os.Lchown(e.diskPath(personal, "."), -1, personalGID)).To(Succeed())
		Expect(os.Lchown(e.diskPath(project, "."), -1, projectGID)).To(Succeed())

		for _, dir := range []string{"tree", "tree/sub"} {
			_, err := e.fs.CreateDir(e.ctx, at(personal, dir))
			Expect(err).ToNot(HaveOccurred())
		}
		Expect(e.Upload(at(personal, "tree/a.txt"), []byte("first"))).To(Succeed())
		Expect(e.Upload(at(personal, "tree/a.txt"), []byte("second"))).To(Succeed())
		Expect(e.Upload(at(personal, "tree/sub/b.txt"), []byte("b"))).To(Succeed())
	})

	expectInGroupOfProject := func(p string) {
		ctx := ruser.ContextSetUser(context.Background(), e.owner)
		files := 0
		Expect(filepath.Walk(p, func(path string, _ os.FileInfo, err error) error {
			Expect(err).ToNot(HaveOccurred())
			_, id, _, _, err := e.lu.MetadataBackend().IdentifyPath(ctx, path)
			Expect(err).ToNot(HaveOccurred())
			Expect(id).ToNot(BeEmpty(), path)
			for _, f := range e.NodeFiles(project.GetSpaceId(), id) {
				files++
				Expect(gid(f)).To(BeEquivalentTo(projectGID), f)
			}
			return nil
		})).To(Succeed())
		Expect(files).To(BeNumerically(">", 4))
	}

	It("gives a node moved into another space the group of that space", func() {
		_, err := e.fs.Move(e.ctx, at(personal, "tree"), at(project, "moved"))
		Expect(err).ToNot(HaveOccurred())
		expectInGroupOfProject(e.diskPath(project, "moved"))
	})

	It("gives a node moved into another space on disk the group of that space", func() {
		e.MoveOnDisk(personal, "tree", project, "moved")
		expectInGroupOfProject(e.diskPath(project, "moved"))
	})

	It("keeps the group of a node moved within its space", func() {
		Expect(os.Lchown(e.diskPath(personal, "tree/a.txt"), -1, 4243)).To(Succeed())
		_, err := e.fs.Move(e.ctx, at(personal, "tree"), at(personal, "renamed"))
		Expect(err).ToNot(HaveOccurred())
		Expect(gid(e.diskPath(personal, "renamed/a.txt"))).To(BeEquivalentTo(4243))
	})
})
