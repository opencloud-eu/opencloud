package meta

import (
	"fmt"
	"math"

	"github.com/kovidgoyal/imaging/prism/meta/icc"
)

// Tone mapping of HDR (PQ and HLG) content to SDR. This is a port of the
// tone mapping libjxl uses in the ICC profiles it generates for PQ and HLG
// color spaces (lib/jxl/cms/tone_mapping.h), Copyright (c) the JPEG XL Project
// Authors, BSD license. Matching it means we produce the same results as
// libjxl and ImageMagick.

const (
	// PQ content is tone mapped from the full PQ range to this peak luminance
	pqSourcePeakNits = 10000
	sdrTargetNits    = 250
	// HLG OOTF parameters
	hlgSourceNits = 300
	hlgTargetNits = 80
	// How much to preserve saturation vs luminance when gamut mapping
	gamutMapPreserveSaturation = 0.3
)

const (
	pqM1 = 2610.0 / 16384
	pqM2 = (2523.0 / 4096) * 128
	pqC1 = 3424.0 / 4096
	pqC2 = (2413.0 / 4096) * 32
	pqC3 = (2392.0 / 4096) * 32
)

// Inverse PQ EOTF, input in nits
func pqEncode(nits float64) float64 {
	if nits <= 0 {
		return 0
	}
	xp := math.Pow(nits/10000, pqM1)
	return math.Pow((pqC1+xp*pqC2)/(1+xp*pqC3), pqM2)
}

// PQ EOTF, output in nits
func pqDecode(e float64) float64 {
	if e <= 0 {
		return 0
	}
	xp := math.Pow(e, 1/pqM2)
	num := max(xp-pqC1, 0)
	return 10000 * math.Pow(num/(pqC2-pqC3*xp), 1/pqM1)
}

// rec2408ToneMapper implements the BT.2390 EETF applied to luminance
type rec2408ToneMapper struct {
	lum                                      [3]float64
	sourcePeak, targetPeak                   float64
	pqMin, pqRange, invPQRange, minLum, ks   float64
	maxLum, invOneMinusKs, normalizer, invTP float64
	fastMultiplier                           func(float64) float64
}

func newRec2408ToneMapper(sourceMin, sourcePeak, targetMin, targetPeak float64, lum [3]float64) *rec2408ToneMapper {
	t := &rec2408ToneMapper{lum: lum, sourcePeak: sourcePeak, targetPeak: targetPeak}
	t.pqMin = pqEncode(sourceMin)
	t.pqRange = pqEncode(sourcePeak) - t.pqMin
	t.invPQRange = 1 / t.pqRange
	t.minLum = (pqEncode(targetMin) - t.pqMin) * t.invPQRange
	t.maxLum = (pqEncode(targetPeak) - t.pqMin) * t.invPQRange
	t.ks = 1.5*t.maxLum - 0.5
	t.invOneMinusKs = 1 / max(1e-6, 1-t.ks)
	t.normalizer = sourcePeak / targetPeak
	t.invTP = 1 / targetPeak
	key := fmt.Sprint(sourceMin, sourcePeak, targetMin, targetPeak, lum)
	t.fastMultiplier = luminanceCurve(key, func(l float64) float64 {
		if l*t.sourcePeak <= minToneMapLuminance {
			l = minToneMapLuminance / t.sourcePeak
		}
		return t.multiplier(l)
	})
	return t
}

func (t *rec2408ToneMapper) p(b float64) float64 {
	tb := (b - t.ks) * t.invOneMinusKs
	tb2 := tb * tb
	tb3 := tb2 * tb
	return (2*tb3-3*tb2+1)*t.ks + (tb3-2*tb2+tb)*(1-t.ks) + (-2*tb3+3*tb2)*t.maxLum
}

const minToneMapLuminance = 1e-6 // in nits

// multiplier returns the factor by which to multiply linear RGB (with 1 ==
// sourcePeak) to tone map it to linear RGB with 1 == targetPeak, as a
// function of the luminance of the input, normalized so that 1 ==
// sourcePeak. Must not be called with luminance <= minToneMapLuminance nits.
func (t *rec2408ToneMapper) multiplier(normalizedLuminance float64) float64 {
	luminance := t.sourcePeak * normalizedLuminance
	npq := min(1, (pqEncode(luminance)-t.pqMin)*t.invPQRange)
	e2 := npq
	if npq >= t.ks {
		e2 = t.p(npq)
	}
	ome := 1 - e2
	ome *= ome
	e3 := t.minLum*ome*ome + e2
	e4 := e3*t.pqRange + t.pqMin
	newLuminance := max(0, min(pqDecode(e4), t.targetPeak))
	return newLuminance / luminance * t.normalizer
}

// cap is the output for inputs with luminance <= minToneMapLuminance nits
func (t *rec2408ToneMapper) cap(normalizedLuminance float64) float64 {
	luminance := t.sourcePeak * normalizedLuminance
	e := min(1, (pqEncode(luminance)-t.pqMin)*t.invPQRange)
	ome := (1 - e) * (1 - e)
	e = t.minLum*ome*ome + e
	return max(0, min(pqDecode(e*t.pqRange+t.pqMin), t.targetPeak)) * t.invTP
}

// Input is linear light with 1 == sourcePeak, output has 1 == targetPeak
func (t *rec2408ToneMapper) toneMap(r, g, b float64) (float64, float64, float64) {
	l := t.lum[0]*r + t.lum[1]*g + t.lum[2]*b
	if l*t.sourcePeak <= minToneMapLuminance {
		c := t.cap(l)
		return c, c, c
	}
	m := t.fastMultiplier(l)
	return r * m, g * m, b * m
}

type hlgOOTF struct {
	lum      [3]float64
	exponent float64
}

func newHLGOOTF(sourceNits, targetNits float64, lum [3]float64) *hlgOOTF {
	gamma := math.Pow(1.111, math.Log2(targetNits/sourceNits))
	return &hlgOOTF{lum: lum, exponent: gamma - 1}
}

func (h *hlgOOTF) apply(r, g, b float64) (float64, float64, float64) {
	if math.Abs(h.exponent) <= 0.01 {
		return r, g, b
	}
	luminance := h.lum[0]*r + h.lum[1]*g + h.lum[2]*b
	ratio := min(math.Pow(luminance, h.exponent), 1e9)
	return r * ratio, g * ratio, b * ratio
}

// gamutMap desaturates out of gamut colors by mixing in gray of the same
// luminance and then scales so that the max component is at most 1.
func gamutMap(rgb [3]float64, lum [3]float64, preserveSaturation float64) [3]float64 {
	luminance := lum[0]*rgb[0] + lum[1]*rgb[1] + lum[2]*rgb[2]
	var mixSat, mixLum float64
	for _, val := range rgb {
		d := val - luminance
		inv := 1.0
		if d != 0 {
			inv = 1 / d
		}
		vod := val * inv
		if d < 0 {
			mixSat = max(mixSat, vod)
		}
		if d <= 0 {
			mixLum = max(mixLum, mixSat)
		} else {
			mixLum = max(mixLum, vod-inv)
		}
	}
	mix := max(0, min(preserveSaturation*(mixSat-mixLum)+mixLum, 1))
	mx := 1.0
	for i, val := range rgb {
		rgb[i] = mix*(luminance-val) + val
		mx = max(mx, rgb[i])
	}
	for i := range rgb {
		rgb[i] /= mx
	}
	return rgb
}

// hdrToSDR is a pipeline stage that operates on linear RGB in the source
// primaries, converting HDR to SDR linear light.
type hdrToSDR struct {
	name string
	lum  [3]float64
	tm   *rec2408ToneMapper
	ootf *hlgOOTF
}

func newHDRToSDR(transfer int, rgbToXYZ icc.Matrix3) *hdrToSDR {
	lum := rgbToXYZ[1]
	ans := &hdrToSDR{lum: lum}
	switch transfer {
	case 16:
		ans.name = "PQ"
		ans.tm = newRec2408ToneMapper(0, pqSourcePeakNits, 0, sdrTargetNits, lum)
	case 18:
		ans.name = "HLG"
		ans.ootf = newHLGOOTF(hlgSourceNits, hlgTargetNits, lum)
	default:
		return nil
	}
	return ans
}

func (t *hdrToSDR) Transform(r, g, b float64) (float64, float64, float64) {
	if t.tm != nil {
		r, g, b = t.tm.toneMap(r, g, b)
	} else {
		r, g, b = t.ootf.apply(r, g, b)
	}
	c := gamutMap([3]float64{r, g, b}, t.lum, gamutMapPreserveSaturation)
	return c[0], c[1], c[2]
}

func (t *hdrToSDR) TransformGeneral(o, i []float64) {
	o[0], o[1], o[2] = t.Transform(i[0], i[1], i[2])
}
func (t *hdrToSDR) IOSig() (int, int)                        { return 3, 3 }
func (t *hdrToSDR) Iter(f func(icc.ChannelTransformer) bool) { f(t) }
func (t *hdrToSDR) String() string                           { return fmt.Sprintf("HDRToSDR{%s}", t.name) }
