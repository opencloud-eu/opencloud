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

package ocdav

import (
	"context"
	"io"
	"net/http"
	"path"
	"strconv"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/internal/http/services/datagateway"
	"github.com/opencloud-eu/opencloud/reva/internal/http/services/owncloud/ocdav/errors"
	"github.com/opencloud-eu/opencloud/reva/internal/http/services/owncloud/ocdav/net"
	"github.com/opencloud-eu/opencloud/reva/internal/http/services/owncloud/ocdav/spacelookup"
	"github.com/opencloud-eu/opencloud/reva/pkg/appctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/audit"
	"github.com/opencloud-eu/opencloud/reva/pkg/logsafe"
	"github.com/opencloud-eu/opencloud/reva/pkg/rhttp"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/rs/zerolog"
)

func (s *svc) handlePathGet(w http.ResponseWriter, r *http.Request, ns string) {
	ctx, span := appctx.GetTracerProvider(r.Context()).Tracer(tracerName).Start(r.Context(), "get")
	defer span.End()

	fn := path.Join(ns, r.URL.Path)

	sublog := appctx.GetLogger(ctx).With().Str("path", logsafe.Path(fn)).Str("svc", "ocdav").Str("handler", "get").Logger()

	space, status, err := spacelookup.LookUpStorageSpaceForPath(ctx, s.gatewaySelector, fn)
	if err != nil {
		sublog.Error().Err(err).Str("path", logsafe.Path(fn)).Msg("failed to look up storage space")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if status.Code != rpc.Code_CODE_OK {
		errors.HandleErrorStatus(&sublog, w, status)
		return
	}

	s.handleGet(ctx, w, r, spacelookup.MakeRelativeReference(space, fn, false), "spaces", sublog)
}

func (s *svc) handleGet(ctx context.Context, w http.ResponseWriter, r *http.Request, ref *provider.Reference, dlProtocol string, log zerolog.Logger) {
	s.get(ctx, w, r, ref, dlProtocol, nil, log)
}

// handleVersionGet serves the version key of the file rid, also while the current version is
// in processing. The storage refuses a version that is in processing itself. Only a key the
// storage lists as a version of the file gets around the check whether it is in processing:
// anything else, e.g. the id of the file itself, is checked like any other file.
func (s *svc) handleVersionGet(ctx context.Context, w http.ResponseWriter, r *http.Request, rid *provider.ResourceId, key string, ref *provider.Reference, log zerolog.Logger) {
	isVersion := func(client gateway.GatewayAPIClient) bool {
		return isVersionOf(ctx, client, rid, key, log)
	}
	s.get(ctx, w, r, ref, "spaces", isVersion, log)
}

// isVersionOf reports whether key is one of the versions the storage lists for the file rid.
// It reports false if they can't be listed.
func isVersionOf(ctx context.Context, client gateway.GatewayAPIClient, rid *provider.ResourceId, key string, log zerolog.Logger) bool {
	res, err := client.ListFileVersions(ctx, &provider.ListFileVersionsRequest{Ref: &provider.Reference{ResourceId: rid}})
	switch {
	case err != nil:
		log.Error().Err(err).Msg("error listing file versions")
		return false
	case res.GetStatus().GetCode() != rpc.Code_CODE_OK:
		log.Debug().Interface("status", res.GetStatus()).Msg("could not list file versions")
		return false
	}
	for _, v := range res.GetVersions() {
		if v.GetKey() == key {
			return true
		}
	}
	return false
}

// get serves the content of ref. A file in processing is not served, its content is not
// available before processing finished, unless isEarlierVersion reports that ref is an earlier
// version of a file. It is asked only for a file in processing.
func (s *svc) get(ctx context.Context, w http.ResponseWriter, r *http.Request, ref *provider.Reference, dlProtocol string, isEarlierVersion func(gateway.GatewayAPIClient) bool, log zerolog.Logger) {
	client, err := s.gatewaySelector.Next()
	if err != nil {
		log.Error().Err(err).Msg("error selecting next client")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	sReq := &provider.StatRequest{
		Ref: ref,
	}
	sRes, err := client.Stat(ctx, sReq)
	if err != nil {
		log.Error().Err(err).Msg("error stat resource")
		w.WriteHeader(http.StatusInternalServerError)
		return
	} else if sRes.Status.Code != rpc.Code_CODE_OK {
		errors.HandleErrorStatus(&log, w, sRes.Status)
		return
	}

	if sRes.Info.Type != provider.ResourceType_RESOURCE_TYPE_FILE {
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusOK)
		return
	}

	// the stat of an earlier version reports the status of the current version
	if status := utils.ReadPlainFromOpaque(sRes.GetInfo().GetOpaque(), "status"); status == "processing" &&
		(isEarlierVersion == nil || !isEarlierVersion(client)) {
		w.WriteHeader(http.StatusTooEarly)
		return
	}

	dReq := &provider.InitiateFileDownloadRequest{Ref: ref}
	dRes, err := client.InitiateFileDownload(ctx, dReq)
	switch {
	case err != nil:
		log.Error().Err(err).Msg("error initiating file download")
		w.WriteHeader(http.StatusInternalServerError)
		return
	case dRes.Status.Code != rpc.Code_CODE_OK:
		errors.HandleErrorStatus(&log, w, dRes.Status)
		return
	}

	var ep, token string
	for _, p := range dRes.Protocols {
		if p.Protocol == dlProtocol {
			ep, token = p.DownloadEndpoint, p.Token
		}
	}

	httpReq, err := rhttp.NewRequest(ctx, http.MethodGet, ep, nil)
	if err != nil {
		log.Error().Err(err).Msg("error creating http request")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	httpReq.Header.Set(datagateway.TokenTransportHeader, token)
	// marks the transfer as a download the client asked for, the data provider audits it
	if v := r.Header.Get(audit.Header); v != "" {
		httpReq.Header.Set(audit.Header, v)
	}

	if r.Header.Get(net.HeaderRange) != "" {
		httpReq.Header.Set(net.HeaderRange, r.Header.Get(net.HeaderRange))
	}

	httpClient := s.client

	httpRes, err := httpClient.Do(httpReq)
	if err != nil {
		log.Error().Err(err).Msg("error performing http request")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	defer httpRes.Body.Close()

	// copy only the headers relevant for the content served by the datagateway
	// more headers are already present from the GET request
	copyHeader(w.Header(), httpRes.Header, net.HeaderContentType)
	copyHeader(w.Header(), httpRes.Header, net.HeaderContentLength)
	copyHeader(w.Header(), httpRes.Header, net.HeaderContentRange)
	copyHeader(w.Header(), httpRes.Header, net.HeaderOCFileID)
	copyHeader(w.Header(), httpRes.Header, net.HeaderOCETag)
	copyHeader(w.Header(), httpRes.Header, net.HeaderOCChecksum)
	copyHeader(w.Header(), httpRes.Header, net.HeaderETag)
	copyHeader(w.Header(), httpRes.Header, net.HeaderLastModified)
	copyHeader(w.Header(), httpRes.Header, net.HeaderAcceptRanges)
	copyHeader(w.Header(), httpRes.Header, net.HeaderContentDisposistion)

	w.WriteHeader(httpRes.StatusCode)

	if httpRes.StatusCode != http.StatusOK && httpRes.StatusCode != http.StatusPartialContent {
		// swallow the body and set content-length to 0 to prevent reverse proxies from trying to read from it
		w.Header().Set("Content-Length", "0")
		return
	}

	var c int64
	if c, err = io.Copy(w, httpRes.Body); err != nil {
		log.Error().Err(err).Msg("error finishing copying data to response")
	}
	if httpRes.Header.Get(net.HeaderContentLength) != "" {
		i, err := strconv.ParseInt(httpRes.Header.Get(net.HeaderContentLength), 10, 64)
		if err != nil {
			log.Error().Err(err).Str("content-length", httpRes.Header.Get(net.HeaderContentLength)).Msg("invalid content length in datagateway response")
		}
		if i != c {
			log.Error().Int64("content-length", i).Int64("transferred-bytes", c).Msg("content length vs transferred bytes mismatch")
		}
	}
	// TODO we need to send the If-Match etag in the GET to the datagateway to prevent race conditions between stating and reading the file
}

func copyHeader(dist, src http.Header, header string) {
	if src.Get(header) != "" {
		dist.Set(header, src.Get(header))
	}
}

func (s *svc) handleSpacesGet(w http.ResponseWriter, r *http.Request, spaceID string) {
	ctx, span := appctx.GetTracerProvider(r.Context()).Tracer(tracerName).Start(r.Context(), "spaces_get")
	defer span.End()

	sublog := appctx.GetLogger(ctx).With().Str("path", r.URL.Path).Str("spaceid", spaceID).Str("handler", "get").Logger()

	ref, err := spacelookup.MakeStorageSpaceReference(spaceID, r.URL.Path)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	s.handleGet(ctx, w, r, &ref, "spaces", sublog)
}
