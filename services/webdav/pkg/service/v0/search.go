package svc

import (
	"cmp"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	gatewayv1beta1 "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userv1beta1 "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpcv1beta1 "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/iancoleman/strcase"
	merrors "go-micro.dev/v4/errors"
	"go-micro.dev/v4/metadata"
	grpcmetadata "google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/opencloud-eu/opencloud/reva/pkg/tags"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"

	"github.com/opencloud-eu/opencloud/pkg/conversions"
	searchmsg "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/messages/search/v0"
	searchsvc "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/services/search/v0"
	"github.com/opencloud-eu/opencloud/services/webdav/pkg/constants"
	"github.com/opencloud-eu/opencloud/services/webdav/pkg/net"
	"github.com/opencloud-eu/opencloud/services/webdav/pkg/prop"
	"github.com/opencloud-eu/opencloud/services/webdav/pkg/propfind"
	"github.com/opencloud-eu/opencloud/services/webdav/pkg/thumbnail"
)

const (
	elementNameSearchFiles = "search-files"
	// TODO elementNameFilterFiles = "filter-files"
)

var spacesSearchRegex = regexp.MustCompile(`(?s)^/(?:remote\.php/)?dav/spaces/([^/]+)(.*)`)

// Search is the endpoint for retrieving search results for REPORT requests
func (g Webdav) Search(w http.ResponseWriter, r *http.Request) {
	logger := g.log.SubloggerWithRequestID(r.Context())
	t := r.Header.Get(revactx.TokenHeader)

	gatewayClient, err := g.gatewaySelector.Next()
	if err != nil {
		logger.Error().Err(err).Msg("could not get reva gatewayClient")
		renderError(w, r, errInternalError("could not get reva gatewayClient"))
		return
	}

	user, err := whoami(gatewayClient, r.Context(), t)
	if err != nil {
		logger.Error().Err(err).Msg("could not get user")
		renderError(w, r, errInternalError("could not get user"))
		return
	}

	rep, err := readReport(r.Body)
	if err != nil {
		renderError(w, r, errBadRequest(err.Error()))
		logger.Debug().Err(err).Msg("error reading report")
		return
	}

	if rep.SearchFiles == nil {
		renderError(w, r, errBadRequest("missing search-files tag"))
		logger.Debug().Err(err).Msg("error reading report")
		return
	}

	ctx := revactx.ContextSetToken(r.Context(), t)
	ctx = metadata.Set(ctx, revactx.TokenHeader, t)

	req, err := searchRequestOf(rep.SearchFiles.Search)
	if err != nil {
		renderError(w, r, errBadRequest(err.Error()))
		return
	}

	davPrefix := ""
	if strings.HasPrefix(r.URL.Path, "/remote.php") {
		davPrefix = "/remote.php"
	}

	// Limit search to the space, share or folder of /dav/spaces/<id>/<path>
	if matches := spacesSearchRegex.FindStringSubmatch(r.URL.Path); matches != nil {
		rid, err := storagespace.ParseID(matches[1])
		if err != nil {
			logger.Debug().Err(err).Msg("error parsing the space id for filtering")
		} else {
			ref, found, err := searchRefOf(grpcmetadata.AppendToOutgoingContext(r.Context(), revactx.TokenHeader, t), gatewayClient, &rid, matches[2])
			if err != nil {
				logger.Error().Err(err).Msg("could not look up the folder to search")
				renderError(w, r, errInternalError("could not get search results"))
				return
			}
			if !found {
				g.sendSearchResponse(davPrefix, &searchsvc.SearchResponse{}, w, r, user)
				return
			}
			req.Ref = ref
		}
	}

	rsp, err := g.searchClient.Search(ctx, req)
	if err != nil {
		renderError(w, r, searchErrorResponse(err))
		logger.Error().Err(err).Msg("could not get search results")
		return
	}
	g.sendSearchResponse(davPrefix, rsp, w, r, user)
}

// searchRefOf is the space, received share or folder the URL names, by its ID.
// A folder below that ID is looked up as the user and not found when they
// cannot see it. The search service gets no path: it does not check one.
func searchRefOf(ctx context.Context, gatewayClient gatewayv1beta1.GatewayAPIClient, rid *provider.ResourceId, subpath string) (*searchmsg.Reference, bool, error) {
	id := &provider.ResourceId{
		StorageId: rid.GetStorageId(),
		SpaceId:   rid.GetSpaceId(),
		OpaqueId:  cmp.Or(rid.GetOpaqueId(), rid.GetSpaceId()),
	}
	if below := utils.MakeRelativePath(subpath); below != "." {
		res, err := gatewayClient.Stat(ctx, &provider.StatRequest{
			Ref:       &provider.Reference{ResourceId: id, Path: below},
			FieldMask: &fieldmaskpb.FieldMask{Paths: []string{"id"}},
		})
		if err != nil {
			return nil, false, err
		}
		switch res.GetStatus().GetCode() {
		case rpcv1beta1.Code_CODE_OK:
		case rpcv1beta1.Code_CODE_NOT_FOUND, rpcv1beta1.Code_CODE_PERMISSION_DENIED:
			return nil, false, nil
		default:
			return nil, false, errtypes.NewErrtypeFromStatus(res.GetStatus())
		}
		id = res.GetInfo().GetId()
	}
	return &searchmsg.Reference{ResourceId: &searchmsg.ResourceID{
		StorageId: id.GetStorageId(),
		SpaceId:   id.GetSpaceId(),
		OpaqueId:  id.GetOpaqueId(),
	}}, true, nil
}

// searchErrorResponse is the answer to an error of the search service. Only a
// bad request says what was wrong with it: any other error can carry internal
// details, such as paths in the storage, which stay in the log.
func searchErrorResponse(err error) *errResponse {
	e := merrors.Parse(err.Error())
	if e.GetCode() == http.StatusBadRequest {
		return errBadRequest(e.GetDetail())
	}
	return errInternalError("could not get search results")
}

// searchRequestOf maps the search element of the report: limit -1 is no
// limit, 0 the default, offset skips leading matches of the merged list.
func searchRequestOf(search reportSearchFilesSearch) (*searchsvc.SearchRequest, error) {
	if search.Limit < -1 {
		return nil, fmt.Errorf("limit must be -1, 0 or positive")
	}
	if search.Offset < 0 {
		return nil, fmt.Errorf("offset must not be negative")
	}
	req := &searchsvc.SearchRequest{Query: search.Pattern, From: int32(search.Offset)}
	if search.Limit != 0 {
		req.PageSize = conversions.ToPointer(int32(search.Limit))
	}
	return req, nil
}

func (g Webdav) sendSearchResponse(davPrefix string, rsp *searchsvc.SearchResponse, w http.ResponseWriter, r *http.Request, user *userv1beta1.User) {
	logger := g.log.SubloggerWithRequestID(r.Context())
	responsesXML, err := multistatusResponse(r.Context(), davPrefix, g.config.OpenCloudPublicURL, rsp.Matches, user, g.sourceTypes)
	if err != nil {
		logger.Error().Err(err).Msg("error formatting propfind")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set(net.HeaderDav, "1, 3, extended-mkcol")
	w.Header().Set(net.HeaderContentType, "application/xml; charset=utf-8")
	if len(rsp.Matches) > 0 {
		w.Header().Set(net.HeaderContentRange, fmt.Sprintf("rows 0-%d/%d", len(rsp.Matches)-1, rsp.TotalMatches))
	}
	w.WriteHeader(http.StatusMultiStatus)
	if _, err := w.Write(responsesXML); err != nil {
		logger.Err(err).Msg("error writing response")
	}
}

// multistatusResponse converts a list of matches into a multistatus response string
func multistatusResponse(ctx context.Context, davPrefix, publicURL string, matches []*searchmsg.Match, user *userv1beta1.User, sourceTypes thumbnail.SourceTypes) ([]byte, error) {
	responses := make([]*propfind.ResponseXML, 0, len(matches))
	for i := range matches {
		res, err := matchToPropResponse(ctx, davPrefix, publicURL, matches[i], user, sourceTypes)
		if err != nil {
			return nil, err
		}
		responses = append(responses, res)
	}

	msr := propfind.NewMultiStatusResponseXML()
	msr.Responses = responses
	msg, err := xml.Marshal(msr)
	if err != nil {
		return nil, err
	}
	return msg, nil
}

func matchToPropResponse(ctx context.Context, davPrefix, publicURL string, match *searchmsg.Match, user *userv1beta1.User, sourceTypes thumbnail.SourceTypes) (*propfind.ResponseXML, error) {
	// unfortunately, search uses own versions of ResourceId and Ref. So we need to assert them here
	var (
		ref string
		err error
	)

	// to copy PROPFIND behaviour, we need to deliver different ids
	// for shares it needs to be sharestorageproviderid!shareid
	// for other spaces it needs to be storageproviderid$spaceid
	switch match.Entity.Ref.ResourceId.StorageId {
	default:
		ref, err = storagespace.FormatReference(&provider.Reference{
			ResourceId: &provider.ResourceId{
				StorageId: match.Entity.Ref.ResourceId.StorageId,
				SpaceId:   match.Entity.Ref.ResourceId.SpaceId,
			},
			Path: match.Entity.Ref.Path,
		})
	case utils.ShareStorageProviderID:
		ref, err = storagespace.FormatReference(&provider.Reference{
			ResourceId: &provider.ResourceId{
				//StorageId: match.Entity.Ref.ResourceId.StorageId,
				SpaceId:  match.Entity.Ref.ResourceId.SpaceId,
				OpaqueId: match.Entity.Ref.ResourceId.OpaqueId,
			},
			Path: match.Entity.Ref.Path,
		})
	}
	if err != nil {
		return nil, err
	}
	response := propfind.ResponseXML{
		Href:     net.EncodePath(path.Join(davPrefix, "/dav/spaces/", ref)),
		Propstat: []propfind.PropstatXML{},
	}

	propstatOK := propfind.PropstatXML{
		Status: "HTTP/1.1 200 OK",
		Prop:   []prop.PropertyXML{},
	}

	propstatOK.Prop = append(propstatOK.Prop, prop.Escaped("oc:fileid", storagespace.FormatResourceID(&provider.ResourceId{
		StorageId: match.Entity.Id.StorageId,
		SpaceId:   match.Entity.Id.SpaceId,
		OpaqueId:  match.Entity.Id.OpaqueId,
	})))
	if match.Entity.ParentId != nil {
		propstatOK.Prop = append(propstatOK.Prop, prop.Escaped("oc:file-parent", storagespace.FormatResourceID(&provider.ResourceId{
			StorageId: match.Entity.ParentId.StorageId,
			SpaceId:   match.Entity.ParentId.SpaceId,
			OpaqueId:  match.Entity.ParentId.OpaqueId,
		})))
	}
	if match.Entity.Ref.ResourceId.StorageId == utils.ShareStorageProviderID {
		propstatOK.Prop = append(propstatOK.Prop, prop.Escaped("oc:shareid", match.Entity.Ref.ResourceId.OpaqueId))
		propstatOK.Prop = append(propstatOK.Prop, prop.Escaped("oc:shareroot", match.Entity.ShareRootName))
		propstatOK.Prop = append(propstatOK.Prop, prop.Escaped("oc:remote-item-id", storagespace.FormatResourceID(&provider.ResourceId{
			StorageId: match.Entity.GetRemoteItemId().GetStorageId(),
			SpaceId:   match.Entity.GetRemoteItemId().GetSpaceId(),
			OpaqueId:  match.Entity.GetRemoteItemId().GetOpaqueId(),
		})))
	}
	propstatOK.Prop = append(propstatOK.Prop, prop.Escaped("oc:name", match.Entity.Name))
	propstatOK.Prop = append(propstatOK.Prop, prop.Escaped("d:getlastmodified", match.Entity.LastModifiedTime.AsTime().Format(constants.RFC1123)))
	propstatOK.Prop = append(propstatOK.Prop, prop.Escaped("oc:permissions", match.Entity.Permissions))
	propstatOK.Prop = append(propstatOK.Prop, prop.Escaped("oc:highlights", match.Entity.Highlights))
	propstatOK.Prop = append(propstatOK.Prop, prop.Escaped("d:getcontenttype", match.Entity.MimeType))
	isSupportedMimeType := sourceTypes.Supports(match.Entity.MimeType)
	if isSupportedMimeType {
		propstatOK.Prop = append(propstatOK.Prop, prop.Escaped("oc:has-preview", "1"))
	} else {
		propstatOK.Prop = append(propstatOK.Prop, prop.Escaped("oc:has-preview", "0"))
	}

	t := tags.New(match.Entity.Tags...)
	propstatOK.Prop = append(propstatOK.Prop, prop.Escaped("oc:tags", t.AsList()))

	// those seem empty - bug?
	propstatOK.Prop = append(propstatOK.Prop, prop.Escaped("d:getetag", match.Entity.Etag))

	size := strconv.FormatUint(match.Entity.Size, 10)
	if match.Entity.Type == uint64(provider.ResourceType_RESOURCE_TYPE_CONTAINER) {
		propstatOK.Prop = append(propstatOK.Prop, prop.Raw("d:resourcetype", "<d:collection/>"))
		propstatOK.Prop = append(propstatOK.Prop, prop.Escaped("oc:size", size))
	} else {
		propstatOK.Prop = append(propstatOK.Prop,
			prop.Escaped("d:resourcetype", ""),
			prop.Escaped("d:getcontentlength", size),
		)
	}
	score := strconv.FormatFloat(float64(match.Score), 'f', -1, 64)
	propstatOK.Prop = append(propstatOK.Prop, prop.Escaped("oc:score", score))

	if privateURL, err := url.Parse(publicURL); err == nil && match.Entity.Id != nil {
		privateURL.Path = path.Join(privateURL.Path, "f", storagespace.FormatResourceID(&provider.ResourceId{
			StorageId: match.Entity.Id.StorageId,
			SpaceId:   match.Entity.Id.SpaceId,
			OpaqueId:  match.Entity.Id.OpaqueId,
		}))
		propstatOK.Prop = append(propstatOK.Prop, prop.Escaped("oc:privatelink", privateURL.String()))
	}

	// enrich results with favorite flag for the user performing the search
	if slices.Contains(match.Entity.Favorites, user.Id.OpaqueId) {
		propstatOK.Prop = append(propstatOK.Prop, prop.Escaped("oc:favorite", "1"))
	}

	propstatOK.Prop = appendFacet(propstatOK.Prop, "audio", match.Entity.Audio)
	propstatOK.Prop = appendFacet(propstatOK.Prop, "location", match.Entity.Location)
	propstatOK.Prop = appendFacet(propstatOK.Prop, "image", match.Entity.Image)
	propstatOK.Prop = appendFacet(propstatOK.Prop, "photo", match.Entity.Photo)
	propstatOK.Prop = appendFacet(propstatOK.Prop, "video", match.Entity.Video)
	propstatOK.Prop = appendFacet(propstatOK.Prop, "motion-photo", match.Entity.MotionPhoto)
	propstatOK.Prop = appendFacet(propstatOK.Prop, "live-photo", match.Entity.LivePhoto)

	if len(propstatOK.Prop) > 0 {
		response.Propstat = append(response.Propstat, propstatOK)
	}

	return &response, nil
}

// appendFacet renders a facet in the xml shape PROPFIND uses for it.
func appendFacet(props []prop.PropertyXML, name string, facet proto.Message) []prop.PropertyXML {
	m := facet.ProtoReflect()
	if !m.IsValid() {
		return props
	}

	content := strings.Builder{}
	fields := m.Descriptor().Fields()
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		if !m.Has(fd) {
			continue
		}
		key := "oc:" + strcase.ToKebab(string(fd.Name()))
		content.WriteString("<" + key + ">")
		content.WriteString(prop.Escape(facetValue(fd, m.Get(fd))))
		content.WriteString("</" + key + ">")
	}
	if content.Len() == 0 {
		return props
	}
	return append(props, prop.Raw("oc:"+name, content.String()))
}

func facetValue(fd protoreflect.FieldDescriptor, v protoreflect.Value) string {
	switch fd.Kind() {
	case protoreflect.FloatKind:
		return strconv.FormatFloat(v.Float(), 'f', -1, 32)
	case protoreflect.DoubleKind:
		return strconv.FormatFloat(v.Float(), 'f', -1, 64)
	case protoreflect.MessageKind:
		if ts, ok := v.Message().Interface().(*timestamppb.Timestamp); ok {
			return ts.AsTime().Format(time.RFC3339)
		}
	}
	return v.String()
}

type report struct {
	SearchFiles *reportSearchFiles
	// FilterFiles TODO add this for tag based search
	FilterFiles *reportFilterFiles `xml:"filter-files"`
}
type reportSearchFiles struct {
	XMLName xml.Name                `xml:"search-files"`
	Lang    string                  `xml:"xml:lang,attr,omitempty"`
	Prop    Props                   `xml:"DAV: prop"`
	Search  reportSearchFilesSearch `xml:"search"`
}
type reportSearchFilesSearch struct {
	Pattern string `xml:"pattern"`
	Limit   int    `xml:"limit"`
	Offset  int    `xml:"offset"`
}

type reportFilterFiles struct {
	XMLName xml.Name               `xml:"filter-files"`
	Lang    string                 `xml:"xml:lang,attr,omitempty"`
	Prop    Props                  `xml:"DAV: prop"`
	Rules   reportFilterFilesRules `xml:"filter-rules"`
}

type reportFilterFilesRules struct {
	Favorite  bool `xml:"favorite"`
	SystemTag int  `xml:"systemtag"`
}

// Props represents properties related to a resource
// http://www.webdav.org/specs/rfc4918.html#ELEMENT_prop (for propfind)
type Props []xml.Name

// XML holds the xml representation of a propfind
// http://www.webdav.org/specs/rfc4918.html#ELEMENT_propfind
type XML struct {
	XMLName  xml.Name  `xml:"DAV: propfind"`
	Allprop  *struct{} `xml:"DAV: allprop"`
	Propname *struct{} `xml:"DAV: propname"`
	Prop     Props     `xml:"DAV: prop"`
	Include  Props     `xml:"DAV: include"`
}

func readReport(r io.Reader) (rep *report, err error) {
	decoder := xml.NewDecoder(r)
	rep = &report{}
	for {
		t, err := decoder.Token()
		if err == io.EOF {
			// io.EOF is a successful end
			return rep, nil
		}
		if err != nil {
			return nil, err
		}

		if v, ok := t.(xml.StartElement); ok {
			if v.Name.Local == elementNameSearchFiles {
				var repSF reportSearchFiles
				err = decoder.DecodeElement(&repSF, &v)
				if err != nil {
					return nil, err
				}
				rep.SearchFiles = &repSF
				/*
					} else if v.Name.Local == elementNameFilterFiles {
						var repFF reportFilterFiles
						err = decoder.DecodeElement(&repFF, &v)
						if err != nil {
							return nil, http.StatusBadRequest, err
						}
						rep.FilterFiles = &repFF
				*/
			}
		}
	}
}
