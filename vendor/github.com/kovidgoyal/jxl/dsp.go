package jxl

var epf0Asm func(dst, src *[3]*float32, stride int, sigma *float32, sigmaStride int,
	k *[6][8]float32, y, x0, x1 int)

var epf1Asm func(dst, src *[3]*float32, stride int, sigma *float32, sigmaStride int,
	mul, scales *float32, y, x0, x1 int)

var epf2Asm func(dst, src *[3]*float32, stride int, sigma *float32, sigmaStride int,
	k *[6][8]float32, y, x0, x1 int)

var xybSRGBAsm func(x, y, b *float32, n int, k *[29][8]float32)

var xybSRGB512Asm func(x, y, b *float32, n int, k *[29][16]float32)

var gaborishAsm func(dst, top, mid, bot *float32, n int, k *[3][8]float32)

var nrgba8Asm func(r, g, b *float32, dst *uint8, n int)

var rgb8Asm func(r, g, b *float32, dst *uint8, n int)

var useIDCT8x8 bool

var useIDCTCols bool

var useTranspose8 bool

var useDequant bool

var useQuant bool

var useCbrt bool

var useCbrt512 bool

var useFDCTCols bool

var useDequant512 bool

type dequantArgs struct {
	out    [3]*float32
	coeffs [3]*int32
	mat    [3]*float32
	n      int
	p      [9]float32
}

type quantArgs struct {
	in     [3]*float32
	coeffs [3]*int32
	mat    [3]*float32
	n      int
	p      [9]float32
}

func init() { dspInit() }
