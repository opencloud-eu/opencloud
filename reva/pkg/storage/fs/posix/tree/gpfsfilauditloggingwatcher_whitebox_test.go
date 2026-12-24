// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/rs/zerolog"

	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/ignore"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/options"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/posix/watcher"
)

var _ = Describe("GpfsFileAuditLoggingWatcher", func() {
	const dir = "/storage/users/alice/folder"

	var (
		logFile *os.File
		scanned chan string
		cancel  context.CancelFunc
		done    chan struct{}
	)

	// appendLines appends lines to the audit log
	appendLines := func(lines ...string) {
		_, err := logFile.WriteString(strings.Join(lines, ""))
		Expect(err).ToNot(HaveOccurred())
	}

	createLine := func(name string) string {
		return fmt.Sprintf("{\"Event\":\"CREATE\",\"Path\":%q}\n", filepath.Join(dir, name))
	}

	// next returns the next scan that isn't one of a probe, see BeforeEach
	next := func() string {
		for {
			var s string
			Eventually(scanned).WithTimeout(5 * time.Second).Should(Receive(&s))
			if !strings.Contains(s, "/probe-") {
				return s
			}
		}
	}

	BeforeEach(func() {
		logPath := filepath.Join(GinkgoT().TempDir(), "audit.log")
		var err error
		logFile, err = os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(logFile.Close)

		log := zerolog.Nop()
		o := &options.Options{}
		o.Root = "/storage"
		o.UploadDirectory = "/storage/uploads"
		// the scans of a spec can still be running when the next one starts, they must not see its channel
		ch := make(chan string, 10000)
		scanned = ch
		w := &GpfsFileAuditLoggingWatcher{
			tree: &Tree{Ignorer: ignore.NewIgnorer(o, &log)},
			log:  &log,
			scan: func(path string, action watcher.EventAction, _ bool) error {
				select {
				case ch <- fmt.Sprintf("%d %s", action, path):
				default:
				}
				return nil
			},
		}

		var ctx context.Context
		ctx, cancel = context.WithCancel(context.Background())
		done = make(chan struct{})
		go func() {
			defer close(done)
			w.Watch(ctx, logPath, func() {})
		}()
		DeferCleanup(func() {
			cancel()
			Eventually(done).WithTimeout(5 * time.Second).Should(BeClosed())
		})

		// The watcher only reads what is appended after it opened the audit log: append probes until it scans one.
		// Probes appended in between may still be scanned later, next skips them.
		probe := 0
		Eventually(func() bool {
			probe++
			appendLines(createLine(fmt.Sprintf("probe-%d", probe)))
			select {
			case <-scanned:
				return true
			case <-time.After(200 * time.Millisecond):
				return false
			}
		}).WithTimeout(10 * time.Second).Should(BeTrue())
	})

	It("scans every line with its own path and event", func() {
		const n = 500
		var lines, expected []string
		for i := range n {
			lines = append(lines, createLine(fmt.Sprintf("file-%d", i)))
			expected = append(expected, fmt.Sprintf("%d %s", watcher.ActionCreate, filepath.Join(dir, fmt.Sprintf("file-%d", i))))
			lines = append(lines, fmt.Sprintf("{\"Event\":\"CLOSE\",\"Path\":%q,\"BytesWritten\":\"1\"}\n", filepath.Join(dir, fmt.Sprintf("changed-%d", i))))
			expected = append(expected, fmt.Sprintf("%d %s", watcher.ActionUpdate, filepath.Join(dir, fmt.Sprintf("changed-%d", i))))
		}
		appendLines(lines...)

		var got []string
		for range expected {
			got = append(got, next())
		}
		Expect(got).To(ConsistOf(expected))
	})

	It("scans a line that is written in two parts", func() {
		line := createLine("slow")
		appendLines(line[:20])
		// let the watcher read the first part and reach the end of the audit log
		time.Sleep(1500 * time.Millisecond)
		appendLines(line[20:])

		Expect(next()).To(Equal(fmt.Sprintf("%d %s", watcher.ActionCreate, filepath.Join(dir, "slow"))))
	})

	It("scans the line after one that was never completed", func() {
		appendLines(createLine("lost")[:20])
		// let the watcher read the incomplete line and reach the end of the audit log
		time.Sleep(1500 * time.Millisecond)
		appendLines(createLine("next"))

		Expect(next()).To(Equal(fmt.Sprintf("%d %s", watcher.ActionCreate, filepath.Join(dir, "next"))))
	})

	It("returns when ctx is done while lines keep coming", func() {
		var stop atomic.Bool
		writing := make(chan struct{})
		go func() {
			defer close(writing)
			for i := 0; !stop.Load(); i++ {
				_, _ = logFile.WriteString(createLine(fmt.Sprintf("busy-%d", i)))
			}
		}()
		DeferCleanup(func() {
			stop.Store(true)
			<-writing
		})
		// wait until the watcher reads the lines
		Expect(next()).To(ContainSubstring("/busy-"))

		cancel()
		Eventually(done).WithTimeout(time.Second).Should(BeClosed())
	})
})
