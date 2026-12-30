package backend

import (
	"context"
	"errors"
	"testing"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	cs3 "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc"
)

func TestSyncGroupMemberships(t *testing.T) {
	errAuthenticate := errors.New("gateway reached")

	tests := []struct {
		name          string
		claimName     string
		claims        map[string]any
		expectSyncing bool
	}{
		{name: "claim name not configured", claimName: "", claims: map[string]any{"groups": []any{"admins"}}},
		{name: "claim absent", claimName: "groups", claims: map[string]any{"sub": "alice"}, expectSyncing: true},
		{name: "claim empty", claimName: "groups", claims: map[string]any{"groups": []any{}}, expectSyncing: true},
		{name: "claim with groups", claimName: "groups", claims: map[string]any{"groups": []any{"admins"}}, expectSyncing: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gatewayClient := cs3mocks.NewGatewayAPIClient(t)
			if tt.expectSyncing {
				// the sync starts by fetching a service user token, failing it ends the sync before any membership change
				gatewayClient.On("Authenticate", mock.Anything, mock.Anything).Return(nil, errAuthenticate).Once()
			}

			pool.RemoveSelector("GatewaySelector" + "eu.opencloud.api.gateway")
			b := NewCS3UserBackend(
				WithLogger(log.NopLogger()),
				WithRevaGatewaySelector(pool.GetSelector[gateway.GatewayAPIClient](
					"GatewaySelector",
					"eu.opencloud.api.gateway",
					func(cc grpc.ClientConnInterface) gateway.GatewayAPIClient {
						return gatewayClient
					},
				)),
				WithAutoProvisionClaims(config.AutoProvisionClaims{Groups: tt.claimName}),
			)

			err := b.SyncGroupMemberships(context.Background(), &cs3.User{Id: &cs3.UserId{OpaqueId: "alice-id"}}, tt.claims)
			switch {
			case tt.expectSyncing && !errors.Is(err, errAuthenticate):
				t.Fatalf("expected the sync to reach the gateway, got %v", err)
			case !tt.expectSyncing && err != nil:
				t.Fatalf("expected the sync to be skipped, got %v", err)
			}
		})
	}
}
