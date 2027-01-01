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

package tus

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"runtime"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/go-viper/mapstructure/v2"
	"github.com/pkg/errors"
	"github.com/rs/zerolog"
	tusd "github.com/tus/tusd/v2/pkg/handler"
	"golang.org/x/exp/slog"

	"github.com/opencloud-eu/opencloud/reva/internal/http/services/owncloud/ocdav/net"
	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/audit"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/rhttp/datatx"
	"github.com/opencloud-eu/opencloud/reva/pkg/rhttp/datatx/manager/registry"
	"github.com/opencloud-eu/opencloud/reva/pkg/rhttp/datatx/metrics"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/opencloud-eu/opencloud/reva/pkg/upload"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

func init() {
	registry.Register("tus", New)
}

type TusConfig struct {
	CorsEnabled          bool   `mapstructure:"cors_enabled"`
	CorsAllowOrigin      string `mapstructure:"cors_allow_origin"`
	CorsAllowCredentials bool   `mapstructure:"cors_allow_credentials"`
	CorsAllowMethods     string `mapstructure:"cors_allow_methods"`
	CorsAllowHeaders     string `mapstructure:"cors_allow_headers"`
	CorsMaxAge           string `mapstructure:"cors_max_age"`
	CorsExposeHeaders    string `mapstructure:"cors_expose_headers"`
}

type manager struct {
	conf      *TusConfig
	publisher events.Publisher
	emitter   audit.Emitter
	log       *zerolog.Logger
}

func parseConfig(m map[string]interface{}) (*TusConfig, error) {
	c := &TusConfig{}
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

	l := log.With().Str("datatx", "tus").Logger()

	return &manager{
		conf:      c,
		publisher: publisher,
		emitter:   emitter,
		log:       &l,
	}, nil
}

func (m *manager) Handler(coord upload.Coordinator, fs storage.FS) (http.Handler, error) {
	// such a driver creates a new file under the id minted at initiate, so that id is
	// already the file's
	nc, ok := fs.(storage.NodeCreator)
	createsNode := ok && nc.PrepareCreatesNode()

	// A storage backend for tusd may consist of multiple different parts which
	// handle upload creation, locking, termination and so on. The composer is a
	// place where all those separated pieces are joined together.
	composer := tusd.NewStoreComposer()

	// the coordinator serves the tus protocol on behalf of every driver
	coord.UseIn(composer)

	config := tusd.Config{
		StoreComposer:         composer,
		NotifyCompleteUploads: true,
		Logger:                slog.New(tusdLogger{log: m.log}),
		// Add the finalized resource's id, etag, mtime and permissions to the last chunk's response
		// (see preFinishResponseCallback). https://github.com/opencloud-eu/opencloud/issues/2409
		PreFinishResponseCallback: m.preFinishResponseCallback(coord),
	}

	if m.conf.CorsEnabled {
		allowOrigin, err := regexp.Compile(m.conf.CorsAllowOrigin)
		if m.conf.CorsAllowOrigin != "" && err != nil {
			return nil, err
		}

		config.Cors = &tusd.CorsConfig{
			Disable:          false,
			AllowOrigin:      allowOrigin,
			AllowCredentials: m.conf.CorsAllowCredentials,
			AllowMethods:     m.conf.CorsAllowMethods,
			AllowHeaders:     m.conf.CorsAllowHeaders,
			MaxAge:           m.conf.CorsMaxAge,
			ExposeHeaders:    m.conf.CorsExposeHeaders,
		}
	}

	handler, err := tusd.NewUnroutedHandler(config)
	if err != nil {
		return nil, err
	}

	go func() {
		for {
			ev := <-handler.CompleteUploads
			// tus erases its info files, so read the session back for the event's properties
			ups, err := coord.ListUploadSessions(context.Background(), storage.UploadSessionFilter{ID: &ev.Upload.ID})
			if err != nil {
				appctx.GetLogger(context.Background()).Error().Err(err).Str("session", ev.Upload.ID).Msg("failed to list upload session")
				continue
			}
			if len(ups) < 1 {
				appctx.GetLogger(context.Background()).Error().Str("session", ev.Upload.ID).Msg("upload session not found")
				continue
			}
			up := ups[0]
			executant := up.Executant()
			ref := up.Reference()
			if m.publisher != nil {
				if err := datatx.EmitFileUploadedEvent(up.SpaceOwner(), &executant, &ref, m.publisher); err != nil {
					appctx.GetLogger(context.Background()).Error().Err(err).Msg("failed to publish FileUploaded event")
				}
			}
			ua := tusUploadAudit(up, ev.HTTPRequest.Header.Get(audit.Header), ev.Upload.MetaData["filename"])
			ua.FS = fs
			datatx.EmitUploadAudit(ev.Context, m.emitter, ua)
		}
	}()

	h := handler.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sublog := m.log.With().Str("uploadid", r.URL.Path).Logger()
		r = r.WithContext(appctx.WithLogger(r.Context(), &sublog))
		method := r.Method
		// https://github.com/tus/tus-resumable-upload-protocol/blob/master/protocol.md#x-http-method-override
		if r.Header.Get("X-HTTP-Method-Override") != "" {
			method = r.Header.Get("X-HTTP-Method-Override")
		}

		switch method {
		case "POST":
			metrics.UploadsActive.Add(1)
			defer func() {
				metrics.UploadsActive.Sub(1)
			}()
			// set etag, mtime and file id
			setHeaders(coord, createsNode, w, r)
			handler.PostFile(w, r)
		case "HEAD":
			handler.HeadFile(w, r)
		case "PATCH":
			metrics.UploadsActive.Add(1)
			defer func() {
				metrics.UploadsActive.Sub(1)
			}()
			// set etag, mtime and file id
			setHeaders(coord, createsNode, w, r)
			handler.PatchFile(w, r)
		case "DELETE":
			handler.DelFile(w, r)
		case "GET":
			metrics.DownloadsActive.Add(1)
			defer func() {
				metrics.DownloadsActive.Sub(1)
			}()
			// NOTE: this is breaking change - allthought it does not seem to be used
			// We can make a switch here depending on some header value if that is needed
			// download.GetOrHeadFile(w, r, fs, "")
			handler.GetFile(w, r)
		default:
			w.WriteHeader(http.StatusNotImplemented)
		}
	}))

	return h, nil
}

// preFinishResponseCallback returns the tusd callback that runs when an upload completes. Before
// the final response is written, it looks up the finalized resource and attaches its id, etag,
// mtime and WebDAV permissions to the response headers, so clients do not need a follow-up
// PROPFIND after the last chunk. The ocdav gateway passes them on for the creation-with-upload
// path. The upload coordinator resolves the resource as the upload's
// executant (the data path's transfer token carries no user identity), so this layer does not
// reconstruct the user. It is best effort: it logs any lookup failure and still completes the upload (the
// client falls back to a PROPFIND). https://github.com/opencloud-eu/opencloud/issues/2409
func (m *manager) preFinishResponseCallback(r any) func(tusd.HookEvent) (tusd.HTTPResponse, error) {
	resolver, ok := r.(storage.UploadSessionResolver)
	return func(hook tusd.HookEvent) (tusd.HTTPResponse, error) {
		resp := tusd.HTTPResponse{Header: tusd.HTTPHeader{}}
		if !ok {
			// nothing resolves the upload; the client falls back to a PROPFIND
			return resp, nil
		}

		ri, ctx, err := resolver.ResolveUpload(hook.Context, hook.Upload)
		if err != nil || ri == nil {
			// The stat can fail for a finished upload (for example an expired upload token or a
			// removed node); the client recovers with a PROPFIND, so this is a warning, not an error.
			m.log.Warn().Err(err).Str("uploadid", hook.Upload.ID).Msg("could not stat finished upload, not setting etag/permission headers")
			return resp, nil
		}

		if etag := ri.GetEtag(); etag != "" {
			resp.Header[net.HeaderOCETag] = etag
			resp.Header[net.HeaderETag] = etag
		}

		// A public link or OCM upload runs as the user who shared the resource,
		// so these would be that user's permissions. The ones of the link or
		// share are not known here, the client gets them with a PROPFIND.
		if u, ok := ctxpkg.ContextGetUser(ctx); !ok || !utils.ExistsInOpaque(u.GetOpaque(), "impersonating-user") {
			resp.Header[net.HeaderOCPermissions] = net.WebDAVPermissions(ctx, ri)
		}

		// a new file may only get its id when the upload is committed
		if id := ri.GetId(); id.GetOpaqueId() != "" {
			if id.GetStorageId() == "" {
				// the storage driver does not know the provider id, the session does
				id = &provider.ResourceId{StorageId: hook.Upload.MetaData["providerID"], SpaceId: id.GetSpaceId(), OpaqueId: id.GetOpaqueId()}
			}
			resp.Header[net.HeaderOCFileID] = storagespace.FormatResourceID(id)
		}
		if ri.GetMtime() != nil {
			resp.Header[net.HeaderLastModified] = net.RFC1123Z(ri.GetMtime())
		}

		return resp, nil
	}
}

func setHeaders(coord upload.Coordinator, createsNode bool, w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := path.Base(r.URL.Path)
	upload, err := coord.GetUpload(ctx, id)
	if err != nil {
		appctx.GetLogger(ctx).Error().Err(err).Msg("could not get upload from storage")
		return
	}
	info, err := upload.GetInfo(ctx)
	if err != nil {
		appctx.GetLogger(ctx).Error().Err(err).Msg("could not get upload info for upload")
		return
	}
	expires := info.MetaData["expires"]
	if expires != "" {
		if t, err := utils.MTimeToTime(expires); err == nil {
			w.Header().Set(net.HeaderTusUploadExpires, t.UTC().Format(http.TimeFormat))
		}
	}
	if id := fileID(info, createsNode); id != "" {
		w.Header().Set(net.HeaderOCFileID, id)
	}
}

// fileID returns the id of the file an upload writes, or "" while it is not known yet:
// a new file's id is only valid once the upload commits, unless the driver creates the
// file under the id minted at initiate.
func fileID(info tusd.FileInfo, createsNode bool) string {
	if info.Storage[string(upload.StorageKeyNodeExists)] != "true" && !createsNode {
		return ""
	}
	return storagespace.FormatResourceID(&provider.ResourceId{
		StorageId: info.MetaData["providerID"],
		SpaceId:   info.Storage[string(upload.StorageKeySpaceRoot)],
		OpaqueId:  info.Storage[string(upload.StorageKeyNodeID)],
	})
}

// tusdLogger is a logger implementation (slog) for tusd that uses zerolog.
type tusdLogger struct {
	log *zerolog.Logger
}

// Handle handles the record
func (l tusdLogger) Handle(_ context.Context, r slog.Record) error {
	var logev *zerolog.Event
	switch r.Level {
	case slog.LevelDebug:
		logev = l.log.Debug()
	case slog.LevelInfo:
		logev = l.log.Info()
	case slog.LevelWarn:
		logev = l.log.Warn()
	case slog.LevelError:
		logev = l.log.Error()
	}
	// Extract caller information from slog.Record only for debug and info levels
	if (r.Level == slog.LevelDebug || r.Level == slog.LevelInfo) && r.PC != 0 {
		frames := runtime.CallersFrames([]uintptr{r.PC})
		frame, _ := frames.Next()
		// add line using zerolog's caller format
		logev = logev.Str("line", fmt.Sprintf("%s:%d", frame.File, frame.Line))
	}
	r.Attrs(func(a slog.Attr) bool {
		// Resolve the Attr's value before doing anything else.
		a.Value = a.Value.Resolve()
		// Ignore empty Attrs.
		if a.Equal(slog.Attr{}) {
			return true
		}
		switch a.Value.Kind() {
		case slog.KindBool:
			logev = logev.Bool(a.Key, a.Value.Bool())
		case slog.KindInt64:
			logev = logev.Int64(a.Key, a.Value.Int64())
		default:
			logev = logev.Str(a.Key, a.Value.String())
		}
		return true
	})
	logev.Msg(r.Message)
	return nil
}

// Enabled returns true
func (l tusdLogger) Enabled(_ context.Context, _ slog.Level) bool { return true }

// WithAttrs creates a new logger with the given attributes
func (l tusdLogger) WithAttrs(attr []slog.Attr) slog.Handler {
	fields := make(map[string]interface{}, len(attr))
	for _, a := range attr {
		switch a.Value.Kind() {
		case slog.KindBool:
			fields[a.Key] = a.Value.Bool()
		case slog.KindInt64:
			fields[a.Key] = a.Value.Int64()
		case slog.KindUint64:
			fields[a.Key] = a.Value.Uint64()
		case slog.KindFloat64:
			fields[a.Key] = a.Value.Float64()
		default:
			fields[a.Key] = a.Value.String()
		}
	}
	c := l.log.With().Fields(fields).Logger()
	sLog := tusdLogger{log: &c}
	return sLog
}

// WithGroup is not implemented
func (l tusdLogger) WithGroup(name string) slog.Handler { return l }

// tusUploadAudit describes a finished tus upload. The data requests carry a
// transfer token, so the user, the public link, the auth method and the path
// come from the upload session.
func tusUploadAudit(up storage.UploadSession, header, filename string) datatx.UploadAudit {
	ref := up.Reference()
	ua := datatx.UploadAudit{Header: header, Ref: &ref, ID: ref.GetResourceId(), Name: filename}
	executant := up.Executant()
	ua.Executant = &userpb.User{Id: &executant}
	if s, ok := up.(upload.Session); ok {
		ua.Executant = s.ExecutantUser()
		ua.Initial, ua.PublicShareID = s.AuditOrigin()
		// the path in the space, like the other file events
		ua.Ref = &provider.Reference{
			ResourceId: &provider.ResourceId{StorageId: s.ProviderID(), SpaceId: s.SpaceID(), OpaqueId: s.SpaceID()},
			Path:       utils.MakeRelativePath(path.Join(s.Dir(), s.Filename())),
		}
	}
	return ua
}
