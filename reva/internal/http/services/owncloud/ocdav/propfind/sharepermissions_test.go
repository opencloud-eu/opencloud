// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package propfind_test

import (
	"context"
	"strings"

	sprovider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/internal/http/services/owncloud/ocdav/net"
	"github.com/opencloud-eu/opencloud/reva/internal/http/services/owncloud/ocdav/propfind"
	"github.com/opencloud-eu/opencloud/reva/pkg/conversions"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = DescribeTable("share-permissions of a file in a folder with edit rights",
	func(baseURI, want string) {
		pf, _, err := propfind.ReadPropfind(strings.NewReader(
			`<d:propfind xmlns:d="DAV:"><d:prop><x:share-permissions xmlns:x="http://open-collaboration-services.org/ns"/></d:prop></d:propfind>`))
		Expect(err).ToNot(HaveOccurred())
		file := &sprovider.ResourceInfo{
			Id:            &sprovider.ResourceId{StorageId: "s", SpaceId: "p", OpaqueId: "o"},
			Path:          "a.txt",
			Type:          sprovider.ResourceType_RESOURCE_TYPE_FILE,
			PermissionSet: conversions.NewEditorRole().CS3ResourcePermissions(),
		}

		ctx := context.WithValue(context.Background(), net.CtxKeyBaseURI, baseURI)
		res, err := propfind.MultistatusResponse(ctx, &pf, []*sprovider.ResourceInfo{file}, "", "", nil, false, nil, nil)
		Expect(err).ToNot(HaveOccurred())
		Expect(string(res)).To(ContainSubstring(">" + want + "</"))
	},
	Entry("federated share", "/remote.php/dav/ocm", "11"),
	Entry("own file", "/dav/files/alice", "3"),
)
