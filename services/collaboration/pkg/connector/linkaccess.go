package connector

import (
	"context"
	"path"
	"strings"
	"time"

	appproviderv1beta1 "github.com/cs3org/go-cs3apis/cs3/app/provider/v1beta1"
	gatewayv1beta1 "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	rpcv1beta1 "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	providerv1beta1 "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/reva/v3/pkg/storagespace"
	"github.com/opencloud-eu/reva/v3/pkg/utils"

	"github.com/opencloud-eu/opencloud/services/collaboration/pkg/helpers"
	"github.com/opencloud-eu/opencloud/services/collaboration/pkg/middleware"
	"github.com/opencloud-eu/opencloud/services/collaboration/pkg/wopisrc"
)

// Collabora remote links: an Impress presentation can contain slides linked
// from another presentation. Collabora stores a persistent link on these
// slides and asks the storage to resolve it via linkaccess.
// https://sdk.collaboraonline.com/docs/remote_links.html
//
// The persistent link is the resource id of the linked file
// ("storageid$spaceid!opaqueid"), so it survives renames and moves.

// linkAccessDefaults is appended by Collabora when a document is opened to ask
// for files to offer by default. It is not a persistent link.
const linkAccessDefaults = "DEFAULTS"

var presentationExtensions = map[string]bool{
	".odp": true, ".otp": true, ".fodp": true,
	".ppt": true, ".pot": true, ".pps": true,
	".pptx": true, ".pptm": true, ".potx": true, ".potm": true, ".ppsx": true,
}

// isPresentation reports whether the file name has a presentation extension.
func isPresentation(filePath string) bool {
	return presentationExtensions[strings.ToLower(path.Ext(filePath))]
}

// LinkAccessRequest is the body of a linkaccess request. PersistentLinks lists
// all requested links, PersistentLink only repeats the first one.
type LinkAccessRequest struct {
	PersistentLinks []string `json:"PersistentLinks"`
}

// LinkAccessEntry is the answer for one persistent link. Status is omitted
// for 200, only a 200 entry carries the file fields.
type LinkAccessEntry struct {
	PersistentLink   string `json:"PersistentLink"`
	Status           int    `json:"Status,omitempty"`
	WOPISrc          string `json:"WOPISrc,omitempty"`
	AccessToken      string `json:"AccessToken,omitempty"`
	BaseFileName     string `json:"BaseFileName,omitempty"`
	LastModifiedTime string `json:"LastModifiedTime,omitempty"`
}

// LinkAccessResponse is the body of a linkaccess response.
type LinkAccessResponse struct {
	Links []LinkAccessEntry `json:"Links"`
}

// LinkAccess resolves persistent links for the user of the WOPI context. Each
// link is answered in its own entry, so one failing link doesn't affect the
// others. No default files are offered for DEFAULTS.
func (f *FileConnector) LinkAccess(ctx context.Context, persistentLinks []string) (*ConnectorResponse, error) {
	wopiContext, err := middleware.WopiContextFromCtx(ctx)
	if err != nil {
		return nil, err
	}

	gwc, err := f.gws.Next()
	if err != nil {
		return nil, err
	}

	answer := LinkAccessResponse{Links: []LinkAccessEntry{}}
	for _, link := range persistentLinks {
		if link == linkAccessDefaults {
			continue
		}
		answer.Links = append(answer.Links, f.resolvePersistentLink(ctx, gwc, wopiContext, link))
	}

	return NewResponseSuccessBody(answer), nil
}

func (f *FileConnector) resolvePersistentLink(ctx context.Context, gwc gatewayv1beta1.GatewayAPIClient, wopiContext middleware.WopiContext, link string) LinkAccessEntry {
	notFound := LinkAccessEntry{PersistentLink: link, Status: 404}
	denied := LinkAccessEntry{PersistentLink: link, Status: 403}
	failed := LinkAccessEntry{PersistentLink: link, Status: 500}

	resourceID, err := storagespace.ParseID(link)
	if err != nil || resourceID.GetSpaceId() == "" || resourceID.GetOpaqueId() == "" {
		return notFound
	}
	// the answer must not name the open document itself
	if utils.ResourceIDEqual(&resourceID, wopiContext.FileReference.GetResourceId()) {
		return notFound
	}

	// stat as the requesting user, this is the permission check
	statRes, err := gwc.Stat(ctx, &providerv1beta1.StatRequest{
		Ref: &providerv1beta1.Reference{ResourceId: &resourceID},
	})
	if err != nil {
		return failed
	}
	switch statRes.GetStatus().GetCode() {
	case rpcv1beta1.Code_CODE_OK:
	case rpcv1beta1.Code_CODE_NOT_FOUND:
		return notFound
	case rpcv1beta1.Code_CODE_PERMISSION_DENIED, rpcv1beta1.Code_CODE_UNAUTHENTICATED:
		return denied
	default:
		return failed
	}
	info := statRes.GetInfo()
	if info.GetType() != providerv1beta1.ResourceType_RESOURCE_TYPE_FILE {
		return notFound
	}
	// linked slides copy the content, so a secure view isn't enough
	if !info.GetPermissionSet().GetInitiateFileDownload() {
		return denied
	}

	// read only token for the linked file, based on the reva token of the user
	linkedContext := middleware.WopiContext{
		AccessToken:   wopiContext.AccessToken,
		FileReference: &providerv1beta1.Reference{ResourceId: info.GetId(), Path: "."},
		ViewMode:      appproviderv1beta1.ViewMode_VIEW_MODE_READ_ONLY,
	}
	accessToken, _, err := middleware.GenerateWopiToken(linkedContext, f.cfg, f.store)
	if err != nil {
		return failed
	}
	src, err := wopisrc.GenerateWopiSrc(helpers.HashResourceId(info.GetId()), f.cfg)
	if err != nil {
		return failed
	}

	entry := LinkAccessEntry{
		PersistentLink: link,
		WOPISrc:        src.String(),
		AccessToken:    accessToken,
		BaseFileName:   path.Base(info.GetPath()),
	}
	if mtime := info.GetMtime(); mtime != nil {
		// whole seconds like the WebDAV mtime the web client registers the
		// file with, otherwise freshly linked slides would show as outdated
		entry.LastModifiedTime = utils.TSToTime(mtime).UTC().Truncate(time.Second).Format(lastModifiedTimeFormat)
	}
	return entry
}
