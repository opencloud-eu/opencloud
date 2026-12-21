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
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/watcher"
	"github.com/rs/zerolog"
)

type GpfsFileAuditLoggingWatcher struct {
	tree *Tree
	log  *zerolog.Logger
	// scan scans a change, tree.Scan
	scan func(path string, action watcher.EventAction, isDir bool) error
}

type lwe struct {
	Event        string
	Path         string
	BytesWritten string
}

func NewGpfsFileAuditLoggingWatcher(tree *Tree, auditLogFile string, log *zerolog.Logger) (*GpfsFileAuditLoggingWatcher, error) {
	w := &GpfsFileAuditLoggingWatcher{
		tree: tree,
		log:  log,
		scan: tree.Scan,
	}

	_, err := os.Stat(auditLogFile)
	if err != nil {
		return nil, err
	}

	return w, nil
}

// maxPartialLine is the size up to which the watcher keeps the start of a line that isn't written completely yet.
const maxPartialLine = 64 << 10

// Watch follows the audit log at path and scans the changes it logs, until ctx is done.
func (w *GpfsFileAuditLoggingWatcher) Watch(ctx context.Context, path string, watching func()) {
	for {
		w.follow(ctx, path, watching)
		// the audit log can't be read (anymore), try again later
		if !sleepCtx(ctx, 5*time.Second) {
			return
		}
	}
}

// follow reads the lines appended to the audit log at path from now on, and scans the changes they log. It calls
// watching once it reads from the end of the audit log. It returns when ctx is done, or when the audit log can't be
// opened or read.
func (w *GpfsFileAuditLoggingWatcher) follow(ctx context.Context, path string, watching func()) {
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()

	// Seek to the end of the file
	if _, err := file.Seek(0, io.SeekEnd); err != nil {
		return
	}
	watching()

	reader := bufio.NewReader(file)
	// the start of a line that wasn't written completely yet
	var partial string
	// while the log keeps growing, the loop doesn't get to the sleep below, which also ends it when ctx is done
	for ctx.Err() == nil {
		line, err := reader.ReadString('\n')
		switch err {
		case nil:
			ev := lwe{}
			err := json.Unmarshal([]byte(partial+line), &ev)
			if err != nil && partial != "" {
				// the start may be what's left of a line that was never completed, e.g. after a crash of the writer
				ev = lwe{}
				err = json.Unmarshal([]byte(line), &ev)
			}
			partial = ""
			if err != nil {
				w.log.Error().Err(err).Str("line", line).Msg("error unmarshalling line")
				continue
			}
			if w.tree.Ignorer.IsIgnored(ev.Path) {
				continue
			}
			go w.handleEvent(ev)
		case io.EOF:
			// ReadString returns what there is of a line before the end of the file, read the rest later
			partial += line
			if len(partial) > maxPartialLine {
				w.log.Error().Int("size", len(partial)).Msg("dropping a line of the audit log that has no end")
				partial = ""
			}
			if !sleepCtx(ctx, 1*time.Second) {
				return
			}
		default:
			return
		}
	}
}

// handleEvent scans the change that ev logs.
func (w *GpfsFileAuditLoggingWatcher) handleEvent(ev lwe) {
	var err error
	switch ev.Event {
	case "CREATE":
		err = w.scan(ev.Path, watcher.ActionCreate, false)
	case "CLOSE":
		var bytesWritten int
		bytesWritten, err = strconv.Atoi(ev.BytesWritten)
		if err == nil && bytesWritten > 0 {
			err = w.scan(ev.Path, watcher.ActionUpdate, false)
		}
	case "RENAME":
		err = w.scan(ev.Path, watcher.ActionMove, false)
		if warmupErr := w.tree.WarmupIDCache(ev.Path, false, false); warmupErr != nil {
			w.log.Error().Err(warmupErr).Str("path", ev.Path).Msg("error warming up id cache")
		}
	}
	if err != nil {
		w.log.Error().Err(err).Str("path", ev.Path).Str("event", ev.Event).Msg("error handling event")
	}
}

// sleepCtx waits for d, and returns false if ctx is done before.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
