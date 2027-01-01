// Copyright 2018-2023 CERN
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

package ocmcore

import (
	"context"
	"fmt"
	"time"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	ocmcore "github.com/cs3org/go-cs3apis/cs3/ocm/core/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	providerpb "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	typespb "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/events/stream"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/share"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/share/repository/registry"
	ocmuser "github.com/opencloud-eu/opencloud/reva/pkg/ocm/user"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils/cfg"
	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

func init() {
	rgrpc.Register("ocmcore", New)
}

// EventOptions are the configurable options for events
type EventOptions struct {
	Endpoint             string `mapstructure:"natsaddress"`
	Cluster              string `mapstructure:"natsclusterid"`
	TLSInsecure          bool   `mapstructure:"tlsinsecure"`
	TLSRootCACertificate string `mapstructure:"tlsrootcacertificate"`
	EnableTLS            bool   `mapstructure:"enabletls"`
	AuthUsername         string `mapstructure:"authusername"`
	AuthPassword         string `mapstructure:"authpassword"`
}

type config struct {
	Driver  string                            `mapstructure:"driver"`
	Drivers map[string]map[string]interface{} `mapstructure:"drivers"`
	Events  EventOptions                      `mapstructure:"events"`
}

type service struct {
	conf        *config
	repo        share.Repository
	eventStream events.Stream
	log         *zerolog.Logger
}

func (c *config) ApplyDefaults() {
	if c.Driver == "" {
		c.Driver = "json"
	}
}

func (s *service) Register(ss *grpc.Server) {
	ocmcore.RegisterOcmCoreAPIServer(ss, s)
}

func getShareRepository(c *config) (share.Repository, error) {
	if f, ok := registry.NewFuncs[c.Driver]; ok {
		return f(c.Drivers[c.Driver])
	}
	return nil, errtypes.NotFound(fmt.Sprintf("driver not found: %s", c.Driver))
}

// New creates a new ocm core svc.
func New(m map[string]interface{}, ss *grpc.Server, log *zerolog.Logger) (rgrpc.Service, error) {
	var c config
	if err := cfg.Decode(m, &c); err != nil {
		return nil, err
	}

	repo, err := getShareRepository(&c)
	if err != nil {
		return nil, err
	}

	service := &service{
		conf: &c,
		repo: repo,
		log:  log,
	}

	if c.Events.Endpoint != "" {
		es, err := stream.NatsFromConfig("ocmcore-handler", false, stream.NatsConfig(c.Events))
		if err != nil {
			return nil, err
		}
		service.eventStream = es
	}

	return service, nil
}

func (s *service) Close() error {
	return nil
}

func (s *service) UnprotectedEndpoints() []string {
	return []string{
		ocmcore.OcmCoreAPI_CreateOCMCoreShare_FullMethodName,
		ocmcore.OcmCoreAPI_UpdateOCMCoreShare_FullMethodName,
		ocmcore.OcmCoreAPI_DeleteOCMCoreShare_FullMethodName,
	}
}

// CreateOCMCoreShare is called when an OCM request comes into this reva instance from.
func (s *service) CreateOCMCoreShare(ctx context.Context, req *ocmcore.CreateOCMCoreShareRequest) (*ocmcore.CreateOCMCoreShareResponse, error) {
	if req.ShareType != ocm.ShareType_SHARE_TYPE_USER {
		return nil, errtypes.NotSupported("share type not supported")
	}

	now := &typespb.Timestamp{
		Seconds: uint64(time.Now().Unix()),
	}

	share, err := s.repo.StoreReceivedShare(ctx, &ocm.ReceivedShare{
		RemoteShareId: req.ResourceId,
		Name:          req.Name,
		Grantee: &providerpb.Grantee{
			Type: providerpb.GranteeType_GRANTEE_TYPE_USER,
			Id: &providerpb.Grantee_UserId{
				UserId: req.ShareWith,
			},
		},
		ResourceType: req.ResourceType,
		ShareType:    req.ShareType,
		Owner:        req.Owner,
		Creator:      req.Sender,
		Protocols:    req.Protocols,
		Ctime:        now,
		Mtime:        now,
		Expiration:   req.Expiration,
		State:        ocm.ShareState_SHARE_STATE_PENDING,
	})
	if err != nil {
		// TODO: identify errors
		return &ocmcore.CreateOCMCoreShareResponse{
			Status: status.NewInternal(ctx, err.Error()),
		}, nil
	}

	var permissions *providerpb.ResourcePermissions
	for _, p := range req.GetProtocols() {
		if p.GetWebdavOptions() != nil {
			permissions = p.GetWebdavOptions().GetPermissions().GetPermissions()
			break
		}
	}

	if s.eventStream != nil {
		if err := events.Publish(ctx, s.eventStream, events.OCMCoreShareCreated{
			ShareID:       share.Id.OpaqueId,
			Executant:     share.Creator,
			Sharer:        share.Creator,
			GranteeUserID: share.Grantee.GetUserId(),
			ItemID:        share.RemoteShareId,
			ResourceName:  share.Name,
			CTime:         share.Ctime,
			Permissions:   permissions,
		}); err != nil {
			s.log.Error().Err(err).
				Msg("failed to publish the ocmcore share created event")
		}
	}

	return &ocmcore.CreateOCMCoreShareResponse{
		Status:  status.NewOK(ctx),
		Id:      share.Id.OpaqueId,
		Created: share.Ctime,
	}, nil
}

// notifiedShare returns the share that a notification is about. With a sender it has to be a share of that
// server, and the caller has to be the service that verified the sender. Notifications in the old format
// don't say who sent them, they name the grantee instead.
func (s *service) notifiedShare(ctx context.Context, o *typespb.Opaque, id string) (*ocm.ReceivedShare, error) {
	if sender := utils.ReadPlainFromOpaque(o, "sender"); sender != "" {
		if u, ok := ctxpkg.ContextGetUser(ctx); !ok || u.GetId().GetType() != userpb.UserType_USER_TYPE_SERVICE {
			return nil, errtypes.PermissionDenied("only for the service account")
		}
		return s.repo.GetReceivedShareBySender(ctx, sender, id)
	}
	grantee := utils.ReadPlainFromOpaque(o, "grantee")
	if grantee == "" {
		return nil, errtypes.UserRequired("missing remote user id in a metadata")
	}
	user := &userpb.User{Id: ocmuser.DecodeRemoteUserFederatedID(&userpb.UserId{OpaqueId: grantee})}
	return s.repo.GetReceivedShare(ctx, user, &ocm.ShareReference{Spec: &ocm.ShareReference_Id{Id: &ocm.ShareId{OpaqueId: id}}})
}

func (s *service) UpdateOCMCoreShare(ctx context.Context, req *ocmcore.UpdateOCMCoreShareRequest) (*ocmcore.UpdateOCMCoreShareResponse, error) {
	received, err := s.notifiedShare(ctx, req.GetOpaque(), req.GetOcmShareId())
	if err != nil {
		return &ocmcore.UpdateOCMCoreShareResponse{Status: status.NewStatusFromErrType(ctx, "error getting remote ocm share", err)}, nil
	}
	permissions, err := notifiedPermissions(req, received.GetResourceType() == providerpb.ResourceType_RESOURCE_TYPE_CONTAINER)
	if err != nil {
		return &ocmcore.UpdateOCMCoreShareResponse{Status: status.NewStatusFromErrType(ctx, "error updating remote ocm share", err)}, nil
	}
	protocols, changed := mergePermissions(received.GetProtocols(), permissions)
	if !changed {
		return &ocmcore.UpdateOCMCoreShareResponse{Status: status.NewOK(ctx)}, nil
	}
	_, err = s.repo.UpdateReceivedShare(ctx, &userpb.User{Id: received.GetGrantee().GetUserId()}, &ocm.ReceivedShare{
		Id: received.GetId(), Protocols: protocols,
	}, &fieldmaskpb.FieldMask{Paths: []string{"protocols"}})
	if err != nil {
		return &ocmcore.UpdateOCMCoreShareResponse{Status: status.NewStatusFromErrType(ctx, "error updating remote ocm share", err)}, nil
	}
	s.publish(ctx, events.OCMCoreShareUpdated{
		ShareID:      received.GetId().GetOpaqueId(),
		Executant:    received.GetCreator(),
		Sharer:       received.GetOwner(),
		Grantee:      received.GetGrantee().GetUserId(),
		ResourceName: received.GetName(),
		Permissions:  permissions.GetPermissions(),
		CTime:        utils.TSNow(),
	})
	return &ocmcore.UpdateOCMCoreShareResponse{Status: status.NewOK(ctx)}, nil
}

// notifiedPermissions returns the webdav permissions in a notification, or nil if there are none. The stored
// share says if it is a folder, since other servers call a folder a file as well.
func notifiedPermissions(req *ocmcore.UpdateOCMCoreShareRequest, folder bool) (*ocm.SharePermissions, error) {
	var names []string
	if utils.ReadJSONFromOpaque(req.GetOpaque(), "permissions", &names) == nil {
		return share.WebDAVPermissions(names, folder)
	}
	// the old format
	for _, p := range req.GetProtocols() {
		if wd := p.GetWebdavOptions(); wd != nil {
			if rights := wd.GetPermissions().GetPermissions(); folder && rights.GetInitiateFileUpload() && !rights.GetCreateContainer() {
				rights.CreateContainer, rights.Move, rights.Delete = true, true, true
			}
			return wd.GetPermissions(), nil
		}
	}
	return nil, nil
}

// mergePermissions replaces only the webdav permissions, so a notification cannot replace the uri, the
// shared secret or other protocols of the stored share. It also tells if anything changed.
func mergePermissions(stored []*ocm.Protocol, permissions *ocm.SharePermissions) (protocols []*ocm.Protocol, changed bool) {
	for _, p := range stored {
		if wd := p.GetWebdavOptions(); wd != nil && permissions != nil && !proto.Equal(wd.GetPermissions(), permissions) {
			p = proto.CloneOf(p)
			p.GetWebdavOptions().Permissions = permissions
			changed = true
		}
		protocols = append(protocols, p)
	}
	return protocols, changed
}

func (s *service) DeleteOCMCoreShare(ctx context.Context, req *ocmcore.DeleteOCMCoreShareRequest) (*ocmcore.DeleteOCMCoreShareResponse, error) {
	received, err := s.notifiedShare(ctx, req.GetOpaque(), req.GetId())
	if err != nil {
		return &ocmcore.DeleteOCMCoreShareResponse{Status: status.NewStatusFromErrType(ctx, "error getting remote ocm share", err)}, nil
	}
	err = s.repo.DeleteReceivedShare(ctx, &userpb.User{Id: received.GetGrantee().GetUserId()}, &ocm.ShareReference{
		Spec: &ocm.ShareReference_Id{Id: received.GetId()},
	})
	if err != nil {
		return &ocmcore.DeleteOCMCoreShareResponse{Status: status.NewStatusFromErrType(ctx, "error deleting remote ocm share", err)}, nil
	}
	s.publish(ctx, events.OCMCoreShareDelete{
		ShareID:      received.GetId().GetOpaqueId(),
		Executant:    received.GetCreator(),
		Sharer:       received.GetOwner(),
		Grantee:      received.GetGrantee().GetUserId(),
		ResourceName: received.GetName(),
		CTime:        utils.TSNow(),
	})
	return &ocmcore.DeleteOCMCoreShareResponse{Status: status.NewOK(ctx)}, nil
}

func (s *service) publish(ctx context.Context, ev any) {
	if s.eventStream == nil {
		return
	}
	if err := events.Publish(ctx, s.eventStream, ev); err != nil {
		s.log.Error().Err(err).Type("event", ev).Msg("failed to publish the ocmcore event")
	}
}
