// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package parser_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	thumbnailsdefaults "github.com/opencloud-eu/opencloud/services/thumbnails/pkg/config/defaults"
	thumbnailsparser "github.com/opencloud-eu/opencloud/services/thumbnails/pkg/config/parser"
	"github.com/opencloud-eu/opencloud/services/webdav/pkg/config/defaults"
	"github.com/opencloud-eu/opencloud/services/webdav/pkg/config/parser"
)

var _ = Describe("ParseConfig", func() {
	BeforeEach(func() {
		GinkgoT().Setenv("OC_CONFIG_DIR", GinkgoT().TempDir())
	})

	// a body webdav allows and the generator refuses is downloaded and posted for nothing
	DescribeTable("reads the maximum input file size the way the thumbnails service does",
		func(env map[string]string, want string) {
			for k, v := range env {
				GinkgoT().Setenv(k, v)
			}

			cfg := defaults.DefaultConfig()
			Expect(parser.ParseConfig(cfg)).To(Succeed())

			generator := thumbnailsdefaults.DefaultConfig()
			Expect(thumbnailsparser.ParseConfig(generator)).To(Succeed())

			Expect(cfg.Thumbnails.MaxInputFileSize).To(Equal(want))
			Expect(generator.Thumbnail.MaxInputImageFileSize).To(Equal(want))
		},
		Entry("from the shared name", map[string]string{
			"OC_THUMBNAILS_MAX_INPUT_IMAGE_FILE_SIZE": "100MB",
		}, "100MB"),
		Entry("from the old name", map[string]string{
			"THUMBNAILS_MAX_INPUT_IMAGE_FILE_SIZE": "20MB",
		}, "20MB"),
		Entry("from the old name when both are set", map[string]string{
			"THUMBNAILS_MAX_INPUT_IMAGE_FILE_SIZE":    "20MB",
			"OC_THUMBNAILS_MAX_INPUT_IMAGE_FILE_SIZE": "100MB",
		}, "20MB"),
	)

	It("refuses an empty Tika thumbnail preset", func() {
		GinkgoT().Setenv("OC_TIKA_THUMBNAIL_PRESET", "")

		Expect(parser.ParseConfig(defaults.DefaultConfig())).To(MatchError(ContainSubstring("OC_TIKA_THUMBNAIL_PRESET")))
	})

	It("takes the thumbnail preset by default and a configured one instead", func() {
		cfg := defaults.DefaultConfig()
		Expect(parser.ParseConfig(cfg)).To(Succeed())
		Expect(cfg.TikaThumbnailPreset).To(Equal("thumbnail"))

		GinkgoT().Setenv("WEBDAV_TIKA_THUMBNAIL_PRESET", "previews")
		cfg = defaults.DefaultConfig()
		Expect(parser.ParseConfig(cfg)).To(Succeed())
		Expect(cfg.TikaThumbnailPreset).To(Equal("previews"))
	})

	It("trims the Tika thumbnail preset, so it reaches the URL as configured", func() {
		GinkgoT().Setenv("OC_TIKA_THUMBNAIL_PRESET", " previews ")

		cfg := defaults.DefaultConfig()
		Expect(parser.ParseConfig(cfg)).To(Succeed())
		Expect(cfg.TikaThumbnailPreset).To(Equal("previews"))
	})

	It("makes no preview of a video by default", func() {
		cfg := defaults.DefaultConfig()
		Expect(parser.ParseConfig(cfg)).To(Succeed())
		Expect(cfg.Thumbnails.VideoGeneratorURL).To(BeEmpty())
		Expect(cfg.Thumbnails.VideoFilters).To(Equal([]string{"video/*"}))
	})

	It("keeps a filter call with a comma in one entry", func() {
		GinkgoT().Setenv("WEBDAV_THUMBNAILS_VIDEO_FILTERS", "video/mp4:seek(0.1),video/*:gif(12,4)")

		cfg := defaults.DefaultConfig()
		Expect(parser.ParseConfig(cfg)).To(Succeed())
		Expect(cfg.Thumbnails.VideoFilters).To(Equal([]string{"video/mp4:seek(0.1)", "video/*:gif(12,4)"}))
	})

	It("refuses a video generator without a box to extract in", func() {
		GinkgoT().Setenv("WEBDAV_THUMBNAILS_VIDEO_GENERATOR_URL", "http://imagorvideo:8000")
		GinkgoT().Setenv("WEBDAV_THUMBNAILS_VIDEO_RESOLUTION", "0")

		Expect(parser.ParseConfig(defaults.DefaultConfig())).To(MatchError(ContainSubstring("WEBDAV_THUMBNAILS_VIDEO_RESOLUTION")))
	})

	It("refuses a Tika thumbnail preset of only blanks", func() {
		GinkgoT().Setenv("OC_TIKA_THUMBNAIL_PRESET", "  ")

		Expect(parser.ParseConfig(defaults.DefaultConfig())).To(MatchError(ContainSubstring("OC_TIKA_THUMBNAIL_PRESET")))
	})
})
