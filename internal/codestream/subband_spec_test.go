package codestream

import (
	"math"
	"strconv"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/entropy"
)

// Subband geometry and quantization arithmetic, checked against ISO/IEC
// 15444-1 rather than against the functions themselves.
//
// The helpers in subband.go describe a tile-component whose origin is (0, 0):
// they take a width and a height, not coordinates. Every expectation below is
// therefore Equation B-14 or B-15 evaluated at tcx0 = tcy0 = 0, either worked
// by hand in a table or computed by specBandInterval, a direct transcription
// of B-15 that keeps the coordinates and shares no code with subband.go.
//
// What these tests cannot say is that the size-only form is right for a
// tile-component away from the origin. It is not: B-15 gives a 3-sample
// interval starting at coordinate 1 one lowpass and two highpass samples, and
// SubbandDims(3, ...) answers two and one. TestEquationB15DependsOnOrigin
// records that as a property of the standard; the consequence for a caller
// that passes an offset tile's size is tested where it bites, in internal/tcd.

// specCeilDiv returns ceil(a / b) for b > 0 and a of either sign. Go's integer
// division truncates toward zero, which is already the ceiling for a negative
// quotient, so only a positive remainder needs the increment.
func specCeilDiv(a, b int) int {
	q := a / b
	if a%b > 0 {
		q++
	}
	return q
}

// specBandInterval returns [tb0, tb1), the extent of a subband along one axis,
// from Equation B-15:
//
//	tb0 = ceil((tc0 - 2^(nb-1) * ob) / 2^nb)
//	tb1 = ceil((tc1 - 2^(nb-1) * ob) / 2^nb)
//
// tc0 and tc1 are the tile-component's coordinates on that axis, nb is the
// decomposition level of the subband and ob is 0 for the lowpass half and 1
// for the highpass half (Table B.1). nb = 0 is the undecomposed tile-component.
func specBandInterval(tc0, tc1, nb, ob int) (int, int) {
	if nb == 0 {
		return tc0, tc1
	}
	off := (1 << uint(nb-1)) * ob
	return specCeilDiv(tc0-off, 1<<uint(nb)), specCeilDiv(tc1-off, 1<<uint(nb))
}

// specBandSize is the size of a subband of a tile-component at the origin:
// (r, detail) names it the way subband.go does, and Table B.1 gives the
// orientation: HL is highpass horizontally, LH vertically, HH both.
func specBandSize(tcW, tcH, numRes, r, detail int) (int, int) {
	nl := numRes - 1
	if r == 0 {
		x0, x1 := specBandInterval(0, tcW, nl, 0)
		y0, y1 := specBandInterval(0, tcH, nl, 0)
		return x1 - x0, y1 - y0
	}
	nb := nl - r + 1
	xob, yob := 1, 0 // HL
	switch detail {
	case 1: // LH
		xob, yob = 0, 1
	case 2: // HH
		xob, yob = 1, 1
	}
	x0, x1 := specBandInterval(0, tcW, nb, xob)
	y0, y1 := specBandInterval(0, tcH, nb, yob)
	return x1 - x0, y1 - y0
}

// TestEquationB15DependsOnOrigin pins the reference itself to hand-worked
// values, including the offset case the size-only helpers cannot express.
func TestEquationB15DependsOnOrigin(t *testing.T) {
	cases := []struct {
		tc0, tc1, nb, ob int
		want0, want1     int
	}{
		// [0, 3), one level. Low: ceil(0/2)=0 .. ceil(3/2)=2, two samples
		// (coordinates 0 and 2). High: ceil(-1/2)=0 .. ceil(2/2)=1, one (1).
		{0, 3, 1, 0, 0, 2},
		{0, 3, 1, 1, 0, 1},
		// [1, 4), one level: the same three samples one place to the right.
		// Low: ceil(1/2)=1 .. ceil(4/2)=2, one sample (coordinate 2).
		// High: ceil(0/2)=0 .. ceil(3/2)=2, two samples (1 and 3).
		{1, 4, 1, 0, 1, 2},
		{1, 4, 1, 1, 0, 2},
		// [5, 18), the X extent of a 13-wide image at XOsiz = 5, two levels.
		// Low: ceil(5/4)=2 .. ceil(18/4)=5. High: ceil(3/4)=1 .. ceil(16/4)=4.
		{5, 18, 2, 0, 2, 5},
		{5, 18, 2, 1, 1, 4},
	}
	for _, c := range cases {
		g0, g1 := specBandInterval(c.tc0, c.tc1, c.nb, c.ob)
		if g0 != c.want0 || g1 != c.want1 {
			t.Errorf("B-15 [%d,%d) nb=%d ob=%d = [%d,%d), want [%d,%d)",
				c.tc0, c.tc1, c.nb, c.ob, g0, g1, c.want0, c.want1)
		}
	}
}

func TestResolutionDims_EquationB14(t *testing.T) {
	// trx1 = ceil(tcx1 / 2^(NL - r)), with trx0 = 0 at the origin.
	cases := []struct {
		name               string
		tcW, tcH, numRes   int
		r                  int
		wantW, wantH       int
		needs64BitIntegers bool
	}{
		// 17x9 at NL = 3: 17/8 = 2.125 -> 3, 9/8 = 1.125 -> 2; 17/4 = 4.25 -> 5,
		// 9/4 = 2.25 -> 3; 17/2 = 8.5 -> 9, 9/2 = 4.5 -> 5.
		{"17x9 r0", 17, 9, 4, 0, 3, 2, false},
		{"17x9 r1", 17, 9, 4, 1, 5, 3, false},
		{"17x9 r2", 17, 9, 4, 2, 9, 5, false},
		{"17x9 r3", 17, 9, 4, 3, 17, 9, false},
		// A single sample stays a single sample however often it is halved.
		{"1x1 r0 of 6", 1, 1, 6, 0, 1, 1, false},
		{"1x1 r3 of 6", 1, 1, 6, 3, 1, 1, false},
		{"1x1 r5 of 6", 1, 1, 6, 5, 1, 1, false},
		// 5x3 at NL = 3, the deepest decomposition that still changes it:
		// 5/8 -> 1, 3/8 -> 1; 5/4 -> 2, 3/4 -> 1; 5/2 -> 3, 3/2 -> 2.
		{"5x3 r0", 5, 3, 4, 0, 1, 1, false},
		{"5x3 r1", 5, 3, 4, 1, 2, 1, false},
		{"5x3 r2", 5, 3, 4, 2, 3, 2, false},
		{"5x3 r3", 5, 3, 4, 3, 5, 3, false},
		// A power of two divides exactly: 1024 / 2^10 = 1.
		{"1024x1 r0 of 11", 1024, 1, 11, 0, 1, 1, false},
		{"1024x1 r1 of 11", 1024, 1, 11, 1, 2, 1, false},
		// NL = 32, the most Table A.15 allows. 65535 / 2^32 -> 1;
		// 65535 / 2^16 = 0.99998 -> 1; 65535 / 2^15 = 1.99997 -> 2.
		{"65535x7 r0 of 33", 65535, 7, 33, 0, 1, 1, true},
		{"65535x7 r16 of 33", 65535, 7, 33, 16, 1, 1, false},
		{"65535x7 r17 of 33", 65535, 7, 33, 17, 2, 1, false},
		{"65535x7 r32 of 33", 65535, 7, 33, 32, 65535, 7, false},
		// A scale of 2^69 is not representable; ceil(1000 / 2^69) is still 1.
		{"1000x1 r0 of 70", 1000, 1, 70, 0, 1, 1, true},
	}
	for _, c := range cases {
		if c.needs64BitIntegers && strconv.IntSize < 64 {
			continue
		}
		w, h := ResolutionDims(c.tcW, c.tcH, c.numRes, c.r)
		if w != c.wantW || h != c.wantH {
			t.Errorf("%s: ResolutionDims = %dx%d, want %dx%d", c.name, w, h, c.wantW, c.wantH)
		}
	}
}

func TestSubbandDims_EquationB15(t *testing.T) {
	// One split of a resW x resH resolution at the origin (nb = 1):
	// lowpass ceil(n/2), highpass ceil((n-1)/2) = floor(n/2).
	cases := []struct {
		resW, resH         int
		hlW, hlH, lhW, lhH int
		hhW, hhH           int
		why                string
	}{
		{5, 3, 2, 2, 3, 1, 2, 1, "5 -> 3 low + 2 high; 3 -> 2 low + 1 high"},
		{9, 5, 4, 3, 5, 2, 4, 2, "9 -> 5 + 4; 5 -> 3 + 2"},
		{4, 4, 2, 2, 2, 2, 2, 2, "even sizes split evenly"},
		{1, 1, 0, 1, 1, 0, 0, 0, "1 -> 1 low + 0 high on both axes"},
		{2, 1, 1, 1, 1, 0, 1, 0, "2 -> 1 + 1; 1 -> 1 + 0"},
		{1, 6, 0, 3, 1, 3, 0, 3, "1 -> 1 + 0; 6 -> 3 + 3"},
	}
	for _, c := range cases {
		if w, h := SubbandDims(c.resW, c.resH, DetailHL); w != c.hlW || h != c.hlH {
			t.Errorf("%dx%d HL = %dx%d, want %dx%d (%s)", c.resW, c.resH, w, h, c.hlW, c.hlH, c.why)
		}
		if w, h := SubbandDims(c.resW, c.resH, DetailLH); w != c.lhW || h != c.lhH {
			t.Errorf("%dx%d LH = %dx%d, want %dx%d (%s)", c.resW, c.resH, w, h, c.lhW, c.lhH, c.why)
		}
		if w, h := SubbandDims(c.resW, c.resH, DetailHH); w != c.hhW || h != c.hhH {
			t.Errorf("%dx%d HH = %dx%d, want %dx%d (%s)", c.resW, c.resH, w, h, c.hhW, c.hhH, c.why)
		}
	}
}

// subband17x9 is every subband of a 17x9 tile-component at NL = 3, worked by
// hand from B-14 and B-15 at the origin.
//
// Resolutions (B-14): r0 3x2, r1 5x3, r2 9x5, r3 17x9.
//
// Sizes (B-15, nb = NL - r + 1):
//
//	r1, nb 3: HL ceil((17-4)/8)=2 x ceil(9/8)=2; LH ceil(17/8)=3 x ceil((9-4)/8)=1; HH 2x1
//	r2, nb 2: HL ceil((17-2)/4)=4 x ceil(9/4)=3; LH ceil(17/4)=5 x ceil((9-2)/4)=2; HH 4x2
//	r3, nb 1: HL ceil((17-1)/2)=8 x ceil(9/2)=5; LH ceil(17/2)=9 x ceil((9-1)/2)=4; HH 8x4
//
// Offsets: in the Mallat layout the lowpass quadrant of each split sits in the
// top-left corner, so the detail bands of resolution r start where resolution
// r-1 ends: HL to its right, LH below it, HH diagonally.
//
// The sizes sum to 6 + (4+3+2) + (12+10+8) + (40+36+32) = 153 = 17 * 9.
var subband17x9 = []SubbandRect{
	{Index: 0, Res: 0, Detail: 0, X0: 0, Y0: 0, W: 3, H: 2},
	{Index: 1, Res: 1, Detail: DetailHL, X0: 3, Y0: 0, W: 2, H: 2},
	{Index: 2, Res: 1, Detail: DetailLH, X0: 0, Y0: 2, W: 3, H: 1},
	{Index: 3, Res: 1, Detail: DetailHH, X0: 3, Y0: 2, W: 2, H: 1},
	{Index: 4, Res: 2, Detail: DetailHL, X0: 5, Y0: 0, W: 4, H: 3},
	{Index: 5, Res: 2, Detail: DetailLH, X0: 0, Y0: 3, W: 5, H: 2},
	{Index: 6, Res: 2, Detail: DetailHH, X0: 5, Y0: 3, W: 4, H: 2},
	{Index: 7, Res: 3, Detail: DetailHL, X0: 9, Y0: 0, W: 8, H: 5},
	{Index: 8, Res: 3, Detail: DetailLH, X0: 0, Y0: 5, W: 9, H: 4},
	{Index: 9, Res: 3, Detail: DetailHH, X0: 9, Y0: 5, W: 8, H: 4},
}

func TestBandDims_HandWorked17x9(t *testing.T) {
	for _, want := range subband17x9 {
		w, h := BandDims(17, 9, 4, want.Res, want.Detail)
		if w != want.W || h != want.H {
			t.Errorf("BandDims(17, 9, 4, r=%d, band=%d) = %dx%d, want %dx%d",
				want.Res, want.Detail, w, h, want.W, want.H)
		}
	}
	// Resolution 0 has one band, LL, whatever detail index is passed.
	for band := 0; band < 3; band++ {
		if w, h := BandDims(17, 9, 4, 0, band); w != 3 || h != 2 {
			t.Errorf("BandDims(17, 9, 4, r=0, band=%d) = %dx%d, want the 3x2 LL band", band, w, h)
		}
	}
}

func TestSubbandOffset_HandWorked17x9(t *testing.T) {
	bandType := map[int]int{DetailHL: BandHL, DetailLH: BandLH, DetailHH: BandHH}
	for _, want := range subband17x9 {
		bt := BandLL
		if want.Res > 0 {
			bt = bandType[want.Detail]
		}
		x, y := SubbandOffset(17, 9, 4, want.Res, bt)
		if x != want.X0 || y != want.Y0 {
			t.Errorf("SubbandOffset(17, 9, 4, res=%d, type=%d) = (%d,%d), want (%d,%d)",
				want.Res, bt, x, y, want.X0, want.Y0)
		}
	}
	// The lowpass quadrant of any split is the next resolution down, which
	// starts at the array origin; so does everything at resolution 0.
	for _, c := range [][2]int{{0, BandHL}, {0, BandLH}, {0, BandHH}, {2, BandLL}, {3, BandLL}} {
		if x, y := SubbandOffset(17, 9, 4, c[0], c[1]); x != 0 || y != 0 {
			t.Errorf("SubbandOffset(17, 9, 4, res=%d, type=%d) = (%d,%d), want (0,0)", c[0], c[1], x, y)
		}
	}
}

func TestBandTypeOf(t *testing.T) {
	// Resolution 0 holds LL alone. Above it the three bands come in the order
	// HL, LH, HH (ISO/IEC 15444-1 B.5, and the order A.6.4 lists step sizes
	// in). The codes are the ones the block coder takes, which is why they
	// are also compared against internal/entropy's own constants.
	cases := []struct{ res, detail, want int }{
		{0, 0, 0}, {0, 1, 0}, {0, 2, 0},
		{1, 0, 1}, {1, 1, 2}, {1, 2, 3},
		{5, 0, 1}, {5, 1, 2}, {5, 2, 3},
	}
	for _, c := range cases {
		if got := BandTypeOf(c.res, c.detail); got != c.want {
			t.Errorf("BandTypeOf(%d, %d) = %d, want %d", c.res, c.detail, got, c.want)
		}
	}
	if BandTypeOf(0, 0) != entropy.BandLL || BandTypeOf(1, DetailHL) != entropy.BandHL ||
		BandTypeOf(1, DetailLH) != entropy.BandLH || BandTypeOf(1, DetailHH) != entropy.BandHH {
		t.Errorf("band type codes disagree with internal/entropy: got %d %d %d %d, entropy has %d %d %d %d",
			BandTypeOf(0, 0), BandTypeOf(1, DetailHL), BandTypeOf(1, DetailLH), BandTypeOf(1, DetailHH),
			entropy.BandLL, entropy.BandHL, entropy.BandLH, entropy.BandHH)
	}
}

func TestBandIndex_StepSizeOrder(t *testing.T) {
	// A.6.4: SPqcd holds one entry per subband in the order
	// LL, then HL, LH, HH of each resolution from the coarsest to the finest.
	// NL = 2 has 3*2+1 = 7 of them; NL = 32 has 97, the last at index 96.
	cases := []struct{ res, detail, want int }{
		{0, 0, 0},
		{1, DetailHL, 1}, {1, DetailLH, 2}, {1, DetailHH, 3},
		{2, DetailHL, 4}, {2, DetailLH, 5}, {2, DetailHH, 6},
		{32, DetailHL, 94}, {32, DetailLH, 95}, {32, DetailHH, 96},
	}
	for _, c := range cases {
		if got := BandIndex(c.res, c.detail); got != c.want {
			t.Errorf("BandIndex(%d, %d) = %d, want %d", c.res, c.detail, got, c.want)
		}
	}
}

func collectSubbands(w, h, numRes int) []SubbandRect {
	var got []SubbandRect
	ForEachSubband(w, h, numRes, func(sb SubbandRect) { got = append(got, sb) })
	return got
}

func TestForEachSubband_HandWorked(t *testing.T) {
	cases := []struct {
		name         string
		w, h, numRes int
		want         []SubbandRect
	}{
		{"17x9 NL=3", 17, 9, 4, subband17x9},
		// No decomposition: the tile-component is its own LL band.
		{"7x4 NL=0", 7, 4, 1, []SubbandRect{{Index: 0, W: 7, H: 4}}},
		// A single sample decomposed twice. Every split of one sample at an
		// even coordinate yields one lowpass sample and no highpass, so all
		// six detail bands are empty; they are still listed, at the offsets
		// one lowpass sample puts them.
		{"1x1 NL=2", 1, 1, 3, []SubbandRect{
			{Index: 0, Res: 0, Detail: 0, X0: 0, Y0: 0, W: 1, H: 1},
			{Index: 1, Res: 1, Detail: DetailHL, X0: 1, Y0: 0, W: 0, H: 1},
			{Index: 2, Res: 1, Detail: DetailLH, X0: 0, Y0: 1, W: 1, H: 0},
			{Index: 3, Res: 1, Detail: DetailHH, X0: 1, Y0: 1, W: 0, H: 0},
			{Index: 4, Res: 2, Detail: DetailHL, X0: 1, Y0: 0, W: 0, H: 1},
			{Index: 5, Res: 2, Detail: DetailLH, X0: 0, Y0: 1, W: 1, H: 0},
			{Index: 6, Res: 2, Detail: DetailHH, X0: 1, Y0: 1, W: 0, H: 0},
		}},
		// 5x3 at NL = 3. Resolutions 1x1, 2x1, 3x2, 5x3.
		// r1 splits 2x1: HL 1x1 at (1,0); LH 1x0; HH 1x0.
		// r2 splits 3x2: HL 1x1 at (2,0); LH 2x1 at (0,1); HH 1x1 at (2,1).
		// r3 splits 5x3: HL 2x2 at (3,0); LH 3x1 at (0,2); HH 2x1 at (3,2).
		{"5x3 NL=3", 5, 3, 4, []SubbandRect{
			{Index: 0, Res: 0, Detail: 0, X0: 0, Y0: 0, W: 1, H: 1},
			{Index: 1, Res: 1, Detail: DetailHL, X0: 1, Y0: 0, W: 1, H: 1},
			{Index: 2, Res: 1, Detail: DetailLH, X0: 0, Y0: 1, W: 1, H: 0},
			{Index: 3, Res: 1, Detail: DetailHH, X0: 1, Y0: 1, W: 1, H: 0},
			{Index: 4, Res: 2, Detail: DetailHL, X0: 2, Y0: 0, W: 1, H: 1},
			{Index: 5, Res: 2, Detail: DetailLH, X0: 0, Y0: 1, W: 2, H: 1},
			{Index: 6, Res: 2, Detail: DetailHH, X0: 2, Y0: 1, W: 1, H: 1},
			{Index: 7, Res: 3, Detail: DetailHL, X0: 3, Y0: 0, W: 2, H: 2},
			{Index: 8, Res: 3, Detail: DetailLH, X0: 0, Y0: 2, W: 3, H: 1},
			{Index: 9, Res: 3, Detail: DetailHH, X0: 3, Y0: 2, W: 2, H: 1},
		}},
	}
	for _, c := range cases {
		got := collectSubbands(c.w, c.h, c.numRes)
		if len(got) != len(c.want) {
			t.Errorf("%s: %d subbands, want %d", c.name, len(got), len(c.want))
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: subband %d = %+v, want %+v", c.name, i, got[i], c.want[i])
			}
		}
	}
}

// TestSubbandsMatchEquationB15AndTileTheArray sweeps every size up to 24x24 at
// up to six decomposition levels. Each subband must have the size B-15 gives
// it, the list must be in step-size order, and the rectangles must cover the
// coefficient array exactly once: a subband that is one column too wide, or
// placed one row out, either overlaps a neighbour or leaves a gap.
func TestSubbandsMatchEquationB15AndTileTheArray(t *testing.T) {
	for numRes := 1; numRes <= 7; numRes++ {
		for w := 1; w <= 24; w++ {
			for h := 1; h <= 24; h++ {
				got := collectSubbands(w, h, numRes)
				if want := 3*(numRes-1) + 1; len(got) != want {
					t.Fatalf("%dx%d numRes=%d: %d subbands, want 3*NL+1 = %d", w, h, numRes, len(got), want)
				}
				painted := make([]int, w*h)
				for i, sb := range got {
					wantRes, wantDetail := 0, 0
					if i > 0 {
						wantRes, wantDetail = 1+(i-1)/3, (i-1)%3
					}
					if sb.Index != i || sb.Res != wantRes || sb.Detail != wantDetail {
						t.Fatalf("%dx%d numRes=%d: entry %d is index %d res %d detail %d, want index %d res %d detail %d",
							w, h, numRes, i, sb.Index, sb.Res, sb.Detail, i, wantRes, wantDetail)
					}
					sw, sh := specBandSize(w, h, numRes, sb.Res, sb.Detail)
					if sb.W != sw || sb.H != sh {
						t.Fatalf("%dx%d numRes=%d res %d detail %d: %dx%d, B-15 gives %dx%d",
							w, h, numRes, sb.Res, sb.Detail, sb.W, sb.H, sw, sh)
					}
					if bw, bh := BandDims(w, h, numRes, sb.Res, sb.Detail); bw != sw || bh != sh {
						t.Fatalf("%dx%d numRes=%d res %d detail %d: BandDims %dx%d, B-15 gives %dx%d",
							w, h, numRes, sb.Res, sb.Detail, bw, bh, sw, sh)
					}
					for y := sb.Y0; y < sb.Y0+sb.H; y++ {
						for x := sb.X0; x < sb.X0+sb.W; x++ {
							if x < 0 || x >= w || y < 0 || y >= h {
								t.Fatalf("%dx%d numRes=%d: subband %+v reaches (%d,%d), outside the array", w, h, numRes, sb, x, y)
							}
							painted[y*w+x]++
						}
					}
				}
				for i, n := range painted {
					if n != 1 {
						t.Fatalf("%dx%d numRes=%d: sample (%d,%d) is covered by %d subbands, want exactly 1",
							w, h, numRes, i%w, i/w, n)
					}
				}
				// B-14 for every resolution, and the nb = 1 split of each.
				for r := 0; r < numRes; r++ {
					_, wx := specBandInterval(0, w, numRes-1-r, 0)
					_, wy := specBandInterval(0, h, numRes-1-r, 0)
					rw, rh := ResolutionDims(w, h, numRes, r)
					if rw != wx || rh != wy {
						t.Fatalf("ResolutionDims(%d, %d, %d, %d) = %dx%d, B-14 gives %dx%d", w, h, numRes, r, rw, rh, wx, wy)
					}
				}
			}
		}
	}
}

func TestBandGainLog2_TableE1(t *testing.T) {
	// Table E.1: subband gain 1 for LL, 2 for HL and LH, 4 for HH; this
	// function returns log2 of it.
	cases := []struct{ res, detail, want int }{
		{0, 0, 0},
		{1, DetailHL, 1}, {1, DetailLH, 1}, {1, DetailHH, 2},
		{4, DetailHL, 1}, {4, DetailLH, 1}, {4, DetailHH, 2},
	}
	for _, c := range cases {
		if got := BandGainLog2(c.res, c.detail); got != c.want {
			t.Errorf("BandGainLog2(%d, %d) = %d, want %d", c.res, c.detail, got, c.want)
		}
	}
}

// specDelta is Equation E-3, Delta_b = 2^(R_b - eps_b) * (1 + mu_b / 2^11),
// written with math.Pow so that it shares nothing with StepSize.Delta.
func specDelta(rb, eps, mu int) float64 {
	return math.Pow(2, float64(rb-eps)) * (1 + float64(mu)/2048)
}

func TestStepSizeDelta_EquationE3(t *testing.T) {
	cases := []struct {
		rb       int
		exponent uint8
		mantissa uint16
		want     float64
	}{
		{9, 9, 0, 1},                       // 2^0 * 1
		{10, 8, 1024, 6},                   // 2^2 * (1 + 1024/2048) = 4 * 1.5
		{8, 10, 2047, 0.4998779296875},     // 2^-2 * (1 + 2047/2048) = 0.25 * 1.99951171875
		{8, 0, 0, 256},                     // 2^8 * 1
		{8, 31, 0, 1.1920928955078125e-07}, // 2^-23
		{13, 13, 1, 1.00048828125},         // 1 + 1/2048
		{10, 11, 1874, 0.957519531250},     // 2^-1 * (1 + 1874/2048) = 0.5 * 1.9150390625
		{16, 17, 1926, 0.97021484375},      // 2^-1 * (1 + 1926/2048) = 0.5 * 1.9404296875
	}
	for _, c := range cases {
		s := StepSize{Exponent: c.exponent, Mantissa: c.mantissa}
		if got := s.Delta(c.rb); got != c.want {
			t.Errorf("StepSize{eps=%d, mu=%d}.Delta(%d) = %v, want %v", c.exponent, c.mantissa, c.rb, got, c.want)
		}
	}
}

func TestPackStepSize_EquationE3(t *testing.T) {
	cases := []struct {
		name     string
		delta    float64
		rb       int
		wantExp  uint8
		wantMant uint16
		wantOK   bool
	}{
		// 1 = 2^(9-9) * 1.
		{"one", 1, 9, 9, 0, true},
		// 6 = 2^2 * 1.5, so eps = 10 - 2 and mu = 0.5 * 2048.
		{"six", 6, 10, 8, 1024, true},
		// 0.3 = 2^-2 * 1.2, so eps = 8 + 2 and mu = floor(0.2 * 2048) =
		// floor(409.6) = 409. Rounding to nearest would give 410 and a packed
		// step of 0.25 * (1 + 410/2048) = 0.30005, larger than the request.
		{"rounds the mantissa down", 0.3, 8, 10, 409, true},
		// The largest mantissa: 0.25 * (1 + 2047/2048).
		{"mantissa 2047", 0.4998779296875, 8, 10, 2047, true},
		// eps is a five-bit field. 2^-23 at R_b = 8 is eps = 31, the last
		// value it can hold; 2^-24 would need 32.
		{"smallest exponent that fits", 1.1920928955078125e-07, 8, 31, 0, true},
		{"too small saturates", 5.9604644775390625e-08, 8, 31, 0, false},
		// 128 = 2^(8-1). The documented contract keeps eps >= 1, so 256, which
		// is 2^(8-0), saturates at the largest step below it.
		{"largest exponent kept", 128, 8, 1, 0, true},
		{"largest step kept", 255.9375, 8, 1, 2047, true},
		{"too large saturates", 256, 8, 1, 2047, false},
		// Not a step size at all.
		{"zero", 0, 8, 31, 0, false},
		{"negative", -1, 8, 31, 0, false},
		{"NaN", math.NaN(), 8, 31, 0, false},
		{"+Inf", math.Inf(1), 8, 31, 0, false},
	}
	for _, c := range cases {
		got, ok := PackStepSize(c.delta, c.rb)
		if got.Exponent != c.wantExp || got.Mantissa != c.wantMant || ok != c.wantOK {
			t.Errorf("%s: PackStepSize(%v, %d) = (eps=%d, mu=%d, %v), want (eps=%d, mu=%d, %v)",
				c.name, c.delta, c.rb, got.Exponent, got.Mantissa, ok, c.wantExp, c.wantMant, c.wantOK)
		}
	}
}

// TestPackStepSizeIsTheLargestStepNotAboveTheRequest checks the defining
// property over a sweep rather than a handful of values: among the step sizes
// E-3 can express, the one returned is the largest that does not exceed the
// request. The next one up is mu+1, or eps-1 with mu = 0 when mu is already
// 2047.
func TestPackStepSizeIsTheLargestStepNotAboveTheRequest(t *testing.T) {
	for _, rb := range []int{8, 9, 10, 13, 18} {
		delta := 1.0 / 4096
		for i := 0; i < 400; i++ {
			delta *= 1.0437 // an irrational-looking ratio so mantissas vary
			got, ok := PackStepSize(delta, rb)
			eps, mu := int(got.Exponent), int(got.Mantissa)
			if !ok {
				// Out of range: the request is beyond what eps in [1, 31] can express.
				if delta >= specDelta(rb, 31, 0) && delta < specDelta(rb, 0, 0) {
					t.Fatalf("PackStepSize(%v, %d) reported out of range for an expressible step", delta, rb)
				}
				continue
			}
			if eps < 1 || eps > 31 || mu < 0 || mu > 2047 {
				t.Fatalf("PackStepSize(%v, %d) = (eps=%d, mu=%d), outside the 5-bit and 11-bit fields", delta, rb, eps, mu)
			}
			packed := specDelta(rb, eps, mu)
			next := specDelta(rb, eps, mu+1)
			if mu == 2047 {
				next = specDelta(rb, eps-1, 0)
			}
			if !(packed <= delta && delta < next) {
				t.Fatalf("PackStepSize(%v, %d) = (eps=%d, mu=%d): E-3 gives %v, next step up %v; want %v <= request < %v",
					delta, rb, eps, mu, packed, next, packed, next)
			}
		}
	}
}
