//go:build linux

// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package tree_test

import (
	"os"
	"os/exec"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	helpers "github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/testhelpers"
)

var _ = Describe("Shutdown", func() {
	// watching returns the number of inotifywait processes that watch dir
	watching := func(dir string) int {
		n := 0
		entries, err := os.ReadDir("/proc")
		Expect(err).ToNot(HaveOccurred())
		for _, e := range entries {
			cmdline, err := os.ReadFile("/proc/" + e.Name() + "/cmdline")
			if err == nil && strings.HasPrefix(string(cmdline), "inotifywait\x00") && strings.HasSuffix(string(cmdline), "\x00"+dir+"\x00") {
				n++
			}
		}
		return n
	}

	It("ends the inotifywait of a watching storage, see https://github.com/opencloud-eu/reva/issues/1109", func() {
		if _, err := exec.LookPath("inotifywait"); err != nil {
			Skip("inotifywait is not installed")
		}
		e, err := helpers.NewTestEnv(map[string]any{"watch_fs": true})
		Expect(err).ToNot(HaveOccurred())
		root := e.Root
		Eventually(func() int { return watching(root) }).WithTimeout(watchTimeout).Should(Equal(1))

		e.Cleanup()

		Eventually(func() int { return watching(root) }).Should(BeZero())
	})
})
