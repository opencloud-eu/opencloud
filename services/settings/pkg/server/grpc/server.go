package grpc

import (
	"context"
	"fmt"

	permissions "github.com/cs3org/go-cs3apis/cs3/permissions/v1beta1"
	"github.com/opencloud-eu/opencloud/pkg/service/grpc"
	"github.com/opencloud-eu/opencloud/pkg/version"
	settingssvc "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/services/settings/v0"
	"go-micro.dev/v4/api"
	"go-micro.dev/v4/server"
)

// Server initializes a new go-micro service ready to run
func Server(opts ...Option) (grpc.Service, error) {
	options := newOptions(opts...)

	service, err := grpc.NewServiceWithClient(
		options.Config.GrpcClient,
		grpc.TLSEnabled(options.Config.GRPC.TLS.Enabled),
		grpc.TLSCert(
			options.Config.GRPC.TLS.Cert,
			options.Config.GRPC.TLS.Key,
		),
		grpc.Logger(options.Logger),
		grpc.Name(options.Name),
		grpc.Version(version.GetString()),
		grpc.Address(options.Config.GRPC.Addr),
		grpc.Namespace(options.Config.GRPC.Namespace),
		grpc.Context(options.Context),
		grpc.TraceProvider(options.TraceProvider),
	)
	if err != nil {
		return grpc.Service{}, fmt.Errorf("error creating settings service: %w", err)
	}

	handle := options.ServiceHandler
	if err := settingssvc.RegisterBundleServiceHandler(service.Server(), handle); err != nil {
		return grpc.Service{}, fmt.Errorf("could not register Bundle service handler: %w", err)
	}
	if err := settingssvc.RegisterValueServiceHandler(service.Server(), handle); err != nil {
		return grpc.Service{}, fmt.Errorf("could not register Value service handler: %w", err)
	}
	if err := settingssvc.RegisterRoleServiceHandler(service.Server(), handle); err != nil {
		return grpc.Service{}, fmt.Errorf("could not register Role service handler: %w", err)
	}
	if err := settingssvc.RegisterPermissionServiceHandler(service.Server(), handle); err != nil {
		return grpc.Service{}, fmt.Errorf("could not register Permission service handler: %w", err)
	}

	if err := RegisterCS3PermissionsServiceHandler(service.Server(), handle); err != nil {
		return grpc.Service{}, fmt.Errorf("could not register CS3 Permission service handler: %w", err)
	}

	return service, nil
}

func RegisterCS3PermissionsServiceHandler(s server.Server, hdlr permissions.PermissionsAPIServer, opts ...server.HandlerOption) error {
	type permissionsService interface {
		CheckPermission(context.Context, *permissions.CheckPermissionRequest, *permissions.CheckPermissionResponse) error
	}
	type PermissionsAPI struct {
		permissionsService
	}
	h := &permissionsServiceHandler{hdlr}
	opts = append(opts, api.WithEndpoint(&api.Endpoint{
		Name:    "PermissionsService.Checkpermission",
		Path:    []string{"/api/v0/permissions/check-permission"},
		Method:  []string{"POST"},
		Handler: "rpc",
	}))
	return s.Handle(s.NewHandler(&PermissionsAPI{h}, opts...))
}

type permissionsServiceHandler struct {
	api permissions.PermissionsAPIServer
}

func (h *permissionsServiceHandler) CheckPermission(ctx context.Context, req *permissions.CheckPermissionRequest, res *permissions.CheckPermissionResponse) error {
	r, err := h.api.CheckPermission(ctx, req)
	if r != nil {
		*res = *r
	}
	return err
}
