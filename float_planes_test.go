package jpeg2000

import (
	"math"
	"math/rand"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// TestFloatFileOfFewBitPlanesIsExact decodes two 32-bit float files whose QCD
// allows 31 magnitude bit-planes. Their coefficients fit, and values the
// synthesis goes through do not. They are held to their source, which
// ojph_expand returns from both (testdata/README).
func TestFloatFileOfFewBitPlanesIsExact(t *testing.T) {
	const n = 32
	checks := func(bx, by int) []float32 {
		p := make([]float32, n*n)
		for i := range p {
			p[i] = 1e30
			if (i%n/bx+i/n/by)%2 == 0 {
				p[i] = 1e37
			}
		}
		return p
	}
	first := checks(5, 7)
	turned, halved := make([]float32, n*n), make([]float32, n*n)
	for i := range first {
		turned[i], halved[i] = first[n*n-1-i], first[i]*0.5
	}
	for name, want := range map[string][][]float32{
		"float-31-planes.j2c":     {checks(4, 6)},
		"float-31-planes-rct.j2c": {first, turned, halved},
	} {
		cs := readOracle(t, name)
		h, _, err := parseMainHeader(cs)
		if err != nil {
			t.Fatal(err)
		}
		if h.MaxBandMb() != 31 {
			t.Fatalf("%s allows %d bit-planes; it is here for allowing 31", name, h.MaxBandMb())
		}
		got := planes(t, cs)
		for c := range want {
			for i, v := range got.Components[c] {
				if math.Float32bits(v) != math.Float32bits(want[c][i]) {
					t.Errorf("%s: component %d sample %d is %v, want %v", name, c, i, v, want[c][i])
					break
				}
			}
		}
	}
}

// TestFloatFilesOfRelease1512AreExact decodes two 32-bit float files that release
// v1.5.12 wrote, of samples at both ends of the range. Their headers allow 31
// bit-planes, with no wavelet, and 35, which are the least and the most that a
// release from v1.4.0 on was seen to allow. testdata/README has the source.
func TestFloatFilesOfRelease1512AreExact(t *testing.T) {
	const n = 16
	for name, planesAllowed := range map[string]int{
		"v1.5.12-float32-one-resolution.j2c": 31,
		"v1.5.12-float32-rgb.j2c":            35,
	} {
		cs := readFixture(t, "releases", name)
		h, _, err := parseMainHeader(cs)
		if err != nil {
			t.Fatal(err)
		}
		if h.MaxBandMb() != planesAllowed {
			t.Fatalf("%s allows %d bit-planes, and is here for allowing %d", name, h.MaxBandMb(), planesAllowed)
		}
		got := planes(t, cs)
		for c := range got.Components {
			for i, v := range got.Components[c] {
				x, y := i%n, i/n
				want := float32(x-y) / 8
				switch (x/4 + y/4 + c) % 3 {
				case 0:
					want = math.MaxFloat32
				case 1:
					want = -math.MaxFloat32
				}
				if math.Float32bits(v) != math.Float32bits(want) {
					t.Errorf("%s: component %d sample %d is %v, want %v", name, c, i, v, want)
					break
				}
			}
		}
	}
}

// TestFloatWordOutsideTheWidthIsFiniteInAWholeDecode is
// TestHalfWordOutsideTheWidthIsFiniteInAWholeDecode at 32 bits, where the width
// is int32's: made files with nothing left out, in 31 bit-planes and in 32,
// whose synthesis and color transform pass it.
func TestFloatWordOutsideTheWidthIsFiniteInAWholeDecode(t *testing.T) {
	r := rand.New(rand.NewSource(114))
	outside := map[int]int{}
	for _, comps := range []int{1, 3} {
		for _, guard := range []int{2, 3} {
			for size := 28; size <= 31; size++ {
				for trial := 0; trial < 4; trial++ {
					s := rangeSpec{prec: 32, signed: true, levels: 1, rct: comps == 3, guard: guard}
					for c := 0; c < comps; c++ {
						bands := make([][]int32, 4)
						for b := range bands {
							for i := 0; i < 4; i++ {
								bands[b] = append(bands[b], int32(r.Int63n(1<<uint(size)))*int32(1-2*r.Intn(2)))
							}
						}
						s.bands = append(s.bands, bands)
					}
					cs := inMainHeader(t, s.codestream(nil), segment(codestream.NLT, 0xFF, 0xFF, 0x9F, 3))
					got := planes(t, cs)
					for c, want := range s.want() {
						for i, v := range want {
							if v < math.MinInt32 || v > math.MaxInt32 {
								outside[guard]++
								v = finiteWord(v, mostFloat)
							}
							if g := got.Components[c][i]; math.Float32bits(g) != math.Float32bits(wordFloat(v)) {
								t.Fatalf("%d components, %d guard bits, coefficients of %d bits: component %d sample %d is %v, want %v",
									comps, guard, size, c, i, g, wordFloat(v))
							}
						}
					}
				}
			}
		}
	}
	if outside[2] == 0 || outside[3] == 0 {
		t.Errorf("words outside 32 bits, by guard bits: %v; without some at each nothing was tested", outside)
	}
}
