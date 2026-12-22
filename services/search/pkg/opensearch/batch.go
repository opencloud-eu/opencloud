package opensearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"
	"sync"

	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	opensearchgoAPI "github.com/opensearch-project/opensearch-go/v4/opensearchapi"

	"github.com/opencloud-eu/opencloud/pkg/conversions"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/search/pkg/mapping"
	"github.com/opencloud-eu/opencloud/services/search/pkg/opensearch/internal/osu"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

var _ search.BatchOperator = (*Batch)(nil) // ensure Batch implements BatchOperator

type Batch struct {
	client     *opensearchgoAPI.Client
	index      string
	size       int
	log        log.Logger
	operations []any
	mu         sync.Mutex

	// changedMeanwhile collects the documents the index refused to write since the
	// last Push, also in the pushes a full batch makes on its own
	changedMeanwhile []string

	// parentIDs holds the parent of each document queued for creation
	parentIDs map[string]string
}

func NewBatch(client *opensearchgoAPI.Client, index string, size int) (*Batch, error) {
	if size <= 0 {
		return nil, errors.New("batch size must be greater than 0")
	}

	return &Batch{
		client: client,
		size:   size,
		index:  index,
	}, nil
}

// Upsert queues writing r as long as the document is still at the version seen
func (b *Batch) Upsert(id string, r search.Resource, seen search.DocVersion) error {
	return b.withSizeLimit(func() error {
		body, err := mapping.PrepareForIndex(r, r.SearchFieldOverrides())
		if err != nil {
			return fmt.Errorf("failed to marshal resource: %w", err)
		}

		// the index refuses the write with a version conflict when the document
		// changed after seen was read, or was created when there was none
		action := opIndex
		meta := map[string]any{"_index": b.index, "_id": id}
		switch {
		case seen.IsAny():
		case seen.PrimaryTerm == 0:
			action = opCreate
		default:
			meta["if_seq_no"] = seen.SeqNo
			meta["if_primary_term"] = seen.PrimaryTerm
		}

		op := func() []map[string]any {
			return []map[string]any{
				{action: meta},
				body,
			}
		}

		b.mu.Lock()
		b.operations = append(b.operations, op)
		if action == opCreate {
			if b.parentIDs == nil {
				b.parentIDs = map[string]string{}
			}
			b.parentIDs[id] = r.ParentID
		}
		b.mu.Unlock()

		return nil
	})
}

func (b *Batch) Move(id, parentID, location string) error {
	return b.withSizeLimit(func() error {
		op := func() error {
			err := updateSelfAndDescendants(context.Background(), b.client, b.index, id, func(rootResource search.Resource) *osu.BodyParamScript {
				newPath := utils.MakeRelativePath(location)
				newName := path.Base(newPath)
				return &osu.BodyParamScript{
					// Keep Name and its search siblings in sync; Path has
					// no sibling (case-sensitive by design). Only the leading
					// oldPath is replaced (startsWith + substring, not
					// String.replace, which would also rewrite a repeated segment
					// deeper in a descendant's path, e.g. /Music/Music.m3u). The
					// lowercased new name comes from Go's strings.ToLower via
					// params, so the sibling stays byte-identical to what
					// PrepareForIndex writes on upsert (painless toLowerCase would
					// lowercase differently than Go).
					Source: fmt.Sprintf(`
						if (ctx._source.ID == params.id) {
							ctx._source.Name = params.newName;
							ctx._source.ParentID = params.parentID;
							if (ctx._source.Name%[1]s != null) { ctx._source.Name%[1]s = params.newNameLower; }
							if (ctx._source.Name%[2]s != null) { ctx._source.Name%[2]s = params.newName; }
						}
						if (ctx._source.Path != null && ctx._source.Path.startsWith(params.oldPath)) {
							ctx._source.Path = params.newPath + ctx._source.Path.substring(params.oldPath.length());
						}
						boolean hidden = false;
						for (String name : ctx._source.Path.splitOnToken('/')) {
							if (!name.equals('.') && !name.equals('..') && name.startsWith('.')) { hidden = true; break; }
						}
						ctx._source.Hidden = hidden;
					`, mapping.LowercaseSuffix, mapping.WordsSuffix),
					Lang: scriptLang,
					Params: map[string]any{
						"id":           id,
						"parentID":     parentID,
						"oldPath":      rootResource.Path,
						"newPath":      newPath,
						"newName":      newName,
						"newNameLower": strings.ToLower(newName),
					},
				}
			})
			// the stub of a resource that is back: the space walk that follows
			// the move indexes the resource
			if errors.Is(err, errTrashedStub) {
				return deleteDocument(context.Background(), b.client, b.index, id)
			}
			return err
		}

		b.mu.Lock()
		b.operations = append(b.operations, op)
		b.mu.Unlock()

		return nil
	})
}

func (b *Batch) Delete(id string) error {
	return b.withSizeLimit(func() error {
		op := func() error {
			err := markDeleted(context.Background(), b.client, b.index, id)
			switch {
			case errors.Is(err, errTrashedStub):
				return nil
			case !errors.Is(err, search.ErrResourceNotFound):
				return err
			}

			// a space walk that read the resource before the trash may still
			// write it, possibly another instance's: the stub makes that write
			// fail. The index still didn't have the resource, as for bleve.
			stubErr := writeTrashedStub(context.Background(), b.client, b.index, id)
			switch {
			case stubErr == nil:
				return err
			case !errors.Is(stubErr, errDocumentExists):
				// not ErrResourceNotFound: the trash isn't recorded, which is a failure
				return stubErr
			}
			// it was indexed meanwhile, the search only finds it after a refresh
			if _, err := b.client.Indices.Refresh(context.Background(), &opensearchgoAPI.IndicesRefreshReq{Index: []string{b.index}}); err != nil {
				return fmt.Errorf("failed to refresh the index: %w", err)
			}
			// or it is a stub, written by a trash event delivered twice
			if err := markDeleted(context.Background(), b.client, b.index, id); !errors.Is(err, errTrashedStub) {
				return err
			}
			return nil
		}

		b.mu.Lock()
		b.operations = append(b.operations, op)
		b.mu.Unlock()

		return nil
	})
}

func (b *Batch) Restore(id string) error {
	return b.withSizeLimit(func() error {
		op := func() error {
			err := updateSelfAndDescendants(context.Background(), b.client, b.index, id, func(_ search.Resource) *osu.BodyParamScript {
				return &osu.BodyParamScript{
					Source: "ctx._source.Deleted = params.deleted",
					Lang:   scriptLang,
					Params: map[string]any{
						"deleted": false,
					},
				}
			})
			// the space walk that follows the restore indexes the resource
			if errors.Is(err, errTrashedStub) {
				return deleteDocument(context.Background(), b.client, b.index, id)
			}
			return err
		}

		b.mu.Lock()
		b.operations = append(b.operations, op)
		b.mu.Unlock()

		return nil
	})
}

func (b *Batch) Purge(id string, onlyDeleted bool) error {
	return b.withSizeLimit(func() error {
		resource, err := searchResourceByID(context.Background(), b.client, b.index, id)
		if err != nil {
			return fmt.Errorf("failed to get resource: %w", err)
		}

		if isTrashedStub(resource) {
			op := func() error {
				return deleteDocument(context.Background(), b.client, b.index, id)
			}
			b.mu.Lock()
			b.operations = append(b.operations, op)
			b.mu.Unlock()
			return nil
		}

		// scope to the resource's space: the same path exists in other spaces;
		// and to its trash state: a trashed folder keeps its path, so a live
		// folder can take the same one (onlyDeleted takes the trashed ones only)
		path := osu.Builder(osu.NewTermQuery[string]("Path").Value(resource.Path))
		if onlyDeleted {
			// the trashed stubs of the space have no path
			path = osu.NewBoolQuery().
				Should(path, osu.NewBoolQuery().MustNot(osu.NewExistsQuery("Path"))).
				Params(&osu.BoolQueryParams{MinimumShouldMatch: 1})
		}
		query := osu.NewBoolQuery().Must(
			osu.NewTermQuery[string]("RootID").Value(resource.RootID),
			path,
			osu.NewTermQuery[bool]("Deleted").Value(resource.Deleted || onlyDeleted),
		)

		req, err := osu.BuildDocumentDeleteByQueryReq(
			opensearchgoAPI.DocumentDeleteByQueryReq{
				Indices: []string{b.index},
				Params: opensearchgoAPI.DocumentDeleteByQueryParams{
					WaitForCompletion: conversions.ToPointer(true),
					Refresh:           conversions.ToPointer(true),
				},
			},
			query,
		)
		if err != nil {
			return fmt.Errorf("failed to build delete by query request: %w", err)
		}

		op := func() error {
			resp, err := b.client.Document.DeleteByQuery(context.TODO(), req)
			switch {
			case err != nil:
				return fmt.Errorf("failed to delete by query: %w", err)
			case len(resp.Failures) != 0:
				failures, err := json.Marshal(resp.Failures)
				if err != nil {
					return fmt.Errorf("failed to marshal delete by query failures: %w", err)
				}

				return fmt.Errorf("failed to delete by query, failures: %s", failures)
			}

			return nil
		}

		b.mu.Lock()
		b.operations = append(b.operations, op)
		b.mu.Unlock()

		return nil
	})
}

// Push writes the queued operations, a *ChangedMeanwhileError in the error
// lists the documents the index refused to write since the last Push
func (b *Batch) Push() error {
	err := b.push()

	b.mu.Lock()
	changed := b.changedMeanwhile
	b.changedMeanwhile = nil
	b.mu.Unlock()

	switch {
	case len(changed) == 0:
		return err
	case err == nil:
		return &search.ChangedMeanwhileError{IDs: changed}
	default:
		return errors.Join(err, &search.ChangedMeanwhileError{IDs: changed})
	}
}

func (b *Batch) push() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer func() { // cleanup
		b.operations = nil
		b.parentIDs = nil
	}()

	var bulkOperations []map[string]any
	pushBulkOperations := func() error {
		if len(bulkOperations) == 0 {
			return nil
		}
		defer func() { bulkOperations = nil }()

		var body strings.Builder
		for _, operation := range bulkOperations {
			part, err := json.Marshal(operation)
			if err != nil {
				return fmt.Errorf("failed to marshal bulk operation: %w", err)
			}
			body.Write(part)
			body.WriteString("\n")
		}

		resp, err := b.client.Bulk(context.Background(), opensearchgoAPI.BulkReq{
			Body:   strings.NewReader(body.String()),
			Params: opensearchgoAPI.BulkParams{Refresh: refreshWaitFor},
		})
		if err != nil {
			return fmt.Errorf("failed to execute bulk operations: %w", err)
		}

		var (
			created []string
			failed  []opensearchgoAPI.BulkRespItem
		)
		for _, item := range resp.Items {
			for action, result := range item {
				switch {
				case result.Error == nil && action == opCreate:
					created = append(created, result.ID)
				case result.Error == nil:
				case result.Status == http.StatusConflict:
					b.changedMeanwhile = append(b.changedMeanwhile, result.ID)
				default:
					failed = append(failed, result)
				}
			}
		}

		errs := []error{b.markChildrenOfTrashed(created)}
		if len(failed) > 0 {
			failures, err := json.Marshal(failed)
			if err != nil {
				return fmt.Errorf("failed to marshal bulk failures: %w", err)
			}
			errs = append(errs, fmt.Errorf("failed to execute bulk operations, failures: %s", failures))
		}
		return errors.Join(errs...)
	}

	// keep the order of operations in the batch intact,
	//  unfortunately, operations like DeleteByQuery cannot be part of the bulk API,
	//  so we need to push the previous bulk operations before executing such operations
	//  this might lead to smaller bulks than the configured size, but ensures correct order
	var errs []error
	for _, operation := range b.operations {
		switch op := operation.(type) {
		case func() []map[string]any:
			bulkOperations = append(bulkOperations, op()...)
		case func() error:
			if err := pushBulkOperations(); err != nil {
				errs = append(errs, fmt.Errorf("failed to push operations: %w", err))
			}
			if err := op(); err != nil {
				errs = append(errs, fmt.Errorf("failed to execute operation: %w", err))
			}
		}
	}
	if err := pushBulkOperations(); err != nil {
		errs = append(errs, fmt.Errorf("failed to push operations: %w", err))
	}

	return errors.Join(errs...)
}

func (b *Batch) withSizeLimit(f func() error) error {
	if err := f(); err != nil {
		return err
	}

	if len(b.operations) >= b.size {
		return b.push()
	}

	return nil
}

// markChildrenOfTrashed marks the documents a push created deleted whose parent
// is trashed: a space walk reads a folder's children before it writes them, and
// a trash of the folder meanwhile only marks the documents the index had then.
// The walk creates a folder before its children, so one pass in the order of
// creation also finds the children of the folders it marks.
func (b *Batch) markChildrenOfTrashed(created []string) error {
	parents := make([]string, 0, len(created))
	seen := make(map[string]bool, len(created))
	for _, id := range created {
		if parentID := b.parentIDs[id]; parentID != "" && !seen[parentID] {
			seen[parentID] = true
			parents = append(parents, parentID)
		}
	}
	if len(parents) == 0 {
		return nil
	}

	trashed, err := trashedDocuments(context.Background(), b.client, b.index, parents)
	if err != nil {
		return fmt.Errorf("failed to look up the parents of the created documents: %w", err)
	}

	var children []string
	for _, id := range created {
		if trashed[b.parentIDs[id]] {
			trashed[id] = true
			children = append(children, id)
		}
	}
	if len(children) == 0 {
		return nil
	}
	if err := markDocumentsDeleted(context.Background(), b.client, b.index, children); err != nil {
		return fmt.Errorf("failed to mark the children of trashed folders deleted: %w", err)
	}
	return nil
}
