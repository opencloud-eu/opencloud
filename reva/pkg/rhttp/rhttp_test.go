// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package rhttp_test

import (
	"errors"
	"io/fs"
	"net"
	"net/http"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/reva/pkg/rhttp"
	"github.com/opencloud-eu/opencloud/reva/pkg/rhttp/global"
	"github.com/rs/zerolog"
	"go.opentelemetry.io/otel/trace/noop"

	_ "github.com/opencloud-eu/opencloud/reva/internal/http/interceptors/auth/token/strategy/header"
	_ "github.com/opencloud-eu/opencloud/reva/internal/http/interceptors/auth/tokenwriter/strategy/header"
	_ "github.com/opencloud-eu/opencloud/reva/pkg/token/manager/jwt"
)

// testService counts how often it is closed.
type testService struct {
	closed int
}

func (s *testService) Handler() http.Handler { return http.NotFoundHandler() }
func (s *testService) Prefix() string        { return "rhttp-test-ok" }
func (s *testService) Close() error          { s.closed++; return nil }
func (s *testService) Unprotected() []string { return nil }

var (
	okService      *testService
	errFailingTest = errors.New("failing on purpose")
)

func init() {
	global.Register("rhttp-test-ok", func(map[string]interface{}, *zerolog.Logger) (global.Service, error) {
		okService = &testService{}
		return okService, nil
	})
	global.Register("rhttp-test-failing", func(map[string]interface{}, *zerolog.Logger) (global.Service, error) {
		return nil, errFailingTest
	})
	global.RegisterMiddleware("rhttp-test-failing", func(map[string]interface{}) (global.Middleware, int, error) {
		return nil, 0, errFailingTest
	})
}

// https://github.com/opencloud-eu/reva/issues/1173
var _ = Describe("Server", func() {
	var ln net.Listener

	newServer := func(conf map[string]interface{}) *rhttp.Server {
		s, err := rhttp.New(conf, zerolog.Nop(), noop.NewTracerProvider())
		Expect(err).ToNot(HaveOccurred())
		return s
	}

	BeforeEach(func() {
		okService = nil
		var err error
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = ln.Close() })
	})

	Context("when a service fails to start", func() {
		var s *rhttp.Server

		BeforeEach(func() {
			s = newServer(map[string]interface{}{
				"services": map[string]interface{}{"rhttp-test-failing": map[string]interface{}{}},
			})
			Expect(s.Start(ln)).To(MatchError(errFailingTest))
		})

		It("closes the listener, so that the address can be listened on again", func() {
			again, err := net.Listen("tcp", ln.Addr().String())
			Expect(err).ToNot(HaveOccurred())
			Expect(again.Close()).To(Succeed())
		})

		It("can be stopped", func() {
			Expect(s.Stop()).To(Succeed())
		})

		It("can be stopped gracefully", func() {
			Expect(s.GracefulStop()).To(Succeed())
		})
	})

	Context("when the certificate can't be loaded", func() {
		It("closes the listener, so that the address can be listened on again", func() {
			missing := filepath.Join(GinkgoT().TempDir(), "missing.pem")
			s := newServer(map[string]interface{}{
				"certfile": missing,
				"keyfile":  missing,
				"middlewares": map[string]interface{}{"auth": map[string]interface{}{
					"token_manager":  "jwt",
					"token_managers": map[string]interface{}{"jwt": map[string]interface{}{"secret": "rhttp-test-secret"}},
				}},
			})
			Expect(s.Start(ln)).To(MatchError(fs.ErrNotExist))

			again, err := net.Listen("tcp", ln.Addr().String())
			Expect(err).ToNot(HaveOccurred())
			Expect(again.Close()).To(Succeed())
		})
	})

	Context("when the server fails to start after it created a service", func() {
		It("closes the service once", func() {
			s := newServer(map[string]interface{}{
				"services":    map[string]interface{}{"rhttp-test-ok": map[string]interface{}{}},
				"middlewares": map[string]interface{}{"rhttp-test-failing": map[string]interface{}{}},
			})
			Expect(s.Start(ln)).To(MatchError(errFailingTest))
			Expect(okService).ToNot(BeNil())
			Expect(okService.closed).To(Equal(1))

			Expect(s.GracefulStop()).To(Succeed())
			Expect(okService.closed).To(Equal(1))
		})
	})
})
