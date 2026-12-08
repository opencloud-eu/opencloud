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

	"github.com/opencloud-eu/reva/v3/pkg/storage/fs/posix/watcher"
	"github.com/rs/zerolog"
)

type GpfsFileAuditLoggingWatcher struct {
	tree *Tree
	log  *zerolog.Logger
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
	}

	_, err := os.Stat(auditLogFile)
	if err != nil {
		return nil, err
	}

	return w, nil
}

// Watch follows the audit log at path and scans the changes it logs, until ctx is done.
func (w *GpfsFileAuditLoggingWatcher) Watch(ctx context.Context, path string) {
	// sleep waits for d, and returns false if ctx is done before
	sleep := func(d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
start:
	file, err := os.Open(path)
	if err != nil {
		// try again later
		if !sleep(5 * time.Second) {
			return
		}
		goto start
	}
	defer file.Close()

	// Seek to the end of the file
	_, err = file.Seek(0, io.SeekEnd)
	if err != nil {
		if !sleep(5 * time.Second) {
			return
		}
		goto start
	}

	reader := bufio.NewReader(file)
	ev := &lwe{}
	for {
		// while the log keeps growing, the loop doesn't get to the sleeps below, which also end it when ctx is done
		if ctx.Err() != nil {
			return
		}
		line, err := reader.ReadString('\n')
		switch err {
		case nil:
			err := json.Unmarshal([]byte(line), ev)
			if err != nil {
				w.log.Error().Err(err).Str("line", line).Msg("error unmarshalling line")
				continue
			}
			if w.tree.Ignorer.IsIgnored(ev.Path) {
				continue
			}
			go func() {
				switch ev.Event {
				case "CREATE":
					err = w.tree.Scan(ev.Path, watcher.ActionCreate, false)
				case "CLOSE":
					var bytesWritten int
					bytesWritten, err = strconv.Atoi(ev.BytesWritten)
					if err == nil && bytesWritten > 0 {
						err = w.tree.Scan(ev.Path, watcher.ActionUpdate, false)
					}
				case "RENAME":
					err = w.tree.Scan(ev.Path, watcher.ActionMove, false)
					if warmupErr := w.tree.WarmupIDCache(ev.Path, false, false); warmupErr != nil {
						w.log.Error().Err(warmupErr).Str("path", ev.Path).Msg("error warming up id cache")
					}
				}
				if err != nil {
					w.log.Error().Err(err).Str("line", line).Msg("error unmarshalling line")
				}
			}()

		case io.EOF:
			if !sleep(1 * time.Second) {
				return
			}
		default:
			if !sleep(5 * time.Second) {
				return
			}
			goto start
		}
	}
}
