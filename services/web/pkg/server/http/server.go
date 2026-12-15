package http

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"

	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/opencloud-eu/opencloud/reva/pkg/events/stream"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"go-micro.dev/v4"

	"github.com/opencloud-eu/opencloud/pkg/cors"
	"github.com/opencloud-eu/opencloud/pkg/generators"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/pkg/middleware"
	natspkg "github.com/opencloud-eu/opencloud/pkg/nats"
	"github.com/opencloud-eu/opencloud/pkg/registry"
	"github.com/opencloud-eu/opencloud/pkg/service/http"
	"github.com/opencloud-eu/opencloud/pkg/version"
	"github.com/opencloud-eu/opencloud/services/web/pkg/announcement"
	"github.com/opencloud-eu/opencloud/services/web/pkg/apps"
	"github.com/opencloud-eu/opencloud/services/web/pkg/clientreload"
	svc "github.com/opencloud-eu/opencloud/services/web/pkg/service/v0"
)

var (
	// _customAppsEndpoint path is used to make app artifacts available by the web service.
	_customAppsEndpoint = "/assets/apps"
)

// Server initializes the http service and server.
func Server(opts ...Option) (http.Service, error) {
	options := newOptions(opts...)

	service, err := http.NewService(
		http.TLSConfig(options.Config.HTTP.TLS),
		http.Logger(options.Logger),
		http.Namespace(options.Namespace),
		http.Name("web"),
		http.Version(version.GetString()),
		http.Address(options.Config.HTTP.Addr),
		http.Context(options.Context),
		http.Flags(options.Flags...),
		http.TraceProvider(options.TraceProvider),
	)
	if err != nil {
		options.Logger.Error().
			Err(err).
			Msg("Error initializing http service")
		return http.Service{}, fmt.Errorf("could not initialize http service: %w", err)
	}

	gatewaySelector, err := pool.GatewaySelector(
		options.Config.GatewayAddress,
		pool.WithRegistry(registry.GetRegistry()),
		pool.WithTracerProvider(options.TraceProvider),
	)
	if err != nil {
		return http.Service{}, err
	}

	assets, err := newAssetFSs(options.Config.Asset, options.Logger)
	if err != nil {
		return http.Service{}, err
	}
	appsFS, coreFS, themeFS := assets.apps, assets.core, assets.themes

	// build and inject the list of applications into the config
	for _, application := range apps.List(options.Logger, options.Config.Apps, appsFS.Secondary().IOFS(), appsFS.Primary().IOFS()) {
		options.Config.Web.Config.ExternalApps = append(
			options.Config.Web.Config.ExternalApps,
			application.ToExternal(path.Join(options.Config.HTTP.Root, _customAppsEndpoint)),
		)
	}

	// NATS JetStream key-value store for runtime managed web settings, e.g. the announcement banner.
	// Connect eagerly and fail fast: an unreachable store means the feature would be broken, so a
	// clear startup error is preferable to silently degrading.
	natsConn, err := nats.Connect(
		strings.Join(options.Config.Store.Nodes, ","),
		natspkg.Secure(options.Config.Store.EnableTLS, options.Config.Store.TLSInsecure, options.Config.Store.TLSRootCACertificate),
		nats.UserInfo(options.Config.Store.AuthUsername, options.Config.Store.AuthPassword),
	)
	if err != nil {
		return http.Service{}, fmt.Errorf("could not connect to nats for the announcement store: %w", err)
	}
	js, err := jetstream.New(natsConn)
	if err != nil {
		return http.Service{}, fmt.Errorf("could not create jetstream context for the announcement store: %w", err)
	}
	kv, err := js.KeyValue(options.Context, options.Config.Store.Database)
	if err != nil {
		if !errors.Is(err, jetstream.ErrBucketNotFound) {
			return http.Service{}, fmt.Errorf("could not open the announcement store bucket %q: %w", options.Config.Store.Database, err)
		}
		if kv, err = js.CreateKeyValue(options.Context, jetstream.KeyValueConfig{Bucket: options.Config.Store.Database}); err != nil {
			return http.Service{}, fmt.Errorf("could not create the announcement store bucket %q: %w", options.Config.Store.Database, err)
		}
	}
	announcementStore := announcement.NewStore(kv)
	// config.json is requested often, keep the announcement in memory instead of reading it each time
	if err := announcementStore.Watch(options.Context); err != nil {
		options.Logger.Warn().Err(err).Msg("could not watch the announcement, config.json reads it from the store for every request")
	}

	// the event bus carries the client-reload events to the sse service, which passes them on
	// to the web clients. Connecting retries for up to 15 minutes, so it runs in the background:
	// the web service serves the web client meanwhile, and the clients pick up changes with their
	// own checks or the next page load.
	publisher := &clientreload.LazyPublisher{}

	spreadPolicy, closeSpreadPolicy, err := clientreload.NewSpreadPolicy(options.Config, options.Logger)
	if err != nil {
		// the fixed spread still works
		options.Logger.Warn().Err(err).Msg("could not connect to nats to count the sse connections, using the fixed spread")
	}
	go func() {
		<-options.Context.Done()
		closeSpreadPolicy()
	}()

	// the fingerprint goes with every config.json, so that a web client knows which state it
	// loaded, and into the events of the startup check
	coreIndex, err := fs.ReadFile(coreFS.IOFS(), "index.html")
	if err != nil {
		// without the index the fingerprint misses new web builds, but config changes still count
		options.Logger.Warn().Err(err).Msg("could not read the index.html of the web core assets")
	}
	fingerprint, err := clientreload.NewFingerprint(options.Config, version.GetString(), coreIndex)
	if err != nil {
		return http.Service{}, fmt.Errorf("could not compute the fingerprint of the web configuration: %w", err)
	}

	var coordinator *clientreload.Coordinator
	if options.Config.ClientReload.OnChange {
		coordinator = clientreload.NewCoordinator(clientreload.CoordinatorOptions{
			KV:          kv,
			Publisher:   publisher,
			Logger:      options.Logger,
			Fingerprint: fingerprint,
			Delay:       options.Config.ClientReload.Delay,
			Spread:      spreadPolicy,
			PurgeKey:    newKeyPurger(options.Context, js, options.Config.Store.Database, options.Logger),
		})
	}

	go func() {
		eventStream, err := stream.NatsFromConfig(
			generators.GenerateConnectionName(options.Config.Service.Name, generators.NTypeBus),
			false,
			stream.NatsConfig(options.Config.Events),
		)
		if err != nil {
			options.Logger.Error().Err(err).Msg("could not connect to the event bus, the web clients won't be told about changes")
			return
		}
		publisher.Set(clientreload.NewStreamPublisher(eventStream))
		if coordinator != nil {
			coordinator.Run(options.Context)
		}
	}()

	handle, err := svc.NewService(
		svc.Logger(options.Logger),
		svc.CoreFS(coreFS.IOFS()),
		svc.AppFS(appsFS.IOFS()),
		svc.ThemeFS(themeFS),
		svc.AnnouncementStore(announcementStore),
		svc.Publisher(publisher),
		svc.SpreadPolicy(spreadPolicy),
		svc.Fingerprint(fingerprint.Page),
		svc.AppsHTTPEndpoint(_customAppsEndpoint),
		svc.Config(options.Config),
		svc.GatewaySelector(gatewaySelector),
		svc.Middleware(
			chimiddleware.RequestID,
			chimiddleware.Compress(5),
			middleware.NoCache,
			middleware.Version(
				options.Config.Service.Name,
				version.GetString(),
			),
			middleware.Logger(
				options.Logger,
			),
			middleware.Cors(
				cors.Logger(options.Logger),
				cors.AllowedOrigins(options.Config.HTTP.CORS.AllowedOrigins),
				cors.AllowedMethods(options.Config.HTTP.CORS.AllowedMethods),
				cors.AllowedHeaders(options.Config.HTTP.CORS.AllowedHeaders),
				cors.AllowCredentials(options.Config.HTTP.CORS.AllowCredentials),
			),
		),
		svc.TraceProvider(options.TraceProvider),
	)

	if err != nil {
		return http.Service{}, err
	}

	{
		handle = svc.NewInstrument(handle, options.Metrics)
		handle = svc.NewLogging(handle, options.Logger)
	}

	if err := micro.RegisterHandler(service.Server(), handle); err != nil {
		return http.Service{}, err
	}

	return service, nil
}

// newKeyPurger returns a function that removes a key of the bucket completely, delete markers
// included. The key-value API can only do that for the whole bucket at once. Without access to
// the stream of the bucket, it returns nil and no markers are removed.
func newKeyPurger(ctx context.Context, js jetstream.JetStream, bucket string, logger log.Logger) func(context.Context, string) error {
	kvStream, err := js.Stream(ctx, "KV_"+bucket)
	if err != nil {
		logger.Debug().Err(err).Str("bucket", bucket).Msg("could not open the stream of the bucket, old delete markers stay")
		return nil
	}
	return func(ctx context.Context, key string) error {
		return kvStream.Purge(ctx, jetstream.WithPurgeSubject("$KV."+bucket+"."+key))
	}
}
