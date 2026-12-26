package mct

import (
	"math"
	"testing"
)

// The component transforms, checked against ISO/IEC 15444-1 Annex G with
// values worked by hand. The existing tests for these functions are round
// trips, and a forward and an inverse transform that share a mistake pass a
// round trip together.

// rctCases are (R, G, B) triples and their reversible transform, the equations
// of G.2.1:
//
//	Y0 = floor((R + 2G + B) / 4)    Y1 = B - G    Y2 = R - G
//
// The inverse, G.2.2:
//
//	G = Y0 - floor((Y2 + Y1) / 4)   R = Y2 + G    B = Y1 + G
var rctCases = []struct {
	name       string
	r, g, b    int64
	y0, y1, y2 int64
}{
	// (100 + 100 + 30) / 4 = 57.5 -> 57.
	{"typical", 100, 50, 30, 57, -20, 50},
	// floor, not truncation: (-1 + 0 + 0) / 4 = -0.25 -> -1.
	{"negative sum rounds down", -1, 0, 0, -1, 0, -1},
	// (-3 - 4 - 2) / 4 = -2.25 -> -3.
	{"negative samples", -3, -2, -2, -3, 0, -1},
	// A grey sample has no chrominance.
	{"grey", 77, 77, 77, 77, 0, 0},
	// (255 + 0 + 0) / 4 = 63.75 -> 63.
	{"red", 255, 0, 0, 63, 0, 255},
	// (0 + 510 + 0) / 4 = 127.5 -> 127.
	{"green", 0, 255, 0, 127, -255, -255},
	{"blue", 0, 0, 255, 63, 255, 0},
	// DC level shifted 8-bit extremes: (-128 + 254 - 128) / 4 = -0.5 -> -1.
	{"level-shifted extremes", -128, 127, -128, -1, -255, -255},
}

func TestRCT_AnnexG2(t *testing.T) {
	for _, c := range rctCases {
		r, g, b := []int32{int32(c.r)}, []int32{int32(c.g)}, []int32{int32(c.b)}
		ForwardRCT(r, g, b)
		if int64(r[0]) != c.y0 || int64(g[0]) != c.y1 || int64(b[0]) != c.y2 {
			t.Errorf("%s: ForwardRCT(%d, %d, %d) = (%d, %d, %d), want (%d, %d, %d)",
				c.name, c.r, c.g, c.b, r[0], g[0], b[0], c.y0, c.y1, c.y2)
		}
		r, g, b = []int32{int32(c.r)}, []int32{int32(c.g)}, []int32{int32(c.b)}
		ForwardRCT32(r, g, b)
		if int64(r[0]) != c.y0 || int64(g[0]) != c.y1 || int64(b[0]) != c.y2 {
			t.Errorf("%s: ForwardRCT32(%d, %d, %d) = (%d, %d, %d), want (%d, %d, %d)",
				c.name, c.r, c.g, c.b, r[0], g[0], b[0], c.y0, c.y1, c.y2)
		}
		r64, g64, b64 := []int64{c.r}, []int64{c.g}, []int64{c.b}
		ForwardRCT64(r64, g64, b64)
		if r64[0] != c.y0 || g64[0] != c.y1 || b64[0] != c.y2 {
			t.Errorf("%s: ForwardRCT64(%d, %d, %d) = (%d, %d, %d), want (%d, %d, %d)",
				c.name, c.r, c.g, c.b, r64[0], g64[0], b64[0], c.y0, c.y1, c.y2)
		}

		y, u, v := []int32{int32(c.y0)}, []int32{int32(c.y1)}, []int32{int32(c.y2)}
		InverseRCT(y, u, v)
		if int64(y[0]) != c.r || int64(u[0]) != c.g || int64(v[0]) != c.b {
			t.Errorf("%s: InverseRCT(%d, %d, %d) = (%d, %d, %d), want (%d, %d, %d)",
				c.name, c.y0, c.y1, c.y2, y[0], u[0], v[0], c.r, c.g, c.b)
		}
		y, u, v = []int32{int32(c.y0)}, []int32{int32(c.y1)}, []int32{int32(c.y2)}
		InverseRCT32(y, u, v)
		if int64(y[0]) != c.r || int64(u[0]) != c.g || int64(v[0]) != c.b {
			t.Errorf("%s: InverseRCT32(%d, %d, %d) = (%d, %d, %d), want (%d, %d, %d)",
				c.name, c.y0, c.y1, c.y2, y[0], u[0], v[0], c.r, c.g, c.b)
		}
		y64, u64, v64 := []int64{c.y0}, []int64{c.y1}, []int64{c.y2}
		InverseRCT64(y64, u64, v64)
		if y64[0] != c.r || u64[0] != c.g || v64[0] != c.b {
			t.Errorf("%s: InverseRCT64(%d, %d, %d) = (%d, %d, %d), want (%d, %d, %d)",
				c.name, c.y0, c.y1, c.y2, y64[0], u64[0], v64[0], c.r, c.g, c.b)
		}
	}
}

// TestRCT32_SumsBeyond32Bits uses samples whose sums do not fit in an int32,
// which is what the 32 variants exist for.
//
// R = B = 2100000000, G = 900000000:
//
//	Y0 = floor((2100000000 + 1800000000 + 2100000000) / 4) = 6000000000 / 4 = 1500000000
//	Y1 = Y2 = 2100000000 - 900000000 = 1200000000
//
// and back:
//
//	G = 1500000000 - floor(2400000000 / 4) = 1500000000 - 600000000 = 900000000
//	R = B = 1200000000 + 900000000 = 2100000000
//
// 6000000000 and 2400000000 are both past 2^31 - 1 = 2147483647.
func TestRCT32_SumsBeyond32Bits(t *testing.T) {
	r, g, b := []int32{2100000000}, []int32{900000000}, []int32{2100000000}
	ForwardRCT32(r, g, b)
	if r[0] != 1500000000 || g[0] != 1200000000 || b[0] != 1200000000 {
		t.Errorf("ForwardRCT32(2100000000, 900000000, 2100000000) = (%d, %d, %d), want (1500000000, 1200000000, 1200000000)",
			r[0], g[0], b[0])
	}
	y, u, v := []int32{1500000000}, []int32{1200000000}, []int32{1200000000}
	InverseRCT32(y, u, v)
	if y[0] != 2100000000 || u[0] != 900000000 || v[0] != 2100000000 {
		t.Errorf("InverseRCT32(1500000000, 1200000000, 1200000000) = (%d, %d, %d), want (2100000000, 900000000, 2100000000)",
			y[0], u[0], v[0])
	}

	// The 64-bit form with chrominance differences past 32 bits, which is
	// what a binary32 component produces. R = 3000000000, G = -3000000000,
	// B = 1000000000:
	//   Y0 = floor((3000000000 - 6000000000 + 1000000000) / 4) = -500000000
	//   Y1 = 1000000000 + 3000000000 = 4000000000
	//   Y2 = 3000000000 + 3000000000 = 6000000000
	// and back: G = -500000000 - floor(10000000000 / 4) = -3000000000.
	r64, g64, b64 := []int64{3000000000}, []int64{-3000000000}, []int64{1000000000}
	ForwardRCT64(r64, g64, b64)
	if r64[0] != -500000000 || g64[0] != 4000000000 || b64[0] != 6000000000 {
		t.Errorf("ForwardRCT64(3000000000, -3000000000, 1000000000) = (%d, %d, %d), want (-500000000, 4000000000, 6000000000)",
			r64[0], g64[0], b64[0])
	}
	InverseRCT64(r64, g64, b64)
	if r64[0] != 3000000000 || g64[0] != -3000000000 || b64[0] != 1000000000 {
		t.Errorf("InverseRCT64(-500000000, 4000000000, 6000000000) = (%d, %d, %d), want (3000000000, -3000000000, 1000000000)",
			r64[0], g64[0], b64[0])
	}
}

// TestRCT_SliceElementsAreIndependent checks the loop itself: several samples
// in one call, each transformed on its own.
func TestRCT_SliceElementsAreIndependent(t *testing.T) {
	n := len(rctCases)
	y, u, v := make([]int32, n), make([]int32, n), make([]int32, n)
	for i, c := range rctCases {
		y[i], u[i], v[i] = int32(c.y0), int32(c.y1), int32(c.y2)
	}
	InverseRCT32(y, u, v)
	for i, c := range rctCases {
		if int64(y[i]) != c.r || int64(u[i]) != c.g || int64(v[i]) != c.b {
			t.Errorf("sample %d (%s): InverseRCT32 gives (%d, %d, %d), want (%d, %d, %d)",
				i, c.name, y[i], u[i], v[i], c.r, c.g, c.b)
		}
	}
}

// TestICT_AnnexG3 checks the irreversible transform against the
// matrices of G.3:
//
//	Y  =  0.299   R + 0.587   G + 0.114   B
//	Cb = -0.16875 R - 0.33126 G + 0.5     B
//	Cr =  0.5     R - 0.41869 G - 0.08131 B
//
//	R = Y               + 1.402   Cr
//	G = Y - 0.34413 Cb  - 0.71414 Cr
//	B = Y + 1.772   Cb
//
// The two matrices are each rounded to five decimals in the standard and are
// not exact inverses of one another, so the forward and inverse values are
// worked separately.
func TestICT_AnnexG3(t *testing.T) {
	near := func(got, want float64) bool { return math.Abs(got-want) <= 1e-9 }

	forward := []struct {
		name      string
		r, g, b   float64
		y, cb, cr float64
	}{
		// 76.245; -0.16875 * 255 = -43.03125; 127.5.
		{"red", 255, 0, 0, 76.245, -43.03125, 127.5},
		// 0.587 * 255 = 149.685; -0.33126 * 255 = -84.4713; -0.41869 * 255 = -106.76595.
		{"green", 0, 255, 0, 149.685, -84.4713, -106.76595},
		// 0.114 * 255 = 29.07; 127.5; -0.08131 * 255 = -20.73405.
		{"blue", 0, 0, 255, 29.07, 127.5, -20.73405},
		// The luma weights sum to 1; the Cb weights to -0.00001 and the Cr
		// weights to 0.
		{"grey", 100, 100, 100, 100, -0.001, 0},
		// 29.9 - 29.35 + 2.85 = 3.4; -16.875 + 16.563 + 12.5 = 12.188;
		// 50 + 20.9345 - 2.03275 = 68.90175.
		{"mixed signs", 100, -50, 25, 3.4, 12.188, 68.90175},
	}
	for _, c := range forward {
		r, g, b := []float64{c.r}, []float64{c.g}, []float64{c.b}
		ForwardICT(r, g, b)
		if !near(r[0], c.y) || !near(g[0], c.cb) || !near(b[0], c.cr) {
			t.Errorf("%s: ForwardICT(%v, %v, %v) = (%v, %v, %v), want (%v, %v, %v)",
				c.name, c.r, c.g, c.b, r[0], g[0], b[0], c.y, c.cb, c.cr)
		}
	}

	inverse := []struct {
		name      string
		y, cb, cr float64
		r, g, b   float64
	}{
		{"luma alone", 100, 0, 0, 100, 100, 100},
		// R = 1.402 * 100; G = -0.71414 * 100; B = 0.
		{"Cr alone", 0, 0, 100, 140.2, -71.414, 0},
		// R = 0; G = -0.34413 * 100; B = 1.772 * 100.
		{"Cb alone", 0, 100, 0, 0, -34.413, 177.2},
		// R = 100 - 28.04 = 71.96; G = 100 - 3.4413 + 14.2828 = 110.8415;
		// B = 100 + 17.72 = 117.72.
		{"mixed signs", 100, 10, -20, 71.96, 110.8415, 117.72},
	}
	for _, c := range inverse {
		y, cb, cr := []float64{c.y}, []float64{c.cb}, []float64{c.cr}
		InverseICT(y, cb, cr)
		if !near(y[0], c.r) || !near(cb[0], c.g) || !near(cr[0], c.b) {
			t.Errorf("%s: InverseICT(%v, %v, %v) = (%v, %v, %v), want (%v, %v, %v)",
				c.name, c.y, c.cb, c.cr, y[0], cb[0], cr[0], c.r, c.g, c.b)
		}
	}
}

// TestDCLevelShift_AnnexG1 checks the level shift of G.1: an unsigned
// component of B bits has 2^(B-1) subtracted before coding and added back
// after it.
func TestDCLevelShift_AnnexG1(t *testing.T) {
	cases := []struct {
		precision int
		sample    int32
		shifted   int32
	}{
		{8, 0, -128}, {8, 128, 0}, {8, 255, 127},
		{1, 0, -1}, {1, 1, 0},
		{12, 4095, 2047}, {12, 0, -2048},
		{16, 65535, 32767}, {16, 0, -32768},
	}
	for _, c := range cases {
		d := []int32{c.sample}
		DCLevelShiftForward(d, c.precision)
		if d[0] != c.shifted {
			t.Errorf("%d-bit sample %d shifts to %d, want %d", c.precision, c.sample, d[0], c.shifted)
		}
		d = []int32{c.shifted}
		DCLevelShiftInverse(d, c.precision)
		if d[0] != c.sample {
			t.Errorf("%d-bit coefficient %d shifts back to %d, want %d", c.precision, c.shifted, d[0], c.sample)
		}
	}
}

// TestLevelShiftSamples checks samples in the range, one past each end and
// far past them against G.1.2 and the clipping its note names.
func TestLevelShiftSamples(t *testing.T) {
	const top, bottom = math.MaxInt32, math.MinInt32
	for _, c := range []struct {
		precision int
		signed    bool
		in, want  []int32
	}{
		{8, false, []int32{-128, 0, 127, 128, -129, top, top - 127, top - 128, bottom}, []int32{0, 128, 255, 255, 0, 255, 255, 255, 0}},
		{8, true, []int32{-128, 0, 127, 128, -129, top, bottom}, []int32{-128, 0, 127, 127, -128, 127, -128}},
		{1, false, []int32{-1, 0, 1, -2, top, bottom}, []int32{0, 1, 1, 0, 1, 0}},
		{1, true, []int32{-1, 0, 1, -2}, []int32{-1, 0, 0, -1}},
		{31, false, []int32{-1 << 30, 0, 1<<30 - 1, 1 << 30, top, bottom}, []int32{0, 1 << 30, top, top, top, 0}},
		{31, true, []int32{1<<30 - 1, 1 << 30, -1 << 30, bottom}, []int32{1<<30 - 1, 1<<30 - 1, -1 << 30, -1 << 30}},
		{32, true, []int32{top, bottom}, []int32{top, bottom}},
		// The highest 31 bits of 32: v + 2^31 halved.
		{32, false, []int32{bottom, bottom + 2, 0, top}, []int32{0, 1, 1 << 30, top}},
	} {
		got := append([]int32{}, c.in...)
		LevelShiftSamples(got, c.precision, c.signed)
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%d bits, signed %v: %d gives %d, want %d", c.precision, c.signed, c.in[i], got[i], c.want[i])
			}
		}
	}
}
