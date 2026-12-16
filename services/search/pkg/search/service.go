package search

import (
	"context"
	"errors"
	"fmt"
	"html"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	rpcv1beta1 "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	collaborationv1beta1 "github.com/cs3org/go-cs3apis/cs3/sharing/collaboration/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/golang-jwt/jwt/v5"
	libregraph "github.com/opencloud-eu/libre-graph-api-go"
	"github.com/opencloud-eu/opencloud/reva/pkg/auth"
	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	sdk "github.com/opencloud-eu/opencloud/reva/pkg/sdk/common"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/utils/walker"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/opencloud-eu/opencloud/pkg/ast"
	"github.com/opencloud-eu/opencloud/pkg/conversions"
	"github.com/opencloud-eu/opencloud/pkg/kql"
	"github.com/opencloud-eu/opencloud/pkg/log"
	searchmsg "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/messages/search/v0"
	searchsvc "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/services/search/v0"
	"github.com/opencloud-eu/opencloud/services/graph/pkg/unifiedrole"
	"github.com/opencloud-eu/opencloud/services/search/pkg/aggregation"
	"github.com/opencloud-eu/opencloud/services/search/pkg/config"
	"github.com/opencloud-eu/opencloud/services/search/pkg/content"
	"github.com/opencloud-eu/opencloud/services/search/pkg/metrics"
)

const (
	_spaceStateTrashed   = "trashed"
	_spaceTypeMountpoint = "mountpoint"
	_spaceTypePersonal   = "personal"
	_spaceTypeProject    = "project"
	_spaceTypeGrant      = "grant"
	_slowQueryDuration   = 500 * time.Millisecond
	_spaceWorkers        = 20

	// facetKeyPrefix is the arbitrary metadata namespace the facets are stored
	// under. The indexer owns all of it and removes keys it no longer writes.
	facetKeyPrefix = "libre.graph."
)

// Searcher is the interface to the SearchService
type Searcher interface {
	Search(ctx context.Context, req *searchsvc.SearchRequest) (*searchsvc.SearchResponse, error)

	IndexSpace(spaceID *provider.StorageSpaceId, forceRescan bool) error
	PurgeSpace(spaceID *provider.StorageSpaceId) error
	PurgeDeleted(spaceID *provider.StorageSpaceId) error
	OptimizeIndex(ctx context.Context) error

	TrashItem(resourceID *provider.ResourceId)
	PurgeItem(ref *provider.Reference)
	UpdateMetadata(ref *provider.Reference)
	RestoreItem(ref *provider.Reference)
	MoveItem(ref *provider.Reference)
}

// Service is responsible for indexing spaces and pass on a search
// to it's underlying engine.
type Service struct {
	logger          log.Logger
	gatewaySelector pool.Selectable[gateway.GatewayAPIClient]
	engine          Engine
	extractor       content.Extractor
	basic           *content.Basic
	metrics         *metrics.Metrics

	serviceAccountID     string
	serviceAccountSecret string

	batchSize int

	queryTemplate *QueryTemplate
}

var errSkipSpace error

// a parse failure is retried after these delays, then given up until the file
// changes; ocr and image tools also fail under load, so the spacing outlasts a
// burst of uploads instead of spending every attempt inside it
var extractionRetryDelays = []time.Duration{time.Hour, 24 * time.Hour}

// a restarting tika answers again within seconds, so a space walk retries an
// extraction that could not reach tika or the file before indexing it by name
var (
	unreachableRetries    = 5
	unreachableRetryDelay = time.Second
)

// this many files in a row out of reach after their retries means tika is down,
// not that one file is gone
const unreachableStreakLimit = 5

// NewService creates a new Provider instance.
func NewService(gatewaySelector pool.Selectable[gateway.GatewayAPIClient], eng Engine, extractor content.Extractor, metrics *metrics.Metrics, logger log.Logger, cfg *config.Config) (*Service, error) {
	// NewBasicExtractor has no failure path
	basic, _ := content.NewBasicExtractor(logger)
	queryTemplate, err := ParseQueryTemplate(cfg.QueryTemplate)
	if err != nil {
		return nil, err
	}

	var s = &Service{
		gatewaySelector: gatewaySelector,
		engine:          eng,
		logger:          logger,
		extractor:       extractor,
		basic:           basic,
		metrics:         metrics,

		serviceAccountID:     cfg.ServiceAccount.ServiceAccountID,
		serviceAccountSecret: cfg.ServiceAccount.ServiceAccountSecret,

		batchSize: cfg.BatchSize,

		queryTemplate: queryTemplate,
	}

	return s, nil
}

// Search processes a search request and passes it down to the engine.
func (s *Service) Search(ctx context.Context, req *searchsvc.SearchRequest) (*searchsvc.SearchResponse, error) {
	if PageSizeOrDefault(req.PageSize) < -1 {
		return nil, errtypes.BadRequest("page size must be -1, 0 or positive")
	}
	if err := aggregation.ValidateOptions(req.GetAggregations(), AggregatableFieldType); err != nil {
		return nil, errtypes.BadRequest(err.Error())
	}
	if err := aggregation.ValidateFilters(req.GetAggregationFilters(), AggregatableFieldType); err != nil {
		return nil, errtypes.BadRequest(err.Error())
	}
	s.logger.Debug().Str("query", req.Query).Msg("performing a search")

	// collect metrics
	startTime := time.Now()
	success := false
	defer func() {
		if s.metrics == nil {
			return
		}

		status := "success"
		if !success {
			status = "error"
		}
		s.metrics.SearchDuration.WithLabelValues(status).Observe(time.Since(startTime).Seconds())
	}()

	gatewayClient, err := s.gatewaySelector.Next()
	if err != nil {
		return nil, err
	}
	currentUser := revactx.ContextMustGetUser(ctx)

	queryAst, err := ParseQuery(req.Query)
	if err != nil {
		return nil, err
	}
	ExpandFavorites(queryAst.Nodes, currentUser.GetId().GetOpaqueId())
	nodes, rawScope, err := ExtractScope(queryAst.Nodes)
	if err != nil {
		return nil, errtypes.BadRequest(err.Error())
	}
	queryAst.Nodes = nodes
	if len(queryAst.Nodes) == 0 {
		return nil, errtypes.BadRequest("empty query provided")
	}

	var scope *searchScope
	if len(rawScope) > 0 {
		scopedID, err := storagespace.ParseID(rawScope)
		if err != nil {
			s.logger.Error().Err(err).Msg("failed to parse scope")
		}

		// Stat the scope to get the resource id
		statRes, err := gatewayClient.Stat(ctx, &provider.StatRequest{
			Ref: &provider.Reference{
				ResourceId: &scopedID,
			},
			FieldMask: &fieldmaskpb.FieldMask{Paths: []string{"id"}},
		})
		if err != nil {
			return nil, err
		}
		switch statRes.GetStatus().GetCode() {
		case rpcv1beta1.Code_CODE_OK:
		case rpcv1beta1.Code_CODE_NOT_FOUND, rpcv1beta1.Code_CODE_PERMISSION_DENIED:
			aggregations := aggregation.Empty(req.GetAggregations())
			aggregation.Finalize(req.GetAggregations(), aggregations)
			success = true
			return &searchsvc.SearchResponse{Aggregations: aggregations}, nil
		default:
			return nil, errtypes.NewErrtypeFromStatus(statRes.GetStatus())
		}
		scope = &searchScope{root: statRes.GetInfo().GetId()}

		// A user who only got a share sees the path from the shared folder on, the index needs it
		// from the space root. The user's Stat checked the access. Keep the path out of req.
		serviceCtx, err := getAuthContext(s.serviceAccountID, s.gatewaySelector, s.serviceAccountSecret, s.logger)
		if err != nil {
			return nil, err
		}
		if scope.path, err = getPath(serviceCtx, gatewayClient, scope.root); err != nil {
			return nil, err
		}

		req.Ref = &searchmsg.Reference{
			ResourceId: &searchmsg.ResourceID{
				StorageId: scope.root.GetStorageId(),
				SpaceId:   scope.root.GetSpaceId(),
				OpaqueId:  scope.root.GetSpaceId(),
			},
		}
	}
	// drive-pinned queries only need that space's index; the restriction
	// stays in the query, mountpoints are kept for path mapping. The drive of
	// a received share pins the search to that share.
	var pinnedRoot, pinnedShare *provider.ResourceId
	if pinned := PinnedRootID(queryAst); pinned != "" {
		if rid, err := storagespace.ParseID(pinned); err == nil {
			switch {
			case isShareDrive(&rid):
				pinnedShare = &rid
			case req.GetRef() == nil:
				pinnedRoot = &rid
			}
		}
	}

	filters := []*provider.ListStorageSpacesRequest_Filter{
		{
			Type: provider.ListStorageSpacesRequest_Filter_TYPE_USER,
			Term: &provider.ListStorageSpacesRequest_Filter_User{User: currentUser.GetId()},
		},
		{
			Type: provider.ListStorageSpacesRequest_Filter_TYPE_SPACE_TYPE,
			Term: &provider.ListStorageSpacesRequest_Filter_SpaceType{SpaceType: "+grant"},
		},
	}

	// Get the spaces to search
	spaces := []*provider.StorageSpace{}
	listSpacesRes, err := gatewayClient.ListStorageSpaces(ctx, &provider.ListStorageSpacesRequest{Filters: filters})
	if err != nil {
		s.logger.Error().Err(err).Msg("failed to list the user's storage spaces")
		return nil, err
	}
	for _, space := range listSpacesRes.StorageSpaces {
		if utils.ReadPlainFromOpaque(space.Opaque, "trashed") == _spaceStateTrashed {
			// Do not consider disabled spaces
			continue
		}
		if space.SpaceType != "mountpoint" && req.Ref != nil && (req.Ref.GetResourceId().GetSpaceId() != space.Root.GetSpaceId()) {
			// Do not search (non-mountpoint) spaces that do not match the given scope (if a scope is set)
			// We still need the mountpoint in order to map the result paths to the according share
			continue
		}
		if pinnedRoot != nil && space.SpaceType != _spaceTypeMountpoint && pinnedRoot.GetSpaceId() != space.Root.GetSpaceId() {
			continue
		}
		spaces = append(spaces, space)
	}

	mounted := map[string]mountpoints{}
	for _, space := range spaces {
		if space.SpaceType != _spaceTypeMountpoint {
			continue
		}
		mountpoint, err := storagespace.ParseID(space.GetId().GetOpaqueId())
		if err != nil {
			s.logger.Error().Err(err).Str("mountpointId", space.GetId().GetOpaqueId()).Msg("invalid mountpoint space id")
			continue
		}
		opaqueMap := sdk.DecodeOpaqueMap(space.Opaque)
		grantSpaceID := storagespace.FormatResourceID(&provider.ResourceId{
			StorageId: opaqueMap["grantStorageID"],
			SpaceId:   opaqueMap["grantSpaceID"],
			OpaqueId:  opaqueMap["grantOpaqueID"],
		})
		mounted[grantSpaceID] = append(mounted[grantSpaceID], &mountpoint)
	}

	if pinnedShare != nil {
		spaces = grantSpacesOf(spaces, mounted, pinnedShare)
	}
	visibleShares := s.visibleSharesWithoutMountpoint(ctx, spaces, mounted)
	shares, err := s.resolveShares(ctx, spaces, mounted, pinnedShare, visibleShares)
	if err != nil {
		return nil, err
	}
	if scope != nil || pinnedShare != nil {
		spaces = narrowToOneSpace(spaces, shares, scope)
	}

	matches := matchArray{}
	total := int32(0)

	errg, ctx := errgroup.WithContext(ctx)
	work := make(chan *provider.StorageSpace, len(spaces))
	results := make(chan *IndexResult, len(spaces))

	// Distribute work
	errg.Go(func() error {
		defer close(work)
		for _, space := range spaces {
			select {
			case work <- space:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	})

	// Spawn workers that'll concurrently work the queue
	numWorkers := _spaceWorkers
	if len(spaces) < numWorkers {
		numWorkers = len(spaces)
	}
	for i := 0; i < numWorkers; i++ {
		errg.Go(func() error {
			for space := range work {
				res, err := s.searchIndex(ctx, req, queryAst, space, shares[space.GetId().GetOpaqueId()], scope)
				if err != nil && err != errSkipSpace {
					return err
				}

				select {
				case results <- res:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		})
	}

	// Wait for things to settle down, then close results chan
	go func() {
		_ = errg.Wait() // error is checked later
		close(results)
	}()

	responses := make([]*IndexResult, len(spaces))
	i := 0
	for r := range results {
		responses[i] = r
		i++
	}

	if err := errg.Wait(); err != nil {
		return nil, err
	}

	aggregations := aggregation.Empty(req.GetAggregations())
	for _, res := range responses {
		if res == nil {
			continue
		}
		total += res.TotalMatches
		for _, match := range res.Matches {
			matches = append(matches, match)
		}
		aggregations = aggregation.Merge(req.GetAggregations(), aggregations, res.Aggregations)
	}
	aggregation.Finalize(req.GetAggregations(), aggregations)
	if err := aggregation.CheckBuckets(aggregations); err != nil {
		return nil, errtypes.BadRequest(err.Error())
	}

	// every engine answers in order_by order (by score without one); the merge
	// re-establishes it across spaces, ties by score and id
	orderBy := req.GetOrderBy()
	sort.SliceStable(matches, func(i, j int) bool {
		if c := CompareMatches(matches[i], matches[j], orderBy); c != 0 {
			return c < 0
		}
		return matches.Less(i, j)
	})
	limit := PageSizeOrDefault(req.PageSize)
	if from := int(req.GetFrom()); from > 0 {
		if from < len(matches) {
			matches = matches[from:]
		} else {
			matches = nil
		}
	}
	if limit != -1 && int32(len(matches)) > limit {
		matches = matches[0:limit]
	}

	success = true
	return &searchsvc.SearchResponse{
		Matches:      matches,
		TotalMatches: total,
		Aggregations: aggregations,
	}, nil
}

// PageSizeOrDefault reads an absent page size as 200; -1 is no limit.
func PageSizeOrDefault(pageSize *int32) int32 {
	if pageSize != nil {
		return *pageSize
	}
	return 200
}

// EnginePageSize is the page an engine fetches: the default for an absent
// size, unlimited for -1.
func EnginePageSize(pageSize *int32, unlimited int) int {
	size := PageSizeOrDefault(pageSize)
	if size == -1 {
		return unlimited
	}
	return int(size)
}

// engineFetchSize: the global offset cannot be distributed across spaces, so
// every space must return the full prefix up to from+limit for the merge.
func engineFetchSize(from int32, pageSize *int32) int32 {
	limit := PageSizeOrDefault(pageSize)
	if limit <= 0 || from <= 0 {
		return limit
	}
	if total := int64(from) + int64(limit); total <= math.MaxInt32 {
		return int32(total)
	}
	return math.MaxInt32
}

type searchScope struct {
	root *provider.ResourceId
	// in the space of the owner
	path string
}

// mountpoints are the mountpoints of one shared folder. Someone who got the
// folder more than once has several.
type mountpoints []*provider.ResourceId

func (m mountpoints) contain(id *provider.ResourceId) bool {
	return slices.ContainsFunc(m, func(mountpoint *provider.ResourceId) bool {
		return utils.ResourceIDEqual(mountpoint, id)
	})
}

// share is a received share: a folder in the space of someone else, mounted
// for the user.
type share struct {
	// the mountpoint the hits are answered in
	mountpoint  *searchmsg.ResourceID
	mountpoints mountpoints
	// path of the folder in the space of its owner
	path   string
	hidden bool
}

func (sh *share) searchable() bool {
	return sh != nil && !sh.hidden
}

func (sh *share) contains(p string) bool {
	p = utils.MakeRelativePath(p)
	return sh.path == "." || p == sh.path || strings.HasPrefix(p, sh.path+"/")
}

func (sh *share) isMountedAt(drive string) bool {
	id, err := storagespace.ParseID(drive)
	return err == nil && sh.mountpoints.contain(&id)
}

func getPath(ctx context.Context, gatewayClient gateway.GatewayAPIClient, id *provider.ResourceId) (string, error) {
	res, err := gatewayClient.GetPath(ctx, &provider.GetPathRequest{ResourceId: id})
	if err != nil {
		return "", err
	}
	if res.GetStatus().GetCode() != rpcv1beta1.Code_CODE_OK {
		return "", errtypes.NewErrtypeFromStatus(res.GetStatus())
	}
	return res.GetPath(), nil
}

// resolveShare answers errSkipSpace for a grant space that cannot be searched.
// The hits of a folder with several mountpoints are answered in the pinned one.
func (s *Service) resolveShare(ctx context.Context, space *provider.StorageSpace, mounts mountpoints, pinned *provider.ResourceId, visibleShares map[string]bool) (sh *share, err error) {
	// the callers run in an errgroup, which does not recover, one failing share must not affect the others
	defer func() {
		if r := recover(); r != nil {
			s.logger.Error().Interface("recover", r).Str("space", space.GetId().GetOpaqueId()).Msg("failed to resolve a share")
			sh, err = nil, errSkipSpace
		}
	}()

	// shared bundles are left out of the share jail and have no mountpoint
	bundle := len(mounts) == 0 && visibleShares[storagespace.FormatResourceID(space.GetRoot())] && s.isBundle(ctx, space.GetRoot())
	if len(mounts) == 0 && !bundle {
		s.logger.Warn().Interface("space", space).Msg("could not find mountpoint space for grant space")
		return nil, errSkipSpace
	}

	gatewayClient, err := s.gatewaySelector.Next()
	if err != nil {
		return nil, err
	}

	serviceCtx, err := getAuthContext(s.serviceAccountID, s.gatewaySelector, s.serviceAccountSecret, s.logger)
	if err != nil {
		return nil, err
	}

	root, err := getPath(serviceCtx, gatewayClient, space.GetRoot())
	if err != nil {
		s.logger.Error().Err(err).Str("space", space.GetId().GetOpaqueId()).Msg("failed to get path for grant space root")
		return nil, errSkipSpace
	}
	if bundle {
		return &share{path: utils.MakeRelativePath(root)}, nil
	}

	mountpoint := mounts[len(mounts)-1]
	if mounts.contain(pinned) {
		mountpoint = pinned
	}
	rs, err := gatewayClient.GetReceivedShare(ctx, &collaborationv1beta1.GetReceivedShareRequest{
		Ref: &collaborationv1beta1.ShareReference{
			Spec: &collaborationv1beta1.ShareReference_Id{
				Id: &collaborationv1beta1.ShareId{
					OpaqueId: mountpoint.GetOpaqueId(),
				},
			},
		},
	})
	if err != nil {
		s.logger.Error().Err(err).Str("space", space.GetId().GetOpaqueId()).Str("shareId", mountpoint.GetOpaqueId()).Msg("invalid receive share")
	}

	return &share{
		mountpoint:  &searchmsg.ResourceID{StorageId: mountpoint.GetStorageId(), SpaceId: mountpoint.GetSpaceId(), OpaqueId: mountpoint.GetOpaqueId()},
		mountpoints: mounts,
		path:        utils.MakeRelativePath(root),
		hidden:      rs.GetStatus().GetCode() == rpcv1beta1.Code_CODE_OK && rs.GetShare().GetHidden(),
	}, nil
}

// The shares come by the ID of their grant space.
func (s *Service) resolveShares(ctx context.Context, spaces []*provider.StorageSpace, mounted map[string]mountpoints, pinned *provider.ResourceId, visibleShares map[string]bool) (map[string]*share, error) {
	var grants []*provider.StorageSpace
	for _, space := range spaces {
		if space.GetSpaceType() == _spaceTypeGrant {
			grants = append(grants, space)
		}
	}

	resolved := make([]*share, len(grants))
	errg, ctx := errgroup.WithContext(ctx)
	errg.SetLimit(_spaceWorkers)
	for i, space := range grants {
		errg.Go(func() error {
			sh, err := s.resolveShare(ctx, space, mounted[space.GetId().GetOpaqueId()], pinned, visibleShares)
			if err != nil && err != errSkipSpace {
				return err
			}
			resolved[i] = sh
			return nil
		})
	}
	if err := errg.Wait(); err != nil {
		return nil, err
	}

	shares := make(map[string]*share, len(grants))
	for i, space := range grants {
		if resolved[i] != nil {
			shares[space.GetId().GetOpaqueId()] = resolved[i]
		}
	}
	return shares, nil
}

func isShareDrive(id *provider.ResourceId) bool {
	return id.GetStorageId() == utils.ShareStorageProviderID && id.GetSpaceId() == utils.ShareStorageSpaceID &&
		id.GetOpaqueId() != "" && id.GetOpaqueId() != id.GetSpaceId()
}

// grantSpacesOf leaves the grant spaces of the share with the given drive.
func grantSpacesOf(spaces []*provider.StorageSpace, mounted map[string]mountpoints, drive *provider.ResourceId) []*provider.StorageSpace {
	var grants []*provider.StorageSpace
	for _, space := range spaces {
		if space.GetSpaceType() == _spaceTypeGrant && mounted[space.GetId().GetOpaqueId()].contain(drive) {
			grants = append(grants, space)
		}
	}
	return grants
}

// narrowToOneSpace leaves the one space a search with a scope or the drive of
// a share looks at: the space for someone who has all of it, otherwise the
// deepest share around the scope. Any other share of that space would find
// the same files once more, and one next to the scope below a path it cannot
// map to its mountpoint.
func narrowToOneSpace(spaces []*provider.StorageSpace, shares map[string]*share, scope *searchScope) []*provider.StorageSpace {
	var deepest *provider.StorageSpace
	for _, space := range spaces {
		switch space.GetSpaceType() {
		case _spaceTypeMountpoint:
		case _spaceTypeGrant:
			sh := shares[space.GetId().GetOpaqueId()]
			if !sh.searchable() || (scope != nil && !sh.contains(scope.path)) {
				continue
			}
			if deepest == nil || len(sh.path) > len(shares[deepest.GetId().GetOpaqueId()].path) {
				deepest = space
			}
		default:
			return []*provider.StorageSpace{space}
		}
	}
	if deepest == nil {
		return nil
	}
	return []*provider.StorageSpace{deepest}
}

func (s *Service) searchIndex(ctx context.Context, req *searchsvc.SearchRequest, query *ast.Ast, space *provider.StorageSpace, sh *share, scope *searchScope) (res *IndexResult, err error) {
	// the workers run in an errgroup, which does not recover, one failing space must not affect the others
	defer func() {
		if r := recover(); r != nil {
			s.logger.Error().Interface("recover", r).Str("space", space.GetId().GetOpaqueId()).Str("query", req.GetQuery()).Msg("failed to search a space")
			res, err = nil, errSkipSpace
		}
	}()

	if req.Ref != nil &&
		(req.Ref.ResourceId.StorageId != space.Root.StorageId ||
			req.Ref.ResourceId.SpaceId != space.Root.SpaceId) {
		return nil, errSkipSpace
	}

	searchRootID := &searchmsg.ResourceID{
		StorageId: space.Root.StorageId,
		SpaceId:   space.Root.SpaceId,
		OpaqueId:  space.Root.OpaqueId,
	}

	var (
		mountpointRootID *searchmsg.ResourceID
		rootName         string
		permissions      *provider.ResourcePermissions
		remoteItemId     *searchmsg.ResourceID
	)
	mountpointPrefix := ""
	searchPathPrefix := req.Ref.GetPath()
	if scope != nil {
		searchPathPrefix = scope.path
	}
	switch space.SpaceType {
	case _spaceTypeMountpoint:
		return nil, errSkipSpace // mountpoint spaces are only "links" to the shared spaces. we have to search the shared "grant" space instead
	case _spaceTypeGrant:
		// In case of grant spaces we search the root of the outer space and translate the paths to the according mountpoint
		searchRootID.OpaqueId = space.Root.SpaceId
		if !sh.searchable() {
			return nil, errSkipSpace
		}
		mountpointPrefix = sh.path
		if searchPathPrefix == "" {
			searchPathPrefix = mountpointPrefix
		}
		// the index only knows the drive of the owner
		query = ReplaceRootID(query, storagespace.FormatResourceID(&provider.ResourceId{
			StorageId: space.GetRoot().GetStorageId(),
			SpaceId:   space.GetRoot().GetSpaceId(),
			OpaqueId:  space.GetRoot().GetSpaceId(),
		}), sh.isMountedAt)

		mountpointRootID = sh.mountpoint
		rootName = space.GetRootInfo().GetPath()
		permissions = space.GetRootInfo().GetPermissionSet()
		remoteItemId = &searchmsg.ResourceID{
			StorageId: space.GetRootInfo().GetId().GetStorageId(),
			SpaceId:   space.GetRootInfo().GetId().GetSpaceId(),
			OpaqueId:  space.GetRootInfo().GetId().GetOpaqueId(),
		}
		s.logger.Debug().Interface("grantSpace", space).Interface("mountpointRootId", mountpointRootID).Msg("searching a grant")
	case _spaceTypePersonal, _spaceTypeProject:
		permissions = space.GetRootInfo().GetPermissionSet()
	}

	expanded := s.queryTemplate.Expand(query, space)
	if scope != nil {
		// the path filter of the engines matches the scope folder as well
		expanded = &ast.Ast{Nodes: []ast.Node{
			&ast.GroupNode{Nodes: expanded.Nodes},
			&ast.OperatorNode{Value: kql.BoolAND},
			&ast.OperatorNode{Value: kql.BoolNOT},
			&ast.StringNode{Key: "id", Value: storagespace.FormatResourceID(scope.root), Exact: true},
		}}
	}

	searchRequest := &IndexQuery{
		Query:              expanded,
		Aggregations:       req.GetAggregations(),
		AggregationFilters: req.GetAggregationFilters(),
		OrderBy:            req.GetOrderBy(),
		Ref: &searchmsg.Reference{
			ResourceId: searchRootID,
			Path:       searchPathPrefix,
		},
		// not GetPageSize(): the getter collapses nil (default) and explicit 0
		PageSize: conversions.ToPointer(engineFetchSize(req.GetFrom(), req.PageSize)),
	}
	start := time.Now()
	res, err = s.engine.Search(ctx, searchRequest)
	duration := time.Since(start)
	if err != nil {
		level := s.logger.Error()
		if _, ok := err.(errtypes.BadRequest); ok {
			level = s.logger.Debug()
		}
		level.Err(err).Str("duration", fmt.Sprint(duration)).Str("space", space.Id.OpaqueId).Msg("failed to search the index")
		return nil, err
	}
	if duration > _slowQueryDuration {
		s.logger.Info().Str("query", req.Query).Str("duration", fmt.Sprint(duration)).Str("space", space.Id.OpaqueId).Int("hits", len(res.Matches)).Msg("slow space search")
	} else {
		s.logger.Debug().Str("query", req.Query).Str("duration", fmt.Sprint(duration)).Str("space", space.Id.OpaqueId).Int("hits", len(res.Matches)).Msg("space search done")
	}

	matches := make([]*searchmsg.Match, 0, len(res.Matches))

	for _, match := range res.Matches {
		if mountpointPrefix != "" {
			match.Entity.Ref.Path = utils.MakeRelativePath(strings.TrimPrefix(match.Entity.Ref.Path, mountpointPrefix))
		}
		if mountpointRootID != nil {
			match.Entity.Ref.ResourceId = mountpointRootID
		}
		match.Entity.ShareRootName = rootName
		match.Entity.RemoteItemId = remoteItemId
		match.Entity.Highlights = SanitizeHighlights(match.Entity.GetHighlights())

		isShared := match.GetEntity().GetRef().GetResourceId().GetSpaceId() == utils.ShareStorageSpaceID
		isMountpoint := isShared && match.GetEntity().GetRef().GetPath() == "."
		isDir := match.GetEntity().GetMimeType() == "httpd/unix-directory"
		match.Entity.Permissions = convertToWebDAVPermissions(isShared, isMountpoint, isDir, permissions)
		// allowedValues is the same effective permission set the WebDAV report's
		// oc:permissions string projects, in libregraph action notation.
		match.Entity.PermissionsActionsAllowedValues = unifiedrole.CS3ResourcePermissionsToLibregraphActions(permissions)

		matches = append(matches, match)
	}

	res.Matches = matches

	return res, nil
}

// IndexSpace (re)indexes all resources of a given space.
func (s *Service) IndexSpace(spaceID *provider.StorageSpaceId, forceRescan bool) error {
	// Indexing a space can take longer than the lifetime of a single auth token,
	// so use an AuthSession that authenticates up front and refreshes the token in
	// the background before it expires. Its Ctx() always returns a valid context.
	session, err := s.newAuthSession()
	if err != nil {
		return err
	}
	defer session.Close()

	rootID, err := storagespace.ParseID(spaceID.OpaqueId)
	if err != nil {
		s.logger.Error().Err(err).Msg("invalid space id")
		return err
	}
	if rootID.StorageId == "" || rootID.SpaceId == "" {
		s.logger.Error().Err(err).Msg("invalid space id")
		return fmt.Errorf("invalid space id")
	}
	rootID.OpaqueId = rootID.SpaceId

	// Collect metrics
	startTime := time.Now()
	success := false
	defer func() {
		if s.metrics == nil {
			return
		}
		status := "success"
		if !success {
			status = "error"
		}
		s.metrics.IndexDuration.WithLabelValues(status).Observe(time.Since(startTime).Seconds())
	}()

	w := walker.NewWalker(s.gatewaySelector)
	unreachable := &unreachableExtractions{}
	batch, err := s.engine.NewBatch(s.batchSize)
	if err != nil {
		return err
	}
	defer func() {
		if err := batch.Push(); err != nil {
			s.logger.Error().Err(err).Msg("failed to end batch")
		}
		logDocCount(s.engine, s.logger)
	}()

	err = w.Walk(session, &rootID, func(wd string, info *provider.ResourceInfo, err error) error {
		if err != nil {
			var notFoundErr errtypes.IsNotFound
			if errors.As(err, &notFoundErr) {
				// The resource disappeared while walking the tree. E.g. the underlying file/directory/space
				// might just have been deleted meanwhile. We can just ignore this error.
				return nil
			}
			s.logger.Error().Err(err).Msg("error walking the tree")
			return err
		}

		if info == nil {
			return nil
		}

		ref := &provider.Reference{
			Path:       utils.MakeRelativePath(filepath.Join(wd, info.Path)),
			ResourceId: &rootID,
		}
		s.logger.Debug().Str("path", ref.Path).Msg("Walking tree")

		if forceRescan {
			s.doUpsertItem(session.Ctx(), ref, batch, unreachable)
			return nil
		}

		// an unchanged folder is still descended into: its mtime only follows its direct
		// children, so files below it that an interrupted run left unindexed would be skipped forever
		if s.isIndexed(session.Ctx(), info) {
			s.logger.Debug().Str("path", ref.Path).Msg("element hasn't changed. Skipping.")
			return nil
		}

		s.doUpsertItem(session.Ctx(), ref, batch, unreachable)

		return nil
	})

	if err != nil {
		return err
	}
	s.indexBundles(session.Ctx(), &rootID, batch)
	err = unreachable.err()
	if err != nil {
		return err
	}
	success = true

	return nil
}

// bundlesFolder must match _bundlesFolder in services/graph/pkg/service/v0/bundles.go.
const bundlesFolder = ".bundles"

// visibleSharesWithoutMountpoint returns the resources of the grant spaces without a mountpoint that the user
// accepted and did not hide. Shared bundles are such spaces, they are left out of the share jail.
func (s *Service) visibleSharesWithoutMountpoint(ctx context.Context, spaces []*provider.StorageSpace, mounted map[string]mountpoints) map[string]bool {
	if !slices.ContainsFunc(spaces, func(space *provider.StorageSpace) bool {
		return space.GetSpaceType() == _spaceTypeGrant && len(mounted[space.GetId().GetOpaqueId()]) == 0
	}) {
		return nil
	}
	gatewayClient, err := s.gatewaySelector.Next()
	if err != nil {
		return nil
	}
	res, err := gatewayClient.ListReceivedShares(ctx, &collaborationv1beta1.ListReceivedSharesRequest{
		Filters: []*collaborationv1beta1.Filter{{
			Type: collaborationv1beta1.Filter_TYPE_STATE,
			Term: &collaborationv1beta1.Filter_State{State: collaborationv1beta1.ShareState_SHARE_STATE_ACCEPTED},
		}},
	})
	if err != nil || res.GetStatus().GetCode() != rpc.Code_CODE_OK {
		s.logger.Error().Err(err).Interface("status", res.GetStatus()).Msg("could not list the received shares")
		return nil
	}
	visible := map[string]bool{}
	for _, rs := range res.GetShares() {
		if !rs.GetHidden() {
			visible[storagespace.FormatResourceID(rs.GetShare().GetResourceId())] = true
		}
	}
	return visible
}

func (s *Service) isBundle(ctx context.Context, id *provider.ResourceId) bool {
	gatewayClient, err := s.gatewaySelector.Next()
	if err != nil {
		return false
	}
	res, err := gatewayClient.Stat(ctx, &provider.StatRequest{
		Ref:                   &provider.Reference{ResourceId: id},
		ArbitraryMetadataKeys: []string{content.BundleNameKey},
	})
	return err == nil && res.GetStatus().GetCode() == rpc.Code_CODE_OK && content.IsBundle(res.GetInfo())
}

// indexBundles indexes the bundles of a space. The walk does not reach them, they live in a hidden container.
func (s *Service) indexBundles(ctx context.Context, rootID *provider.ResourceId, batch BatchOperator) {
	ctx = revactx.ContextSetHiddenAccess(ctx)
	gatewayClient, err := s.gatewaySelector.Next()
	if err != nil {
		s.logger.Error().Err(err).Msg("could not get gateway client")
		return
	}
	res, err := gatewayClient.ListContainer(ctx, &provider.ListContainerRequest{
		Ref:                   &provider.Reference{ResourceId: rootID, Path: "./" + bundlesFolder},
		ArbitraryMetadataKeys: []string{content.BundleNameKey, content.BundleTypeKey, content.BundleChildCountKey},
	})
	if err != nil || res.GetStatus().GetCode() != rpc.Code_CODE_OK {
		return
	}
	for _, info := range res.GetInfos() {
		if content.IsBundle(info) && !s.isBundleIndexed(ctx, info) {
			s.doUpsertItem(ctx, &provider.Reference{ResourceId: info.GetId()}, batch, nil)
		}
	}
}

// isBundleIndexed compares the metadata too: a bundle gets a new mtime before its new metadata is set.
func (s *Service) isBundleIndexed(ctx context.Context, info *provider.ResourceInfo) bool {
	if !s.isIndexed(ctx, info) {
		return false
	}
	r, err := s.engine.Get(ctx, storagespace.FormatResourceID(info.GetId()))
	if err != nil {
		return false
	}
	want := content.Document{}
	content.AddBundle(&want, info)
	return r.Name == want.Name && reflect.DeepEqual(r.Bundle, want.Bundle)
}

// TrashItem marks the item as deleted.
func (s *Service) TrashItem(resourceID *provider.ResourceId) {
	if err := s.engine.Delete(storagespace.FormatResourceID(resourceID)); err != nil {
		s.logger.Info().Err(err).Interface("Id", resourceID).Msg("failed to remove item from index")
	}
}

func (s *Service) PurgeItem(ref *provider.Reference) {
	if ref.Path != "" && ref.Path != "." {
		s.logger.Warn().Str("path", ref.Path).Msg("purging an item with a path is not supported")
		return
	}

	err := s.engine.Purge(storagespace.FormatResourceID(ref.ResourceId), false)
	if err != nil {
		s.logger.Error().Err(err).Interface("Id", ref.ResourceId).Msg("failed to purge item from index")
		return
	}
	s.logger.Info().Interface("Id", ref.ResourceId).Msg("purged item from index")
	logDocCount(s.engine, s.logger)
}

func (s *Service) PurgeSpace(spaceID *provider.StorageSpaceId) error {
	if spaceID == nil {
		return fmt.Errorf("spaceID must not be nil")
	}

	rootID, err := storagespace.ParseID(spaceID.GetOpaqueId())
	if err != nil {
		s.logger.Error().Err(err).Str("space_id", spaceID.GetOpaqueId()).Msg("invalid space id")
		return err
	}
	if rootID.StorageId == "" || rootID.SpaceId == "" {
		return fmt.Errorf("invalid space id %s", spaceID.GetOpaqueId())
	}
	rootID.OpaqueId = rootID.SpaceId

	if err := s.engine.PurgeSpace(storagespace.FormatResourceID(&rootID)); err != nil {
		s.logger.Error().Err(err).Str("space_id", spaceID.GetOpaqueId()).Msg("failed to purge the space from the index")
		return err
	}

	logDocCount(s.engine, s.logger)

	return nil
}

func (s *Service) PurgeDeleted(spaceID *provider.StorageSpaceId) error {
	if spaceID == nil {
		return fmt.Errorf("spaceID must not be nil")
	}

	rootID, err := storagespace.ParseID(spaceID.OpaqueId)
	if err != nil {
		s.logger.Error().Err(err).Msg("invalid space id")
		return err
	}
	if rootID.StorageId == "" || rootID.SpaceId == "" {
		s.logger.Error().Err(err).Msg("invalid space id")
		return fmt.Errorf("invalid space id")
	}
	rootID.OpaqueId = rootID.SpaceId

	if err := s.engine.Purge(storagespace.FormatResourceID(&rootID), true); err != nil {
		s.logger.Error().Err(err).Interface("Id", &rootID).Msg("failed to purge deleted items from index")
		return err
	}

	logDocCount(s.engine, s.logger)

	return nil
}

// OptimizeIndex merges the segments of the index, the documents stay as they are
func (s *Service) OptimizeIndex(ctx context.Context) error {
	return s.engine.Optimize(ctx)
}

// UpdateMetadata rewrites the tags and favorites of an indexed resource without
// extracting its content again, a resource not indexed yet is upserted in full.
func (s *Service) UpdateMetadata(ref *provider.Reference) {
	ctx, err := getAuthContext(s.serviceAccountID, s.gatewaySelector, s.serviceAccountSecret, s.logger)
	if err != nil {
		s.logger.Error().Err(err).Msg("failed to get auth context")
		return
	}

	stat, path := s.resInfo(ctx, ref)
	if stat == nil || path == "" {
		return
	}

	doc, err := s.basic.Extract(ctx, stat.GetInfo())
	if err != nil {
		s.logger.Error().Err(err).Msg("failed to read the resource metadata")
		return
	}

	err = s.engine.Update(ctx, storagespace.FormatResourceID(stat.GetInfo().GetId()), MetadataUpdate{
		Tags:      doc.Tags,
		Favorites: doc.Favorites,
	})
	switch {
	case errors.Is(err, ErrResourceNotFound):
		s.upsertResource(ctx, ref, stat, path, nil, nil)
	case err != nil:
		s.logger.Error().Err(err).Interface("id", stat.GetInfo().GetId()).Msg("failed to update the resource metadata in the index")
	}
}

// SanitizeHighlights keeps the <mark> tags and escapes everything else.
func SanitizeHighlights(highlights string) string {
	var b strings.Builder
	for i, open := range strings.Split(highlights, "<mark>") {
		if i > 0 {
			b.WriteString("<mark>")
		}
		for j, closed := range strings.Split(open, "</mark>") {
			if j > 0 {
				b.WriteString("</mark>")
			}
			b.WriteString(html.EscapeString(html.UnescapeString(closed)))
		}
	}
	return b.String()
}

// IsHidden identifies if a node is hidden or not based on its name & path.
func IsHidden(path string) bool {
	for name := range strings.SplitSeq(filepath.Clean(path), string(filepath.Separator)) {
		if name != "." && name != ".." && strings.HasPrefix(name, ".") {
			return true
		}
	}

	return false
}

// facetToMetadata flattens a libregraph facet (Audio / Image / Location / Photo
// pointer) into the metadata map under the given prefix via the model's ToMap.
// No-op when the facet is nil.
func facetToMetadata[T libregraph.MappedNullable](metadata map[string]string, facet T, prefix string) {
	// Only nilable kinds can be nil; IsNil panics on a value type (some
	// libregraph models satisfy MappedNullable with a value receiver).
	switch v := reflect.ValueOf(facet); v.Kind() {
	case reflect.Ptr, reflect.Map, reflect.Slice, reflect.Interface, reflect.Chan, reflect.Func:
		if v.IsNil() {
			return
		}
	}
	// ToMap never returns a non-nil error.
	m, _ := facet.ToMap()
	for k, v := range m {
		if v == nil {
			continue
		}
		metadata[prefix+k] = valueToString(v)
	}
}

func valueToString(value any) string {
	if value == nil {
		return ""
	}

	switch v := value.(type) {
	case *string:
		return *v
	case *int32:
		return strconv.FormatInt(int64(*v), 10)
	case *int64:
		return strconv.FormatInt(*v, 10)
	case *float32:
		return strconv.FormatFloat(float64(*v), 'f', -1, 32)
	case *float64:
		return strconv.FormatFloat(*v, 'f', -1, 64)
	case *bool:
		return strconv.FormatBool(*v)
	case *time.Time:
		return v.Format(time.RFC3339)
	default:
		return fmt.Sprintf("%v", v)
	}
}

// RestoreItem makes the item available again.
func (s *Service) RestoreItem(ref *provider.Reference) {
	ctx, err := getAuthContext(s.serviceAccountID, s.gatewaySelector, s.serviceAccountSecret, s.logger)
	if err != nil {
		s.logger.Error().Err(err).Msg("failed to get auth context")
		return
	}
	stat, path := s.resInfo(ctx, ref)
	if stat == nil || path == "" {
		return
	}

	if err := s.engine.Restore(storagespace.FormatResourceID(stat.Info.Id)); err != nil {
		s.logger.Error().Err(err).Msg("failed to restore the changed resource in the index")
	}
}

// MoveItem updates the resource location and all of its necessary fields.
func (s *Service) MoveItem(ref *provider.Reference) {
	ctx, err := getAuthContext(s.serviceAccountID, s.gatewaySelector, s.serviceAccountSecret, s.logger)
	if err != nil {
		s.logger.Error().Err(err).Msg("failed to get auth context")
		return
	}
	stat, path := s.resInfo(ctx, ref)
	if stat == nil || path == "" {
		return
	}

	if err := s.engine.Move(storagespace.FormatResourceID(stat.GetInfo().GetId()), storagespace.FormatResourceID(stat.GetInfo().GetParentId()), path); err != nil {
		s.logger.Error().Err(err).Msg("failed to move the changed resource in the index")
	}
}

// doUpsertItem indexes or stores Resource data fields.
func (s *Service) doUpsertItem(ctx context.Context, ref *provider.Reference, batch BatchOperator, unreachable *unreachableExtractions) {
	stat, path := s.resInfo(ctx, ref)
	if stat == nil || path == "" {
		return
	}
	s.upsertResource(ctx, ref, stat, path, batch, unreachable)
}

// upsertResource extracts and indexes the resource stat describes, a space walk
// passes unreachable to retry extractions that could not reach tika or the file
func (s *Service) upsertResource(ctx context.Context, ref *provider.Reference, stat *provider.StatResponse, path string, batch BatchOperator, unreachable *unreachableExtractions) {
	if utils.IsProcessing(stat.GetInfo()) {
		s.logger.Debug().Str("path", path).Msg("resource is still being processed. Skipping.")
		return
	}

	// a failed extraction still yields the name, path and tags, the resource
	// stays findable and a later space walk retries it
	doc, err := s.extract(ctx, stat.GetInfo(), unreachable)
	extractionFailed := err != nil
	if err != nil {
		s.logger.Error().Err(err).Str("path", path).Msg("failed to extract resource content")
	}

	r := Resource{
		ID: storagespace.FormatResourceID(stat.GetInfo().GetId()),
		RootID: storagespace.FormatResourceID(&provider.ResourceId{
			StorageId: stat.GetInfo().GetId().GetStorageId(),
			OpaqueId:  stat.GetInfo().GetId().GetSpaceId(),
			SpaceId:   stat.GetInfo().GetId().GetSpaceId(),
		}),
		Path:     utils.MakeRelativePath(path),
		Type:     uint64(stat.GetInfo().GetType()), //nolint:gosec // proto enum values are never negative
		Document: doc,
	}
	r.Hidden = IsHidden(r.Path)
	if extractionFailed {
		var write bool
		r.ExtractionFailure, write = s.nextExtractionFailure(ctx, r.ID, stat.GetInfo(), path, !isUnreachable(err))
		if !write {
			return
		}
	}

	if parentID := stat.GetInfo().GetParentId(); parentID != nil {
		r.ParentID = storagespace.FormatResourceID(parentID)
	}

	if batch != nil {
		err = batch.Upsert(r.ID, r)
	} else {
		err = s.engine.Upsert(r.ID, r)
	}
	if err != nil {
		s.logger.Error().Err(err).Msg("error adding updating the resource in the index")
	} else {
		logDocCount(s.engine, s.logger)
	}

	// without an extraction the facets are unknown, not gone
	if extractionFailed {
		return
	}

	// determine if metadata needs to be stored in storage as well
	metadata := map[string]string{}
	facetToMetadata(metadata, doc.Audio, facetKeyPrefix+"audio.")
	facetToMetadata(metadata, doc.Image, facetKeyPrefix+"image.")
	facetToMetadata(metadata, doc.Location, facetKeyPrefix+"location.")
	facetToMetadata(metadata, doc.Photo, facetKeyPrefix+"photo.")
	facetToMetadata(metadata, doc.Video, facetKeyPrefix+"video.")
	facetToMetadata(metadata, doc.MotionPhoto, facetKeyPrefix+"motionPhoto.")
	facetToMetadata(metadata, doc.LivePhoto, facetKeyPrefix+"livePhoto.")

	// the facet keys are ours, so the ones this extraction did not produce
	// describe content the resource no longer has
	var stale []string
	for k, stored := range stat.GetInfo().GetArbitraryMetadata().GetMetadata() {
		value, ok := metadata[k]
		switch {
		case ok && value == stored:
			delete(metadata, k)
		case !ok && strings.HasPrefix(k, facetKeyPrefix):
			stale = append(stale, k)
		}
	}
	if len(metadata) == 0 && len(stale) == 0 {
		return
	}

	gatewayClient, err := s.gatewaySelector.Next()
	if err != nil {
		s.logger.Error().Err(err).Msg("could not retrieve client to store metadata")
		return
	}

	if len(metadata) > 0 {
		s.logger.Trace().Str("name", doc.Name).Interface("metadata", metadata).Msg("Storing metadata")

		resp, err := gatewayClient.SetArbitraryMetadata(ctx, &provider.SetArbitraryMetadataRequest{
			Ref: ref,
			ArbitraryMetadata: &provider.ArbitraryMetadata{
				Metadata: metadata,
			},
		})
		if err != nil || resp.GetStatus().GetCode() != rpc.Code_CODE_OK {
			s.logger.Error().Err(err).Int32("status", int32(resp.GetStatus().GetCode())).Msg("error storing metadata")
			return
		}
	}

	if len(stale) > 0 {
		s.logger.Trace().Str("name", doc.Name).Strs("keys", stale).Msg("Removing stale metadata")

		resp, err := gatewayClient.UnsetArbitraryMetadata(ctx, &provider.UnsetArbitraryMetadataRequest{
			Ref:                   ref,
			ArbitraryMetadataKeys: stale,
		})
		if err != nil || resp.GetStatus().GetCode() != rpc.Code_CODE_OK {
			s.logger.Error().Err(err).Int32("status", int32(resp.GetStatus().GetCode())).Msg("error removing stale metadata")
		}
	}
}

// extract runs the content extraction and retries it while tika or the file is
// out of reach, unless unreachable is nil or says tika is down. A resource the
// extractor does not send to tika leaves the count alone, it says nothing about tika.
func (s *Service) extract(ctx context.Context, info *provider.ResourceInfo, unreachable *unreachableExtractions) (content.Document, error) {
	remote, ok := s.extractor.(content.RemoteExtractor)
	if unreachable == nil || (ok && !remote.Remote(info)) {
		return s.extractor.Extract(ctx, info)
	}
	doc, err := s.extractOnce(ctx, info, unreachable.streak > 0)
	for retry := 0; retry < unreachableRetries && !unreachable.down && isUnreachable(err); retry++ {
		select {
		case <-ctx.Done():
			return doc, err
		case <-time.After(unreachableRetryDelay):
		}
		doc, err = s.extractOnce(ctx, info, true)
	}
	if !isUnreachable(err) {
		unreachable.streak, unreachable.down = 0, false
		return doc, err
	}

	unreachable.streak++
	unreachable.files++
	unreachable.last = err
	// tika is the cause if it does not answer either, otherwise the file could not be fetched
	if !unreachable.tikaDown && ok && remote.Probe(ctx) != nil {
		unreachable.tikaDown = true
	}
	if unreachable.streak == unreachableStreakLimit {
		unreachable.down, unreachable.tripped = true, true
		s.logger.Warn().Err(err).Int("files", unreachable.streak).Msg("tika or the files stay out of reach, the remaining files are indexed by name without retries until an extraction succeeds")
	}
	return doc, err
}

// extractOnce runs one extraction. With probe set, after tika could not be
// reached, it first asks tika cheaply whether it answers again and skips the
// extraction if not, a hanging tika would cost the full timeout per file.
func (s *Service) extractOnce(ctx context.Context, info *provider.ResourceInfo, probe bool) (content.Document, error) {
	remote, ok := s.extractor.(content.RemoteExtractor)
	if !probe || !ok {
		return s.extractor.Extract(ctx, info)
	}
	probeErr := remote.Probe(ctx)
	if probeErr == nil {
		return s.extractor.Extract(ctx, info)
	}
	doc, err := s.basic.Extract(ctx, info)
	if err != nil {
		return doc, err
	}
	return doc, probeErr
}

// isIndexed reports whether the index holds a live document for info that is at least as new
func (s *Service) isIndexed(ctx context.Context, info *provider.ResourceInfo) bool {
	r, err := s.engine.Get(ctx, storagespace.FormatResourceID(info.GetId()))
	switch {
	case errors.Is(err, ErrResourceNotFound):
		return false
	case err != nil:
		s.logger.Error().Err(err).Interface("id", info.GetId()).Msg("failed to look up the indexed resource, indexing it again")
		return false
	}
	if r.Deleted || r.Mtime == nil || r.Mtime.Before(utils.TSToTime(info.GetMtime())) {
		return false
	}
	f := r.ExtractionFailure
	return f == nil || f.Count > len(extractionRetryDelays) || (f.RetryAt != nil && time.Now().Before(*f.RetryAt))
}

// nextExtractionFailure counts a failure on top of the ones the indexed entry
// holds for the same version, a new version starts over. A failure to reach tika
// or the file (not counted) says nothing about the file: it leaves a current
// entry alone and is retried by every walk. write is false when the indexed
// entry has to stay as it is.
func (s *Service) nextExtractionFailure(ctx context.Context, id string, info *provider.ResourceInfo, path string, counted bool) (f *ExtractionFailure, write bool) {
	var previous *Resource
	r, err := s.engine.Get(ctx, id)
	switch {
	case errors.Is(err, ErrResourceNotFound):
	case err != nil:
		s.logger.Error().Err(err).Str("id", id).Msg("failed to look up the previous extraction failures")
		if !counted {
			// without knowing the entry, a name-only document could replace extracted content
			return nil, false
		}
	case r.Mtime != nil && !r.Mtime.Before(utils.TSToTime(info.GetMtime())):
		previous = r
	}

	if !counted {
		if previous != nil && !previous.Deleted {
			return nil, false
		}
		return &ExtractionFailure{}, true
	}

	count := 1
	if previous != nil && previous.ExtractionFailure != nil {
		count = previous.ExtractionFailure.Count + 1
	}

	f = &ExtractionFailure{Count: count}
	if count > len(extractionRetryDelays) {
		s.logger.Warn().Str("path", path).Int("failures", count).Msg("giving up on extracting the resource content until it changes, opencloud search index --force-rescan tries again")
		return f, true
	}
	retryAt := time.Now().Add(extractionRetryDelays[count-1])
	f.RetryAt = &retryAt
	return f, true
}

func (s *Service) resInfo(ctx context.Context, ref *provider.Reference) (*provider.StatResponse, string) {
	statRes, err := statResource(ctx, ref, s.gatewaySelector, s.logger)
	if err != nil {
		return nil, ""
	}

	r, err := ResolveReference(ctx, ref, statRes.GetInfo(), s.gatewaySelector)
	if err != nil {
		return nil, ""
	}

	return statRes, r.GetPath()
}

func (s *Service) newAuthSession() (*auth.Session, error) {
	return auth.NewSession(context.Background(), func(ctx context.Context) (context.Context, time.Time, error) {
		newCtx, err := getAuthContext(s.serviceAccountID, s.gatewaySelector, s.serviceAccountSecret, s.logger)
		if err != nil {
			return nil, time.Time{}, err
		}
		expiry, err := tokenExpiry(newCtx)
		if err != nil {
			return nil, time.Time{}, err
		}
		return newCtx, expiry, nil
	})
}

func tokenFromContext(ctx context.Context) string {
	if tkn, ok := revactx.ContextGetToken(ctx); ok && tkn != "" {
		return tkn
	}
	if md, ok := metadata.FromOutgoingContext(ctx); ok {
		if vals := md.Get(revactx.TokenHeader); len(vals) > 0 {
			return vals[0]
		}
	}
	return ""
}

func tokenExpiry(ctx context.Context) (time.Time, error) {
	tkn := tokenFromContext(ctx)
	if tkn == "" {
		return time.Time{}, errors.New("no auth token in context")
	}
	var claims jwt.RegisteredClaims
	if _, _, err := jwt.NewParser().ParseUnverified(tkn, &claims); err != nil {
		return time.Time{}, err
	}
	if claims.ExpiresAt == nil {
		return time.Time{}, errors.New("token has no expiry")
	}
	return claims.ExpiresAt.Time, nil
}

// unreachableExtractions follows the extractions of one space walk that could
// not reach tika or the file. The walk does not stop when tika is down: the
// files are indexed by name, and IndexSpace reports the outage at the end.
type unreachableExtractions struct {
	streak   int
	down     bool
	tripped  bool
	tikaDown bool
	files    int
	last     error
}

// err reports the outage as soon as tika did not answer after a file could not
// be extracted, or once the files stayed out of reach for a streak of files.
// Only a tika outage matches ErrTikaUnreachable, it makes the caller retry the
// space later, a failure to fetch the files is only reported.
func (u *unreachableExtractions) err() error {
	switch {
	case u.tikaDown:
		return fmt.Errorf("%w, %d files indexed by name only: %w", ErrTikaUnreachable, u.files, u.last)
	case u.tripped:
		return fmt.Errorf("the files were out of reach, %d files indexed by name only: %w", u.files, u.last)
	}
	return nil
}

// isUnreachable tells a failure worth retrying from one the next attempt runs
// into as well, a file tika cannot parse or a download the storage refuses
func isUnreachable(err error) bool {
	return errors.Is(err, content.ErrUnreachable)
}
