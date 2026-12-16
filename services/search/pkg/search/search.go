package search

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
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

	Upsert(id string, r Resource) error
	Move(id string, parentID string, targetPath string) error
	Delete(id string) error
	Restore(id string) error
	Purge(id string, onlyDeleted bool) error
	PurgeSpace(rootID string) error
	Get(ctx context.Context, id string) (*Resource, error)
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
	Upsert(id string, r Resource) error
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
		"bundle.type":         {NoWordBreaker: &True},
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

	if err := typeValues(a.Nodes, ""); err != nil {
		return nil, errtypes.BadRequest(err.Error())
	}

	return a, nil
}

// typeValues reads a value by the type of its field, which the parser does not
// know. On a text field a date or a yes or no becomes the text it is written
// as, on a bool field a word for yes or no a bool node and on a numeric field
// a number a number node. A value that fits none of them is an error. A field
// the index does not know takes any value. A value without a field inherits
// the key of its group.
func typeValues(nodes []ast.Node, groupKey string) error {
	for i, n := range nodes {
		key := ast.NodeKey(n)
		if key == "" {
			key = groupKey
		}

		if group, ok := n.(*ast.GroupNode); ok {
			// the parser reads every value in a group as text
			if group.Key != "" && FieldType(ResolveField(key)) == mapping.TypeDatetime {
				return fmt.Errorf("%s takes one date and no group of values", key)
			}
			if err := typeValues(group.Nodes, key); err != nil {
				return err
			}
			continue
		}

		if key == "" {
			continue
		}

		field := ResolveField(key)
		if text := asText(field, n); text != nil {
			nodes[i] = text
			continue
		}
		if b := asBool(field, n); b != nil {
			nodes[i] = b
			continue
		}
		if number := asNumber(field, n); number != nil {
			nodes[i] = number
			continue
		}

		if takes := expects(field, n); takes != "" {
			return fmt.Errorf("%s takes %s: %s", key, takes, written(n))
		}
	}
	return nil
}

// asText returns a date or a yes or no with : or = on a text field as the text
// it is written as: content:"today" asks for the word.
func asText(field string, n ast.Node) *ast.StringNode {
	var key string
	var base *ast.Base
	switch node := n.(type) {
	case *ast.DateTimeNode:
		key, base = node.Key, node.Base
	case *ast.BooleanNode:
		key, base = node.Key, node.Base
	default:
		return nil
	}
	if !FieldIsText(field) || base == nil || base.Loc == nil || base.Loc.Source == nil {
		return nil
	}

	source := *base.Loc.Source
	operator := strings.IndexAny(source, ":=<>")
	if operator < 0 || source[operator] == '<' || source[operator] == '>' {
		return nil
	}

	value := strings.TrimSpace(source[operator+1:])
	if len(value) > 1 && strings.HasPrefix(value, `"`) && strings.HasSuffix(value, `"`) {
		value = value[1 : len(value)-1]
	}

	return &ast.StringNode{Base: base, Key: key, Value: value, Exact: source[operator] == '='}
}

// asBool returns a word for yes or no on a bool field as a bool node: 1, 0 and
// true, yes, false or no, in any case. The beginning of such a word counts for
// the word, as in the search of OneDrive.
func asBool(field string, n ast.Node) *ast.BooleanNode {
	text, ok := n.(*ast.StringNode)
	if !ok || text.Value == "" || FieldType(field) != mapping.TypeBool {
		return nil
	}

	word := strings.ToLower(text.Value)
	switch {
	case word == "1", strings.HasPrefix("true", word), strings.HasPrefix("yes", word):
		return &ast.BooleanNode{Base: text.Base, Key: text.Key, Value: true}
	case word == "0", strings.HasPrefix("false", word), strings.HasPrefix("no", word):
		return &ast.BooleanNode{Base: text.Base, Key: text.Key, Value: false}
	}
	return nil
}

// asNumber returns a number on a numeric field as a number node, which : and =
// match as a whole. type takes file and folder for their numbers. Zero comes
// without a sign, because bleve tells -0 from 0.
func asNumber(field string, n ast.Node) *ast.NumberNode {
	text, ok := n.(*ast.StringNode)
	if !ok || FieldType(field) != mapping.TypeNumeric {
		return nil
	}

	value := text.Value
	if field == "Type" {
		value = resourceType(value)
	}
	number, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
		return nil
	}
	if number == 0 {
		number = 0
	}

	operator := ":"
	if text.Exact {
		operator = "="
	}
	return &ast.NumberNode{Base: text.Base, Key: text.Key, Operator: &ast.OperatorNode{Value: operator}, Value: number}
}

// resourceType maps the type categories to the stored resource type value,
// every other value passes through.
func resourceType(value string) string {
	switch strings.ToLower(value) {
	case "file":
		return strconv.FormatUint(uint64(provider.ResourceType_RESOURCE_TYPE_FILE), 10)
	case "folder":
		return strconv.FormatUint(uint64(provider.ResourceType_RESOURCE_TYPE_CONTAINER), 10)
	default:
		return value
	}
}

// expects tells what a field takes when the value of n is something else, ""
// when it fits.
func expects(field string, n ast.Node) string {
	_, isText := n.(*ast.StringNode)
	_, isDate := n.(*ast.DateTimeNode)
	_, isNumber := n.(*ast.NumberNode)
	_, isBool := n.(*ast.BooleanNode)
	if !isText && !isDate && !isNumber && !isBool {
		return ""
	}

	takes, fits := "", true
	switch FieldType(field) {
	case mapping.TypeNumeric:
		takes, fits = "a number", isNumber
		if field == "Type" {
			takes = "file, folder or a number"
		}
	case mapping.TypeDatetime:
		takes, fits = "a date", isDate
	case mapping.TypeBool:
		takes, fits = "true or false", isBool
	default:
		if FieldIsText(field) {
			takes, fits = "text and no comparison", isText
		}
	}

	if fits {
		return ""
	}
	return takes
}

// written returns a restriction as the query spells it.
func written(n ast.Node) string {
	if loc := n.Location(); loc != nil && loc.Source != nil {
		return strings.TrimSpace(*loc.Source)
	}
	return ""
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
// AND-joined driveId/RootID conjuncts, or "". A group of conjuncts counts like
// its conjuncts. OR and NOT never pin: skipping a space would be wrong.
func PinnedRootID(a *ast.Ast) string {
	pinned, _ := pinnedRootID(a.Nodes, "")
	return pinned
}

// pinnedRootID returns the root the conjuncts agree on. ok is false where
// they do not pin: next to an OR, negated, with a wildcard or with two roots.
// A restriction without a key takes the key of the group around it.
func pinnedRootID(nodes []ast.Node, groupKey string) (pinned string, ok bool) {
	negated := false
	for _, n := range nodes {
		var (
			key, value string
			group      []ast.Node
			isGroup    bool
		)
		switch node := n.(type) {
		case *ast.OperatorNode:
			if strings.EqualFold(node.Value, "OR") {
				return "", false
			}
			negated = strings.EqualFold(node.Value, "NOT")
			continue
		case ast.OperatorNode:
			if strings.EqualFold(node.Value, "OR") {
				return "", false
			}
			negated = strings.EqualFold(node.Value, "NOT")
			continue
		case *ast.StringNode:
			key, value = node.Key, node.Value
		case ast.StringNode:
			key, value = node.Key, node.Value
		case *ast.GroupNode:
			key, group, isGroup = node.Key, node.Nodes, true
		}
		key = cmp.Or(key, groupKey)

		root := ""
		switch {
		case isGroup:
			// a group that does not pin says nothing about the spaces to search
			if inner, ok := pinnedRootID(group, key); ok && !negated {
				root = inner
			}
		case isRootKey(key):
			// a negated or wildcard restriction cannot pin a single space
			if negated || strings.ContainsAny(value, "*?") {
				return "", false
			}
			root = CompleteRootID(value)
		}
		if root != "" {
			if pinned != "" && pinned != root {
				return "", false
			}
			pinned = root
		}
		negated = false
	}
	return pinned, true
}

// ReplaceRootID returns a copy of the query in which every driveId/RootID
// restriction with a value that matches names root instead, wherever it
// stands.
func ReplaceRootID(a *ast.Ast, root string, match func(value string) bool) *ast.Ast {
	c := &ast.Ast{Base: a.Base, Nodes: cloneNodes(a.Nodes, nil)}
	replaceRootID(c.Nodes, root, match, "")
	return c
}

func replaceRootID(nodes []ast.Node, root string, match func(value string) bool, groupKey string) {
	for _, n := range nodes {
		switch node := n.(type) {
		case *ast.GroupNode:
			replaceRootID(node.Nodes, root, match, cmp.Or(node.Key, groupKey))
		case *ast.StringNode:
			if isRootKey(cmp.Or(node.Key, groupKey)) && match(node.Value) {
				node.Value = root
			}
		}
	}
}

func isRootKey(key string) bool {
	return strings.EqualFold(key, "driveid") || strings.EqualFold(key, "rootid")
}
