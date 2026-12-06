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
