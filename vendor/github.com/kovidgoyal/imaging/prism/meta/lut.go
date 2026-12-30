package meta

import (
	"math"
	"sync"
)

// Lookup tables for the 1D functions used in CICP color conversion
// pipelines. These functions involve one or more calls to math.Pow and so
// dominate the cost of conversion. The tables are computed once per process
// and verified to be accurate, falling back to the exact function otherwise.

// The size of tables for input transfer functions. Since 65535 = 255 * 257,
// all 8 and 16 bit values lie exactly on table nodes, so for those the
// table is exact.
const inputTableSize = 65535

// The size of tables for functions sampled in a warped domain
const warpedTableSize = 4096
const luminanceTableSize = 16384

// Maximum absolute error allowed for warped tables (a tenth of a 16-bit level)
const maxTableError = 0.1 / 65535

type table struct {
	v    []float64
	n    float64
	warp func(float64) float64
}

func newTable(f func(float64) float64, n int, warp, unwarp func(float64) float64) *table {
	t := &table{v: make([]float64, n+2), n: float64(n), warp: warp}
	for i := 0; i <= n; i++ {
		t.v[i] = f(unwarp(float64(i) / float64(n)))
	}
	t.v[n+1] = t.v[n] // so that interpolation at x == 1 needs no special case
	return t
}

// at must only be called with x in [0, 1]
func (t *table) at(x float64) float64 {
	u := t.warp(x) * t.n
	i := int(u)
	frac := u - float64(i)
	return t.v[i] + frac*(t.v[i+1]-t.v[i])
}

// maxError returns the maximum absolute error of the table at the midpoints
// between nodes, where interpolation error is largest
func (t *table) maxError(f func(float64) float64, unwarp func(float64) float64, relative_to func(float64) float64) (ans float64) {
	n := len(t.v) - 2
	for i := range n {
		x := unwarp((float64(i) + 0.5) / float64(n))
		e := math.Abs(f(x) - t.at(x))
		if relative_to != nil {
			e /= max(math.Abs(relative_to(x)), 1e-300)
		}
		if math.IsNaN(e) || math.IsInf(e, 0) {
			return math.Inf(1)
		}
		ans = max(ans, e)
	}
	return
}

func identity(x float64) float64 { return x }
func quartic(x float64) float64  { return x * x * x * x }
func quartic_root(x float64) float64 {
	return math.Sqrt(math.Sqrt(x))
}

var table_cache sync.Map

// Used in tests to compare with exact computation
var use_lookup_tables = true

func cached(key string, create func() func(float64) float64) func(float64) float64 {
	if f, ok := table_cache.Load(key); ok {
		return f.(func(float64) float64)
	}
	f, _ := table_cache.LoadOrStore(key, create())
	return f.(func(float64) float64)
}

// inputCurve returns a fast version of f, a transfer function applied to
// encoded input values. Inputs outside [0, 1] use f directly.
func inputCurve(key string, f func(float64) float64) func(float64) float64 {
	if !use_lookup_tables {
		return f
	}
	return cached("input:"+key, func() func(float64) float64 {
		t := newTable(f, inputTableSize, identity, identity)
		return func(x float64) float64 {
			if x >= 0 && x <= 1 {
				return t.at(x)
			}
			return f(x)
		}
	})
}

// outputCurve returns a fast version of x -> max(0, min(f(x), 1)), a
// transfer function applied to linear values whose result is clamped to
// [0, 1]. The table is sampled in a quartic root domain which matches the
// shape of power law type transfer functions. Requires f to be monotonic
// increasing with f(0) == 0 and f(1) == 1, falls back to the exact function
// otherwise.
func outputCurve(key string, f func(float64) float64) func(float64) float64 {
	exact := func(x float64) float64 { return max(0, min(f(x), 1)) }
	if !use_lookup_tables {
		return exact
	}
	return cached("output:"+key, func() func(float64) float64 {
		if math.Abs(f(0)) > 1e-12 || math.Abs(f(1)-1) > 1e-9 {
			return exact
		}
		t := newTable(exact, warpedTableSize, quartic_root, quartic)
		if t.maxError(exact, quartic, nil) > maxTableError {
			return exact
		}
		for i := 1; i < len(t.v); i++ {
			if t.v[i] < t.v[i-1] {
				return exact
			}
		}
		return func(x float64) float64 {
			if x > 0 && x < 1 {
				return t.at(x)
			}
			// This also handles NaN which is passed to exact()
			return exact(x)
		}
	})
}

// luminanceCurve returns a fast version of f, a function of luminance in
// [0, 1] whose result is a multiplier. The table is verified to have a
// small relative error.
func luminanceCurve(key string, f func(float64) float64) func(float64) float64 {
	if !use_lookup_tables {
		return f
	}
	return cached("luminance:"+key, func() func(float64) float64 {
		t := newTable(f, luminanceTableSize, quartic_root, quartic)
		if t.maxError(f, quartic, f) > 1e-6 {
			return f
		}
		return func(x float64) float64 {
			if x >= 0 && x <= 1 {
				return t.at(x)
			}
			return f(x)
		}
	})
}
