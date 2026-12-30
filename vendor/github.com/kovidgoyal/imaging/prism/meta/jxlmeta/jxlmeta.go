// Package jxlmeta extracts metadata from JPEG XL images by parsing the
// codestream header and container boxes, without decoding any pixel data.
package jxlmeta

import (
	"errors"
	"fmt"
	"io"

	"github.com/kovidgoyal/imaging/prism/meta"
	"github.com/kovidgoyal/imaging/streams"
	"github.com/kovidgoyal/imaging/types"
)

var _ = fmt.Print

// ErrICCNotExtracted is set as the ICC profile error on metadata for images
// whose color space is described by an ICC profile embedded in the
// codestream. Such profiles are entropy coded and can only be obtained by
// decoding the image, at which point the decoder replaces this error with
// the actual profile data.
var ErrICCNotExtracted = errors.New("the ICC profile of JPEG XL images is only available after decoding")

// Load loads the metadata for a JPEG XL image stream.
//
// Only as much of the stream is consumed as necessary to extract the metadata;
// the returned stream contains a buffered copy of the consumed data such that
// reading from it will produce the same results as fully reading the input
// stream.
func Load(r io.Reader) (md *meta.Data, imgStream io.Reader, err error) {
	imgStream, err = streams.CallbackWithSeekable(r, func(r io.Reader) (err error) {
		md, err = ExtractMetadata(r)
		return
	})
	return
}

// Same as Load() except that no new stream is provided. Returns nil, nil if
// r is not a JPEG XL image.
func ExtractMetadata(r io.Reader) (md *meta.Data, err error) {
	_, md, err = ExtractHeaderAndMetadata(r)
	return
}

// ExtractHeaderAndMetadata returns the parsed codestream header in addition to
// the metadata. Returns nil, nil, nil if r is not a JPEG XL image.
func ExtractHeaderAndMetadata(r io.Reader) (h *Header, md *meta.Data, err error) {
	h, exif, is_jxl, err := readFile(r)
	if !is_jxl {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read JPEG XL header: %w", err)
	}
	md = MetadataFromHeader(h)
	if len(exif) > 0 {
		md.SetExifData(exif)
	}
	return
}

func MetadataFromHeader(h *Header) *meta.Data {
	w, ht := h.DisplaySize()
	md := &meta.Data{
		Format: types.JXL, PixelWidth: w, PixelHeight: ht,
		BitsPerComponent: h.BitDepth.BitsPerSample, HasFrames: h.HaveAnimation,
	}
	if h.HaveAnimation {
		md.NumPlays = int(h.Animation.NumLoops)
	}
	SetColorMetadata(h, md)
	return md
}

var whitePoints = map[WhitePoint]meta.XY{
	WhitePointD65: {X: 0.3127, Y: 0.3290},
	WhitePointDCI: {X: 0.314, Y: 0.351},
	WhitePointE:   {X: 1. / 3, Y: 1. / 3},
}

var primaries = map[Primaries][3]meta.XY{
	PrimariesSRGB:   {{X: 0.64, Y: 0.33}, {X: 0.30, Y: 0.60}, {X: 0.15, Y: 0.06}},
	PrimariesBT2100: {{X: 0.708, Y: 0.292}, {X: 0.170, Y: 0.797}, {X: 0.131, Y: 0.046}},
	PrimariesP3:     {{X: 0.680, Y: 0.320}, {X: 0.265, Y: 0.690}, {X: 0.150, Y: 0.060}},
}

func (c *ColorEncoding) whiteXY() (meta.XY, bool) {
	if c.WhitePoint == WhitePointCustom {
		return c.WhiteXY, c.WhiteXY.Y > 0
	}
	ans, ok := whitePoints[c.WhitePoint]
	return ans, ok
}

func (c *ColorEncoding) primariesXY() ([3]meta.XY, bool) {
	if c.Primaries == PrimariesCustom {
		p := c.PrimariesXY
		return p, p[0].Y > 0 && p[1].Y > 0 && p[2].Y > 0
	}
	ans, ok := primaries[c.Primaries]
	return ans, ok
}

// The CICP color primaries code point corresponding to this color encoding
// or zero if there is none. Only D65 white points are mapped as CICP color
// conversion does not perform chromatic adaptation, color encodings with
// other white points are converted via a synthesized ICC profile instead.
func (c *ColorEncoding) cicpPrimaries() uint8 {
	switch {
	case c.Primaries == PrimariesSRGB && c.WhitePoint == WhitePointD65:
		return 1
	case c.Primaries == PrimariesBT2100 && c.WhitePoint == WhitePointD65:
		return 9
	case c.Primaries == PrimariesP3 && c.WhitePoint == WhitePointD65:
		return 12
	}
	return 0
}

func (c *ColorEncoding) cicpTransfer() uint8 {
	if c.HaveGamma {
		return 0
	}
	switch c.Transfer {
	case TransferBT709, TransferLinear, TransferSRGB, TransferPQ, TransferHLG:
		return uint8(c.Transfer)
	}
	// TransferDCI is a pure gamma of 2.6 unlike CICP 17 which is scaled.
	return 0
}

func (c *ColorEncoding) curve() (curve, bool) {
	if c.HaveGamma {
		return gammaCurve(1 / c.Gamma), true
	}
	switch c.Transfer {
	case TransferSRGB:
		return srgbCurve, true
	case TransferBT709:
		return bt709Curve, true
	case TransferLinear:
		return gammaCurve(1), true
	case TransferDCI:
		return gammaCurve(2.6), true
	}
	return curve{}, false
}

func (c *ColorEncoding) String() string {
	tf := fmt.Sprintf("transfer=%d", c.Transfer)
	if c.HaveGamma {
		tf = fmt.Sprintf("gamma=%g", c.Gamma)
	}
	return fmt.Sprintf("ColorEncoding{space=%d white=%d %v primaries=%d %v %s}", c.Space, c.WhitePoint, c.WhiteXY, c.Primaries, c.PrimariesXY, tf)
}

// OutputColorEncoding returns the color encoding of the pixels output by a
// decoder that, like libjxl and gen2brain/jxl, decodes XYB images to the
// color space of the header's color encoding when it is not an ICC profile
// and to linear sRGB otherwise. Returns nil if the output is described by
// the embedded ICC profile.
func (h *Header) OutputColorEncoding() *ColorEncoding {
	c := h.Color
	if !h.XYBEncoded {
		if c.WantICC {
			return nil
		}
		return &c
	}
	if c.WantICC || (c.Space == ColorSpaceGray && c.WhitePoint != WhitePointD65) {
		return &ColorEncoding{Space: c.Space, WhitePoint: WhitePointD65, Primaries: PrimariesSRGB, Transfer: TransferLinear, RenderingIntent: c.RenderingIntent}
	}
	return &c
}

// SetColorMetadata sets either CICP or ICC profile data on md describing the
// color space of the pixels output by the decoder.
func SetColorMetadata(h *Header, md *meta.Data) {
	c := h.OutputColorEncoding()
	if c == nil {
		md.SetICCProfileError(ErrICCNotExtracted)
		return
	}
	unsupported := func() {
		md.SetICCProfileError(fmt.Errorf("unsupported JPEG XL color encoding: %s", c))
	}
	if c.Space != ColorSpaceRGB && c.Space != ColorSpaceGray {
		unsupported()
		return
	}
	gray := c.Space == ColorSpaceGray
	if !gray {
		if p, t := c.cicpPrimaries(), c.cicpTransfer(); p != 0 && t != 0 {
			md.CICP = meta.CodingIndependentCodePoints{ColorPrimaries: p, TransferCharacteristics: t, MatrixCoefficients: 0, VideoFullRange: 1, IsSet: true}
			return
		}
	} else if !c.HaveGamma && c.WhitePoint == WhitePointD65 {
		switch c.Transfer {
		case TransferSRGB:
			return // sRGB gray
		case TransferPQ, TransferHLG:
			// HDR transfer functions cannot be represented by a parametric
			// ICC curve, use CICP, the primaries are irrelevant for gray
			md.CICP = meta.CodingIndependentCodePoints{ColorPrimaries: 1, TransferCharacteristics: uint8(c.Transfer), MatrixCoefficients: 0, VideoFullRange: 1, IsSet: true}
			return
		}
	}
	trc, ok := c.curve()
	if !ok {
		unsupported()
		return
	}
	var p meta.Primaries
	if p.White, ok = c.whiteXY(); !ok {
		unsupported()
		return
	}
	if !gray {
		var rgb [3]meta.XY
		if rgb, ok = c.primariesXY(); !ok {
			unsupported()
			return
		}
		p.Red, p.Green, p.Blue = rgb[0], rgb[1], rgb[2]
	}
	data, err := synthesizeICC(gray, p, trc, c.RenderingIntent, "JPEG XL "+c.String())
	if err != nil {
		md.SetICCProfileError(err)
	} else {
		md.SetICCProfileData(data)
	}
}
