package opensearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/reva/v3/pkg/storagespace"
	opensearchgoAPI "github.com/opensearch-project/opensearch-go/v4/opensearchapi"

	"github.com/opencloud-eu/opencloud/services/search/pkg/search"

	"github.com/opencloud-eu/opencloud/pkg/conversions"
	"github.com/opencloud-eu/opencloud/services/search/pkg/opensearch/internal/osu"
)

func searchResourceByID(ctx context.Context, client *opensearchgoAPI.Client, index string, id string) (search.Resource, error) {
	req, err := osu.BuildSearchReq(
		&opensearchgoAPI.SearchReq{
			Indices: []string{index},
		},
		osu.NewIDsQuery(id),
	)
	if err != nil {
		return search.Resource{}, fmt.Errorf("failed to build search request: %w", err)
	}

	resp, err := client.Search(ctx, req)
	switch {
	case err != nil:
		return search.Resource{}, fmt.Errorf("failed to search for resource: %w", err)
	case resp.Hits.Total.Value == 0 || len(resp.Hits.Hits) == 0:
		return search.Resource{}, fmt.Errorf("document with id %s: %w", id, search.ErrResourceNotFound)
	}

	resource, err := conversions.To[search.Resource](resp.Hits.Hits[0].Source)
	if err != nil {
		return search.Resource{}, fmt.Errorf("failed to convert hit source: %w", err)
	}

	return resource, nil
}

// the bulk actions of a write: index replaces a document, create only writes
// one where there is none
const (
	opIndex  = "index"
	opCreate = "create"
)

// scriptLang is the language of the scripts that update documents in place
const scriptLang = "painless"

// maxUpdateByQueryRuns limits how often an update by query runs again for the
// documents that changed while it ran
const maxUpdateByQueryRuns = 5

// refreshWaitFor makes a write return once a search sees it
const refreshWaitFor = "wait_for"

// errTrashedStub is returned for a document that only records that its resource
// was trashed before it was indexed
var errTrashedStub = errors.New("the document only records that the resource was trashed")

// errDocumentExists is returned by writeTrashedStub when the index holds a
// document for the resource already
var errDocumentExists = errors.New("the index holds a document for the resource already")

// isTrashedStub tells a stub from an indexed resource: only the stub has no path
func isTrashedStub(r search.Resource) bool {
	return r.Path == ""
}

// writeTrashedStub records that the resource id was trashed before it was
// indexed. A space walk that read the resource before the trash then fails to
// create its document. The stub has no path, so no search of a path finds it.
// It returns errDocumentExists when a document exists already.
func writeTrashedStub(ctx context.Context, client *opensearchgoAPI.Client, index string, id string) error {
	rid, err := storagespace.ParseID(id)
	if err != nil {
		return fmt.Errorf("invalid id %s: %w", id, err)
	}
	body, err := json.Marshal(map[string]any{
		"ID": id,
		"RootID": storagespace.FormatResourceID(&provider.ResourceId{
			StorageId: rid.GetStorageId(),
			SpaceId:   rid.GetSpaceId(),
			OpaqueId:  rid.GetSpaceId(),
		}),
		"Deleted": true,
	})
	if err != nil {
		return fmt.Errorf("failed to marshal the stub: %w", err)
	}

	resp, err := client.Index(ctx, opensearchgoAPI.IndexReq{
		Index:      index,
		DocumentID: id,
		Body:       bytes.NewReader(body),
		Params: opensearchgoAPI.IndexParams{
			OpType:  opCreate,
			Refresh: refreshWaitFor,
		},
	})
	switch {
	case err != nil && resp != nil && resp.Inspect().Response != nil && resp.Inspect().Response.StatusCode == http.StatusConflict:
		return errDocumentExists
	case err != nil:
		return fmt.Errorf("failed to write the stub of the trashed resource %s: %w", id, err)
	}
	return nil
}

// trashedDocuments returns which of the documents ids are marked deleted, stubs
// included. It reads through the document API, which sees every write at once.
func trashedDocuments(ctx context.Context, client *opensearchgoAPI.Client, index string, ids []string) (map[string]bool, error) {
	body, err := json.Marshal(map[string]any{"ids": ids})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal the ids: %w", err)
	}
	resp, err := client.MGet(ctx, opensearchgoAPI.MGetReq{
		Index:  index,
		Body:   bytes.NewReader(body),
		Params: opensearchgoAPI.MGetParams{SourceIncludes: []string{"Deleted"}},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get the documents: %w", err)
	}

	trashed := make(map[string]bool, len(resp.Docs))
	for _, doc := range resp.Docs {
		if !doc.Found {
			continue
		}
		var source struct {
			Deleted bool `json:"Deleted"`
		}
		if err := json.Unmarshal(doc.Source, &source); err != nil {
			return nil, fmt.Errorf("failed to read the document %s: %w", doc.ID, err)
		}
		trashed[doc.ID] = source.Deleted
	}
	return trashed, nil
}

// deleteDocument deletes the document id, a missing one is no error
func deleteDocument(ctx context.Context, client *opensearchgoAPI.Client, index string, id string) error {
	resp, err := client.Document.Delete(ctx, opensearchgoAPI.DocumentDeleteReq{
		Index:      index,
		DocumentID: id,
		Params:     opensearchgoAPI.DocumentDeleteParams{Refresh: refreshWaitFor},
	})
	switch {
	case err == nil:
		return nil
	case resp != nil && resp.Inspect().Response != nil && resp.Inspect().Response.StatusCode == http.StatusNotFound:
		return nil
	default:
		return fmt.Errorf("failed to delete the document %s: %w", id, err)
	}
}

// markDeleted marks the document id deleted, and the documents below its path
func markDeleted(ctx context.Context, client *opensearchgoAPI.Client, index string, id string) error {
	return updateSelfAndDescendants(ctx, client, index, id, func(_ search.Resource) *osu.BodyParamScript {
		return &osu.BodyParamScript{
			Source: "ctx._source.Deleted = params.deleted",
			Lang:   scriptLang,
			Params: map[string]any{
				"deleted": true,
			},
		}
	})
}

func updateSelfAndDescendants(ctx context.Context, client *opensearchgoAPI.Client, index string, id string, scriptProvider func(search.Resource) *osu.BodyParamScript) error {
	if scriptProvider == nil {
		return fmt.Errorf("script cannot be nil")
	}

	resource, err := searchResourceByID(context.Background(), client, index, id)
	if err != nil {
		return fmt.Errorf("failed to get resource: %w", err)
	}
	// without a path, the query below would match every stub of the space
	if isTrashedStub(resource) {
		return fmt.Errorf("document with id %s: %w", id, errTrashedStub)
	}

	// A document written after the update read it, e.g. by a space walk, is a
	// version conflict. The update goes on with the others and runs again for
	// the documents it couldn't write, at most maxUpdateByQueryRuns times in
	// all. An update usually takes a document out of what the query matches (out
	// of the trash state, or out of the old path), so a run mostly finds the ones
	// not updated yet; one already in the target state, or written into the
	// matched state meanwhile, is matched again.
	for run := 1; ; run++ {
		req, err := osu.BuildUpdateByQueryReq(
			opensearchgoAPI.UpdateByQueryReq{
				Indices: []string{index},
				Params: opensearchgoAPI.UpdateByQueryParams{
					Conflicts:         "proceed",
					WaitForCompletion: conversions.ToPointer(true),
					Refresh:           conversions.ToPointer(true),
				},
			},
			// a trashed folder keeps its path, so a live folder can take the same one:
			// the descendants are the ones in the resource's trash state
			osu.NewBoolQuery().
				Must(osu.NewTermQuery[string]("RootID").Value(resource.RootID)).
				Must(osu.NewTermQuery[string]("Path").Value(resource.Path)).
				Must(osu.NewTermQuery[bool]("Deleted").Value(resource.Deleted)),
			osu.UpdateByQueryBodyParams{
				Script: scriptProvider(resource),
			},
		)
		if err != nil {
			return fmt.Errorf("failed to build update by query request: %w", err)
		}

		resp, err := client.UpdateByQuery(ctx, req)
		switch {
		case err != nil:
			return fmt.Errorf("failed to update by query: %w", err)
		case len(resp.Failures) != 0:
			return fmt.Errorf("failed to update by query, failures: %v", resp.Failures)
		case resp.VersionConflicts == 0:
			return nil
		case run == maxUpdateByQueryRuns:
			return fmt.Errorf("failed to update by query: %d documents changed meanwhile in the last of %d runs", resp.VersionConflicts, run)
		}

		// the update only refreshes the index when it wrote a document: without
		// a refresh, the next run would read the changed documents as they were
		if _, err := client.Indices.Refresh(ctx, &opensearchgoAPI.IndicesRefreshReq{Index: []string{index}}); err != nil {
			return fmt.Errorf("failed to refresh the index: %w", err)
		}
	}
}
