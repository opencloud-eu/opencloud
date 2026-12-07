//go:build linux

// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/rs/zerolog"

	"github.com/opencloud-eu/reva/v3/pkg/storage/fs/posix/options"
)

var _ = Describe("stale inotifywait processes", func() {
	type inotifywait struct {
		cmd  *exec.Cmd
		dir  string
		done chan struct{}
	}

	var stale, live, unmarked inotifywait

	// inotifywaitArgs are the arguments the watcher uses, with dir as the last one
	inotifywaitArgs := func(dir string) []string {
		return []string{"inotifywait", "-c", "-m", "-r", "-e", "create", dir}
	}

	// run starts name with args, with watcherPIDEnv set to owner unless it is empty
	run := func(dir, owner, name string, args ...string) inotifywait {
		cmd := exec.Command(name, args...)
		cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, watcherPIDEnv+"=") })
		if owner != "" {
			cmd.Env = append(cmd.Env, watcherPIDEnv+"="+owner)
		}
		Expect(cmd.Start()).To(Succeed())
		done := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(done)
		}()
		DeferCleanup(func() {
			_ = cmd.Process.Kill()
			<-done
		})
		return inotifywait{cmd: cmd, dir: dir, done: done}
	}

	// start runs an inotifywait on a new directory
	start := func(owner string) inotifywait {
		dir := GinkgoT().TempDir()
		args := inotifywaitArgs(dir)
		return run(dir, owner, args[0], args[1:]...)
	}

	alive := func(pid int) func() error {
		return func() error { return syscall.Kill(pid, 0) }
	}

	// watching returns the process ids of the inotifywait processes that watch dir
	watching := func(dir string) []int {
		var pids []int
		entries, err := os.ReadDir("/proc")
		Expect(err).ToNot(HaveOccurred())
		for _, e := range entries {
			cmdline, err := os.ReadFile("/proc/" + e.Name() + "/cmdline")
			if err != nil || !strings.HasPrefix(string(cmdline), "inotifywait\x00") || !strings.HasSuffix(string(cmdline), "\x00"+dir+"\x00") {
				continue
			}
			pid, _ := strconv.Atoi(e.Name())
			pids = append(pids, pid)
		}
		return pids
	}

	newWatcher := func() *InotifyWatcher {
		log := zerolog.Nop()
		return &InotifyWatcher{options: &options.Options{}, log: &log}
	}

	BeforeEach(func() {
		if _, err := exec.LookPath("inotifywait"); err != nil {
			Skip("inotifywait is not installed")
		}
		// the parent of all three is this process: the watcher named in the variable of the stale one is not its
		// parent anymore, as after a crash of the watcher, while the live one still has its watcher as parent
		stale = start("1")
		live = start(strconv.Itoa(os.Getpid()))
		unmarked = start("")
	})

	It("finds only the inotifywait processes of the user whose watcher no longer runs", func() {
		pids, err := staleInotifywaits("/proc", GinkgoT().TempDir(), os.Geteuid())
		Expect(err).ToNot(HaveOccurred())
		// a watcher of another test package running in parallel may have stopped it already
		if !slices.Contains(pids, stale.cmd.Process.Pid) {
			Eventually(stale.done).Should(BeClosed(), "the stale inotifywait is found")
		}
		Expect(pids).ToNot(ContainElement(live.cmd.Process.Pid))
		Expect(pids).ToNot(ContainElement(unmarked.cmd.Process.Pid))

		pids, err = staleInotifywaits("/proc", GinkgoT().TempDir(), os.Geteuid()+1)
		Expect(err).ToNot(HaveOccurred())
		Expect(pids).ToNot(ContainElement(stale.cmd.Process.Pid))
	})

	It("finds the inotifywait of an earlier watcher of the same directory in this process", func() {
		pids, err := staleInotifywaits("/proc", live.dir, os.Geteuid())
		Expect(err).ToNot(HaveOccurred())
		Expect(pids).To(ContainElement(live.cmd.Process.Pid))
		Expect(pids).ToNot(ContainElement(unmarked.cmd.Process.Pid))
	})

	It("leaves the inotifywait of a watcher in another PID namespace alone", func() {
		if err := exec.Command("unshare", "--user", "--map-root-user", "--pid", "--fork", "true").Run(); err != nil {
			Skip("cannot create a PID namespace: " + err.Error())
		}
		// a watcher that is PID 1 in its namespace, as in a container, and whose parent on the host is unshare
		dir := GinkgoT().TempDir()
		run(dir, "1", "unshare", append([]string{"--user", "--map-root-user", "--pid", "--fork"}, inotifywaitArgs(dir)...)...)
		var pid int
		Eventually(func(g Gomega) {
			pids := watching(dir)
			g.Expect(pids).To(HaveLen(1))
			pid = pids[0]
		}).Should(Succeed())
		DeferCleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })

		pids, err := staleInotifywaits("/proc", dir, os.Geteuid())
		Expect(err).ToNot(HaveOccurred())
		Expect(pids).ToNot(ContainElement(pid))
	})

	It("are stopped when a watcher starts, which leaves all other inotifywait processes alone", func() {
		dir := GinkgoT().TempDir()
		go newWatcher().Watch(dir)

		// the inotifywait of the watcher carries the variable, so that it can be cleaned up after a crash
		var own int
		Eventually(func(g Gomega) {
			pids := watching(dir)
			g.Expect(pids).To(HaveLen(1))
			own = pids[0]
		}).Should(Succeed())
		DeferCleanup(func() { _ = syscall.Kill(own, syscall.SIGKILL) })
		owner, ok := watcherOf("/proc/" + strconv.Itoa(own))
		Expect(ok).To(BeTrue(), "the watcher's inotifywait carries %s", watcherPIDEnv)
		Expect(owner).To(Equal(os.Getpid()))

		Eventually(stale.done).Should(BeClosed())
		Consistently(alive(live.cmd.Process.Pid)).Should(Succeed())
		Expect(alive(unmarked.cmd.Process.Pid)()).To(Succeed())
	})

	It("stops the inotifywait of an earlier watcher of the same directory in this process", func() {
		go newWatcher().Watch(live.dir)

		Eventually(live.done).Should(BeClosed())
		var own int
		Eventually(func(g Gomega) {
			pids := watching(live.dir)
			g.Expect(pids).To(HaveLen(1))
			own = pids[0]
		}).Should(Succeed())
		DeferCleanup(func() { _ = syscall.Kill(own, syscall.SIGKILL) })
		Expect(alive(unmarked.cmd.Process.Pid)()).To(Succeed())
	})
})
