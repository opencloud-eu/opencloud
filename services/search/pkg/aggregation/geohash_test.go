package aggregation_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/services/search/pkg/aggregation"
)

var _ = Describe("ParseCell", func() {
	DescribeTable("decodes the bounds of a cell",
		func(key string, minLat, maxLat, minLon, maxLon float64) {
			c, err := aggregation.ParseCell(key)
			Expect(err).ToNot(HaveOccurred())
			Expect([]float64{c.MinLat, c.MaxLat, c.MinLon, c.MaxLon}).To(Equal([]float64{minLat, maxLat, minLon, maxLon}))
		},
		Entry("the cell north-east of 0,0", "s", 0.0, 45.0, 0.0, 45.0),
		Entry("the cell south-west of 0,0", "7", -45.0, 0.0, -45.0, 0.0),
		Entry("the last cell", "z", 45.0, 90.0, 135.0, 180.0),
		Entry("a cell around Skagen", "u4pru", 57.6123046875, 57.65625, 10.37109375, 10.4150390625),
	)

	DescribeTable("rejects what is no cell",
		func(key string) {
			_, err := aggregation.ParseCell(key)
			Expect(err).To(HaveOccurred())
		},
		Entry("empty", ""),
		Entry("a letter outside the alphabet", "a"),
		Entry("upper case", "U4PRU"),
		Entry("longer than the longest cell", "u4pruydqqvjq7"),
	)
})
