// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package service_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/r3labs/sse/v2"

	"github.com/opencloud-eu/opencloud/services/sse/pkg/service"
)

// stuckWriter is the response writer of a client that stopped reading: writes block until
// release is closed.
type stuckWriter struct {
	header  http.Header
	release chan struct{}
}

func (w *stuckWriter) Header() http.Header { return w.header }
func (w *stuckWriter) WriteHeader(int)     {}
func (w *stuckWriter) Flush()              {}
func (w *stuckWriter) Write(b []byte) (int, error) {
	<-w.release
	return len(b), nil
}

var _ = Describe("Connections", func() {
	It("counts the connections per user", func() {
		c := service.NewConnections()
		Expect(c.UserIDs()).To(BeEmpty())

		c.Add("alice")
		c.Add("alice")
		c.Add("bob")
		Expect(c.UserIDs()).To(ConsistOf("alice", "bob"))
		Expect(c.Total()).To(Equal(3))

		// alice still has a second connection open
		c.Remove("alice")
		Expect(c.UserIDs()).To(ConsistOf("alice", "bob"))

		c.Remove("alice")
		c.Remove("bob")
		Expect(c.UserIDs()).To(BeEmpty())
		Expect(c.Total()).To(Equal(0))
	})

	It("doesn't keep a negative count for an unknown user", func() {
		c := service.NewConnections()
		c.Remove("carol")
		c.Add("carol")

		Expect(c.UserIDs()).To(ConsistOf("carol"))
		Expect(c.Total()).To(Equal(1))
	})
})

var _ = Describe("Broadcast", func() {
	It("goes on after a user it couldn't send to", func() {
		var sent []string
		dropped := service.Broadcast([]string{"alice", "stuck", "bob"}, func(uid string) bool {
			sent = append(sent, uid)
			return uid != "stuck"
		})

		Expect(sent).To(Equal([]string{"alice", "stuck", "bob"}))
		Expect(dropped).To(Equal(1))
	})

	It("relies on TryPublish not blocking on a client that doesn't read", func() {
		server := sse.New()
		server.BufferSize = 1
		server.CreateStream("alice")

		w := &stuckWriter{header: http.Header{}, release: make(chan struct{})}
		ctx, cancel := context.WithCancel(context.Background())
		served := make(chan struct{})
		go func() {
			defer close(served)
			server.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/?stream=alice", nil).WithContext(ctx))
		}()
		DeferCleanup(func() {
			cancel()
			close(w.release)
			<-served
			server.Close()
		})

		// Publish would block once the buffers of the stuck client and of the stream are full
		dropped := make(chan int)
		go func() {
			n := 0
			for range 1000 {
				if !server.TryPublish("alice", &sse.Event{Data: []byte("x")}) {
					n++
				}
			}
			dropped <- n
		}()

		Eventually(dropped, 5*time.Second).Should(Receive(BeNumerically(">", 0)))
	})
})
