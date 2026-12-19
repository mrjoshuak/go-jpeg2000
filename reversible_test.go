package jpeg2000

import (
	"fmt"
	"math/bits"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// TestReversibleExponentsMatchOpenJPEG holds the exponent function to the
// values OpenJPEG writes, listed with the commands that produced them beside
// openJPEGReversibleQCD.
func TestReversibleExponentsMatchOpenJPEG(t *testing.T) {
	for _, c := range openJPEGReversibleQCD {
		if got := reversibleExponents(c.numRes, c.prec); fmt.Sprint(got) != fmt.Sprint(c.exps) {
			t.Errorf("%d-bit, %d resolutions: exponents %v, OpenJPEG writes %v", c.prec, c.numRes, got, c.exps)
		}
	}
}

// TestReversibleGuardBits checks the guard-bit count against M_b = G + ε_b − 1
// (ISO/IEC 15444-1 Equation E-2) worked by hand: G is the smallest count, from
// two up, for which every subband's largest magnitude fits in M_b bits.
func TestReversibleGuardBits(t *testing.T) {
	// 16-bit, two resolutions: ε = 16, 17, 17, 18.
	exps := []int{16, 17, 17, 18}
	cases := []struct {
		name    string
		bandMax []uint64
		want    int
	}{
		// Nothing at all, and the nominal ranges: 32768 is 16 bits against
		// M_b = 17 for LL, 65535 is 16 against 18, 131071 is 17 against 19.
		{"all zero", []uint64{0, 0, 0, 0}, 2},
		{"nominal", []uint64{32768, 65535, 65535, 131071}, 2},
		// The most two guard bits hold: 2^M_b − 1 in each band.
		{"at the limit of two", []uint64{1<<17 - 1, 1<<18 - 1, 1<<18 - 1, 1<<19 - 1}, 2},
		// One past it in one band: 2^18 is 19 bits, HL has ε = 17, so
		// G = 19 − 17 + 1 = 3.
		{"HL one bit over", []uint64{0, 1 << 18, 0, 0}, 3},
		// A power of two needs the next bit: 2^17 is 18 bits against LL's
		// ε = 16, so G = 18 − 16 + 1 = 3, where 2^17 − 1 needed only two.
		{"LL at a power of two", []uint64{1 << 17, 0, 0, 0}, 3},
		// HH with ε = 18: a 24-bit magnitude needs G = 24 − 18 + 1 = 7, the
		// most the field holds.
		{"seven", []uint64{0, 0, 0, 1<<24 - 1}, 7},
	}
	for _, c := range cases {
		got, err := reversibleGuardBits(c.bandMax, exps)
		if err != nil {
			t.Errorf("%s: unexpected error %v", c.name, err)
			continue
		}
		if got != c.want {
			t.Errorf("%s: %d guard bits, want %d", c.name, got, c.want)
		}
	}

	// A 25-bit magnitude in HH would need eight guard bits. That is refused,
	// not clamped: seven would declare 24 bit-planes for a band holding 25.
	if g, err := reversibleGuardBits([]uint64{0, 0, 0, 1 << 24}, exps); err == nil {
		t.Errorf("a subband needing 8 guard bits was given %d, want an error", g)
	} else if !strings.Contains(err.Error(), "25 magnitude bit-planes") {
		t.Errorf("the error does not say what the subband needs: %v", err)
	}
}

// TestLosslessQCDDeclaresEveryBitPlane checks the promise a reversible QCD
// marker makes, on the encoder's own coefficients and without a decoder: for
// every subband of every tile-component, the largest coefficient fits in the
// M_b = G + ε_b − 1 bit-planes the marker declares.
//
// G and ε_b are parsed back from the marker's bytes. The subband a coefficient
// belongs to comes from tileBandGeom, the Equation B-15 geometry the block
// coder places coefficients with, not from the walk the measurement uses. And
// the count the packet writer measures empty bit-planes against, bandMb, has to
// be the same M_b: the two were separate expressions once.
//
// This is the check that sees the HT failure. Those files decoded exactly
// here while OpenJPEG and OpenJPH refused them, because this decoder does not
// hold a code-block to M_b and they do.
func TestLosslessQCDDeclaresEveryBitPlane(t *testing.T) {
	raised := 0
	for _, c := range fullRangeCases() {
		c := c
		t.Run(c.String(), func(t *testing.T) {
			img, signed := c.image(c.planes())
			var e *encoder
			if signed != nil {
				e = &encoder{options: c.options(), int16Img: signed}
				if err := e.extractInt16Data(); err != nil {
					t.Fatal(err)
				}
			} else {
				e = newEncoder(nil, img, c.options())
				if err := e.extractImageData(); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.preprocess(); err != nil {
				t.Fatal(err)
			}
			numRes := e.numResolutions()
			if numRes != c.numRes {
				t.Fatalf("encoder settled on %d resolutions, the case asks for %d", numRes, c.numRes)
			}

			style, guard, steps := parseQCD(t, append([]byte{0xFF, 0x4F}, e.generateQCD()...))
			if style != 0 || len(steps) != 3*(numRes-1)+1 {
				t.Fatalf("QCD style %d with %d exponents, want style 0 with %d", style, len(steps), 3*(numRes-1)+1)
			}
			if guard > 2 {
				raised++
			}

			check := func(what string, coefs []int32, x0, y0, x1, y1 int) {
				stride := x1 - x0
				for r := 0; r < numRes; r++ {
					for b := 0; b < 3; b++ {
						if r == 0 && b > 0 {
							continue
						}
						mb := guard + int(steps[codestream.BandIndex(r, b)].Exponent) - 1
						if got := e.bandMb(r, b); got != mb {
							t.Errorf("res %d band %d: the packet writer counts empty bit-planes against Mb=%d, QCD declares %d", r, b, got, mb)
						}
						sb := tileBandGeom(x0, y0, x1, y1, numRes, r, b)
						for y := 0; y < sb.height(); y++ {
							for x := 0; x < sb.width(); x++ {
								v := int64(coefs[(sb.oy+y)*stride+sb.ox+x])
								if v < 0 {
									v = -v
								}
								if n := bits.Len64(uint64(v)); n > mb {
									t.Errorf("%s res %d band %d: a coefficient of magnitude %d needs %d bit-planes, QCD declares %d (%d guard bits, exponent %d)",
										what, r, b, v, n, mb, guard, steps[codestream.BandIndex(r, b)].Exponent)
									return
								}
							}
						}
					}
				}
			}
			if e.revTiles == nil {
				for ci := range e.componentData {
					w, h := e.planeDims(ci)
					check(fmt.Sprintf("component %d", ci), e.componentData[ci], 0, 0, w, h)
				}
				return
			}
			for idx, comps := range e.revTiles {
				for ci, coefs := range comps {
					x0, y0, x1, y1 := e.tileComponentBounds(idx, ci)
					check(fmt.Sprintf("tile %d component %d", idx, ci), coefs, x0, y0, x1, y1)
				}
			}
		})
	}
	// Some of these cases have to need more than the default, or the
	// measurement is never what decides the marker and the test above would
	// pass with it removed.
	if raised == 0 {
		t.Error("no case needed more than two guard bits: the set no longer exercises the measurement")
	}
}
