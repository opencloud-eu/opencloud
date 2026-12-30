//go:build linux

// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"bytes"
	"context"
	"errors"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/pablodz/inotifywaitgo/inotifywaitgo"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/rs/zerolog"

	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/ignore"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/options"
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
		go newWatcher().Watch(GinkgoT().Context(), dir, func() {})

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
		go newWatcher().Watch(GinkgoT().Context(), live.dir, func() {})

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

	It("ends with its context, and so does its inotifywait", func() {
		dir := GinkgoT().TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		watchDone := make(chan struct{})
		go func() {
			defer close(watchDone)
			newWatcher().Watch(ctx, dir, func() {})
		}()

		var own int
		Eventually(func(g Gomega) {
			pids := watching(dir)
			g.Expect(pids).To(HaveLen(1))
			own = pids[0]
		}).Should(Succeed())
		Consistently(watchDone).ShouldNot(BeClosed())

		cancel()
		Eventually(watchDone).Should(BeClosed())
		Eventually(func() []int { return watching(dir) }).Should(BeEmpty())
		Expect(alive(own)()).ToNot(Succeed())
	})
})

var _ = Describe("NewWatcher", func() {
	It("fails if inotifywait is not installed", func() {
		GinkgoT().Setenv("PATH", GinkgoT().TempDir())
		log := zerolog.Nop()
		_, err := NewWatcher(&Tree{}, &options.Options{}, &log)
		Expect(err).To(MatchError(ContainSubstring("inotify-tools")))
	})
})

var _ = Describe("InotifyWatcher.Watch", func() {
	BeforeEach(func() {
		if _, err := exec.LookPath("inotifywait"); err != nil {
			Skip("inotifywait is not installed")
		}
	})

	It("logs why inotifywait ended", func() {
		var out bytes.Buffer
		log := zerolog.New(&out)
		iw := &InotifyWatcher{options: &options.Options{}, log: &log}

		// inotifywait can't watch a directory that doesn't exist, and ends at once
		watching := false
		iw.Watch(GinkgoT().Context(), filepath.Join(GinkgoT().TempDir(), "missing"), func() { watching = true })

		Expect(out.String()).To(ContainSubstring("inotifywait ended, the watcher stops"))
		Expect(out.String()).To(ContainSubstring("No such file or directory"))
		Expect(watching).To(BeFalse(), "watching is not called")
	})

	// inotifywait writes its two lines to stderr within milliseconds on a tree this small, so this only shows that
	// watching is called end to end; that it waits for the second line is shown by the specs of stderrTail
	It("calls watching, and inotifywait watches every directory by then", func() {
		dir := GinkgoT().TempDir()
		for i := range 50 {
			Expect(os.MkdirAll(filepath.Join(dir, strconv.Itoa(i), "sub"), 0700)).To(Succeed())
		}
		watching := make(chan struct{})
		log := zerolog.Nop()
		iw := &InotifyWatcher{options: &options.Options{}, log: &log}
		ctx, cancel := context.WithCancel(context.Background())
		watchDone := make(chan struct{})
		go func() {
			defer close(watchDone)
			iw.Watch(ctx, dir, sync.OnceFunc(func() { close(watching) }))
		}()
		// registered after TempDir, so it runs before dir is removed: a watcher without a tree can't handle the
		// events of the removal, so Watch has to end first
		DeferCleanup(func() {
			cancel()
			Eventually(watchDone).Should(BeClosed())
		})

		Eventually(watching).WithTimeout(10 * time.Second).Should(BeClosed())
		// the inotifywait of the watcher is the one whose command line ends with dir
		var own string
		entries, err := os.ReadDir("/proc")
		Expect(err).ToNot(HaveOccurred())
		for _, e := range entries {
			cmdline, err := os.ReadFile("/proc/" + e.Name() + "/cmdline")
			if err == nil && strings.HasPrefix(string(cmdline), "inotifywait\x00") && strings.HasSuffix(string(cmdline), "\x00"+dir+"\x00") {
				own = e.Name()
			}
		}
		Expect(own).ToNot(BeEmpty(), "the inotifywait of the watcher runs")
		// one watch for dir and one for each of its 100 subdirectories
		watches, _, err := countInotifyFDs(own)
		Expect(err).ToNot(HaveOccurred())
		Expect(watches).To(Equal(101))
	})

	It("logs no error if its context is done before it starts", func() {
		var out bytes.Buffer
		log := zerolog.New(&out).Level(zerolog.ErrorLevel)
		iw := &InotifyWatcher{options: &options.Options{}, log: &log}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		iw.Watch(ctx, GinkgoT().TempDir(), func() {})

		Expect(out.String()).To(BeEmpty())
	})

	// needs a user namespace in which it can change the limit of inotify watches, which Docker's default settings
	// don't allow in a container, so it skips in the CI: the next spec, with a fake inotifywait, shows there that
	// Watch logs the line at once
	It("logs a new directory it can't watch while it runs, at once", func() {
		real, err := exec.LookPath("inotifywait")
		Expect(err).ToNot(HaveOccurred())
		// the same as the wrapper below does: a runtime can allow user namespaces, but mount /proc/sys read-only
		if out, err := exec.Command("unshare", "--user", "--map-root-user", "sh", "-c", "echo 5 > /proc/sys/user/max_inotify_watches").CombinedOutput(); err != nil {
			Skip("cannot lower the limit of inotify watches in a user namespace: " + err.Error() + ": " + string(out))
		}
		// an inotifywait with a limit of 5 watches: the limit of inotify watches can be lowered by a regular user
		// inside a user namespace of its own, which leaves the limit of the rest of the machine alone
		bin := GinkgoT().TempDir()
		wrapper := "#!/bin/sh\nexec unshare --user --map-root-user sh -c 'echo 5 > /proc/sys/user/max_inotify_watches && exec \"$0\" \"$@\"' " + real + " \"$@\"\n"
		Expect(os.WriteFile(filepath.Join(bin, "inotifywait"), []byte(wrapper), 0700)).To(Succeed())
		GinkgoT().Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

		var out syncBuffer
		log := zerolog.New(&out)
		dir := GinkgoT().TempDir()
		// a tree that ignores everything in dir, so that the watcher doesn't scan its new directories
		o := &options.Options{}
		o.UploadDirectory = dir
		iw := &InotifyWatcher{tree: &Tree{Ignorer: ignore.NewIgnorer(o, &log)}, options: &options.Options{}, log: &log}
		ctx, cancel := context.WithCancel(context.Background())
		watching := make(chan struct{})
		watchDone := make(chan struct{})
		go func() {
			defer close(watchDone)
			iw.Watch(ctx, dir, sync.OnceFunc(func() { close(watching) }))
		}()
		// registered after TempDir, so it runs before dir is removed
		DeferCleanup(func() {
			cancel()
			Eventually(watchDone).Should(BeClosed())
		})
		Eventually(watching).WithTimeout(10 * time.Second).Should(BeClosed())

		// one watch for dir, and one for each of the first four new directories
		for i := range 6 {
			Expect(os.Mkdir(filepath.Join(dir, strconv.Itoa(i)), 0700)).To(Succeed())
		}

		Eventually(out.String).Should(ContainSubstring(filepath.Join(dir, "5")))
		Expect(out.String()).To(ContainSubstring("fs.inotify.max_user_watches"))
		Consistently(watchDone).ShouldNot(BeClosed(), "inotifywait keeps running")
	})

	It("logs a line inotifywait writes to stderr while it runs, at once", func() {
		// a fake inotifywait that writes what inotifywait writes when it can't watch a new directory, and keeps
		// running; exec, so that the end of the context ends it, and with it its stdout
		bin := GinkgoT().TempDir()
		fake := "#!/bin/sh\n" +
			"echo 'Setting up watches.  Beware: since -r was given, this may take a while!' >&2\n" +
			"echo 'Watches established.' >&2\n" +
			"echo \"Couldn't watch new directory /fake/new/: No space left on device\" >&2\n" +
			"exec sleep 600\n"
		Expect(os.WriteFile(filepath.Join(bin, "inotifywait"), []byte(fake), 0700)).To(Succeed())
		GinkgoT().Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

		var out syncBuffer
		log := zerolog.New(&out)
		iw := &InotifyWatcher{options: &options.Options{}, log: &log}
		ctx, cancel := context.WithCancel(context.Background())
		watchDone := make(chan struct{})
		go func() {
			defer close(watchDone)
			iw.Watch(ctx, GinkgoT().TempDir(), func() {})
		}()
		DeferCleanup(func() {
			cancel()
			Eventually(watchDone).Should(BeClosed())
		})

		Eventually(out.String).Should(ContainSubstring(`"path":"/fake/new/"`))
		Expect(out.String()).To(ContainSubstring("fs.inotify.max_user_watches"))
		Expect(watchDone).ToNot(BeClosed(), "logged while inotifywait runs, not when it ends")
	})
})

var _ = Describe("InotifyWatcher.Watch with a fake inotifywait", func() {
	// fakeInotifywait puts a fake inotifywait running script first in PATH
	fakeInotifywait := func(script string) {
		bin := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(bin, "inotifywait"), []byte("#!/bin/sh\n"+script), 0700)).To(Succeed())
		GinkgoT().Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	}

	It("reads on after a record it can't parse", func() {
		// a bare quote is a CSV error, the record after it only has too few fields: neither needs a tree to get
		// logged, and the second is only logged if the watcher reads on after the first
		fakeInotifywait("echo '/root/,CREATE,a\"b'\n" +
			"echo '/root/,CREATE'\n")
		var out bytes.Buffer
		log := zerolog.New(&out)
		iw := &InotifyWatcher{options: &options.Options{}, log: &log}

		iw.Watch(GinkgoT().Context(), GinkgoT().TempDir(), func() {})

		Expect(out.String()).To(ContainSubstring("in non-quoted-field"), "the CSV error is logged")
		Expect(out.String()).To(ContainSubstring("expected 3 fields, got 2"), "the record after it is read too")
	})

	It("ends with its context while inotifywait writes nothing", func() {
		// exec, so that the end of the context ends the process that holds stdout
		fakeInotifywait("exec sleep 600\n")
		log := zerolog.Nop()
		iw := &InotifyWatcher{options: &options.Options{}, log: &log}
		ctx, cancel := context.WithCancel(context.Background())
		watchDone := make(chan struct{})
		go func() {
			defer close(watchDone)
			iw.Watch(ctx, GinkgoT().TempDir(), func() {})
		}()
		Consistently(watchDone).WithTimeout(200 * time.Millisecond).ShouldNot(BeClosed())

		cancel()

		Eventually(watchDone).WithTimeout(5 * time.Second).Should(BeClosed())
	})
})

var _ = Describe("stderrTail", func() {
	It("keeps the last lines, also an incomplete one", func() {
		var s stderrTail
		for i := range 10 {
			_, _ = fmt.Fprintf(&s, "line %d\n", i)
		}
		_, _ = s.Write([]byte("partial"))
		Expect(s.String()).To(Equal("line 5\nline 6\nline 7\nline 8\nline 9\npartial"))
	})

	It("joins lines written in pieces", func() {
		var s stderrTail
		_, _ = s.Write([]byte("Failed to watch /x; upper "))
		_, _ = s.Write([]byte("limit on inotify watches reached!\n\n"))
		Expect(s.String()).To(Equal("Failed to watch /x; upper limit on inotify watches reached!"))
	})

	It("calls line with every line as it is written, also if it comes in pieces", func() {
		var lines []string
		s := stderrTail{line: func(l string) { lines = append(lines, l) }}
		_, _ = s.Write([]byte("Couldn't watch new directory /root/a/: No space "))
		Expect(lines).To(BeEmpty())
		_, _ = s.Write([]byte("left on device\n\nCouldn't watch new directory /root/b/: No space left on device\n"))
		Expect(lines).To(Equal([]string{
			"Couldn't watch new directory /root/a/: No space left on device",
			"Couldn't watch new directory /root/b/: No space left on device",
		}))
	})

	It("calls established when inotifywait has set up its watches, also if the line comes in pieces", func() {
		established := 0
		s := stderrTail{established: func() { established++ }}
		_, _ = s.Write([]byte("Setting up watches.  Beware: since -r was given, this may take a while!\n"))
		Expect(established).To(Equal(0))
		_, _ = s.Write([]byte("Watches estab"))
		Expect(established).To(Equal(0))
		_, _ = s.Write([]byte("lished.\n"))
		Expect(established).To(Equal(1))
	})
})

// readInotifywaitRecord reads the first record of output with the reader of the watcher
func readInotifywaitRecord(output string) []string {
	record, err := newInotifywaitReader(strings.NewReader(output)).Read()
	Expect(err).ToNot(HaveOccurred())
	return record
}

var _ = DescribeTable("parseInotifywaitRecord",
	func(output, filename string, events []inotifywaitgo.EVENT, isDir bool) {
		f, e, d, err := parseInotifywaitRecord(readInotifywaitRecord(output))
		Expect(err).ToNot(HaveOccurred())
		Expect(f).To(Equal(filename))
		Expect(e).To(Equal(events))
		Expect(d).To(Equal(isDir))
	},
	// lines as inotifywait -c writes them, it quotes fields with a comma
	Entry("a file", "/root/dir/,MOVED_TO,file.txt", "/root/dir/file.txt", []inotifywaitgo.EVENT{inotifywaitgo.MOVED_TO}, false),
	Entry("several events", `/root/dir/,"CLOSE_WRITE,CLOSE",file.txt`, "/root/dir/file.txt", []inotifywaitgo.EVENT{inotifywaitgo.CLOSE_WRITE, inotifywaitgo.CLOSE}, false),
	Entry("a directory", `/root/,"CREATE,ISDIR",new dir`, "/root/new dir", []inotifywaitgo.EVENT{inotifywaitgo.CREATE}, true),
	Entry("a name with a comma", `/root/,CREATE,"a,b.txt"`, "/root/a,b.txt", []inotifywaitgo.EVENT{inotifywaitgo.CREATE}, false),
	// inotifywait quotes a name with a newline as a field that spans two lines
	Entry("a name with a newline", "/root/,CREATE,\"nl\nname\"\n", "/root/nl\nname", []inotifywaitgo.EVENT{inotifywaitgo.CREATE}, false),
	Entry("a name with a quote", `/root/,CREATE,"a""b.txt"`, `/root/a"b.txt`, []inotifywaitgo.EVENT{inotifywaitgo.CREATE}, false),
)

var _ = Describe("newInotifywaitReader", func() {
	It("reads every record of the output, also those with a name that spans lines", func() {
		// as inotifywait -c writes it, see https://github.com/opencloud-eu/reva/issues/1207
		output := "/root/,CREATE,\"nl\nname\"\n" +
			"/root/,\"CLOSE_WRITE,CLOSE\",\"nl\nname\"\n" +
			"/root/,\"CREATE,ISDIR\",\"a\nb\nc\"\n" +
			"/root/,DELETE,plain.txt\n"
		records := newInotifywaitReader(strings.NewReader(output))
		var filenames []string
		for {
			record, err := records.Read()
			if errors.Is(err, io.EOF) {
				break
			}
			Expect(err).ToNot(HaveOccurred())
			filename, _, _, err := parseInotifywaitRecord(record)
			Expect(err).ToNot(HaveOccurred())
			filenames = append(filenames, filename)
		}
		Expect(filenames).To(Equal([]string{"/root/nl\nname", "/root/nl\nname", "/root/a\nb\nc", "/root/plain.txt"}))
	})
})

var _ = DescribeTable("parseInotifywaitRecord fails",
	func(output string) {
		_, _, _, err := parseInotifywaitRecord(readInotifywaitRecord(output))
		Expect(err).To(HaveOccurred())
	},
	Entry("too few fields", "/root/,CREATE"),
	Entry("an unknown event", "/root/,BOGUS,file"),
)

var _ = Describe("InotifyWatcher.logStderrLine", func() {
	var (
		out bytes.Buffer
		iw  *InotifyWatcher
	)

	BeforeEach(func() {
		out.Reset()
		log := zerolog.New(&out)
		iw = &InotifyWatcher{options: &options.Options{}, log: &log}
	})

	// entries returns the logged entries
	entries := func() []map[string]any {
		var es []map[string]any
		for l := range strings.SplitSeq(strings.TrimSpace(out.String()), "\n") {
			if l == "" {
				continue
			}
			var e map[string]any
			Expect(json.Unmarshal([]byte(l), &e)).To(Succeed())
			es = append(es, e)
		}
		return es
	}

	It("logs a new directory that can't be watched at once, with its path, and counts it", func() {
		before := testutil.ToFloat64(inotifyWatchFailures)

		// a path with ": " in it, as the line has no quoting
		iw.logStderrLine("Couldn't watch new directory /root/a: b/: No space left on device")

		Expect(entries()).To(ConsistOf(SatisfyAll(
			HaveKeyWithValue("level", "warn"),
			HaveKeyWithValue("path", "/root/a: b/"),
			HaveKeyWithValue("error", "No space left on device"),
			HaveKeyWithValue("message", ContainSubstring("fs.inotify.max_user_watches")),
		)))
		Expect(testutil.ToFloat64(inotifyWatchFailures)).To(Equal(before + 1))
	})

	It("counts other errors too, without blaming the limit", func() {
		before := testutil.ToFloat64(inotifyWatchFailures)

		iw.logStderrLine("Couldn't watch new directory /root/a/: Permission denied")

		Expect(entries()).To(ConsistOf(SatisfyAll(
			HaveKeyWithValue("level", "warn"),
			HaveKeyWithValue("path", "/root/a/"),
			HaveKeyWithValue("error", "Permission denied"),
			HaveKeyWithValue("message", Not(ContainSubstring("max_user_watches"))),
		)))
		Expect(testutil.ToFloat64(inotifyWatchFailures)).To(Equal(before + 1))
	})

	It("warns about and counts a line without the error it expects, as a whole", func() {
		before := testutil.ToFloat64(inotifyWatchFailures)

		iw.logStderrLine("Couldn't watch new directory /root/a/")

		Expect(entries()).To(ConsistOf(SatisfyAll(
			HaveKeyWithValue("level", "warn"),
			HaveKeyWithValue("line", "Couldn't watch new directory /root/a/"),
		)))
		Expect(testutil.ToFloat64(inotifyWatchFailures)).To(Equal(before + 1))
	})

	It("neither warns about nor counts a new directory that is gone already", func() {
		before := testutil.ToFloat64(inotifyWatchFailures)

		iw.logStderrLine("Couldn't watch new directory /root/a/: No such file or directory")

		Expect(entries()).To(ConsistOf(HaveKeyWithValue("level", "debug")))
		Expect(testutil.ToFloat64(inotifyWatchFailures)).To(Equal(before))
	})

	It("logs the lines of the startup at debug level", func() {
		iw.logStderrLine("Setting up watches.  Beware: since -r was given, this may take a while!")
		iw.logStderrLine(watchesEstablished)

		Expect(entries()).To(HaveEach(HaveKeyWithValue("level", "debug")))
		Expect(entries()).To(HaveLen(2))
	})

	It("warns about any other line", func() {
		iw.logStderrLine("Something unexpected happened")

		Expect(entries()).To(ConsistOf(SatisfyAll(
			HaveKeyWithValue("level", "warn"),
			HaveKeyWithValue("line", "Something unexpected happened"),
		)))
	})
})

// syncBuffer is a bytes.Buffer that can be written and read concurrently.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
