package dwt

import (
	"math"
	"math/rand"
	"testing"
)

// Conformance checks for the origin-aware transforms in tile.go and dwt64.go.
//
// ISO/IEC 15444-1 Annex F defines the wavelet split by absolute coordinate:
// the sample at an even coordinate is a lowpass sample and the one at an odd
// coordinate a highpass sample, and the signal is extended by reflection about
// its own first and last samples. Until now the only checks on a
// tile-component that does not start at an even coordinate were round trips,
// which a forward and an inverse transform sharing a mistake pass together.
//
// The references here are written from the standard and share no code with
// the transforms:
//
//	specPSE          the periodic symmetric extension of F.3.7
//	specForward53At  the reversible lifting steps of F.4.8.1 over the extended
//	                 signal, in 64-bit integers
//	specForward97At  direct convolution with the 9/7 analysis filter taps
//	                 (lowAnalysis97 and highAnalysis97 in conformance97_test.go)
//
// together with the rule for a signal of a single sample (F.4.6: unchanged at
// an even coordinate, doubled at an odd one) and the order subbands are kept
// in: lowpass first.

// specPSE is the extension of F.3.7: the index, within [i0, i1), that coordinate i of
// the extended signal reads from.
//
//	PSE(i) = i0 + min(mod(i - i0, 2(i1 - i0 - 1)), 2(i1 - i0 - 1) - mod(i - i0, 2(i1 - i0 - 1)))
func specPSE(i, i0, i1 int) int {
	p := 2 * (i1 - i0 - 1)
	m := (i - i0) % p
	if m < 0 {
		m += p
	}
	if p-m < m {
		m = p - m
	}
	return i0 + m
}

// specFloorDiv returns floor(a / b) for b > 0.
func specFloorDiv(a, b int64) int64 {
	q := a / b
	if a%b < 0 {
		q--
	}
	return q
}

// specForward53At is the 1D_FILTD_5-3R procedure of F.4.8.1 for a signal whose
// first sample is at coordinate i0, followed by the deinterleave into lowpass
// then highpass:
//
//	Y(2n+1) = X(2n+1) - floor((X(2n) + X(2n+2)) / 2)
//	Y(2n)   = X(2n)   + floor((Y(2n-1) + Y(2n+1) + 2) / 4)
func specForward53At(x []int64, i0 int) []int64 {
	n := len(x)
	if n == 1 {
		if i0&1 != 0 {
			return []int64{2 * x[0]}
		}
		return []int64{x[0]}
	}
	i1 := i0 + n
	X := func(i int) int64 { return x[specPSE(i, i0, i1)-i0] }
	high := func(i int) int64 { return X(i) - specFloorDiv(X(i-1)+X(i+1), 2) }
	var lo, hi []int64
	for i := i0; i < i1; i++ {
		if i&1 != 0 {
			hi = append(hi, high(i))
		} else {
			lo = append(lo, X(i)+specFloorDiv(high(i-1)+high(i+1)+2, 4))
		}
	}
	return append(lo, hi...)
}

// specForward97At is the 9/7 analysis of a signal whose first sample is at
// coordinate i0, by convolution: the lowpass filter centred on each even
// coordinate and the highpass filter on each odd one.
func specForward97At(x []float64, i0 int) []float64 {
	n := len(x)
	if n == 1 {
		if i0&1 != 0 {
			return []float64{2 * x[0]}
		}
		return []float64{x[0]}
	}
	i1 := i0 + n
	X := func(i int) float64 { return x[specPSE(i, i0, i1)-i0] }
	var lo, hi []float64
	for i := i0; i < i1; i++ {
		taps := lowAnalysis97
		if i&1 != 0 {
			taps = highAnalysis97
		}
		s := taps[0] * X(i)
		for k := 1; k < len(taps); k++ {
			s += taps[k] * (X(i-k) + X(i+k))
		}
		if i&1 != 0 {
			hi = append(hi, s)
		} else {
			lo = append(lo, s)
		}
	}
	return append(lo, hi...)
}

// specCeilShift is ceil(a / 2^n) for a >= 0, by repeated halving.
func specCeilShift(a, n int) int {
	for ; n > 0; n-- {
		a = (a + 1) / 2
	}
	return a
}

// specDecompose97At is a multi-level 2D decomposition of a w x h
// tile-component at (x0, y0). Level l works on the region whose coordinates
// are those of Equation B-14, ceil(x0 / 2^l) .. ceil(x1 / 2^l), which sits in
// the top-left corner of the array because every level leaves its lowpass
// quadrant there. Columns, then rows (F.4.2).
func specDecompose97At(data []float64, w, h, x0, y0, levels int) []float64 {
	out := append([]float64(nil), data...)
	for l := 0; l < levels; l++ {
		cx0, cx1 := specCeilShift(x0, l), specCeilShift(x0+w, l)
		cy0, cy1 := specCeilShift(y0, l), specCeilShift(y0+h, l)
		cw, ch := cx1-cx0, cy1-cy0
		if cw <= 0 || ch <= 0 {
			break
		}
		col := make([]float64, ch)
		for x := 0; x < cw; x++ {
			for y := 0; y < ch; y++ {
				col[y] = out[y*w+x]
			}
			for y, v := range specForward97At(col, cy0) {
				out[y*w+x] = v
			}
		}
		for y := 0; y < ch; y++ {
			copy(out[y*w:y*w+cw], specForward97At(append([]float64(nil), out[y*w:y*w+cw]...), cx0))
		}
	}
	return out
}

// specDecompose53At is the same for the reversible transform.
func specDecompose53At(data []int64, w, h, x0, y0, levels int) []int64 {
	out := append([]int64(nil), data...)
	for l := 0; l < levels; l++ {
		cx0, cx1 := specCeilShift(x0, l), specCeilShift(x0+w, l)
		cy0, cy1 := specCeilShift(y0, l), specCeilShift(y0+h, l)
		cw, ch := cx1-cx0, cy1-cy0
		if cw <= 0 || ch <= 0 {
			break
		}
		col := make([]int64, ch)
		for x := 0; x < cw; x++ {
			for y := 0; y < ch; y++ {
				col[y] = out[y*w+x]
			}
			for y, v := range specForward53At(col, cy0) {
				out[y*w+x] = v
			}
		}
		for y := 0; y < ch; y++ {
			copy(out[y*w:y*w+cw], specForward53At(append([]int64(nil), out[y*w:y*w+cw]...), cx0))
		}
	}
	return out
}

func TestReflectIndex_SymmetricExtension(t *testing.T) {
	// A signal on coordinates 3..6 (i0 = 3, i1 = 7), so the period is
	// 2 * (7 - 3 - 1) = 6. Reading outwards from each end the extension is
	// ... 5 6 5 4 | 3 4 5 6 | 5 4 3 4 ...
	cases := []struct{ i, want int }{
		{3, 3}, {4, 4}, {5, 5}, {6, 6}, // inside: unchanged
		{2, 4}, {1, 5}, {0, 6}, {-1, 5}, {-2, 4}, {-3, 3}, // to the left
		{7, 5}, {8, 4}, {9, 3}, {10, 4}, {11, 5}, {12, 6}, // to the right
	}
	for _, c := range cases {
		if got := reflectIndex(c.i, 3, 7); got != c.want {
			t.Errorf("reflectIndex(%d, 3, 7) = %d, want %d", c.i, got, c.want)
		}
	}
	// Two samples, coordinates 10 and 11: the period is 2 and the extension
	// alternates.
	for i, want := range map[int]int{8: 10, 9: 11, 10: 10, 11: 11, 12: 10, 13: 11} {
		if got := reflectIndex(i, 10, 12); got != want {
			t.Errorf("reflectIndex(%d, 10, 12) = %d, want %d", i, got, want)
		}
	}
	// One sample has nothing to reflect about; every coordinate reads it.
	for _, i := range []int{-5, 6, 7, 8, 100} {
		if got := reflectIndex(i, 7, 8); got != 7 {
			t.Errorf("reflectIndex(%d, 7, 8) = %d, want 7", i, got)
		}
	}
	for n := 2; n <= 9; n++ {
		for _, i0 := range []int{0, 1, 4, 17} {
			for i := i0 - 3*n; i < i0+4*n; i++ {
				if got, want := reflectIndex(i, i0, i0+n), specPSE(i, i0, i0+n); got != want {
					t.Fatalf("reflectIndex(%d, %d, %d) = %d, F.3.7 gives %d", i, i0, i0+n, got, want)
				}
			}
		}
	}
}

// TestTile53Lines_HandWorked works the reversible filter by hand on four
// samples, X = (1, 5, 2, 8), once at coordinates 0..3 and once at 1..4.
//
// At 0..3 the highpass coordinates are 1 and 3:
//
//	Y(1) = 5 - floor((1 + 2)/2) = 4
//	Y(3) = 8 - floor((2 + 2)/2) = 6          X(4) reflects to X(2)
//	Y(0) = 1 + floor((4 + 4 + 2)/4) = 3      Y(-1) reflects to Y(1)
//	Y(2) = 2 + floor((4 + 6 + 2)/4) = 5
//
// lowpass (3, 5), highpass (4, 6). At 1..4 they are 1 and 3 again, but those
// are now the first and third samples:
//
//	Y(1) = 1 - floor((5 + 5)/2) = -4         X(0) reflects to X(2)
//	Y(3) = 2 - floor((5 + 8)/2) = -4
//	Y(2) = 5 + floor((-4 + -4 + 2)/4) = 3
//	Y(4) = 8 + floor((-4 + -4 + 2)/4) = 6    Y(5) reflects to Y(3)
//
// lowpass (3, 6), highpass (-4, -4).
func TestTile53Lines_HandWorked(t *testing.T) {
	cases := []struct {
		name string
		i0   int
		x    []int32
		want []int32
	}{
		{"even origin", 0, []int32{1, 5, 2, 8}, []int32{3, 5, 4, 6}},
		{"odd origin", 1, []int32{1, 5, 2, 8}, []int32{3, 6, -4, -4}},
		// F.4.6: a single sample is copied at an even coordinate and doubled
		// at an odd one.
		{"one sample, even coordinate", 6, []int32{-9}, []int32{-9}},
		{"one sample, odd coordinate", 7, []int32{-9}, []int32{-18}},
	}
	for _, c := range cases {
		n := len(c.x)

		got := append([]int32(nil), c.x...)
		Forward53Line(got, n, c.i0)
		if !equalInt32(got, c.want) {
			t.Errorf("%s: Forward53Line = %v, want %v", c.name, got, c.want)
		}
		back := append([]int32(nil), c.want...)
		Inverse53Line(back, n, c.i0)
		if !equalInt32(back, c.x) {
			t.Errorf("%s: Inverse53Line = %v, want %v", c.name, back, c.x)
		}

		got64, want64, x64 := widen(c.x), widen(c.want), widen(c.x)
		Forward53Line64(got64, n, c.i0)
		if !equalInt64(got64, want64) {
			t.Errorf("%s: Forward53Line64 = %v, want %v", c.name, got64, want64)
		}
		back64 := widen(c.want)
		Inverse53Line64(back64, n, c.i0)
		if !equalInt64(back64, x64) {
			t.Errorf("%s: Inverse53Line64 = %v, want %v", c.name, back64, x64)
		}
	}
}

func widen(x []int32) []int64 {
	out := make([]int64, len(x))
	for i, v := range x {
		out[i] = int64(v)
	}
	return out
}

func equalInt32(a, b []int32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalInt64(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// tileOrigins are first-sample coordinates: even, odd, and far from zero.
var tileOrigins = []int{0, 1, 2, 3, 7, 10, 101, 1000001}

// TestTile53LinesMatchSpec pins the reversible line transforms, 32-bit and
// 64-bit, to F.4.8.1 at even and odd origins, and each inverse to the
// reference forward transform rather than to its own.
func TestTile53LinesMatchSpec(t *testing.T) {
	rng := rand.New(rand.NewSource(20261219))
	lengths := []int{}
	for n := 1; n <= 40; n++ {
		lengths = append(lengths, n)
	}
	// Longer than the pooled scratch buffers, which hold 4096 samples.
	lengths = append(lengths, 4097, 5000)
	for _, n := range lengths {
		for _, i0 := range tileOrigins {
			x32 := make([]int32, n)
			x64 := make([]int64, n)
			wide := make([]int64, n)
			for i := range x32 {
				x32[i] = int32(rng.Intn(1<<16) - 1<<15)
				x64[i] = int64(x32[i])
				// Past what 32 bits hold: the reason the 64-bit form exists.
				wide[i] = rng.Int63n(1<<40) - 1<<39
			}
			want := specForward53At(x64, i0)

			got := append([]int32(nil), x32...)
			Forward53Line(got, n, i0)
			if !equalInt64(widen(got), want) {
				t.Fatalf("Forward53Line n=%d i0=%d:\n got  %v\n want %v\n x    %v", n, i0, clip(widen(got)), clip(want), clip(x64))
			}
			back := make([]int32, n)
			for i, v := range want {
				back[i] = int32(v)
			}
			Inverse53Line(back, n, i0)
			if !equalInt32(back, x32) {
				t.Fatalf("Inverse53Line of the reference coefficients, n=%d i0=%d:\n got  %v\n want %v", n, i0, clip(widen(back)), clip(x64))
			}

			got64 := append([]int64(nil), x64...)
			Forward53Line64(got64, n, i0)
			if !equalInt64(got64, want) {
				t.Fatalf("Forward53Line64 n=%d i0=%d:\n got  %v\n want %v", n, i0, clip(got64), clip(want))
			}

			wantWide := specForward53At(wide, i0)
			gotWide := append([]int64(nil), wide...)
			Forward53Line64(gotWide, n, i0)
			if !equalInt64(gotWide, wantWide) {
				t.Fatalf("Forward53Line64 on 40-bit samples, n=%d i0=%d:\n got  %v\n want %v", n, i0, clip(gotWide), clip(wantWide))
			}
			backWide := append([]int64(nil), wantWide...)
			Inverse53Line64(backWide, n, i0)
			if !equalInt64(backWide, wide) {
				t.Fatalf("Inverse53Line64 of the reference coefficients, n=%d i0=%d:\n got  %v\n want %v", n, i0, clip(backWide), clip(wide))
			}
		}
	}
}

// clip shortens a long signal for an error message.
func clip(x []int64) []int64 {
	if len(x) > 12 {
		return x[:12]
	}
	return x
}

// TestTile97Lines_HandWorked uses the two inputs whose 9/7 analysis is known
// without arithmetic: a constant, which the lowpass filter passes with gain 1
// and the highpass filter rejects (the tap sums are 1 and 0), and a single
// sample, which F.4.6 copies at an even coordinate and doubles at an odd one.
func TestTile97Lines_HandWorked(t *testing.T) {
	// Coordinates 1..3: one even coordinate, so one lowpass sample first.
	got := []float64{12.5, 12.5, 12.5}
	Forward97Line(got, 3, 1)
	for i, want := range []float64{12.5, 0, 0} {
		if !closeEnough(got[i], want) {
			t.Errorf("constant 12.5 on 1..3: coefficient %d = %v, want %v (all %v)", i, got[i], want, got)
		}
	}
	// Coordinates 2..4: two even coordinates, two lowpass samples.
	got = []float64{12.5, 12.5, 12.5}
	Forward97Line(got, 3, 2)
	for i, want := range []float64{12.5, 12.5, 0} {
		if !closeEnough(got[i], want) {
			t.Errorf("constant 12.5 on 2..4: coefficient %d = %v, want %v (all %v)", i, got[i], want, got)
		}
	}
	back := []float64{12.5, 0, 0}
	Inverse97Line(back, 3, 1)
	for i := range back {
		if !closeEnough(back[i], 12.5) {
			t.Errorf("inverse of (12.5; 0, 0) on 1..3: sample %d = %v, want 12.5", i, back[i])
		}
	}

	for _, c := range []struct {
		i0            int
		x, wantY      float64
		whatHappensTo string
	}{
		{8, -3.5, -3.5, "copied"},
		{9, -3.5, -7, "doubled"},
	} {
		y := []float64{c.x}
		Forward97Line(y, 1, c.i0)
		if y[0] != c.wantY {
			t.Errorf("single sample at coordinate %d: forward gives %v, want %v (%s)", c.i0, y[0], c.wantY, c.whatHappensTo)
		}
		x := []float64{c.wantY}
		Inverse97Line(x, 1, c.i0)
		if x[0] != c.x {
			t.Errorf("single sample at coordinate %d: inverse gives %v, want %v", c.i0, x[0], c.x)
		}
	}
}

// TestTile97LinesMatchFilterTaps pins the irreversible line transform to the
// tabulated analysis filters at even and odd origins, and its inverse to the
// reference forward transform.
func TestTile97LinesMatchFilterTaps(t *testing.T) {
	rng := rand.New(rand.NewSource(20261220))
	for n := 1; n <= 40; n++ {
		for _, i0 := range tileOrigins {
			x := make([]float64, n)
			for i := range x {
				x[i] = float64(rng.Intn(1024)-512) / 4
			}
			want := specForward97At(x, i0)

			got := append([]float64(nil), x...)
			Forward97Line(got, n, i0)
			for i := range want {
				if !closeEnough(got[i], want[i]) {
					t.Fatalf("Forward97Line n=%d i0=%d coefficient %d = %v, filter taps give %v\n got  %v\n want %v", n, i0, i, got[i], want[i], got, want)
				}
			}
			back := append([]float64(nil), want...)
			Inverse97Line(back, n, i0)
			for i := range x {
				if !closeEnough(back[i], x[i]) {
					t.Fatalf("Inverse97Line of the reference coefficients, n=%d i0=%d sample %d = %v, want %v", n, i0, i, back[i], x[i])
				}
			}
		}
	}
}

// tileShapes are tile-components as (width, height, x0, y0, levels): at the
// origin, at odd origins on one axis and on both, one sample wide or high,
// and decomposed further than they have samples for.
var tileShapes = []struct{ w, h, x0, y0, levels int }{
	{16, 16, 0, 0, 3},
	{5, 3, 1, 1, 2},
	{7, 4, 3, 2, 3},
	{9, 6, 20, 13, 4},
	{12, 12, 20, 20, 3}, // the second tile of a 32x32 image cut at 20: odd after two halvings
	{13, 11, 5, 3, 2},   // an image at XOsiz = 5, YOsiz = 3
	{1, 5, 1, 2, 3},
	{6, 1, 4, 7, 2},
	{2, 2, 1, 1, 5},
	{3, 3, 0, 0, 6},
	{17, 9, 0, 0, 3},
}

// TestMultiLevel97TileMatchesSpec pins the multi-level irreversible tile
// transform to the standard: each level against the filter taps, and the
// region each level works on against Equation B-14.
func TestMultiLevel97TileMatchesSpec(t *testing.T) {
	rng := rand.New(rand.NewSource(20261221))
	for _, s := range tileShapes {
		src := make([]float64, s.w*s.h)
		for i := range src {
			src[i] = float64(rng.Intn(512) - 256)
		}
		want := specDecompose97At(src, s.w, s.h, s.x0, s.y0, s.levels)

		got := append([]float64(nil), src...)
		DecomposeMultiLevel97Tile(got, s.w, s.h, s.x0, s.y0, s.levels)
		for i := range want {
			if !closeEnough(got[i], want[i]) {
				t.Fatalf("DecomposeMultiLevel97Tile %+v: coefficient (%d,%d) = %v, want %v", s, i%s.w, i/s.w, got[i], want[i])
			}
		}

		back := append([]float64(nil), want...)
		ReconstructMultiLevel97Tile(back, s.w, s.h, s.x0, s.y0, s.levels)
		for i := range src {
			if math.Abs(back[i]-src[i]) > 1e-8 {
				t.Fatalf("ReconstructMultiLevel97Tile of the reference coefficients %+v: sample (%d,%d) = %v, want %v", s, i%s.w, i/s.w, back[i], src[i])
			}
		}
	}
}

// TestMultiLevel97Tile_HandWorked covers the two cases that can be stated
// without a reference transform.
func TestMultiLevel97Tile_HandWorked(t *testing.T) {
	// A constant 3x2 image at (1, 0), one level. Horizontally only x = 2 is
	// even and vertically only y = 0, so LL is the single sample at the
	// array's origin; it carries the constant and every other coefficient is
	// zero.
	got := []float64{40, 40, 40, 40, 40, 40}
	DecomposeMultiLevel97Tile(got, 3, 2, 1, 0, 1)
	for i, want := range []float64{40, 0, 0, 0, 0, 0} {
		if !closeEnough(got[i], want) {
			t.Errorf("constant 40 on [1,4)x[0,2): coefficient %d = %v, want %v (all %v)", i, got[i], want, got)
		}
	}
	back := []float64{40, 0, 0, 0, 0, 0}
	ReconstructMultiLevel97Tile(back, 3, 2, 1, 0, 1)
	for i, v := range back {
		if !closeEnough(v, 40) {
			t.Errorf("inverse of that decomposition: sample %d = %v, want 40", i, v)
		}
	}

	// One sample at (1, 0), two levels asked for. Level 0: x = 1 is odd, so
	// horizontally the sample is highpass and doubles (F.4.6); y = 0 is even,
	// so vertically it is copied. Level 1 would work on ceil(1/2) = 1 ..
	// ceil(2/2) = 1, which is empty: the lowpass half of a signal with no
	// even coordinate has no samples, and there is nothing further to do.
	one := []float64{-6}
	DecomposeMultiLevel97Tile(one, 1, 1, 1, 0, 2)
	if one[0] != -12 {
		t.Errorf("single sample at (1,0): forward gives %v, want -12", one[0])
	}
	ReconstructMultiLevel97Tile(one, 1, 1, 1, 0, 2)
	if one[0] != -6 {
		t.Errorf("single sample at (1,0): inverse gives %v, want -6", one[0])
	}
	// At (1, 1) both axes are odd: doubled twice.
	one = []float64{-6}
	DecomposeMultiLevel97Tile(one, 1, 1, 1, 1, 2)
	if one[0] != -24 {
		t.Errorf("single sample at (1,1): forward gives %v, want -24", one[0])
	}
	ReconstructMultiLevel97Tile(one, 1, 1, 1, 1, 2)
	if one[0] != -6 {
		t.Errorf("single sample at (1,1): inverse gives %v, want -6", one[0])
	}
}

// TestMultiLevel53TileMatchesSpec does the same for the reversible tile
// transforms, 32-bit and 64-bit. The 64-bit form is given samples of 40 bits.
func TestMultiLevel53TileMatchesSpec(t *testing.T) {
	rng := rand.New(rand.NewSource(20261222))
	for _, s := range tileShapes {
		src32 := make([]int32, s.w*s.h)
		src := make([]int64, s.w*s.h)
		wide := make([]int64, s.w*s.h)
		for i := range src {
			src32[i] = int32(rng.Intn(1<<12) - 1<<11)
			src[i] = int64(src32[i])
			wide[i] = rng.Int63n(1<<40) - 1<<39
		}
		want := specDecompose53At(src, s.w, s.h, s.x0, s.y0, s.levels)

		got32 := append([]int32(nil), src32...)
		DecomposeMultiLevel53Tile(got32, s.w, s.h, s.x0, s.y0, s.levels)
		if !equalInt64(widen(got32), want) {
			t.Fatalf("DecomposeMultiLevel53Tile %+v:\n got  %v\n want %v", s, got32, want)
		}
		back32 := make([]int32, len(want))
		for i, v := range want {
			back32[i] = int32(v)
		}
		ReconstructMultiLevel53Tile(back32, s.w, s.h, s.x0, s.y0, s.levels)
		if !equalInt32(back32, src32) {
			t.Fatalf("ReconstructMultiLevel53Tile of the reference coefficients %+v:\n got  %v\n want %v", s, back32, src32)
		}

		wantWide := specDecompose53At(wide, s.w, s.h, s.x0, s.y0, s.levels)
		gotWide := append([]int64(nil), wide...)
		DecomposeMultiLevel53Tile64(gotWide, s.w, s.h, s.x0, s.y0, s.levels)
		if !equalInt64(gotWide, wantWide) {
			t.Fatalf("DecomposeMultiLevel53Tile64 %+v:\n got  %v\n want %v", s, gotWide, wantWide)
		}
		backWide := append([]int64(nil), wantWide...)
		ReconstructMultiLevel53Tile64(backWide, s.w, s.h, s.x0, s.y0, s.levels)
		if !equalInt64(backWide, wide) {
			t.Fatalf("ReconstructMultiLevel53Tile64 of the reference coefficients %+v:\n got  %v\n want %v", s, backWide, wide)
		}
	}

	// The single sample at (1, 0) again, in integers: doubled once, and the
	// empty second level leaves it alone. 2^40 does not fit in 32 bits.
	one := []int64{1 << 40}
	DecomposeMultiLevel53Tile64(one, 1, 1, 1, 0, 2)
	if one[0] != 1<<41 {
		t.Errorf("single 64-bit sample at (1,0): forward gives %d, want %d", one[0], int64(1)<<41)
	}
	ReconstructMultiLevel53Tile64(one, 1, 1, 1, 0, 2)
	if one[0] != 1<<40 {
		t.Errorf("single 64-bit sample at (1,0): inverse gives %d, want %d", one[0], int64(1)<<40)
	}
}
