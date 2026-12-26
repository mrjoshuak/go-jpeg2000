// Package mct implements multi-component transforms for JPEG 2000.
//
// JPEG 2000 supports two types of component transforms:
// - ICT (Irreversible Color Transform): RGB to YCbCr for lossy compression
// - RCT (Reversible Color Transform): RGB to YCrCb for lossless compression
package mct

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

// InverseRCT applies the inverse reversible color transform.
func InverseRCT(y, u, v []int32) {
	for i := range y {
		g := y[i] - ((u[i] + v[i]) >> 2)
		r := v[i] + g
		b := u[i] + g

		y[i] = r
		u[i] = g
		v[i] = b
	}
}

// Clamp functions

// DC level shift functions

// DCLevelShiftForward applies DC level shift before encoding.
// For unsigned data: subtract 2^(precision-1)
func DCLevelShiftForward(data []int32, precision int) {
	shift := int32(1) << (precision - 1)
	for i := range data {
		data[i] -= shift
	}
}

// DCLevelShiftInverse applies inverse DC level shift after decoding.
// For unsigned data: add 2^(precision-1)
func DCLevelShiftInverse(data []int32, precision int) {
	shift := int32(1) << (precision - 1)
	for i := range data {
		data[i] += shift
	}
}

// Utility functions for component transforms

// Custom MCT matrix transforms
