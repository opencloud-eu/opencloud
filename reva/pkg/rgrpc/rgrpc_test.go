// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package rgrpc_test

import (
	"context"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc"
	"github.com/rs/zerolog"
	"go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	_ "github.com/opencloud-eu/opencloud/reva/pkg/token/manager/jwt"
)

// testService counts how often it is closed.
type testService struct {
	closed int
}

func (s *testService) Register(*grpc.Server)          {}
func (s *testService) Close() error                   { s.closed++; return nil }
func (s *testService) UnprotectedEndpoints() []string { return nil }

var (
	okService      *testService
	errFailingTest = errors.New("failing on purpose")
)

// blockingHealth is a health service whose Check blocks until its call is cancelled, to keep a graceful stop waiting.
type blockingHealth struct {
	healthpb.UnimplementedHealthServer
	called chan struct{}
}

func (h *blockingHealth) Check(ctx context.Context, _ *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	close(h.called)
	<-ctx.Done()
	return nil, ctx.Err()
}

// blockingService serves blockingHealth and counts how often it is closed.
type blockingService struct {
	testService
	health *blockingHealth
}

func (s *blockingService) Register(gs *grpc.Server) { healthpb.RegisterHealthServer(gs, s.health) }

// UnprotectedEndpoints lets the health check through the auth interceptor without a token.
func (s *blockingService) UnprotectedEndpoints() []string {
	return []string{healthpb.Health_Check_FullMethodName}
}

var blocking *blockingService

// testCloser counts how often it is closed. A Close blocks until block is closed, when block is set.
type testCloser struct {
	closed atomic.Int32
	block  chan struct{}
}

func (c *testCloser) Close() error {
	c.closed.Add(1)
	if c.block != nil {
		<-c.block
	}
	return nil
}

var closer *testCloser

// authInterceptorConf configures the auth interceptor, which every started server sets up, with a token manager.
var authInterceptorConf = map[string]interface{}{
	"token_manager":  "jwt",
	"token_managers": map[string]interface{}{"jwt": map[string]interface{}{"secret": "rgrpc-test-secret"}},
}

func init() {
	rgrpc.Register("rgrpc-test-blocking", func(map[string]interface{}, *grpc.Server, *zerolog.Logger) (rgrpc.Service, error) {
		// set up by the spec before Start, so that the spec reads it without a race
		return blocking, nil
	})
	rgrpc.Register("rgrpc-test-ok", func(map[string]interface{}, *grpc.Server, *zerolog.Logger) (rgrpc.Service, error) {
		okService = &testService{}
		return okService, nil
	})
	rgrpc.Register("rgrpc-test-failing", func(map[string]interface{}, *grpc.Server, *zerolog.Logger) (rgrpc.Service, error) {
		return nil, errFailingTest
	})
	rgrpc.RegisterUnaryInterceptor("rgrpc-test-failing", func(map[string]interface{}) (grpc.UnaryServerInterceptor, int, io.Closer, error) {
		return nil, 0, nil, errFailingTest
	})
	rgrpc.RegisterUnaryInterceptor("rgrpc-test-closer", func(map[string]interface{}) (grpc.UnaryServerInterceptor, int, io.Closer, error) {
		passThrough := func(ctx context.Context, req interface{}, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
			return handler(ctx, req)
		}
		// set up by the spec before Start, so that the spec reads it without a race
		return passThrough, 0, closer, nil
	})
}

var _ = Describe("Server", func() {
	var ln net.Listener

	newServer := func(conf map[string]interface{}) *rgrpc.Server {
		s, err := rgrpc.NewServer(conf, zerolog.Nop(), noop.NewTracerProvider())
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

	// https://github.com/opencloud-eu/reva/issues/1173
	Context("when a service fails to start", func() {
		var s *rgrpc.Server

		BeforeEach(func() {
			s = newServer(map[string]interface{}{
				"services": map[string]interface{}{"rgrpc-test-failing": map[string]interface{}{}},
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

	Context("when the server fails to start after it created a service", func() {
		It("closes the service once", func() {
			s := newServer(map[string]interface{}{
				"services":     map[string]interface{}{"rgrpc-test-ok": map[string]interface{}{}},
				"interceptors": map[string]interface{}{"rgrpc-test-failing": map[string]interface{}{}},
			})
			Expect(s.Start(ln)).To(MatchError(errFailingTest))
			Expect(okService).ToNot(BeNil())
			Expect(okService.closed).To(Equal(1))

			Expect(s.GracefulStop()).To(Succeed())
			Expect(okService.closed).To(Equal(1))
		})
	})

	Context("when the server started", func() {
		It("closes its services once when it is stopped gracefully", func() {
			s := newServer(map[string]interface{}{
				"services":     map[string]interface{}{"rgrpc-test-ok": map[string]interface{}{}},
				"interceptors": map[string]interface{}{"auth": authInterceptorConf},
			})
			done := make(chan error, 1)
			go func() { done <- s.Start(ln) }()

			// wait until the server serves: a client connection only gets ready once the gRPC server answered it
			conn, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
			Expect(err).ToNot(HaveOccurred())
			defer func() { _ = conn.Close() }()
			conn.Connect()
			Eventually(func() connectivity.State {
				conn.Connect()
				return conn.GetState()
			}).Should(Equal(connectivity.Ready))

			Expect(s.GracefulStop()).To(Succeed())
			Eventually(done).Should(Receive(BeNil()))
			Expect(okService.closed).To(Equal(1))

			Expect(s.Stop()).To(Succeed())
			Expect(okService.closed).To(Equal(1))
		})

		// cmd/revad/runtime's server.Stop calls Stop when GracefulStop takes too long, while GracefulStop still runs
		It("closes its services once when it is stopped while a graceful stop waits for a call", func() {
			blocking = &blockingService{health: &blockingHealth{called: make(chan struct{})}}
			s := newServer(map[string]interface{}{
				"services":     map[string]interface{}{"rgrpc-test-blocking": map[string]interface{}{}},
				"interceptors": map[string]interface{}{"auth": authInterceptorConf},
			})
			done := make(chan error, 1)
			go func() { done <- s.Start(ln) }()

			conn, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
			Expect(err).ToNot(HaveOccurred())
			defer func() { _ = conn.Close() }()
			go func() {
				// the call fails once the server stops: its error doesn't matter
				_, _ = healthpb.NewHealthClient(conn).Check(context.Background(), &healthpb.HealthCheckRequest{})
			}()
			Eventually(blocking.health.called).Should(BeClosed())

			graceful := make(chan error, 1)
			go func() { graceful <- s.GracefulStop() }()
			Consistently(graceful, 200*time.Millisecond).ShouldNot(Receive())

			Expect(s.Stop()).To(Succeed())
			Eventually(graceful).Should(Receive(BeNil()))
			Eventually(done).Should(Receive(BeNil()))
			Expect(blocking.closed).To(Equal(1))
		})
	})

	Context("when an interceptor has something to close", func() {
		closerConf := map[string]interface{}{
			"rgrpc-test-closer": map[string]interface{}{},
			"auth":              authInterceptorConf,
		}

		// waitServing waits until the server serves: a client connection only gets ready once the gRPC server answered it
		waitServing := func() {
			conn, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(func() { _ = conn.Close() })
			conn.Connect()
			Eventually(func() connectivity.State {
				conn.Connect()
				return conn.GetState()
			}).Should(Equal(connectivity.Ready))
		}

		BeforeEach(func() {
			closer = &testCloser{}
		})

		It("closes it once when the server is stopped gracefully", func() {
			s := newServer(map[string]interface{}{"interceptors": closerConf})
			done := make(chan error, 1)
			go func() { done <- s.Start(ln) }()
			waitServing()
			Expect(closer.closed.Load()).To(BeZero())

			Expect(s.GracefulStop()).To(Succeed())
			Eventually(done).Should(Receive(BeNil()))
			Expect(closer.closed.Load()).To(Equal(int32(1)))

			Expect(s.Stop()).To(Succeed())
			Expect(closer.closed.Load()).To(Equal(int32(1)))
		})

		It("closes it once, and only after the graceful stop, when the server is stopped while a graceful stop waits for a call", func() {
			blocking = &blockingService{health: &blockingHealth{called: make(chan struct{})}}
			s := newServer(map[string]interface{}{
				"services":     map[string]interface{}{"rgrpc-test-blocking": map[string]interface{}{}},
				"interceptors": closerConf,
			})
			done := make(chan error, 1)
			go func() { done <- s.Start(ln) }()

			conn, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(func() { _ = conn.Close() })
			go func() {
				// the call fails once the server stops: its error doesn't matter
				_, _ = healthpb.NewHealthClient(conn).Check(context.Background(), &healthpb.HealthCheckRequest{})
			}()
			Eventually(blocking.health.called).Should(BeClosed())

			graceful := make(chan error, 1)
			go func() { graceful <- s.GracefulStop() }()
			Consistently(graceful, 200*time.Millisecond).ShouldNot(Receive())
			Expect(closer.closed.Load()).To(BeZero())

			Expect(s.Stop()).To(Succeed())
			Eventually(graceful).Should(Receive(BeNil()))
			Eventually(done).Should(Receive(BeNil()))
			Expect(closer.closed.Load()).To(Equal(int32(1)))
		})

		It("makes a concurrent Stop and GracefulStop return only once it is closed", func() {
			closer.block = make(chan struct{})
			old := rgrpc.SetInterceptorCloseTimeout(10 * time.Second)
			DeferCleanup(func() { rgrpc.SetInterceptorCloseTimeout(old) })
			blocking = &blockingService{health: &blockingHealth{called: make(chan struct{})}}
			s := newServer(map[string]interface{}{
				"services":     map[string]interface{}{"rgrpc-test-blocking": map[string]interface{}{}},
				"interceptors": closerConf,
			})
			done := make(chan error, 1)
			go func() { done <- s.Start(ln) }()

			conn, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(func() { _ = conn.Close() })
			go func() {
				// the call fails once the server stops: its error doesn't matter
				_, _ = healthpb.NewHealthClient(conn).Check(context.Background(), &healthpb.HealthCheckRequest{})
			}()
			Eventually(blocking.health.called).Should(BeClosed())

			graceful := make(chan error, 1)
			go func() { graceful <- s.GracefulStop() }()
			Consistently(graceful, 200*time.Millisecond).ShouldNot(Receive())

			stopped := make(chan error, 1)
			go func() { stopped <- s.Stop() }()
			Eventually(closer.closed.Load).Should(Equal(int32(1)))

			// the interceptor still flushes: neither of them may return yet
			Consistently(graceful, 200*time.Millisecond).ShouldNot(Receive())
			Consistently(stopped, 200*time.Millisecond).ShouldNot(Receive())

			close(closer.block)
			Eventually(graceful).Should(Receive(BeNil()))
			Eventually(stopped).Should(Receive(BeNil()))
			Eventually(done).Should(Receive(BeNil()))
			Expect(closer.closed.Load()).To(Equal(int32(1)))
		})

		It("stops waiting for it after the close timeout", func() {
			closer.block = make(chan struct{})
			DeferCleanup(func() { close(closer.block) })
			old := rgrpc.SetInterceptorCloseTimeout(100 * time.Millisecond)
			DeferCleanup(func() { rgrpc.SetInterceptorCloseTimeout(old) })
			s := newServer(map[string]interface{}{"interceptors": closerConf})
			done := make(chan error, 1)
			go func() { done <- s.Start(ln) }()
			waitServing()

			start := time.Now()
			Expect(s.GracefulStop()).To(Succeed())
			Expect(time.Since(start)).To(BeNumerically("<", time.Second))
			Eventually(done).Should(Receive(BeNil()))
			Expect(closer.closed.Load()).To(Equal(int32(1)))
		})

		It("closes it once when the server fails to start after it created the interceptor", func() {
			s := newServer(map[string]interface{}{
				"interceptors": map[string]interface{}{
					"rgrpc-test-closer": map[string]interface{}{},
					// the auth interceptor is created after all the others
					"auth": map[string]interface{}{"token_manager": "rgrpc-test-missing"},
				},
			})
			Expect(s.Start(ln)).To(MatchError(ContainSubstring("token manager does not exist")))
			Expect(closer.closed.Load()).To(Equal(int32(1)))

			Expect(s.GracefulStop()).To(Succeed())
			Expect(closer.closed.Load()).To(Equal(int32(1)))
		})
	})
})
