// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package service_test

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"time"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	"github.com/go-chi/chi/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/sse/pkg/config"
	"github.com/opencloud-eu/opencloud/services/sse/pkg/service"
)

var _ = Describe("HandleSSE", func() {
	It("ends its keepalive goroutine with the connection", func() {
		ch := make(chan events.Event)
		DeferCleanup(func() { close(ch) })
		s, err := service.NewSSE(&config.Config{KeepAliveInterval: 5 * time.Millisecond}, log.NopLogger(), ch, chi.NewMux())
		Expect(err).ToNot(HaveOccurred())

		connect := func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer cancel()
			ctx = revactx.ContextSetUser(ctx, &userpb.User{Id: &userpb.UserId{OpaqueId: "alice"}})
			req := httptest.NewRequest(http.MethodGet, "/sse", nil).WithContext(ctx)
			s.HandleSSE(httptest.NewRecorder(), req)
		}

		// the first connection creates the stream of the user, which stays
		connect()
		time.Sleep(50 * time.Millisecond)
		baseline := runtime.NumGoroutine()

		for range 20 {
			connect()
		}

		// before the fix, every connection left one goroutine behind
		Eventually(runtime.NumGoroutine, 2*time.Second, 20*time.Millisecond).Should(BeNumerically("<=", baseline+2))
	})
})

var _ = Describe("ListenForEvents", func() {
	It("sends broadcasts to every connected user, in order, and counts the connections", func() {
		ch := make(chan events.Event)
		DeferCleanup(func() { close(ch) })
		s, err := service.NewSSE(&config.Config{}, log.NopLogger(), ch, chi.NewMux())
		Expect(err).ToNot(HaveOccurred())

		// the user comes from the query here; in production the proxy authenticates it
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user := &userpb.User{Id: &userpb.UserId{OpaqueId: r.URL.Query().Get("user")}}
			s.HandleSSE(w, r.WithContext(revactx.ContextSetUser(r.Context(), user)))
		}))
		DeferCleanup(server.Close)

		connect := func(user string) (*bufio.Scanner, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"?user="+user, nil)
			Expect(err).ToNot(HaveOccurred())
			resp, err := http.DefaultClient.Do(req)
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(func() { cancel(); _ = resp.Body.Close() })
			return bufio.NewScanner(resp.Body), cancel
		}
		// dataLines reads the data lines of the next n events
		dataLines := func(sc *bufio.Scanner, n int) []string {
			var lines []string
			for len(lines) < n && sc.Scan() {
				if line := sc.Text(); strings.HasPrefix(line, "data: ") {
					lines = append(lines, strings.TrimPrefix(line, "data: "))
				}
			}
			return lines
		}

		alice, _ := connect("alice")
		bob, disconnectBob := connect("bob")
		Eventually(s.ConnectionCount).Should(Equal(2))

		for _, msg := range []string{"first", "second"} {
			ch <- events.Event{Event: events.BroadcastSSE{Type: "client-reload", Message: []byte(msg)}}
		}

		Expect(dataLines(alice, 2)).To(Equal([]string{"first", "second"}))
		Expect(dataLines(bob, 2)).To(Equal([]string{"first", "second"}))

		disconnectBob()
		Eventually(s.ConnectionCount).Should(Equal(1))
	})
})
