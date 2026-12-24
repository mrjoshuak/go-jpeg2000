package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// yccForward encodes an sRGB colour, given as non-linear values from 0 to 1,
// to N-bit luma and chroma by a forward matrix, with the rounding and limits
// both standards give: luma round((2^N - 1) Y'), chroma round((2^N - 1) C' +
// 2^(N-1)), each limited to 0 .. 2^N - 1.
func yccForward(rgb [3]float64, m [3][3]float64, bits int, clipLuma bool) [3]int32 {
	maxVal := float64(int(1)<<bits - 1)
	half := float64(int(1) << (bits - 1))
	var out [3]int32
	for c := 0; c < 3; c++ {
		v := m[c][0]*rgb[0] + m[c][1]*rgb[1] + m[c][2]*rgb[2]
		if c == 0 && clipLuma {
			v = math.Max(0, math.Min(1, v))
		}
		v *= maxVal
		if c > 0 {
			v += half
		}
		out[c] = int32(math.Max(0, math.Min(maxVal, math.Round(v))))
	}
	return out
}

// sRGBGrid is every colour whose non-linear values are steps of 1/8 from 0 to
// 1, which includes the primaries, the secondaries, black, white and greys.
func sRGBGrid() [][3]float64 {
	var g [][3]float64
	for r := 0; r <= 8; r++ {
		for gr := 0; gr <= 8; gr++ {
			for b := 0; b <= 8; b++ {
				g = append(g, [3]float64{float64(r) / 8, float64(gr) / 8, float64(b) / 8})
			}
		}
	}
	return g
}

// checkInverse encodes every colour of the grid by the forward equations and
// requires the conversion under test to return it, within tol counts.
func checkInverse(t *testing.T, conv colorConversion, forward [3][3]float64, clipLuma bool, bits int, tol float64) {
	t.Helper()
	maxVal := float64(int(1)<<bits - 1)
	grid := sRGBGrid()
	planes := [][]int32{make([]int32, len(grid)), make([]int32, len(grid)), make([]int32, len(grid))}
	for i, rgb := range grid {
		ycc := yccForward(rgb, forward, bits, clipLuma)
		for c := range planes {
			planes[c][i] = ycc[c]
		}
	}
	conv(planes, bits)
	bad, worst := 0, 0.0
	for i, rgb := range grid {
		for c := 0; c < 3; c++ {
			d := math.Abs(float64(planes[c][i]) - rgb[c]*maxVal)
			worst = math.Max(worst, d)
			if d > tol {
				if bad < 3 {
					t.Errorf("%d bits: sRGB %v came back as %d in component %d, want %.1f",
						bits, rgb, planes[c][i], c, rgb[c]*maxVal)
				}
				bad++
			}
		}
	}
	if bad > 0 {
		t.Errorf("%d bits: %d of %d samples off by more than %.0f, the worst by %.1f",
			bits, bad, 3*len(grid), tol, worst)
	}
}

// TestSYCCIsConvertedAsIECAmendment1Defines holds defect 17 for sYCC to the
// standard. ISO/IEC 15444-1 Table I.10 defines EnumCS 18 as "sYCC as defined
// by IEC 61966-2-1 Amd. 1", and that amendment's Annex F (normative) encodes
// sRGB by Equation F.12, which its note says is ITU-R BT.601-5's matrix,
// quantized by F.13, F.14 and F.14'. Every colour of a grid encoded by those
// equations has to come back from convertSYCCToRGB within the rounding of the
// encoding: half a count in each of Y, Cb and Cr, carried through the inverse
// matrix, is under two counts. BT.709's matrix, which this used until defect
// 17, returns pure red as 232 where 255 was encoded.
func TestSYCCIsConvertedAsIECAmendment1Defines(t *testing.T) {
	f12 := [3][3]float64{
		{0.2990, 0.5870, 0.1140},
		{-0.1687, -0.3313, 0.5000},
		{0.5000, -0.4187, -0.0813},
	}
	for _, bits := range []int{8, 12, 16} {
		t.Run(fmt.Sprint(bits), func(t *testing.T) {
			checkInverse(t, convertSYCCToRGB, f12, false, bits, 2)
		})
	}
}

// TestESYCCIsConvertedAsPIMA7667AnnexBDefines holds e-sYCC to its standard.
// ISO/IEC 15444-2 Table M.25 defines EnumCS 24 as "e-sYCC: e-sRGB based YCC
// colourspace as defined by PIMA 7667:2001, Annex B". Annex B (normative)
// encodes non-linear e-sRGB by Equation B3, BT.601's luma with the chroma
// halved (Cb = (B - Y) / 3.544, Cr = (R - Y) / 2.804), and quantizes it by B5
// and B6, clipping the luma to 0 .. 1. Within the sRGB range e-sRGB's
// non-linear values are sRGB's, so every colour of the grid has to come back
// within the rounding of the encoding, which the inverse's doubled chroma
// coefficients carry to under three counts. The inverse, Equation B9, is
// given to four places, and its 0.0003 is worth up to ten counts more at 16
// bits.
//
// OpenJPEG 2.5.4 applies sYCC's inverse to these samples (color_esycc_to_rgb):
// pure red, encoded by B3 as Y 76, Cb 106, Cr 192 at 8 bits, comes back from
// it as 166, 38, 37 by that function's arithmetic.
func TestESYCCIsConvertedAsPIMA7667AnnexBDefines(t *testing.T) {
	b3 := [3][3]float64{
		{0.299, 0.587, 0.114},
		{-0.299 / 3.544, -0.587 / 3.544, (1 - 0.114) / 3.544},
		{(1 - 0.299) / 2.804, -0.587 / 2.804, -0.114 / 2.804},
	}
	for _, c := range []struct {
		bits int
		tol  float64
	}{{8, 3}, {12, 3}, {16, 13}} {
		t.Run(fmt.Sprint(c.bits), func(t *testing.T) {
			checkInverse(t, convertEYCCToRGB, b3, true, c.bits, c.tol)
		})
	}
}

// TestSYCCDecodeMatchesOpenJPEG holds Decode of an sYCC file OpenJPEG 2.5.4
// wrote (testdata/oracle/sycc.jp2) to opj_decompress 2.5.4's own conversion of
// it (testdata/oracle/sycc.ppm, from opj_decompress -i oracle/sycc.jp2 -o
// oracle/sycc.ppm), which applies the same BT.601 inverse. OpenJPEG rounds its
// products toward zero with coefficients to three places, where this rounds to
// the nearest with Amendment 1's four, so a sample may differ by one. Before
// defect 17 was fixed 6,922 of 10,492 samples of the capability runner's
// fixture differed, by up to 51.
func TestSYCCDecodeMatchesOpenJPEG(t *testing.T) {
	const w, h = 16, 12
	ppm, err := os.ReadFile(filepath.Join("testdata", "oracle", "sycc.ppm"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(ppm, []byte("P6\n")) || len(ppm) < w*h*3 {
		t.Fatal("sycc.ppm is not the binary PPM opj_decompress writes")
	}
	want := ppm[len(ppm)-w*h*3:]

	m, err := Decode(bytes.NewReader(readOracle(t, "sycc.jp2")))
	if err != nil {
		t.Fatal(err)
	}
	rgba, ok := m.(*image.RGBA)
	if !ok {
		t.Fatalf("Decode returned %T, want *image.RGBA", m)
	}
	if b := rgba.Bounds(); b.Dx() != w || b.Dy() != h {
		t.Fatalf("decoded %dx%d, want %dx%d", b.Dx(), b.Dy(), w, h)
	}
	over, exact := 0, 0
	for i := 0; i < w*h; i++ {
		for c := 0; c < 3; c++ {
			d := int(rgba.Pix[4*i+c]) - int(want[3*i+c])
			if d == 0 {
				exact++
			}
			if d < -1 || d > 1 {
				over++
			}
		}
	}
	if over > 0 {
		t.Errorf("%d of %d samples differ from OpenJPEG's by more than one", over, 3*w*h)
	}
	t.Logf("%d of %d samples are OpenJPEG's exactly, the rest within one", exact, 3*w*h)
}
