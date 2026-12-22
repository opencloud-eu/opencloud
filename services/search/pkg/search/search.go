package search

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/conversions"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/utils/grants"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"

	"github.com/opencloud-eu/opencloud/pkg/ast"
	"github.com/opencloud-eu/opencloud/pkg/kql"
	"github.com/opencloud-eu/opencloud/pkg/log"
	searchmsg "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/messages/search/v0"
	searchsvc "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/services/search/v0"
	"github.com/opencloud-eu/opencloud/services/search/pkg/content"
	"github.com/opencloud-eu/opencloud/services/search/pkg/mapping"
)

// SchemaVersion is the shared schema version for both search backends. Bump it
// on a breaking mapping change: each version gets its own index (OpenSearch name
// suffix, bleve path suffix), so the service builds a fresh index instead of
// colliding with the old one. No migration; reindex to populate.
const SchemaVersion = 5

// ErrResourceNotFound is returned when the index holds no document with the requested id
var ErrResourceNotFound = errors.New("resource not found")

// ErrTikaUnreachable is wrapped by IndexSpace when tika did not answer while
// files were extracted, the caller may retry the space later
var ErrTikaUnreachable = errors.New("tika is unreachable")

// ErrOptimizeUnsupported is returned by an engine that leaves merging its
// segments to the engine itself
var ErrOptimizeUnsupported = errors.New("the search engine merges its index on its own")

// ErrOptimizeInProgress is returned while another optimization of the index runs
var ErrOptimizeInProgress = errors.New("the index is being optimized already")

// DocVersion is the version of an index document as a reader saw it. A write
// that passes it only replaces the document while it is still at that version,
// so it can't overwrite a change made after the read, e.g. by another instance
// of the search service. The zero value means the reader found no document: the
// write then only creates one. Engines that don't track versions ignore it.
type DocVersion struct {
	SeqNo       int64
	PrimaryTerm int64

	unconditional bool
}

// AnyDocVersion lets a write replace whatever the index holds.
var AnyDocVersion = DocVersion{unconditional: true}

// IsAny reports whether a write may replace whatever the index holds.
func (v DocVersion) IsAny() bool {
	return v.unconditional
}

// ChangedMeanwhileError is returned for writes the index refused because their
// document changed after the version they were based on was read. The caller
// reads the resources again and writes them anew.
type ChangedMeanwhileError struct {
	IDs []string
}

// Error lists the documents that changed.
func (e *ChangedMeanwhileError) Error() string {
	return "documents changed since they were read: " + strings.Join(e.IDs, ", ")
}

// IndexQuery is one search against the index. The engine owns the query it
// is given and may rewrite it while compiling.
type IndexQuery struct {
	Query              *ast.Ast
	Ref                *searchmsg.Reference
	PageSize           *int32
	Aggregations       []*searchsvc.AggregationOption
	AggregationFilters []*searchsvc.AggregationFilter
	OrderBy            []*searchsvc.SortProperty
}

// IndexResult is what the engine answers: the matches of one space and how
// many there are in total.
type IndexResult struct {
	Matches      []*searchmsg.Match
	TotalMatches int32
	Aggregations []*searchsvc.AggregationResult
}

// Engine is the interface to the search engine
type Engine interface {
	Search(ctx context.Context, req *IndexQuery) (*IndexResult, error)
	DocCount() (uint64, error)
	// Optimize merges the segments of the index, ErrOptimizeUnsupported if the
	// engine merges on its own
	Optimize(ctx context.Context) error

	// Upsert writes r, as long as the document is still at the version seen,
	// *ChangedMeanwhileError if it isn't
	Upsert(id string, r Resource, seen DocVersion) error
	Move(id string, parentID string, targetPath string) error
	Delete(id string) error
	Restore(id string) error
	Purge(id string, onlyDeleted bool) error
	PurgeSpace(rootID string) error
	// Get returns the document and its version, to be passed on to the Upsert
	// that is based on it
	Get(ctx context.Context, id string) (*Resource, DocVersion, error)
	// Update rewrites the fields u carries on the indexed document and keeps the
	// rest, ErrResourceNotFound if the index holds no document with that id
	Update(ctx context.Context, id string, u MetadataUpdate) error

	// Reload reopens the index, recovering an in-memory index that is broken,
	// it is a no-op for engines with nothing to reload.
	Reload() error

	NewBatch(batchSize int) (BatchOperator, error)
}

// MetadataUpdate holds the fields a tag or label change rewrites. Both come from
// the stat, so the extracted content stays and tika is not asked again.
type MetadataUpdate struct {
	Tags      []string
	Favorites []string
}

type BatchOperator interface {
	// Upsert queues writing r, as long as the document is still at the version
	// seen; Push reports the documents that weren't in a *ChangedMeanwhileError
	Upsert(id string, r Resource, seen DocVersion) error
	Move(id string, parentID string, targetPath string) error
	Delete(id string) error
	Restore(id string) error
	Purge(id string, onlyDeleted bool) error

	Push() error
}

// Resource is the entity that is stored in the index.
type Resource struct {
	content.Document

	ID       string `json:"ID"`
	RootID   string `json:"RootID"`
	Path     string `json:"Path"`
	ParentID string `json:"ParentID"`
	Type     uint64 `json:"Type"`
	Deleted  bool   `json:"Deleted"`
	Hidden   bool   `json:"Hidden"`
	// ExtractionFailure is set while the content of this version could not be
	// parsed, nil means extracted; entries from before the field count as extracted
	ExtractionFailure *ExtractionFailure `json:"ExtractionFailure,omitempty"`
}

// ExtractionFailure is the indexer's own bookkeeping, not derived from the
// storage: losing it with the index costs retries, never data. Two walks failing
// at once may count one failure, that buys one more attempt.
type ExtractionFailure struct {
	// Count is the number of parse failures of the indexed version, 0 when only
	// tika or the file was unreachable and every walk retries it
	Count int `json:"Count"`
	// RetryAt is the earliest next attempt, nil for an immediate retry or once
	// the attempts are used up
	RetryAt *time.Time `json:"RetryAt,omitempty"`
}

// resourceFieldOverrides is built once (it never changes) and reused on hot
// paths instead of reallocating per call.
var resourceFieldOverrides = sync.OnceValue(func() map[string]mapping.FieldOpts {
	True, False := true, false
	return map[string]mapping.FieldOpts{
		// every keyword field searches case-insensitively and by word (name,
		// title, the facets) unless opted out: ids are opaque, paths are POSIX,
		// the mime type is normalized already, a tag is one label.
		// Internal fields are no driveItem property: ids, flags, the content,
		// and Favorites, which would list who favorited what.
		"ID":                  {CaseInsensitive: &False, NoWordBreaker: &True, Internal: true},
		"RootID":              {CaseInsensitive: &False, NoWordBreaker: &True, Internal: true},
		"ParentID":            {CaseInsensitive: &False, NoWordBreaker: &True, Internal: true},
		"Path":                {Type: mapping.TypePath, CaseInsensitive: &False, Internal: true},
		"MimeType":            {CaseInsensitive: &False, NoWordBreaker: &True},
		"Content":             {Type: mapping.TypeFulltext, Internal: true},
		"Title":               {Internal: true},
		"Type":                {Internal: true},
		"Deleted":             {Internal: true},
		"Hidden":              {Internal: true},
		"Tags":                {NoWordBreaker: &True, IncludeInAll: &False},
		"Favorites":           {NoWordBreaker: &True, IncludeInAll: &False, CaseInsensitive: &False, Internal: true}, // opaque user ids
		"livePhoto.contentId": {NoWordBreaker: &True, CaseInsensitive: &False},                                       // opaque pairing uuid
		"location":            {Type: mapping.TypeGeopoint},
	}
})

// SearchFieldOverrides returns the field options the mapping package needs to
// build per-backend index mappings for a Resource (keys are json-tag names).
// The map is shared and read-only; clone it before mutating.
func (Resource) SearchFieldOverrides() map[string]mapping.FieldOpts {
	return resourceFieldOverrides()
}

// ResolveReference makes sure the path is relative to the space root
func ResolveReference(ctx context.Context, ref *provider.Reference, ri *provider.ResourceInfo, gatewaySelector pool.Selectable[gateway.GatewayAPIClient]) (*provider.Reference, error) {
	if ref.GetResourceId().GetOpaqueId() == ref.GetResourceId().GetSpaceId() {
		return ref, nil
	}

	gatewayClient, err := gatewaySelector.Next()
	if err != nil {
		return nil, err
	}

	gpRes, err := gatewayClient.GetPath(ctx, &provider.GetPathRequest{
		ResourceId: ri.GetId(),
	})
	if err != nil || gpRes.GetStatus().GetCode() != rpc.Code_CODE_OK {
		return nil, err
	}
	return &provider.Reference{
		ResourceId: &provider.ResourceId{
			StorageId: ref.GetResourceId().GetStorageId(),
			SpaceId:   ref.GetResourceId().GetSpaceId(),
			OpaqueId:  ref.GetResourceId().GetSpaceId(),
		},
		Path: utils.MakeRelativePath(gpRes.GetPath()),
	}, nil
}

type matchArray []*searchmsg.Match

func (ma matchArray) Len() int {
	return len(ma)
}
func (ma matchArray) Swap(i, j int) {
	ma[i], ma[j] = ma[j], ma[i]
}

// Less orders by score and breaks ties by id: without that, matches with the
// same score change places between requests and pages overlap. The engines
// order their pages the same way.
func (ma matchArray) Less(i, j int) bool {
	if ma[i].GetScore() != ma[j].GetScore() {
		return ma[i].GetScore() > ma[j].GetScore()
	}
	a, b := ma[i].GetEntity().GetId(), ma[j].GetEntity().GetId()
	return cmp.Or(
		cmp.Compare(a.GetStorageId(), b.GetStorageId()),
		cmp.Compare(a.GetSpaceId(), b.GetSpaceId()),
		cmp.Compare(a.GetOpaqueId(), b.GetOpaqueId()),
	) < 0
}

func logDocCount(engine Engine, logger log.Logger) {
	c, err := engine.DocCount()
	if err != nil {
		logger.Error().Err(err).Msg("error getting document count from the index")
	}
	logger.Debug().Interface("count", c).Msg("new document count")
}

func getAuthContext(serviceAccountID string, gatewaySelector pool.Selectable[gateway.GatewayAPIClient], secret string, logger log.Logger) (context.Context, error) {
	gatewayClient, err := gatewaySelector.Next()
	if err != nil {
		logger.Error().Err(err).Msg("could not get reva gatewayClient")
		return nil, err
	}

	return utils.GetServiceUserContext(serviceAccountID, gatewayClient, secret)
}

func statResource(ctx context.Context, ref *provider.Reference, gatewaySelector pool.Selectable[gateway.GatewayAPIClient], logger log.Logger) (*provider.StatResponse, error) {
	gatewayClient, err := gatewaySelector.Next()
	if err != nil {
		return nil, err
	}

	res, err := gatewayClient.Stat(ctx, &provider.StatRequest{Ref: ref})
	if err != nil {
		logger.Error().Err(err).Msg("failed to stat the moved resource")
		return nil, err
	}
	switch res.GetStatus().GetCode() {
	case rpc.Code_CODE_OK:
		return res, nil
	case rpc.Code_CODE_NOT_FOUND:
		// Resource was moved or deleted in the meantime. ignore.
		return nil, err
	default:
		err := errors.New("failed to stat the moved resource")
		logger.Error().Interface("res", res).Msg(err.Error())
		return nil, err
	}
}

// NOTE: this converts CS3 to WebDAV permissions
// since conversions pkg is reva internal we have no other choice than to duplicate the logic
func convertToWebDAVPermissions(isShared, isMountpoint, isDir bool, p *provider.ResourcePermissions) string {
	if p == nil {
		return ""
	}
	var b strings.Builder
	if isShared {
		fmt.Fprintf(&b, "S")
	}
	if p.GetListContainer() &&
		p.GetListFileVersions() &&
		p.GetListRecycle() &&
		p.GetStat() &&
		p.GetGetPath() &&
		p.GetGetQuota() &&
		p.GetInitiateFileDownload() {
		fmt.Fprintf(&b, "R")
	}
	if isMountpoint {
		fmt.Fprintf(&b, "M")
	}
	if p.GetDelete() {
		fmt.Fprintf(&b, "D")
	}
	if p.GetInitiateFileUpload() &&
		p.GetRestoreFileVersion() &&
		p.GetRestoreRecycleItem() {
		fmt.Fprintf(&b, "NV")
		if !isDir {
			fmt.Fprintf(&b, "W")
		}
	}
	if isDir &&
		p.GetListContainer() &&
		p.GetStat() &&
		p.GetCreateContainer() &&
		p.GetInitiateFileUpload() {
		fmt.Fprintf(&b, "CK")
	}
	if grants.PermissionsEqual(p, conversions.NewSecureViewerRole().CS3ResourcePermissions()) {
		fmt.Fprintf(&b, "X")
	}
	return b.String()
}

// CompleteRootID completes a bare driveId ("storage$space") to the root
// resource id stored in the index. Assumes a space root's opaque id equals
// its space id (true for decomposedfs); elsewhere a bare driveId matches
// nothing, the pinning stays safe either way.
func CompleteRootID(v string) string {
	// leave wildcards alone, "1$*!*" would match nothing
	if strings.Contains(v, "!") || strings.ContainsAny(v, "*?") {
		return v
	}
	if i := strings.LastIndex(v, "$"); i >= 0 && i+1 < len(v) {
		return v + "!" + v[i+1:]
	}
	return v
}

// ParseQuery parses a KQL query; what the parser rejects is a bad request.
func ParseQuery(query string) (*ast.Ast, error) {
	if strings.TrimSpace(query) == "" {
		return nil, errtypes.BadRequest("empty query provided")
	}

	a, err := kql.Builder{}.Build(query)
	if err != nil {
		if kql.IsValidationError(err) {
			return nil, errtypes.BadRequest(err.Error())
		}
		return nil, err
	}

	if err := validateGeoKeys(a.Nodes, ""); err != nil {
		return nil, errtypes.BadRequest(err.Error())
	}

	return a, nil
}

// validateGeoKeys rejects a geo predicate on a field that is not a geopoint.
// The parser cannot tell, it does not know the index fields; checking here
// keeps it a bad request before any engine compiles the query. A predicate
// without a field inherits the key of its group.
func validateGeoKeys(nodes []ast.Node, groupKey string) error {
	for _, n := range nodes {
		var key string
		switch node := n.(type) {
		case *ast.GroupNode:
			k := groupKey
			if node.Key != "" {
				k = node.Key
			}
			if err := validateGeoKeys(node.Nodes, k); err != nil {
				return err
			}
			continue
		case *ast.GeoDistanceNode:
			key = node.Key
		case *ast.GeoBoundingBoxNode:
			key = node.Key
		case *ast.GeoPolygonNode:
			key = node.Key
		default:
			continue
		}
		if key == "" {
			key = groupKey
		}
		if key == "" || !FieldIsGeopoint(ResolveField(key)) {
			return &kql.GeoFieldError{Key: key}
		}
	}
	return nil
}

// PinnedRootID returns the single space root the query is pinned to via
// top-level AND driveId/RootID conjuncts, or "". OR, NOT and group-nested
// restrictions never pin: skipping a space would be wrong.
func PinnedRootID(a *ast.Ast) string {
	pinned := ""
	negated := false
	for _, n := range a.Nodes {
		switch node := n.(type) {
		case *ast.OperatorNode:
			if strings.EqualFold(node.Value, "OR") {
				return ""
			}
			negated = strings.EqualFold(node.Value, "NOT")
			continue
		case ast.OperatorNode:
			if strings.EqualFold(node.Value, "OR") {
				return ""
			}
			negated = strings.EqualFold(node.Value, "NOT")
			continue
		}
		var key, value string
		switch node := n.(type) {
		case *ast.StringNode:
			key, value = node.Key, node.Value
		case ast.StringNode:
			key, value = node.Key, node.Value
		}
		if strings.EqualFold(key, "driveid") || strings.EqualFold(key, "rootid") {
			// a negated or wildcard restriction cannot pin a single space
			if negated || strings.ContainsAny(value, "*?") {
				return ""
			}
			v := CompleteRootID(value)
			if pinned != "" && pinned != v {
				return ""
			}
			pinned = v
		}
		negated = false
	}
	return pinned
}
