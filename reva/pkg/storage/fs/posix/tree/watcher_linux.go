//go:build linux

// Copyright 2018-2024 CERN
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// In applying this license, CERN does not waive the privileges and immunities
// granted to it by virtue of its status as an Intergovernmental Organization
// or submit itself to any jurisdiction.

package tree

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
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

	"github.com/pablodz/inotifywaitgo/inotifywaitgo"
	"github.com/rs/zerolog"

	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/options"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/watcher"
)

type InotifyWatcher struct {
	tree    *Tree
	options *options.Options
	log     *zerolog.Logger
}

// NewWatcher returns an inotify watcher for tree. It fails if inotifywait (part of inotify-tools) is not installed.
func NewWatcher(tree *Tree, o *options.Options, log *zerolog.Logger) (*InotifyWatcher, error) {
	if _, err := exec.LookPath(inotifywaitBinary); err != nil {
		return nil, fmt.Errorf("the inotify watcher needs %s, which is part of inotify-tools: %w", inotifywaitBinary, err)
	}
	return &InotifyWatcher{
		tree:    tree,
		options: o,
		log:     log,
	}, nil
}

// Watch watches path recursively with inotifywait and scans every change, until ctx is done. Then it ends inotifywait
// and returns. It calls watching once inotifywait has set up its watches.
func (iw *InotifyWatcher) Watch(ctx context.Context, path string, watching func()) {
	if iw.options.InotifyStatsFrequency > 0 {
		go func() {
			ticker := time.NewTicker(iw.options.InotifyStatsFrequency)
			defer ticker.Stop()
			for {
				iw.printStats()
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
	}

	iw.stopStaleInotifywaits(path)

	cmd, err := inotifywaitCommand(ctx, path)
	if err != nil {
		iw.log.Error().Err(err).Str("path", path).Msg("could not build the inotifywait command")
		return
	}
	// inotifywait reports why it ends on stderr, e.g. when the limit of inotify watches is reached, when it has set up
	// its watches, and while it runs, when it can't watch a new directory
	stderr := &stderrTail{established: watching, line: iw.logStderrLine}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		iw.log.Error().Err(err).Msg("could not read the output of inotifywait")
		return
	}
	if err := cmd.Start(); err != nil {
		// Start fails with the error of ctx if ctx is done already, e.g. on a shutdown right after the start
		if ctx.Err() == nil {
			iw.log.Error().Err(err).Str("path", path).Msg("could not start inotifywait")
		}
		return
	}

	// one reader for the whole output, not one per line: inotifywait quotes a name with a newline as a field that spans
	// lines, see https://github.com/opencloud-eu/reva/issues/1207
	records := newInotifywaitReader(stdout)
	for {
		record, err := records.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		var parseErr *csv.ParseError
		if errors.As(err, &parseErr) {
			// the error has the line and column, the fields read so far would hide the one that failed
			iw.log.Error().Err(err).Msg("could not parse the output of inotifywait")
			continue
		}
		if err != nil {
			if ctx.Err() == nil {
				iw.log.Error().Err(err).Msg("could not read the output of inotifywait")
			}
			break
		}
		filename, events, isDir, err := parseInotifywaitRecord(record)
		if err != nil {
			iw.log.Error().Err(err).Strs("record", record).Msg("could not parse the output of inotifywait")
			continue
		}
		if iw.tree.Ignorer.IsIgnored(filename) {
			continue
		}
		for _, e := range events {
			go iw.handleEvent(filename, e, isDir)
		}
	}

	err = cmd.Wait()
	if ctx.Err() == nil {
		// nothing picks up changes on disk anymore
		iw.log.Error().Err(err).Str("path", path).Str("stderr", stderr.String()).Msg("inotifywait ended, the watcher stops")
	}
}

// stderrTailLines is the number of lines stderrTail keeps.
const stderrTailLines = 5

// watchesEstablished is the line inotifywait writes to stderr once it has set up all its watches, right before it
// reports the first event. It has done so since at least inotify-tools 3.14 (2010), and the Rust rewrite of 2026 still
// does. It doesn't with -q, or with --syslog, where the line goes to syslog instead.
const watchesEstablished = "Watches established."

// settingUpWatches starts the line inotifywait writes to stderr with -r before it sets up its watches.
const settingUpWatches = "Setting up watches."

// couldntWatchNewDirectory starts the line inotifywait writes to stderr when it can't add the watch of a directory
// created while it runs, "Couldn't watch new directory <path>: <error>", and goes on without it. The C version and the
// Rust rewrite of 2026 write the same line.
const couldntWatchNewDirectory = "Couldn't watch new directory "

// stderrTail keeps the last lines written to it, see stderrTailLines.
type stderrTail struct {
	mu      sync.Mutex
	lines   []string
	partial []byte
	// established is called when inotifywait writes watchesEstablished, if it is not nil
	established func()
	// line is called with every line as it is written, if it is not nil
	line func(string)
}

// Write adds the complete lines of p, and keeps the rest until it is completed by the next Write.
func (s *stderrTail) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.partial = append(s.partial, p...)
	for {
		i := bytes.IndexByte(s.partial, '\n')
		if i < 0 {
			break
		}
		s.add(string(s.partial[:i]))
		s.partial = s.partial[i+1:]
	}
	// don't let a line without an end grow without bounds
	if len(s.partial) > 4096 {
		s.add(string(s.partial))
		s.partial = nil
	}
	return len(p), nil
}

func (s *stderrTail) add(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	if s.line != nil {
		s.line(line)
	}
	if line == watchesEstablished && s.established != nil {
		s.established()
	}
	s.lines = append(s.lines, line)
	if len(s.lines) > stderrTailLines {
		s.lines = slices.Clone(s.lines[len(s.lines)-stderrTailLines:])
	}
}

// String returns the kept lines, and an incomplete last line, separated by newlines.
func (s *stderrTail) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	lines := slices.Clone(s.lines)
	if rest := strings.TrimSpace(string(s.partial)); rest != "" {
		lines = append(lines, rest)
	}
	return strings.Join(lines, "\n")
}

// logStderrLine logs a line inotifywait writes to stderr, as it is written: inotifywait keeps running when it can't
// watch a new directory, so it would only be logged when inotifywait ends otherwise, see
// https://github.com/opencloud-eu/reva/issues/1208
func (iw *InotifyWatcher) logStderrLine(line string) {
	switch {
	case line == watchesEstablished || strings.HasPrefix(line, settingUpWatches):
		iw.log.Debug().Str("line", line).Msg("inotifywait")
	case strings.HasPrefix(line, couldntWatchNewDirectory):
		// the error comes last, and has no ": " in it, unlike the path
		rest := strings.TrimPrefix(line, couldntWatchNewDirectory)
		i := strings.LastIndex(rest, ": ")
		if i < 0 {
			iw.log.Warn().Str("line", line).Msg("inotifywait could not watch a new directory, changes in it are not picked up")
			inotifyWatchFailures.Inc()
			return
		}
		dir, reason := rest[:i], rest[i+2:]
		switch {
		case strings.EqualFold(reason, syscall.ENOENT.Error()):
			// the directory was removed before inotifywait got to it: nothing in it to pick up
			iw.log.Debug().Str("path", dir).Str("error", reason).Msg("inotifywait could not watch a new directory that is gone already")
		case strings.EqualFold(reason, syscall.ENOSPC.Error()):
			iw.log.Warn().Str("path", dir).Str("error", reason).
				Msg("inotifywait could not watch a new directory, as the limit of inotify watches is reached: changes in it are not picked up until the service restarts, raise fs.inotify.max_user_watches")
			inotifyWatchFailures.Inc()
		default:
			iw.log.Warn().Str("path", dir).Str("error", reason).
				Msg("inotifywait could not watch a new directory, changes in it are not picked up until the service restarts")
			inotifyWatchFailures.Inc()
		}
	default:
		iw.log.Warn().Str("line", line).Msg("inotifywait reported a problem")
	}
}

// handleEvent scans filename for event e.
func (iw *InotifyWatcher) handleEvent(filename string, e inotifywaitgo.EVENT, isDir bool) {
	var err error
	switch e {
	case inotifywaitgo.DELETE:
		err = iw.tree.Scan(filename, watcher.ActionDelete, isDir)
	case inotifywaitgo.MOVED_FROM:
		err = iw.tree.Scan(filename, watcher.ActionMoveFrom, isDir)
	case inotifywaitgo.MOVED_TO:
		err = iw.tree.Scan(filename, watcher.ActionMove, isDir)
	case inotifywaitgo.CREATE:
		err = iw.tree.Scan(filename, watcher.ActionCreate, isDir)
	case inotifywaitgo.CLOSE_WRITE:
		err = iw.tree.Scan(filename, watcher.ActionUpdate, isDir)
	case inotifywaitgo.CLOSE:
		// ignore, already handled by CLOSE_WRITE
	default:
		iw.log.Warn().Str("path", filename).Int("event", int(e)).Msg("unhandled event")
		return
	}
	if err != nil {
		iw.log.Error().Err(err).Str("path", filename).Msg("error scanning file")
	}
}

// newInotifywaitReader returns a reader of the records of the CSV output of inotifywait -c in r. It leaves checking
// the number of fields to parseInotifywaitRecord. encoding/csv turns "\r\n" in a quoted field into "\n", so the rare
// name with that sequence is still read wrong.
func newInotifywaitReader(r io.Reader) *csv.Reader {
	records := csv.NewReader(r)
	records.FieldsPerRecord = -1
	return records
}

// parseInotifywaitRecord parses a record of the CSV output of inotifywait -c, "<watched dir>,<events>,<file>", the way
// inotifywaitgo.WatchPath does.
func parseInotifywaitRecord(parts []string) (filename string, events []inotifywaitgo.EVENT, isDir bool, err error) {
	if len(parts) < 3 {
		return "", nil, false, fmt.Errorf("expected 3 fields, got %d", len(parts))
	}
	for _, s := range strings.Split(parts[1], ",") {
		if s == inotifywaitgo.FlagIsdir {
			isDir = true
			continue
		}
		e, ok := inotifywaitgo.EVENT_MAP_REVERSE[strings.ToLower(s)]
		if !ok {
			return "", nil, false, fmt.Errorf("unknown event %q", s)
		}
		events = append(events, inotifywaitgo.EVENT(e))
	}
	return parts[0] + parts[2], events, isDir, nil
}

// InotifyUsage holds the number of inotify watches and instances.
type InotifyUsage struct {
	Watches      int
	Instances    int
	MaxWatches   int
	MaxInstances int
}

func countInotifyFDs(pid string) (int, int, error) {
	fds, err := os.ReadDir(filepath.Join("/proc", pid, "fd"))
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, nil // Process may have exited, treat as 0.
		}
		return 0, 0, fmt.Errorf("failed to read /proc/%s/fd: %w", pid, err)
	}

	watches := 0
	instances := 0
	for _, fd := range fds {
		if !fd.IsDir() {
			if fd.Type()&os.ModeSymlink == 0 {
				continue
			}

			link, err := os.Readlink(filepath.Join("/proc", pid, "fd", fd.Name()))
			if err != nil || (link != "inotify" && link != "anon_inode:inotify") {
				continue
			}

			instances++
			fdinfoPath := filepath.Join("/proc", pid, "fdinfo", fd.Name())
			content, err := os.ReadFile(fdinfoPath)
			if err != nil {
				return 0, 0, fmt.Errorf("failed to read %s: %w", fdinfoPath, err)
			}

			lines := strings.SplitSeq(string(content), "\n")
			for line := range lines {
				if strings.HasPrefix(line, "inotify") {
					watches++
				}
			}
		}
	}
	return watches, instances, nil
}

func GetInotifyUsageFromProc() (InotifyUsage, error) {
	usage := InotifyUsage{}
	var err error

	usage.MaxWatches, err = readProcFile("sys/fs/inotify/max_user_watches")
	if err != nil {
		return usage, fmt.Errorf("failed to read max_user_watches: %w", err)
	}
	usage.MaxInstances, err = readProcFile("sys/fs/inotify/max_user_instances")
	if err != nil {
		return usage, fmt.Errorf("failed to read max_user_instances: %w", err)
	}

	dirs, err := os.ReadDir("/proc")
	if err != nil {
		return usage, fmt.Errorf("failed to read /proc: %w", err)
	}

	totalWatches := 0
	totalInstances := 0
	for _, dir := range dirs {
		if dir.IsDir() {
			pid := dir.Name()
			if _, err := strconv.Atoi(pid); err == nil {
				watches, instances, err := countInotifyFDs(pid)
				if err != nil {
					continue
				}
				totalWatches += watches
				totalInstances += instances
			}
		}
	}

	usage.Watches = totalWatches
	usage.Instances = totalInstances
	return usage, nil
}

func readProcFile(filename string) (int, error) {
	filePath := filepath.Join("/proc", filename)
	content, err := os.ReadFile(filePath)
	if err != nil {
		return 0, err
	}
	i, err := strconv.Atoi(strings.TrimSpace(string(content)))
	if err != nil {
		return 0, fmt.Errorf("failed to parse max_user_watches: %w", err)
	}
	return i, nil
}

func (iw *InotifyWatcher) printStats() {
	t := time.Now()
	usage, err := GetInotifyUsageFromProc()
	if err != nil {
		iw.log.Error().Err(err).Msg("failed to get inotify usage")
		return
	}
	d := time.Since(t)

	iw.log.Info().
		Str("watches", fmt.Sprintf("%d/%d (%.2f%%)", usage.Watches, usage.MaxWatches, float64(usage.Watches)/float64(usage.MaxWatches)*100)).
		Str("instances", fmt.Sprintf("%d/%d (%.2f%%)", usage.Instances, usage.MaxInstances, float64(usage.Instances)/float64(usage.MaxInstances)*100)).
		Str("duration", d.String()).
		Msg("Inotify usage stats")
}
