//go:build arm64 && !noasm

#include "textflag.h"

#define FMAX4S(Vd, Vn, Vm) WORD $(0x4e20f400 | ((Vm) << 16) | ((Vn) << 5) | (Vd))
#define FMIN4S(Vd, Vn, Vm) WORD $(0x4ea0f400 | ((Vm) << 16) | ((Vn) << 5) | (Vd))
#define FCVTL2D(Vd, Vn)    WORD $(0x0e617800 | ((Vn) << 5) | (Vd))
#define FCVTL22D(Vd, Vn)   WORD $(0x4e617800 | ((Vn) << 5) | (Vd))
#define FMUL2D(Vd, Vn, Vm) WORD $(0x6e60dc00 | ((Vm) << 16) | ((Vn) << 5) | (Vd))
#define FADD2D(Vd, Vn, Vm) WORD $(0x4e60d400 | ((Vm) << 16) | ((Vn) << 5) | (Vd))
#define FCVTZU2D(Vd, Vn)   WORD $(0x6ee1b800 | ((Vn) << 5) | (Vd))
#define XTN2S(Vd, Vn)      WORD $(0x0ea12800 | ((Vn) << 5) | (Vd))
#define XTN24S(Vd, Vn)     WORD $(0x4ea12800 | ((Vn) << 5) | (Vd))
#define XTN4H(Vd, Vn)      WORD $(0x0e612800 | ((Vn) << 5) | (Vd))
#define XTN28H(Vd, Vn)     WORD $(0x4e612800 | ((Vn) << 5) | (Vd))
#define XTN8B(Vd, Vn)      WORD $(0x0e212800 | ((Vn) << 5) | (Vd))

#define HALF(S, Q)          \
	FMAX4S(S, S, 28)    \
	FMIN4S(S, S, 29)    \
	FCVTL2D(20, S)      \
	FCVTL22D(21, S)     \
	FMUL2D(20, 20, 30)  \
	FMUL2D(21, 21, 30)  \
	FADD2D(20, 20, 31)  \
	FADD2D(21, 21, 31)  \
	FCVTZU2D(20, 20)    \
	FCVTZU2D(21, 21)    \
	XTN2S(Q, 20)        \
	XTN24S(Q, 21)

#define CHAN(A, B, O) \
	HALF(A, 24)   \
	HALF(B, 25)   \
	XTN4H(O, 24)  \
	XTN28H(O, 25) \
	XTN8B(O, O)

DATA nrgbaK<>+0(SB)/4, $0x3f800000
DATA nrgbaK<>+4(SB)/4, $0x3f800000
DATA nrgbaK<>+8(SB)/4, $0x3f800000
DATA nrgbaK<>+12(SB)/4, $0x3f800000
DATA nrgbaK<>+16(SB)/8, $0x406fe00000000000
DATA nrgbaK<>+24(SB)/8, $0x406fe00000000000
DATA nrgbaK<>+32(SB)/8, $0x3fe0000000000000
DATA nrgbaK<>+40(SB)/8, $0x3fe0000000000000
GLOBL nrgbaK<>(SB), RODATA|NOPTR, $48

// func nrgba8NEON(red, green, blue *float32, dst *uint8, n int)
//
// Opaque 8-bit NRGBA from three planes, n a multiple of eight.
TEXT ·nrgba8NEON(SB), NOSPLIT, $0-40
	MOVD red+0(FP), R0
	MOVD green+8(FP), R1
	MOVD blue+16(FP), R2
	MOVD dst+24(FP), R3
	MOVD n+32(FP), R4

	LSR  $3, R4
	CBZ  R4, done

	MOVD $nrgbaK<>(SB), R5
	VLD1 (R5), [V29.D2, V30.D2, V31.D2]
	VEOR V28.B16, V28.B16, V28.B16
	VMOVI $255, V19.B8

loop:
	VLD1.P 32(R0), [V0.S4, V1.S4]
	VLD1.P 32(R1), [V2.S4, V3.S4]
	VLD1.P 32(R2), [V4.S4, V5.S4]
	CHAN(0, 1, 16)
	CHAN(2, 3, 17)
	CHAN(4, 5, 18)
	VST4.P [V16.B8, V17.B8, V18.B8, V19.B8], 32(R3)
	SUBS $1, R4
	BNE  loop

done:
	RET

// func rgb8NEON(red, green, blue *float32, dst *uint8, n int)
//
// Packed 8-bit RGB from three planes, n a multiple of eight.
TEXT ·rgb8NEON(SB), NOSPLIT, $0-40
	MOVD red+0(FP), R0
	MOVD green+8(FP), R1
	MOVD blue+16(FP), R2
	MOVD dst+24(FP), R3
	MOVD n+32(FP), R4

	LSR  $3, R4
	CBZ  R4, rgbdone

	MOVD $nrgbaK<>(SB), R5
	VLD1 (R5), [V29.D2, V30.D2, V31.D2]
	VEOR V28.B16, V28.B16, V28.B16

rgbloop:
	VLD1.P 32(R0), [V0.S4, V1.S4]
	VLD1.P 32(R1), [V2.S4, V3.S4]
	VLD1.P 32(R2), [V4.S4, V5.S4]
	CHAN(0, 1, 16)
	CHAN(2, 3, 17)
	CHAN(4, 5, 18)
	VST3.P [V16.B8, V17.B8, V18.B8], 24(R3)
	SUBS $1, R4
	BNE  rgbloop

rgbdone:
	RET
