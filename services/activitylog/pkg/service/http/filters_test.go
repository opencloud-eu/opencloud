package http

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/services/activitylog/pkg/service/activitylog"
)

const filteredItem = "itemid:storage$space!item"

var _ = DescribeTable("getFilters reads the filters",
	func(query string, wantLimit int) {
		_, limit, _, _, _, err := (&svc{}).getFilters(query)
		Expect(err).ToNot(HaveOccurred())
		Expect(limit).To(Equal(wantLimit))
	},
	Entry("joined with AND", filteredItem+" AND limit:5 AND sort:desc", 5),
	Entry("without an operator", filteredItem+" limit:5 sort:desc", 5),
	Entry("in brackets", filteredItem+" (limit:5)", 5),
	Entry("of one date keyword", filteredItem+" date:today", 0),
)

var _ = DescribeTable("getFilters refuses every operator but AND",
	func(query string) {
		_, _, _, _, _, err := (&svc{}).getFilters(query)
		Expect(err).To(MatchError("only AND operator is supported"))
	},
	Entry("OR", filteredItem+" OR limit:5"),
	Entry("OR in brackets", filteredItem+" (depth:1 OR depth:2)"),
	Entry("NOT", filteredItem+" NOT depth:1"),
	Entry("the same key twice", "depth:1 depth:2 "+filteredItem),
	Entry("the same key twice around another", "depth:1 "+filteredItem+" depth:2"),
	Entry("two date keywords", filteredItem+" date:today date:yesterday"),
)

var _ = DescribeTable("getFilters takes a date as its whole day",
	func(restriction, timestamp string, want bool) {
		_, _, prefilter, _, _, err := (&svc{}).getFilters(filteredItem + " AND " + restriction)
		Expect(err).ToNot(HaveOccurred())

		at, err := time.ParseInLocation("2006-01-02T15:04:05", timestamp, time.Local)
		Expect(err).ToNot(HaveOccurred())
		Expect(prefilter(activitylog.RawActivity{Timestamp: at})).To(Equal(want))
	},
	Entry("date:D keeps the first second", "date:2022-03-15", "2022-03-15T00:00:00", true),
	Entry("date:D keeps the last second", "date:2022-03-15", "2022-03-15T23:59:59", true),
	Entry("date=D keeps the last second", "date=2022-03-15", "2022-03-15T23:59:59", true),
	Entry("date:D drops the day before", "date:2022-03-15", "2022-03-14T23:59:59", false),
	Entry("date:D drops the day after", "date:2022-03-15", "2022-03-16T00:00:00", false),
	Entry("date<=D keeps the day", "date<=2022-03-15", "2022-03-15T23:59:59", true),
	Entry("date<=D drops the day after", "date<=2022-03-15", "2022-03-16T00:00:00", false),
	Entry("date<D keeps the day before", "date<2022-03-15", "2022-03-14T23:59:59", true),
	Entry("date<D drops the day", "date<2022-03-15", "2022-03-15T00:00:00", false),
	Entry("date>=D keeps the day", "date>=2022-03-15", "2022-03-15T00:00:00", true),
	Entry("date>=D drops the day before", "date>=2022-03-15", "2022-03-14T23:59:59", false),
	Entry("date>D keeps the day after", "date>2022-03-15", "2022-03-16T00:00:00", true),
	Entry("date>D drops the day", "date>2022-03-15", "2022-03-15T23:59:59", false),
)
