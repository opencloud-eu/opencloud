//go:build amd64 && !noasm

#include "textflag.h"

DATA nrgbaK<>+0(SB)/8, $0x3f8000003f800000
DATA nrgbaK<>+8(SB)/8, $0x3f8000003f800000
DATA nrgbaK<>+16(SB)/8, $0x3f8000003f800000
DATA nrgbaK<>+24(SB)/8, $0x3f8000003f800000
DATA nrgbaK<>+32(SB)/8, $0x406fe00000000000
DATA nrgbaK<>+40(SB)/8, $0x406fe00000000000
DATA nrgbaK<>+48(SB)/8, $0x406fe00000000000
DATA nrgbaK<>+56(SB)/8, $0x406fe00000000000
DATA nrgbaK<>+64(SB)/8, $0x3fe0000000000000
DATA nrgbaK<>+72(SB)/8, $0x3fe0000000000000
DATA nrgbaK<>+80(SB)/8, $0x3fe0000000000000
DATA nrgbaK<>+88(SB)/8, $0x3fe0000000000000
DATA nrgbaK<>+96(SB)/8, $0xffffffffffffffff
DATA nrgbaK<>+104(SB)/8, $0xffffffffffffffff
GLOBL nrgbaK<>(SB), RODATA|NOPTR, $112

#define CHAN(P, O) \
	VMOVUPS (P), Y0                \
	VMAXPS  Y12, Y0, Y0            \
	VMINPS  Y13, Y0, Y0            \
	VCVTPS2PD X0, Y1               \
	VEXTRACTF128 $1, Y0, X2        \
	VCVTPS2PD X2, Y2               \
	VMULPD  Y14, Y1, Y1            \
	VMULPD  Y14, Y2, Y2            \
	VADDPD  Y15, Y1, Y1            \
	VADDPD  Y15, Y2, Y2            \
	VCVTTPD2DQY Y1, X1             \
	VCVTTPD2DQY Y2, X2             \
	VPACKUSDW X2, X1, X1           \
	VPACKUSWB X1, X1, O

// func nrgba8AVX2(red, green, blue *float32, dst *uint8, n int)
//
// Opaque 8-bit NRGBA from three planes, n a multiple of eight.
TEXT ·nrgba8AVX2(SB), NOSPLIT, $0-40
	MOVQ red+0(FP), SI
	MOVQ green+8(FP), DI
	MOVQ blue+16(FP), R8
	MOVQ dst+24(FP), R9
	MOVQ n+32(FP), CX

	SHRQ $3, CX
	JZ   done

	VXORPS  Y12, Y12, Y12
	VMOVUPS nrgbaK<>+0(SB), Y13
	VMOVUPS nrgbaK<>+32(SB), Y14
	VMOVUPS nrgbaK<>+64(SB), Y15
	VMOVDQU nrgbaK<>+96(SB), X11

loop:
	CHAN(SI, X3)
	CHAN(DI, X4)
	CHAN(R8, X5)
	VPUNPCKLBW X4, X3, X3
	VPUNPCKLBW X11, X5, X5
	VPUNPCKLWD X5, X3, X6
	VPUNPCKHWD X5, X3, X7
	VMOVDQU X6, (R9)
	VMOVDQU X7, 16(R9)

	ADDQ $32, SI
	ADDQ $32, DI
	ADDQ $32, R8
	ADDQ $32, R9
	DECQ CX
	JNZ  loop

	VZEROUPPER

done:
	RET

DATA rgbShuf<>+0(SB)/8, $0x0a02800901800800
DATA rgbShuf<>+8(SB)/8, $0x05800c04800b0380
DATA rgbShuf<>+16(SB)/8, $0x8080018080008080
DATA rgbShuf<>+24(SB)/8, $0x8004808003808002
DATA rgbShuf<>+32(SB)/8, $0x800f07800e06800d
DATA rgbShuf<>+40(SB)/8, $0x8080808080808080
DATA rgbShuf<>+48(SB)/8, $0x0780800680800580
DATA rgbShuf<>+56(SB)/8, $0x8080808080808080
GLOBL rgbShuf<>(SB), RODATA|NOPTR, $64

// func rgb8AVX2(red, green, blue *float32, dst *uint8, n int)
//
// Packed 8-bit RGB from three planes, n a multiple of eight.
TEXT ·rgb8AVX2(SB), NOSPLIT, $0-40
	MOVQ red+0(FP), SI
	MOVQ green+8(FP), DI
	MOVQ blue+16(FP), R8
	MOVQ dst+24(FP), R9
	MOVQ n+32(FP), CX

	SHRQ $3, CX
	JZ   rgbdone

	VXORPS  Y12, Y12, Y12
	VMOVUPS nrgbaK<>+0(SB), Y13
	VMOVUPS nrgbaK<>+32(SB), Y14
	VMOVUPS nrgbaK<>+64(SB), Y15
	VMOVDQU rgbShuf<>+0(SB), X8
	VMOVDQU rgbShuf<>+16(SB), X9
	VMOVDQU rgbShuf<>+32(SB), X10
	VMOVDQU rgbShuf<>+48(SB), X11

rgbloop:
	CHAN(SI, X3)
	CHAN(DI, X4)
	CHAN(R8, X5)
	VPUNPCKLQDQ X4, X3, X3
	VPSHUFB     X8, X3, X6
	VPSHUFB     X9, X5, X7
	VPOR        X7, X6, X6
	VPSHUFB     X10, X3, X1
	VPSHUFB     X11, X5, X2
	VPOR        X2, X1, X1
	VMOVDQU     X6, (R9)
	VMOVQ       X1, 16(R9)

	ADDQ $32, SI
	ADDQ $32, DI
	ADDQ $32, R8
	ADDQ $24, R9
	DECQ CX
	JNZ  rgbloop

	VZEROUPPER

rgbdone:
	RET
