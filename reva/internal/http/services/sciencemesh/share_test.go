// Copyright 2026 Michael Bortlik <michael@bortlik.io>
// SPDX-License-Identifier: Apache-2.0

package sciencemesh

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	providerpb "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	memr "github.com/go-micro/plugins/v4/registry/memory"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mreg "go-micro.dev/v4/registry"
	"google.golang.org/grpc"

	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
)

// TestCreateShareFollowsGatewayToNewAddress moves the gateway to another address after the shares
// handler was built, as a replaced gateway pod does, and checks that create-share calls the
// gateway at the new address. The gateway at the old address answers with an error, the one at
// the new address with "not found" for the source path, so the status code shows which of them
// the handler asked: 404 from the new one, 500 from the old one.
func TestCreateShareFollowsGatewayToNewAddress(t *testing.T) {
	// The addresses are reserved for documentation (TEST-NET-1, RFC 5737); no request leaves the
	// test, because the selector below hands out mocks instead of real gRPC clients.
	const (
		gatewaySVC = "sciencemesh-shares-test-gateway"
		oldAddr    = "192.0.2.1:9142"
		newAddr    = "192.0.2.2:9142"
	)
	ctx := context.Background()

	// setup: a private in-memory registry with the gateway at oldAddr
	reg := memr.NewRegistry()
	node := func(addr string) *mreg.Service {
		return &mreg.Service{Name: gatewaySVC, Nodes: []*mreg.Node{{Id: addr, Address: addr}}}
	}
	require.NoError(t, reg.Register(node(oldAddr)))

	// setup: one mock gateway per address
	oldGateway := &cs3mocks.GatewayAPIClient{}
	oldGateway.On("Stat", mock.Anything, mock.Anything).
		Return(nil, errors.New("gateway is gone"))
	newGateway := &cs3mocks.GatewayAPIClient{}
	newGateway.On("Stat", mock.Anything, mock.Anything).
		Return(&providerpb.StatResponse{Status: status.NewNotFound(ctx, "no such file")}, nil)
	gateways := map[string]gateway.GatewayAPIClient{oldAddr: oldGateway, newAddr: newGateway}

	// setup: selectors are cached globally by name. Drop a cached one, then create the selector
	// that pool.GatewaySelector will return to the handler: it looks the gateway up in the private
	// registry and hands out the mock for the address it resolved.
	pool.RemoveSelector("GatewaySelector" + gatewaySVC)
	t.Cleanup(func() { pool.RemoveSelector("GatewaySelector" + gatewaySVC) })
	pool.GetSelector("GatewaySelector", gatewaySVC, func(cc grpc.ClientConnInterface) gateway.GatewayAPIClient {
		return gateways[cc.(*grpc.ClientConn).Target()]
	}, pool.WithRegistry(reg))

	// setup: build the handler while the gateway is still at oldAddr
	h := new(sharesHandler)
	require.NoError(t, h.init(&config{GatewaySvc: gatewaySVC}))

	// setup: the gateway restarts on another address after the handler was built
	require.NoError(t, reg.Deregister(node(oldAddr)))
	require.NoError(t, reg.Register(node(newAddr)))

	// run: a valid create-share request; the handler asks the gateway to stat the source path first
	body := `{"sourcePath":"/some/file","targetPath":"/","role":"viewer","recipientUsername":"einstein","recipientHost":"cloud.example"}`
	req := httptest.NewRequest(http.MethodPost, "/create-share", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.CreateShare(rec, req)

	// check: the request reached the gateway at the new address and never the old one
	require.Equal(t, http.StatusNotFound, rec.Code,
		"expected 404 from the gateway at the new address, got %d (500: the handler still called the old address)", rec.Code)
	newGateway.AssertExpectations(t)
	oldGateway.AssertNotCalled(t, "Stat", mock.Anything, mock.Anything)
}
