package svc

import (
	"fmt"
	"net/http"
	"strings"

	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/go-chi/render"
	libregraph "github.com/opencloud-eu/libre-graph-api-go"
	"github.com/opencloud-eu/opencloud/pkg/conversions"
	searchsvc "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/services/search/v0"
	revaCtx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/opencloud-eu/opencloud/reva/pkg/tags"
	"github.com/opencloud-eu/opencloud/services/graph/pkg/errorcode"
	"go-micro.dev/v4/metadata"
)

// maxListedTags is the maximum number of tags that GetTags returns. It keeps
// the response small when many distinct tags are in use.
const maxListedTags = 100

// GetTags returns the tags in use: the first maxListedTags in byte order,
// upper case before lower case ("Banana" before "apple"). That is the order
// of the keys of a terms aggregation, so the search can cut the list. Clients
// that want another order for display can sort the list themselves.
func (g Graph) GetTags(w http.ResponseWriter, r *http.Request) {
	th := r.Header.Get(revaCtx.TokenHeader)
	ctx := revaCtx.ContextSetToken(r.Context(), th)
	ctx = metadata.Set(ctx, revaCtx.TokenHeader, th)
	sr, err := g.searchService.Search(ctx, &searchsvc.SearchRequest{
		Query:    "Tags:*",
		PageSize: conversions.ToPointer(int32(0)),
		Aggregations: []*searchsvc.AggregationOption{{
			Field:            "Tags",
			Size:             maxListedTags,
			BucketDefinition: &searchsvc.BucketDefinition{SortBy: searchsvc.BucketSortBy_BUCKET_SORT_BY_KEY_AS_STRING},
		}},
	})
	if err != nil {
		g.logger.Error().Err(err).Msg("Could not search for tags")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	// never nil: an empty list is rendered as "value": [], not left out
	list := []string{}
	if aggs := sr.GetAggregations(); len(aggs) > 0 {
		for _, bucket := range aggs[0].GetBuckets() {
			list = append(list, bucket.GetKey())
		}
	}

	tagCollection := libregraph.NewCollectionOfTags()
	tagCollection.Value = list

	render.Status(r, http.StatusOK)
	render.JSON(w, r, tagCollection)
}

// AssignTags assigns a tag to a resource
func (g Graph) AssignTags(w http.ResponseWriter, r *http.Request) {
	var (
		assignment libregraph.TagAssignment
		ctx        = r.Context()
	)

	if err := StrictJSONUnmarshal(r.Body, &assignment); err != nil {
		g.logger.Debug().Err(err).Interface("body", r.Body).Msg("could not decode tag assignment request")
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "invalid body schema definition")
		return
	}

	logger := g.logger.SubloggerWithRequestID(ctx).With().
		Str("resourceID", assignment.ResourceId).
		Strs("tags", assignment.Tags).
		Logger()

	rid, err := storagespace.ParseID(assignment.ResourceId)
	if err != nil {
		logger.Debug().Err(err).Msg("could not parse resourceId")
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "invalid resourceId")
		return
	}

	client, err := g.gatewaySelector.Next()
	if err != nil {
		logger.Error().Err(err).Msg("error selecting next gateway client")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	sres, err := client.Stat(ctx, &provider.StatRequest{
		Ref: &provider.Reference{ResourceId: &rid},
	})
	if err != nil {
		logger.Error().Err(err).Msg("error stating file")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	if sres.GetStatus().GetCode() != rpc.Code_CODE_OK {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "can't stat resource")
		return
	}

	// use resource id from stat response to work on the actual resource and not a share jail item
	rid = *sres.GetInfo().GetId()

	pm := sres.GetInfo().GetPermissionSet()
	if pm == nil {
		logger.Error().Msg("no permissionset on file")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	// it says we need "write access" to set tags. One of those should do
	if !pm.InitiateFileUpload && !pm.CreateContainer {
		logger.Info().Msg("no permission to create a tag")
		w.WriteHeader(http.StatusForbidden)
		return
	}

	var currentTags string
	if m := sres.GetInfo().GetArbitraryMetadata().GetMetadata(); m != nil {
		currentTags = m["tags"]
	}

	allTags := tags.New(currentTags)
	existing := len(allTags.AsSlice())
	// AddValidated passes the requested tags to the validator after splitting
	// and trimming them as the storage does: remember the distinct new ones,
	// for the check below and for the event.
	var newTags []string
	validateLength := tags.MaxLengthValidator(g.config.Validation.MaxTagLength)
	added, err := allTags.AddValidated(func(ts []string) error {
		if err := validateLength(ts); err != nil {
			return err
		}
		seen := make(map[string]bool, existing+len(ts))
		for _, tag := range allTags.AsSlice() {
			seen[tag] = true
		}
		for _, tag := range ts {
			if !seen[tag] {
				seen[tag] = true
				newTags = append(newTags, tag)
			}
		}
		return nil
	}, assignment.Tags...)
	if err != nil {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, err.Error())
		return
	}
	// tags.Add stops at the maximum number of tags without telling, and only
	// reports whether at least one tag was added: reject the whole request
	// unless all the new tags fit.
	if !added {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "no new tags in createtagsrequest or maximum reached")
		return
	}
	if len(allTags.AsSlice()) != existing+len(newTags) {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, fmt.Sprintf("too many tags: at most %d per resource", len(allTags.AsSlice())))
		return
	}

	resp, err := client.SetArbitraryMetadata(ctx, &provider.SetArbitraryMetadataRequest{
		Ref: &provider.Reference{ResourceId: &rid},
		ArbitraryMetadata: &provider.ArbitraryMetadata{
			Metadata: map[string]string{
				"tags": allTags.AsList(),
			},
		},
	})
	if err != nil || resp.GetStatus().GetCode() != rpc.Code_CODE_OK {
		logger.Error().Err(err).Interface("status", resp.GetStatus()).Msg("error setting tags")
		if resp.GetStatus().GetCode() == rpc.Code_CODE_LOCKED {
			errorcode.InvalidRequest.Render(w, r, http.StatusLocked, "file is locked")
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	if g.eventsPublisher != nil {
		ev := events.TagsAdded{
			Tags: strings.Join(newTags, ","),
			Ref: &provider.Reference{
				ResourceId: &rid,
				Path:       ".",
			},
			SpaceOwner: sres.Info.Owner,
			Executant:  revaCtx.ContextMustGetUser(r.Context()).Id,
		}
		if err := events.Publish(r.Context(), g.eventsPublisher, ev); err != nil {
			logger.Error().Err(err).Msg("Failed to publish TagsAdded event")
		}
	}
}

// UnassignTags removes a tag from a resource
func (g Graph) UnassignTags(w http.ResponseWriter, r *http.Request) {
	var (
		unassignment libregraph.TagUnassignment
		ctx          = r.Context()
	)

	if err := StrictJSONUnmarshal(r.Body, &unassignment); err != nil {
		g.logger.Debug().Err(err).Interface("body", r.Body).Msg("could not decode tag assignment request")
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "invalid body schema definition")
		return
	}

	// The requested tags, split and cleaned up the same way as the stored ones,
	// so that e.g. [""] or [","] count as no tags at all.
	requested := tags.New(unassignment.Tags...).AsSlice()

	// A request without any tags is treated as malformed. That is a choice:
	// as it asks to remove nothing, succeeding with 200 or 204 would be
	// defensible too, but an empty list is more likely a client bug than
	// intended.
	if len(requested) == 0 {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "no tags in tag unassignment request")
		return
	}

	logger := g.logger.SubloggerWithRequestID(ctx).With().
		Str("resourceID", unassignment.ResourceId).
		Strs("tags", unassignment.Tags).
		Logger()

	rid, err := storagespace.ParseID(unassignment.ResourceId)
	if err != nil {
		logger.Debug().Err(err).Msg("could not parse resourceId")
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "invalid resourceId")
		return
	}

	client, err := g.gatewaySelector.Next()
	if err != nil {
		logger.Error().Err(err).Msg("error selecting next gateway client")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	sres, err := client.Stat(ctx, &provider.StatRequest{
		Ref: &provider.Reference{ResourceId: &rid},
	})
	if err != nil {
		logger.Error().Err(err).Msg("error stating file")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	if sres.GetStatus().GetCode() != rpc.Code_CODE_OK {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "can't stat resource")
		return
	}

	// use resource id from stat response to work on the actual resource and not a share jail item
	rid = *sres.GetInfo().GetId()

	pm := sres.GetInfo().GetPermissionSet()
	if pm == nil {
		logger.Error().Msg("no permissionset on file")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	// it says we need "write access" to set tags. One of those should do
	if !pm.InitiateFileUpload && !pm.CreateContainer {
		logger.Info().Msg("no permission to remove a tag")
		w.WriteHeader(http.StatusForbidden)
		return
	}

	var currentTags string
	if m := sres.GetInfo().GetArbitraryMetadata().GetMetadata(); m != nil {
		currentTags = m["tags"]
	}

	// Removing tags that the resource doesn't have is not an error: the result
	// is the same, and the event below still goes out, so that the search
	// index drops tags it may have although the resource doesn't.
	allTags := tags.New(currentTags)
	removed := make([]string, 0, len(requested))
	for _, tag := range requested {
		if allTags.Remove(tag) {
			removed = append(removed, tag)
		}
	}
	if len(removed) > 0 {
		resp, err := client.SetArbitraryMetadata(ctx, &provider.SetArbitraryMetadataRequest{
			Ref: &provider.Reference{ResourceId: &rid},
			ArbitraryMetadata: &provider.ArbitraryMetadata{
				Metadata: map[string]string{
					"tags": allTags.AsList(),
				},
			},
		})
		if err != nil || resp.GetStatus().GetCode() != rpc.Code_CODE_OK {
			logger.Error().Err(err).Interface("status", resp.GetStatus()).Msg("error setting tags")
			if resp.GetStatus().GetCode() == rpc.Code_CODE_LOCKED {
				errorcode.InvalidRequest.Render(w, r, http.StatusLocked, "file is locked")
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
	}

	if g.eventsPublisher != nil {
		// Tags lists only the tags that were actually removed, and is empty
		// when the resource had none of them. The event is sent in that case
		// too, so that consumers such as search read the resource again.
		ev := events.TagsRemoved{
			Tags: strings.Join(removed, ","),
			Ref: &provider.Reference{
				ResourceId: &rid,
				Path:       ".",
			},
			SpaceOwner: sres.Info.Owner,
			Executant:  revaCtx.ContextMustGetUser(r.Context()).Id,
		}
		if err := events.Publish(ctx, g.eventsPublisher, ev); err != nil {
			logger.Error().Err(err).Msg("Failed to publish TagsRemoved event")
		}
	}
}
