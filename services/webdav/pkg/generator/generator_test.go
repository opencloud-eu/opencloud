package generator_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/services/webdav/pkg/generator"
)

var _ = Describe("ParseMaxInputFileSize", func() {
	DescribeTable("reads a size the way the thumbnails service did",
		func(input string, want uint64, wantErr bool) {
			got, err := generator.ParseMaxInputFileSize(input)
			if wantErr {
				Expect(err).To(HaveOccurred())

				return
			}

			Expect(err).ToNot(HaveOccurred())
			Expect(got).To(Equal(want))
		},
		Entry("empty means no limit", "", uint64(0), false),
		Entry("plain bytes", "1234", uint64(1234), false),
		Entry("KB is decimal", "50KB", uint64(50_000), false),
		Entry("KiB is binary", "50KiB", uint64(50*1024), false),
		Entry("MB is decimal", "5MB", uint64(5_000_000), false),
		Entry("MiB is binary", "5MiB", uint64(5*1024*1024), false),
		Entry("GB is decimal", "2GB", uint64(2_000_000_000), false),
		Entry("GiB is binary", "2GiB", uint64(2*1024*1024*1024), false),
		Entry("TB", "2TB", uint64(2_000_000_000_000), false),
		Entry("whitespace around the value", "  5MB  ", uint64(5_000_000), false),
		Entry("space before the suffix", "5 MB", uint64(5_000_000), false),
		Entry("a lowercase unit", "50kB", uint64(0), true),
		Entry("not a size", "abc", uint64(0), true),
		Entry("a negative size", "-5MB", uint64(0), true),
	)
})

var _ = Describe("Formats", func() {
	DescribeTable("names the format the generator's filter uses for a type",
		func(contentType, want string) {
			Expect(generator.NewFormats(nil).For(contentType)).To(Equal(want))
		},
		Entry("png", "image/png", "png"),
		Entry("gif", "image/gif", "gif"),
		Entry("jpeg", "image/jpeg", "jpg"),
		Entry("a type with parameters", "image/jpeg; q=1", "jpg"),
		Entry("webp, which the built-in generator cannot write", "image/webp", ""),
		Entry("an icon, which no generator writes", "image/vnd.microsoft.icon", ""),
		Entry("nonsense", "not a mime type", ""),
	)

	It("takes a format the built-in generator cannot write, for a generator that can", func() {
		formats := generator.NewFormats([]string{" Image/WEBP : WebP "})

		Expect(formats.For("image/webp")).To(Equal("webp"))
		Expect(formats.For("image/gif")).To(Equal("gif"), "a default nobody touched still answers")
	})

	It("takes an empty format as no format", func() {
		Expect(generator.NewFormats([]string{"image/png:"}).For("image/png")).To(BeEmpty())
	})
})

var _ = Describe("BuildURL", func() {
	DescribeTable("renders the generator's image endpoint",
		func(base string, width, height int32, operation, format string, noUpscale bool, want string) {
			Expect(generator.BuildURL(base, width, height, operation, format, noUpscale)).To(Equal(want))
		},
		Entry("fill asks for the interesting region of the box",
			"http://generator", int32(128), int32(128), generator.OpFill, "jpeg", false,
			"http://generator/unsafe/128x128/smart/filters:format(jpeg)/"),
		Entry("fill with no_upscale caps the resize at the source size",
			"http://generator", int32(128), int32(128), generator.OpFill, "jpeg", true,
			"http://generator/unsafe/128x128/smart/filters:no_upscale():format(jpeg)/"),
		Entry("fit-in preserves the aspect ratio within the box",
			"http://generator", int32(1024), int32(1024), generator.OpFitIn, "jpeg", false,
			"http://generator/unsafe/fit-in/1024x1024/filters:format(jpeg)/"),
		Entry("stretch resizes to the exact box",
			"http://generator/", int32(64), int32(32), generator.OpStretch, "png", false,
			"http://generator/unsafe/stretch/64x32/filters:format(png)/"),
	)
})

var _ = Describe("BuildExtractURL", func() {
	DescribeTable("renders the video generator's endpoint",
		func(base string, edge int, filters, want string) {
			Expect(generator.BuildExtractURL(base, edge, filters)).To(Equal(want))
		},
		Entry("fits the frame into the box and never enlarges it",
			"http://video", 512, "format(jpg)",
			"http://video/unsafe/fit-in/512x512/filters:no_upscale():format(jpg)/"),
		Entry("hands a chain of filters on as it was configured",
			"http://video/", 320, "seek(1m):gif(2s,10):format(webp)",
			"http://video/unsafe/fit-in/320x320/filters:no_upscale():seek(1m):gif(2s,10):format(webp)/"),
		Entry("asks for nothing but the box without filters",
			"http://video", 512, "",
			"http://video/unsafe/fit-in/512x512/filters:no_upscale()/"),
	)
})

var _ = Describe("LookupType", func() {
	byType := map[string]string{
		"video/*":   "family",
		"video/mp4": "exact",
	}

	It("prefers the exact type over its family", func() {
		value, ok := generator.LookupType(byType, "video/mp4")
		Expect(ok).To(BeTrue())
		Expect(value).To(Equal("exact"))
	})

	It("falls back to the family", func() {
		value, ok := generator.LookupType(byType, "video/quicktime")
		Expect(ok).To(BeTrue())
		Expect(value).To(Equal("family"))
	})

	It("finds nothing for another family", func() {
		_, ok := generator.LookupType(byType, "image/png")
		Expect(ok).To(BeFalse())
	})

	It("finds nothing for what is no type", func() {
		_, ok := generator.LookupType(byType, "video")
		Expect(ok).To(BeFalse())
	})
})

var _ = Describe("JoinCalls", func() {
	DescribeTable("puts back together what a comma inside parentheses tore apart",
		func(entries, want []string) {
			Expect(generator.JoinCalls(entries)).To(Equal(want))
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
