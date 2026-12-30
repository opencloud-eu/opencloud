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

package ocmshareprovider

import (
	"context"
	"net/url"
	"path/filepath"
	"strings"
	"text/template"
	"time"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	providerpb "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	typespb "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/internal/http/services/ocmd"
	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/client"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/share"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/share/repository/registry"
	ocmuser "github.com/opencloud-eu/opencloud/reva/pkg/ocm/user"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/sharedconf"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/utils/walker"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils/cfg"
	"github.com/pkg/errors"
	"github.com/rs/zerolog"
	"google.golang.org/grpc"
)

func init() {
	rgrpc.Register("ocmshareprovider", New)
}

type config struct {
	Driver               string                            `mapstructure:"driver"`
	Drivers              map[string]map[string]interface{} `mapstructure:"drivers"`
	ClientTimeout        int                               `mapstructure:"client_timeout"`
	ClientInsecure       bool                              `mapstructure:"client_insecure"`
	SigningKey           string                            `mapstructure:"signing_key" docs:";Path of the Ed25519 private key (PKCS#8 PEM) that signs OCM requests. Empty turns signing off."`
	GatewaySVC           string                            `mapstructure:"gatewaysvc"      validate:"required"`
	ProviderDomain       string                            `mapstructure:"provider_domain" validate:"required" docs:"The same domain registered in the provider authorizer"`
	WebDAVEndpoint       string                            `mapstructure:"webdav_endpoint" validate:"required"`
	WebappTemplate       string                            `mapstructure:"webapp_template"`
	DisableNewUserShares bool                              `mapstructure:"disable_new_user_shares" docs:"false;Reject the creation of new federated shares. Existing shares are not affected."`
}

type service struct {
	conf            *config
	repo            share.Repository
	client          *client.OCMClient
	discovery       *ocmd.NotificationDiscovery
	gatewaySelector *pool.Selector[gateway.GatewayAPIClient]
	webappTmpl      *template.Template
	walker          walker.Walker
}

func (c *config) ApplyDefaults() {
	if c.Driver == "" {
		c.Driver = "json"
	}
	if c.ClientTimeout == 0 {
		c.ClientTimeout = 10
	}
	if c.WebappTemplate == "" {
		c.WebappTemplate = "https://cernbox.cern.ch/external/sciencemesh/{{.Token}}{relative-path-to-shared-resource}"
	}

	c.GatewaySVC = sharedconf.GetGatewaySVC(c.GatewaySVC)
}

func (s *service) Register(ss *grpc.Server) {
	ocm.RegisterOcmAPIServer(ss, s)
}

func getShareRepository(c *config) (share.Repository, error) {
	if f, ok := registry.NewFuncs[c.Driver]; ok {
		return f(c.Drivers[c.Driver])
	}
	return nil, errtypes.NotFound("driver not found: " + c.Driver)
}

// New creates a new ocm share provider svc.
func New(m map[string]interface{}, ss *grpc.Server, _ *zerolog.Logger) (rgrpc.Service, error) {
	var c config
	if err := cfg.Decode(m, &c); err != nil {
		return nil, err
	}

	repo, err := getShareRepository(&c)
	if err != nil {
		return nil, err
	}

	client, err := client.New(&client.Config{
		Timeout:    time.Duration(c.ClientTimeout) * time.Second,
		Insecure:   c.ClientInsecure,
		SigningKey: c.SigningKey,
	})
	if err != nil {
		return nil, err
	}

	gatewaySelector, err := pool.GatewaySelector(c.GatewaySVC)
	if err != nil {
		return nil, err
	}

	tpl, err := template.New("webapp_template").Parse(c.WebappTemplate)
	if err != nil {
		return nil, err
	}
	walker := walker.NewWalker(gatewaySelector)

	service := &service{
		conf:   &c,
		repo:   repo,
		client: client,
		discovery: &ocmd.NotificationDiscovery{
			Client:          ocmd.NewClient(time.Duration(c.ClientTimeout)*time.Second, c.ClientInsecure),
			GatewaySelector: gatewaySelector,
			Signs:           c.SigningKey != "",
		},
		gatewaySelector: gatewaySelector,
		webappTmpl:      tpl,
		walker:          walker,
	}

	return service, nil
}

func (s *service) Close() error {
	return nil
}

func (s *service) UnprotectedEndpoints() []string {
	return []string{"/cs3.sharing.ocm.v1beta1.OcmAPI/GetOCMShareByToken"}
}

func getResourceType(info *providerpb.ResourceInfo) string {
	switch info.GetType() {
	case providerpb.ResourceType_RESOURCE_TYPE_FILE:
		return "file"
	case providerpb.ResourceType_RESOURCE_TYPE_CONTAINER:
		return "folder"
	}
	return "unknown"
}

func (s *service) webdavURL(_ context.Context, share *ocm.Share) string {
	// the url is in the form of https://cernbox.cern.ch/remote.php/dav/ocm/token
	p, _ := url.JoinPath(s.conf.WebDAVEndpoint, "/dav/ocm", share.GetId().GetOpaqueId())
	return p
}

func (s *service) getWebdavProtocol(ctx context.Context, share *ocm.Share, m *ocm.AccessMethod_WebdavOptions) *ocmd.WebDAV {
	var perms []string
	if m.WebdavOptions.Permissions.InitiateFileDownload {
		perms = append(perms, "read")
	}
	if m.WebdavOptions.Permissions.InitiateFileUpload {
		perms = append(perms, "write")
	}

	return &ocmd.WebDAV{
		Permissions:  perms,
		URI:          s.webdavURL(ctx, share),
		SharedSecret: share.Token,
	}
}

func (s *service) getWebappProtocol(share *ocm.Share) *ocmd.Webapp {
	var b strings.Builder
	if err := s.webappTmpl.Execute(&b, share); err != nil {
		return nil
	}
	return &ocmd.Webapp{
		URITemplate: b.String(),
	}
}

func (s *service) getProtocols(ctx context.Context, share *ocm.Share) ocmd.Protocols {
	var p ocmd.Protocols
	for _, m := range share.AccessMethods {
		var newProtocol ocmd.Protocol
		switch t := m.Term.(type) {
		case *ocm.AccessMethod_WebdavOptions:
			newProtocol = s.getWebdavProtocol(ctx, share, t)
		case *ocm.AccessMethod_WebappOptions:
			newProtocol = s.getWebappProtocol(share)
		}
		if newProtocol != nil {
			p = append(p, newProtocol)
		}
	}
	return p
}

func (s *service) CreateOCMShare(ctx context.Context, req *ocm.CreateOCMShareRequest) (*ocm.CreateOCMShareResponse, error) {
	if s.conf.DisableNewUserShares {
		return &ocm.CreateOCMShareResponse{
			Status: status.NewPermissionDenied(ctx, nil, "creating new federated shares is disabled"),
		}, nil
	}

	gatewayClient, err := s.gatewaySelector.Next()
	if err != nil {
		return nil, err
	}
	statRes, err := gatewayClient.Stat(ctx, &providerpb.StatRequest{
		Ref: &providerpb.Reference{
			ResourceId: req.ResourceId,
		},
	})
	if err != nil {
		return nil, err
	}

	if statRes.Status.Code != rpc.Code_CODE_OK {
		if statRes.Status.Code == rpc.Code_CODE_NOT_FOUND {
			return &ocm.CreateOCMShareResponse{
				Status: status.NewNotFound(ctx, statRes.Status.Message),
			}, nil
		}
		return &ocm.CreateOCMShareResponse{
			Status: status.NewInternal(ctx, statRes.Status.Message),
		}, nil
	}

	info := statRes.Info
	user := ctxpkg.ContextMustGetUser(ctx)
	tkn := utils.RandString(32)
	now := time.Now().UnixNano()
	ts := &typespb.Timestamp{
		Seconds: uint64(now / 1000000000),
		Nanos:   uint32(now % 1000000000),
	}

	// 1. persist the share in the repository
	resourceType := getResourceType(info)
	ocmshare := &ocm.Share{
		Opaque:        utils.AppendPlainToOpaque(nil, "resourceType", resourceType),
		Token:         tkn,
		Name:          filepath.Base(info.Path),
		ResourceId:    req.ResourceId,
		Grantee:       req.Grantee,
		ShareType:     ocm.ShareType_SHARE_TYPE_USER,
		Owner:         info.Owner,
		Creator:       user.Id,
		Ctime:         ts,
		Mtime:         ts,
		Expiration:    req.Expiration,
		AccessMethods: req.AccessMethods,
	}

	ocmshare, err = s.repo.StoreShare(ctx, ocmshare)
	if err != nil {
		if errors.Is(err, share.ErrShareAlreadyExisting) {
			return &ocm.CreateOCMShareResponse{
				Status: status.NewAlreadyExists(ctx, err, "share already exists"),
			}, nil
		}
		return &ocm.CreateOCMShareResponse{
			Status: status.NewInternal(ctx, err.Error()),
		}, nil
	}

	// 2. create the share on the remote provider
	// 2.a get the ocm endpoint of the remote provider
	ocmEndpoint, err := ocmd.GetOCMEndpoint(req.RecipientMeshProvider)
	if err != nil {
		return &ocm.CreateOCMShareResponse{
			Status: status.NewInvalidArg(ctx, "the selected provider does not have an OCM endpoint"),
		}, nil
	}

	// 2.b replace outgoing user ids with ocm user ids
	// unpack the federated user id
	shareWith := ocmuser.FormatOCMUser(ocmuser.LocalUserFederatedID(req.GetGrantee().GetUserId(), ""))

	// wrap the local user id in a local federated user id
	owner := ocmuser.FormatOCMUser(ocmuser.LocalUserFederatedID(info.Owner, s.conf.ProviderDomain))
	sender := ocmuser.FormatOCMUser(ocmuser.LocalUserFederatedID(user.Id, s.conf.ProviderDomain))

	newShareReq := &client.NewShareRequest{
		ShareWith:         shareWith,
		Name:              ocmshare.Name,
		ProviderID:        ocmshare.Id.OpaqueId,
		Owner:             owner,
		Sender:            sender,
		SenderDisplayName: user.DisplayName,
		ShareType:         "user",
		ResourceType:      resourceType,
		Protocols:         s.getProtocols(ctx, ocmshare),
	}

	if req.Expiration != nil {
		newShareReq.Expiration = req.Expiration.Seconds
	}

	// 2.c make POST /shares request
	newShareRes, err := s.client.NewShare(ctx, ocmEndpoint, newShareReq)
	if err != nil {
		err2 := s.repo.DeleteShare(ctx, user, &ocm.ShareReference{Spec: &ocm.ShareReference_Id{Id: ocmshare.Id}})
		if err2 != nil {
			appctx.GetLogger(ctx).Error().Err(err2).Str("shareid", ocmshare.GetId().GetOpaqueId()).Msg("could not delete local ocm share")
		}
		// TODO remove the share from the local storage
		switch {
		case errors.Is(err, client.ErrInvalidParameters):
			return &ocm.CreateOCMShareResponse{
				Status: status.NewInvalidArg(ctx, err.Error()),
			}, nil
		case errors.Is(err, client.ErrServiceNotTrusted):
			return &ocm.CreateOCMShareResponse{
				Status: status.NewInvalidArg(ctx, err.Error()),
			}, nil
		default:
			return &ocm.CreateOCMShareResponse{
				Status: status.NewInternal(ctx, err.Error()),
			}, nil
		}
	}

	res := &ocm.CreateOCMShareResponse{
		Status:               status.NewOK(ctx),
		Share:                ocmshare,
		RecipientDisplayName: newShareRes.RecipientDisplayName,
	}
	return res, nil
}

func (s *service) RemoveOCMShare(ctx context.Context, req *ocm.RemoveOCMShareRequest) (*ocm.RemoveOCMShareResponse, error) {
	user := ctxpkg.ContextMustGetUser(ctx)
	getShareRes, err := s.GetOCMShare(ctx, &ocm.GetOCMShareRequest{Ref: req.Ref})
	if err != nil {
		return &ocm.RemoveOCMShareResponse{
			Status: status.NewInternal(ctx, "error getting ocm share"),
		}, nil
	}
	if getShareRes.Status.Code != rpc.Code_CODE_OK {
		return &ocm.RemoveOCMShareResponse{
			Status: getShareRes.GetStatus(),
		}, nil
	}

	if err := s.repo.DeleteShare(ctx, user, req.Ref); err != nil {
		if errors.Is(err, share.ErrShareNotFound) {
			return &ocm.RemoveOCMShareResponse{
				Status: status.NewNotFound(ctx, "share does not exist"),
			}, nil
		}
		return &ocm.RemoveOCMShareResponse{
			Status: status.NewInternal(ctx, "error deleting share"),
		}, nil
	}

	err = s.notify(ctx, ocmd.SHARE_UNSHARED, getShareRes.GetShare())
	if err != nil {
		// Continue even if the notification fails. The share has been removed locally.
		appctx.GetLogger(ctx).Err(err).Str("notificationType", ocmd.SHARE_UNSHARED).Msg("error notifying ocm remote provider")
	}

	return &ocm.RemoveOCMShareResponse{
		Status: status.NewOK(ctx),
	}, nil
}

func (s *service) GetOCMShare(ctx context.Context, req *ocm.GetOCMShareRequest) (*ocm.GetOCMShareResponse, error) {
	// if the request is by token, the user does not need to be in the ctx
	var user *userpb.User
	if req.Ref.GetToken() == "" {
		user = ctxpkg.ContextMustGetUser(ctx)
	}
	ocmshare, err := s.repo.GetShare(ctx, user, req.Ref)
	if err != nil {
		if errors.Is(err, share.ErrShareNotFound) {
			return &ocm.GetOCMShareResponse{
				Status: status.NewNotFound(ctx, "share does not exist"),
			}, nil
		}
		return &ocm.GetOCMShareResponse{
			Status: status.NewInternal(ctx, "error getting share"),
		}, nil
	}

	return &ocm.GetOCMShareResponse{
		Status: status.NewOK(ctx),
		Share:  ocmshare,
	}, nil
}

func (s *service) GetOCMShareByToken(ctx context.Context, req *ocm.GetOCMShareByTokenRequest) (*ocm.GetOCMShareByTokenResponse, error) {
	ocmshare, err := s.repo.GetShare(ctx, nil, &ocm.ShareReference{
		Spec: &ocm.ShareReference_Token{
			Token: req.Token,
		},
	})
	if err != nil {
		if errors.Is(err, share.ErrShareNotFound) {
			return &ocm.GetOCMShareByTokenResponse{
				Status: status.NewNotFound(ctx, "share does not exist"),
			}, nil
		}
		return &ocm.GetOCMShareByTokenResponse{
			Status: status.NewInternal(ctx, "error getting share"),
		}, nil
	}

	return &ocm.GetOCMShareByTokenResponse{
		Status: status.NewOK(ctx),
		Share:  ocmshare,
	}, nil
}

func (s *service) ListOCMShares(ctx context.Context, req *ocm.ListOCMSharesRequest) (*ocm.ListOCMSharesResponse, error) {
	user := ctxpkg.ContextMustGetUser(ctx)
	shares, err := s.repo.ListShares(ctx, user, req.Filters)
	if err != nil {
		return &ocm.ListOCMSharesResponse{
			Status: status.NewInternal(ctx, "error listing shares"),
		}, nil
	}

	res := &ocm.ListOCMSharesResponse{
		Status: status.NewOK(ctx),
		Shares: shares,
	}
	return res, nil
}

func (s *service) UpdateOCMShare(ctx context.Context, req *ocm.UpdateOCMShareRequest) (*ocm.UpdateOCMShareResponse, error) {
	user := ctxpkg.ContextMustGetUser(ctx)
	if len(req.Field) == 0 {
		return &ocm.UpdateOCMShareResponse{
			Status: status.NewOK(ctx),
		}, nil
	}

	getShareRes, err := s.GetOCMShare(ctx, &ocm.GetOCMShareRequest{Ref: req.Ref})
	if err != nil {
		return &ocm.UpdateOCMShareResponse{
			Status: status.NewInternal(ctx, "error getting ocm share"),
		}, nil
	}
	if getShareRes.Status.Code != rpc.Code_CODE_OK {
		return &ocm.UpdateOCMShareResponse{
			Status: getShareRes.GetStatus(),
		}, nil
	}

	uShare, err := s.repo.UpdateShare(ctx, user, req.Ref, req.Field...)
	if err != nil {
		if errors.Is(err, share.ErrShareNotFound) {
			return &ocm.UpdateOCMShareResponse{
				Status: status.NewNotFound(ctx, "share does not exist"),
			}, nil
		}
		return &ocm.UpdateOCMShareResponse{
			Status: status.NewInternal(ctx, "error updating share"),
		}, nil
	}

	err = s.notify(ctx, ocmd.SHARE_CHANGE_PERMISSION, uShare)
	if err != nil {
		// Continue even if the notification fails. The new rights apply here in any case.
		appctx.GetLogger(ctx).Err(err).Str("notificationType", ocmd.SHARE_CHANGE_PERMISSION).Msg("error notifying ocm remote provider")
	}

	return &ocm.UpdateOCMShareResponse{
		Status: status.NewOK(ctx),
	}, nil
}

func (s *service) ListReceivedOCMShares(ctx context.Context, req *ocm.ListReceivedOCMSharesRequest) (*ocm.ListReceivedOCMSharesResponse, error) {
	user := ctxpkg.ContextMustGetUser(ctx)
	shares, err := s.repo.ListReceivedShares(ctx, user)
	if err != nil {
		return &ocm.ListReceivedOCMSharesResponse{
			Status: status.NewInternal(ctx, "error listing received shares"),
		}, nil
	}

	res := &ocm.ListReceivedOCMSharesResponse{
		Status: status.NewOK(ctx),
		Shares: shares,
	}
	return res, nil
}

func (s *service) UpdateReceivedOCMShare(ctx context.Context, req *ocm.UpdateReceivedOCMShareRequest) (*ocm.UpdateReceivedOCMShareResponse, error) {
	user := ctxpkg.ContextMustGetUser(ctx)
	_, err := s.repo.UpdateReceivedShare(ctx, user, req.Share, req.UpdateMask)
	if err != nil {
		if errors.Is(err, share.ErrShareNotFound) {
			return &ocm.UpdateReceivedOCMShareResponse{
				Status: status.NewNotFound(ctx, "share does not exist"),
			}, nil
		}
		return &ocm.UpdateReceivedOCMShareResponse{
			Status: status.NewInternal(ctx, "error updating received share"),
		}, nil
	}

	res := &ocm.UpdateReceivedOCMShareResponse{
		Status: status.NewOK(ctx),
	}
	return res, nil
}

func (s *service) GetReceivedOCMShare(ctx context.Context, req *ocm.GetReceivedOCMShareRequest) (*ocm.GetReceivedOCMShareResponse, error) {
	user := ctxpkg.ContextMustGetUser(ctx)
	if user.Id.GetType() == userpb.UserType_USER_TYPE_SERVICE {
		var uid userpb.UserId
		_ = utils.ReadJSONFromOpaque(req.Opaque, "userid", &uid)
		user = &userpb.User{
			Id: &uid,
		}
	}

	ocmshare, err := s.repo.GetReceivedShare(ctx, user, req.Ref)
	if err != nil {
		if errors.Is(err, share.ErrShareNotFound) {
			return &ocm.GetReceivedOCMShareResponse{
				Status: status.NewNotFound(ctx, "share does not exist"),
			}, nil
		}
		return &ocm.GetReceivedOCMShareResponse{
			Status: status.NewStatusFromErrType(ctx, "error getting received share", err),
		}, nil
	}

	res := &ocm.GetReceivedOCMShareResponse{
		Status: status.NewOK(ctx),
		Share:  ocmshare,
	}
	return res, nil
}

// notify tells the server of the recipient that a share was changed or removed.
// https://cs3org.github.io/OCM-API/docs.html?branch=develop&repo=OCM-API&user=cs3org#/paths/~1notifications/post
func (s *service) notify(ctx context.Context, notificationType string, share *ocm.Share) error {
	// the caller waits for all of this
	ctx, cancel := context.WithTimeout(ctx, time.Duration(s.conf.ClientTimeout)*time.Second)
	defer cancel()
	ocmEndpoint, standard, err := s.discovery.Endpoint(ctx, share.GetGrantee().GetUserId().GetIdp())
	if err != nil {
		return err
	}
	var protocols ocmd.Protocols
	if notificationType == ocmd.SHARE_CHANGE_PERMISSION {
		protocols = s.getProtocols(ctx, share)
	}
	req := &client.NotificationRequest{NotificationType: notificationType}
	if !standard {
		// OpenCloud 9.3 doesn't announce notifications and only knows this format, with type "file" for folders too
		req.ResourceType = "file"
		req.ProviderId = share.GetId().GetOpaqueId()
		req.Notification = &client.Notification{Grantee: share.GetGrantee().GetUserId().GetOpaqueId(), Protocols: protocols}
		return s.client.NotifyRemote(ctx, ocmEndpoint, req)
	}
	file := &client.NotificationFile{ProviderID: share.GetId().GetOpaqueId()}
	for _, p := range protocols {
		if webdav, ok := p.(*ocmd.WebDAV); ok {
			file.Permissions = append([]string{}, webdav.Permissions...)
		}
	}
	req.ResourceType = utils.ReadPlainFromOpaque(share.GetOpaque(), "resourceType")
	if req.ResourceType == "" {
		// Older shares did not record the type sent with the offer.
		gatewayClient, err := s.gatewaySelector.Next()
		if err != nil {
			return errors.Wrapf(err, "cannot determine resource type for share %s", file.ProviderID)
		}
		stat, err := gatewayClient.Stat(ctx, &providerpb.StatRequest{Ref: &providerpb.Reference{ResourceId: share.GetResourceId()}})
		if err != nil {
			return errors.Wrapf(err, "cannot stat resource for share %s", file.ProviderID)
		}
		if code := stat.GetStatus().GetCode(); code != rpc.Code_CODE_OK {
			return errors.Errorf("cannot stat resource for share %s: %s", file.ProviderID, code)
		}
		req.ResourceType = getResourceType(stat.GetInfo())
	}
	if req.ResourceType != "file" && req.ResourceType != "folder" {
		return errors.Errorf("unknown resource type for share %s", file.ProviderID)
	}
	req.SenderDomain = s.conf.ProviderDomain
	req.Notification = &client.Notification{File: file}
	return s.client.NotifyRemote(ctx, ocmEndpoint, req)
}
