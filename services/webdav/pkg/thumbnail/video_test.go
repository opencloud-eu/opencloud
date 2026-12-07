package thumbnail_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/services/webdav/pkg/thumbnail"
)

var _ = Describe("Video", func() {
	It("takes nothing without a URL", func() {
		v := thumbnail.NewVideo("", 512, thumbnail.DefaultVideoFilters)

		Expect(v.Supports("video/mp4")).To(BeFalse())
		Expect(v.Filters("video/mp4")).To(BeEmpty())
	})

	It("takes every video by default, and nothing else", func() {
		v := thumbnail.NewVideo("http://video", 512, thumbnail.DefaultVideoFilters)

		Expect(v.Supports("video/mp4")).To(BeTrue())
		Expect(v.Supports("video/quicktime; codecs=avc1")).To(BeTrue())
		Expect(v.Filters("video/mp4")).To(BeEmpty(), "the generator picks the frame")
		Expect(v.Supports("image/png")).To(BeFalse())
		Expect(v.Supports("not a mime type")).To(BeFalse())
	})

	It("prefers the filters of the exact type over those of its family", func() {
		v := thumbnail.NewVideo("http://video", 512, []string{"video/*:gif(12,4)", " Video/MP4 : seek(0.1) "})

		Expect(v.Filters("video/mp4")).To(Equal("seek(0.1)"))
		Expect(v.Filters("video/webm")).To(Equal("gif(12,4)"))
	})

	It("keeps a chain of filters as it was written", func() {
		v := thumbnail.NewVideo("http://video", 512, []string{"video/*:seek(1M30s):gif(2s,10)"})

		Expect(v.Filters("video/mp4")).To(Equal("seek(1M30s):gif(2s,10)"))
	})

	It("takes only what the list names", func() {
		v := thumbnail.NewVideo("http://video", 512, []string{"video/mp4"})

		Expect(v.Supports("video/mp4")).To(BeTrue())
		Expect(v.Supports("video/webm")).To(BeFalse())
	})

	It("takes nothing with an empty list", func() {
		Expect(thumbnail.NewVideo("http://video", 512, nil).Supports("video/mp4")).To(BeFalse())
	})
})

var _ = Describe("JoinFilterCalls", func() {
	DescribeTable("puts back together what a comma inside parentheses tore apart",
		func(entries, want []string) {
			Expect(thumbnail.JoinFilterCalls(entries)).To(Equal(want))
		},
		Entry("a call with two arguments",
			[]string{"video/*:gif(12", "4)"},
			[]string{"video/*:gif(12,4)"}),
		Entry("a call between plain entries",
			[]string{"video/mp4:seek(0.1)", "video/*:gif(12", "4)", "video/webm"},
			[]string{"video/mp4:seek(0.1)", "video/*:gif(12,4)", "video/webm"}),
		Entry("a chain with more than one comma",
			[]string{"video/*:seek(1m):gif(2s", "10):label(a", "b", "c)"},
			[]string{"video/*:seek(1m):gif(2s,10):label(a,b,c)"}),
		Entry("entries that were never torn",
			[]string{"video/*", "video/mp4:seek(0.1)"},
			[]string{"video/*", "video/mp4:seek(0.1)"}),
		Entry("a stray closing parenthesis, which opens nothing",
			[]string{"video/*:gif)", "video/mp4"},
			[]string{"video/*:gif)", "video/mp4"}),
		Entry("nothing", []string{}, []string{}),
	)
})
