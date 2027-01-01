// Package jxlmeta extracts metadata from JPEG XL images by parsing the
// codestream header and container boxes, without decoding any pixel data.
package jxlmeta

import (
	"fmt"
	"io"

	"github.com/kovidgoyal/imaging/prism/meta"
	"github.com/kovidgoyal/imaging/streams"
	"github.com/kovidgoyal/imaging/types"
	"github.com/kovidgoyal/jxl"
)

var _ = fmt.Print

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
func ExtractHeaderAndMetadata(r io.Reader) (h *jxl.Header, md *meta.Data, err error) {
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

// MetadataFromHeader returns metadata describing the image. For XYB encoded
// images, which the decoder can render in any color space, the color space
// is that of the original image.
func MetadataFromHeader(h *jxl.Header) *meta.Data {
	md := &meta.Data{
		Format: types.JXL, PixelWidth: uint32(h.Width), PixelHeight: uint32(h.Height),
		BitsPerComponent: uint32(h.BitsPerSample), HasFrames: h.Animated,
	}
	if h.Animated {
		md.NumPlays = h.Loops
	}
	SetColorMetadata(h.Color, h.ICCP, md)
	return md
}

func whiteXY(c *jxl.ColorEncoding) (meta.XY, bool) {
	w := meta.XY{X: c.WhiteXY[0], Y: c.WhiteXY[1]}
	return w, w.Y > 0
}

func primariesXY(c *jxl.ColorEncoding) (ans [3]meta.XY, ok bool) {
	for i, p := range c.PrimariesXY {
		if p[1] <= 0 {
			return ans, false
		}
		ans[i] = meta.XY{X: p[0], Y: p[1]}
	}
	return ans, true
}

// The CICP color primaries code point corresponding to this color encoding
// or zero if there is none. Only D65 white points are mapped as CICP color
// conversion does not perform chromatic adaptation, color encodings with
// other white points are converted via a synthesized ICC profile instead.
func cicpPrimaries(c *jxl.ColorEncoding) uint8 {
	if c.WhitePoint != jxl.WhiteD65 {
		return 0
	}
	switch c.Primaries {
	case jxl.PrimariesSRGB:
		return 1
	case jxl.PrimariesBT2100:
		return 9
	case jxl.PrimariesP3:
		return 12
	}
	return 0
}

func cicpTransfer(c *jxl.ColorEncoding) uint8 {
	if c.HaveGamma {
		return 0
	}
	switch c.Transfer {
	case jxl.TransferBT709, jxl.TransferLinear, jxl.TransferSRGB, jxl.TransferPQ, jxl.TransferHLG:
		return uint8(c.Transfer)
	}
	// TransferDCI is a pure gamma of 2.6 unlike CICP 17 which is scaled.
	return 0
}

func encodingCurve(c *jxl.ColorEncoding) (curve, bool) {
	if c.HaveGamma {
		return gammaCurve(1 / c.Gamma), c.Gamma > 0
	}
	switch c.Transfer {
	case jxl.TransferSRGB:
		return srgbCurve, true
	case jxl.TransferBT709:
		return bt709Curve, true
	case jxl.TransferLinear:
		return gammaCurve(1), true
	case jxl.TransferDCI:
		return gammaCurve(2.6), true
	}
	return curve{}, false
}

func encodingString(c *jxl.ColorEncoding) string {
	tf := fmt.Sprintf("transfer=%d", c.Transfer)
	if c.HaveGamma {
		tf = fmt.Sprintf("gamma=%g", c.Gamma)
	}
	return fmt.Sprintf("ColorEncoding{space=%d white=%d %v primaries=%d %v %s}", c.Space, c.WhitePoint, c.WhiteXY, c.Primaries, c.PrimariesXY, tf)
}

// SetColorMetadata sets either CICP or ICC profile data on md describing the
// color encoding c, replacing any color information md already has. iccp is
// the ICC profile used when c.WantICC is set.
func SetColorMetadata(c jxl.ColorEncoding, iccp []byte, md *meta.Data) {
	md.CICP = meta.CodingIndependentCodePoints{}
	md.SetICCProfileData(nil)
	if c.WantICC {
		if len(iccp) > 0 {
			md.SetICCProfileData(iccp)
		} else {
			md.SetICCProfileError(fmt.Errorf("JPEG XL image is missing its ICC profile"))
		}
		return
	}
	unsupported := func() {
		md.SetICCProfileError(fmt.Errorf("unsupported JPEG XL color encoding: %s", encodingString(&c)))
	}
	if c.Space != jxl.ColorSpaceRGB && c.Space != jxl.ColorSpaceGray {
		unsupported()
		return
	}
	gray := c.Space == jxl.ColorSpaceGray
	if !gray {
		if p, t := cicpPrimaries(&c), cicpTransfer(&c); p != 0 && t != 0 {
			md.CICP = meta.CodingIndependentCodePoints{ColorPrimaries: p, TransferCharacteristics: t, MatrixCoefficients: 0, VideoFullRange: 1, IsSet: true}
			return
		}
	} else if !c.HaveGamma && c.WhitePoint == jxl.WhiteD65 {
		switch c.Transfer {
		case jxl.TransferSRGB:
			return // sRGB gray
		case jxl.TransferPQ, jxl.TransferHLG:
			// HDR transfer functions cannot be represented by a parametric
			// ICC curve, use CICP, the primaries are irrelevant for gray
			md.CICP = meta.CodingIndependentCodePoints{ColorPrimaries: 1, TransferCharacteristics: uint8(c.Transfer), MatrixCoefficients: 0, VideoFullRange: 1, IsSet: true}
			return
		}
	}
	trc, ok := encodingCurve(&c)
	if !ok {
		unsupported()
		return
	}
	var p meta.Primaries
	if p.White, ok = whiteXY(&c); !ok {
		unsupported()
		return
	}
	if !gray {
		var rgb [3]meta.XY
		if rgb, ok = primariesXY(&c); !ok {
			unsupported()
			return
		}
		p.Red, p.Green, p.Blue = rgb[0], rgb[1], rgb[2]
	}
	data, err := synthesizeICC(gray, p, trc, c.RenderingIntent, "JPEG XL "+encodingString(&c))
	if err != nil {
		md.SetICCProfileError(err)
	} else {
		md.SetICCProfileData(data)
	}
}
