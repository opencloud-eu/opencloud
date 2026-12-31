//go:build riscv64 && riscv64.rva23u64 && !noasm

package jxl

//go:noescape
func epf0RVV(dst, src *[3]*float32, stride int, sigma *float32, sigmaStride int,
	k *[6][8]float32, y, x0, x1 int)

//go:noescape
func epf1RVV(dst, src *[3]*float32, stride int, sigma *float32, sigmaStride int,
	mul, scales *float32, y, x0, x1 int)

//go:noescape
func epf2RVV(dst, src *[3]*float32, stride int, sigma *float32, sigmaStride int,
	k *[6][8]float32, y, x0, x1 int)

//go:noescape
func xybSRGBRVV(x, y, b *float32, n int, k *[29][8]float32)

//go:noescape
func gaborishRVV(dst, top, mid, bot *float32, n int, k *[3][8]float32)

//go:noescape
func nrgba8RVV(red, green, blue *float32, dst *uint8, n int)

//go:noescape
func rgb8RVV(red, green, blue *float32, dst *uint8, n int)

func dspInit() {
	epf0Asm = epf0RVV
	epf1Asm = epf1RVV
	epf2Asm = epf2RVV
	xybSRGBAsm = xybSRGBRVV
	gaborishAsm = gaborishRVV
	nrgba8Asm = nrgba8RVV
	rgb8Asm = rgb8RVV
	useIDCTCols = true
	useTranspose8 = true
	useDequant = true
	useQuant = true
	useFDCTCols = true
}

func idct8x8([]float32) bool { return false }

//go:noescape
func idct8Cols8RVV(src *float32, srcStride int, dst *float32, dstStride int, k *[31][8]float32, tmp *float32)

//go:noescape
func idct16Cols8RVV(src *float32, srcStride int, dst *float32, dstStride int, k *[31][8]float32, tmp *float32)

//go:noescape
func idct32PreRVV(src *float32, srcStride int, tmp *float32, k *[31][8]float32)

//go:noescape
func idct32PostRVV(tmp *float32, dst *float32, dstStride int, k *[31][8]float32)

//go:noescape
func transpose8RVV(src *float32, srcStride int, dst *float32, dstStride int)

func transpose8(src []float32, srcStride int, dst []float32, dstStride int) {
	transpose8RVV(&src[0], srcStride, &dst[0], dstStride)
}

func idctCols8(n int, src []float32, srcStride int, dst []float32, dstStride int, tmp []float32) bool {
	if !useIDCTCols {
		return false
	}

	switch n {
	case 8:
		idct8Cols8RVV(&src[0], srcStride, &dst[0], dstStride, &idctConsts, &tmp[0])
	case 16:
		idct16Cols8RVV(&src[0], srcStride, &dst[0], dstStride, &idctConsts, &tmp[0])
	case 32:
		if len(tmp) < 384 {
			return false
		}

		idct32PreRVV(&src[0], srcStride, &tmp[0], &idctConsts)
		idct16Cols8RVV(&tmp[0], 8, &tmp[0], 8, &idctConsts, &tmp[256])
		idct16Cols8RVV(&tmp[128], 8, &tmp[128], 8, &idctConsts, &tmp[256])
		idct32PostRVV(&tmp[0], &dst[0], dstStride, &idctConsts)
	default:
		return false
	}

	return true
}

//go:noescape
func dequantRVV(a *dequantArgs)

func dequant(a *dequantArgs) bool {
	if !useDequant {
		return false
	}

	dequantRVV(a)

	return true
}

//go:noescape
func quantizeRVV(a *quantArgs)

func quantize(a *quantArgs) bool {
	if !useQuant {
		return false
	}

	quantizeRVV(a)

	return true
}

//go:noescape
func fdct8ColsRVV(src *float32, srcStride int, dst *float32, dstStride int, k *[35][8]float32, scale *float32, n int)

//go:noescape
func fdct16ColsRVV(src *float32, srcStride int, dst *float32, dstStride int, k *[35][8]float32, scale *float32, n int, tmp *float32)

//go:noescape
func fdct32SplitRVV(src *float32, srcStride int, half *float32, k *[35][8]float32, n int)

//go:noescape
func fdct32MergeRVV(half *float32, dst *float32, dstStride int, k *[35][8]float32, scale *float32, n int)

func fdctCols8(n int, src []float32, srcStride int, dst []float32, dstStride int) bool {
	if !useFDCTCols {
		return false
	}

	switch n {
	case 8:
		fdct8ColsRVV(&src[0], srcStride, &dst[0], dstStride, &fdctConsts, &fdctConsts[fdctInv8][0], 8)
	case 16:
		var tmp [8 * 32]float32

		fdct16ColsRVV(&src[0], srcStride, &dst[0], dstStride, &fdctConsts,
			&fdctConsts[fdctInv16][0], 8, &tmp[0])
	case 32:
		var half [32 * 32]float32

		var tmp [8 * 32]float32

		fdct32SplitRVV(&src[0], srcStride, &half[0], &fdctConsts, 8)
		fdct16ColsRVV(&half[0], 32, &half[0], 32, &fdctConsts, &fdctConsts[fdctOne][0], 8, &tmp[0])
		fdct16ColsRVV(&half[16*32], 32, &half[16*32], 32, &fdctConsts, &fdctConsts[fdctOne][0], 8, &tmp[0])
		fdct32MergeRVV(&half[0], &dst[0], dstStride, &fdctConsts, &fdctConsts[fdctInv32][0], 8)
	default:
		return false
	}

	return true
}
func cbrtBlock([]float32) int { return 0 }
