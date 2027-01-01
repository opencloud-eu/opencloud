package svc

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	userv1beta1 "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpcv1beta1 "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/mock"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/testing/protocmp"
	"google.golang.org/protobuf/types/known/timestamppb"

	merrors "go-micro.dev/v4/errors"

	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"

	"github.com/opencloud-eu/opencloud/pkg/conversions"
	searchmsg "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/messages/search/v0"
	searchsvc "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/services/search/v0"
	"github.com/opencloud-eu/opencloud/services/webdav/pkg/thumbnail"
)

func TestSearch(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Search Suite")
}

var _ = Describe("SpacesSearchRegex", func() {
	DescribeTable("path matching",
		func(path, expectedSpace string, shouldMatch bool) {
			matches := spacesSearchRegex.FindStringSubmatch(path)
			if shouldMatch {
				Expect(matches).ToNot(BeNil(), "Expected path %q to match", path)
				Expect(matches[1]).To(Equal(expectedSpace), "Expected space to be %q", expectedSpace)
			} else {
				Expect(matches).To(BeNil(), "Expected path %q not to match", path)
			}
		},
		Entry("standard dav spaces path", "/dav/spaces/12345", "12345", true),
		Entry("remote.php dav spaces path", "/remote.php/dav/spaces/12345", "12345", true),
		Entry("standard dav spaces path with subpaths", "/dav/spaces/12345/some/folder", "12345", true),
		Entry("remote.php dav spaces path with subpaths", "/remote.php/dav/spaces/12345/some/folder", "12345", true),
		Entry("standard dav spaces path without space", "/dav/spaces/", "", false),
		Entry("remote.php dav spaces path without space", "/remote.php/dav/spaces/", "", false),
		Entry("prefix match only", "/dav/spaces", "", false),
		Entry("unrelated path", "/dav/files/123", "", false),
	)
})

var _ = Describe("searchRefOf", func() {
	jail := utils.ShareStorageProviderID
	partsOf := func(url string) (*provider.ResourceId, string) {
		GinkgoHelper()
		matches := spacesSearchRegex.FindStringSubmatch(url)
		Expect(matches).To(HaveLen(3))
		rid, err := storagespace.ParseID(matches[1])
		Expect(err).ToNot(HaveOccurred())
		return &rid, matches[2]
	}
	answering := func(code rpcv1beta1.Code, root *provider.ResourceId, below string) *cs3mocks.GatewayAPIClient {
		gatewayClient := cs3mocks.NewGatewayAPIClient(GinkgoT())
		gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(in *provider.StatRequest) bool {
			return proto.Equal(in.GetRef(), &provider.Reference{ResourceId: root, Path: below})
		})).Return(&provider.StatResponse{
			Status: &rpcv1beta1.Status{Code: code},
			Info:   &provider.ResourceInfo{Id: &provider.ResourceId{StorageId: "storage", SpaceId: "space", OpaqueId: "found"}},
		}, nil)
		return gatewayClient
	}
	spaceRoot := &provider.ResourceId{StorageId: "storage", SpaceId: "space", OpaqueId: "space"}

	DescribeTable("names what the URL names by its ID, without asking the storage",
		func(url string, want *searchmsg.ResourceID) {
			rid, below := partsOf(url)
			ref, found, err := searchRefOf(context.Background(), cs3mocks.NewGatewayAPIClient(GinkgoT()), rid, below)
			Expect(err).ToNot(HaveOccurred())
			Expect(found).To(BeTrue())
			Expect(ref).To(BeComparableTo(&searchmsg.Reference{ResourceId: want}, protocmp.Transform()))
		},
		Entry("a space", "/dav/spaces/storage$space", &searchmsg.ResourceID{StorageId: "storage", SpaceId: "space", OpaqueId: "space"}),
		Entry("a space with a trailing slash", "/remote.php/dav/spaces/storage$space/", &searchmsg.ResourceID{StorageId: "storage", SpaceId: "space", OpaqueId: "space"}),
		Entry("a folder", "/dav/spaces/storage$space!folder", &searchmsg.ResourceID{StorageId: "storage", SpaceId: "space", OpaqueId: "folder"}),
		Entry("a received share", "/dav/spaces/"+jail+"$"+jail+"!storage:space:share", &searchmsg.ResourceID{StorageId: jail, SpaceId: jail, OpaqueId: "storage:space:share"}),
		Entry("the space around all shares", "/dav/spaces/"+jail+"$"+jail, &searchmsg.ResourceID{StorageId: jail, SpaceId: jail, OpaqueId: jail}),
	)

	DescribeTable("looks up a folder below that ID and names it by its own ID, without a path",
		func(url string, root *provider.ResourceId, below string) {
			rid, subpath := partsOf(url)
			ref, found, err := searchRefOf(context.Background(), answering(rpcv1beta1.Code_CODE_OK, root, below), rid, subpath)
			Expect(err).ToNot(HaveOccurred())
			Expect(found).To(BeTrue())
			Expect(ref).To(BeComparableTo(&searchmsg.Reference{
				ResourceId: &searchmsg.ResourceID{StorageId: "storage", SpaceId: "space", OpaqueId: "found"},
			}, protocmp.Transform()))
		},
		Entry("in a space", "/remote.php/dav/spaces/storage$space/some/folder/", spaceRoot, "./some/folder"),
		Entry("below another folder", "/dav/spaces/storage$space!folder/sub", &provider.ResourceId{StorageId: "storage", SpaceId: "space", OpaqueId: "folder"}, "./sub"),
		Entry("in a received share", "/dav/spaces/"+jail+"$"+jail+"!storage:space:share/sub", &provider.ResourceId{StorageId: jail, SpaceId: jail, OpaqueId: "storage:space:share"}, "./sub"),
		Entry("with a path that tries to leave the space", "/dav/spaces/storage$space/../../other", spaceRoot, "./other"),
	)

	DescribeTable("finds nothing to search when the storage answers",
		func(code rpcv1beta1.Code) {
			ref, found, err := searchRefOf(context.Background(), answering(code, spaceRoot, "./folder"), spaceRoot, "/folder")
			Expect(err).ToNot(HaveOccurred())
			Expect(found).To(BeFalse())
			Expect(ref).To(BeNil())
		},
		Entry("not found", rpcv1beta1.Code_CODE_NOT_FOUND),
		Entry("permission denied", rpcv1beta1.Code_CODE_PERMISSION_DENIED),
	)

	It("fails when the storage fails", func() {
		_, found, err := searchRefOf(context.Background(), answering(rpcv1beta1.Code_CODE_INTERNAL, spaceRoot, "./folder"), spaceRoot, "/folder")
		Expect(err).To(HaveOccurred())
		Expect(found).To(BeFalse())
	})
})

var _ = Describe("multistatusResponse", func() {
	It("carries the facets of a hit in the PROPFIND shape", func() {
		id := &searchmsg.ResourceID{StorageId: "storage", SpaceId: "space", OpaqueId: "file"}
		res, err := multistatusResponse(context.Background(), "", "", []*searchmsg.Match{{Entity: &searchmsg.Entity{
			Ref:   &searchmsg.Reference{ResourceId: id},
			Id:    id,
			Audio: &searchmsg.Audio{},
			Photo: &searchmsg.Photo{
				CameraMake:          proto.String("Acme"),
				CameraModel:         proto.String("X100"),
				ExposureDenominator: proto.Float32(250),
				ExposureNumerator:   proto.Float32(1),
				FNumber:             proto.Float32(1.8),
				FocalLength:         proto.Float32(26),
				Iso:                 proto.Int32(400),
				Orientation:         proto.Int32(6),
				TakenDateTime:       timestamppb.New(time.Date(2018, 1, 1, 12, 34, 56, 0, time.UTC)),
			},
			Location:  &searchmsg.GeoCoordinates{Latitude: proto.Float64(0), Longitude: proto.Float64(11.576124)},
			LivePhoto: &searchmsg.LivePhoto{ContentId: proto.String("a&b"), StillImageTimeUs: proto.Int64(1233333)},
		}}}, &userv1beta1.User{Id: &userv1beta1.UserId{}}, thumbnail.NewSourceTypes(nil))
		Expect(err).ToNot(HaveOccurred())

		Expect(string(res)).To(ContainSubstring("<oc:photo>" +
			"<oc:camera-make>Acme</oc:camera-make>" +
			"<oc:camera-model>X100</oc:camera-model>" +
			"<oc:exposure-denominator>250</oc:exposure-denominator>" +
			"<oc:exposure-numerator>1</oc:exposure-numerator>" +
			"<oc:f-number>1.8</oc:f-number>" +
			"<oc:focal-length>26</oc:focal-length>" +
			"<oc:iso>400</oc:iso>" +
			"<oc:orientation>6</oc:orientation>" +
			"<oc:taken-date-time>2018-01-01T12:34:56Z</oc:taken-date-time>" +
			"</oc:photo>"))
		Expect(string(res)).To(ContainSubstring("<oc:location><oc:latitude>0</oc:latitude><oc:longitude>11.576124</oc:longitude></oc:location>"))
		Expect(string(res)).To(ContainSubstring("<oc:live-photo><oc:content-id>a&amp;b</oc:content-id><oc:still-image-time-us>1233333</oc:still-image-time-us></oc:live-photo>"))
		Expect(string(res)).ToNot(ContainSubstring("oc:audio"))
	})

	It("adds no facet props to a hit without facets", func() {
		id := &searchmsg.ResourceID{StorageId: "storage", SpaceId: "space", OpaqueId: "file"}
		res, err := multistatusResponse(context.Background(), "", "", []*searchmsg.Match{{Entity: &searchmsg.Entity{
			Ref: &searchmsg.Reference{ResourceId: id},
			Id:  id,
		}}}, &userv1beta1.User{Id: &userv1beta1.UserId{}}, thumbnail.NewSourceTypes(nil))
		Expect(err).ToNot(HaveOccurred())

		for _, facet := range []string{"audio", "location", "image", "photo", "video", "motion-photo", "live-photo"} {
			Expect(string(res)).ToNot(ContainSubstring("oc:" + facet))
		}
	})
})

var _ = Describe("searchRequestOf", func() {
	DescribeTable("maps pattern, limit and offset of the report",
		func(search reportSearchFilesSearch, want *searchsvc.SearchRequest) {
			got, err := searchRequestOf(search)
			Expect(err).ToNot(HaveOccurred())
			Expect(got).To(BeComparableTo(want, protocmp.Transform()))
		},
		Entry("the pattern alone, the service applies its default page size",
			reportSearchFilesSearch{Pattern: "notes"}, &searchsvc.SearchRequest{Query: "notes"}),
		Entry("a limit", reportSearchFilesSearch{Pattern: "notes", Limit: 25},
			&searchsvc.SearchRequest{Query: "notes", PageSize: conversions.ToPointer(int32(25))}),
		Entry("no limit", reportSearchFilesSearch{Pattern: "notes", Limit: -1},
			&searchsvc.SearchRequest{Query: "notes", PageSize: conversions.ToPointer(int32(-1))}),
		Entry("an offset pages the merged list", reportSearchFilesSearch{Pattern: "notes", Limit: 25, Offset: 50},
			&searchsvc.SearchRequest{Query: "notes", PageSize: conversions.ToPointer(int32(25)), From: 50}),
	)

	DescribeTable("rejects",
		func(search reportSearchFilesSearch) {
			_, err := searchRequestOf(search)
			Expect(err).To(HaveOccurred())
		},
		Entry("a negative offset", reportSearchFilesSearch{Pattern: "notes", Offset: -1}),
		Entry("a limit below -1", reportSearchFilesSearch{Pattern: "notes", Limit: -2}),
	)
})

var _ = Describe("searchErrorResponse", func() {
	It("passes on what was wrong with a bad request", func() {
		res := searchErrorResponse(merrors.BadRequest("search", "invalid query: missing closing quote"))
		Expect(res.HTTPStatusCode).To(Equal(http.StatusBadRequest))
		Expect(res.Message).To(Equal("invalid query: missing closing quote"))
	})
	DescribeTable("keeps the details of other errors to the log",
		func(err error) {
			res := searchErrorResponse(err)
			Expect(res.HTTPStatusCode).To(Equal(http.StatusInternalServerError))
			Expect(res.Message).To(Equal("could not get search results"))
		},
		Entry("an internal error of the search service", merrors.InternalServerError("search", "open /var/lib/opencloud/storage/users/indexes/x: no such file or directory")),
		Entry("an error that isn't one of the search service", errors.New("dial tcp 10.0.0.1:9220: connect: connection refused")),
	)
})
