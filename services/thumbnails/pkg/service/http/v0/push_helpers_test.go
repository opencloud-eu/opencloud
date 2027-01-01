package svc

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/thumbnails/pkg/config/defaults"
	"golang.org/x/image/bmp"
)

// pngSource is a png of the given size, its pixels varying so a resize is visible.
func pngSource(width, height int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.Set(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 128, A: 255})
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}

	return buf.Bytes()
}

// jpegSource is a jpeg of the given size.
func jpegSource(width, height int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.Set(x, y, color.RGBA{R: uint8(x % 256), G: 64, B: uint8(y % 256), A: 255})
		}
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		panic(err)
	}

	return buf.Bytes()
}

// cornerSource is a blue 60x30 jpeg with a red top left corner, so a rotation
// can be told from the corner the red ends up in.
func cornerSource() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 60, 30))
	for y := range 30 {
		for x := range 60 {
			c := color.RGBA{B: 255, A: 255}
			if x < 16 && y < 16 {
				c = color.RGBA{R: 255, A: 255}
			}
			img.Set(x, y, c)
		}
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 100}); err != nil {
		panic(err)
	}

	return buf.Bytes()
}

// withSegment puts an application segment in front of everything else in a jpeg.
func withSegment(source []byte, marker byte, payload string) []byte {
	size := len(payload) + 2

	return slices.Concat(source[:2], []byte{0xff, marker, byte(size >> 8), byte(size)}, []byte(payload), source[2:])
}

// withOrientation adds EXIF data that holds nothing but the orientation.
func withOrientation(source []byte, orientation byte) []byte {
	return withSegment(source, 0xe1, "Exif\x00\x00II*\x00\x08\x00\x00\x00"+
		"\x01\x00"+orientationTag(orientation)+"\x00\x00\x00\x00")
}

// withOrientationAndBrokenTag adds EXIF data with a readable orientation and a
// sub-IFD whose only tag has no value.
func withOrientationAndBrokenTag(source []byte, orientation byte) []byte {
	return withSegment(source, 0xe1, "Exif\x00\x00II*\x00\x08\x00\x00\x00"+
		"\x02\x00"+orientationTag(orientation)+"\x69\x87\x04\x00\x01\x00\x00\x00\x26\x00\x00\x00\x00\x00\x00\x00"+
		"\x01\x00\x86\x92\x07\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00")
}

func orientationTag(orientation byte) string {
	return "\x12\x01\x03\x00\x01\x00\x00\x00" + string([]byte{orientation}) + "\x00\x00\x00"
}

// bmpSource is a bmp, a format this service reads but cannot write.
func bmpSource(width, height int) []byte {
	var buf bytes.Buffer
	if err := bmp.Encode(&buf, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
		panic(err)
	}

	return buf.Bytes()
}

// gifSource is an animated gif whose frames are solid colours, so preserved
// animation can be told apart from a flattened one.
func gifSource(width, height, frames int) []byte {
	pal := color.Palette{color.RGBA{255, 0, 0, 255}, color.RGBA{0, 255, 0, 255}, color.RGBA{0, 0, 255, 255}}
	g := &gif.GIF{}
	for i := range frames {
		frame := image.NewPaletted(image.Rect(0, 0, width, height), pal)
		for y := range height {
			for x := range width {
				frame.SetColorIndex(x, y, uint8(i%len(pal)))
			}
		}
		g.Image = append(g.Image, frame)
		g.Delay = append(g.Delay, 10)
	}

	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, g); err != nil {
		panic(err)
	}

	return buf.Bytes()
}

// multipartBody wraps the source the way webdav does, with the part typed.
func multipartBody(source []byte, partType string) (*bytes.Buffer, string) {
	GinkgoHelper()

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="image"; filename="test.png"`)
	if partType != "" {
		h.Set("Content-Type", partType)
	}

	part, err := writer.CreatePart(h)
	Expect(err).ToNot(HaveOccurred())
	_, err = part.Write(source)
	Expect(err).ToNot(HaveOccurred())
	Expect(writer.Close()).To(Succeed())

	return body, writer.FormDataContentType()
}

// testService is the real service with the configured input limits; 0 disables a
// bound.
func testService(maxWidth, maxHeight int) Service {
	GinkgoHelper()

	cfg := defaults.DefaultConfig()
	defaults.EnsureDefaults(cfg)
	cfg.Thumbnail.MaxInputWidth, cfg.Thumbnail.MaxInputHeight = maxWidth, maxHeight

	return NewService(Logger(log.NopLogger()), Config(cfg))
}

// testServiceFrames is the real service with a frame limit and no size bound.
func testServiceFrames(maxFrames int) Service {
	GinkgoHelper()

	cfg := defaults.DefaultConfig()
	defaults.EnsureDefaults(cfg)
	cfg.Thumbnail.MaxInputWidth, cfg.Thumbnail.MaxInputHeight = 0, 0
	cfg.Thumbnail.MaxAnimationFrames = maxFrames

	return NewService(Logger(log.NopLogger()), Config(cfg))
}

// testServiceBody is the real service with a maximum posted image size.
// testServiceOutput is the real service with the configured ceiling on the box a
// request may ask for.
func testServiceOutput(maxWidth, maxHeight int) Service {
	GinkgoHelper()

	cfg := defaults.DefaultConfig()
	defaults.EnsureDefaults(cfg)
	cfg.Thumbnail.MaxOutputWidth, cfg.Thumbnail.MaxOutputHeight = maxWidth, maxHeight

	return NewService(Logger(log.NopLogger()), Config(cfg))
}

func testServiceBody(maxSize string) Service {
	GinkgoHelper()

	cfg := defaults.DefaultConfig()
	defaults.EnsureDefaults(cfg)
	cfg.Thumbnail.MaxInputImageFileSize = maxSize

	return NewService(Logger(log.NopLogger()), Config(cfg))
}

// gifFrameBomb declares a one pixel screen and one frame of 20000x20000.
func gifFrameBomb() []byte {
	g := []byte("GIF89a")
	g = append(g, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00)
	g = append(g, 0x2c, 0x00, 0x00, 0x00, 0x00, 0x20, 0x4e, 0x20, 0x4e, 0x00)
	g = append(g, 0x02, 0x00)
	g = append(g, 0x3b)

	return g
}

// postTo sends a source with an explicit part type to a path on the given service.
func postTo(handler http.Handler, path string, source []byte, partType string) *httptest.ResponseRecorder {
	GinkgoHelper()

	body, contentType := multipartBody(source, partType)
	req := httptest.NewRequest(http.MethodPost, path, body)
	req.Header.Set("Content-Type", contentType)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	return rec
}

// redCorner names the corner of a cornerSource thumbnail that is red, along with
// the size of the thumbnail.
func redCorner(rec *httptest.ResponseRecorder) (string, image.Point) {
	GinkgoHelper()

	Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
	img, err := png.Decode(bytes.NewReader(rec.Body.Bytes()))
	Expect(err).ToNot(HaveOccurred())

	size := img.Bounds().Size()
	red := []string{}
	for corner, p := range map[string]image.Point{
		"top left":     {4, 4},
		"top right":    {size.X - 5, 4},
		"bottom left":  {4, size.Y - 5},
		"bottom right": {size.X - 5, size.Y - 5},
	} {
		if r, _, b, _ := img.At(p.X, p.Y).RGBA(); r > b {
			red = append(red, corner)
		}
	}
	Expect(red).To(HaveLen(1))

	return red[0], size
}

// decodedGIF is the animation in a response.
func decodedGIF(rec *httptest.ResponseRecorder) *gif.GIF {
	GinkgoHelper()

	g, err := gif.DecodeAll(bytes.NewReader(rec.Body.Bytes()))
	Expect(err).ToNot(HaveOccurred(), "the response should be a decodable gif")

	return g
}
