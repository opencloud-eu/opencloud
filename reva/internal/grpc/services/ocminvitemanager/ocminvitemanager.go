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

package ocminvitemanager

import (
	"context"
	"strings"
	"sync"
	"time"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	invitepb "github.com/cs3org/go-cs3apis/cs3/ocm/invite/v1beta1"
	rpcv1beta1 "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/internal/http/services/ocmd"
	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/events/stream"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/client"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/invite"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/invite/repository/registry"
	ocmuser "github.com/opencloud-eu/opencloud/reva/pkg/ocm/user"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/sharedconf"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils/cfg"
	"github.com/pkg/errors"
	"github.com/rs/zerolog"
	"google.golang.org/grpc"
)

func init() {
	rgrpc.Register("ocminvitemanager", New)
}

type config struct {
	Driver            string                            `mapstructure:"driver"`
	Drivers           map[string]map[string]interface{} `mapstructure:"drivers"`
	TokenExpiration   string                            `mapstructure:"token_expiration"`
	OCMClientTimeout  int                               `mapstructure:"ocm_timeout"`
	OCMClientInsecure bool                              `mapstructure:"ocm_insecure"`
	SigningKey        string                            `mapstructure:"signing_key" docs:";Path of the Ed25519 private key (PKCS#8 PEM) that signs OCM requests. Empty turns signing off."`
	GatewaySVC        string                            `mapstructure:"gatewaysvc"       validate:"required"`
	ProviderDomain    string                            `mapstructure:"provider_domain"  validate:"required" docs:"The same domain registered in the provider authorizer"`
	Events            stream.NatsConfig                 `mapstructure:"events"`

	tokenExpiration time.Duration
}

type service struct {
	conf            *config
	repo            invite.Repository
	removeMu        sync.Mutex
	ocmClient       *client.OCMClient
	discovery       *ocmd.NotificationDiscovery
	gatewaySelector *pool.Selector[gateway.GatewayAPIClient]
	eventStream     events.Stream
}

func (c *config) ApplyDefaults() {
	if c.Driver == "" {
		c.Driver = "json"
	}
	if c.TokenExpiration == "" {
		c.TokenExpiration = "24h"
	}
	if c.OCMClientTimeout == 0 {
		c.OCMClientTimeout = 10
	}

	c.GatewaySVC = sharedconf.GetGatewaySVC(c.GatewaySVC)
}

func (s *service) Register(ss *grpc.Server) {
	invitepb.RegisterInviteAPIServer(ss, s)
}

func getInviteRepository(c *config) (invite.Repository, error) {
	if f, ok := registry.NewFuncs[c.Driver]; ok {
		return f(c.Drivers[c.Driver])
	}
	return nil, errtypes.NotFound("driver not found: " + c.Driver)
}

// New creates a new OCM invite manager svc.
func New(m map[string]interface{}, ss *grpc.Server, _ *zerolog.Logger) (rgrpc.Service, error) {
	var c config
	if err := cfg.Decode(m, &c); err != nil {
		return nil, err
	}

	p, err := time.ParseDuration(c.TokenExpiration)
	if err != nil {
		return nil, err
	}
	c.tokenExpiration = p

	repo, err := getInviteRepository(&c)
	if err != nil {
		return nil, err
	}

	ocmClient, err := client.New(&client.Config{
		Timeout:    time.Duration(c.OCMClientTimeout) * time.Second,
		Insecure:   c.OCMClientInsecure,
		SigningKey: c.SigningKey,
	})
	if err != nil {
		return nil, err
	}

	gatewaySelector, err := pool.GatewaySelector(c.GatewaySVC)
	if err != nil {
		return nil, err
	}

	service := &service{
		conf:      &c,
		repo:      repo,
		ocmClient: ocmClient,
		discovery: &ocmd.NotificationDiscovery{
			Client:          ocmd.NewClient(time.Duration(c.OCMClientTimeout)*time.Second, c.OCMClientInsecure),
			GatewaySelector: gatewaySelector,
			Signs:           c.SigningKey != "",
		},
		gatewaySelector: gatewaySelector,
	}
	if c.Events.Endpoint != "" {
		service.eventStream, err = stream.NatsFromConfig("ocminvitemanager-handler", false, c.Events)
		if err != nil {
			return nil, err
		}
	}
	return service, nil
}

func (s *service) Close() error {
	return nil
}

func (s *service) UnprotectedEndpoints() []string {
	return []string{"/cs3.ocm.invite.v1beta1.InviteAPI/AcceptInvite", "/cs3.ocm.invite.v1beta1.InviteAPI/GetAcceptedUser"}
}

func (s *service) GenerateInviteToken(ctx context.Context, req *invitepb.GenerateInviteTokenRequest) (*invitepb.GenerateInviteTokenResponse, error) {
	user := ctxpkg.ContextMustGetUser(ctx)
	token := CreateToken(s.conf.tokenExpiration, user.GetId(), req.Description)

	if err := s.repo.AddToken(ctx, token); err != nil {
		return &invitepb.GenerateInviteTokenResponse{
			Status: status.NewInternal(ctx, "error generating invite token"),
		}, nil
	}

	return &invitepb.GenerateInviteTokenResponse{
		Status:      status.NewOK(ctx),
		InviteToken: token,
	}, nil
}

func (s *service) ListInviteTokens(ctx context.Context, req *invitepb.ListInviteTokensRequest) (*invitepb.ListInviteTokensResponse, error) {
	user := ctxpkg.ContextMustGetUser(ctx)
	tokens, err := s.repo.ListTokens(ctx, user.Id)
	if err != nil {
		return &invitepb.ListInviteTokensResponse{
			Status: status.NewInternal(ctx, "error listing tokens"),
		}, nil
	}
	return &invitepb.ListInviteTokensResponse{
		Status:       status.NewOK(ctx),
		InviteTokens: tokens,
	}, nil
}

func (s *service) ForwardInvite(ctx context.Context, req *invitepb.ForwardInviteRequest) (*invitepb.ForwardInviteResponse, error) {
	user := ctxpkg.ContextMustGetUser(ctx)

	ocmEndpoint, err := ocmd.GetOCMEndpoint(req.GetOriginSystemProvider())
	if err != nil {
		return nil, err
	}

	if req.GetOriginSystemProvider().Domain == s.conf.ProviderDomain {
		return &invitepb.ForwardInviteResponse{
			Status: status.NewInvalid(ctx, "can not accept an invite from the same instance"),
		}, nil
	}

	// Accept the invitation on the remote OCM provider
	remoteUser, err := s.ocmClient.InviteAccepted(ctx, ocmEndpoint, &client.InviteAcceptedRequest{
		Token:             req.InviteToken.GetToken(),
		RecipientProvider: s.conf.ProviderDomain,
		// The UserID is only a string here. To not lose the IDP information we use the LocalUserFederatedID encoding
		// i.e. UserID@IDP
		UserID: ocmuser.FormatOCMUser(user.GetId()),
		Email:  user.GetMail(),
		Name:   user.GetDisplayName(),
	})
	if err != nil {
		switch {
		case errors.Is(err, client.ErrTokenInvalid):
			return &invitepb.ForwardInviteResponse{
				Status: status.NewInvalid(ctx, "token not valid"),
			}, nil
		case errors.Is(err, client.ErrTokenNotFound):
			return &invitepb.ForwardInviteResponse{
				Status: status.NewNotFound(ctx, "token not found"),
			}, nil
		case errors.Is(err, client.ErrUserAlreadyAccepted):
			return &invitepb.ForwardInviteResponse{
				Status: status.NewAlreadyExists(ctx, err, err.Error()),
			}, nil
		case errors.Is(err, client.ErrServiceNotTrusted):
			return &invitepb.ForwardInviteResponse{
				Status: status.NewPermissionDenied(ctx, err, err.Error()),
			}, nil
		default:
			return &invitepb.ForwardInviteResponse{
				Status: status.NewInternal(ctx, err.Error()),
			}, nil
		}
	}

	// create a link between the user that accepted the share (in ctx)
	// and the remote one (the initiator), so at the end of the invitation workflow they
	// know each other

	// remoteUser.UserID is the federated ID (just a string), to get a unique CS3 userid
	// we're using the provider domain as the IDP part of the ID
	remoteUserID := &userpb.UserId{
		Type:     userpb.UserType_USER_TYPE_FEDERATED,
		Idp:      req.GetOriginSystemProvider().Domain,
		OpaqueId: remoteUser.UserID,
	}

	// we need to use a unique identifier for federated users
	remoteUserID = ocmuser.LocalUserFederatedID(remoteUserID, "")

	if err := s.repo.AddRemoteUser(ctx, user.Id, &userpb.User{
		Id:          remoteUserID,
		Mail:        remoteUser.Email,
		DisplayName: remoteUser.Name,
	}); err != nil {
		if errors.Is(err, invite.ErrUserAlreadyAccepted) {
			return &invitepb.ForwardInviteResponse{
				Status: status.NewAlreadyExists(ctx, err, err.Error()),
			}, nil
		}
		return &invitepb.ForwardInviteResponse{
			Status: status.NewInternal(ctx, err.Error()),
		}, nil
	}

	return &invitepb.ForwardInviteResponse{
		Status:      status.NewOK(ctx),
		UserId:      remoteUserID,
		Email:       remoteUser.Email,
		DisplayName: remoteUser.Name,
	}, nil
}

func (s *service) AcceptInvite(ctx context.Context, req *invitepb.AcceptInviteRequest) (*invitepb.AcceptInviteResponse, error) {
	token, err := s.repo.GetToken(ctx, req.InviteToken.Token)
	if err != nil {
		if errors.Is(err, invite.ErrTokenNotFound) {
			return &invitepb.AcceptInviteResponse{
				Status: status.NewNotFound(ctx, "token not found"),
			}, nil
		}
		return &invitepb.AcceptInviteResponse{
			Status: status.NewInternal(ctx, err.Error()),
		}, nil
	}

	if !isTokenValid(token) {
		return &invitepb.AcceptInviteResponse{
			Status: status.NewInvalid(ctx, "token is not valid"),
		}, nil
	}

	initiator, err := s.getUserInfo(ctx, token.UserId)
	if err != nil {
		return &invitepb.AcceptInviteResponse{
			Status: status.NewInternal(ctx, err.Error()),
		}, nil
	}

	remoteUser := req.GetRemoteUser()
	// we need to use a unique identifier for federated users
	remoteUser.Id = ocmuser.LocalUserFederatedID(remoteUser.Id, "")

	if err := s.repo.AddRemoteUser(ctx, token.GetUserId(), remoteUser); err != nil {
		if !errors.Is(err, invite.ErrUserAlreadyAccepted) {
			// skip error if user was already accepted
			return &invitepb.AcceptInviteResponse{
				Status: status.NewInternal(ctx, err.Error()),
			}, nil
		}
	}

	return &invitepb.AcceptInviteResponse{
		Status:      status.NewOK(ctx),
		UserId:      initiator.GetId(),
		Email:       initiator.Mail,
		DisplayName: initiator.DisplayName,
	}, nil
}

// userNotFoundError is the unchanged message of the gateway, AcceptInvite passes it on.
type userNotFoundError string

func (e userNotFoundError) Error() string { return string(e) }

func (s *service) getUserInfo(ctx context.Context, id *userpb.UserId) (*userpb.User, error) {
	gw, err := s.gatewaySelector.Next()
	if err != nil {
		return nil, nil
	}
	res, err := gw.GetUser(ctx, &userpb.GetUserRequest{
		UserId: id,
	})
	if err != nil {
		return nil, err
	}
	if res.Status.Code == rpcv1beta1.Code_CODE_NOT_FOUND {
		return nil, userNotFoundError(res.Status.Message)
	}
	if res.Status.Code != rpcv1beta1.Code_CODE_OK {
		return nil, errors.New(res.Status.Message)
	}

	return res.User, nil
}

func isTokenValid(token *invitepb.InviteToken) bool {
	return time.Now().Unix() < int64(token.Expiration.Seconds)
}

func (s *service) GetAcceptedUser(ctx context.Context, req *invitepb.GetAcceptedUserRequest) (*invitepb.GetAcceptedUserResponse, error) {
	user, ok := getUserFilter(ctx, req)
	if !ok {
		return &invitepb.GetAcceptedUserResponse{
			Status: status.NewInvalidArg(ctx, "user not found"),
		}, nil
	}
	remoteUser, err := s.repo.GetRemoteUser(ctx, user.GetId(), req.GetRemoteUserId())
	if err != nil {
		return &invitepb.GetAcceptedUserResponse{
			Status: status.NewStatusFromErrType(ctx, "error fetching remote user details", err),
		}, nil
	}

	return &invitepb.GetAcceptedUserResponse{
		Status:     status.NewOK(ctx),
		RemoteUser: remoteUser,
	}, nil
}

func getUserFilter(ctx context.Context, req *invitepb.GetAcceptedUserRequest) (*userpb.User, bool) {
	user, ok := ctxpkg.ContextGetUser(ctx)
	if ok {
		return user, true
	}

	if req.Opaque == nil || req.Opaque.Map == nil {
		return nil, false
	}

	v, ok := req.Opaque.Map["user-filter"]
	if !ok {
		return nil, false
	}

	var u userpb.UserId
	if err := utils.UnmarshalJSONToProtoV1(v.Value, &u); err != nil {
		return nil, false
	}
	return &userpb.User{Id: &u}, true
}

func (s *service) FindAcceptedUsers(ctx context.Context, req *invitepb.FindAcceptedUsersRequest) (*invitepb.FindAcceptedUsersResponse, error) {
	user := ctxpkg.ContextMustGetUser(ctx)
	acceptedUsers, err := s.repo.FindRemoteUsers(ctx, user.GetId(), req.GetFilter())
	if err != nil {
		return &invitepb.FindAcceptedUsersResponse{
			Status: status.NewInternal(ctx, "error finding remote users: "+err.Error()),
		}, nil
	}

	return &invitepb.FindAcceptedUsersResponse{
		Status:        status.NewOK(ctx),
		AcceptedUsers: acceptedUsers,
	}, nil
}

func (s *service) DeleteAcceptedUser(ctx context.Context, req *invitepb.DeleteAcceptedUserRequest) (*invitepb.DeleteAcceptedUserResponse, error) {
	owner := ctxpkg.ContextMustGetUser(ctx).GetId()
	target := utils.ReadPlainFromOpaque(req.GetOpaque(), "target")
	if target != "" {
		// the remote user removed the contact, only the service account that verified the notification may say so
		if owner.GetType() != userpb.UserType_USER_TYPE_SERVICE {
			return &invitepb.DeleteAcceptedUserResponse{
				Status: status.NewPermissionDenied(ctx, nil, "only for the service account"),
			}, nil
		}
		owner = ocmuser.DecodeRemoteUserFederatedID(&userpb.UserId{OpaqueId: target})
		if owner.OpaqueId != target {
			// Look up the local ID without trusting the issuer supplied by the peer.
			owner.Idp = ""
			local, err := s.getUserInfo(ctx, owner)
			if errors.As(err, new(userNotFoundError)) {
				return &invitepb.DeleteAcceptedUserResponse{Status: status.NewOK(ctx)}, nil
			}
			if err != nil || local.GetId() == nil {
				return &invitepb.DeleteAcceptedUserResponse{Status: status.NewInternal(ctx, "error looking up local user")}, nil
			}
			owner = local.GetId()
			if ocmuser.FormatOCMUser(owner) != target {
				return &invitepb.DeleteAcceptedUserResponse{Status: status.NewOK(ctx)}, nil
			}
		}
	}
	removed, err := s.removeContact(ctx, owner, req.GetRemoteUserId())
	if err != nil {
		return &invitepb.DeleteAcceptedUserResponse{
			Status: status.NewStatusFromErrType(ctx, "error deleting remote user", err),
		}, nil
	}
	if removed != nil && target == "" && s.conf.SigningKey != "" {
		// the user doesn't have to wait for the other server
		go s.notifyRemoval(context.WithoutCancel(ctx), owner, removed)
	}
	if removed != nil && target != "" && s.eventStream != nil {
		if err := events.Publish(ctx, s.eventStream, events.OCMContactRemoved{Executant: removed, Recipient: owner, Timestamp: utils.TSNow()}); err != nil {
			appctx.GetLogger(ctx).Error().Err(err).Msg("failed to publish the ocm contact removed event")
		}
	}

	return &invitepb.DeleteAcceptedUserResponse{
		Status: status.NewOK(ctx),
	}, nil
}

// removeContact returns the stored ID of the removed contact, or nil if there was none.
func (s *service) removeContact(ctx context.Context, owner, remote *userpb.UserId) (*userpb.UserId, error) {
	s.removeMu.Lock()
	defer s.removeMu.Unlock()

	contacts, err := s.repo.FindRemoteUsers(ctx, owner, "")
	if err != nil {
		return nil, err
	}
	var match *userpb.UserId
	for _, c := range contacts {
		if !sameContact(c.GetId(), remote) {
			continue
		}
		if match != nil {
			return nil, errtypes.BadRequest("ambiguous contact, specify the provider")
		}
		match = c.GetId()
	}
	if match == nil {
		return nil, nil
	}
	if err := s.repo.DeleteRemoteUser(ctx, owner, match); err != nil {
		return nil, err
	}
	return match, nil
}

func sameContact(stored, requested *userpb.UserId) bool {
	return stored.GetOpaqueId() == requested.GetOpaqueId() &&
		(requested.GetIdp() == "" || strings.EqualFold(stored.GetIdp(), requested.GetIdp()))
}

// notifyRemoval tells the server of remote that owner removed the contact.
func (s *service) notifyRemoval(ctx context.Context, owner, remote *userpb.UserId) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(s.conf.OCMClientTimeout)*time.Second)
	defer cancel()
	ocmEndpoint, standard, err := s.discovery.Endpoint(ctx, remote.GetIdp())
	if err == nil && standard {
		err = s.ocmClient.NotifyRemote(ctx, ocmEndpoint, &client.NotificationRequest{
			NotificationType: ocmd.CONTACT_REMOVED,
			SenderDomain:     s.conf.ProviderDomain,
			ShareType:        "user",
			Notification: &client.Notification{User: &client.NotificationUser{
				UserID:       ocmuser.FormatOCMUser(owner) + "@" + s.conf.ProviderDomain,
				TargetUserID: ocmuser.FormatOCMUser(remote),
			}},
		})
	}
	if err != nil {
		appctx.GetLogger(ctx).Info().Err(err).Str("server", remote.GetIdp()).Msg("error notifying the server of a removed contact")
	}
}
