package search_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"

	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

var _ = DescribeTable("ParseQuery geo keys",
	func(query string, wantBadRequest bool) {
		_, err := search.ParseQuery(query)
		if wantBadRequest {
			Expect(err).To(BeAssignableToTypeOf(errtypes.BadRequest("")))
			return
		}
		Expect(err).ToNot(HaveOccurred())
	},
	Entry("geopoint field", `location:geo.distance(48.2, 16.3, 5km)`, false),
	Entry("geopoint field in another spelling", `Location:geo.bbox(47.9, 16.1, 48.3, 16.5)`, false),
	Entry("non-geo field", `name:geo.distance(48.2, 16.3, 5km)`, true),
	Entry("unknown field", `nope:geo.polygon(48.3 16.1, 48.3 16.5, 47.9 16.5)`, true),
	Entry("non-geo field in a group", `name:foo AND (tag:bar OR name:geo.distance(48.2, 16.3, 5km))`, true),
	Entry("field taken from the group", `location:(geo.distance(48.2, 16.3, 5km) OR geo.bbox(47.9, 16.1, 48.3, 16.5))`, false),
	Entry("field taken from an outer group", `location:(name OR (geo.distance(48.2, 16.3, 5km)))`, false),
	Entry("non-geo field taken from the group", `name:(geo.distance(48.2, 16.3, 5km))`, true),
	Entry("no field at all", `geo.distance(48.2, 16.3, 5km)`, true),
	Entry("no field in a group without a key", `(geo.distance(48.2, 16.3, 5km) OR name:foo)`, true),
)
