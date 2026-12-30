package svc_test

import (
	"context"
	"encoding/base64"

	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
	"github.com/stretchr/testify/mock"

	"github.com/opencloud-eu/opencloud/pkg/conversions"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/graph/pkg/identity/cache"
	service "github.com/opencloud-eu/opencloud/services/graph/pkg/service/v0"
)

var _ = Describe("received ocm shares", func() {
	DescribeTable("stat the root of the share with the id the received storage uses",
		func(resourceType provider.ResourceType, name, expectedPath string) {
			gatewayClient := cs3mocks.NewGatewayAPIClient(GinkgoT())
			var ref *provider.Reference
			gatewayClient.On("Stat", mock.Anything, mock.Anything).
				Run(func(args mock.Arguments) {
					ref = args.Get(1).(*provider.StatRequest).GetRef()
				}).
				Return(&provider.StatResponse{Status: &rpc.Status{Code: rpc.Code_CODE_NOT_FOUND}}, nil)

			_, err := service.CS3ReceivedOCMSharesToDriveItems(
				context.Background(),
				conversions.ToPointer(log.NopLogger()),
				gatewayClient,
				cache.IdentityCache{},
				[]*ocm.ReceivedShare{{
					Id:            &ocm.ShareId{OpaqueId: "shareid"},
					RemoteShareId: "remoteshareid",
					Name:          name,
					ResourceType:  resourceType,
				}},
				nil,
			)
			Expect(err).ToNot(HaveOccurred())

			Expect(ref.GetResourceId().GetStorageId()).To(Equal(utils.OCMStorageProviderID))
			Expect(ref.GetResourceId().GetSpaceId()).To(Equal("shareid"))
			Expect(ref.GetResourceId().GetOpaqueId()).To(Equal(base64.StdEncoding.EncodeToString([]byte(expectedPath))))
		},
		Entry("folder", provider.ResourceType_RESOURCE_TYPE_CONTAINER, "folder", "/"),
		Entry("file", provider.ResourceType_RESOURCE_TYPE_FILE, "file.txt", "/file.txt"),
		Entry("file with a leading slash", provider.ResourceType_RESOURCE_TYPE_FILE, "/file.txt", "/file.txt"),
		Entry("file with dot segments", provider.ResourceType_RESOURCE_TYPE_FILE, "folder/../file.txt", "/file.txt"),
	)
})
