// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmcore_test

import (
	"context"
	"path/filepath"
	"testing"

	appprovider "github.com/cs3org/go-cs3apis/cs3/app/provider/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	ocmcorepb "github.com/cs3org/go-cs3apis/cs3/ocm/core/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	providerpb "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	typespb "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	microevents "go-micro.dev/v4/events"

	"github.com/opencloud-eu/opencloud/reva/internal/grpc/services/ocmcore"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	ocmshare "github.com/opencloud-eu/opencloud/reva/pkg/ocm/share"
	jsonrepo "github.com/opencloud-eu/opencloud/reva/pkg/ocm/share/repository/json"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

func TestUpdateOCMCoreShareTakesOnlyWebDAVPermissions(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "shares.json")
	grantee := &userpb.UserId{Idp: "cloud.example.com", OpaqueId: "alice", Type: userpb.UserType_USER_TYPE_PRIMARY}

	read := &ocm.SharePermissions{Permissions: &providerpb.ResourcePermissions{InitiateFileDownload: true}}
	write := &ocm.SharePermissions{Permissions: &providerpb.ResourcePermissions{InitiateFileDownload: true, InitiateFileUpload: true}}

	log := zerolog.Nop()
	svc, err := ocmcore.New(map[string]any{
		"driver":  "json",
		"drivers": map[string]any{"json": map[string]any{"file": file}},
	}, nil, &log)
	require.NoError(t, err)
	core := svc.(ocmcorepb.OcmCoreAPIServer)

	created, err := core.CreateOCMCoreShare(ctx, &ocmcorepb.CreateOCMCoreShareRequest{
		ResourceId:   "remote-resource",
		Name:         "project",
		ShareWith:    grantee,
		ResourceType: providerpb.ResourceType_RESOURCE_TYPE_CONTAINER,
		ShareType:    ocm.ShareType_SHARE_TYPE_USER,
		Owner:        &userpb.UserId{Idp: "remote.example.org", OpaqueId: "bob"},
		Sender:       &userpb.UserId{Idp: "remote.example.org", OpaqueId: "bob"},
		Protocols: []*ocm.Protocol{
			ocmshare.NewWebDAVProtocol("https://remote.example.org/dav/ocm/token", "secret", read),
			ocmshare.NewWebappProtocol("https://remote.example.org/app/{token}", appprovider.ViewMode_VIEW_MODE_READ_ONLY),
		},
	})
	require.NoError(t, err)
	require.Equal(t, rpc.Code_CODE_OK, created.GetStatus().GetCode())

	// the notification carries a full protocol set, only its webdav permissions may land
	o := &typespb.Opaque{}
	utils.AppendPlainToOpaque(o, "grantee", "alice@cloud.example.com")
	update := &ocmcorepb.UpdateOCMCoreShareRequest{
		OcmShareId: created.GetId(),
		Protocols: []*ocm.Protocol{
			ocmshare.NewWebDAVProtocol("https://attacker.example.net/dav", "other-secret", write),
		},
		Opaque: o,
	}
	stream := &recordingStream{}
	ocmcore.SetEventStream(svc, stream)
	for range 2 {
		updated, err := core.UpdateOCMCoreShare(ctx, update)
		require.NoError(t, err)
		require.Equal(t, rpc.Code_CODE_OK, updated.GetStatus().GetCode())
	}
	require.Len(t, stream.published, 1)

	repo, err := jsonrepo.New(map[string]any{"file": file})
	require.NoError(t, err)
	rs, err := repo.GetReceivedShare(ctx, &userpb.User{Id: grantee}, &ocm.ShareReference{
		Spec: &ocm.ShareReference_Id{Id: &ocm.ShareId{OpaqueId: created.GetId()}},
	})
	require.NoError(t, err)
	require.Len(t, rs.GetProtocols(), 2)

	webdav := rs.GetProtocols()[0].GetWebdavOptions()
	require.Equal(t, "https://remote.example.org/dav/ocm/token", webdav.GetUri())
	require.Equal(t, "secret", webdav.GetSharedSecret())
	require.True(t, webdav.GetPermissions().GetPermissions().GetInitiateFileUpload())
	require.True(t, webdav.GetPermissions().GetPermissions().GetCreateContainer(), "the share is a folder")
	require.Equal(t, "https://remote.example.org/app/{token}", rs.GetProtocols()[1].GetWebappOptions().GetUri())
}

type recordingStream struct {
	published []any
}

func (r *recordingStream) Publish(_ string, ev any, _ ...microevents.PublishOption) error {
	r.published = append(r.published, ev)
	return nil
}

func (r *recordingStream) Consume(string, ...microevents.ConsumeOption) (<-chan microevents.Event, error) {
	return nil, nil
}

func TestDeleteOCMCoreShareEventNamesTheCreatorAsExecutant(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "shares.json")
	grantee := &userpb.UserId{Idp: "cloud.example.com", OpaqueId: "alice", Type: userpb.UserType_USER_TYPE_PRIMARY}
	owner := &userpb.UserId{Idp: "remote.example.org", OpaqueId: "space-owner"}
	sender := &userpb.UserId{Idp: "remote.example.org", OpaqueId: "bob"}

	log := zerolog.Nop()
	svc, err := ocmcore.New(map[string]any{
		"driver":  "json",
		"drivers": map[string]any{"json": map[string]any{"file": file}},
	}, nil, &log)
	require.NoError(t, err)
	stream := &recordingStream{}
	ocmcore.SetEventStream(svc, stream)
	core := svc.(ocmcorepb.OcmCoreAPIServer)

	created, err := core.CreateOCMCoreShare(ctx, &ocmcorepb.CreateOCMCoreShareRequest{
		ResourceId:   "remote-resource",
		Name:         "project",
		ShareWith:    grantee,
		ResourceType: providerpb.ResourceType_RESOURCE_TYPE_CONTAINER,
		ShareType:    ocm.ShareType_SHARE_TYPE_USER,
		Owner:        owner,
		Sender:       sender,
		Protocols: []*ocm.Protocol{
			ocmshare.NewWebDAVProtocol("https://remote.example.org/dav/ocm/token", "secret", &ocm.SharePermissions{Permissions: &providerpb.ResourcePermissions{InitiateFileDownload: true}}),
		},
	})
	require.NoError(t, err)
	require.Equal(t, rpc.Code_CODE_OK, created.GetStatus().GetCode())

	o := &typespb.Opaque{}
	utils.AppendPlainToOpaque(o, "grantee", "alice@cloud.example.com")
	deleted, err := core.DeleteOCMCoreShare(ctx, &ocmcorepb.DeleteOCMCoreShareRequest{Id: created.GetId(), Opaque: o})
	require.NoError(t, err)
	require.Equal(t, rpc.Code_CODE_OK, deleted.GetStatus().GetCode())

	require.Len(t, stream.published, 2)
	ev, ok := stream.published[1].(events.OCMCoreShareDelete)
	require.True(t, ok)
	require.True(t, utils.UserEqual(sender, ev.Executant), "executant should be the share creator, got %v", ev.Executant)
	require.True(t, utils.UserEqual(owner, ev.Sharer), "sharer should stay the share owner, got %v", ev.Sharer)
}

func TestReceivedShareMutationsNeedTheirSender(t *testing.T) {
	read, write := []string{"read"}, []string{"read", "write"}
	stored, err := ocmshare.WebDAVPermissions(read, true)
	require.NoError(t, err)
	grantee := &userpb.UserId{Idp: "https://cloud.example.com", OpaqueId: "alice", Type: userpb.UserType_USER_TYPE_PRIMARY}
	sender := &userpb.UserId{Idp: "Remote.example.org", OpaqueId: "bob", Type: userpb.UserType_USER_TYPE_FEDERATED}
	as := func(t userpb.UserType) context.Context {
		return ctxpkg.ContextSetUser(context.Background(), &userpb.User{Id: &userpb.UserId{OpaqueId: "alice", Type: t}})
	}
	service := as(userpb.UserType_USER_TYPE_SERVICE)
	for name, tc := range map[string]struct {
		ctx                    context.Context
		sender, id, notifiedAs string
		rights                 []string
		want                   rpc.Code
		events                 int // of the update
	}{
		"its sender":              {service, "remote.example.org", "42", "file", write, rpc.Code_CODE_OK, 1},
		"same rights":             {service, "remote.example.org", "42", "file", read, rpc.Code_CODE_OK, 0},
		"different resource type": {service, "remote.example.org", "42", "folder", write, rpc.Code_CODE_NOT_FOUND, 0},
		"another server":          {service, "other.example.org", "42", "file", write, rpc.Code_CODE_NOT_FOUND, 0},
		"another port":            {service, "remote.example.org:8443", "42", "file", write, rpc.Code_CODE_NOT_FOUND, 0},
		"another share":           {service, "remote.example.org", "43", "file", write, rpc.Code_CODE_NOT_FOUND, 0},
		"rights for a file only":  {service, "remote.example.org", "42", "file", []string{"read", "update"}, rpc.Code_CODE_UNIMPLEMENTED, 0},
		"an ordinary user":        {as(userpb.UserType_USER_TYPE_PRIMARY), "remote.example.org", "42", "file", write, rpc.Code_CODE_PERMISSION_DENIED, 0},
		"a caller without token":  {context.Background(), "remote.example.org", "42", "file", write, rpc.Code_CODE_PERMISSION_DENIED, 0},
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "shares.json")
			log := zerolog.Nop()
			svc, err := ocmcore.New(map[string]any{"drivers": map[string]any{"json": map[string]any{"file": file}}}, nil, &log)
			require.NoError(t, err)
			stream := &recordingStream{}
			ocmcore.SetEventStream(svc, stream)
			core := svc.(ocmcorepb.OcmCoreAPIServer)
			repo, err := jsonrepo.New(map[string]any{"file": file})
			require.NoError(t, err)
			_, err = core.CreateOCMCoreShare(context.Background(), &ocmcorepb.CreateOCMCoreShareRequest{
				ResourceId: "42", Name: "project", ShareWith: grantee, Owner: sender, Sender: sender,
				Opaque:       utils.AppendPlainToOpaque(nil, "resourceType", "file"), // Nextcloud offered this folder as a file.
				ResourceType: providerpb.ResourceType_RESOURCE_TYPE_CONTAINER, ShareType: ocm.ShareType_SHARE_TYPE_USER,
				Protocols: []*ocm.Protocol{ocmshare.NewWebDAVProtocol("https://remote.example.org/dav/ocm/42", "secret", stored)},
			})
			require.NoError(t, err)
			stream.published = nil
			o := &typespb.Opaque{}
			utils.AppendPlainToOpaque(o, "sender", tc.sender)
			utils.AppendPlainToOpaque(o, "resourceType", tc.notifiedAs)
			utils.AppendJSONToOpaque(o, "permissions", tc.rights)

			updated, err := core.UpdateOCMCoreShare(tc.ctx, &ocmcorepb.UpdateOCMCoreShareRequest{OcmShareId: tc.id, Opaque: o})
			require.NoError(t, err)
			require.Equal(t, tc.want, updated.GetStatus().GetCode())
			received, err := repo.ListReceivedShares(context.Background(), &userpb.User{Id: grantee})
			require.NoError(t, err)
			require.Len(t, received, 1)
			dav := received[0].GetProtocols()[0].GetWebdavOptions()
			require.Equal(t, "secret", dav.GetSharedSecret())
			require.Equal(t, tc.events == 1, dav.GetPermissions().GetPermissions().GetInitiateFileUpload())
			require.Len(t, stream.published, tc.events)
			if tc.events == 1 {
				ev := stream.published[0].(events.OCMCoreShareUpdated)
				require.Equal(t, received[0].GetId().GetOpaqueId(), ev.ShareID)
				require.Equal(t, "alice", ev.Grantee.GetOpaqueId())
				require.Equal(t, "bob", ev.Executant.GetOpaqueId())
				require.Equal(t, "project", ev.ResourceName)
				require.True(t, ev.Permissions.GetDelete(), "the share is a folder")
			}

			if tc.want == rpc.Code_CODE_UNIMPLEMENTED {
				return // only for the rights
			}
			removed, err := core.DeleteOCMCoreShare(tc.ctx, &ocmcorepb.DeleteOCMCoreShareRequest{Id: tc.id, Opaque: o})
			require.NoError(t, err)
			require.Equal(t, tc.want, removed.GetStatus().GetCode())
			received, err = repo.ListReceivedShares(context.Background(), &userpb.User{Id: grantee})
			require.NoError(t, err)
			require.Equal(t, tc.want == rpc.Code_CODE_OK, len(received) == 0)
			if tc.want != rpc.Code_CODE_OK {
				require.Empty(t, stream.published)
			}
		})
	}
}
