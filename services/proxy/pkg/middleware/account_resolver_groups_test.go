package middleware

import (
	"context"
	"errors"
	"net/http"
	"testing"

	cs3user "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/pkg/oidc"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/user/backend"
	backendMocks "github.com/opencloud-eu/opencloud/services/proxy/pkg/user/backend/mocks"
	roleMocks "github.com/opencloud-eu/opencloud/services/proxy/pkg/userroles/mocks"
	"github.com/opencloud-eu/reva/v2/pkg/auth/scope"
	revactx "github.com/opencloud-eu/reva/v2/pkg/ctx"
	"github.com/opencloud-eu/reva/v2/pkg/token/manager/jwt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

const testGroupSyncIdP = "https://idx.example.com"

func TestAccountResolverRefreshesGroupMemberships(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after []string
		create        bool
	}{
		{"new user", nil, []string{"readers"}, true},
		{"group added", []string{"users"}, []string{"users", "readers"}, false},
		{"group removed", []string{"readers"}, nil, false},
		{"groups unchanged", []string{"readers"}, []string{"readers"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := &cs3user.User{Id: &cs3user.UserId{OpaqueId: "test-user"}, Groups: tc.before}
			after := &cs3user.User{Id: &cs3user.UserId{OpaqueId: "test-user"}, Groups: tc.after}
			manager, err := jwt.New(map[string]any{"secret": "change-me", "expires": int64(60)})
			require.NoError(t, err)
			ownerScope, err := scope.AddOwnerScope(nil)
			require.NoError(t, err)
			oldToken, err := manager.MintToken(context.Background(), before, ownerScope)
			require.NoError(t, err)
			newToken, err := manager.MintToken(context.Background(), after, ownerScope)
			require.NoError(t, err)

			users := &backendMocks.UserBackend{}
			if tc.create {
				users.On("GetUserByClaims", mock.Anything, "username", "test-subject").Return(nil, "", backend.ErrAccountNotFound).Once()
				users.On("CreateUserFromClaims", mock.Anything, mock.Anything).Return(before, nil).Once()
				users.On("GetUserByClaims", mock.Anything, "userid", "test-user").Return(before, oldToken, nil).Once()
			} else {
				users.On("GetUserByClaims", mock.Anything, "username", "test-subject").Return(before, oldToken, nil).Once()
			}
			users.On("GetUserByClaims", mock.Anything, "username", "test-subject").Return(after, newToken, nil).Once()
			users.On("GetUserByClaims", mock.Anything, "userid", "test-user").Return(after, newToken, nil).Maybe()
			users.On("UpdateUserIfNeeded", mock.Anything, mock.Anything, mock.Anything).Return(nil).Twice()
			users.On("SyncGroupMemberships", mock.Anything, before, mock.Anything).Return(nil).Once()
			roles := &roleMocks.UserRoleAssigner{}
			roles.EXPECT().UpdateUserRoleAssignment(mock.Anything, mock.Anything, mock.Anything).
				RunAndReturn(func(_ context.Context, user *cs3user.User, _ map[string]any) (*cs3user.User, error) {
					return user, nil
				}).Twice()

			calls := 0
			sut := groupSyncResolver(t, users, roles, http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
				calls++
				user, ok := revactx.ContextGetUser(req.Context())
				require.True(t, ok)
				assert.Equal(t, tc.after, user.GetGroups())
				tokenUser, _, err := manager.DismantleToken(req.Context(), req.Header.Get(revactx.TokenHeader))
				require.NoError(t, err)
				assert.Equal(t, tc.after, tokenUser.GetGroups())
				assert.True(t, proto.Equal(user.GetId(), tokenUser.GetId()))
			}))
			for i := 0; i < 2; i++ {
				req, rw := mockRequest(map[string]any{oidc.Iss: testGroupSyncIdP, oidc.Sub: "test-subject"})
				sut.ServeHTTP(rw, req)
				assert.Equal(t, http.StatusOK, rw.Code)
			}
			assert.Equal(t, 2, calls)
			users.AssertExpectations(t)
			roles.AssertExpectations(t)
		})
	}
}

func TestAccountResolverRetriesFailedGroupRefresh(t *testing.T) {
	for _, tc := range []struct {
		name                string
		syncErr, refreshErr error
		status              int
	}{
		{"sync failure", errors.New("sync failed"), nil, http.StatusInternalServerError},
		{"refresh failure", nil, errors.New("refresh failed"), http.StatusInternalServerError},
		{"user removed during sync", nil, backend.ErrAccountNotFound, http.StatusUnauthorized},
		{"user disabled during sync", nil, backend.ErrAccountDisabled, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := &cs3user.User{Id: &cs3user.UserId{OpaqueId: "test-user"}, Groups: []string{"readers"}}
			after := &cs3user.User{Id: &cs3user.UserId{OpaqueId: "test-user"}}
			users := &backendMocks.UserBackend{}
			users.On("GetUserByClaims", mock.Anything, "username", "test-subject").Return(before, "old-test-token", nil).Twice()
			users.On("UpdateUserIfNeeded", mock.Anything, before, mock.Anything).Return(nil).Twice()
			users.On("SyncGroupMemberships", mock.Anything, before, mock.Anything).Return(tc.syncErr).Once()
			if tc.refreshErr != nil {
				users.On("GetUserByClaims", mock.Anything, "userid", "test-user").Return(nil, "", tc.refreshErr).Once()
			}
			users.On("SyncGroupMemberships", mock.Anything, before, mock.Anything).Return(nil).Once()
			users.On("GetUserByClaims", mock.Anything, "userid", "test-user").Return(after, "new-test-token", nil).Once()
			roles := &roleMocks.UserRoleAssigner{}
			roles.EXPECT().UpdateUserRoleAssignment(mock.Anything, mock.Anything, mock.Anything).
				RunAndReturn(func(_ context.Context, user *cs3user.User, _ map[string]any) (*cs3user.User, error) {
					return user, nil
				}).Maybe()

			calls := 0
			sut := groupSyncResolver(t, users, roles, http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
				calls++
				user, ok := revactx.ContextGetUser(req.Context())
				require.True(t, ok)
				assert.Empty(t, user.GetGroups())
				assert.Equal(t, "new-test-token", req.Header.Get(revactx.TokenHeader))
			}))
			req, rw := mockRequest(map[string]any{oidc.Iss: testGroupSyncIdP, oidc.Sub: "test-subject"})
			sut.ServeHTTP(rw, req)
			assert.Equal(t, tc.status, rw.Code)
			assert.Empty(t, req.Header.Get(revactx.TokenHeader))
			assert.Zero(t, calls)
			assert.False(t, sut.lastGroupSyncCache.Has("test-user"))
			roles.AssertNotCalled(t, "UpdateUserRoleAssignment", mock.Anything, mock.Anything, mock.Anything)

			req, rw = mockRequest(map[string]any{oidc.Iss: testGroupSyncIdP, oidc.Sub: "test-subject"})
			sut.ServeHTTP(rw, req)
			assert.Equal(t, http.StatusOK, rw.Code)
			assert.Equal(t, 1, calls)
			assert.True(t, sut.lastGroupSyncCache.Has("test-user"))
			users.AssertExpectations(t)
			roles.AssertNumberOfCalls(t, "UpdateUserRoleAssignment", 1)
		})
	}
}

func groupSyncResolver(t *testing.T, users backend.UserBackend, roles *roleMocks.UserRoleAssigner, next http.Handler) *accountResolver {
	t.Helper()
	sut := AccountResolver(Logger(log.NewLogger()), UserProvider(users), UserRoleAssigner(roles),
		UserOIDCClaim(oidc.Sub), UserCS3Claim("username"), AutoprovisionAccounts(true))(next).(*accountResolver)
	t.Cleanup(sut.lastGroupSyncCache.Stop)
	return sut
}
