package jxlmeta

import (
	"fmt"

	"github.com/kovidgoyal/imaging/prism/meta"
)

// ColorSpace is the color space of the JPEG XL ColourEncoding bundle.
type ColorSpace uint32

const (
	ColorSpaceRGB ColorSpace = iota
	ColorSpaceGray
	ColorSpaceXYB
	ColorSpaceUnknown
)

type WhitePoint uint32

const (
	WhitePointD65    WhitePoint = 1
	WhitePointCustom WhitePoint = 2
	WhitePointE      WhitePoint = 10
	WhitePointDCI    WhitePoint = 11
)

type Primaries uint32

const (
	PrimariesSRGB   Primaries = 1
	PrimariesCustom Primaries = 2
	PrimariesBT2100 Primaries = 9
	PrimariesP3     Primaries = 11
)

// TransferFunction values are the same as the corresponding CICP code points.
type TransferFunction uint32

const (
	TransferBT709   TransferFunction = 1
	TransferUnknown TransferFunction = 2
	TransferLinear  TransferFunction = 8
	TransferSRGB    TransferFunction = 13
	TransferPQ      TransferFunction = 16
	TransferDCI     TransferFunction = 17
	TransferHLG     TransferFunction = 18
)

type RenderingIntent uint32

const (
	IntentPerceptual RenderingIntent = iota
	IntentRelative
	IntentSaturation
	IntentAbsolute
)

// XY is a CIE xy chromaticity
type XY = meta.XY

// ColorEncoding is the JPEG XL ColourEncoding bundle
type ColorEncoding struct {
	// When true the color space is described by an ICC profile embedded
	// (compressed) in the codestream after the header and all fields below
	// other than Space are meaningless.
	WantICC         bool
	Space           ColorSpace
	WhitePoint      WhitePoint
	WhiteXY         XY // only valid when WhitePoint == WhitePointCustom
	Primaries       Primaries
	PrimariesXY     [3]XY // red, green, blue. Only valid when Primaries == PrimariesCustom
	HaveGamma       bool
	Gamma           float64 // the encoding (OETF) exponent, e.g. 1/2.2. Valid when HaveGamma is true
	Transfer        TransferFunction
	RenderingIntent RenderingIntent
}

// Orientation has the same meaning as the EXIF orientation values
type Orientation uint32

const OrientationIdentity Orientation = 1

func (o Orientation) Transposes() bool { return o > 4 }

type ExtraChannelType uint32

const (
	ExtraChannelAlpha ExtraChannelType = iota
	ExtraChannelDepth
	ExtraChannelSpotColor
	ExtraChannelSelectionMask
	ExtraChannelBlack
	ExtraChannelCFA
	ExtraChannelThermal
	ExtraChannelUnknown  ExtraChannelType = 15
	ExtraChannelOptional ExtraChannelType = 16
)

type BitDepth struct {
	FloatSamples  bool
	BitsPerSample uint32
	ExponentBits  uint32
}

type ExtraChannel struct {
	Type            ExtraChannelType
	BitDepth        BitDepth
	DimShift        uint32
	Name            string
	AlphaAssociated bool
}

type Animation struct {
	TicksPerSecondNumerator, TicksPerSecondDenominator uint32
	NumLoops                                           uint32 // 0 means infinite
	HaveTimecodes                                      bool
}

// Header is the information from the codestream SizeHeader and ImageMetadata
type Header struct {
	// Size of the coded image, before orientation is applied
	CodedWidth, CodedHeight uint32
	Orientation             Orientation
	HaveAnimation           bool
	Animation               Animation
	BitDepth                BitDepth
	ExtraChannels           []ExtraChannel
	XYBEncoded              bool
	Color                   ColorEncoding
	IntensityTarget         float32
}

// The size of the image as displayed, i.e. after orientation is applied
func (h *Header) DisplaySize() (w, h_ uint32) {
	if h.Orientation.Transposes() {
		return h.CodedHeight, h.CodedWidth
	}
	return h.CodedWidth, h.CodedHeight
}

func (h *Header) AlphaChannel() *ExtraChannel {
	for i := range h.ExtraChannels {
		if h.ExtraChannels[i].Type == ExtraChannelAlpha {
			return &h.ExtraChannels[i]
		}
	}
	return nil
}

func (h *Header) HasAlpha() bool { return h.AlphaChannel() != nil }

func (h *Header) IsGray() bool { return h.Color.Space == ColorSpaceGray }

var aspectRatios = [8][2]uint64{{0, 0}, {1, 1}, {12, 10}, {4, 3}, {3, 2}, {16, 9}, {5, 4}, {2, 1}}

func xsizeFromRatio(r *bitReader, ysize uint64, ratio uint64, read_coded func() uint64) uint64 {
	if ratio == 0 {
		return read_coded()
	}
	a := aspectRatios[ratio]
	return ysize * a[0] / a[1]
}

func readSize(r *bitReader) (w, h uint32) {
	small := r.bit()
	var ysize uint64
	if small {
		ysize = (r.bits(5) + 1) * 8
	} else {
		ysize = uint64(r.u32(nbits(9), nbits(13), nbits(18), nbits(30))) + 1
	}
	ratio := r.bits(3)
	xsize := xsizeFromRatio(r, ysize, ratio, func() uint64 {
		if small {
			return (r.bits(5) + 1) * 8
		}
		return uint64(r.u32(nbits(9), nbits(13), nbits(18), nbits(30))) + 1
	})
	if xsize == 0 || xsize > 1<<32-1 {
		r.fail(errInvalid)
		return
	}
	return uint32(xsize), uint32(ysize)
}

func skipPreviewSize(r *bitReader) {
	div8 := r.bit()
	read := func() uint64 {
		if div8 {
			return uint64(r.u32(val(16), val(32), bitsOff(5, 1), bitsOff(9, 33))) * 8
		}
		return uint64(r.u32(nbits(6), bitsOff(8, 64), bitsOff(10, 320), bitsOff(12, 1344))) + 1
	}
	ysize := read()
	xsizeFromRatio(r, ysize, r.bits(3), read)
}

func (b *BitDepth) read(r *bitReader) {
	b.FloatSamples = r.bit()
	if b.FloatSamples {
		b.BitsPerSample = r.u32(val(32), val(16), val(24), bitsOff(6, 1))
		b.ExponentBits = uint32(r.bits(4)) + 1
		mantissa := int(b.BitsPerSample) - int(b.ExponentBits) - 1
		if b.ExponentBits < 2 || b.ExponentBits > 8 || mantissa < 2 || mantissa > 23 {
			r.fail(errInvalid)
		}
	} else {
		b.BitsPerSample = r.u32(val(8), val(10), val(12), bitsOff(6, 1))
		if b.BitsPerSample > 31 {
			r.fail(errInvalid)
		}
	}
}

func (r *bitReader) str() string {
	n := r.u32(val(0), nbits(4), bitsOff(5, 16), bitsOff(10, 48))
	b := make([]byte, 0, n)
	for range n {
		if r.err != nil {
			return ""
		}
		b = append(b, byte(r.bits(8)))
	}
	return string(b)
}

func (e *ExtraChannel) read(r *bitReader) {
	*e = ExtraChannel{Type: ExtraChannelAlpha, BitDepth: BitDepth{BitsPerSample: 8}}
	if r.bit() { // all_default
		return
	}
	e.Type = ExtraChannelType(r.enum())
	if e.Type > ExtraChannelOptional || (e.Type > ExtraChannelThermal && e.Type < ExtraChannelUnknown) {
		r.fail(errInvalid)
		return
	}
	e.BitDepth.read(r)
	e.DimShift = r.u32(val(0), val(3), val(4), bitsOff(3, 1))
	e.Name = r.str()
	switch e.Type {
	case ExtraChannelAlpha:
		e.AlphaAssociated = r.bit()
	case ExtraChannelSpotColor:
		r.bits(16 * 4)
	case ExtraChannelCFA:
		r.u32(val(1), nbits(2), bitsOff(4, 3), bitsOff(8, 19))
	}
}

func readCustomXY(r *bitReader) XY {
	d := [4]u32dist{nbits(19), bitsOff(19, 524288), bitsOff(20, 1048576), bitsOff(21, 2097152)}
	x := unpackSigned(r.u32(d[0], d[1], d[2], d[3]))
	y := unpackSigned(r.u32(d[0], d[1], d[2], d[3]))
	return XY{X: float64(x) / 1e6, Y: float64(y) / 1e6}
}

func (c *ColorEncoding) read(r *bitReader) {
	*c = ColorEncoding{Space: ColorSpaceRGB, WhitePoint: WhitePointD65, Primaries: PrimariesSRGB, Transfer: TransferSRGB, RenderingIntent: IntentRelative}
	if r.bit() { // all_default
		return
	}
	c.WantICC = r.bit()
	c.Space = ColorSpace(r.enum())
	if c.Space > ColorSpaceUnknown {
		r.fail(errInvalid)
		return
	}
	if !c.WantICC && c.Space != ColorSpaceXYB {
		c.WhitePoint = WhitePoint(r.enum())
		switch c.WhitePoint {
		case WhitePointD65, WhitePointE, WhitePointDCI:
		case WhitePointCustom:
			c.WhiteXY = readCustomXY(r)
		default:
			r.fail(errInvalid)
			return
		}
		if c.Space != ColorSpaceGray {
			c.Primaries = Primaries(r.enum())
			switch c.Primaries {
			case PrimariesSRGB, PrimariesBT2100, PrimariesP3:
			case PrimariesCustom:
				for i := range c.PrimariesXY {
					c.PrimariesXY[i] = readCustomXY(r)
				}
			default:
				r.fail(errInvalid)
				return
			}
		}
	}
	if !c.WantICC {
		if c.Space == ColorSpaceXYB {
			// the spec mandates have_gamma for the XYB color space
			c.HaveGamma = true
			c.Gamma = 1. / 3.
		} else if c.HaveGamma = r.bit(); c.HaveGamma {
			g := r.bits(24)
			if g == 0 || g > 10000000 {
				r.fail(errInvalid)
				return
			}
			c.Gamma = float64(g) / 1e7
		} else {
			c.Transfer = TransferFunction(r.enum())
			switch c.Transfer {
			case TransferBT709, TransferUnknown, TransferLinear, TransferSRGB, TransferPQ, TransferDCI, TransferHLG:
			default:
				r.fail(errInvalid)
				return
			}
		}
		c.RenderingIntent = RenderingIntent(r.enum())
		if c.RenderingIntent > IntentAbsolute {
			r.fail(errInvalid)
		}
	}
}

func (h *Header) read(r *bitReader) {
	if r.bits(16) != 0x0aff {
		r.fail(fmt.Errorf("not a JPEG XL codestream"))
		return
	}
	h.CodedWidth, h.CodedHeight = readSize(r)

	// ImageMetadata
	h.Orientation = OrientationIdentity
	h.BitDepth = BitDepth{BitsPerSample: 8}
	h.XYBEncoded = true
	h.IntensityTarget = 255
	h.Color = ColorEncoding{Space: ColorSpaceRGB, WhitePoint: WhitePointD65, Primaries: PrimariesSRGB, Transfer: TransferSRGB, RenderingIntent: IntentRelative}
	if r.bit() { // all_default
		return
	}
	extra_fields := r.bit()
	if extra_fields {
		h.Orientation = Orientation(r.bits(3) + 1)
		if r.bit() { // have_intrinsic_size
			readSize(r)
		}
		if r.bit() { // have_preview
			skipPreviewSize(r)
		}
		if h.HaveAnimation = r.bit(); h.HaveAnimation {
			a := &h.Animation
			a.TicksPerSecondNumerator = r.u32(val(100), val(1000), bitsOff(10, 1), bitsOff(30, 1))
			a.TicksPerSecondDenominator = r.u32(val(1), val(1001), bitsOff(8, 1), bitsOff(10, 1))
			a.NumLoops = r.u32(val(0), nbits(3), nbits(16), nbits(32))
			a.HaveTimecodes = r.bit()
		}
	}
	h.BitDepth.read(r)
	r.bit() // modular_16_bit_buffer_sufficient
	n := r.u32(val(0), val(1), bitsOff(4, 2), bitsOff(12, 1))
	if r.err != nil {
		return
	}
	if n > 256 {
		r.fail(errInvalid)
		return
	}
	h.ExtraChannels = make([]ExtraChannel, n)
	for i := range h.ExtraChannels {
		h.ExtraChannels[i].read(r)
		if r.err != nil {
			return
		}
	}
	h.XYBEncoded = r.bit()
	h.Color.read(r)
	if extra_fields {
		// ToneMapping
		if !r.bit() { // all_default
			h.IntensityTarget = r.f16()
			r.f16() // min_nits
			r.bit() // relative_to_max_display
			r.f16() // linear_below
		}
	}
	// We dont need anything after this so no need to read extensions, etc.
}

// ParseHeader parses the header from the start of a JPEG XL codestream (not
// container). Returns an error wrapping io.ErrUnexpectedEOF if data is too
// short.
func ParseHeader(codestream []byte) (*Header, error) {
	r := bitReader{data: codestream}
	h := Header{}
	h.read(&r)
	if r.err != nil {
		return nil, r.err
	}
	return &h, nil
}
