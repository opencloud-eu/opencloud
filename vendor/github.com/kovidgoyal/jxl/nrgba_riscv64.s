//go:build riscv64 && riscv64.rva23u64 && !noasm

#include "textflag.h"

DATA nrgbaK<>+0(SB)/4, $0x00000000
DATA nrgbaK<>+4(SB)/4, $0x3f800000
DATA nrgbaK<>+8(SB)/4, $0x437f0000
DATA nrgbaK<>+12(SB)/4, $0x3f000000
GLOBL nrgbaK<>(SB), RODATA|NOPTR, $16

#define CHAN(P, O) \
	VLE32V       (P), V1         \
	VMFLTVF      F0, V1, V0      \
	VFMERGEVFM   F0, V1, V0, V1  \
	VMFGTVF      F1, V1, V0      \
	VFMERGEVFM   F1, V1, V0, V1  \
	VFWMULVF     F2, V1, V2      \
	VFWADDWF     F3, V2, V2      \
	VFNCVTRTZXFW V2, O

// func nrgba8RVV(red, green, blue *float32, dst *uint8, n int)
//
// Opaque 8-bit NRGBA from three planes.
TEXT ·nrgba8RVV(SB), NOSPLIT, $0-40
	MOV red+0(FP), X10
	MOV green+8(FP), X11
	MOV blue+16(FP), X12
	MOV dst+24(FP), X13
	MOV n+32(FP), X14

	BEQZ X14, done

	MOV  $nrgbaK<>(SB), X15
	MOVF 0(X15), F0
	MOVF 4(X15), F1
	MOVF 8(X15), F2
	MOVF 12(X15), F3

loop:
	VSETVLI X14, E32, M1, TA, MA, X16

	CHAN(X10, V12)
	CHAN(X11, V13)
	CHAN(X12, V14)

	VSETVLI X16, E16, MF2, TA, MA, X0
	VNSRLWI $0, V12, V20
	VNSRLWI $0, V13, V21
	VNSRLWI $0, V14, V22

	VSETVLI X16, E8, MF4, TA, MA, X0
	VNSRLWI $0, V20, V8
	VNSRLWI $0, V21, V9
	VNSRLWI $0, V22, V10
	VMVVI   $-1, V11

	VSSEG4E8V V8, (X13)

	SLLI $2, X16, X17
	ADD  X17, X10
	ADD  X17, X11
	ADD  X17, X12
	ADD  X17, X13
	SUB  X16, X14
	BNEZ X14, loop

done:
	RET

// func rgb8RVV(red, green, blue *float32, dst *uint8, n int)
//
// Packed 8-bit RGB from three planes.
TEXT ·rgb8RVV(SB), NOSPLIT, $0-40
	MOV red+0(FP), X10
	MOV green+8(FP), X11
	MOV blue+16(FP), X12
	MOV dst+24(FP), X13
	MOV n+32(FP), X14

	BEQZ X14, rgbdone

	MOV  $nrgbaK<>(SB), X15
	MOVF 0(X15), F0
	MOVF 4(X15), F1
	MOVF 8(X15), F2
	MOVF 12(X15), F3

rgbloop:
	VSETVLI X14, E32, M1, TA, MA, X16

	CHAN(X10, V12)
	CHAN(X11, V13)
	CHAN(X12, V14)

	VSETVLI X16, E16, MF2, TA, MA, X0
	VNSRLWI $0, V12, V20
	VNSRLWI $0, V13, V21
	VNSRLWI $0, V14, V22

	VSETVLI X16, E8, MF4, TA, MA, X0
	VNSRLWI $0, V20, V8
	VNSRLWI $0, V21, V9
	VNSRLWI $0, V22, V10

	VSSEG3E8V V8, (X13)

	SLLI $2, X16, X17
	ADD  X17, X10
	ADD  X17, X11
	ADD  X17, X12
	SLLI $1, X16, X18
	ADD  X16, X18
	ADD  X18, X13
	SUB  X16, X14
	BNEZ X14, rgbloop

rgbdone:
	RET
