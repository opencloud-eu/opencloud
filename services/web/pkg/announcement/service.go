package announcement

import (
	"encoding/json"
	"net/http"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	permissionsapi "github.com/cs3org/go-cs3apis/cs3/permissions/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	"github.com/pkg/errors"

	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/web/pkg/clientreload"
)

// _permission is the settings permission required to read and manage the announcement.
const _permission = "Announcement.ReadWrite"

// _maxBodySize caps the announcement request body. The info text is Markdown and ends up in
// the public config.json that every client loads on bootstrap, so it must stay small.
const _maxBodySize = 50 << 10 // 50 KiB

// ServiceOptions defines the options to configure the Service.
type ServiceOptions struct {
	logger          log.Logger
	store           *Store
	gatewaySelector pool.Selectable[gateway.GatewayAPIClient]
	publisher       clientreload.Publisher
}

// WithLogger sets the logger.
func (o ServiceOptions) WithLogger(l log.Logger) ServiceOptions {
	o.logger = l
	return o
}

// WithStore sets the announcement store.
func (o ServiceOptions) WithStore(s *Store) ServiceOptions {
	o.store = s
	return o
}

// WithGatewaySelector sets the gateway selector.
func (o ServiceOptions) WithGatewaySelector(gws pool.Selectable[gateway.GatewayAPIClient]) ServiceOptions {
	o.gatewaySelector = gws
	return o
}

// WithPublisher sets the publisher that tells the web clients about a changed announcement.
// Without one, clients only see the change when they load config.json again.
func (o ServiceOptions) WithPublisher(p clientreload.Publisher) ServiceOptions {
	o.publisher = p
	return o
}

// validate validates the input parameters.
func (o ServiceOptions) validate() error {
	if o.store == nil {
		return errors.New("store is required")
	}

	if o.gatewaySelector == nil {
		return errors.New("gatewaySelector is required")
	}

	return nil
}

// Service exposes the http handlers to manage the announcement.
type Service struct {
	logger          log.Logger
	store           *Store
	gatewaySelector pool.Selectable[gateway.GatewayAPIClient]
	publisher       clientreload.Publisher
}

// NewService initializes a new Service.
func NewService(options ServiceOptions) (Service, error) {
	if err := options.validate(); err != nil {
		return Service{}, err
	}

	return Service{
		logger:          options.logger,
		store:           options.store,
		gatewaySelector: options.gatewaySelector,
		publisher:       options.publisher,
	}, nil
}

// logError logs a server-side error together with the request id, so it can be correlated with
// the request log line emitted by the logging middleware.
func (s Service) logError(r *http.Request, err error, msg string) {
	s.logger.Error().Err(err).Str(log.RequestIDString, r.Header.Get("X-Request-ID")).Msg(msg)
}

// Get returns the full stored announcement (including disabled ones) for management.
func (s Service) Get(w http.ResponseWriter, r *http.Request) {
	gatewayClient, err := s.gatewaySelector.Next()
	if err != nil {
		s.logError(r, err, "could not select next gateway client")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	user, ok := revactx.ContextGetUser(r.Context())
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	rsp, err := gatewayClient.CheckPermission(r.Context(), &permissionsapi.CheckPermissionRequest{
		Permission: _permission,
		SubjectRef: &permissionsapi.SubjectReference{
			Spec: &permissionsapi.SubjectReference_UserId{
				UserId: user.GetId(),
			},
		},
	})
	if err != nil {
		s.logError(r, err, "could not check permission")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if rsp.GetStatus().GetCode() != rpc.Code_CODE_OK {
		w.WriteHeader(http.StatusForbidden)
		return
	}

	a, err := s.store.Get(r.Context())
	if err != nil {
		s.logError(r, err, "could not read announcement from store")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(a); err != nil {
		s.logError(r, err, "could not encode announcement")
		w.WriteHeader(http.StatusInternalServerError)
	}
}

// Set persists the announcement provided in the request body.
func (s Service) Set(w http.ResponseWriter, r *http.Request) {
	gatewayClient, err := s.gatewaySelector.Next()
	if err != nil {
		s.logError(r, err, "could not select next gateway client")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	user, ok := revactx.ContextGetUser(r.Context())
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	rsp, err := gatewayClient.CheckPermission(r.Context(), &permissionsapi.CheckPermissionRequest{
		Permission: _permission,
		SubjectRef: &permissionsapi.SubjectReference{
			Spec: &permissionsapi.SubjectReference_UserId{
				UserId: user.GetId(),
			},
		},
	})
	if err != nil {
		s.logError(r, err, "could not check permission")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if rsp.GetStatus().GetCode() != rpc.Code_CODE_OK {
		w.WriteHeader(http.StatusForbidden)
		return
	}

	var body Announcement
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, _maxBodySize)).Decode(&body); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	// an announcement without a banner text is nothing to show, so remove it entirely
	if body.BannerText == "" {
		if err := s.store.Delete(r.Context()); err != nil {
			s.logError(r, err, "could not delete announcement from store")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
	} else if err := s.store.Set(r.Context(), body); err != nil {
		s.logError(r, err, "could not write announcement to store")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	s.notifyClients(r, body)

	w.WriteHeader(http.StatusNoContent)
}

// notifyClients tells the web clients about the changed announcement. The change is saved
// already, so a failure is only logged: clients still get it with the next config.json.
func (s Service) notifyClients(r *http.Request, a Announcement) {
	if s.publisher == nil {
		return
	}

	ev := clientreload.Event{Mode: clientreload.ModeAnnouncement, Announcement: a.Live()}
	if err := s.publisher.Publish(r.Context(), ev); err != nil {
		s.logError(r, err, "could not tell the web clients about the changed announcement")
	}
}
