// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package service_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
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
