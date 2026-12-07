// Copyright 2018-2024 CERN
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

package wellknown

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"
	"github.com/opencloud-eu/reva/v3/pkg/appctx"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/httpsig"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/notification/peer"
	"github.com/opencloud-eu/reva/v3/pkg/rhttp/global"
	"github.com/opencloud-eu/reva/v3/pkg/utils/cfg"
	"github.com/rs/zerolog"
)

const jwksPath = "/.well-known/jwks.json"

func init() {
	global.Register("wellknown", New)
}

type svc struct {
	router chi.Router
	ocm    *wkocmHandler
	Conf   *config
}

type config struct {
	OCMProvider OcmProviderConfig `mapstructure:"ocmprovider"`
}

// New returns a new wellknown object.
func New(m map[string]interface{}, log *zerolog.Logger) (global.Service, error) {
	var c config
	if err := cfg.Decode(m, &c); err != nil {
		return nil, err
	}

	r := chi.NewRouter()
	s := &svc{
		router: r,
		Conf:   &c,
	}
	if err := s.routerInit(log); err != nil {
		return nil, err
	}

	return s, nil
}

func (s *svc) routerInit(log *zerolog.Logger) error {
	provider := &s.Conf.OCMProvider
	switch provider.HTTPSigMode {
	case "", "permissive":
	case "strict":
		if provider.SigningKey == "" {
			return errors.New("wellknown.ocmprovider: strict http_sig_mode requires signing_key")
		}
	default:
		return errors.New("wellknown.ocmprovider.http_sig_mode must be permissive or strict")
	}

	s.ocm = new(wkocmHandler)
	s.ocm.init(provider)
	if provider.SigningKey != "" {
		endpoint, err := peer.ParseURL(provider.Endpoint)
		if err != nil {
			return errors.New("wellknown.ocmprovider.endpoint must be an absolute HTTPS URL with a valid host and port and no credentials or fragment")
		}
		key, err := httpsig.LoadKey(provider.SigningKey)
		if err != nil {
			return fmt.Errorf("load wellknown.ocmprovider.signing_key: %w", err)
		}
		log.Info().Str("kid", key.ID).Msg("Loaded OCM discovery signing key")
		jwks, err := key.JWKS()
		if err != nil {
			return fmt.Errorf("encode OCM JWKS: %w", err)
		}
		s.ocm.data.JWKSURI = (&url.URL{Scheme: endpoint.Scheme, Host: endpoint.Host, Path: jwksPath}).String()
		s.ocm.data.Capabilities = append(s.ocm.data.Capabilities, "http-sig")
		if provider.HTTPSigMode == "strict" {
			s.ocm.data.Criteria = append(s.ocm.data.Criteria, "must-use-http-sig")
		}
		s.router.Get(jwksPath, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/jwk-set+json")
			if _, err := w.Write(jwks); err != nil {
				appctx.GetLogger(r.Context()).Err(err).Msg("Error writing OCM JWKS")
			}
		})
	}
	s.router.Get("/.well-known/ocm", s.ocm.Ocm)
	s.router.Get("/ocm-provider", s.ocm.Ocm)
	return nil
}

// AdvertiseNotifications is called during startup once the notification receiver is enabled.
func (s *svc) AdvertiseNotifications() {
	if s.ocm.data.Enabled {
		s.ocm.data.Capabilities = append(s.ocm.data.Capabilities, "notifications")
	}
}

func (s *svc) Close() error {
	return nil
}

func (s *svc) Prefix() string {
	return ""
}

func (s *svc) Unprotected() []string {
	paths := []string{"/", "/.well-known/ocm", "/ocm-provider"}
	if s.Conf.OCMProvider.SigningKey != "" {
		paths = append(paths, jwksPath)
	}
	return paths
}

func (s *svc) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log := appctx.GetLogger(r.Context())
		log.Debug().Str("path", r.URL.Path).Msg(".well-known routing")

		// unset raw path, otherwise chi uses it to route and then fails to match percent encoded path segments
		r.URL.RawPath = ""
		s.router.ServeHTTP(w, r)
	})
}
