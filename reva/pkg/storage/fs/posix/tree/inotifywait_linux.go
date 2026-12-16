//go:build linux

// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/pablodz/inotifywaitgo/inotifywaitgo"
)

// watcherPIDEnv is set to the process id of the watching process in the environment of the inotifywait processes it
// starts: the watcher starts inotifywait directly, so as long as the watching process runs, it is their parent. When
// it dies, the kernel hands them to PID 1 or a subreaper, and their parent no longer matches the variable, even if the
// process id is reused later.
const watcherPIDEnv = "REVA_POSIX_WATCHER_PID"

// inotifywaitBinary is the program the inotify watcher runs, looked up in PATH.
const inotifywaitBinary = "inotifywait"

// inotifywaitCommand returns the inotifywait command that watches dir recursively for the events the watcher handles,
// with watcherPIDEnv in its environment. It is killed when ctx is done.
func inotifywaitCommand(ctx context.Context, dir string) (*exec.Cmd, error) {
	// without -q (Quiet), as the watcher learns from inotifywait's stderr when all watches are set up, see
	// watchesEstablished
	args, err := inotifywaitgo.GenerateShellCommands(&inotifywaitgo.Settings{
		Dir: dir,
		Options: &inotifywaitgo.Options{
			Recursive: true,
			Events: []inotifywaitgo.EVENT{
				inotifywaitgo.CREATE,
				inotifywaitgo.MOVED_TO,
				inotifywaitgo.MOVED_FROM,
				inotifywaitgo.CLOSE_WRITE,
				inotifywaitgo.DELETE,
			},
			Monitor: true,
		},
	})
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Env = append(os.Environ(), watcherPIDEnv+"="+strconv.Itoa(os.Getpid()))
	return cmd, nil
}

// staleInotifywaits returns the process ids of the inotifywait processes in procDir (normally /proc) of the user uid
// and of this process's PID namespace that were started by a posix watcher which no longer runs: they carry
// watcherPIDEnv, and their parent is not the process it names. Such a process is left over from a watcher that died
// without ending it: inotifywait only notices that nobody reads its output anymore when it writes the next event, and
// never does if its directory was removed.
//
// It also returns the inotifywait processes of this process that watch dir: they are left over from an earlier
// watcher of dir in this process that was not shut down, e.g. of a service that was restarted without closing it.
//
// inotifywait processes without watcherPIDEnv, e.g. started by an admin, the ones of other running watchers, and the
// ones in other PID namespaces, e.g. of watchers in containers, whose process ids can't be compared with the variable,
// are not returned.
func staleInotifywaits(procDir, dir string, uid int) ([]int, error) {
	ownPIDNS, err := os.Readlink(filepath.Join(procDir, "self", "ns", "pid"))
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(procDir)
	if err != nil {
		return nil, err
	}
	self := os.Getpid()
	var pids []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || !e.IsDir() {
			continue
		}
		p := filepath.Join(procDir, e.Name())
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != uid {
			continue
		}
		cmdline, err := os.ReadFile(filepath.Join(p, "cmdline"))
		if err != nil {
			continue
		}
		args := strings.Split(strings.TrimRight(string(cmdline), "\x00"), "\x00")
		if filepath.Base(args[0]) != "inotifywait" {
			continue
		}
		if ns, err := os.Readlink(filepath.Join(p, "ns", "pid")); err != nil || ns != ownPIDNS {
			continue
		}
		owner, ok := watcherOf(p)
		if !ok {
			continue
		}
		ppid, ok := parentOf(p)
		if !ok {
			continue
		}
		// the watched directory is the last argument, see inotifywaitgo.GenerateShellCommands
		if ppid == owner && (owner != self || args[len(args)-1] != dir) {
			continue
		}
		pids = append(pids, pid)
	}
	return pids, nil
}

// watcherOf returns the value of watcherPIDEnv in the environment of the process in procPIDDir, if it is set.
func watcherOf(procPIDDir string) (int, bool) {
	environ, err := os.ReadFile(filepath.Join(procPIDDir, "environ"))
	if err != nil {
		return 0, false
	}
	for _, kv := range strings.Split(string(environ), "\x00") {
		if v, found := strings.CutPrefix(kv, watcherPIDEnv+"="); found {
			pid, err := strconv.Atoi(v)
			return pid, err == nil
		}
	}
	return 0, false
}

// parentOf returns the parent process id of the process in procPIDDir.
func parentOf(procPIDDir string) (int, bool) {
	stat, err := os.ReadFile(filepath.Join(procPIDDir, "stat"))
	if err != nil {
		return 0, false
	}
	// "<pid> (<comm>) <state> <ppid> ...", where comm may contain spaces and parentheses
	i := strings.LastIndexByte(string(stat), ')')
	if i < 0 {
		return 0, false
	}
	fields := strings.Fields(string(stat[i+1:]))
	if len(fields) < 2 {
		return 0, false
	}
	ppid, err := strconv.Atoi(fields[1])
	return ppid, err == nil
}

// stopStaleInotifywaits ends the inotifywait processes left over from posix watchers that no longer run, and from
// earlier watchers of dir in this process, see staleInotifywaits. It replaces inotifywaitgo's KillOthers, which runs 'pkill inotifywait' and so ends every
// inotifywait of the user, among them the watchers of other posix storages and test environments on the same host,
// see https://github.com/opencloud-eu/reva/issues/1107
func (iw *InotifyWatcher) stopStaleInotifywaits(dir string) {
	pids, err := staleInotifywaits("/proc", dir, os.Geteuid())
	if err != nil {
		iw.log.Warn().Err(err).Msg("could not look for stale inotifywait processes, leftovers of crashed watchers are not stopped")
		return
	}
	for _, pid := range pids {
		if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
			if !errors.Is(err, syscall.ESRCH) {
				iw.log.Warn().Err(err).Int("pid", pid).Msg("could not stop a stale inotifywait")
			}
			continue
		}
		iw.log.Info().Int("pid", pid).Msg("stopped a stale inotifywait")
	}
}
