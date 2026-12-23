// Copyright 2018-2021 CERN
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

package rgrpc

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"sort"
	"sync"
	"time"

	"github.com/go-viper/mapstructure/v2"
	grpc_middleware "github.com/grpc-ecosystem/go-grpc-middleware"
	"github.com/opencloud-eu/opencloud/reva/internal/grpc/interceptors/appctx"
	"github.com/opencloud-eu/opencloud/reva/internal/grpc/interceptors/auditctx"
	"github.com/opencloud-eu/opencloud/reva/internal/grpc/interceptors/auth"
	"github.com/opencloud-eu/opencloud/reva/internal/grpc/interceptors/log"
	"github.com/opencloud-eu/opencloud/reva/internal/grpc/interceptors/recovery"
	"github.com/opencloud-eu/opencloud/reva/internal/grpc/interceptors/token"
	"github.com/opencloud-eu/opencloud/reva/internal/grpc/interceptors/useragent"
	"github.com/opencloud-eu/opencloud/reva/pkg/sharedconf"
	rtrace "github.com/opencloud-eu/opencloud/reva/pkg/trace"
	"github.com/pkg/errors"
	"github.com/rs/zerolog"
	mtls "go-micro.dev/v4/util/tls"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/reflection"
)

// interceptorCloseTimeout bounds how long the shutdown waits for one interceptor to close, e.g. to flush a buffer.
var interceptorCloseTimeout = 5 * time.Second

// UnaryInterceptors is a map of registered unary grpc interceptors.
var UnaryInterceptors = map[string]NewUnaryInterceptor{}

// NewUnaryInterceptor is the type that unary interceptors need to register.
// The returned io.Closer, which may be nil, is closed when the server is stopped, after the gRPC server stopped.
type NewUnaryInterceptor func(m map[string]interface{}) (grpc.UnaryServerInterceptor, int, io.Closer, error)

// RegisterUnaryInterceptor registers a new unary interceptor.
func RegisterUnaryInterceptor(name string, newFunc NewUnaryInterceptor) {
	UnaryInterceptors[name] = newFunc
}

// Services is a map of service name and its new function.
var Services = map[string]NewService{}

// Register registers a new gRPC service with name and new function.
func Register(name string, newFunc NewService) {
	Services[name] = newFunc
}

// NewService is the function that gRPC services need to register at init time.
// It returns an io.Closer to close the service and a list of service endpoints that need to be unprotected.
type NewService func(conf map[string]interface{}, ss *grpc.Server, log *zerolog.Logger) (Service, error)

// Service represents a grpc service.
type Service interface {
	Register(ss *grpc.Server)
	io.Closer
	UnprotectedEndpoints() []string
}

type unaryInterceptorTriple struct {
	Name        string
	Priority    int
	Interceptor grpc.UnaryServerInterceptor
}

type tlsSettings struct {
	Enabled         bool   `mapstructure:"enabled"`
	CertificateFile string `mapstructure:"certificate"`
	KeyFile         string `mapstructure:"key"`
	tlsConfig       *tls.Config
}

type config struct {
	Network          string                            `mapstructure:"network"`
	Address          string                            `mapstructure:"address"`
	TLSSettings      tlsSettings                       `mapstructure:"tls_settings"`
	Services         map[string]map[string]interface{} `mapstructure:"services"`
	Interceptors     map[string]map[string]interface{} `mapstructure:"interceptors"`
	EnableReflection bool                              `mapstructure:"enable_reflection"`
}

func (c *config) init() {
	if c.Network == "" {
		c.Network = "tcp"
	}

	if c.Address == "" {
		c.Address = sharedconf.GetGatewaySVC("0.0.0.0:19000")
	}
}

// Server is a gRPC server.
type Server struct {
	s              *grpc.Server
	conf           *config
	listener       net.Listener
	log            zerolog.Logger
	tracerProvider trace.TracerProvider
	services       map[string]Service
	// interceptorClosers holds what the interceptors need closed when the server is stopped, e.g. to flush a buffer
	interceptorClosers map[string]io.Closer
	// servicesMu guards the swap of services and interceptorClosers in cleanupServices: Stop and GracefulStop may
	// run at the same time, e.g. when a graceful stop takes too long
	servicesMu sync.Mutex
	// cleanupMu serializes cleanupServices, so that a caller returns only once the services and interceptors are closed
	cleanupMu sync.Mutex
}

// NewServer returns a new Server.
func NewServer(m interface{}, log zerolog.Logger, tp trace.TracerProvider) (*Server, error) {
	var err error
	conf := &config{}
	if err := mapstructure.Decode(m, conf); err != nil {
		return nil, err
	}

	conf.init()

	if conf.TLSSettings.Enabled {
		var cert tls.Certificate
		switch {
		case conf.TLSSettings.CertificateFile == "" && conf.TLSSettings.KeyFile == "":
			// Generate a self-signed server certificate on the fly. This requires the clients
			// to connect with InsecureSkipVerify.
			subj := []string{conf.Address}
			if host, _, err := net.SplitHostPort(conf.Address); err == nil && host != "" {
				subj = []string{host}
			}

			log.Warn().Str("address", conf.Address).Str("network", conf.Network).
				Msg("No server certificate configured. Generating a temporary self-signed certificate")

			cert, err = mtls.Certificate(subj...)
			if err != nil {
				return nil, err
			}
		default:
			cert, err = tls.LoadX509KeyPair(
				conf.TLSSettings.CertificateFile,
				conf.TLSSettings.KeyFile,
			)
			if err != nil {
				return nil, err
			}
		}
		conf.TLSSettings.tlsConfig = &tls.Config{Certificates: []tls.Certificate{cert}}
	}

	server := &Server{
		conf:               conf,
		log:                log,
		tracerProvider:     tp,
		services:           map[string]Service{},
		interceptorClosers: map[string]io.Closer{},
	}

	return server, nil
}

// Start starts the server. It closes ln when it returns, also when it fails before serving.
func (s *Server) Start(ln net.Listener) error {
	if err := s.registerServices(); err != nil {
		// Serve closes the listener when it returns. Close it here as well, so that a restart of the server can
		// listen on the same address again, and close the services that were created before the error.
		// https://github.com/opencloud-eu/reva/issues/1173
		_ = ln.Close()
		s.cleanupServices()
		err = errors.Wrap(err, "unable to register services")
		return err
	}

	s.listener = ln
	s.log.Info().Msgf("grpc server listening at %s:%s", s.Network(), s.Address())
	err := s.s.Serve(s.listener)
	if err != nil {
		err = errors.Wrap(err, "serve failed")
		return err
	}
	return nil
}

func (s *Server) isInterceptorEnabled(name string) bool {
	for k := range s.conf.Interceptors {
		if k == name {
			return true
		}
	}
	return false
}

func (s *Server) isServiceEnabled(svcName string) bool {
	for key := range Services {
		if key == svcName {
			return true
		}
	}
	return false
}

func (s *Server) registerServices() error {
	for svcName := range s.conf.Services {
		if s.isServiceEnabled(svcName) {
			newFunc := Services[svcName]
			svc, err := newFunc(s.conf.Services[svcName], s.s, &s.log)
			if err != nil {
				return errors.Wrapf(err, "rgrpc: grpc service %s could not be started,", svcName)
			}
			s.services[svcName] = svc
			s.log.Info().Msgf("rgrpc: grpc service enabled: %s", svcName)
		} else {
			message := fmt.Sprintf("rgrpc: grpc service %s does not exist", svcName)
			return errors.New(message)
		}
	}

	// obtain list of unprotected endpoints
	unprotected := []string{}
	for _, svc := range s.services {
		unprotected = append(unprotected, svc.UnprotectedEndpoints()...)
	}

	opts, err := s.getInterceptors(unprotected)
	if err != nil {
		return err
	}

	if s.conf.TLSSettings.tlsConfig != nil {
		opts = append(opts, grpc.Creds(credentials.NewTLS(s.conf.TLSSettings.tlsConfig)))
	}
	opts = append(opts, grpc.KeepaliveParams(keepalive.ServerParameters{
		MaxConnectionAge: GetMaxConnectionAge(), // this forces clients to reconnect after 30 seconds, triggering a new DNS lookup to pick up new IPs
	}))

	grpcServer := grpc.NewServer(opts...)

	for _, svc := range s.services {
		svc.Register(grpcServer)
	}

	if s.conf.EnableReflection {
		s.log.Info().Msg("rgrpc: grpc server reflection enabled")
		reflection.Register(grpcServer)
	}

	s.s = grpcServer

	return nil
}

// TODO(labkode): make closing with deadline.
func (s *Server) cleanupServices() {
	// a concurrent caller waits here until the running cleanup has finished, so that the process doesn't exit
	// while the interceptors are still flushing
	s.cleanupMu.Lock()
	defer s.cleanupMu.Unlock()

	// forget the services and interceptors before closing them, so that a Stop at the same time or later doesn't
	// close them again
	s.servicesMu.Lock()
	services := s.services
	s.services = map[string]Service{}
	interceptorClosers := s.interceptorClosers
	s.interceptorClosers = map[string]io.Closer{}
	s.servicesMu.Unlock()

	for name, svc := range services {
		if err := svc.Close(); err != nil {
			s.log.Error().Err(err).Msgf("error closing service %q", name)
		} else {
			s.log.Info().Msgf("service %q correctly closed", name)
		}
	}

	// the interceptors are closed after the services, as a service may still use them until it is closed
	for name, c := range interceptorClosers {
		s.closeInterceptor(name, c)
	}
}

// closeInterceptor closes c, and gives up waiting for it after interceptorCloseTimeout.
func (s *Server) closeInterceptor(name string, c io.Closer) {
	// buffered, so that the goroutine can finish when nobody waits for it anymore
	done := make(chan error, 1)
	go func() { done <- c.Close() }()

	select {
	case err := <-done:
		if err != nil {
			s.log.Error().Err(err).Msgf("error closing interceptor %q", name)
		} else {
			s.log.Info().Msgf("interceptor %q correctly closed", name)
		}
	case <-time.After(interceptorCloseTimeout):
		s.log.Error().Msgf("interceptor %q not closed within %s, buffered data may be lost", name, interceptorCloseTimeout)
	}
}

// Stop stops the server.
func (s *Server) Stop() error {
	// the gRPC server is only created by Start, and not at all when the services failed to register
	if s.s != nil {
		s.s.Stop()
	}
	s.cleanupServices()
	return nil
}

// GracefulStop gracefully stops the server.
func (s *Server) GracefulStop() error {
	// the gRPC server is only created by Start, and not at all when the services failed to register
	if s.s != nil {
		s.s.GracefulStop()
	}
	s.cleanupServices()
	return nil
}

// Network returns the network type.
func (s *Server) Network() string {
	return s.conf.Network
}

// Address returns the network address.
func (s *Server) Address() string {
	return s.conf.Address
}

func (s *Server) getInterceptors(unprotected []string) ([]grpc.ServerOption, error) {
	unaryTriples := []*unaryInterceptorTriple{}
	for name, newFunc := range UnaryInterceptors {
		if s.isInterceptorEnabled(name) {
			inter, prio, closer, err := newFunc(s.conf.Interceptors[name])
			if err != nil {
				err = errors.Wrapf(err, "rgrpc: error creating unary interceptor: %s,", name)
				return nil, err
			}
			if closer != nil {
				// keep it right away, so that a later failure doesn't leak it: Start closes it with the services
				s.servicesMu.Lock()
				s.interceptorClosers[name] = closer
				s.servicesMu.Unlock()
			}
			triple := &unaryInterceptorTriple{
				Name:        name,
				Priority:    prio,
				Interceptor: inter,
			}
			unaryTriples = append(unaryTriples, triple)
		}
	}

	// sort unary triples
	sort.SliceStable(unaryTriples, func(i, j int) bool {
		return unaryTriples[i].Priority < unaryTriples[j].Priority
	})

	authUnary, err := auth.NewUnary(s.conf.Interceptors["auth"], unprotected, s.tracerProvider)
	if err != nil {
		return nil, errors.Wrap(err, "rgrpc: error creating unary auth interceptor")
	}

	unaryInterceptors := []grpc.UnaryServerInterceptor{
		appctx.NewUnary(s.log, s.tracerProvider),
		token.NewUnary(),
		useragent.NewUnary(),
		auditctx.NewUnary(),
		log.NewUnary(),
		recovery.NewUnary(),
		authUnary,
	}

	for _, t := range unaryTriples {
		unaryInterceptors = append(unaryInterceptors, t.Interceptor)
		s.log.Info().Msgf("rgrpc: chaining grpc unary interceptor %s with priority %d", t.Name, t.Priority)
	}

	unaryChain := grpc_middleware.ChainUnaryServer(unaryInterceptors...)

	authStream, err := auth.NewStream(s.conf.Interceptors["auth"], unprotected, s.tracerProvider)
	if err != nil {
		return nil, errors.Wrap(err, "rgrpc: error creating stream auth interceptor")
	}

	streamInterceptors := []grpc.StreamServerInterceptor{
		appctx.NewStream(s.log, s.tracerProvider),
		token.NewStream(),
		useragent.NewStream(),
		auditctx.NewStream(),
		log.NewStream(),
		recovery.NewStream(),
		authStream,
	}

	streamChain := grpc_middleware.ChainStreamServer(streamInterceptors...)

	opts := []grpc.ServerOption{
		grpc.StatsHandler(otelgrpc.NewServerHandler(
			otelgrpc.WithTracerProvider(s.tracerProvider),
			otelgrpc.WithPropagators(rtrace.Propagator))),
		grpc.UnaryInterceptor(unaryChain),
		grpc.StreamInterceptor(streamChain),
	}

	return opts, nil
}
