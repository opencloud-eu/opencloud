package bleve

import (
	"errors"
	"path"
	"strings"

	"github.com/blevesearch/bleve/v2"
	storageProvider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/reva/v2/pkg/utils"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

var _ search.BatchOperator = (*Batch)(nil) // ensure Batch implements BatchOperator

// maxBatchBytes caps the document data a batch collects before it is pushed.
// bleve analyzes a whole batch in memory before writing it, and with term
// vectors that costs more than ten times the text, so a document count alone
// does not bound memory once documents carry extracted content.
const maxBatchBytes = 16 * 1024 * 1024

type Batch struct {
	batch    *bleve.Batch
	index    bleve.Index
	size     int
	maxBytes uint64
	log      log.Logger
}

func NewBatch(index bleve.Index, size int) (*Batch, error) {
	if size <= 0 {
		return nil, errors.New("batch size must be greater than 0")
	}

	return &Batch{
		batch:    index.NewBatch(),
		index:    index,
		size:     size,
		maxBytes: maxBatchBytes,
	}, nil
}

func (b *Batch) Upsert(id string, r search.Resource) error {
	return b.withSizeLimit(func() error {
		return b.indexResource(id, &r)
	})
}

// indexResource appends r to the batch under id
func (b *Batch) indexResource(id string, r *search.Resource) error {
	// push first if r would overflow the batch, so a batch holds at most
	// maxBytes or a single larger document
	if b.batch.Size() > 0 && b.batch.TotalDocsSize()+uint64(len(r.Content)) > b.maxBytes {
		if err := b.Push(); err != nil {
			return err
		}
	}
	return b.batch.Index(id, r)
}

func (b *Batch) Move(id string, parentID string, targetPath string) error {
	return b.withSizeLimit(func() error {
		rootResource, err := searchResourceByID(id, b.index)
		if err != nil {
			return err
		}
		currentPath := rootResource.Path
		nextPath := utils.MakeRelativePath(targetPath)

		rootResource.Path = nextPath
		rootResource.Name = path.Base(nextPath)
		rootResource.ParentID = parentID

		resources := []*search.Resource{rootResource}

		if rootResource.Type == uint64(storageProvider.ResourceType_RESOURCE_TYPE_CONTAINER) {
			descendantResources, err := searchResourcesByPath(rootResource.RootID, currentPath, rootResource.Deleted, b.index)
			if err != nil {
				return err
			}

			for _, descendantResource := range descendantResources {
				descendantResource.Path = strings.Replace(descendantResource.Path, currentPath, nextPath, 1)
				resources = append(resources, descendantResource)
			}
		}

		for _, resource := range resources {
			if err := b.indexResource(resource.ID, resource); err != nil {
				return err
			}
			if b.full() {
				if err := b.Push(); err != nil {
					return err
				}
			}
		}

		return nil
	})
}

func (b *Batch) Delete(id string) error {
	return b.withSizeLimit(func() error {
		affectedResources, err := searchAndUpdateResourcesDeletionState(id, true, b.index)
		if err != nil {
			return err
		}

		for _, resource := range affectedResources {
			if err := b.indexResource(resource.ID, resource); err != nil {
				return err
			}
			if b.full() {
				if err := b.Push(); err != nil {
					return err
				}
			}
		}

		return nil
	})
}

func (b *Batch) Restore(id string) error {
	return b.withSizeLimit(func() error {
		affectedResources, err := searchAndUpdateResourcesDeletionState(id, false, b.index)
		if err != nil {
			return err
		}

		for _, resource := range affectedResources {
			if err := b.indexResource(resource.ID, resource); err != nil {
				return err
			}
			if b.full() {
				if err := b.Push(); err != nil {
					return err
				}
			}
		}

		return nil
	})
}

func (b *Batch) Purge(id string, onlyDeleted bool) error {
	return b.withSizeLimit(func() error {
		rootResource, err := searchResourceByID(id, b.index)
		if err != nil {
			return err
		}

		var affectResources []*search.Resource
		add := func(resource *search.Resource) {
			if onlyDeleted && !resource.Deleted {
				return
			}

			affectResources = append(affectResources, resource)
		}

		add(rootResource)

		if rootResource.Type == uint64(storageProvider.ResourceType_RESOURCE_TYPE_CONTAINER) {
			// a trashed folder keeps its path, so a live folder can take the same one:
			// the descendants are the ones in the root's trash state (onlyDeleted takes
			// the trashed ones only)
			descendantResources, err := searchResourcesByPath(rootResource.RootID, rootResource.Path, rootResource.Deleted || onlyDeleted, b.index)
			if err != nil {
				return err
			}

			for _, descendantResource := range descendantResources {
				add(descendantResource)
			}
		}

		for _, resource := range affectResources {
			b.batch.Delete(resource.ID)
			if b.full() {
				if err := b.Push(); err != nil {
					return err
				}
			}
		}

		return nil
	})
}

// full reports whether the batch holds enough documents or enough data to be pushed
func (b *Batch) full() bool {
	return b.batch.Size() >= b.size || b.batch.TotalDocsSize() >= b.maxBytes
}

func (b *Batch) Push() error {
	if b.batch.Size() == 0 {
		return nil
	}

	if err := b.index.Batch(b.batch); err != nil {
		return err
	}

	b.batch.Reset()

	return nil
}

func (b *Batch) withSizeLimit(f func() error) error {
	if err := f(); err != nil {
		return err
	}

	if b.full() {
		return b.Push()
	}

	return nil
}
