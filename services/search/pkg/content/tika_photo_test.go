package content

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	libregraph "github.com/opencloud-eu/libre-graph-api-go"
)

var _ = Describe("getPhoto", func() {
	It("maps the exif metadata to the photo facet", func() {
		photo := Tika{}.getPhoto(map[string][]string{
			"tiff:Make":             {"Canon"},
			"tiff:Model":            {"Canon EOS 5D"},
			"exif:ExposureTime":     {"0.001"},
			"exif:FNumber":          {"1.8"},
			"exif:FocalLength":      {"50"},
			"exif:IsoSpeedRatings":  {"100"},
			"tiff:Orientation":      {"1"},
			"exif:DateTimeOriginal": {"2018-01-01T12:34:56"},
		})
		Expect(photo).ToNot(BeNil())
		Expect(photo.CameraMake).To(Equal(libregraph.PtrString("Canon")))
		Expect(photo.CameraModel).To(Equal(libregraph.PtrString("Canon EOS 5D")))
		Expect(photo.ExposureNumerator).To(Equal(libregraph.PtrFloat64(1)))
		Expect(photo.ExposureDenominator).To(Equal(libregraph.PtrFloat64(1000)))
		Expect(photo.FNumber).To(Equal(libregraph.PtrFloat64(1.8)))
		Expect(photo.FocalLength).To(Equal(libregraph.PtrFloat64(50)))
		Expect(photo.Iso).To(Equal(libregraph.PtrInt32(100)))
		Expect(photo.Orientation).To(Equal(libregraph.PtrInt32(1)))
		Expect(photo.TakenDateTime).To(Equal(libregraph.PtrTime(time.Date(2018, 1, 1, 12, 34, 56, 0, time.UTC))))
	})

	It("takes the iso of the shot, not the canon maker note base iso", func() {
		photo := Tika{}.getPhoto(map[string][]string{
			"exif:IsoSpeedRatings": {"800"},
			"Base ISO":             {"256"},
			"img:Base ISO":         {"256"},
		})
		Expect(photo).ToNot(BeNil())
		Expect(photo.Iso).To(Equal(libregraph.PtrInt32(800)))
	})

	It("takes the creation time of a video as its taken date", func() {
		photo := Tika{}.getPhoto(map[string][]string{
			"Content-Type":    {"video/mp4"},
			"dcterms:created": {"2022-09-08T17:50:43Z"},
		})
		Expect(photo).ToNot(BeNil())
		Expect(photo.TakenDateTime).To(Equal(libregraph.PtrTime(time.Date(2022, 9, 8, 17, 50, 43, 0, time.UTC))))
	})

	It("has no taken date for a video without a creation time", func() {
		Expect(Tika{}.getPhoto(map[string][]string{
			"Content-Type":    {"video/mp4"},
			"dcterms:created": {"1904-01-01T00:00:00Z"},
		})).To(BeNil())
	})

	It("turns the creation time of a video into UTC", func() {
		photo := Tika{}.getPhoto(map[string][]string{
			"Content-Type":    {"video/quicktime"},
			"dcterms:created": {"2022-09-08T19:50:43+02:00"},
		})
		Expect(photo).ToNot(BeNil())
		Expect(photo.TakenDateTime).To(Equal(libregraph.PtrTime(time.Date(2022, 9, 8, 17, 50, 43, 0, time.UTC))))
	})

	It("falls back to the creation time of a video when its exif time is unreadable", func() {
		photo := Tika{}.getPhoto(map[string][]string{
			"Content-Type":          {"video/mp4"},
			"exif:DateTimeOriginal": {"not a date"},
			"dcterms:created":       {"2022-09-08T17:50:43Z"},
		})
		Expect(photo).ToNot(BeNil())
		Expect(photo.TakenDateTime).To(Equal(libregraph.PtrTime(time.Date(2022, 9, 8, 17, 50, 43, 0, time.UTC))))
	})

	It("has no taken date for a video whose creation time is missing or unreadable", func() {
		Expect(Tika{}.getPhoto(map[string][]string{
			"Content-Type": {"video/mp4"},
		})).To(BeNil())
		Expect(Tika{}.getPhoto(map[string][]string{
			"Content-Type":    {"video/mp4"},
			"dcterms:created": {"not a date"},
		})).To(BeNil())
	})

	It("does not take the creation date of a file that is no video", func() {
		Expect(Tika{}.getPhoto(map[string][]string{
			"Content-Type":    {"application/pdf"},
			"dcterms:created": {"2022-09-08T17:50:43Z"},
		})).To(BeNil())
	})

	It("returns nil when no photo metadata is present", func() {
		Expect(Tika{}.getPhoto(map[string][]string{})).To(BeNil())
	})
})
