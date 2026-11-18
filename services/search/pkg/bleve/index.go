package bleve

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/analysis/analyzer/custom"
	"github.com/blevesearch/bleve/v2/analysis/analyzer/keyword"
	"github.com/blevesearch/bleve/v2/analysis/char/regexp"
	_ "github.com/blevesearch/bleve/v2/analysis/lang/de" // registers de
	_ "github.com/blevesearch/bleve/v2/analysis/lang/en" // registers en
	"github.com/blevesearch/bleve/v2/analysis/token/lowercase"
	"github.com/blevesearch/bleve/v2/analysis/tokenizer/unicode"
	"github.com/blevesearch/bleve/v2/mapping"
	"github.com/blevesearch/bleve/v2/search/query"
	"github.com/tidwall/gjson"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/search/pkg/bleve/hierarchy"
	searchmapping "github.com/opencloud-eu/opencloud/services/search/pkg/mapping"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

// bolt_timeout makes a second process on the same datapath fail after 5s
// instead of blocking forever on the file lock.
var openRuntimeConfig = map[string]any{"bolt_timeout": "5s"}

// MappingOption changes the index mapping NewMapping builds.
type MappingOption func(*mappingOptions)

type mappingOptions struct {
	contentAnalyzer string
}

// WithContentAnalyzer analyzes the Content field with the named analyzer, see
// searchmapping.LookupContentAnalyzer.
func WithContentAnalyzer(name string) MappingOption {
	return func(o *mappingOptions) { o.contentAnalyzer = name }
}

// NewIndex opens (or creates) the bleve index at root and reconciles its schema
// against NewMapping(opts...) via searchmapping.Reconcile.
func NewIndex(root string, logger log.Logger, opts ...MappingOption) (bleve.Index, searchmapping.Classification, error) {
	destination := filepath.Join(root, fmt.Sprintf("bleve-v%d", search.SchemaVersion))
	// an unknown analyzer fails before the index is opened
	indexMapping, err := NewMapping(opts...)
	if err != nil {
		return nil, searchmapping.Classification{}, err
	}
	index, err := bleve.OpenUsing(destination, openRuntimeConfig)
	if errors.Is(err, bleve.ErrorIndexPathDoesNotExist) {
		index, err = bleve.New(destination, indexMapping)
		if err != nil {
			return nil, searchmapping.Classification{}, err
		}

		searchmapping.LogNewIndexCreated(logger, destination)
		return index, searchmapping.Classification{Verdict: searchmapping.VerdictEqual}, nil
	}
	if err != nil {
		return nil, searchmapping.Classification{}, err
	}

	r := &bleveReconciler{index: index, destination: destination, opts: opts}
	classification, err := searchmapping.Reconcile(destination, r, logger)
	if err != nil {
		if r.index != nil {
			_ = r.index.Close()
		}
		return nil, classification, err
	}

	return r.index, classification, nil
}

// bleveReconciler adapts a bleve index to searchmapping.SchemaReconciler.
type bleveReconciler struct {
	index       bleve.Index
	destination string
	opts        []MappingOption
	codeB       []byte // marshaled code mapping, produced by Classify, used by ApplyAdditive
}

func (r *bleveReconciler) Classify() (searchmapping.Classification, error) {
	classification, codeB, err := classifyStoredMapping(r.index, r.opts)
	r.codeB = codeB
	return classification, err
}

// ApplyAdditive persists the code mapping and reopens so the live mapping picks
// it up. persisted=true once SetInternal succeeds, even if the reopen then
// fails; on error it closes the index and clears the handle.
func (r *bleveReconciler) ApplyAdditive() (bool, error) {
	if err := r.index.SetInternal([]byte("_mapping"), r.codeB); err != nil {
		_ = r.index.Close()
		r.index = nil
		return false, fmt.Errorf("failed to store the updated index mapping: %w", err)
	}
	if err := r.index.Close(); err != nil {
		r.index = nil
		return true, err
	}
	index, err := bleve.OpenUsing(r.destination, openRuntimeConfig)
	if err != nil {
		r.index = nil
		return true, err
	}
	r.index = index
	return true, nil
}

// classifyStoredMapping diffs the stored mapping against NewMapping() and
// returns the marshaled code mapping. New-in-code fields that already hold data
// (previously indexed dynamically) are breaking. The compare assumes stable
// bleve marshaling; the golden test guards against a marshaling-default drift.
func classifyStoredMapping(index bleve.Index, opts []MappingOption) (searchmapping.Classification, []byte, error) {
	storedB, err := index.GetInternal([]byte("_mapping"))
	if err != nil {
		return searchmapping.Classification{}, nil, fmt.Errorf("failed to read the stored index mapping: %w", err)
	}
	codeMapping, err := NewMapping(opts...)
	if err != nil {
		return searchmapping.Classification{}, nil, err
	}
	codeB, err := json.Marshal(codeMapping)
	if err != nil {
		return searchmapping.Classification{}, nil, err
	}

	const contentAnalyzer = "default_mapping.properties.Content.fields.0.analyzer"
	if indexed := gjson.GetBytes(storedB, contentAnalyzer); indexed.Exists() && indexed.String() != gjson.GetBytes(codeB, contentAnalyzer).String() {
		var o mappingOptions
		for _, opt := range opts {
			opt(&o)
		}
		return searchmapping.Classification{}, nil, searchmapping.ContentAnalyzerChangedError(index.Name(), indexed.String(), o.contentAnalyzer)
	}

	var stored, code map[string]any
	if err := json.Unmarshal(storedB, &stored); err != nil {
		return searchmapping.Classification{}, nil, fmt.Errorf("failed to parse the stored index mapping: %w", err)
	}
	if err := json.Unmarshal(codeB, &code); err != nil {
		return searchmapping.Classification{}, nil, err
	}

	fields, err := index.Fields()
	if err != nil {
		return searchmapping.Classification{}, nil, fmt.Errorf("failed to list the indexed fields: %w", err)
	}
	indexedFields := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		if !strings.HasPrefix(f, "_") { // skip bleve-internal fields like _all
			indexedFields[f] = struct{}{}
		}
	}

	storedDM, _ := stored["default_mapping"].(map[string]any)
	codeDM, _ := code["default_mapping"].(map[string]any)
	storedProps, _ := storedDM["properties"].(map[string]any)
	codeProps, _ := codeDM["properties"].(map[string]any)

	classification := searchmapping.Classify(storedProps, codeProps, func(path string) bool {
		if _, ok := indexedFields[path]; ok {
			return true
		}
		nested := path + "."
		for f := range indexedFields {
			if strings.HasPrefix(f, nested) {
				return true
			}
		}
		return false
	})

	// everything outside default_mapping.properties (analyzer definitions,
	// default analyzer, dynamic flags, ...) must match exactly
	var reasons []string
	compareKeysExcept(stored, code, "default_mapping", "", &reasons)
	compareKeysExcept(storedDM, codeDM, "properties", "default_mapping.", &reasons)
	classification.AddBreaking(reasons...)

	return classification, codeB, nil
}

// compareKeysExcept deep-compares all keys present on either side except skip.
func compareKeysExcept(stored, code map[string]any, skip, prefix string, reasons *[]string) {
	for _, k := range searchmapping.SortedUnionKeys(stored, code) {
		if k == skip {
			continue
		}
		if !reflect.DeepEqual(stored[k], code[k]) {
			*reasons = append(*reasons, fmt.Sprintf("%s%s changed", prefix, k))
		}
	}
}

// NewMapping builds the index mapping for a search.Resource.
func NewMapping(opts ...MappingOption) (mapping.IndexMapping, error) {
	var o mappingOptions
	for _, opt := range opts {
		opt(&o)
	}
	resourceType := reflect.TypeFor[search.Resource]()
	overrides := maps.Clone(search.Resource{}.SearchFieldOverrides())
	analyzer, err := searchmapping.LookupContentAnalyzer(o.contentAnalyzer)
	if err != nil {
		return nil, err
	}
	content := overrides["Content"]
	content.Analyzer = analyzer
	overrides["Content"] = content
	if err := searchmapping.Validate(resourceType, overrides); err != nil {
		return nil, err
	}
	docMapping, err := searchmapping.BleveBuildMapping(resourceType, overrides)
	if err != nil {
		return nil, err
	}

	indexMapping := bleve.NewIndexMapping()
	indexMapping.DefaultAnalyzer = keyword.Name
	indexMapping.DefaultMapping = docMapping
	// words: split into lowercased words, a dot is a word boundary too so that
	// "report" finds "Report.txt"; no stemming, a name is not prose
	err = indexMapping.AddCustomCharFilter("dot_to_space", map[string]any{
		"type":    regexp.Name,
		"regexp":  `\.`,
		"replace": " ",
	})
	if err != nil {
		return nil, err
	}
	err = indexMapping.AddCustomAnalyzer(searchmapping.WordsAnalyzer,
		map[string]any{
			"type":          custom.Name,
			"char_filters":  []string{"dot_to_space"},
			"tokenizer":     unicode.Name,
			"token_filters": []string{lowercase.Name},
		},
	)
	if err != nil {
		return nil, err
	}
	// path: every ancestor prefix is a term, so one term query matches a folder
	// and all of its descendants
	err = indexMapping.AddCustomTokenizer("path_hierarchy", map[string]any{
		"type":      hierarchy.Name,
		"delimiter": "/",
	})
	if err != nil {
		return nil, err
	}
	err = indexMapping.AddCustomAnalyzer(searchmapping.PathAnalyzer, map[string]any{
		"type":      custom.Name,
		"tokenizer": "path_hierarchy",
	})
	if err != nil {
		return nil, err
	}
	// geohash: every prefix is a depth-tagged term (1/u, 2/u4, ...), so a terms
	// facet with TermPrefix "<precision>/" is a geohash grid at that precision.
	// No field uses it yet. It is part of the v5 schema so that #3272 can add
	// its geohash field additively: new fields reconcile at startup, a changed
	// analysis block does not (classifyStoredMapping), so the names and the
	// config below must not change.
	err = indexMapping.AddCustomTokenizer("geohash_hierarchy", map[string]any{
		"type":      hierarchy.Name,
		"tag_depth": true,
	})
	if err != nil {
		return nil, err
	}
	err = indexMapping.AddCustomAnalyzer("geohash", map[string]any{
		"type":      custom.Name,
		"tokenizer": "geohash_hierarchy",
	})
	if err != nil {
		return nil, err
	}

	return indexMapping, nil
}

func searchResourceByID(id string, index bleve.Index) (*search.Resource, error) {
	req := bleve.NewSearchRequest(bleve.NewDocIDQuery([]string{id}))
	req.Fields = []string{"*"}
	res, err := index.Search(req)
	if err != nil {
		return nil, err
	}
	if res.Hits.Len() == 0 {
		return nil, search.ErrResourceNotFound
	}

	return matchToResource(res.Hits[0]), nil
}

// every page re-sorts the full match set by id, so a bigger page trades live
// memory (about 7 MB per 5k hits) for fewer rescans
var descendantPageSize = 20_000

// treeQuery matches root and its descendants that share root's trash state: a
// trashed folder keeps its path, so a live folder can take the same one
func treeQuery(root *search.Resource) query.Query {
	return bleve.NewConjunctionQuery(
		&query.TermQuery{FieldVal: "RootID", Term: root.RootID},
		&query.TermQuery{FieldVal: "Path", Term: root.Path},
		&query.BoolFieldQuery{FieldVal: "Deleted", Bool: root.Deleted},
	)
}

// trashedTreeQuery matches the trashed resources at and below root's path, even
// if root itself is live
func trashedTreeQuery(root *search.Resource) query.Query {
	return bleve.NewConjunctionQuery(
		&query.TermQuery{FieldVal: "RootID", Term: root.RootID},
		&query.TermQuery{FieldVal: "Path", Term: root.Path},
		&query.BoolFieldQuery{FieldVal: "Deleted", Bool: true},
	)
}

// forEachMatch streams the resources matching q; paged by id so memory is
// bounded by the page and fn may write to the index between pages
func forEachMatch(q query.Query, index bleve.Index, fn func(*search.Resource) error) error {
	pageSize := descendantPageSize
	bleveReq := bleve.NewSearchRequest(q)
	bleveReq.Size = pageSize
	bleveReq.Fields = []string{"*"}
	bleveReq.SortBy([]string{"_id"})

	for {
		res, err := index.Search(bleveReq)
		if err != nil {
			return err
		}
		for _, match := range res.Hits {
			if err := fn(matchToResource(match)); err != nil {
				return err
			}
		}
		if res.Hits.Len() < pageSize {
			return nil
		}
		bleveReq.SearchAfter = []string{res.Hits[res.Hits.Len()-1].ID}
	}
}
