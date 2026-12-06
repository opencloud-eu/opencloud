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

package ocmshares

import (
	"context"
	"crypto/subtle"
	"strings"

	provider "github.com/cs3org/go-cs3apis/cs3/app/provider/v1beta1"
	authpb "github.com/cs3org/go-cs3apis/cs3/auth/provider/v1beta1"
	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	storage "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	types "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/opencloud-eu/reva/v3/pkg/appctx"
	"github.com/opencloud-eu/reva/v3/pkg/auth"
	"github.com/opencloud-eu/reva/v3/pkg/auth/manager/registry"
	"github.com/opencloud-eu/reva/v3/pkg/auth/scope"
	ctxpkg "github.com/opencloud-eu/reva/v3/pkg/ctx"
	"github.com/opencloud-eu/reva/v3/pkg/errtypes"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/invite"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/reva/v3/pkg/sharedconf"
	"github.com/opencloud-eu/reva/v3/pkg/utils"
	"github.com/opencloud-eu/reva/v3/pkg/utils/cfg"
	"github.com/pkg/errors"
	"github.com/rs/zerolog"
	"google.golang.org/protobuf/proto"
)

func init() {
	registry.Register("ocmshares", New)
}

type manager struct {
	c  *config
	gw *pool.Selector[gateway.GatewayAPIClient]
}

type config struct {
	GatewayAddr string `mapstructure:"gatewaysvc"`
}

func (c *config) ApplyDefaults() {
	c.GatewayAddr = sharedconf.GetGatewaySVC(c.GatewayAddr)
}

// New creates a new ocmshares authentication manager.
func New(m map[string]any, _ *zerolog.Logger) (auth.Manager, error) {
	var mgr manager
	if err := mgr.Configure(m); err != nil {
		return nil, err
	}
	gw, err := pool.GatewaySelector(mgr.c.GatewayAddr)
	if err != nil {
		return nil, err
	}
	mgr.gw = gw

	return &mgr, nil
}

func (m *manager) Configure(ml map[string]interface{}) error {
	var c config
	if err := cfg.Decode(ml, &c); err != nil {
		return errors.Wrap(err, "ocmshares: error decoding config")
	}
	m.c = &c
	return nil
}

func (m *manager) Authenticate(ctx context.Context, ocmshare, sharedSecret string) (*userpb.User, map[string]*authpb.Scope, error) {
	if strings.TrimSpace(ocmshare) == "" || sharedSecret == "" {
		return nil, nil, errtypes.InvalidCredentials("invalid shared secret")
	}
	log := appctx.GetLogger(ctx).With().Str("ocmshare", ocmshare).Logger()
	gwc, err := m.gw.Next()
	if err != nil {
		return nil, nil, err
	}

	// We need to use GetOCMShareByToken, as GetOCMShare would require a user in the context
	shareRes, err := gwc.GetOCMShareByToken(ctx, &ocm.GetOCMShareByTokenRequest{
		Token: sharedSecret,
	})

	switch {
	case err != nil:
		log.Error().Err(err).Msg("error getting ocm share by token")
		return nil, nil, err
	case shareRes.GetStatus() == nil:
		return nil, nil, errtypes.InternalError("missing OCM share response status")
	case shareRes.Status.Code == rpc.Code_CODE_NOT_FOUND:
		log.Debug().Msg("ocm share not found")
		return nil, nil, errtypes.NotFound(shareRes.Status.Message)
	case shareRes.Status.Code == rpc.Code_CODE_PERMISSION_DENIED:
		log.Debug().Msg("permission denied")
		return nil, nil, errtypes.InvalidCredentials(shareRes.Status.Message)
	case shareRes.Status.Code != rpc.Code_CODE_OK:
		log.Error().Interface("status", shareRes.Status).Msg("got unexpected error in the grpc call to GetOCMShare")
		return nil, nil, errtypes.InternalError(shareRes.Status.Message)
	}

	grant := shareRes.GetShare()
	if grant.GetId().GetOpaqueId() != ocmshare ||
		subtle.ConstantTimeCompare([]byte(grant.GetToken()), []byte(sharedSecret)) != 1 {
		return nil, nil, errtypes.InvalidCredentials("invalid shared secret")
	}
	creator := grant.GetCreator()
	if strings.TrimSpace(creator.GetOpaqueId()) == "" || strings.TrimSpace(grant.GetResourceId().GetOpaqueId()) == "" {
		return nil, nil, errtypes.InvalidCredentials("OCM share has no issuer or resource")
	}
	if caller, ok := ctxpkg.ContextGetUser(ctx); ok && !proto.Equal(caller.GetId(), creator) {
		return nil, nil, errtypes.InvalidCredentials("OCM share issuer does not match the caller")
	}
	grantee := grant.GetGrantee()
	recipient := grantee.GetUserId()
	if grantee.GetType() != storage.GranteeType_GRANTEE_TYPE_USER ||
		strings.TrimSpace(recipient.GetOpaqueId()) == "" ||
		(recipient.GetType() != userpb.UserType_USER_TYPE_FEDERATED && recipient.GetType() != userpb.UserType_USER_TYPE_INVALID) {
		return nil, nil, errtypes.InvalidCredentials("OCM share has no federated user recipient")
	}
	if _, err := invite.ContactProvider(recipient.GetIdp()); err != nil {
		return nil, nil, errtypes.InvalidCredentials("OCM share has no recipient provider")
	}

	role, roleStr := getRole(grant)
	if role == authpb.Role_ROLE_INVALID {
		return nil, nil, errtypes.InvalidCredentials("OCM share grants no supported access")
	}
	scopes, err := scope.AddOCMShareScope(grant, role, nil)
	if err != nil {
		return nil, nil, err
	}

	id := proto.CloneOf(recipient)
	id.Type = userpb.UserType_USER_TYPE_FEDERATED
	user := &userpb.User{Id: id, Username: id.GetOpaqueId(), DisplayName: id.GetOpaqueId()}
	opaque := utils.AppendPlainToOpaque(&types.Opaque{}, "ocm-share-role", roleStr)
	user.Opaque = utils.AppendJSONToOpaque(opaque, "impersonating-user", user)

	return user, scopes, nil
}

func getRole(s *ocm.Share) (authpb.Role, string) {
	// TODO: consider to somehow merge the permissions from all the access methods?
	// it's not clear infact which should be the role when webdav is editor role while
	// webapp is only view mode for example
	// this implementation considers only the simple case in which when a client creates
	// a share with multiple access methods, the permissions are matching in all of them.
	for _, m := range s.GetAccessMethods() {
		switch v := m.GetTerm().(type) {
		case *ocm.AccessMethod_WebdavOptions:
			if v == nil {
				continue
			}
			p := v.WebdavOptions.GetPermissions()
			if p.GetInitiateFileUpload() {
				return authpb.Role_ROLE_EDITOR, "editor"
			}
			if p.GetInitiateFileDownload() {
				return authpb.Role_ROLE_VIEWER, "viewer"
			}
		case *ocm.AccessMethod_WebappOptions:
			if v == nil {
				continue
			}
			viewMode := v.WebappOptions.GetViewMode()
			if viewMode == provider.ViewMode_VIEW_MODE_VIEW_ONLY ||
				viewMode == provider.ViewMode_VIEW_MODE_READ_ONLY ||
				viewMode == provider.ViewMode_VIEW_MODE_PREVIEW {
				return authpb.Role_ROLE_VIEWER, "viewer"
			}
			if viewMode == provider.ViewMode_VIEW_MODE_READ_WRITE {
				return authpb.Role_ROLE_EDITOR, "editor"
			}
		}
	}
	return authpb.Role_ROLE_INVALID, "invalid"
}
