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

package spaces

import (
	"net/http"
	"path"
	"strings"
	"time"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/go-viper/mapstructure/v2"
	"github.com/pkg/errors"
	"github.com/rs/zerolog"

	"github.com/opencloud-eu/opencloud/reva/internal/http/services/owncloud/ocdav/net"
	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/audit"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/rhttp/datatx"
	"github.com/opencloud-eu/opencloud/reva/pkg/rhttp/datatx/manager/registry"
	"github.com/opencloud-eu/opencloud/reva/pkg/rhttp/datatx/metrics"
	"github.com/opencloud-eu/opencloud/reva/pkg/rhttp/datatx/utils/download"
	"github.com/opencloud-eu/opencloud/reva/pkg/rhttp/router"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/cache"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/opencloud-eu/opencloud/reva/pkg/upload"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

func init() {
	registry.Register("spaces", New)
}

type manager struct {
	conf      *cache.Config
	publisher events.Publisher
	emitter   audit.Emitter
	log       *zerolog.Logger
}

func parseConfig(m map[string]interface{}) (*cache.Config, error) {
	c := &cache.Config{}
	if err := mapstructure.Decode(m, c); err != nil {
		err = errors.Wrap(err, "error decoding conf")
		return nil, err
	}
	return c, nil
}

// New returns a datatx manager implementation that relies on HTTP PUT/GET.
func New(m map[string]interface{}, publisher events.Publisher, emitter audit.Emitter, log *zerolog.Logger) (datatx.DataTX, error) {
	c, err := parseConfig(m)
	if err != nil {
		return nil, err
	}

	l := log.With().Str("datatx", "spaces").Logger()

	return &manager{
		conf:      c,
		publisher: publisher,
		emitter:   emitter,
		log:       &l,
	}, nil
}

func (m *manager) Handler(coord upload.Coordinator, driver storage.FS) (http.Handler, error) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var spaceID string
		spaceID, r.URL.Path = router.ShiftPath(r.URL.Path)

		sublog := m.log.With().Str("spaceid", spaceID).Str("path", r.URL.Path).Logger()
		r = r.WithContext(appctx.WithLogger(r.Context(), &sublog))
		ctx := r.Context()

		switch r.Method {
		case "GET", "HEAD":
			if r.Method == "GET" {
				metrics.DownloadsActive.Add(1)
				defer func() {
					metrics.DownloadsActive.Sub(1)
				}()
			}
			download.GetOrHeadFile(w, r, driver, spaceID, m.emitter)
		case "PUT":
			metrics.UploadsActive.Add(1)
			defer func() {
				metrics.UploadsActive.Sub(1)
			}()

			// make a clean relative path
			fn := path.Clean(strings.TrimLeft(r.URL.Path, "/"))
			defer r.Body.Close()

			rid, err := storagespace.ParseID(spaceID)
			if err != nil {
				sublog.Error().Err(err).Msg("failed to parse resourceID")
			}
			ref := &provider.Reference{
				ResourceId: &rid,
				Path:       fn,
			}
			var info *provider.ResourceInfo
			var auditOwner *userpb.UserId
			var auditRef *provider.Reference
			info, err = coord.Upload(ctx, upload.Request{
				Ref:    ref,
				Body:   r.Body,
				Length: r.ContentLength,
			}, func(spaceOwner, owner *userpb.UserId, ref *provider.Reference) {
				if err := datatx.EmitFileUploadedEvent(spaceOwner, owner, ref, m.publisher); err != nil {
					sublog.Error().Err(err).Msg("failed to publish FileUploaded event")
				}
				auditOwner, auditRef = owner, ref
			})
			switch v := err.(type) {
			case nil:
				// audited here, the node ID is only known now
				if auditRef != nil {
					datatx.EmitUploadAudit(ctx, m.emitter, datatx.UploadAudit{Header: r.Header.Get(audit.Header), Executant: &userpb.User{Id: auditOwner}, Ref: auditRef, ID: info.GetId(), FS: driver})
				}
				// set etag, mtime and file id
				w.Header().Set(net.HeaderETag, info.Etag)
				w.Header().Set(net.HeaderOCETag, info.Etag)
				if info.Id != nil {
					w.Header().Set(net.HeaderOCFileID, storagespace.FormatResourceID(info.Id))
				}
				if info.Mtime != nil {
					t := utils.TSToTime(info.Mtime).UTC()
					lastModifiedString := t.Format(time.RFC1123Z)
					w.Header().Set(net.HeaderLastModified, lastModifiedString)
				}
				w.WriteHeader(http.StatusOK)
			case errtypes.PartialContent:
				w.WriteHeader(http.StatusPartialContent)
			case errtypes.ChecksumMismatch:
				w.WriteHeader(errtypes.StatusChecksumMismatch)
			case errtypes.NotFound:
				w.WriteHeader(http.StatusNotFound)
			case errtypes.PermissionDenied:
				w.WriteHeader(http.StatusForbidden)
			case errtypes.InvalidCredentials:
				w.WriteHeader(http.StatusUnauthorized)
			case errtypes.InsufficientStorage:
				w.WriteHeader(http.StatusInsufficientStorage)
			case errtypes.PreconditionFailed, errtypes.Aborted, errtypes.AlreadyExists:
				w.WriteHeader(http.StatusPreconditionFailed)
			default:
				sublog.Error().Err(v).Msg("error uploading file")
				w.WriteHeader(http.StatusInternalServerError)
			}
			return
		default:
			w.WriteHeader(http.StatusNotImplemented)
		}
	})
	return h, nil
}
