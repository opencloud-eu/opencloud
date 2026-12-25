package http

import (
	"fmt"

	stdhttp "net/http"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/opencloud-eu/opencloud/pkg/account"
	"github.com/opencloud-eu/opencloud/pkg/cors"
	"github.com/opencloud-eu/opencloud/pkg/generators"
	"github.com/opencloud-eu/opencloud/pkg/middleware"
	natspkg "github.com/opencloud-eu/opencloud/pkg/nats"
	"github.com/opencloud-eu/opencloud/pkg/service/http"
	"github.com/opencloud-eu/opencloud/pkg/sseconnections"
	"github.com/opencloud-eu/opencloud/pkg/tracing"
	"github.com/opencloud-eu/opencloud/pkg/version"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	svc "github.com/opencloud-eu/opencloud/services/sse/pkg/service"
	"github.com/riandyrn/otelchi"
	"go-micro.dev/v4"
)

// Service is the service interface
type Service any

// Server initializes the http service and server.
func Server(opts ...Option) (http.Service, error) {
	options := newOptions(opts...)

	service, err := http.NewService(
		http.TLSConfig(options.Config.HTTP.TLS),
		http.Logger(options.Logger),
		http.Namespace(options.Config.HTTP.Namespace),
		http.Name(options.Config.Service.Name),
		http.Version(version.GetString()),
		http.Address(options.Config.HTTP.Addr),
		http.Context(options.Context),
	)
	if err != nil {
		options.Logger.Error().
			Err(err).
			Msg("Error initializing http service")
		return http.Service{}, fmt.Errorf("could not initialize http service: %w", err)
	}

	accountUUID, err := middleware.ExtractAccountUUID(
		account.Logger(options.Logger),
		account.JWTSecret(options.Config.TokenManager.JWTSecret),
	)
	if err != nil {
		return http.Service{}, err
	}

	middlewares := []func(stdhttp.Handler) stdhttp.Handler{
		chimiddleware.RequestID,
		middleware.Version(
			options.Config.Service.Name,
			version.GetString(),
		),
		middleware.Logger(
			options.Logger,
		),
		accountUUID,
		middleware.Cors(
			cors.Logger(options.Logger),
			cors.AllowedOrigins(options.Config.HTTP.CORS.AllowedOrigins),
			cors.AllowedMethods(options.Config.HTTP.CORS.AllowedMethods),
			cors.AllowedHeaders(options.Config.HTTP.CORS.AllowedHeaders),
			cors.AllowCredentials(options.Config.HTTP.CORS.AllowCredentials),
		),
	}

	mux := chi.NewMux()
	mux.Use(middlewares...)

	mux.Use(
		otelchi.Middleware(
			"sse",
			otelchi.WithChiRoutes(mux),
			otelchi.WithTracerProvider(options.TracerProvider),
			otelchi.WithPropagators(tracing.GetPropagator()),
		),
	)

	ch, err := events.Consume(options.Consumer, "sse-"+uuid.New().String(), options.RegisteredEvents...)
	if err != nil {
		return http.Service{}, err
	}

	handle, err := svc.NewSSE(options.Config, options.Logger, ch, mux)
	if err != nil {
		return http.Service{}, err
	}

	// other services ask for the number of open connections, e.g. the web service to spread
	// the reloads of the web clients. Without the answer they fall back to their defaults.
	if err := respondToConnectionCount(options, handle); err != nil {
		options.Logger.Warn().Err(err).Msg("could not answer requests for the number of sse connections")
	}

	if err := micro.RegisterHandler(service.Server(), handle); err != nil {
		return http.Service{}, err
	}

	return service, nil
}

// respondToConnectionCount answers the requests for the number of open connections until the
// context of the service is done. It needs a connection of its own: the event bus is only
// available through the go-micro events interface, which offers no plain NATS request/reply.
func respondToConnectionCount(options Options, handle svc.SSE) error {
	cfg := options.Config.Events
	nc, err := nats.Connect(
		cfg.Endpoint,
		natspkg.Secure(cfg.EnableTLS, cfg.TLSInsecure, cfg.TLSRootCACertificate),
		nats.UserInfo(cfg.AuthUsername, cfg.AuthPassword),
		nats.Name(generators.GenerateConnectionName(options.Config.Service.Name, generators.NTypeBus)),
	)
	if err != nil {
		return err
	}
	if _, err := sseconnections.Respond(nc, handle.ConnectionCount); err != nil {
		nc.Close()
		return err
	}
	go func() {
		<-options.Context.Done()
		nc.Close()
	}()
	return nil
}
