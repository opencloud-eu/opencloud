package propfind_test

import (
	"context"
	"strings"

	sprovider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/internal/http/services/owncloud/ocdav/net"
	"github.com/opencloud-eu/opencloud/reva/internal/http/services/owncloud/ocdav/propfind"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("tags", func() {
	DescribeTable("are escaped",
		func(props string) {
			pf, _, err := propfind.ReadPropfind(strings.NewReader(
				`<?xml version="1.0"?><d:propfind xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns">` + props + `</d:propfind>`))
			Expect(err).ToNot(HaveOccurred())

			info := &sprovider.ResourceInfo{
				Id:   &sprovider.ResourceId{StorageId: "s", SpaceId: "p", OpaqueId: "o"},
				Path: "file",
				Type: sprovider.ResourceType_RESOURCE_TYPE_FILE,
				ArbitraryMetadata: &sprovider.ArbitraryMetadata{
					Metadata: map[string]string{"tags": "R&D,<draft>"},
				},
			}
			ctx := context.WithValue(context.Background(), net.CtxKeyBaseURI, "/dav/files")

			res, err := propfind.MultistatusResponse(ctx, &pf, []*sprovider.ResourceInfo{info},
				"http://localhost", "", nil, false, nil, nil)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(res)).To(ContainSubstring("<oc:tags>R&amp;D,&lt;draft&gt;</oc:tags>"))
		},
		Entry("when requested", "<d:prop><oc:tags/></d:prop>"),
		Entry("in allprop", "<d:allprop/>"),
	)
})
