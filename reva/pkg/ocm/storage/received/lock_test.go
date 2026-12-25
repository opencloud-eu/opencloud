// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocm_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	ocmpb "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	memr "github.com/go-micro/plugins/v4/registry/memory"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mreg "go-micro.dev/v4/registry"
	"google.golang.org/grpc"

	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	ocm "github.com/opencloud-eu/opencloud/reva/pkg/ocm/storage/received"
	"github.com/opencloud-eu/opencloud/reva/pkg/registry"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
)

// propfindResponse is a PROPFIND answer for one file, with lockdiscovery
// in the 200 propstat when lock is set, and in a 404 propstat otherwise, the
// way ocdav answers it.
func propfindResponse(prefix, lock string) string {
	p := prefix
	ok := fmt.Sprintf(`<%[1]s:resourcetype/><%[1]s:getetag>"abc"</%[1]s:getetag>`, p)
	notFound := ""
	if lock != "" {
		ok += fmt.Sprintf(`<%[1]s:lockdiscovery>%[2]s</%[1]s:lockdiscovery>`, p, lock)
	} else {
		notFound = fmt.Sprintf(`<%[1]s:propstat><%[1]s:prop><%[1]s:lockdiscovery/></%[1]s:prop>`+
			`<%[1]s:status>HTTP/1.1 404 Not Found</%[1]s:status></%[1]s:propstat>`, p)
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>`+
		`<%[1]s:multistatus xmlns:%[1]s="DAV:"><%[1]s:response><%[1]s:href>/dav/file.txt</%[1]s:href>`+
		`<%[1]s:propstat><%[1]s:prop>%[2]s</%[1]s:prop><%[1]s:status>HTTP/1.1 200 OK</%[1]s:status></%[1]s:propstat>`+
		`%[3]s</%[1]s:response></%[1]s:multistatus>`, p, ok, notFound)
}

// newLockDriver returns a driver whose only received share is served by a
// WebDAV server that answers every PROPFIND with response.
func newLockDriver(t *testing.T, response string) (storage.FS, *string) {
	t.Helper()
	ctx := context.Background()

	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PROPFIND" {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(srv.Close)

	gatewaySVC := "ocmreceived-lock-test-" + strings.ReplaceAll(t.Name(), "/", "-")
	const addr = "192.0.2.10:9142"
	// the registry is global, and the first one to be initialized stays
	require.NoError(t, registry.Init(memr.NewRegistry()))
	reg := registry.GetRegistry()
	require.NoError(t, reg.Register(&mreg.Service{Name: gatewaySVC, Nodes: []*mreg.Node{{Id: addr, Address: addr}}}))

	gw := &cs3mocks.GatewayAPIClient{}
	gw.On("GetReceivedOCMShare", mock.Anything, mock.Anything).Return(&ocmpb.GetReceivedOCMShareResponse{
		Status: status.NewOK(ctx),
		Share: &ocmpb.ReceivedShare{
			Id: &ocmpb.ShareId{OpaqueId: "share-id"},
			Protocols: []*ocmpb.Protocol{{
				Term: &ocmpb.Protocol_WebdavOptions{WebdavOptions: &ocmpb.WebDAVProtocol{
					Uri:          srv.URL + "/dav",
					SharedSecret: "secret",
				}},
			}},
		},
	}, nil)

	pool.RemoveSelector("GatewaySelector" + gatewaySVC)
	pool.GetSelector("GatewaySelector", gatewaySVC, func(cc grpc.ClientConnInterface) gateway.GatewayAPIClient {
		return gw
	})

	fs, err := ocm.New(map[string]any{"gatewaysvc": gatewaySVC}, nil, nil)
	require.NoError(t, err)
	return fs, &body
}

func TestGetLock(t *testing.T) {
	ref := &provider.Reference{
		ResourceId: &provider.ResourceId{SpaceId: "share-id", OpaqueId: "share-id"},
		Path:       "./file.txt",
	}

	// as ocdav renders an active lock
	exclusive := `<d:activelock>` +
		`<d:locktype><d:write/></d:locktype>` +
		`<d:lockscope><d:exclusive/></d:lockscope>` +
		`<d:depth>Infinity</d:depth>` +
		`<d:owner>einstein@https://localhost:9200</d:owner>` +
		`<d:timeout>Second-1800</d:timeout>` +
		`<d:locktoken><d:href>opaquelocktoken:exclusive-token</d:href></d:locktoken>` +
		`</d:activelock>`

	tests := []struct {
		name     string
		response string
		wantID   string
		wantType provider.LockType
	}{
		{
			name:     "exclusive lock",
			response: propfindResponse("d", exclusive),
			wantID:   "opaquelocktoken:exclusive-token",
			wantType: provider.LockType_LOCK_TYPE_EXCL,
		},
		{
			name: "shared lock",
			response: propfindResponse("d", `<d:activelock>`+
				`<d:lockscope><d:shared/></d:lockscope>`+
				`<d:locktoken><d:href>shared-token</d:href></d:locktoken>`+
				`</d:activelock>`),
			wantID:   "shared-token",
			wantType: provider.LockType_LOCK_TYPE_SHARED,
		},
		{
			name: "other prefix",
			response: propfindResponse("D", `<D:activelock>`+
				`<D:lockscope><D:exclusive/></D:lockscope>`+
				`<D:locktoken><D:href> other-prefix-token </D:href></D:locktoken>`+
				`</D:activelock>`),
			wantID:   "other-prefix-token",
			wantType: provider.LockType_LOCK_TYPE_EXCL,
		},
		{
			name:     "not locked",
			response: propfindResponse("d", ""),
		},
		{
			name: "lock without a token",
			response: propfindResponse("d", `<d:activelock>`+
				`<d:lockscope><d:exclusive/></d:lockscope>`+
				`</d:activelock>`),
		},
		{
			name:     "not an activelock",
			response: propfindResponse("d", "garbage"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs, propfindBody := newLockDriver(t, tt.response)

			lock, err := fs.GetLock(context.Background(), ref)
			require.Contains(t, *propfindBody, "lockdiscovery")

			if tt.wantID == "" {
				require.ErrorAs(t, err, new(errtypes.NotFound))
				require.Nil(t, lock)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantID, lock.GetLockId())
			require.Equal(t, tt.wantType, lock.GetType())
		})
	}
}
