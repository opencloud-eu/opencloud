package jxl

import (
	"errors"
	"io"
	"math"
)

// ColorSpace is the kind of colour space a ColorEncoding describes.
type ColorSpace int

// Colour spaces a codestream can signal.
const (
	ColorSpaceRGB ColorSpace = iota
	ColorSpaceGray
	ColorSpaceXYB
	ColorSpaceUnknown
)

// WhitePoint is a white point, numbered as in CICP (ITU-T H.273) where one
// exists.
type WhitePoint int

// White points a codestream can signal.
const (
	WhiteD65    WhitePoint = 1
	WhiteCustom WhitePoint = 2
	WhiteE      WhitePoint = 10
	WhiteDCI    WhitePoint = 11
)

// Primaries are RGB primaries, numbered as in CICP (ITU-T H.273) where one
// exists. PrimariesP3 is the P3 gamut alone; the white point is separate.
type Primaries int

// Primaries a codestream can signal.
const (
	PrimariesSRGB   Primaries = 1
	PrimariesCustom Primaries = 2
	PrimariesBT2100 Primaries = 9
	PrimariesP3     Primaries = 11
)

// TransferFunction is a transfer function, numbered as in CICP (ITU-T H.273).
type TransferFunction int

// Transfer functions a codestream can signal.
const (
	TransferBT709   TransferFunction = 1
	TransferUnknown TransferFunction = 2
	TransferLinear  TransferFunction = 8
	TransferSRGB    TransferFunction = 13
	TransferPQ      TransferFunction = 16
	TransferDCI     TransferFunction = 17
	TransferHLG     TransferFunction = 18
)

// RenderingIntent is an ICC rendering intent.
type RenderingIntent int

// Rendering intents, numbered as in ICC.
const (
	IntentPerceptual RenderingIntent = iota
	IntentRelative
	IntentSaturation
	IntentAbsolute
)

// ColorEncoding is a colour encoding as a JPEG XL codestream describes it.
type ColorEncoding struct {
	// WantICC means an ICC profile describes the colour space instead. Only
	// Space is set then, every other field is zero and means nothing.
	WantICC bool
	Space   ColorSpace

	// WhiteXY is the CIE xy chromaticity of the white point, filled for the
	// enumerated white points as well as for WhiteCustom.
	WhitePoint WhitePoint
	WhiteXY    [2]float64

	// PrimariesXY are the CIE xy chromaticities of red, green and blue,
	// filled for the enumerated primaries as well as for PrimariesCustom.
	// Both are zero for gray and XYB, which signal no primaries.
	Primaries   Primaries
	PrimariesXY [3][2]float64

	// HaveGamma means the transfer function is a pure power law: encoded
	// values are linear values raised to Gamma, for example 1/2.2. Transfer
	// is zero then.
	HaveGamma bool
	Gamma     float64
	Transfer  TransferFunction

	RenderingIntent RenderingIntent
}

// SRGB returns the sRGB colour encoding.
func SRGB() ColorEncoding {
	return publicEncoding(defaultColorEncoding())
}

// LinearSRGB returns sRGB primaries and white point with a linear transfer.
func LinearSRGB() ColorEncoding {
	c := defaultColorEncoding()
	c.tf = customTF{tf: tfLinear}

	return publicEncoding(c)
}

// Header is the image metadata at the start of a codestream.
type Header struct {
	// Width and Height are the dimensions the image displays at, after
	// Orientation. Orientations 5 to 8 transpose the image, so a decode with
	// Options.KeepOrientation gives them swapped.
	Width  int
	Height int
	// Orientation is the codestream orientation, 1 to 8 as in Exif.
	Orientation int

	// BitsPerSample is the depth of the colour samples, FloatSamples
	// whether they are floating point.
	BitsPerSample int
	FloatSamples  bool

	HasAlpha           bool
	AlphaBits          int
	AlphaPremultiplied bool

	Animated bool
	// Loops is the number of times an animation plays, zero for forever. It
	// is zero for a still image too.
	Loops int

	// XYBEncoded means the pixels are coded in XYB and can be rendered in any
	// colour space; Color then describes the original image.
	XYBEncoded bool
	// IntensityTarget is the peak luminance in nits that a sample of 1.0
	// stands for.
	IntensityTarget float64

	Color ColorEncoding
	// ICCP is the ICC profile when Color.WantICC is set.
	ICCP []byte
}

// DecodeHeader reads the image metadata, including the full colour encoding
// and any ICC profile, without decoding pixels.
func DecodeHeader(r io.Reader) (Header, error) {
	return readGrowing(r, decodeHeader)
}

func decodeHeader(data []byte) (Header, error) {
	d, err := newSourceDecoder(newSource(nil, data), options([]Options{{Level: 10}}), readHeader)
	if err != nil {
		return Header{}, err
	}

	m := &d.hdr.meta

	w, h := int(d.hdr.size.xsize), int(d.hdr.size.ysize)
	if m.orient.transposing() {
		w, h = h, w
	}

	hdr := Header{
		Width:           w,
		Height:          h,
		Orientation:     int(m.orient),
		BitsPerSample:   int(m.depth.bitsPerSample),
		FloatSamples:    m.depth.floatSample,
		Animated:        m.haveAnimation,
		Loops:           d.loops(),
		XYBEncoded:      m.xybEncoded,
		IntensityTarget: float64(m.tone.intensityTarget),
		Color:           publicEncoding(m.color),
		ICCP:            d.iccp,
	}

	if a := m.alphaIndex(); a >= 0 {
		ec := &m.extraChannels[a]
		hdr.HasAlpha = true
		hdr.AlphaBits = int(ec.depth.bitsPerSample)
		hdr.AlphaPremultiplied = ec.alphaAssociated
	}

	return hdr, nil
}

const configChunk = 1 << 12

// readGrowing parses the start of r with parse, reading more of it each time
// parse fails for want of data, until parse succeeds, fails for another
// reason, or r is exhausted.
func readGrowing[T any](r io.Reader, parse func([]byte) (T, error)) (T, error) {
	var buf []byte

	for size := configChunk; ; size *= 4 {
		have := len(buf)

		buf = append(buf, make([]byte, size-have)...)
		n, err := io.ReadFull(r, buf[have:])
		buf = buf[:have+n]

		v, perr := parse(buf)
		if perr != errNeedMore {
			return v, perr
		}

		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return v, ErrInvalid
		}

		if err != nil {
			return v, err
		}
	}
}

// standardWhite is the chromaticity of an enumerated white point.
func standardWhite(w whitePoint) ([2]float64, bool) {
	switch w {
	case wpD65:
		return [2]float64{0.3127, 0.3290}, true
	case wpDCI:
		return [2]float64{0.314, 0.351}, true
	case wpE:
		return [2]float64{1.0 / 3, 1.0 / 3}, true
	}

	return [2]float64{}, false
}

// standardPrimaries are the chromaticities of enumerated primaries.
func standardPrimaries(p primaries) ([3][2]float64, bool) {
	switch p {
	case prSRGB:
		return [3][2]float64{{0.64, 0.33}, {0.30, 0.60}, {0.15, 0.06}}, true
	case prBT2100:
		return [3][2]float64{{0.708, 0.292}, {0.170, 0.797}, {0.131, 0.046}}, true
	case prP3:
		return [3][2]float64{{0.680, 0.320}, {0.265, 0.690}, {0.150, 0.060}}, true
	}

	return [3][2]float64{}, false
}

// publicEncoding exports a colour encoding.
func publicEncoding(c colorEncoding) ColorEncoding {
	e := ColorEncoding{WantICC: c.wantICC, Space: ColorSpace(c.space)}

	if c.wantICC {
		return e
	}

	e.WhitePoint = WhitePoint(c.white)
	e.RenderingIntent = RenderingIntent(c.renderingIntent)

	if c.white == wpCustom {
		e.WhiteXY = c.whiteXY.exact()
	} else {
		e.WhiteXY, _ = standardWhite(c.white)
	}

	if c.space == csRGB || c.space == csUnknown {
		e.Primaries = Primaries(c.prim)

		if c.prim == prCustom {
			for i, p := range c.customPrim {
				e.PrimariesXY[i] = p.exact()
			}
		} else {
			e.PrimariesXY, _ = standardPrimaries(c.prim)
		}
	}

	if c.tf.haveGamma {
		e.HaveGamma = true
		e.Gamma = float64(c.tf.gamma) / gammaMul
	} else {
		e.Transfer = TransferFunction(c.tf.tf)
	}

	return e
}

func (c customXY) exact() [2]float64 {
	return [2]float64{float64(c.x) / 1e6, float64(c.y) / 1e6}
}

var errPreferredColor = errors.New("jxl: Options.PreferredColor is not a usable colour encoding")

// privateEncoding imports a colour encoding to render in.
func privateEncoding(e *ColorEncoding) (colorEncoding, error) {
	c := defaultColorEncoding()

	if e.WantICC {
		return c, errPreferredColor
	}

	c.space = csRGB
	if e.Space == ColorSpaceGray {
		c.space = csGray
	}

	toXY := func(v [2]float64) (customXY, bool) {
		x, y := math.Round(v[0]*1e6), math.Round(v[1]*1e6)
		if !(math.Abs(x) < 1<<21 && math.Abs(y) < 1<<21) {
			return customXY{}, false
		}

		return customXY{x: int32(x), y: int32(y)}, true
	}

	switch c.white = whitePoint(e.WhitePoint); c.white {
	case wpD65, wpE, wpDCI:
	case wpCustom:
		xy, ok := toXY(e.WhiteXY)
		if !ok {
			return c, errPreferredColor
		}

		c.whiteXY = xy
	default:
		return c, errPreferredColor
	}

	switch c.prim = primaries(e.Primaries); {
	case c.space == csGray:
		c.prim = prSRGB
	case c.prim == prSRGB, c.prim == prBT2100, c.prim == prP3:
	case c.prim == prCustom:
		for i := range c.customPrim {
			xy, ok := toXY(e.PrimariesXY[i])
			if !ok {
				return c, errPreferredColor
			}

			c.customPrim[i] = xy
		}
	default:
		return c, errPreferredColor
	}

	if e.HaveGamma {
		g := math.Round(e.Gamma * gammaMul)
		if !(g > 0 && g <= gammaMul && g*maxGamma >= gammaMul) {
			return c, errPreferredColor
		}

		c.tf = customTF{haveGamma: true, gamma: uint32(g)}
	} else {
		switch c.tf.tf = transferFunction(e.Transfer); c.tf.tf {
		case tfBT709, tfLinear, tfSRGB, tfPQ, tfDCI, tfHLG:
		default:
			return c, errPreferredColor
		}
	}

	if e.RenderingIntent < IntentPerceptual || e.RenderingIntent > IntentAbsolute {
		return c, errPreferredColor
	}

	c.renderingIntent = renderingIntent(e.RenderingIntent)

	if _, _, ok := xybOutputFor(&c, [9]float32{1, 0, 0, 0, 1, 0, 0, 0, 1}, 255); !ok {
		return c, errPreferredColor
	}

	return c, nil
}
