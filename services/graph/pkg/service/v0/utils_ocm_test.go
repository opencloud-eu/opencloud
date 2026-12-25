package svc_test

import (
	"context"
	"encoding/base64"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc"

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

	It("lists shares of two servers that use the same share id", func() {
		gatewayClient := cs3mocks.NewGatewayAPIClient(GinkgoT())
		gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything).RunAndReturn(
			func(_ context.Context, req *provider.StatRequest, _ ...grpc.CallOption) (*provider.StatResponse, error) {
				return &provider.StatResponse{
					Status: &rpc.Status{Code: rpc.Code_CODE_OK},
					Info:   &provider.ResourceInfo{Id: req.GetRef().GetResourceId(), Type: provider.ResourceType_RESOURCE_TYPE_CONTAINER},
				}, nil
			})
		share := func(id, server string) *ocm.ReceivedShare {
			return &ocm.ReceivedShare{Id: &ocm.ShareId{OpaqueId: id}, RemoteShareId: "1", Owner: &userpb.UserId{Idp: server, OpaqueId: "marie"}}
		}

		items, err := service.CS3ReceivedOCMSharesToDriveItems(
			context.Background(),
			conversions.ToPointer(log.NopLogger()),
			gatewayClient,
			cache.IdentityCache{},
			[]*ocm.ReceivedShare{share("a", "one.example"), share("b", "two.example")},
			nil,
		)
		Expect(err).ToNot(HaveOccurred())
		Expect(items).To(HaveLen(2))
		Expect(items[0].GetId()).ToNot(Equal(items[1].GetId()))
	})
})
