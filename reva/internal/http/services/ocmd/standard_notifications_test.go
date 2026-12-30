// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmd

import (
	"strings"
	"testing"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	"github.com/stretchr/testify/require"

	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/httpsig"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

const (
	unshared = `{"notificationType": "SHARE_UNSHARED", "senderDomain": "HOST", "resourceType": "file", "notification": {"file": {"providerId": "42"}}}`
	changed  = `{"notificationType": "SHARE_CHANGE_PERMISSION", "senderDomain": "HOST", "resourceType": "folder", "shareType": "user", "notification": {"file": {"providerId": "42", "permissions": ["read", "write"]}}}`
)

func TestStandardNotifications(t *testing.T) {
	from := newSender(t, false)
	without := func(body, part string) string {
		require.Contains(t, body, part)
		return strings.Replace(body, part, "", 1)
	}
	other := func(kind string) string { return strings.Replace(unshared, "SHARE_UNSHARED", kind, 1) }
	rights := func(value string) string { return strings.Replace(changed, `["read", "write"]`, value, 1) }
	clearRights := without(rights("[]"), `"shareType": "user", `)
	for name, tc := range map[string]struct {
		body    string
		key     *httpsig.Key
		denied  bool
		answer  rpc.Code
		want    int
		applied int
	}{
		"unshared":                 {body: unshared, key: from.key, want: 201, applied: 1},
		"changed":                  {body: changed, key: from.key, want: 201, applied: 1},
		"changed without rights":   {body: without(changed, `, "permissions": ["read", "write"]`), key: from.key, want: 201},
		"clear rights":             {body: clearRights, key: from.key, want: 201, applied: 1},
		"null rights":              {body: rights("null"), key: from.key, want: 400},
		"null right":               {body: rights(`["read", null]`), key: from.key, want: 400},
		"empty right":              {body: rights(`[""]`), key: from.key, want: 400},
		"right we can't store":     {body: rights(`["unknown"]`), key: from.key, answer: rpc.Code_CODE_UNIMPLEMENTED, want: 501, applied: 1},
		"folder called a file":     {body: strings.NewReplacer("folder", "file", "write", `create", "update`).Replace(changed), key: from.key, want: 201, applied: 1},
		"group share":              {body: strings.Replace(changed, `"user"`, `"group"`, 1), key: from.key, want: 404},
		"empty share type":         {body: strings.Replace(changed, `"user"`, `""`, 1), key: from.key, want: 400},
		"null share type":          {body: strings.Replace(unshared, `"notification":`, `"shareType": null, "notification":`, 1), key: from.key, want: 400},
		"not found":                {body: unshared, key: from.key, answer: rpc.Code_CODE_NOT_FOUND, want: 404, applied: 1},
		"failed":                   {body: unshared, key: from.key, answer: rpc.Code_CODE_INTERNAL, want: 500, applied: 1},
		"unsigned":                 {body: unshared, want: 401},
		"signed by another server": {body: unshared, key: newKey(t), want: 401},
		"provider not allowed":     {body: unshared, key: from.key, denied: true, want: 401},
		"unknown type":             {body: other("SOMETHING_NEW"), key: from.key, want: 201},
		"not implemented":          {body: other("REQUEST_RESHARE"), key: from.key, want: 501},
		"no type":                  {body: without(unshared, `"notificationType": "SHARE_UNSHARED", `), key: from.key, want: 400},
		"no resource type":         {body: without(changed, `"resourceType": "folder", `), key: from.key, want: 400},
		"unknown resource type":    {body: strings.Replace(changed, "folder", "unknown", 1), key: from.key, want: 400},
		"no share id":              {body: without(unshared, `"providerId": "42"`), key: from.key, want: 400},
		"sender with a scheme":     {body: strings.Replace(unshared, "HOST", "https://HOST", 1), key: from.key, want: 400},
	} {
		for _, mode := range []string{"permissive", "strict"} {
			t.Run(mode+"/"+name, func(t *testing.T) {
				g := &ocmGateway{denied: tc.denied, answer: tc.answer}
				h := newService(t, g, map[string]any{"http_sig_mode": mode, "service_account_id": "service", "service_account_secret": "secret"}, from)
				require.Equal(t, tc.want, send(t, h, "notifications", strings.Replace(tc.body, "HOST", from.host, 1), tc.key))
				require.Equal(t, tc.applied, g.applied)
				if tc.applied == 0 {
					return
				}
				require.Equal(t, []string{"token of service"}, g.token)
				require.Equal(t, "42", g.shareID)
				require.Equal(t, from.host, utils.ReadPlainFromOpaque(g.opaque, "sender"))
				if tc.body == changed {
					require.Equal(t, "folder", utils.ReadPlainFromOpaque(g.opaque, "resourceType"))
					require.Equal(t, `["read","write"]`, string(g.opaque.GetMap()["permissions"].GetValue()))
				} else if tc.body == unshared {
					require.Equal(t, "file", utils.ReadPlainFromOpaque(g.opaque, "resourceType"))
				} else if tc.body == clearRights {
					require.Equal(t, `[]`, string(g.opaque.GetMap()["permissions"].GetValue()))
				}
			})
		}
	}
}

// Notifications in the format of OpenCloud 9.3 name no sender, so the stored share tells who has to sign them.
func TestOldNotifications(t *testing.T) {
	signs, silent, down := newSender(t, true), newSender(t, false), newSender(t, true)
	down.down.Store(true)
	for name, tc := range map[string]struct {
		from *sender
		key  *httpsig.Key
		gone bool
		mode string
		want int
	}{
		"announces signing, unsigned":        {from: signs, want: 404},
		"announces signing, signed":          {from: signs, key: signs.key, want: 201},
		"announces signing, signed by other": {from: signs, key: silent.key, want: 404},
		"doesn't announce it":                {from: silent, want: 201},
		"discovery can't be read":            {from: down, want: 404},
		"no such share":                      {from: signs, gone: true, want: 404},
		"signing is off":                     {from: signs, mode: "off", want: 201},
		"strict":                             {from: signs, key: signs.key, mode: "strict", want: 400},
	} {
		for kind, body := range map[string]string{
			"SHARE_UNSHARED":          `{"notificationType": "TYPE", "resourceType": "file", "providerId": "42", "notification": {"grantee": "einstein@idp.example"}}`,
			"SHARE_CHANGE_PERMISSION": `{"notificationType": "TYPE", "resourceType": "file", "providerId": "42", "notification": {"grantee": "einstein@idp.example", "protocol": {"webdav": {"permissions": ["read"]}}}}`,
		} {
			t.Run(kind+"/"+name, func(t *testing.T) {
				g := &ocmGateway{}
				if !tc.gone {
					g.received = &ocm.ReceivedShare{Id: &ocm.ShareId{OpaqueId: "own-id"}, Creator: &userpb.UserId{OpaqueId: "marie", Idp: tc.from.host}}
				}
				conf := map[string]any{"http_sig": tc.mode != "off", "service_account_id": "service", "service_account_secret": "secret"}
				if tc.mode == "strict" {
					conf["http_sig_mode"] = "strict"
				}
				h := newService(t, g, conf, signs, silent, down)
				require.Equal(t, tc.want, send(t, h, "notifications", strings.Replace(body, "TYPE", kind, 1), tc.key))
				require.Equal(t, tc.want == 201, g.applied == 1)
				if tc.want == 201 && tc.mode != "off" {
					require.Equal(t, "own-id", g.shareID, "changed another share than the one that was checked")
				}
			})
		}
	}
}
