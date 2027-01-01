package jxlmeta

import (
	"encoding/binary"
	"math"
	"unicode/utf16"

	"github.com/kovidgoyal/imaging/prism/meta"
	"github.com/kovidgoyal/imaging/prism/meta/icc"
	"github.com/kovidgoyal/jxl"
)

// ICC PCS illuminant (D50) as specified in ICC.1
var d50 = [3]float64{0.9642, 1.0, 0.8249}

// curve describes a parametric curve of type 0 or 3 from ICC.1 Table 68,
// mapping encoded values to linear light.
type curve struct {
	func_type uint16
	params    []float64
}

func gammaCurve(g float64) curve { return curve{0, []float64{g}} }

// Y = (aX+b)^g for X >= d, else cX
var srgbCurve = curve{3, []float64{2.4, 1 / 1.055, 0.055 / 1.055, 1 / 12.92, 0.04045}}
var bt709Curve = curve{3, []float64{1 / 0.45, 1 / 1.099, 0.099 / 1.099, 1 / 4.5, 0.081}}

func xyToXYZ(p meta.XY) [3]float64 {
	return [3]float64{p.X / p.Y, 1, (1 - p.X - p.Y) / p.Y}
}

func mulVec(m icc.Matrix3, v [3]float64) (ans [3]float64) {
	for i := range 3 {
		ans[i] = m[i][0]*v[0] + m[i][1]*v[1] + m[i][2]*v[2]
	}
	return
}

func mul(a, b icc.Matrix3) (ans icc.Matrix3) {
	for i := range 3 {
		for j := range 3 {
			ans[i][j] = a[i][0]*b[0][j] + a[i][1]*b[1][j] + a[i][2]*b[2][j]
		}
	}
	return
}

// bradford returns the chromatic adaptation matrix from the white point w to D50
func bradford(w meta.XY) (icc.Matrix3, error) {
	b := icc.Matrix3{
		{0.8951, 0.2664, -0.1614},
		{-0.7502, 1.7135, 0.0367},
		{0.0389, -0.0685, 1.0296},
	}
	binv, err := b.Inverted()
	if err != nil {
		return b, err
	}
	src := mulVec(b, xyToXYZ(w))
	dst := mulVec(b, d50)
	scale := icc.Matrix3{{dst[0] / src[0], 0, 0}, {0, dst[1] / src[1], 0}, {0, 0, dst[2] / src[2]}}
	return mul(binv, mul(scale, b)), nil
}

func s15f16(v float64) uint32 { return uint32(int32(math.Round(v * 65536))) }

type iccTag struct {
	sig  string
	data []byte
}

func xyzTag(v [3]float64) []byte {
	b := make([]byte, 20)
	copy(b, "XYZ ")
	for i, x := range v {
		binary.BigEndian.PutUint32(b[8+4*i:], s15f16(x))
	}
	return b
}

func curveTag(c curve) []byte {
	b := make([]byte, 12+4*len(c.params))
	copy(b, "para")
	binary.BigEndian.PutUint16(b[8:], c.func_type)
	for i, x := range c.params {
		binary.BigEndian.PutUint32(b[12+4*i:], s15f16(x))
	}
	return b
}

func sf32Tag(m icc.Matrix3) []byte {
	b := make([]byte, 8+36)
	copy(b, "sf32")
	for i := range 3 {
		for j := range 3 {
			binary.BigEndian.PutUint32(b[8+4*(3*i+j):], s15f16(m[i][j]))
		}
	}
	return b
}

func mlucTag(text string) []byte {
	u := utf16.Encode([]rune(text))
	b := make([]byte, 28+2*len(u))
	copy(b, "mluc")
	binary.BigEndian.PutUint32(b[8:], 1)
	binary.BigEndian.PutUint32(b[12:], 12)
	copy(b[16:], "enUS")
	binary.BigEndian.PutUint32(b[20:], uint32(2*len(u)))
	binary.BigEndian.PutUint32(b[24:], 28)
	for i, c := range u {
		binary.BigEndian.PutUint16(b[28+2*i:], c)
	}
	return b
}

func buildICC(gray bool, intent jxl.RenderingIntent, tags []iccTag) []byte {
	const header_size = 128
	table_size := 4 + 12*len(tags)
	offset := header_size + table_size
	offsets := make([]int, len(tags))
	// Identical tag data is shared
	seen := map[string]int{}
	for i, t := range tags {
		if o, ok := seen[string(t.data)]; ok {
			offsets[i] = o
			continue
		}
		offset = (offset + 3) &^ 3
		offsets[i] = offset
		seen[string(t.data)] = offset
		offset += len(t.data)
	}
	total := (offset + 3) &^ 3
	b := make([]byte, total)
	binary.BigEndian.PutUint32(b[0:], uint32(total))
	binary.BigEndian.PutUint32(b[8:], 0x04400000) // v4.4
	copy(b[12:], "mntr")
	if gray {
		copy(b[16:], "GRAY")
	} else {
		copy(b[16:], "RGB ")
	}
	copy(b[20:], "XYZ ")
	binary.BigEndian.PutUint16(b[24:], 2024) // date
	binary.BigEndian.PutUint16(b[26:], 1)
	binary.BigEndian.PutUint16(b[28:], 1)
	copy(b[36:], "acsp")
	binary.BigEndian.PutUint32(b[64:], uint32(intent))
	for i, x := range d50 {
		binary.BigEndian.PutUint32(b[68+4*i:], s15f16(x))
	}
	binary.BigEndian.PutUint32(b[header_size:], uint32(len(tags)))
	for i, t := range tags {
		e := b[header_size+4+12*i:]
		copy(e, t.sig)
		binary.BigEndian.PutUint32(e[4:], uint32(offsets[i]))
		binary.BigEndian.PutUint32(e[8:], uint32(len(t.data)))
		copy(b[offsets[i]:], t.data)
	}
	return b
}

// synthesizeICC creates a matrix/TRC (or gray TRC) ICC profile for the
// specified color space, the same way libjxl does for ColourEncodings that
// cannot be represented as CICP.
func synthesizeICC(gray bool, p meta.Primaries, trc curve, intent jxl.RenderingIntent, description string) ([]byte, error) {
	chad, err := bradford(p.White)
	if err != nil {
		return nil, err
	}
	tags := []iccTag{
		{"desc", mlucTag(description)},
		{"cprt", mlucTag("CC0")},
		{"wtpt", xyzTag(d50)},
		{"chad", sf32Tag(chad)},
	}
	t := curveTag(trc)
	if gray {
		tags = append(tags, iccTag{"kTRC", t})
	} else {
		rgb_to_xyz, err := p.RGBToXYZ()
		if err != nil {
			return nil, err
		}
		m := mul(chad, rgb_to_xyz)
		tags = append(tags,
			iccTag{"rXYZ", xyzTag([3]float64{m[0][0], m[1][0], m[2][0]})},
			iccTag{"gXYZ", xyzTag([3]float64{m[0][1], m[1][1], m[2][1]})},
			iccTag{"bXYZ", xyzTag([3]float64{m[0][2], m[1][2], m[2][2]})},
			iccTag{"rTRC", t}, iccTag{"gTRC", t}, iccTag{"bTRC", t},
		)
	}
	return buildICC(gray, intent, tags), nil
}
