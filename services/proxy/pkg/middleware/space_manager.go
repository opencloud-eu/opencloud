package middleware

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	collaboration "github.com/cs3org/go-cs3apis/cs3/sharing/collaboration/v1beta1"
	storageprovider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	types "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/jellydator/ttlcache/v3"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/pkg/oidc"
	"github.com/opencloud-eu/opencloud/reva/pkg/conversions"
	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/claimsmapper"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
	"golang.org/x/sync/singleflight"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

const spaceReconciliationTTL = 5 * time.Minute

// SpaceManager return a middleware that manages space memberships
func SpaceManager(cfg config.ClaimSpaceManagement, opts ...Option) (func(next http.Handler) http.Handler, error) {
	options := newOptions(opts...)
	logger := options.Logger

	var cm claimsmapper.ClaimsMapper
	var reconciled *ttlcache.Cache[string, string]
	if cfg.Enabled {
		var err error
		if cm, err = claimsmapper.NewClaimsMapper(cfg.Regexp, cfg.Mapping); err != nil {
			return nil, err
		}
		reconciled = ttlcache.New(
			ttlcache.WithTTL[string, string](spaceReconciliationTTL),
			ttlcache.WithDisableTouchOnHit[string, string](),
		)
		go reconciled.Start()
	}

	return func(next http.Handler) http.Handler {
		return &claimSpaceManager{
			next:                 next,
			logger:               logger,
			gws:                  options.RevaGatewaySelector,
			mapper:               cm,
			serviceAccountID:     options.ServiceAccount.ServiceAccountID,
			serviceAccountSecret: options.ServiceAccount.ServiceAccountSecret,
			claimName:            cfg.Claim,
			enabled:              cfg.Enabled,
			reconciled:           reconciled,
		}
	}, nil
}

type claimSpaceManager struct {
	next                 http.Handler
	logger               log.Logger
	gws                  pool.Selectable[gateway.GatewayAPIClient]
	mapper               claimsmapper.ClaimsMapper
	serviceAccountID     string
	serviceAccountSecret string
	claimName            string
	enabled              bool
	reconciled           *ttlcache.Cache[string, string]
	inflight             singleflight.Group
}

func (csm *claimSpaceManager) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	defer csm.next.ServeHTTP(w, req)

	if !csm.enabled || authenticatedByBasicAuth(req.Context()) {
		return
	}

	userid, spaceAssignments := csm.evaluateContext(req.Context())
	if userid == "" {
		// no user in context, we omit this request
		return
	}
	if spaceAssignments == nil {
		// no OIDC claims available (e.g. signed URL auth), skip reconciliation
		return
	}

	state := assignmentsState(spaceAssignments)
	if csm.isReconciled(userid, state) {
		return
	}

	//nolint:dogsled // the outcome is kept in the cache
	_, _, _ = csm.inflight.Do(userid+"\x00"+state, func() (any, error) {
		if csm.isReconciled(userid, state) {
			return struct{}{}, nil
		}
		// logged here and not while reading the claim, so that the cache limits it
		if value, err := oidc.SearchClaim(csm.claimName, oidc.FromContext(req.Context())); err == nil && value == nil {
			csm.logger.Warn().Str("claimname", csm.claimName).Str("userid", userid).Msg("configured claim is missing, removing the user from all project spaces")
		}
		if csm.reconcile(userid, spaceAssignments) {
			csm.reconciled.Set(userid, state, ttlcache.DefaultTTL)
		}
		return struct{}{}, nil
	})
}

func (csm *claimSpaceManager) isReconciled(userid, state string) bool {
	item := csm.reconciled.Get(userid)
	return item != nil && item.Value() == state
}

func assignmentsState(assignments map[string]string) string {
	entries := make([]string, 0, len(assignments))
	for spaceID, role := range assignments {
		entries = append(entries, spaceID+"="+role)
	}
	slices.Sort(entries)
	return strings.Join(entries, "\n")
}

func (csm *claimSpaceManager) reconcile(userid string, spaceAssignments map[string]string) bool {
	ctx, gwc, err := csm.getCtx()
	if err != nil {
		csm.logger.Error().Err(err).Msg("could not get service user context")
		return false
	}

	// get all project spaces
	res, err := gwc.ListStorageSpaces(ctx, listStorageSpaceRequest())
	if err != nil {
		csm.logger.Error().Err(err).Msg("error doing grpc request")
		return false
	}
	if res.GetStatus().GetCode() != rpc.Code_CODE_OK {
		csm.logger.Error().Str("message", res.GetStatus().GetMessage()).Msg("unexpected status code doing listspaces request")
		return false
	}

	ok := true

	for _, s := range res.GetStorageSpaces() {
		hasAccess, actualPerms, err := getSpaceMemberStatus(s, userid)
		if err != nil {
			csm.logger.Error().Err(err).Msg("error extracting space member")
			ok = false
			continue
		}

		desiredRole := conversions.RoleFromName(spaceAssignments[s.GetRoot().GetOpaqueId()])
		shouldHaveAccess := desiredRole.Name != conversions.RoleUnknown

		switch {
		case shouldHaveAccess && !hasAccess:
			// add user to space
			res, err := gwc.CreateShare(ctx, createShareRequest(userid, s, desiredRole.CS3ResourcePermissions()))
			if err != nil {
				csm.logger.Error().Err(err).Msg("error adding space member")
				ok = false
				continue
			}
			if res.GetStatus().GetCode() != rpc.Code_CODE_OK {
				csm.logger.Error().Str("message", res.GetStatus().GetMessage()).Msg("unexpected status code doing createshare request")
				ok = false
				continue
			}

		case !shouldHaveAccess && hasAccess:
			// remove user from space
			res, err := gwc.RemoveShare(ctx, removeShareRequest(userid, s))
			if err != nil {
				csm.logger.Error().Err(err).Msg("error removing space member")
				ok = false
				continue
			}
			if res.GetStatus().GetCode() != rpc.Code_CODE_OK {
				csm.logger.Error().Str("message", res.GetStatus().GetMessage()).Msg("unexpected status code doing removeshare request")
				ok = false
				continue
			}

		case shouldHaveAccess && hasAccess && !permissionsEqual(actualPerms, desiredRole.CS3ResourcePermissions()):
			// update user permissions
			res, err := gwc.UpdateShare(ctx, updateShareRequest(userid, s, desiredRole.CS3ResourcePermissions()))
			if err != nil {
				csm.logger.Error().Err(err).Msg("error updating space member")
				ok = false
				continue
			}
			if res.GetStatus().GetCode() != rpc.Code_CODE_OK {
				csm.logger.Error().Str("message", res.GetStatus().GetMessage()).Msg("unexpected status code doing updateshare request")
				ok = false
				continue
			}
		}
	}
	return ok
}

// returns the service user context and the gateway client
func (csm *claimSpaceManager) getCtx() (context.Context, gateway.GatewayAPIClient, error) {
	gwc, err := csm.gws.Next()
	if err != nil {
		csm.logger.Error().Err(err).Msg("could not get gateway client")
		return nil, nil, err
	}
	ctx, err := utils.GetServiceUserContextWithContext(context.Background(), gwc, csm.serviceAccountID, csm.serviceAccountSecret)
	return ctx, gwc, err
}

// returns the userid and the space assignments from the context
func (csm *claimSpaceManager) evaluateContext(ctx context.Context) (string, map[string]string) {
	u, _ := revactx.ContextGetUser(ctx)
	return u.GetId().GetOpaqueId(), csm.getSpaceAssignments(ctx)
}

// returns a map[spaceID]role or nil if no OIDC claims are available in the context
func (csm *claimSpaceManager) getSpaceAssignments(ctx context.Context) map[string]string {
	claims := oidc.FromContext(ctx)
	if claims == nil {
		// No OIDC claims in context (e.g. signed URL auth). Skip reconciliation
		// to avoid removing the user from all spaces.
		return nil
	}

	claim, err := oidc.SearchClaim(csm.claimName, claims)
	if err != nil {
		csm.logger.Error().Err(err).Str("claimname", csm.claimName).Msg("could not evaluate the configured claim, skipping reconciliation")
		return nil
	}

	var values []any
	switch v := claim.(type) {
	case nil:
		// the claim is the source of truth: without it the user has no assignments
	case []any:
		values = v
	case string:
		values = []any{v}
	default:
		csm.logger.Error().Str("claimname", csm.claimName).Str("type", fmt.Sprintf("%T", v)).Msg("configured claim is neither an array nor a string, skipping reconciliation")
		return nil
	}

	assignments := make(map[string]string)
	for _, ent := range values {
		e, ok := ent.(string)
		if !ok {
			csm.logger.Error().Interface("assignment", ent).Msg("assignment is not a string")
			continue
		}

		match, spaceid, role := csm.mapper.Exec(e)
		if !match {
			continue
		}
		assignments[spaceid] = chooseRole(role, assignments[spaceid])
	}

	return assignments
}

// chooseRole returns the role that grants more permissions. The name decides between roles that grant
// equally many, so the result doesn't depend on the order of the values in the claim.
func chooseRole(roleA, roleB string) string {
	a, b := countPermissions(roleA), countPermissions(roleB)
	if a > b || (a == b && roleA > roleB) {
		return roleA
	}
	return roleB
}

func countPermissions(role string) int {
	n := 0
	// Range only visits fields that are set, so it counts the granted permissions
	conversions.RoleFromName(role).CS3ResourcePermissions().ProtoReflect().Range(func(protoreflect.FieldDescriptor, protoreflect.Value) bool {
		n++
		return true
	})
	return n
}

func getSpaceMemberStatus(space *storageprovider.StorageSpace, userid string) (bool, *storageprovider.ResourcePermissions, error) {
	var permissionsMap map[string]*storageprovider.ResourcePermissions
	if err := utils.ReadJSONFromOpaque(space.GetOpaque(), "grants", &permissionsMap); err != nil {
		return false, nil, err
	}

	for id, perm := range permissionsMap {
		if id == userid {
			return true, perm, nil
		}
	}
	return false, nil, nil
}

func permissionsEqual(p1, p2 *storageprovider.ResourcePermissions) bool {
	if !conversions.SufficientCS3Permissions(p1, p2) {
		return false
	}
	if !conversions.SufficientCS3Permissions(p2, p1) {
		return false
	}
	return true
}

func listStorageSpaceRequest() *storageprovider.ListStorageSpacesRequest {
	return &storageprovider.ListStorageSpacesRequest{
		Opaque: utils.AppendPlainToOpaque(nil, "unrestricted", "true"),
		Filters: []*storageprovider.ListStorageSpacesRequest_Filter{
			{
				Type: storageprovider.ListStorageSpacesRequest_Filter_TYPE_SPACE_TYPE,
				Term: &storageprovider.ListStorageSpacesRequest_Filter_SpaceType{
					SpaceType: "project",
				},
			},
		},
	}
}

func createShareRequest(userid string, space *storageprovider.StorageSpace, perms *storageprovider.ResourcePermissions) *collaboration.CreateShareRequest {
	return &collaboration.CreateShareRequest{
		ResourceInfo: space.GetRootInfo(),
		Grant: &collaboration.ShareGrant{
			Grantee: &storageprovider.Grantee{
				Type: storageprovider.GranteeType_GRANTEE_TYPE_USER,
				Id: &storageprovider.Grantee_UserId{UserId: &userpb.UserId{
					OpaqueId: userid,
				}},
			},
			Permissions: &collaboration.SharePermissions{
				Permissions: perms,
			},
		},
	}
}

func removeShareRequest(userid string, space *storageprovider.StorageSpace) *collaboration.RemoveShareRequest {
	return &collaboration.RemoveShareRequest{
		Ref: &collaboration.ShareReference{
			Spec: &collaboration.ShareReference_Key{
				Key: &collaboration.ShareKey{
					ResourceId: space.GetRoot(),
					Grantee:    buildGrantee(userid)},
			},
		},
	}
}

func updateShareRequest(userid string, s *storageprovider.StorageSpace, perms *storageprovider.ResourcePermissions) *collaboration.UpdateShareRequest {
	o := &types.Opaque{
		Map: map[string]*types.OpaqueEntry{
			"spacegrant": {},
		},
	}
	o = utils.AppendPlainToOpaque(o, "spacetype", "project")
	return &collaboration.UpdateShareRequest{
		Share: &collaboration.Share{
			ResourceId:  s.GetRoot(),
			Grantee:     buildGrantee(userid),
			Permissions: &collaboration.SharePermissions{Permissions: perms},
		},
		UpdateMask: &fieldmaskpb.FieldMask{
			Paths: []string{"permissions"},
		},
		Opaque: o,
	}

}

func buildGrantee(userid string) *storageprovider.Grantee {
	return &storageprovider.Grantee{
		Type: storageprovider.GranteeType_GRANTEE_TYPE_USER,
		Id: &storageprovider.Grantee_UserId{
			UserId: &userpb.UserId{
				OpaqueId: userid,
			},
		},
	}
}
