// Package jxl decodes and encodes JPEG XL images.
//
// Decoding covers both Modular and VarDCT codestreams. Encoding writes a
// single frame from sRGB input, lossy VarDCT by default and Modular when
// [EncodeOptions.Lossless] is set. An alpha channel is always kept losslessly.
//
// [DecodeExif] parses the Exif metadata of a file, while [RawExif] and
// [RawXMP] return the payloads whole, decompressing boxes the file stores
// Brotli compressed. All three report [ErrNoExif] or [ErrNoXMP] when the file
// carries no such box. [BrotliDecode] decompresses the payload of a brob box
// for callers that read the container boxes themselves.
package jxl

import (
	"errors"
	"image"
	"io"
	"math"
)

// ErrInvalid means the bitstream is malformed. ErrUnsupported means it is
// well-formed but uses a feature this decoder does not implement.
var (
	ErrInvalid     = errors.New("jxl: invalid bitstream")
	ErrUnsupported = errors.New("jxl: unsupported feature")
)

// ErrFrameTooLarge is returned when a frame's area exceeds
// Options.FrameSizeLimit.
var ErrFrameTooLarge = errors.New("jxl: frame exceeds size limit")

// DefaultLevel is the codestream level enforced when Options.Level is zero.
const DefaultLevel = 5

// DefaultFrameSizeLimit is the frame area, in pixels, accepted when
// Options.FrameSizeLimit is zero.
const DefaultFrameSizeLimit = min(16384*16384, math.MaxInt>>6)

// DefaultMaxFrames bounds the frames a decode reads from a codestream.
const DefaultMaxFrames = 1024

// Options configure a decode.
type Options struct {
	// Level is the codestream level to accept. Zero means DefaultLevel.
	Level int
	// Threads bounds the goroutines decoding one frame. Zero means GOMAXPROCS,
	// one decodes serially.
	Threads int
	// FrameSizeLimit bounds a frame's area in pixels, so that a corrupt or
	// hostile header cannot ask for an unbounded allocation. Zero means
	// DefaultFrameSizeLimit; a negative value removes the limit.
	FrameSizeLimit int
	// MaxFrames bounds the frames a decode reads from a codestream. Zero
	// means DefaultMaxFrames; a negative value removes the limit.
	MaxFrames int
	// PreferredColor is the colour encoding to render XYB-encoded images
	// in, for example SRGB(), instead of the one the codestream signals.
	// WantICC must be false. The image keeps its own number of channels
	// whatever Space says, but a Gray encoding needs no primaries, and an
	// RGB image rendered in one uses sRGB primaries. As with a signalled
	// encoding, a gray image is rendered in linear sRGB when the white point
	// is not D65. It does not apply to images not XYB encoded, whose samples
	// are decoded in their own colour space. ColorInfo reports the encoding
	// the samples are in.
	PreferredColor *ColorEncoding
	// PackedRGB makes 8-bit color images without alpha decode to *RGB,
	// three bytes per pixel, instead of *image.NRGBA.
	PackedRGB bool
	// KeepOrientation returns the pixels as stored, without applying the
	// codestream orientation that DecodeHeader reports.
	KeepOrientation bool
	// Force16Bit decodes images of 8 bits or fewer to the same 16-bit types
	// as deeper images, *image.NRGBA64 or *image.Gray16, keeping the
	// precision of the decoder's float samples for callers that convert
	// colors after decoding. It takes precedence over PackedRGB.
	Force16Bit bool
}

func options(opts []Options) Options {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.Level == 0 {
		o.Level = DefaultLevel
	}

	return o
}

// ColorInfo reports the color space of the decoded samples, as CICP code
// points, as a full ColorEncoding, or as the ICC profile the codestream
// carried.
//
// XYB-encoded images are rendered by the decoder, so ColorInfo describes the
// space they were rendered in rather than the one the codestream signals.
type ColorInfo struct {
	// Primaries and Transfer are CICP (ITU-T H.273) code points, 2 for
	// unspecified when CICP cannot express the encoding, as with custom
	// primaries, a white point the primaries code does not imply, most pure
	// gamma transfers and ICC profiles. Encoding has the complete encoding.
	Primaries uint16
	Transfer  uint16
	Matrix    uint16
	// ICCP is the ICC profile of the samples, set when Encoding.WantICC is.
	ICCP []byte
	// Encoding is the colour encoding of the samples.
	Encoding ColorEncoding
	// OriginalICCP is the ICC profile of an XYB-encoded image whose samples
	// the decoder rendered in the space Encoding describes instead. It is
	// the colour space of the original image, not of the samples.
	OriginalICCP []byte
}

// JXL is every frame of a file, with the delay of each in seconds.
type JXL struct {
	Image []image.Image
	Delay []float64
	Loops int
	Color ColorInfo
}

// Float is the decoder's native output: interleaved float32 samples per frame,
// in the image's own color space.
type Float struct {
	Width    int
	Height   int
	Channels int
	// Frames each hold Width*Height*Channels samples, row-major.
	Frames [][]float32
	Color  ColorInfo
}

// Decode reads a JPEG XL image as *image.NRGBA, or *image.NRGBA64 above 8
// bits. Grayscale without alpha gives *image.Gray or *image.Gray16, and with
// Options.PackedRGB opaque 8-bit color gives *RGB.
func Decode(r io.Reader, opts ...Options) (image.Image, error) {
	img, _, err := DecodeColor(r, opts...)

	return img, err
}

// DecodeColor reads a JPEG XL image and reports the color space it came from.
func DecodeColor(r io.Reader, opts ...Options) (image.Image, ColorInfo, error) {
	return decodeFirst(r, options(opts))
}

// DecodeAll reads every frame of a JPEG XL file. A still image gives one frame.
func DecodeAll(r io.Reader, opts ...Options) (*JXL, error) {
	return decodeAll(r, options(opts))
}

// DecodeFloat reads a JPEG XL file into the decoder's native float samples,
// without converting to an image.Image.
func DecodeFloat(r io.Reader, opts ...Options) (*Float, error) {
	return decodeFloat(r, options(opts))
}

// DecodeConfig reads the dimensions and color model without decoding pixels.
func DecodeConfig(r io.Reader) (image.Config, error) {
	return readGrowing(r, decodeConfig)
}

func decode(r io.Reader) (image.Image, error) { return Decode(r) }

func init() {
	image.RegisterFormat("jxl", sigCodestream, decode, DecodeConfig)
	image.RegisterFormat("jxl", sigContainer, decode, DecodeConfig)
}
