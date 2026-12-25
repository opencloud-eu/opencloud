// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocminvitemanager

import (
	"path/filepath"
	"testing"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	invitepb "github.com/cs3org/go-cs3apis/cs3/ocm/invite/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	"github.com/stretchr/testify/require"
	microevents "go-micro.dev/v4/events"

	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/invite/repository/json"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

type recordingStream struct {
	events.Stream
	published []any
}

func (s *recordingStream) Publish(_ string, ev any, _ ...microevents.PublishOption) error {
	s.published = append(s.published, ev)
	return nil
}

func TestDeleteAcceptedUser(t *testing.T) {
	const ok, denied = rpc.Code_CODE_OK, rpc.Code_CODE_PERMISSION_DENIED
	alice := &userpb.UserId{OpaqueId: "alice", Idp: "https://here.example"}
	account := &userpb.UserId{OpaqueId: "service", Type: userpb.UserType_USER_TYPE_SERVICE}
	contacts := []string{"marie@https://peer.example", "marie", "bob@peer.example", "bob"} // all at peer.example, and one more marie

	for name, tc := range map[string]struct {
		caller      *userpb.UserId
		remote, idp string
		target      string // set if the other server asks for it
		want        rpc.Code
		left        []string
	}{
		"own contact":                       {caller: alice, remote: "bob", idp: "peer.example", want: ok, left: []string{"marie@https://peer.example", "marie", "bob@peer.example", "marie@other"}},
		"own contact, both spellings":       {caller: alice, remote: "marie", idp: "peer.example", want: ok, left: []string{"bob@peer.example", "bob", "marie@other"}},
		"own contact, no server":            {caller: alice, remote: "bob", want: ok, left: []string{"marie@https://peer.example", "marie", "bob@peer.example", "marie@other"}},
		"own contact, at two servers":       {caller: alice, remote: "marie", want: ok, left: []string{"marie@https://peer.example", "bob@peer.example", "bob", "marie@other"}},
		"own contact, unknown":              {caller: alice, remote: "pierre", idp: "peer.example", want: ok},
		"other server":                      {caller: account, remote: "marie", idp: "peer.example", target: "alice", want: ok, left: []string{"bob@peer.example", "bob", "marie@other"}},
		"other server, long IDs":            {caller: account, remote: "marie@https://peer.example", idp: "peer.example", target: "alice@https://here.example", want: ok, left: []string{"bob@peer.example", "bob", "marie@other"}},
		"other server, not a contact":       {caller: account, remote: "marie", idp: "third.example", target: "alice", want: ok},
		"other server, contact of somebody": {caller: account, remote: "marie", idp: "peer.example", target: "carol", want: ok},
		"claimed by a user":                 {caller: alice, remote: "marie", idp: "peer.example", target: "alice", want: denied},
	} {
		t.Run(name, func(t *testing.T) {
			repo, err := json.New(map[string]any{"file": filepath.Join(t.TempDir(), "invites.json")})
			require.NoError(t, err)
			for _, id := range contacts {
				require.NoError(t, repo.AddRemoteUser(t.Context(), alice, &userpb.User{Id: &userpb.UserId{OpaqueId: id, Idp: "Peer.example"}}))
			}
			require.NoError(t, repo.AddRemoteUser(t.Context(), alice, &userpb.User{Id: &userpb.UserId{OpaqueId: "marie", Idp: "other.example"}}))
			req := &invitepb.DeleteAcceptedUserRequest{RemoteUserId: &userpb.UserId{OpaqueId: tc.remote, Idp: tc.idp}}
			if tc.target != "" {
				req.Opaque = utils.AppendPlainToOpaque(nil, "target", tc.target)
			}

			bus := &recordingStream{}
			res, err := (&service{conf: &config{}, repo: repo, eventStream: bus}).DeleteAcceptedUser(ctxpkg.ContextSetUser(t.Context(), &userpb.User{Id: tc.caller}), req)
			require.NoError(t, err)
			require.Equal(t, tc.want, res.GetStatus().GetCode())

			users, err := repo.FindRemoteUsers(t.Context(), alice, "")
			require.NoError(t, err)
			var left []string
			for _, u := range users {
				if u.GetId().GetIdp() == "other.example" {
					u.Id.OpaqueId += "@other"
				}
				left = append(left, u.GetId().GetOpaqueId())
			}
			if tc.target != "" && tc.left != nil {
				require.Len(t, bus.published, 1)
				ev := bus.published[0].(events.OCMContactRemoved)
				require.Equal(t, "alice", ev.Recipient.GetOpaqueId())
				require.Equal(t, "Peer.example", ev.Executant.GetIdp())
				require.NotZero(t, ev.Timestamp.GetSeconds())
			} else {
				require.Empty(t, bus.published)
			}
			if tc.left == nil {
				tc.left = append([]string{"marie@other"}, contacts...)
			}
			require.ElementsMatch(t, tc.left, left)
		})
	}
}
