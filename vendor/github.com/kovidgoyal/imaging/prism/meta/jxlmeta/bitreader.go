package jxlmeta

import (
	"errors"
	"fmt"
	"io"
	"math"
)

var errTruncated = fmt.Errorf("truncated JPEG XL header: %w", io.ErrUnexpectedEOF)
var errInvalid = errors.New("invalid JPEG XL header")

// bitReader reads the LSB-first bit packed fields of a JPEG XL codestream.
// Errors are sticky, once one occurs all subsequent reads return zero.
type bitReader struct {
	data []byte
	pos  int // in bits
	err  error
}

func (r *bitReader) fail(err error) {
	if r.err == nil {
		r.err = err
	}
}

func (r *bitReader) bits(n int) uint64 {
	if r.err != nil || n == 0 {
		return 0
	}
	if r.pos+n > len(r.data)*8 {
		r.fail(errTruncated)
		return 0
	}
	var v uint64
	for i := 0; i < n; {
		byte_idx, bit_idx := r.pos>>3, r.pos&7
		take := min(8-bit_idx, n-i)
		chunk := (uint64(r.data[byte_idx]) >> bit_idx) & (1<<take - 1)
		v |= chunk << i
		i += take
		r.pos += take
	}
	return v
}

func (r *bitReader) bit() bool { return r.bits(1) != 0 }

// u32dist is one of the four distributions of a U32() field: either a
// direct value or offset + n bits.
type u32dist struct {
	offset uint32
	nbits  uint8
	direct bool
}

func val(v uint32) u32dist                { return u32dist{offset: v, direct: true} }
func bitsOff(n uint8, off uint32) u32dist { return u32dist{offset: off, nbits: n} }
func nbits(n uint8) u32dist               { return u32dist{nbits: n} }

func (r *bitReader) u32(d0, d1, d2, d3 u32dist) uint32 {
	d := [4]u32dist{d0, d1, d2, d3}[r.bits(2)]
	if d.direct {
		return d.offset
	}
	return uint32(r.bits(int(d.nbits))) + d.offset
}

func (r *bitReader) u64() uint64 {
	switch r.bits(2) {
	case 0:
		return 0
	case 1:
		return 1 + r.bits(4)
	case 2:
		return 17 + r.bits(8)
	}
	v := r.bits(12)
	for shift := 12; r.bit(); shift += 8 {
		if shift == 60 {
			v |= r.bits(4) << shift
			break
		}
		v |= r.bits(8) << shift
		if r.err != nil {
			break
		}
	}
	return v
}

func (r *bitReader) enum() uint32 {
	v := r.u32(val(0), val(1), bitsOff(4, 2), bitsOff(6, 18))
	if v > 63 {
		r.fail(errInvalid)
	}
	return v
}

func (r *bitReader) f16() float32 {
	b := uint32(r.bits(16))
	sign, exp, mantissa := b>>15, (b>>10)&0x1f, b&0x3ff
	switch exp {
	case 31:
		r.fail(errInvalid)
		return 0
	case 0:
		v := float32(mantissa) / (1 << 24)
		if sign != 0 {
			v = -v
		}
		return v
	}
	return math.Float32frombits(sign<<31 | (exp+127-15)<<23 | mantissa<<13)
}

func (r *bitReader) skip(n uint64) {
	if r.err != nil {
		return
	}
	if uint64(len(r.data)*8-r.pos) < n {
		r.fail(errTruncated)
		return
	}
	r.pos += int(n)
}

func unpackSigned(v uint32) int32 {
	if v&1 == 0 {
		return int32(v >> 1)
	}
	return -int32(v>>1) - 1
}
