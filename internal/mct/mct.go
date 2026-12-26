// Package mct implements multi-component transforms for JPEG 2000.
//
// JPEG 2000 supports two types of component transforms:
// - ICT (Irreversible Color Transform): RGB to YCbCr for lossy compression
// - RCT (Reversible Color Transform): RGB to YCrCb for lossless compression
package mct

import "math"

// Forward transforms

// ForwardICT applies the irreversible color transform (RGB to YCbCr).
// This is used for lossy compression.
//
// Each product is converted to float64 before it is added, here and in
// InverseICT, so that the compiler rounds it: the Go specification lets it
// fuse a multiply and an add otherwise, which arm64 does and amd64 does not,
// and the encoder then wrote different files on the two.
func ForwardICT(r, g, b []float64) {
	g, b = g[:len(r)], b[:len(r)] // one bounds check, not one a sample
	for i := range r {
		y := float64(0.299*r[i]) + float64(0.587*g[i]) + float64(0.114*b[i])
		cb := float64(-0.16875*r[i]) - float64(0.33126*g[i]) + float64(0.5*b[i])
		cr := float64(0.5*r[i]) - float64(0.41869*g[i]) - float64(0.08131*b[i])

		r[i] = y
		g[i] = cb
		b[i] = cr
	}
}

// ForwardRCT applies the reversible color transform.
// This is used for lossless compression.
func ForwardRCT(r, g, b []int32) {
	for i := range r {
		y := (r[i] + 2*g[i] + b[i]) >> 2
		u := b[i] - g[i]
		v := r[i] - g[i]

		r[i] = y
		g[i] = u
		b[i] = v
	}
}

// ForwardRCT32 applies the reversible color transform with overflow-safe
// 64-bit intermediate arithmetic for 32-bit data.
func ForwardRCT32(r, g, b []int32) {
	for i := range r {
		y := int32((int64(r[i]) + 2*int64(g[i]) + int64(b[i])) >> 2)
		u := b[i] - g[i]
		v := r[i] - g[i]

		r[i] = y
		g[i] = u
		b[i] = v
	}
}

// Inverse transforms

// InverseRCT32 applies the inverse reversible color transform with
// overflow-safe 64-bit intermediate arithmetic for 32-bit data.
func InverseRCT32(y, u, v []int32) {
	for i := range y {
		g := int32(int64(y[i]) - (int64(u[i])+int64(v[i]))>>2)
		r := v[i] + g
		b := u[i] + g

		y[i] = r
		u[i] = g
		v[i] = b
	}
}

// InverseICT applies the inverse irreversible color transform (YCbCr to RGB).
func InverseICT(y, cb, cr []float64) {
	for i := range y {
		r := y[i] + float64(1.402*cr[i])
		g := y[i] - float64(0.34413*cb[i]) - float64(0.71414*cr[i])
		b := y[i] + float64(1.772*cb[i])

		y[i] = r
		cb[i] = g
		cr[i] = b
	}
}

// InverseRCT applies the inverse reversible color transform to integer
// samples. It computes in 64 bits and a result int32 cannot hold becomes the
// nearest it can, which only a damaged file needs: in 32 bits the sum wrapped
// and a sample far above the range came out below it.
func InverseRCT(y, u, v []int32) {
	for i := range y {
		uu, vv := int64(u[i]), int64(v[i])
		g := int64(y[i]) - (uu+vv)>>2

		r, b := vv+g, uu+g

		// One test for the three: each lies in int32 if 2^31 more than it has
		// no bit above the 32nd.
		if uint64(r+1<<31)|uint64(g+1<<31)|uint64(b+1<<31) >= 1<<32 {
			r, g, b = int64(SaturateInt32(r)), int64(SaturateInt32(g)), int64(SaturateInt32(b))
		}
		y[i], u[i], v[i] = int32(r), int32(g), int32(b)
	}
}

// SaturateInt32 returns the int32 nearest to v.
func SaturateInt32(v int64) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	return int32(v)
}

// DC level shift functions

// DCLevelShiftForward applies DC level shift before encoding.
// For unsigned data: subtract 2^(precision-1)
func DCLevelShiftForward(data []int32, precision int) {
	shift := int32(1) << (precision - 1)
	for i := range data {
		data[i] -= shift
	}
}

// DCLevelShiftInverse applies the inverse DC level shift, adding
// 2^(precision-1), to words that are not samples yet: those of a component
// with an NLT point transform, which is undone after it. The sum wraps, as the
// words do. Samples go through LevelShiftSamples.
func DCLevelShiftInverse(data []int32, precision int) {
	shift := int32(1) << (precision - 1)
	for i := range data {
		data[i] += shift
	}
}

// LevelShiftSamples turns the reconstructed values of an integer component
// into its samples: it undoes the DC level shift of an unsigned one (ISO/IEC
// 15444-1 G.1.2) and gives a value outside the component's range the nearest
// value in it. The standard leaves that case open and names this as the usual
// answer. The bound is applied to the value before the shift: applied to the
// sum, which can wrap, it made a sample far above the range the lowest value
// (defect 107).
//
// An unsigned sample of more than 31 bits does not fit int32, and comes back
// as its highest 31. A signed one of 32 bits or more has no bound to apply
// that int32 does not.
func LevelShiftSamples(data []int32, precision int, signed bool) {
	if precision > 31 {
		if signed {
			return
		}
		shift, drop := int64(1)<<(precision-1), uint(precision-31)
		for i, v := range data {
			data[i] = SaturateInt32(max(int64(v)+shift, 0) >> drop)
		}
		return
	}
	hi := int32(1)<<(precision-1) - 1
	lo, shift := -hi-1, int32(0)
	if !signed {
		shift = hi + 1
	}
	// Every sample is tested, a block at a time and without a branch. Counted
	// from the low end of the range, modulo 2^32, a value in it has no bit at
	// or above the precision, and any other value has one. A block with none
	// is done, and only one that has some is gone through value by value.
	above := ^uint32(0) << precision
	for len(data) > 0 {
		block := data[:min(len(data), 1024)]
		data = data[len(block):]
		bits := uint32(0)
		if signed {
			for _, v := range block {
				bits |= uint32(v - lo)
			}
		} else {
			for i, v := range block {
				v += shift
				block[i] = v
				bits |= uint32(v)
			}
		}
		if bits&above == 0 {
			continue
		}
		for i, v := range block {
			v -= shift // back to what it was, whether or not the sum wrapped
			if v > hi {
				v = hi
			} else if v < lo {
				v = lo
			}
			block[i] = v + shift
		}
	}
}

// Utility functions for component transforms

// Custom MCT matrix transforms
