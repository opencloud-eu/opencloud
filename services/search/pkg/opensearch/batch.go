package opensearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"

	"github.com/opencloud-eu/reva/v3/pkg/utils"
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

func (b *Batch) Upsert(id string, r search.Resource) error {
	return b.withSizeLimit(func() error {
		body, err := mapping.PrepareForIndex(r, r.SearchFieldOverrides())
		if err != nil {
			return fmt.Errorf("failed to marshal resource: %w", err)
		}
		if extensions := search.ExtensionDocument(r.Extensions); extensions != nil {
			body[search.ExtensionsField] = extensions
		}

		op := func() []map[string]any {
			return []map[string]any{
				{"index": map[string]any{"_index": b.index, "_id": id}},
				body,
			}
		}

		b.mu.Lock()
		b.operations = append(b.operations, op)
		b.mu.Unlock()

		return nil
	})
}

func (b *Batch) Move(id, parentID, location string) error {
	return b.withSizeLimit(func() error {
		op := func() error {
			return updateSelfAndDescendants(context.Background(), b.client, b.index, id, func(rootResource search.Resource) *osu.BodyParamScript {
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
					Lang: "painless",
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
			return updateSelfAndDescendants(context.Background(), b.client, b.index, id, func(_ search.Resource) *osu.BodyParamScript {
				return &osu.BodyParamScript{
					Source: "ctx._source.Deleted = params.deleted",
					Lang:   "painless",
					Params: map[string]any{
						"deleted": true,
					},
				}
			})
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
			return updateSelfAndDescendants(context.Background(), b.client, b.index, id, func(_ search.Resource) *osu.BodyParamScript {
				return &osu.BodyParamScript{
					Source: "ctx._source.Deleted = params.deleted",
					Lang:   "painless",
					Params: map[string]any{
						"deleted": false,
					},
				}
			})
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

		// scope to the resource's space: the same path exists in other spaces;
		// and to its trash state: a trashed folder keeps its path, so a live
		// folder can take the same one (onlyDeleted takes the trashed ones only)
		query := osu.NewBoolQuery().Must(
			osu.NewTermQuery[string]("RootID").Value(resource.RootID),
			osu.NewTermQuery[string]("Path").Value(resource.Path),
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

func (b *Batch) Push() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer func() { // cleanup
		b.operations = nil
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
			Params: opensearchgoAPI.BulkParams{Refresh: "wait_for"},
		})
		switch {
		case err != nil:
			return fmt.Errorf("failed to execute bulk operations: %w", err)
		case resp.Errors:
			var failed []opensearchgoAPI.BulkRespItem
			for _, item := range resp.Items {
				for _, result := range item {
					if result.Error != nil {
						failed = append(failed, result)
					}
				}
			}

			failures, err := json.Marshal(failed)
			if err != nil {
				return fmt.Errorf("failed to marshal bulk failures: %w", err)
			}

			return fmt.Errorf("failed to execute bulk operations, failures: %s", failures)
		}

		return nil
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
		return b.Push()
	}

	return nil
}
