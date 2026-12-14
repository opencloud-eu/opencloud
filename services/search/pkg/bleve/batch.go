package bleve

import (
	"errors"
	"path"
	"strings"

	"github.com/blevesearch/bleve/v2"
	storageProvider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/reva/v3/pkg/utils"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/search/pkg/mapping"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

var _ search.BatchOperator = (*Batch)(nil) // ensure Batch implements BatchOperator

// maxBatchBytes caps the document data a batch collects before it is pushed.
// bleve analyzes a whole batch in memory before writing it, and with term
// vectors that costs more than ten times the text, so a document count alone
// does not bound memory once documents carry extracted content.
const maxBatchBytes = 16 * 1024 * 1024

type Batch struct {
	batch *bleve.Batch
	index bleve.Index
	size  int
	// bytes is the document data the batch holds. The batch of bleve only
	// counts what it maps itself, and a document with extension fields is
	// built here.
	bytes    uint64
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
		return b.indexResource(id, r)
	})
}

// indexResource prepares r for bleve (resolving json tags and splicing in
// type-specific adaptations via the mapping package) and appends it to the
// batch under id.
func (b *Batch) indexResource(id string, r search.Resource) error {
	doc, err := newDocument(b.index.Mapping(), id, r)
	if err != nil {
		return err
	}
	// push first if r would overflow the batch, so a batch holds at most
	// maxBytes or a single larger document
	if b.batch.Size() > 0 && b.bytes+uint64(len(r.Content)) > b.maxBytes {
		if err := b.Push(); err != nil {
			return err
		}
	}
	if err := b.batch.IndexAdvanced(doc); err != nil {
		return err
	}
	b.bytes += uint64(doc.Size() + len(id))
	return nil
}

// prepareDocument is what every write of a resource indexes: the prepared
// document plus the geohash, which is not stored and has to be written again
func prepareDocument(r search.Resource) (map[string]any, error) {
	overrides := r.SearchFieldOverrides()
	doc, err := mapping.PrepareForIndex(r, overrides)
	if err != nil {
		return nil, err
	}
	addGeohashValues(doc, overrides)
	return doc, nil
}

func (b *Batch) Move(id, parentID, location string) error {
	return b.withSizeLimit(func() error {
		nextPath := utils.MakeRelativePath(location)
		var currentPath string
		return b.forSelfAndDescendants(id, func(resource *search.Resource) error {
			if resource.ID == id {
				currentPath = resource.Path
				resource.Path = nextPath
				resource.Name = path.Base(nextPath)
				resource.ParentID = parentID
			} else {
				resource.Path = strings.Replace(resource.Path, currentPath, nextPath, 1)
			}
			resource.Hidden = search.IsHidden(resource.Path)
			return b.indexResource(resource.ID, *resource)
		})
	})
}

func (b *Batch) Delete(id string) error {
	return b.withSizeLimit(func() error {
		return b.setDeleted(id, true)
	})
}

func (b *Batch) Restore(id string) error {
	return b.withSizeLimit(func() error {
		return b.setDeleted(id, false)
	})
}

func (b *Batch) setDeleted(id string, deleted bool) error {
	return b.forSelfAndDescendants(id, func(resource *search.Resource) error {
		resource.Deleted = deleted
		return b.indexResource(resource.ID, *resource)
	})
}

func (b *Batch) Purge(id string, onlyDeleted bool) error {
	return b.withSizeLimit(func() error {
		purge := func(resource *search.Resource) error {
			b.batch.Delete(resource.ID)
			return nil
		}
		if !onlyDeleted {
			return b.forSelfAndDescendants(id, purge)
		}

		root, err := searchResourceByID(id, b.index)
		if err != nil {
			return err
		}
		// the Path term matches the root too: a trashed root is purged, a live one kept
		return forEachMatch(trashedTreeQuery(root), b.index, b.pushing(purge))
	})
}

// fn sees the root first; the root's original path and trash state drive the
// descendant lookup. A trashed folder keeps its path, so a live folder can take
// the same one: the descendants are the ones in the root's trash state.
func (b *Batch) forSelfAndDescendants(id string, fn func(*search.Resource) error) error {
	root, err := searchResourceByID(id, b.index)
	if err != nil {
		return err
	}
	// built before fn changes the root's path or trash state
	q := treeQuery(root)
	isContainer := root.Type == uint64(storageProvider.ResourceType_RESOURCE_TYPE_CONTAINER)

	apply := b.pushing(fn)
	if err := apply(root); err != nil {
		return err
	}
	if !isContainer {
		return nil
	}
	return forEachMatch(q, b.index, func(resource *search.Resource) error {
		if resource.ID == id {
			return nil
		}
		return apply(resource)
	})
}

// pushing wraps fn to push the batch whenever it is full
func (b *Batch) pushing(fn func(*search.Resource) error) func(*search.Resource) error {
	return func(resource *search.Resource) error {
		if err := fn(resource); err != nil {
			return err
		}
		if b.full() {
			return b.Push()
		}
		return nil
	}
}

// full reports whether the batch holds enough documents or enough data to be pushed
func (b *Batch) full() bool {
	return b.batch.Size() >= b.size || b.bytes >= b.maxBytes
}

func (b *Batch) Push() error {
	if b.batch.Size() == 0 {
		return nil
	}

	if err := b.index.Batch(b.batch); err != nil {
		return err
	}

	b.batch.Reset()
	b.bytes = 0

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
