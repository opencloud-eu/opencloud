package svc

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	cs3rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	collaboration "github.com/cs3org/go-cs3apis/cs3/sharing/collaboration/v1beta1"
	storageprovider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/render"
	"github.com/google/uuid"
	libregraph "github.com/opencloud-eu/libre-graph-api-go"
	revactx "github.com/opencloud-eu/reva/v3/pkg/ctx"
	"github.com/opencloud-eu/reva/v3/pkg/storagespace"
	"github.com/opencloud-eu/reva/v3/pkg/utils"

	"github.com/opencloud-eu/opencloud/services/graph/pkg/errorcode"
)

const (
	// _bundlesFolder must match bundlesFolder in services/search/pkg/search/service.go.
	_bundlesFolder       = ".bundles"
	_bundleNameKey       = "oc.bundle.name"
	_bundleTypeKey       = "oc.bundle.type"
	_bundleChildCountKey = "oc.bundle.childCount"
	_nodeGrantsKey       = "oc.nodegrants"
)

var (
	_bundleMetadataKeys     = []string{_bundleNameKey, _bundleTypeKey, _bundleChildCountKey}
	_bundleItemPermissions  = &storageprovider.ResourcePermissions{Stat: true, InitiateFileDownload: true}
	_bundleTransferAttempts = 100
	_bundleUpdateAttempts   = 5
)

type bundleContent struct {
	Version int      `json:"version"`
	Items   []string `json:"items"`
	Trashed []string `json:"trashed,omitempty"`
}

func (c *bundleContent) childCount() int {
	n := 0
	for _, id := range c.Items {
		if !slices.Contains(c.Trashed, id) {
			n++
		}
	}
	return n
}

func isBundle(info *storageprovider.ResourceInfo) bool {
	_, ok := info.GetArbitraryMetadata().GetMetadata()[_bundleNameKey]
	return ok
}

func bundleFacet(info *storageprovider.ResourceInfo) (*libregraph.Bundle, string, bool) {
	md := info.GetArbitraryMetadata().GetMetadata()
	name, ok := md[_bundleNameKey]
	if !ok {
		return nil, "", false
	}
	bundle := libregraph.NewBundle()
	if count, err := strconv.ParseInt(md[_bundleChildCountKey], 10, 32); err == nil {
		bundle.SetChildCount(int32(count))
	}
	if t := md[_bundleTypeKey]; t != "" {
		bundle.SetLibreGraphType(t)
	}
	return bundle, name, true
}

func applyBundleFacet(item *libregraph.DriveItem, info *storageprovider.ResourceInfo) {
	bundle, name, ok := bundleFacet(info)
	if item == nil || !ok {
		return
	}
	item.Bundle = bundle
	item.File = nil
	item.Folder = nil
	item.SetName(name)
	item.WebUrl = nil
	if ref := item.ParentReference; ref != nil && ref.GetDriveId() == storagespace.FormatStorageID(info.GetId().GetStorageId(), info.GetId().GetSpaceId()) {
		item.ParentReference = &libregraph.ItemReference{DriveId: ref.DriveId}
		if ref.GetDriveType() != "" {
			item.ParentReference.DriveType = ref.DriveType
		}
	}
}

func applyRemoteBundleFacet(item *libregraph.RemoteItem, info *storageprovider.ResourceInfo) {
	bundle, name, ok := bundleFacet(info)
	if item == nil || !ok {
		return
	}
	item.Bundle = bundle
	item.File = nil
	item.Folder = nil
	item.SetName(name)
}

// withHiddenAccess lets the bundle routes reach the bundle files, which reva hides from all other requests.
func withHiddenAccess(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(revactx.ContextSetHiddenAccess(r.Context())))
	})
}

func (g Graph) mountBundles(r chi.Router) {
	r.Route("/bundles", func(r chi.Router) {
		r.Use(withHiddenAccess)
		r.Get("/", g.ListBundles)
		r.Post("/", g.CreateBundle)
		r.Route("/{itemID}", func(r chi.Router) {
			r.Get("/", g.GetBundle)
			r.Post("/children", g.AddBundleChild)
			r.Delete("/children/{childID}", g.RemoveBundleChild)
		})
	})
}

// bundleItemHandler serves requests on drive items with bundle when the item is a bundle, and with other otherwise.
func (g Graph) bundleItemHandler(bundle, other http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		driveID, itemID, err := g.itemIDParams(r)
		if err != nil || IsShareJail(driveID) {
			other(w, r)
			return
		}
		if _, err := g.statBundle(r.Context(), &storageprovider.Reference{ResourceId: itemID}); err != nil {
			other(w, r)
			return
		}
		bundle(w, r.WithContext(revactx.ContextSetHiddenAccess(r.Context())))
	}
}

func bundleLinksNotSupported(w http.ResponseWriter, r *http.Request) {
	errorcode.NotSupported.Render(w, r, http.StatusBadRequest, "links to bundles are not supported")
}

func notImplemented(w http.ResponseWriter, r *http.Request) {
	errorcode.NotSupported.Render(w, r, http.StatusNotImplemented, "not implemented")
}

func bundlesFolderRef(driveID *storageprovider.ResourceId) *storageprovider.Reference {
	return &storageprovider.Reference{
		ResourceId: &storageprovider.ResourceId{
			StorageId: driveID.GetStorageId(),
			SpaceId:   driveID.GetSpaceId(),
			OpaqueId:  driveID.GetSpaceId(),
		},
		Path: utils.MakeRelativePath(_bundlesFolder),
	}
}

func statusError(st *cs3rpc.Status, err error) error {
	if err != nil {
		return errorcode.New(errorcode.GeneralException, err.Error())
	}
	switch st.GetCode() {
	case cs3rpc.Code_CODE_OK:
		return nil
	case cs3rpc.Code_CODE_NOT_FOUND:
		return errorcode.New(errorcode.ItemNotFound, st.GetMessage())
	case cs3rpc.Code_CODE_PERMISSION_DENIED:
		return errorcode.New(errorcode.AccessDenied, st.GetMessage())
	case cs3rpc.Code_CODE_INVALID_ARGUMENT, cs3rpc.Code_CODE_FAILED_PRECONDITION:
		return errorcode.New(errorcode.InvalidRequest, st.GetMessage())
	default:
		return errorcode.New(errorcode.GeneralException, st.GetMessage())
	}
}

func (g Graph) statBundle(ctx context.Context, ref *storageprovider.Reference) (*storageprovider.ResourceInfo, error) {
	gatewayClient, err := g.gatewaySelector.Next()
	if err != nil {
		return nil, errorcode.New(errorcode.ServiceNotAvailable, err.Error())
	}
	res, err := gatewayClient.Stat(ctx, &storageprovider.StatRequest{Ref: ref, ArbitraryMetadataKeys: _bundleMetadataKeys})
	if err := statusError(res.GetStatus(), err); err != nil {
		return nil, err
	}
	if !isBundle(res.GetInfo()) {
		return nil, errorcode.New(errorcode.ItemNotFound, "bundle not found")
	}
	return res.GetInfo(), nil
}

func (g Graph) itemIDParams(r *http.Request) (*storageprovider.ResourceId, *storageprovider.ResourceId, error) {
	if chi.URLParam(r, "driveItemID") == "" {
		return GetDriveAndItemIDParam(r, g.logger)
	}
	driveID, err := parseIDParam(r, "driveID")
	if err != nil {
		return nil, nil, errorcode.New(errorcode.InvalidRequest, "invalid driveID")
	}
	itemID, err := parseIDParam(r, "driveItemID")
	if err != nil {
		return nil, nil, errorcode.New(errorcode.InvalidRequest, "invalid itemID")
	}
	return &driveID, &itemID, nil
}

func (g Graph) bundleFromRequest(r *http.Request) (*storageprovider.ResourceInfo, error) {
	_, itemID, err := g.itemIDParams(r)
	if err != nil {
		return nil, err
	}
	return g.statBundle(r.Context(), &storageprovider.Reference{ResourceId: itemID})
}

func (g Graph) bundleDriveItem(info *storageprovider.ResourceInfo) (*libregraph.DriveItem, error) {
	item, err := cs3ResourceToDriveItem(g.logger, g.publicBaseURL, info)
	if err != nil {
		return nil, err
	}
	applyBundleFacet(item, info)
	return item, nil
}

func (g Graph) transferClient() *http.Client {
	return &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: g.config.Spaces.Insecure}, //nolint:gosec
		},
	}
}

var errBundleChanged = errorcode.New(errorcode.PreconditionFailed, "bundle was changed concurrently")

var errBundleProcessing = errorcode.New(errorcode.GeneralException, "bundle upload still processing")

// readBundleContent waits while the last write of the bundle is still being processed.
func (g Graph) readBundleContent(ctx context.Context, id *storageprovider.ResourceId) (*bundleContent, string, error) {
	for range _bundleTransferAttempts {
		content, etag, err := g.downloadBundleContent(ctx, id)
		if !errors.Is(err, errBundleProcessing) {
			return content, etag, err
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, "", errBundleProcessing
}

func (g Graph) downloadBundleContent(ctx context.Context, id *storageprovider.ResourceId) (*bundleContent, string, error) {
	gatewayClient, err := g.gatewaySelector.Next()
	if err != nil {
		return nil, "", errorcode.New(errorcode.ServiceNotAvailable, err.Error())
	}
	res, err := gatewayClient.InitiateFileDownload(ctx, &storageprovider.InitiateFileDownloadRequest{
		Ref: &storageprovider.Reference{ResourceId: id, Path: "."},
	})
	if err := statusError(res.GetStatus(), err); err != nil {
		return nil, "", err
	}
	var endpoint, transferToken string
	for _, p := range res.GetProtocols() {
		if p.GetProtocol() == "spaces" {
			endpoint, transferToken = p.GetDownloadEndpoint(), p.GetToken()
		}
	}
	if endpoint == "" {
		return nil, "", errorcode.New(errorcode.GeneralException, "no download protocol")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("X-Reva-Transfer", transferToken)
	req.Header.Set(revactx.TokenHeader, revactx.ContextMustGetToken(ctx))
	resp, err := g.transferClient().Do(req)
	if err != nil {
		return nil, "", errorcode.New(errorcode.GeneralException, err.Error())
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooEarly {
		return nil, "", errBundleProcessing
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", errorcode.New(errorcode.GeneralException, "bundle download: "+resp.Status)
	}
	content := &bundleContent{}
	if err := json.NewDecoder(resp.Body).Decode(content); err != nil {
		return nil, "", errorcode.New(errorcode.GeneralException, "bundle content: "+err.Error())
	}
	return content, resp.Header.Get("ETag"), nil
}

func (g Graph) writeBundleContent(ctx context.Context, ref *storageprovider.Reference, content *bundleContent, ifMatch string) error {
	content.Version = 1
	body, err := json.Marshal(content)
	if err != nil {
		return err
	}
	gatewayClient, err := g.gatewaySelector.Next()
	if err != nil {
		return errorcode.New(errorcode.ServiceNotAvailable, err.Error())
	}
	ireq := &storageprovider.InitiateFileUploadRequest{
		Ref:    ref,
		Opaque: utils.AppendPlainToOpaque(nil, "Upload-Length", strconv.Itoa(len(body))),
	}
	if ifMatch != "" {
		ireq.Options = &storageprovider.InitiateFileUploadRequest_IfMatch{IfMatch: ifMatch}
	}
	res, err := gatewayClient.InitiateFileUpload(ctx, ireq)
	if err == nil && res.GetStatus().GetCode() == cs3rpc.Code_CODE_ABORTED {
		return errBundleChanged
	}
	if err := statusError(res.GetStatus(), err); err != nil {
		return err
	}
	var endpoint, transferToken string
	for _, p := range res.GetProtocols() {
		if p.GetProtocol() == "simple" {
			endpoint, transferToken = p.GetUploadEndpoint(), p.GetToken()
		}
	}
	if endpoint == "" {
		return errorcode.New(errorcode.GeneralException, "no upload protocol")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("X-Reva-Transfer", transferToken)
	req.Header.Set(revactx.TokenHeader, revactx.ContextMustGetToken(ctx))
	req.ContentLength = int64(len(body))
	resp, err := g.transferClient().Do(req)
	if err != nil {
		return errorcode.New(errorcode.GeneralException, err.Error())
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusPreconditionFailed {
		return errBundleChanged
	}
	if resp.StatusCode >= http.StatusMultipleChoices {
		b, _ := io.ReadAll(resp.Body)
		return errorcode.New(errorcode.GeneralException, fmt.Sprintf("bundle upload: %s %s", resp.Status, b))
	}
	return g.awaitProcessed(ctx, ref)
}

// awaitProcessed waits for the upload postprocessing, which rewrites the node and would drop metadata set before it finished.
func (g Graph) awaitProcessed(ctx context.Context, ref *storageprovider.Reference) error {
	gatewayClient, err := g.gatewaySelector.Next()
	if err != nil {
		return errorcode.New(errorcode.ServiceNotAvailable, err.Error())
	}
	for range _bundleTransferAttempts {
		res, err := gatewayClient.Stat(ctx, &storageprovider.StatRequest{Ref: ref})
		if err == nil && res.GetStatus().GetCode() == cs3rpc.Code_CODE_OK &&
			utils.ReadPlainFromOpaque(res.GetInfo().GetOpaque(), "status") != "processing" {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errBundleProcessing
}

func (g Graph) setBundleMetadata(ctx context.Context, ref *storageprovider.Reference, md map[string]string) error {
	gatewayClient, err := g.gatewaySelector.Next()
	if err != nil {
		return errorcode.New(errorcode.ServiceNotAvailable, err.Error())
	}
	res, err := gatewayClient.SetArbitraryMetadata(ctx, &storageprovider.SetArbitraryMetadataRequest{
		Ref:               ref,
		ArbitraryMetadata: &storageprovider.ArbitraryMetadata{Metadata: md},
	})
	return statusError(res.GetStatus(), err)
}

func (g Graph) setNodeGrant(ctx context.Context, item, bundle *storageprovider.ResourceId, add bool) error {
	gatewayClient, err := g.gatewaySelector.Next()
	if err != nil {
		return errorcode.New(errorcode.ServiceNotAvailable, err.Error())
	}
	opaque := utils.AppendPlainToOpaque(nil, "nodegrant", storagespace.FormatResourceID(bundle))
	if add {
		res, err := gatewayClient.CreateShare(ctx, &collaboration.CreateShareRequest{
			Opaque:       opaque,
			ResourceInfo: &storageprovider.ResourceInfo{Id: item},
			Grant:        &collaboration.ShareGrant{Permissions: &collaboration.SharePermissions{Permissions: _bundleItemPermissions}},
		})
		if err == nil && res.GetStatus().GetCode() == cs3rpc.Code_CODE_ALREADY_EXISTS {
			return nil
		}
		return statusError(res.GetStatus(), err)
	}
	res, err := gatewayClient.RemoveShare(ctx, &collaboration.RemoveShareRequest{
		Opaque: opaque,
		Ref:    &collaboration.ShareReference{Spec: &collaboration.ShareReference_Key{Key: &collaboration.ShareKey{ResourceId: item}}},
	})
	if err == nil && res.GetStatus().GetCode() == cs3rpc.Code_CODE_NOT_FOUND {
		return nil
	}
	return statusError(res.GetStatus(), err)
}

func (g Graph) checkBundleItem(ctx context.Context, id string) (*storageprovider.ResourceId, error) {
	rid, err := storagespace.ParseID(id)
	if err != nil {
		return nil, errorcode.New(errorcode.InvalidRequest, "invalid item id "+id)
	}
	gatewayClient, err := g.gatewaySelector.Next()
	if err != nil {
		return nil, errorcode.New(errorcode.ServiceNotAvailable, err.Error())
	}
	res, err := gatewayClient.Stat(ctx, &storageprovider.StatRequest{Ref: &storageprovider.Reference{ResourceId: &rid}, ArbitraryMetadataKeys: _bundleMetadataKeys})
	if err := statusError(res.GetStatus(), err); err != nil {
		return nil, errorcode.New(errorcode.InvalidRequest, "item "+id+" is not accessible")
	}
	if isBundle(res.GetInfo()) {
		return nil, errorcode.New(errorcode.InvalidRequest, "bundles cannot contain bundles")
	}
	return res.GetInfo().GetId(), nil
}

// ListBundles lists the bundles of a drive.
func (g Graph) ListBundles(w http.ResponseWriter, r *http.Request) {
	driveID, err := parseIDParam(r, "driveID")
	if err != nil {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "invalid driveID")
		return
	}
	gatewayClient, err := g.gatewaySelector.Next()
	if err != nil {
		errorcode.ServiceNotAvailable.Render(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	res, err := gatewayClient.ListContainer(r.Context(), &storageprovider.ListContainerRequest{
		Ref:                   bundlesFolderRef(&driveID),
		ArbitraryMetadataKeys: _bundleMetadataKeys,
	})
	items := []libregraph.DriveItem{}
	if err == nil && res.GetStatus().GetCode() == cs3rpc.Code_CODE_OK {
		wanted, filtered := bundleTypeFilter(r.URL.Query().Get("$filter"))
		for _, info := range res.GetInfos() {
			if !isBundle(info) || (filtered && info.GetArbitraryMetadata().GetMetadata()[_bundleTypeKey] != wanted) {
				continue
			}
			item, err := g.bundleDriveItem(info)
			if err != nil {
				continue
			}
			items = append(items, *item)
		}
	}
	slices.SortFunc(items, func(a, b libregraph.DriveItem) int { return strings.Compare(a.GetName(), b.GetName()) })
	render.Status(r, http.StatusOK)
	render.JSON(w, r, &ListResponse{Value: items})
}

func bundleTypeFilter(filter string) (string, bool) {
	wanted, ok := strings.CutPrefix(strings.TrimSpace(filter), "bundle/@libre.graph.type eq ")
	return strings.Trim(wanted, "'"), ok
}

// CreateBundle creates a bundle in a drive.
func (g Graph) CreateBundle(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	driveID, err := parseIDParam(r, "driveID")
	if err != nil {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "invalid driveID")
		return
	}
	var req libregraph.DriveItem
	if err := StrictJSONUnmarshal(r.Body, &req); err != nil {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, err.Error())
		return
	}
	if req.Bundle == nil || strings.TrimSpace(req.GetName()) == "" {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "name and bundle facet are required")
		return
	}
	content := &bundleContent{Items: []string{}}
	itemIDs := []*storageprovider.ResourceId{}
	for _, child := range req.Children {
		id, err := g.checkBundleItem(ctx, child.GetId())
		if err != nil {
			errorcode.RenderError(w, r, err)
			return
		}
		if formatted := storagespace.FormatResourceID(id); !slices.Contains(content.Items, formatted) {
			content.Items = append(content.Items, formatted)
			itemIDs = append(itemIDs, id)
		}
	}

	gatewayClient, err := g.gatewaySelector.Next()
	if err != nil {
		errorcode.ServiceNotAvailable.Render(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	folder := bundlesFolderRef(&driveID)
	cres, err := gatewayClient.CreateContainer(ctx, &storageprovider.CreateContainerRequest{
		Ref:    folder,
		Opaque: utils.AppendPlainToOpaque(nil, "hidden", "true"),
	})
	if err != nil || (cres.GetStatus().GetCode() != cs3rpc.Code_CODE_OK && cres.GetStatus().GetCode() != cs3rpc.Code_CODE_ALREADY_EXISTS) {
		errorcode.RenderError(w, r, statusError(cres.GetStatus(), err))
		return
	}

	fileRef := &storageprovider.Reference{ResourceId: folder.GetResourceId(), Path: folder.GetPath() + "/" + uuid.NewString() + ".json"}
	if err := g.writeBundleContent(ctx, fileRef, content, ""); err != nil {
		errorcode.RenderError(w, r, err)
		return
	}
	md := map[string]string{
		_bundleNameKey:       req.GetName(),
		_bundleTypeKey:       req.Bundle.GetLibreGraphType(),
		_bundleChildCountKey: strconv.Itoa(len(content.Items)),
	}
	if err := g.setBundleMetadata(ctx, fileRef, md); err != nil {
		errorcode.RenderError(w, r, err)
		return
	}
	info, err := g.statBundle(ctx, fileRef)
	if err != nil {
		errorcode.RenderError(w, r, err)
		return
	}
	for _, id := range itemIDs {
		if err := g.setNodeGrant(ctx, id, info.GetId(), true); err != nil {
			g.logger.Warn().Err(err).Str("item", storagespace.FormatResourceID(id)).Msg("could not add bundle node grant")
		}
	}
	item, err := g.bundleDriveItem(info)
	if err != nil {
		errorcode.RenderError(w, r, err)
		return
	}
	render.Status(r, http.StatusCreated)
	render.JSON(w, r, item)
}

// GetBundle returns a bundle, with its children when expanded.
func (g Graph) GetBundle(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	info, err := g.bundleFromRequest(r)
	if err != nil {
		errorcode.RenderError(w, r, err)
		return
	}
	if !strings.Contains(r.URL.Query().Get("$expand"), "children") {
		item, err := g.bundleDriveItem(info)
		if err != nil {
			errorcode.RenderError(w, r, err)
			return
		}
		render.Status(r, http.StatusOK)
		render.JSON(w, r, item)
		return
	}

	children, info, err := g.bundleChildren(ctx, info)
	if err != nil {
		errorcode.RenderError(w, r, err)
		return
	}
	item, err := g.bundleDriveItem(info)
	if err != nil {
		errorcode.RenderError(w, r, err)
		return
	}
	item.Children = children
	render.Status(r, http.StatusOK)
	render.JSON(w, r, item)
}

// ListBundleChildren lists the driveItems a bundle references.
func (g Graph) ListBundleChildren(w http.ResponseWriter, r *http.Request) {
	info, err := g.bundleFromRequest(r)
	if err != nil {
		errorcode.RenderError(w, r, err)
		return
	}
	children, _, err := g.bundleChildren(r.Context(), info)
	if err != nil {
		errorcode.RenderError(w, r, err)
		return
	}
	render.Status(r, http.StatusOK)
	render.JSON(w, r, &ListResponse{Value: children})
}

// bundleChildren returns the children of a bundle that are not in the trash and can be read.
func (g Graph) bundleChildren(ctx context.Context, info *storageprovider.ResourceInfo) ([]libregraph.DriveItem, *storageprovider.ResourceInfo, error) {
	content, _, err := g.readBundleContent(ctx, info.GetId())
	if err != nil {
		return nil, nil, err
	}
	gatewayClient, err := g.gatewaySelector.Next()
	if err != nil {
		return nil, nil, errorcode.New(errorcode.ServiceNotAvailable, err.Error())
	}
	children := []libregraph.DriveItem{}
	for _, id := range content.Items {
		if slices.Contains(content.Trashed, id) {
			continue
		}
		rid, err := storagespace.ParseID(id)
		if err != nil {
			continue
		}
		res, err := gatewayClient.Stat(ctx, &storageprovider.StatRequest{Ref: &storageprovider.Reference{ResourceId: &rid}})
		if err != nil || res.GetStatus().GetCode() != cs3rpc.Code_CODE_OK {
			continue
		}
		if child, err := cs3ResourceToDriveItem(g.logger, g.publicBaseURL, res.GetInfo()); err == nil {
			children = append(children, *child)
		}
	}
	return children, info, nil
}

// UpdateBundle renames a bundle or changes its type.
func (g Graph) UpdateBundle(w http.ResponseWriter, r *http.Request) {
	info, err := g.bundleFromRequest(r)
	if err != nil {
		errorcode.RenderError(w, r, err)
		return
	}
	var req libregraph.DriveItem
	if err := StrictJSONUnmarshal(r.Body, &req); err != nil {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, err.Error())
		return
	}
	if ifMatch := r.Header.Get("If-Match"); ifMatch != "" && strings.Trim(ifMatch, `"`) != strings.Trim(info.GetEtag(), `"`) {
		errorcode.PreconditionFailed.Render(w, r, http.StatusPreconditionFailed, "bundle was changed")
		return
	}
	md := map[string]string{}
	if req.Name != nil {
		if strings.TrimSpace(req.GetName()) == "" {
			errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "name must not be empty")
			return
		}
		md[_bundleNameKey] = req.GetName()
	}
	if req.Bundle != nil && req.Bundle.LibreGraphType != nil {
		md[_bundleTypeKey] = req.Bundle.GetLibreGraphType()
	}
	ref := &storageprovider.Reference{ResourceId: info.GetId()}
	if len(md) > 0 {
		if err := g.touchBundle(r.Context(), ref, r.Header.Get("If-Match")); err != nil {
			errorcode.RenderError(w, r, err)
			return
		}
		if err := g.setBundleMetadata(r.Context(), ref, md); err != nil {
			errorcode.RenderError(w, r, err)
			return
		}
	}
	info, err = g.statBundle(r.Context(), ref)
	if err != nil {
		errorcode.RenderError(w, r, err)
		return
	}
	item, err := g.bundleDriveItem(info)
	if err != nil {
		errorcode.RenderError(w, r, err)
		return
	}
	render.Status(r, http.StatusOK)
	render.JSON(w, r, item)
}

// touchBundle rewrites the content of a bundle, which gives it a new eTag. With ifMatch it fails if the bundle has another eTag.
func (g Graph) touchBundle(ctx context.Context, ref *storageprovider.Reference, ifMatch string) error {
	content, etag, err := g.readBundleContent(ctx, ref.GetResourceId())
	if err != nil {
		return err
	}
	if ifMatch == "" {
		ifMatch = etag
	}
	return g.writeBundleContent(ctx, ref, content, ifMatch)
}

// DeleteBundle permanently deletes a bundle. The node grants on its items grant nothing afterwards.
func (g Graph) DeleteBundle(w http.ResponseWriter, r *http.Request) {
	info, err := g.bundleFromRequest(r)
	if err != nil {
		errorcode.RenderError(w, r, err)
		return
	}
	gatewayClient, err := g.gatewaySelector.Next()
	if err != nil {
		errorcode.ServiceNotAvailable.Render(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	res, err := gatewayClient.Delete(r.Context(), &storageprovider.DeleteRequest{Ref: &storageprovider.Reference{ResourceId: info.GetId()}})
	if err := statusError(res.GetStatus(), err); err != nil {
		errorcode.RenderError(w, r, err)
		return
	}
	pres, err := gatewayClient.PurgeRecycle(r.Context(), &storageprovider.PurgeRecycleRequest{
		Ref: &storageprovider.Reference{ResourceId: &storageprovider.ResourceId{
			StorageId: info.GetId().GetStorageId(),
			SpaceId:   info.GetId().GetSpaceId(),
			OpaqueId:  info.GetId().GetSpaceId(),
		}},
		Key: info.GetId().GetOpaqueId(),
	})
	if err := statusError(pres.GetStatus(), err); err != nil {
		errorcode.RenderError(w, r, err)
		return
	}
	render.Status(r, http.StatusNoContent)
	render.NoContent(w, r)
}

// AddBundleChild adds an item to a bundle.
func (g Graph) AddBundleChild(w http.ResponseWriter, r *http.Request) {
	var req libregraph.DriveItem
	if err := StrictJSONUnmarshal(r.Body, &req); err != nil {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, err.Error())
		return
	}
	g.changeBundleChildren(w, r, req.GetId(), true)
}

// RemoveBundleChild removes an item from a bundle.
func (g Graph) RemoveBundleChild(w http.ResponseWriter, r *http.Request) {
	childID, err := parseIDParam(r, "childID")
	if err != nil {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "invalid childID")
		return
	}
	g.changeBundleChildren(w, r, storagespace.FormatResourceID(&childID), false)
}

func (g Graph) changeBundleChildren(w http.ResponseWriter, r *http.Request, childID string, add bool) {
	ctx := r.Context()
	info, err := g.bundleFromRequest(r)
	if err != nil {
		errorcode.RenderError(w, r, err)
		return
	}
	if !info.GetPermissionSet().GetInitiateFileUpload() {
		errorcode.AccessDenied.Render(w, r, http.StatusForbidden, "bundle is read-only")
		return
	}
	var child *storageprovider.ResourceId
	if add {
		if child, err = g.checkBundleItem(ctx, childID); err != nil {
			errorcode.RenderError(w, r, err)
			return
		}
		childID = storagespace.FormatResourceID(child)
	} else {
		rid, err := storagespace.ParseID(childID)
		if err != nil {
			errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "invalid childID")
			return
		}
		child = &rid
	}

	if add {
		if err := g.setNodeGrant(ctx, child, info.GetId(), true); err != nil {
			errorcode.RenderError(w, r, err)
			return
		}
	}
	ref := &storageprovider.Reference{ResourceId: info.GetId()}
	content, changed, err := g.updateBundle(ctx, ref, func(c *bundleContent) (bool, error) {
		idx := slices.Index(c.Items, childID)
		switch {
		case add && idx >= 0:
			return false, nil
		case add:
			c.Items = append(c.Items, childID)
		case idx < 0:
			return false, errorcode.New(errorcode.ItemNotFound, "item is not part of the bundle")
		default:
			c.Items = slices.Delete(c.Items, idx, idx+1)
			c.Trashed = slices.DeleteFunc(c.Trashed, func(id string) bool { return id == childID })
		}
		return true, nil
	})
	if err != nil {
		if add {
			if content, _, rerr := g.readBundleContent(ctx, info.GetId()); rerr == nil && !slices.Contains(content.Items, childID) {
				_ = g.setNodeGrant(ctx, child, info.GetId(), false)
			}
		}
		errorcode.RenderError(w, r, err)
		return
	}
	if changed {
		if err := g.setBundleMetadata(ctx, ref, map[string]string{_bundleChildCountKey: strconv.Itoa(content.childCount())}); err != nil {
			g.logger.Warn().Err(err).Msg("could not update bundle child count")
		}
	}
	if !add {
		if err := g.setNodeGrant(ctx, child, info.GetId(), false); err != nil {
			g.logger.Warn().Err(err).Str("item", childID).Msg("could not remove bundle node grant")
		}
	}
	render.Status(r, http.StatusNoContent)
	render.NoContent(w, r)
}

// updateBundle applies change to the current content of a bundle and writes it back, starting over when the
// bundle was changed in between. The bundle is left as it is when change reports no change.
func (g Graph) updateBundle(ctx context.Context, ref *storageprovider.Reference, change func(*bundleContent) (bool, error)) (*bundleContent, bool, error) {
	for range _bundleUpdateAttempts {
		content, etag, err := g.readBundleContent(ctx, ref.GetResourceId())
		if err != nil {
			return nil, false, err
		}
		changed, err := change(content)
		if err != nil || !changed {
			return content, false, err
		}
		err = g.writeBundleContent(ctx, ref, content, etag)
		if errors.Is(err, errBundleChanged) {
			continue
		}
		return content, err == nil, err
	}
	return nil, false, errBundleChanged
}

// inheritedPermissions lists the permissions an item inherits from the bundles that contain it.
func (s DriveItemPermissionsService) inheritedPermissions(ctx context.Context, info *storageprovider.ResourceInfo, queryOptions ListPermissionsQueryOptions) []libregraph.Permission {
	var targets []string
	if err := utils.ReadJSONFromOpaque(info.GetOpaque(), "nodegrants", &targets); err != nil {
		return nil
	}
	inherited := []libregraph.Permission{}
	for _, target := range targets {
		targetID, err := storagespace.ParseID(target)
		if err != nil {
			continue
		}
		perms, err := s.ListPermissions(ctx, &targetID, ListPermissionsQueryOptions{NoLinkPermissions: queryOptions.NoLinkPermissions})
		if err != nil {
			continue
		}
		ref := libregraph.ItemReference{
			Id:      libregraph.PtrString(target),
			DriveId: libregraph.PtrString(storagespace.FormatStorageID(targetID.GetStorageId(), targetID.GetSpaceId())),
		}
		for _, p := range perms.Value {
			p.InheritedFrom = &ref
			inherited = append(inherited, p)
		}
	}
	return inherited
}
