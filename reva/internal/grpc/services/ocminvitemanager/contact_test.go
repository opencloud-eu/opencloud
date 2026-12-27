// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocminvitemanager

import (
	"cmp"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	invitepb "github.com/cs3org/go-cs3apis/cs3/ocm/invite/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	microevents "go-micro.dev/v4/events"
	"google.golang.org/grpc"

	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/invite/repository/json"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
)

type recordingStream struct {
	events.Stream
	mu        sync.Mutex
	published []any
}

func (s *recordingStream) Publish(_ string, ev any, _ ...microevents.PublishOption) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.published = append(s.published, ev)
	return nil
}

func TestConcurrentDeleteAcceptedUser(t *testing.T) {
	repo, err := json.New(map[string]any{"file": filepath.Join(t.TempDir(), "invites.json")})
	require.NoError(t, err)
	remote := &userpb.UserId{OpaqueId: "marie", Idp: "peer.example"}
	require.NoError(t, repo.AddRemoteUser(t.Context(), &userpb.UserId{OpaqueId: "alice"}, &userpb.User{Id: remote}))
	ctx := ctxpkg.ContextSetUser(t.Context(), &userpb.User{Id: &userpb.UserId{Type: userpb.UserType_USER_TYPE_SERVICE}})
	req := &invitepb.DeleteAcceptedUserRequest{RemoteUserId: remote, Opaque: utils.AppendPlainToOpaque(nil, "target", "alice")}

	bus := &recordingStream{}
	s := &service{repo: repo, eventStream: bus}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			<-start
			res, err := s.DeleteAcceptedUser(ctx, req)
			assert.NoError(t, err)
			assert.Equal(t, rpc.Code_CODE_OK, res.GetStatus().GetCode())
		})
	}
	close(start)
	wg.Wait()
	require.Len(t, bus.published, 1)
}

func TestDeleteAcceptedUser(t *testing.T) {
	const ok, denied = rpc.Code_CODE_OK, rpc.Code_CODE_PERMISSION_DENIED
	alice := &userpb.UserId{OpaqueId: "alice", Idp: "https://here.example", Type: userpb.UserType_USER_TYPE_PRIMARY}
	aliceWithDomain := &userpb.UserId{OpaqueId: "alice", Idp: "here.example", Type: userpb.UserType_USER_TYPE_PRIMARY}
	account := &userpb.UserId{OpaqueId: "service", Type: userpb.UserType_USER_TYPE_SERVICE}
	bare := &userpb.UserId{OpaqueId: "marie", Idp: "Peer.example"}
	long := &userpb.UserId{OpaqueId: "marie@https://peer.example", Idp: "Peer.example"}
	other := &userpb.UserId{OpaqueId: "marie", Idp: "other.example"}
	bob := &userpb.UserId{OpaqueId: "bob", Idp: "Peer.example:9443"}
	contacts := []*userpb.UserId{long, bare, other, bob, {OpaqueId: "bob@peer.example:9443", Idp: bob.Idp}}

	for name, tc := range map[string]struct {
		caller      *userpb.UserId
		remote, idp string
		target      string // set if the other server asks for it
		local       *userpb.UserId
		answer      rpc.Code // to the lookup of the local user, OK if not set
		lookupErr   error
		want        rpc.Code
		removed     *userpb.UserId
	}{
		"own contact":                       {caller: alice, remote: "marie", idp: "peer.example", want: ok, removed: bare},
		"own contact, long ID":              {caller: alice, remote: long.OpaqueId, idp: "peer.example", want: ok, removed: long},
		"own contact, different case":       {caller: alice, remote: "Marie", idp: "peer.example", want: ok},
		"own contact, explicit port":        {caller: alice, remote: "bob", idp: "peer.example:9443", want: ok, removed: bob},
		"own contact, wrong port":           {caller: alice, remote: "bob", idp: "peer.example:9444", want: ok},
		"own contact, no server":            {caller: alice, remote: "bob", want: ok, removed: bob},
		"own contact, at two servers":       {caller: alice, remote: "marie", want: rpc.Code_CODE_INVALID_ARGUMENT},
		"own contact, unknown":              {caller: alice, remote: "pierre", idp: "peer.example", want: ok},
		"other server":                      {caller: account, remote: "marie", idp: "peer.example", target: "alice", want: ok, removed: bare},
		"second server":                     {caller: account, remote: "marie", idp: "other.example", target: "alice", want: ok, removed: other},
		"other server, long IDs":            {caller: account, remote: long.OpaqueId, idp: "peer.example", target: "alice@https://here.example", local: alice, want: ok, removed: long},
		"other server, wrong issuer":        {caller: account, remote: long.OpaqueId, idp: "peer.example", target: "alice@https://wrong.example", local: alice, want: ok},
		"other server, domain as issuer":    {caller: account, remote: long.OpaqueId, idp: "peer.example", target: "alice@here.example", local: aliceWithDomain, want: ok, removed: long},
		"other server, wrong issuer scheme": {caller: account, remote: long.OpaqueId, idp: "peer.example", target: "alice@here.example", local: alice, want: ok},
		"other server, missing user":        {caller: account, remote: long.OpaqueId, idp: "peer.example", target: "alice@https://here.example", local: alice, answer: rpc.Code_CODE_NOT_FOUND, want: ok},
		"other server, lookup fails":        {caller: account, remote: long.OpaqueId, idp: "peer.example", target: "alice@https://here.example", local: alice, answer: rpc.Code_CODE_UNAVAILABLE, want: rpc.Code_CODE_INTERNAL},
		"other server, no lookup answer":    {caller: account, remote: long.OpaqueId, idp: "peer.example", target: "alice@https://here.example", local: alice, lookupErr: errors.New("connection lost"), want: rpc.Code_CODE_INTERNAL},
		"other server, not a contact":       {caller: account, remote: "marie", idp: "third.example", target: "alice", want: ok},
		"other server, contact of somebody": {caller: account, remote: "marie", idp: "peer.example", target: "carol", want: ok},
		"claimed by a user":                 {caller: alice, remote: "marie", idp: "peer.example", target: "alice", want: denied},
	} {
		t.Run(name, func(t *testing.T) {
			repo, err := json.New(map[string]any{"file": filepath.Join(t.TempDir(), "invites.json")})
			require.NoError(t, err)
			bus := &recordingStream{}
			s := &service{conf: &config{}, repo: repo, eventStream: bus}
			owner := alice
			if tc.local != nil {
				owner = tc.local
				gw := cs3mocks.NewGatewayAPIClient(t)
				lookup := &userpb.GetUserRequest{UserId: &userpb.UserId{OpaqueId: "alice", Type: userpb.UserType_USER_TYPE_PRIMARY}}
				gw.On("GetUser", mock.Anything, lookup).Return(&userpb.GetUserResponse{Status: &rpc.Status{Code: cmp.Or(tc.answer, ok)}, User: &userpb.User{Id: owner}}, tc.lookupErr)
				addr := "dns:///" + t.Name()
				t.Cleanup(func() { pool.RemoveSelector("GatewaySelector" + addr) })
				s.gatewaySelector = pool.GetSelector("GatewaySelector", addr, func(grpc.ClientConnInterface) gateway.GatewayAPIClient { return gw })
			}
			var left []*userpb.User
			for _, id := range contacts {
				contact := &userpb.User{Id: id}
				require.NoError(t, repo.AddRemoteUser(t.Context(), owner, contact))
				if id != tc.removed {
					left = append(left, contact)
				}
			}
			req := &invitepb.DeleteAcceptedUserRequest{RemoteUserId: &userpb.UserId{OpaqueId: tc.remote, Idp: tc.idp}}
			if tc.target != "" {
				req.Opaque = utils.AppendPlainToOpaque(nil, "target", tc.target)
			}

			res, err := s.DeleteAcceptedUser(ctxpkg.ContextSetUser(t.Context(), &userpb.User{Id: tc.caller}), req)
			require.NoError(t, err)
			require.Equal(t, tc.want, res.GetStatus().GetCode())

			users, err := repo.FindRemoteUsers(t.Context(), owner, "")
			require.NoError(t, err)
			require.ElementsMatch(t, left, users)
			if tc.target != "" && tc.removed != nil {
				require.Len(t, bus.published, 1)
				ev := bus.published[0].(events.OCMContactRemoved)
				require.Equal(t, "alice", ev.Recipient.GetOpaqueId())
				require.Equal(t, tc.local.GetIdp(), ev.Recipient.GetIdp())
				require.Equal(t, tc.removed, ev.Executant)
				require.NotZero(t, ev.Timestamp.GetSeconds())
			} else {
				require.Empty(t, bus.published)
			}
		})
	}
}
