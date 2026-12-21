package service

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	user "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/jellydator/ttlcache/v2"
	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/token"
	"github.com/opencloud-eu/opencloud/reva/pkg/token/manager/jwt"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	merrors "go-micro.dev/v4/errors"
	"go-micro.dev/v4/metadata"
	"golang.org/x/sync/errgroup"
	grpcmetadata "google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/opencloud-eu/opencloud/pkg/log"
	searchsvc "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/services/search/v0"
	"github.com/opencloud-eu/opencloud/services/search/pkg/config"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

// _spaceStateTrashed is the value the storage provider sets in the space's
// opaque "trashed" field when the space is disabled.
const _spaceStateTrashed = "trashed"

// NewHandler returns a service implementation for Service.
func NewHandler(opts ...Option) (searchsvc.SearchProviderHandler, error) {
	options := newOptions(opts...)
	cfg := options.Config
	if options.GatewaySelector == nil {
		return nil, errors.New("no GatewaySelector provided")
	}
	if options.Searcher == nil {
		return nil, errors.New("no Searcher provided")
	}

	cache := ttlcache.NewCache()
	if err := cache.SetTTL(time.Second); err != nil {
		return nil, err
	}
	cache.SkipTTLExtensionOnHit(true)

	tokenManager, err := jwt.New(map[string]any{
		"secret":  options.JWTSecret,
		"expires": int64(24 * 60 * 60),
	})
	if err != nil {
		return nil, err
	}

	return &Service{
		id:            cfg.GRPC.Namespace + "." + cfg.Service.Name,
		log:           &options.Logger,
		searcher:      options.Searcher,
		skippedSpaces: options.SkippedSpaces,
		cache:         cache,
		tokenManager:  tokenManager,
		gws:           options.GatewaySelector,
		cfg:           cfg,
	}, nil
}

// Service implements the searchServiceHandler interface
type Service struct {
	id            string
	log           *log.Logger
	searcher      search.Searcher
	skippedSpaces *search.SkippedSpaces
	cache         *ttlcache.Cache
	tokenManager  token.Manager
	gws           *pool.Selector[gateway.GatewayAPIClient]
	cfg           *config.Config
}

// Search handles the search
func (s Service) Search(ctx context.Context, in *searchsvc.SearchRequest, out *searchsvc.SearchResponse) error {
	// Get token from the context (go-micro) and make it known to the reva client too (grpc)
	t, ok := metadata.Get(ctx, revactx.TokenHeader)
	if !ok {
		s.log.Error().Msg("Could not get token from context")
		return errors.New("could not get token from context")
	}
	ctx = grpcmetadata.AppendToOutgoingContext(ctx, revactx.TokenHeader, t)

	// unpack user
	u, _, err := s.tokenManager.DismantleToken(ctx, t)
	if err != nil {
		return err
	}
	ctx = revactx.ContextSetUser(ctx, u)

	key := cacheKey(in, u)
	res, ok := s.FromCache(key)
	if !ok {
		var err error
		res, err = s.searcher.Search(ctx, in)
		if err != nil {
			switch err.(type) {
			case errtypes.BadRequest:
				return merrors.BadRequest(s.id, "%s", err.Error())
			default:
				return merrors.InternalServerError(s.id, "%s", err.Error())
			}
		}

		s.Cache(key, res)
	}

	out.Matches = res.Matches
	out.TotalMatches = res.TotalMatches
	out.NextPageToken = res.NextPageToken
	out.Aggregations = res.Aggregations
	return nil
}

// IndexSpace (re)indexes all resources of a given space. Progress information is
// streamed back to the caller after every space that has been indexed.
func (s Service) IndexSpace(_ context.Context, in *searchsvc.IndexSpaceRequest, stream searchsvc.SearchProvider_IndexSpaceStream) error {
	// Use the stream's context so that indexing stops when the client cancels
	// the request or disconnects.
	ctx := stream.Context()

	if in.GetSpaceId() != "" {
		err := s.searcher.IndexSpace(&provider.StorageSpaceId{OpaqueId: in.GetSpaceId()}, in.GetForceReindex())
		resp := &searchsvc.IndexSpaceResponse{
			SpaceId:       in.GetSpaceId(),
			IndexedSpaces: 1,
			TotalSpaces:   1,
			Status:        searchsvc.IndexSpaceResponse_STATUS_SUCCESS,
		}
		if err != nil {
			resp.Error = err.Error()
			resp.Status = searchsvc.IndexSpaceResponse_STATUS_ERROR
		}
		if sendErr := stream.Send(resp); sendErr != nil {
			return sendErr
		}
		return err
	}

	// index all spaces instead
	gwc, err := s.gws.Next()
	if err != nil {
		return err
	}

	ctx, err = utils.GetServiceUserContextWithContext(ctx, gwc, s.cfg.ServiceAccount.ServiceAccountID, s.cfg.ServiceAccount.ServiceAccountSecret)
	if err != nil {
		return err
	}

	resp, err := gwc.ListStorageSpaces(ctx, &provider.ListStorageSpacesRequest{})
	if err != nil {
		return err
	}

	if resp.GetStatus().GetCode() != rpc.Code_CODE_OK {
		return errors.New(resp.GetStatus().GetMessage())
	}

	spaces := resp.GetStorageSpaces()
	totalSpaces := int64(len(spaces))

	// Index all spaces concurrently, limited to a configurable number of spaces
	// being reindexed at the same time. The errgroup context is cancelled as
	// soon as the client goes away or a stream send fails, so the remaining
	// goroutines stop indexing early.
	concurrency := max(s.cfg.ReindexMaxConcurrency, 1)
	concurrency = min(concurrency, int(in.GetConcurrency()))

	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(concurrency)

	// Serialize progress updates on the stream, as gRPC streams must not be
	// written to from multiple goroutines concurrently.
	var (
		mu           sync.Mutex
		indexedCount int64
	)

	for _, space := range spaces {
		// Stop early if the client cancelled the request.
		if err := ctx.Err(); err != nil {
			return err
		}
		g.Go(func() error {
			s.log.Info().Str("space_id", space.GetId().GetOpaqueId()).Msg("indexing space")
			t := time.Now()

			var indexErr error
			status := searchsvc.IndexSpaceResponse_STATUS_SUCCESS
			if utils.ReadPlainFromOpaque(space.GetOpaque(), "trashed") == _spaceStateTrashed {
				status = searchsvc.IndexSpaceResponse_STATUS_SKIPPED
				// The space is disabled and cannot be indexed right now. Remember it
				// so it gets reindexed once it is enabled again (see the SpaceEnabled
				// event handler in the event service).
				s.log.Info().Str("space_id", space.GetId().GetOpaqueId()).Msg("space is disabled, skipping and marking it for reindexing")
				if markErr := s.skippedSpaces.Mark(space.GetId(), in.GetForceReindex()); markErr != nil {
					s.log.Error().Err(markErr).Str("space_id", space.GetId().GetOpaqueId()).Msg("failed to mark disabled space for reindexing")
				}
			} else {
				indexErr = s.searcher.IndexSpace(space.GetId(), in.GetForceReindex())
				if indexErr != nil {
					s.log.Error().Err(indexErr).Str("space_id", space.GetId().GetOpaqueId()).Msg("failed to index space")
				} else {
					s.log.Info().Str("space_id", space.GetId().GetOpaqueId()).Msg("finished indexing space")
				}
			}

			mu.Lock()
			defer mu.Unlock()

			// Don't try to send progress on an already cancelled stream.
			if err := ctx.Err(); err != nil {
				return err
			}

			indexedCount++
			progress := &searchsvc.IndexSpaceResponse{
				SpaceId:       space.GetId().GetOpaqueId(),
				IndexedSpaces: indexedCount,
				TotalSpaces:   totalSpaces,
				SpaceDuration: durationpb.New(time.Since(t)),
				Status:        status,
			}
			if indexErr != nil {
				progress.Error = indexErr.Error()
				progress.Status = searchsvc.IndexSpaceResponse_STATUS_ERROR
			}
			return stream.Send(progress)
		})
	}

	return g.Wait()
}

// OptimizeIndex merges the segments of the index and answers once that is done
func (s Service) OptimizeIndex(ctx context.Context, _ *searchsvc.OptimizeIndexRequest, out *searchsvc.OptimizeIndexResponse) error {
	t := time.Now()
	err := s.searcher.OptimizeIndex(ctx)
	switch {
	case errors.Is(err, context.Canceled):
		// the client hung up, nobody waits for the answer
		return err
	case errors.Is(err, search.ErrOptimizeUnsupported):
		// the wrapped error names the go type of the index, which stays in the log
		s.log.Info().Err(err).Msg("refused to optimize the index")
		return merrors.New(s.id, search.ErrOptimizeUnsupported.Error(), http.StatusNotImplemented)
	case errors.Is(err, search.ErrOptimizeInProgress):
		return merrors.New(s.id, err.Error(), http.StatusPreconditionFailed)
	case err != nil:
		s.log.Error().Err(err).Msg("failed to optimize the index")
		return merrors.InternalServerError(s.id, "failed to optimize the index")
	}
	out.Duration = durationpb.New(time.Since(t))
	return nil
}

// FromCache pulls a search result from cache
func (s Service) FromCache(key string) (*searchsvc.SearchResponse, bool) {
	v, err := s.cache.Get(key)
	if err != nil {
		return nil, false
	}

	sr, ok := v.(*searchsvc.SearchResponse)
	return sr, ok
}

// Cache caches the search result
func (s Service) Cache(key string, res *searchsvc.SearchResponse) {
	// lets ignore the error
	_ = s.cache.Set(key, res)
}

// cacheKey is the request as the searcher sees it, per user. An absent page
// size is the default, both share an entry.
func cacheKey(req *searchsvc.SearchRequest, user *user.User) string {
	keyed := proto.Clone(req).(*searchsvc.SearchRequest)
	keyed.PageSize = proto.Int32(search.PageSizeOrDefault(req.PageSize))
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(keyed)
	return user.GetId().GetOpaqueId() + "|" + string(b)
}
