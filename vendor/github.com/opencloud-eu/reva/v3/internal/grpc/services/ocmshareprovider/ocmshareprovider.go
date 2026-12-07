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
	"slices"
	"strings"
	"text/template"
	"time"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	ocmprovider "github.com/cs3org/go-cs3apis/cs3/ocm/provider/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	providerpb "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	typespb "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/opencloud-eu/reva/v3/internal/http/services/ocmd"
	"github.com/opencloud-eu/reva/v3/pkg/appctx"
	ctxpkg "github.com/opencloud-eu/reva/v3/pkg/ctx"
	"github.com/opencloud-eu/reva/v3/pkg/errtypes"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/client"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/httpsig"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/share"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/share/repository/registry"
	ocmuser "github.com/opencloud-eu/reva/v3/pkg/ocm/user"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/status"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/reva/v3/pkg/sharedconf"
	"github.com/opencloud-eu/reva/v3/pkg/storage/utils/walker"
	"github.com/opencloud-eu/reva/v3/pkg/utils"
	"github.com/opencloud-eu/reva/v3/pkg/utils/cfg"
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
	GatewaySVC           string                            `mapstructure:"gatewaysvc"      validate:"required"`
	ProviderDomain       string                            `mapstructure:"provider_domain" validate:"required" docs:"The same domain registered in the provider authorizer"`
	WebDAVEndpoint       string                            `mapstructure:"webdav_endpoint" validate:"required"`
	WebappTemplate       string                            `mapstructure:"webapp_template"`
	SigningKey           string                            `mapstructure:"signing_key" docs:";Use the same PKCS#8 Ed25519 key as wellknown.ocmprovider.signing_key."`
	HTTPSigPrivatePeers  map[string][]string               `mapstructure:"http_sig_private_peers" docs:";Map peer domains to explicit private IP addresses and ports."`
	DisableNewUserShares bool                              `mapstructure:"disable_new_user_shares" docs:"false;Reject the creation of new federated shares. Existing shares are not affected."`
}

type service struct {
	conf            *config
	repo            share.Repository
	client          *client.OCMClient
	gatewaySelector *pool.Selector[gateway.GatewayAPIClient]
	webappTmpl      *template.Template
	walker          walker.Walker
	notifications   *notificationSender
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
func New(m map[string]interface{}, ss *grpc.Server, log *zerolog.Logger) (rgrpc.Service, error) {
	var c config
	if err := cfg.Decode(m, &c); err != nil {
		return nil, err
	}

	notifications, err := newNotificationSender(&c, log)
	if err != nil {
		return nil, err
	}

	repo, err := getShareRepository(&c)
	if err != nil {
		return nil, err
	}

	var signingKey *httpsig.Key
	if notifications != nil {
		signingKey = notifications.key
	}
	ocmClient := client.NewWithSigningKey(&client.Config{
		Timeout:  time.Duration(c.ClientTimeout) * time.Second,
		Insecure: c.ClientInsecure,
	}, signingKey)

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
		conf:            &c,
		repo:            repo,
		client:          ocmClient,
		gatewaySelector: gatewaySelector,
		webappTmpl:      tpl,
		walker:          walker,
		notifications:   notifications,
	}

	return service, nil
}

func (s *service) Close() error {
	return nil
}

func (s *service) UnprotectedEndpoints() []string {
	return []string{"/cs3.sharing.ocm.v1beta1.OcmAPI/GetOCMShareByToken"}
}

func getOCMEndpoint(originProvider *ocmprovider.ProviderInfo) (string, error) {
	for _, s := range originProvider.GetServices() {
		if s.GetEndpoint().GetType().GetName() == "OCM" {
			return s.GetEndpoint().GetPath(), nil
		}
	}
	return "", errors.New("ocm endpoint not specified for mesh provider")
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
	return &ocmd.WebDAV{
		Permissions:  webDAVPermissions(m.WebdavOptions.GetPermissions()),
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
	ocmshare := &ocm.Share{
		Token:         tkn,
		Name:          filepath.Base(info.Path),
		ResourceId:    req.ResourceId,
		Grantee:       req.Grantee,
		ShareType:     ocm.ShareType_SHARE_TYPE_USER, //nolint:staticcheck // Preserve the share type for legacy CS3 OCM consumers.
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
	ocmEndpoint, err := getOCMEndpoint(req.RecipientMeshProvider)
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
		ResourceType:      getResourceType(info),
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

	ref := req.Ref
	var notice *outboundNotification
	noticeCtx := ctx
	if s.notifications != nil && ref.GetToken() == "" {
		if _, ok := s.repo.(share.VersionedRepository); ok {
			ref = shareIDReference(getShareRes.GetShare())
		}
		var cancel context.CancelFunc
		noticeCtx, cancel = context.WithTimeout(ctx, s.notifications.timeout)
		defer cancel()
		notice, err = s.prepareNotification(noticeCtx, getShareRes.GetShare(), true)
		if err != nil {
			appctx.GetLogger(ctx).Warn().Str("share_id", ref.GetId().GetOpaqueId()).Msg(err.Error())
		}
	}

	if err := s.repo.DeleteShare(ctx, user, ref); err != nil {
		if errors.Is(err, share.ErrShareNotFound) {
			return &ocm.RemoveOCMShareResponse{
				Status: status.NewNotFound(ctx, "share does not exist"),
			}, nil
		}
		return &ocm.RemoveOCMShareResponse{
			Status: status.NewInternal(ctx, "error deleting share"),
		}, nil
	}

	outcome := client.DeliveryNotSent
	switch {
	case s.notifications == nil:
		outcome = s.notify(ctx, client.SHARE_UNSHARED, getShareRes.GetShare())
	case notice != nil:
		outcome = s.sendNotification(noticeCtx, notice, client.SHARE_UNSHARED, getShareRes.GetShare(), nil)
	}
	if outcome != client.DeliveryDelivered {
		// Continue even if the notification fails. The share has been removed locally.
		appctx.GetLogger(ctx).Warn().Str("outcome", string(outcome)).Msg("error notifying ocm remote provider")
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
		if errors.As(err, new(errtypes.IsNotFound)) {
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

	versioned, ok := s.repo.(share.VersionedRepository)
	if !ok {
		if s.notifications != nil {
			return &ocm.UpdateOCMShareResponse{Status: status.NewUnimplemented(ctx, nil, "OCM notification updates require a versioned share repository")}, nil
		}
		return s.updateLegacyOCMShare(ctx, user, req)
	}
	if s.notifications != nil {
		return s.updateWithNotification(ctx, user, req, versioned)
	}
	previous, written, err := versioned.UpdateShareWithPrevious(ctx, user, req.Ref, req.Field...)
	if err != nil {
		return shareUpdateError(ctx, err), nil
	}
	outcome := s.notify(ctx, client.SHARE_CHANGE_PERMISSION, written)
	return finishVersionedShareUpdate(ctx, user, versioned, written, previous, outcome), nil
}

// External legacy repositories can still update shares. Their API does not
// supply an authoritative snapshot, so this path never attempts compensation.
func (s *service) updateLegacyOCMShare(ctx context.Context, user *userpb.User, req *ocm.UpdateOCMShareRequest) (*ocm.UpdateOCMShareResponse, error) {
	before, err := s.GetOCMShare(ctx, &ocm.GetOCMShareRequest{Ref: req.Ref})
	if err != nil {
		return shareUpdateError(ctx, err), nil
	}
	if before.GetStatus().GetCode() != rpc.Code_CODE_OK {
		return &ocm.UpdateOCMShareResponse{Status: before.GetStatus()}, nil
	}
	written, err := s.repo.UpdateShare(ctx, user, req.Ref, req.Field...)
	if err != nil {
		return shareUpdateError(ctx, err), nil
	}
	outcome := s.notify(ctx, client.SHARE_CHANGE_PERMISSION, written)
	if outcome != client.DeliveryDelivered {
		appctx.GetLogger(ctx).Warn().Str("share_id", written.GetId().GetOpaqueId()).Str("outcome", string(outcome)).
			Msg("OCM notification delivery failed on a legacy repository")
		return &ocm.UpdateOCMShareResponse{Status: status.NewInternal(ctx, "error notifying the OCM peer")}, nil
	}
	return &ocm.UpdateOCMShareResponse{Status: status.NewOK(ctx)}, nil
}

func shareUpdateError(ctx context.Context, err error) *ocm.UpdateOCMShareResponse {
	if errors.Is(err, share.ErrShareNotFound) {
		return &ocm.UpdateOCMShareResponse{Status: status.NewNotFound(ctx, "share does not exist")}
	}
	return &ocm.UpdateOCMShareResponse{Status: status.NewInternal(ctx, "error updating share")}
}

func finishVersionedShareUpdate(ctx context.Context, user *userpb.User, repo share.VersionedRepository, written, previous *ocm.Share, outcome client.DeliveryOutcome) *ocm.UpdateOCMShareResponse {
	id := written.GetId()
	log := appctx.GetLogger(ctx)
	switch outcome {
	case client.DeliveryDelivered:
		return &ocm.UpdateOCMShareResponse{Status: status.NewOK(ctx)}
	case client.DeliveryNotSent, client.DeliveryRejected:
		// A caller can disconnect while a definite pre-dispatch failure is
		// returned. Give the repository a bounded opportunity to restore.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		ref := shareIDReference(written)
		restored, err := repo.RestoreShareIfUnchanged(cleanup, user, ref, written, previous)
		switch {
		case err != nil && !errors.Is(err, share.ErrShareNotFound):
			log.Error().Str("share_id", id.GetOpaqueId()).Msg("error restoring OCM share")
		case !restored:
			log.Warn().Str("share_id", id.GetOpaqueId()).Msg("concurrent change; not restored")
		}
		return &ocm.UpdateOCMShareResponse{Status: status.NewInternal(ctx, "OCM permission notification was not delivered")}
	default:
		return shareUpdateWarning(ctx, written, "Remote OCM notification delivery is unconfirmed")
	}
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
	var before, written *ocm.ReceivedShare
	var err error
	versioned, ok := s.repo.(share.ReceivedVersionedRepository)
	if s.notifications != nil && ok && slices.Contains(req.GetUpdateMask().GetPaths(), "state") {
		before, written, err = versioned.UpdateReceivedShareWithPrevious(ctx, user, req.GetShare(), req.GetUpdateMask())
		if err == nil && (before == nil || written == nil) {
			err = errors.New("received share update was not acknowledged")
		}
	} else {
		_, err = s.repo.UpdateReceivedShare(ctx, user, req.GetShare(), req.GetUpdateMask())
	}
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

	decline := req.GetOpaque().GetMap()[share.ExplicitDeclineKey]
	s.notifyReceivedState(ctx, user, before, written, decline.GetDecoder() == "plain" && string(decline.GetValue()) == "true")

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
			Status: status.NewInternal(ctx, "error getting received share: "+err.Error()),
		}, nil
	}

	res := &ocm.GetReceivedOCMShareResponse{
		Status: status.NewOK(ctx),
		Share:  ocmshare,
	}
	return res, nil
}

// https://cs3org.github.io/OCM-API/docs.html?branch=develop&repo=OCM-API&user=cs3org#/paths/~1notifications/post
func (s *service) notify(ctx context.Context, notificationType string, share *ocm.Share) client.DeliveryOutcome {
	gatewayClient, err := s.gatewaySelector.Next()
	if err != nil {
		return client.DeliveryNotSent
	}
	grantee := share.GetGrantee().GetUserId()
	providerInfoResp, err := gatewayClient.GetInfoByDomain(ctx, &ocmprovider.GetInfoByDomainRequest{
		Domain: grantee.GetIdp(),
	})
	if err != nil || providerInfoResp.GetStatus().GetCode() != rpc.Code_CODE_OK {
		return client.DeliveryNotSent
	}
	ocmEndpoint, err := getOCMEndpoint(providerInfoResp.GetProviderInfo())
	if err != nil {
		return client.DeliveryNotSent
	}

	req := s.legacyNotification(ctx, notificationType, share)
	outcome, _ := s.client.NotifyRemoteWithOutcome(ctx, ocmEndpoint, req)
	return outcome
}

func (s *service) legacyNotification(ctx context.Context, notificationType string, share *ocm.Share) *client.NotificationRequest {
	notification := &client.Notification{Grantee: share.GetGrantee().GetUserId().GetOpaqueId()}
	if notificationType == client.SHARE_CHANGE_PERMISSION {
		notification.Protocols = s.getProtocols(ctx, share)
	}

	return &client.NotificationRequest{
		NotificationType: notificationType,
		ResourceType:     "file", // use type "file" for shared files or folders
		ProviderId:       share.GetId().GetOpaqueId(),
		Notification:     notification,
	}
}
