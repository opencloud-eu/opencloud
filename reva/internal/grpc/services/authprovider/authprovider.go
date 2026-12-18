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

package authprovider

import (
	"context"
	"fmt"

	provider "github.com/cs3org/go-cs3apis/cs3/auth/provider/v1beta1"
	"github.com/go-viper/mapstructure/v2"
	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/auth"
	"github.com/opencloud-eu/opencloud/reva/pkg/auth/manager/registry"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/pkg/errors"
	"github.com/rs/zerolog"
	"google.golang.org/grpc"
)

func init() {
	rgrpc.Register("authprovider", New)
}

type config struct {
	AuthManager  string                            `mapstructure:"auth_manager"`
	AuthManagers map[string]map[string]interface{} `mapstructure:"auth_managers"`
}

func (c *config) init() {
	if c.AuthManager == "" {
		c.AuthManager = "json"
	}
}

type service struct {
	authmgr auth.Manager
	conf    *config
	// logClientID is false for the auth managers whose client ID gives
	// access on its own, see clientIDGivesAccess.
	logClientID bool
}

func parseConfig(m map[string]interface{}) (*config, error) {
	c := &config{}
	if err := mapstructure.Decode(m, c); err != nil {
		err = errors.Wrap(err, "error decoding conf")
		return nil, err
	}
	c.init()
	return c, nil
}

func getAuthManager(manager string, m map[string]map[string]any, logger *zerolog.Logger) (auth.Manager, error) {
	if manager == "" {
		return nil, errtypes.InternalError("authsvc: driver not configured for auth manager")
	}
	if f, ok := registry.NewFuncs[manager]; ok {
		return f(m[manager], logger)
	}
	return nil, errtypes.NotFound(fmt.Sprintf("authsvc: driver %s not found for auth manager", manager))
}

// New returns a new AuthProviderServiceServer.
func New(m map[string]interface{}, ss *grpc.Server, logger *zerolog.Logger) (rgrpc.Service, error) {
	c, err := parseConfig(m)
	if err != nil {
		return nil, err
	}

	authManager, err := getAuthManager(c.AuthManager, c.AuthManagers, logger)
	if err != nil {
		return nil, err
	}

	svc := &service{
		conf:        c,
		authmgr:     authManager,
		logClientID: !clientIDGivesAccess(c.AuthManager),
	}

	return svc, nil
}

func (s *service) Close() error {
	return nil
}

func (s *service) UnprotectedEndpoints() []string {
	return []string{"/cs3.auth.provider.v1beta1.ProviderAPI/Authenticate"}
}

func (s *service) Register(ss *grpc.Server) {
	provider.RegisterProviderAPIServer(ss, s)
}

// clientIDGivesAccess tells whether the client ID of the auth manager is a
// secret that gives access on its own, so that it must not be logged: the
// token of a public link, or the shared secret of an OCM 1.0 share.
func clientIDGivesAccess(manager string) bool {
	switch manager {
	case "publicshares", "ocmshares":
		return true
	default:
		return false
	}
}

func (s *service) Authenticate(ctx context.Context, req *provider.AuthenticateRequest) (*provider.AuthenticateResponse, error) {
	log := appctx.GetLogger(ctx)
	username := req.ClientId
	password := req.ClientSecret

	u, scope, err := s.authmgr.Authenticate(ctx, username, password)
	if err != nil {
		ev := log.Debug().Err(err)
		if s.logClientID {
			ev = ev.Str("client_id", username)
		}
		ev.Msg("authsvc: error in Authenticate")
		st := status.NewStatusFromErrType(ctx, "authsvc: error in Authenticate", err)
		if entry := status.InnerErrorFromErr(err); entry != nil {
			st.InnerError = entry
		}
		return &provider.AuthenticateResponse{
			Status: st,
		}, nil
	}
	log.Info().Msgf("user %s authenticated", u.Id)
	return &provider.AuthenticateResponse{
		Status:     status.NewOK(ctx),
		User:       u,
		TokenScope: scope,
	}, nil
}
