package aggregation_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	searchsvc "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/services/search/v0"
	"github.com/opencloud-eu/opencloud/services/search/pkg/aggregation"
)

var _ = Describe("Observe", func() {
	It("keeps every accumulator, whatever the kind", func() {
		m := &searchsvc.Metric{Kind: searchsvc.MetricKind_METRIC_KIND_MAX}
		for _, v := range []float64{1982, 1971, 2001} {
			aggregation.Observe(m, v)
		}
		Expect(m.GetCount()).To(Equal(int64(3)))
		Expect(m.GetSum()).To(Equal(5954.0))
		Expect(m.GetMin()).To(Equal(1971.0))
		Expect(m.GetMax()).To(Equal(2001.0))
		Expect(m.Value).To(BeNil())
	})

	It("takes the first value as minimum and maximum, a negative one too", func() {
		m := &searchsvc.Metric{}
		aggregation.Observe(m, -3)
		Expect(m.GetMin()).To(Equal(-3.0))
		Expect(m.GetMax()).To(Equal(-3.0))
	})
})

var _ = DescribeTable("DateValue counts whole milliseconds since 1970",
	func(date string, want float64, back string) {
		t, err := time.Parse(time.RFC3339Nano, date)
		Expect(err).ToNot(HaveOccurred())
		Expect(aggregation.DateValue(t)).To(Equal(want))
		Expect(aggregation.ValueDate(want).Format(time.RFC3339Nano)).To(Equal(back))
	},
	Entry("a date", "2021-08-11T08:00:00.987654Z", 1628668800987.0, "2021-08-11T08:00:00.987Z"),
	Entry("a date before 1970", "1969-12-31T23:59:59.9995Z", -1.0, "1969-12-31T23:59:59.999Z"),
)
