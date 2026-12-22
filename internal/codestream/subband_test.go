package codestream

import "testing"

// collectSubbandsAt returns the rectangles ForEachSubbandAt reports, in order.
func collectSubbandsAt(x0, y0, x1, y1, numRes int) []SubbandRect {
	var out []SubbandRect
	ForEachSubbandAt(x0, y0, x1, y1, numRes, func(sb SubbandRect) {
		out = append(out, sb)
	})
	return out
}

// TestForEachSubbandAtMatchesEquationB15 checks the origin-aware subband walk
// against values worked by hand from ISO/IEC 15444-1 Equation B-15,
//
//	tbx0 = ceil((tcx0 − 2^(nb−1)·xob) / 2^nb)        and likewise tbx1, tby0, tby1
//
// where nb is the decomposition level of the band, xob is 1 for HL and HH and
// yob is 1 for LH and HH. Nothing here is derived from this package's own
// arithmetic: each expected rectangle has its working beside it.
//
// The array offsets follow from the sizes. The wavelet leaves the lowpass
// quadrant of each level in the top-left corner, so HL starts lowW across, LH
// starts lowH down, and HH starts at both.
func TestForEachSubbandAtMatchesEquationB15(t *testing.T) {
	cases := []struct {
		name           string
		x0, y0, x1, y1 int
		numRes         int
		want           []SubbandRect
	}{
		{
			// One level, both origins odd. nb = 1 for all four bands.
			//
			//	x, lowpass  (xob=0): ceil(5/2)=3 .. ceil(10/2)=5          -> 2
			//	x, highpass (xob=1): ceil((5-1)/2)=2 .. ceil((10-1)/2)=5  -> 3
			//	y, lowpass  (yob=0): ceil(3/2)=2 .. ceil(8/2)=4           -> 2
			//	y, highpass (yob=1): ceil((3-1)/2)=1 .. ceil((8-1)/2)=4   -> 3
			//
			// The same 5x5 samples at the origin split 3+2 each way, so every
			// band here is a different size from its origin-zero counterpart.
			name: "5x5 at (5,3), one level",
			x0:   5, y0: 3, x1: 10, y1: 8, numRes: 2,
			want: []SubbandRect{
				{Index: 0, Res: 0, W: 2, H: 2},
				{Index: 1, Res: 1, Detail: DetailHL, X0: 2, Y0: 0, W: 3, H: 2},
				{Index: 2, Res: 1, Detail: DetailLH, X0: 0, Y0: 2, W: 2, H: 3},
				{Index: 3, Res: 1, Detail: DetailHH, X0: 2, Y0: 2, W: 3, H: 3},
			},
		},
		{
			// The same samples at the origin, for contrast:
			//
			//	lowpass:  ceil(0/2)=0 .. ceil(5/2)=3         -> 3
			//	highpass: ceil(-1/2)=0 .. ceil((5-1)/2)=2    -> 2
			name: "5x5 at the origin, one level",
			x0:   0, y0: 0, x1: 5, y1: 5, numRes: 2,
			want: []SubbandRect{
				{Index: 0, Res: 0, W: 3, H: 3},
				{Index: 1, Res: 1, Detail: DetailHL, X0: 3, Y0: 0, W: 2, H: 3},
				{Index: 2, Res: 1, Detail: DetailLH, X0: 0, Y0: 3, W: 3, H: 2},
				{Index: 3, Res: 1, Detail: DetailHH, X0: 3, Y0: 3, W: 2, H: 2},
			},
		},
		{
			// A tile whose origin is even until it has been halved three
			// times: x in [40, 80), the second column of 40-wide tiles, with
			// y in [0, 40). Three levels are indistinguishable from the
			// origin-zero split; the fourth is not.
			//
			// x, by level nb (lowpass xob=0, highpass xob=1):
			//
			//	nb=1: low  ceil(40/2)=20 .. ceil(80/2)=40          -> 20
			//	      high ceil(39/2)=20 .. ceil(79/2)=40          -> 20
			//	nb=2: low  ceil(40/4)=10 .. ceil(80/4)=20          -> 10
			//	      high ceil(38/4)=10 .. ceil(78/4)=20          -> 10
			//	nb=3: low  ceil(40/8)=5  .. ceil(80/8)=10          -> 5
			//	      high ceil(36/8)=5  .. ceil(76/8)=10          -> 5
			//	nb=4: low  ceil(40/16)=3 .. ceil(80/16)=5          -> 2
			//	      high ceil(32/16)=2 .. ceil(72/16)=5          -> 3
			//
			// y in [0, 40) is the origin-zero split: 20+20, 10+10, 5+5, then
			// 5 samples as 3 lowpass + 2 highpass.
			//
			// So at nb=4 the lowpass is 2 wide where the size-only rule says
			// 3, and HL is 3 wide where it says 2.
			name: "40x40 at (40,0), four levels",
			x0:   40, y0: 0, x1: 80, y1: 40, numRes: 5,
			want: []SubbandRect{
				{Index: 0, Res: 0, W: 2, H: 3},
				{Index: 1, Res: 1, Detail: DetailHL, X0: 2, Y0: 0, W: 3, H: 3},
				{Index: 2, Res: 1, Detail: DetailLH, X0: 0, Y0: 3, W: 2, H: 2},
				{Index: 3, Res: 1, Detail: DetailHH, X0: 2, Y0: 3, W: 3, H: 2},
				{Index: 4, Res: 2, Detail: DetailHL, X0: 5, Y0: 0, W: 5, H: 5},
				{Index: 5, Res: 2, Detail: DetailLH, X0: 0, Y0: 5, W: 5, H: 5},
				{Index: 6, Res: 2, Detail: DetailHH, X0: 5, Y0: 5, W: 5, H: 5},
				{Index: 7, Res: 3, Detail: DetailHL, X0: 10, Y0: 0, W: 10, H: 10},
				{Index: 8, Res: 3, Detail: DetailLH, X0: 0, Y0: 10, W: 10, H: 10},
				{Index: 9, Res: 3, Detail: DetailHH, X0: 10, Y0: 10, W: 10, H: 10},
				{Index: 10, Res: 4, Detail: DetailHL, X0: 20, Y0: 0, W: 20, H: 20},
				{Index: 11, Res: 4, Detail: DetailLH, X0: 0, Y0: 20, W: 20, H: 20},
				{Index: 12, Res: 4, Detail: DetailHH, X0: 20, Y0: 20, W: 20, H: 20},
			},
		},
		{
			// One sample wide at an odd coordinate: the sample is a highpass
			// one, so the lowpass bands are empty and HL and HH are not.
			//
			//	x, lowpass:  ceil(3/2)=2 .. ceil(4/2)=2          -> 0
			//	x, highpass: ceil(2/2)=1 .. ceil(3/2)=2          -> 1
			//	y in [0, 4): low 0..2 -> 2, high 0..2 -> 2
			name: "1x4 at (3,0), one level",
			x0:   3, y0: 0, x1: 4, y1: 4, numRes: 2,
			want: []SubbandRect{
				{Index: 0, Res: 0, W: 0, H: 2},
				{Index: 1, Res: 1, Detail: DetailHL, X0: 0, Y0: 0, W: 1, H: 2},
				{Index: 2, Res: 1, Detail: DetailLH, X0: 0, Y0: 2, W: 0, H: 2},
				{Index: 3, Res: 1, Detail: DetailHH, X0: 0, Y0: 2, W: 1, H: 2},
			},
		},
		{
			// One sample wide at an even coordinate: a lowpass sample, so it
			// is the highpass bands that are empty.
			//
			//	x, lowpass:  ceil(4/2)=2 .. ceil(5/2)=3          -> 1
			//	x, highpass: ceil(3/2)=2 .. ceil(4/2)=2          -> 0
			name: "1x4 at (4,0), one level",
			x0:   4, y0: 0, x1: 5, y1: 4, numRes: 2,
			want: []SubbandRect{
				{Index: 0, Res: 0, W: 1, H: 2},
				{Index: 1, Res: 1, Detail: DetailHL, X0: 1, Y0: 0, W: 0, H: 2},
				{Index: 2, Res: 1, Detail: DetailLH, X0: 0, Y0: 2, W: 1, H: 2},
				{Index: 3, Res: 1, Detail: DetailHH, X0: 1, Y0: 2, W: 0, H: 2},
			},
		},
		{
			// One sample wide, two levels, at x = 6: even now, odd once
			// halved. Level 1 keeps it as lowpass; level 2 makes it highpass.
			//
			//	nb=1: low  ceil(6/2)=3 .. ceil(7/2)=4            -> 1
			//	      high ceil(5/2)=3 .. ceil(6/2)=3            -> 0
			//	nb=2: low  ceil(6/4)=2 .. ceil(7/4)=2            -> 0
			//	      high ceil(4/4)=1 .. ceil(5/4)=2            -> 1
			//	y in [0, 8): 4+4 at nb=1, 2+2 at nb=2
			name: "1x8 at (6,0), two levels",
			x0:   6, y0: 0, x1: 7, y1: 8, numRes: 3,
			want: []SubbandRect{
				{Index: 0, Res: 0, W: 0, H: 2},
				{Index: 1, Res: 1, Detail: DetailHL, X0: 0, Y0: 0, W: 1, H: 2},
				{Index: 2, Res: 1, Detail: DetailLH, X0: 0, Y0: 2, W: 0, H: 2},
				{Index: 3, Res: 1, Detail: DetailHH, X0: 0, Y0: 2, W: 1, H: 2},
				{Index: 4, Res: 2, Detail: DetailHL, X0: 1, Y0: 0, W: 0, H: 4},
				{Index: 5, Res: 2, Detail: DetailLH, X0: 0, Y0: 4, W: 1, H: 4},
				{Index: 6, Res: 2, Detail: DetailHH, X0: 1, Y0: 4, W: 0, H: 4},
			},
		},
		{
			// No decomposition: the tile-component is its own LL band,
			// wherever it sits.
			name: "7x3 at (9,5), no levels",
			x0:   9, y0: 5, x1: 16, y1: 8, numRes: 1,
			want: []SubbandRect{{Index: 0, Res: 0, W: 7, H: 3}},
		},
	}
	for _, c := range cases {
		got := collectSubbandsAt(c.x0, c.y0, c.x1, c.y1, c.numRes)
		if len(got) != len(c.want) {
			t.Errorf("%s: %d subbands, want %d", c.name, len(got), len(c.want))
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: subband %d is %+v, want %+v", c.name, i, got[i], c.want[i])
			}
		}
	}
}

// TestForEachSubbandAtMatchesSpecBandInterval sweeps origins, sizes and depths
// and holds every rectangle to specBandInterval, the transcription of Equation
// B-15 in subband_spec_test.go that keeps the coordinates and shares no code
// with subband.go. The hand-worked cases above say the walk is right where
// someone did the arithmetic; this says it is right everywhere between.
//
// The array offsets are checked the same way: a band that is highpass along an
// axis starts after the lowpass samples of its own level on that axis.
func TestForEachSubbandAtMatchesSpecBandInterval(t *testing.T) {
	for numRes := 1; numRes <= 6; numRes++ {
		nl := numRes - 1
		for x0 := 0; x0 <= 21; x0++ {
			for _, y0 := range []int{0, 1, 5, 12} {
				for w := 1; w <= 17; w++ {
					for _, h := range []int{1, 2, 7, 16} {
						ForEachSubbandAt(x0, y0, x0+w, y0+h, numRes, func(sb SubbandRect) {
							nb, xob, yob := nl, 0, 0
							if sb.Res > 0 {
								nb = nl - sb.Res + 1
								switch sb.Detail {
								case DetailHL:
									xob = 1
								case DetailLH:
									yob = 1
								default:
									xob, yob = 1, 1
								}
							}
							bx0, bx1 := specBandInterval(x0, x0+w, nb, xob)
							by0, by1 := specBandInterval(y0, y0+h, nb, yob)
							lx0, lx1 := specBandInterval(x0, x0+w, nb, 0)
							ly0, ly1 := specBandInterval(y0, y0+h, nb, 0)
							want := SubbandRect{
								Index: sb.Index, Res: sb.Res, Detail: sb.Detail,
								X0: xob * (lx1 - lx0), Y0: yob * (ly1 - ly0),
								W: bx1 - bx0, H: by1 - by0,
							}
							if sb != want {
								t.Fatalf("%dx%d at (%d,%d) numRes=%d: walk reports %+v, Equation B-15 gives %+v",
									w, h, x0, y0, numRes, sb, want)
							}
						})
					}
				}
			}
		}
	}
}

// originZeroSubbands states the subbands of a w x h tile-component at the
// origin without the general walk, from the rules an untiled image was
// validated against: each resolution is half the one above it, rounded up
// (Equation B-14 at the origin); a split of n samples leaves ceil(n/2)
// lowpass and floor(n/2) highpass (B-15 at the origin); and in the Mallat
// array the detail bands of a resolution sit to the right of, below and
// diagonally from the resolution before it.
//
// The library stated these in BandDims, SubbandOffset and ResolutionDims
// until December 2026. Nothing but this test called them, so they are here.
func originZeroSubbands(w, h, numRes int) []SubbandRect {
	resW, resH := make([]int, numRes), make([]int, numRes)
	resW[numRes-1], resH[numRes-1] = w, h
	for r := numRes - 2; r >= 0; r-- {
		resW[r], resH[r] = (resW[r+1]+1)/2, (resH[r+1]+1)/2
	}
	out := []SubbandRect{{Index: 0, W: resW[0], H: resH[0]}}
	for r := 1; r < numRes; r++ {
		lowW, highW := resW[r-1], resW[r]-resW[r-1]
		lowH, highH := resH[r-1], resH[r]-resH[r-1]
		out = append(out,
			SubbandRect{Index: BandIndex(r, DetailHL), Res: r, Detail: DetailHL, X0: lowW, Y0: 0, W: highW, H: lowH},
			SubbandRect{Index: BandIndex(r, DetailLH), Res: r, Detail: DetailLH, X0: 0, Y0: lowH, W: lowW, H: highH},
			SubbandRect{Index: BandIndex(r, DetailHH), Res: r, Detail: DetailHH, X0: lowW, Y0: lowH, W: highW, H: highH})
	}
	return out
}

// TestForEachSubbandAtOriginZero pins the general walk to the origin-zero
// rules the untiled path was validated against, which originZeroSubbands
// states independently of it. The encoder and the decoder use the general
// walk for untiled images too, so this agreement is what shows that they
// were left alone.
//
// The same holds for any tile whose origin is a multiple of 2^levels, since
// such an origin stays even at every level; that is checked as well.
func TestForEachSubbandAtOriginZero(t *testing.T) {
	for _, dim := range [][2]int{{1, 1}, {2, 1}, {1, 7}, {5, 5}, {17, 9}, {32, 32}, {33, 64}, {65, 65}, {127, 40}} {
		w, h := dim[0], dim[1]
		for numRes := 1; numRes <= 7; numRes++ {
			want := originZeroSubbands(w, h, numRes)
			unit := 1 << uint(numRes-1)
			for _, origin := range [][2]int{{0, 0}, {unit, 0}, {0, 3 * unit}, {5 * unit, 2 * unit}} {
				x0, y0 := origin[0], origin[1]
				got := collectSubbandsAt(x0, y0, x0+w, y0+h, numRes)
				if len(got) != len(want) {
					t.Fatalf("%dx%d at (%d,%d) numRes=%d: %d subbands, want %d",
						w, h, x0, y0, numRes, len(got), len(want))
				}
				for i := range got {
					if got[i] != want[i] {
						t.Errorf("%dx%d at (%d,%d) numRes=%d: subband %d is %+v, want the origin-zero %+v",
							w, h, x0, y0, numRes, i, got[i], want[i])
					}
				}
			}
		}
	}
}

// TestForEachSubbandAtPartitionsTheArray checks the property the quantizer and
// the dequantizer both rely on: whatever the origin, the rectangles cover every
// coefficient of the tile-component exactly once. A walk that got a band one
// sample too wide would either skip a column or apply two step sizes to it.
func TestForEachSubbandAtPartitionsTheArray(t *testing.T) {
	for numRes := 1; numRes <= 5; numRes++ {
		for x0 := 0; x0 <= 9; x0++ {
			for y0 := 0; y0 <= 9; y0 += 3 {
				for w := 1; w <= 12; w++ {
					for h := 1; h <= 12; h += 5 {
						seen := make([]int, w*h)
						ForEachSubbandAt(x0, y0, x0+w, y0+h, numRes, func(sb SubbandRect) {
							for y := sb.Y0; y < sb.Y0+sb.H; y++ {
								for x := sb.X0; x < sb.X0+sb.W; x++ {
									if x < 0 || y < 0 || x >= w || y >= h {
										t.Fatalf("%dx%d at (%d,%d) numRes=%d: subband %d reaches (%d,%d), outside the array",
											w, h, x0, y0, numRes, sb.Index, x, y)
									}
									seen[y*w+x]++
								}
							}
						})
						for i, n := range seen {
							if n != 1 {
								t.Fatalf("%dx%d at (%d,%d) numRes=%d: coefficient (%d,%d) is in %d subbands, want 1",
									w, h, x0, y0, numRes, i%w, i/w, n)
							}
						}
					}
				}
			}
		}
	}
}
