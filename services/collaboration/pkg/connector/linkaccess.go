package connector

import (
	"context"
	"path"
	"strings"

	appproviderv1beta1 "github.com/cs3org/go-cs3apis/cs3/app/provider/v1beta1"
	gatewayv1beta1 "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	rpcv1beta1 "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	providerv1beta1 "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/rs/zerolog"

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

// maxLinkAccessLinks limits the links resolved per request, each one costs a
// Stat. Collabora drops answers over 256 KiB, which is about 100 resolved
// links with their tokens.
const maxLinkAccessLinks = 100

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

	// Collabora only asks for views that can change the document, this keeps
	// read-only sessions and public link viewers away
	if wopiContext.ViewMode != appproviderv1beta1.ViewMode_VIEW_MODE_READ_WRITE {
		return NewResponse(403), nil
	}

	gwc, err := f.gws.Next()
	if err != nil {
		return nil, err
	}

	answer := LinkAccessResponse{Links: []LinkAccessEntry{}}
	seen := make(map[string]bool, len(persistentLinks))
	for _, link := range persistentLinks {
		if link == linkAccessDefaults || seen[link] {
			continue
		}
		seen[link] = true

		if len(answer.Links) >= maxLinkAccessLinks {
			// not resolved, Collabora can ask again for this link alone
			answer.Links = append(answer.Links, LinkAccessEntry{PersistentLink: link, Status: 413})
			continue
		}
		answer.Links = append(answer.Links, f.resolvePersistentLink(ctx, gwc, wopiContext, link))
	}

	return NewResponseSuccessBody(answer), nil
}

func (f *FileConnector) resolvePersistentLink(ctx context.Context, gwc gatewayv1beta1.GatewayAPIClient, wopiContext middleware.WopiContext, link string) LinkAccessEntry {
	logger := zerolog.Ctx(ctx).With().Str("PersistentLink", link).Logger()
	notFound := LinkAccessEntry{PersistentLink: link, Status: 404}
	denied := LinkAccessEntry{PersistentLink: link, Status: 403}
	failed := LinkAccessEntry{PersistentLink: link, Status: 500}

	resourceID, err := storagespace.ParseID(link)
	if err != nil || resourceID.GetSpaceId() == "" || resourceID.GetOpaqueId() == "" {
		return notFound
	}

	// stat as the requesting user, this is the permission check
	statRes, err := gwc.Stat(ctx, &providerv1beta1.StatRequest{
		Ref: &providerv1beta1.Reference{ResourceId: &resourceID},
	})
	if err != nil {
		logger.Error().Err(err).Msg("LinkAccess: stat failed")
		return failed
	}
	switch statRes.GetStatus().GetCode() {
	case rpcv1beta1.Code_CODE_OK:
	case rpcv1beta1.Code_CODE_NOT_FOUND:
		return notFound
	case rpcv1beta1.Code_CODE_PERMISSION_DENIED, rpcv1beta1.Code_CODE_UNAUTHENTICATED:
		return denied
	default:
		logger.Error().
			Str("StatusCode", statRes.GetStatus().GetCode().String()).
			Str("StatusMsg", statRes.GetStatus().GetMessage()).
			Msg("LinkAccess: stat failed with unexpected status")
		return failed
	}
	info := statRes.GetInfo()
	if info.GetType() != providerv1beta1.ResourceType_RESOURCE_TYPE_FILE {
		return notFound
	}
	// the answer must not name the open document itself, compared after the
	// stat, which also catches the document under another id
	openID := wopiContext.FileReference.GetResourceId()
	if utils.ResourceIDEqual(&resourceID, openID) || utils.ResourceIDEqual(info.GetId(), openID) {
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
		logger.Error().Err(err).Msg("LinkAccess: generating the access token failed")
		return failed
	}
	src, err := wopisrc.GenerateWopiSrc(helpers.HashResourceId(info.GetId()), f.cfg)
	if err != nil {
		logger.Error().Err(err).Msg("LinkAccess: generating the WOPISrc failed")
		return failed
	}

	entry := LinkAccessEntry{
		PersistentLink: link,
		WOPISrc:        src.String(),
		AccessToken:    accessToken,
		BaseFileName:   path.Base(info.GetPath()),
	}
	if mtime := info.GetMtime(); mtime != nil {
		entry.LastModifiedTime = collaboraLastModifiedTime(mtime)
	}
	return entry
}
