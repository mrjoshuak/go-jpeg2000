package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"testing"
)

// Lossless coding of full-range samples.
//
// A reversible codestream promises, in its QCD marker, how many magnitude
// bit-planes each subband occupies: M_b = G + ε_b − 1. The exponents this
// encoder wrote were not the standard's and nothing checked that the promise
// held, so content at both ends of the sample range could produce a file that
// declared fewer bit-planes than it carried. Part 1 files of that kind decoded
// to wrong samples with no error, here and through OpenJPEG; HT files were
// refused by OpenJPEG and OpenJPH. See reversible.go.

// openJPEGReversibleQCD is what OpenJPEG 2.5.4 writes in QCD for a lossless
// codestream: two guard bits and, per subband, the exponent listed. Each row
// is one run of
//
//	opj_compress -i SRC -o x.j2k -n NUMRES       (lossless is its default)
//	opj_dump -i x.j2k | grep -E 'numgbits|stepsizes'
//
// which for the third row prints
//
//	numgbits=2
//	stepsizes (m,e)=(0,8) (0,9) (0,9) (0,10) (0,9) (0,9) (0,10)
//
// SRC is a 64x64 PGM from scripts/mkpgm.py (seed 7) at maxval 255 or 65535, or
// the 16-bit one shifted down to maxval 1023 or 4095 for 10 and 12 bits. A
// three-component 8-bit PPM gives the 8-bit rows again: the reversible color
// transform does not enter the marker.
//
// The pattern is the standard's: the precision plus the gain ISO/IEC 15444-1
// Table E.1 gives the band's orientation — 0 for LL, 1 for HL and LH, 2 for
// HH — at every decomposition level.
var openJPEGReversibleQCD = []struct {
	prec, numRes int
	exps         []int
}{
	{8, 1, []int{8}},
	{8, 2, []int{8, 9, 9, 10}},
	{8, 3, []int{8, 9, 9, 10, 9, 9, 10}},
	{8, 6, []int{8, 9, 9, 10, 9, 9, 10, 9, 9, 10, 9, 9, 10, 9, 9, 10}},
	{10, 4, []int{10, 11, 11, 12, 11, 11, 12, 11, 11, 12}},
	{12, 5, []int{12, 13, 13, 14, 13, 13, 14, 13, 13, 14, 13, 13, 14}},
	{16, 1, []int{16}},
	{16, 3, []int{16, 17, 17, 18, 17, 17, 18}},
	{16, 6, []int{16, 17, 17, 18, 17, 17, 18, 17, 17, 18, 17, 17, 18, 17, 17, 18}},
}

// TestLosslessQCDMatchesOpenJPEG encodes an ordinary image at each precision
// and resolution count above and holds the QCD marker it writes to the one
// OpenJPEG writes: no quantization, two guard bits, the same exponents.
//
// The image is a ramp well inside the sample range, so nothing about it asks
// for more than the two guard bits; what is under test is the exponents. The
// ones this encoder used to write, precision + ⌊i/3⌋ over the subband's index
// in the marker, agree with these only for a single resolution.
func TestLosslessQCDMatchesOpenJPEG(t *testing.T) {
	for _, c := range openJPEGReversibleQCD {
		for _, ht := range []bool{false, true} {
			const w, h = 64, 64
			var img image.Image
			opts := &Options{Format: FormatJ2K, Lossless: true, HighThroughput: ht, NumResolutions: c.numRes}
			if c.prec == 8 {
				m := image.NewGray(image.Rect(0, 0, w, h))
				for i := range m.Pix {
					m.Pix[i] = uint8(96 + (i%w+i/w)/2)
				}
				img = m
			} else {
				// A 16-bit image, scaled to the precision by Options.Precision.
				m := image.NewGray16(image.Rect(0, 0, w, h))
				for i := 0; i < w*h; i++ {
					v := 24000 + 128*(i%w+i/w)
					m.Pix[2*i], m.Pix[2*i+1] = uint8(v>>8), uint8(v)
				}
				img = m
				if c.prec != 16 {
					opts.Precision = c.prec
				}
			}
			var buf bytes.Buffer
			if err := Encode(&buf, img, opts); err != nil {
				t.Fatalf("%d-bit, %d resolutions, HT %v: %v", c.prec, c.numRes, ht, err)
			}
			style, guard, steps := parseQCD(t, buf.Bytes())
			if style != 0 {
				t.Errorf("%d-bit, %d resolutions, HT %v: QCD style %d, want 0 (no quantization)", c.prec, c.numRes, ht, style)
			}
			if guard != 2 {
				t.Errorf("%d-bit, %d resolutions, HT %v: %d guard bits, OpenJPEG writes 2", c.prec, c.numRes, ht, guard)
			}
			got := make([]int, len(steps))
			for i, s := range steps {
				got[i] = int(s.Exponent)
			}
			if fmt.Sprint(got) != fmt.Sprint(c.exps) {
				t.Errorf("%d-bit, %d resolutions, HT %v: QCD exponents %v, OpenJPEG writes %v", c.prec, c.numRes, ht, got, c.exps)
			}
		}
	}
}

// adversarialPattern is the 16x16 arrangement an independent review found by
// search: with one end of the sample range where it is true and the other
// where it is false, the 5/3 lowpass of a highpass band grows one bit past the
// band's nominal range. Repeated across a larger image.
func adversarialPattern(x, y int) bool {
	const hx = "------+--+++--+-"
	const vy = "--+--+++++++--+-"
	x, y = x%16, y%16
	return y >= 2 && y <= 14 && (hx[x] == '+') == (vy[y] == '+')
}

// fullRangeCase is one lossless encode of content at the ends of its range.
type fullRangeCase struct {
	kind    string // gray8, gray16, rgb8, rgba16, int16x1 or int16x3
	content string // adversarial, lasttile, noise or binary
	w, h    int
	tile    image.Point // zero for untiled
	numRes  int
	ht      bool
}

func (c fullRangeCase) String() string {
	coder := "p1"
	if c.ht {
		coder = "ht"
	}
	return fmt.Sprintf("%s_%s_%s_%dx%d_t%dx%d_res%d", coder, c.kind, c.content, c.w, c.h, c.tile.X, c.tile.Y, c.numRes)
}

// shape returns the component count, precision and sample range of the kind.
func (c fullRangeCase) shape() (comps, prec, lo, hi int) {
	switch c.kind {
	case "gray8":
		return 1, 8, 0, 255
	case "gray16":
		return 1, 16, 0, 65535
	case "rgb8":
		return 3, 8, 0, 255
	case "rgba16":
		return 4, 16, 0, 65535
	case "int16x1":
		return 1, 16, -32768, 32767
	default: // int16x3
		return 3, 16, -32768, 32767
	}
}

// planes builds the samples.
//
//   - adversarial: the pattern above, with the second component inverted so
//     that the reversible color transform's differences are full range too;
//   - lasttile: the same, but only in the bottom-right quarter, the rest at the
//     low end — the coefficients that need the bit-planes are then in the last
//     tile only, which a measurement of the first would miss;
//   - noise: uniform over the whole range;
//   - binary: each sample at one end of the range or the other, at random.
//
// A fourth component is alpha and is held at the top of the range.
func (c fullRangeCase) planes() [][]int {
	comps, _, lo, hi := c.shape()
	seed := uint32(99 + c.numRes)
	rnd := func() uint32 { seed = seed*1664525 + 1013904223; return seed >> 8 }
	out := make([][]int, comps)
	for ci := range out {
		out[ci] = make([]int, c.w*c.h)
	}
	for i := 0; i < c.w*c.h; i++ {
		x, y := i%c.w, i/c.w
		for ci := 0; ci < comps; ci++ {
			v := lo
			switch c.content {
			case "adversarial", "lasttile":
				on := adversarialPattern(x, y)
				if ci == 1 {
					on = !on
				}
				if c.content == "lasttile" && (x < c.w/2 || y < c.h/2) {
					on = false
				}
				if on {
					v = hi
				}
			case "noise":
				v = lo + int(rnd()%uint32(hi-lo+1))
			default: // binary
				if rnd()&1 == 1 {
					v = hi
				}
			}
			if ci == 3 {
				v = hi
			}
			out[ci][i] = v
		}
	}
	return out
}

func (c fullRangeCase) options() *Options {
	return &Options{
		Format: FormatJ2K, Lossless: true, HighThroughput: c.ht,
		NumResolutions: c.numRes, TileSize: c.tile,
	}
}

// image returns the samples as the image type the encoder takes for the kind,
// or as an Int16Image for the signed kinds.
func (c fullRangeCase) image(planes [][]int) (image.Image, *Int16Image) {
	switch c.kind {
	case "gray8":
		m := image.NewGray(image.Rect(0, 0, c.w, c.h))
		for i, v := range planes[0] {
			m.Pix[i] = uint8(v)
		}
		return m, nil
	case "gray16":
		m := image.NewGray16(image.Rect(0, 0, c.w, c.h))
		for i, v := range planes[0] {
			m.Pix[2*i], m.Pix[2*i+1] = uint8(v>>8), uint8(v)
		}
		return m, nil
	case "rgb8":
		m := &opaqueRGB{w: c.w, h: c.h, pix: make([]uint8, 3*c.w*c.h)}
		for ci := 0; ci < 3; ci++ {
			for i, v := range planes[ci] {
				m.pix[3*i+ci] = uint8(v)
			}
		}
		return m, nil
	case "rgba16":
		m := image.NewRGBA64(image.Rect(0, 0, c.w, c.h))
		for ci := 0; ci < 4; ci++ {
			for i, v := range planes[ci] {
				m.Pix[8*i+2*ci], m.Pix[8*i+2*ci+1] = uint8(v>>8), uint8(v)
			}
		}
		return m, nil
	}
	m := &Int16Image{Width: c.w, Height: c.h}
	for _, p := range planes {
		comp := make([]int16, len(p))
		for i, v := range p {
			comp[i] = int16(v)
		}
		m.Components = append(m.Components, comp)
	}
	return nil, m
}

// roundTrip encodes the case and decodes it again through the public API.
func (c fullRangeCase) roundTrip(t *testing.T, planes [][]int) [][]int {
	t.Helper()
	img, signed := c.image(planes)
	var buf bytes.Buffer
	if signed != nil {
		if err := EncodeInt16(&buf, signed, c.options()); err != nil {
			t.Fatalf("EncodeInt16: %v", err)
		}
		dec, err := DecodeInt16(bytes.NewReader(buf.Bytes()))
		if err != nil {
			t.Fatalf("DecodeInt16: %v", err)
		}
		out := make([][]int, len(dec.Components))
		for ci, comp := range dec.Components {
			out[ci] = make([]int, len(comp))
			for i, v := range comp {
				out[ci][i] = int(v)
			}
		}
		return out
	}
	if err := Encode(&buf, img, c.options()); err != nil {
		t.Fatalf("Encode: %v", err)
	}
	dec, err := Decode(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	return decodedPlanes(t, dec, len(planes))
}

// fullRangeCases is the set both tests of full-range content run over: every
// sample kind under both block coders, with
//
//   - the reported case, the adversarial pattern at 16x16, at every resolution
//     count (it failed at three);
//   - 8x8 at two resolutions, where three components failed first;
//   - uniform noise over the whole range at one to six resolutions, untiled and
//     in 20x13 tiles, which put tiles at odd origins;
//   - samples at the two ends at random, at the default six resolutions on a
//     33x31 image;
//   - the adversarial pattern confined to the last of four tiles.
func fullRangeCases() []fullRangeCase {
	var out []fullRangeCase
	for _, kind := range []string{"gray8", "gray16", "rgb8", "rgba16", "int16x1", "int16x3"} {
		for _, ht := range []bool{false, true} {
			for numRes := 1; numRes <= 6; numRes++ {
				// The HT path holds the resolution count to what a 16x16 tile
				// can carry, which is five.
				if !ht || numRes <= 5 {
					out = append(out, fullRangeCase{kind, "adversarial", 16, 16, image.Point{}, numRes, ht})
				}
				out = append(out, fullRangeCase{kind, "noise", 48, 40, image.Point{}, numRes, ht})
				if !ht || numRes <= 5 {
					out = append(out, fullRangeCase{kind, "noise", 48, 40, image.Pt(20, 13), numRes, ht})
				}
			}
			out = append(out,
				fullRangeCase{kind, "adversarial", 8, 8, image.Point{}, 2, ht},
				fullRangeCase{kind, "binary", 8, 8, image.Point{}, 2, ht},
				fullRangeCase{kind, "binary", 33, 31, image.Point{}, 6, ht},
				fullRangeCase{kind, "lasttile", 32, 32, image.Pt(16, 16), 3, ht},
			)
		}
	}
	return out
}

// TestLosslessFullRangeRoundTripsExactly encodes each case losslessly and
// requires the decode to return every sample.
//
// This is a round trip, and the decoder is this library's. It is here because
// the Part 1 failure is one a round trip does see: the reported case came back
// with 181 of 256 samples wrong from this decoder, as it did from OpenJPEG.
// The HT failure it does not see — this decoder read those files exactly while
// both references refused them — which is what
// TestLosslessQCDDeclaresEveryBitPlane and the gate's reference decodes are
// for.
//
// Under the race detector it is one case in five, of every kind of image and of
// samples and both block coders. The encoder shares its blocks among goroutines in
// the same way for each; what that build still holds is that they share nothing
// unguarded, and that pooled buffers overwritten at their return change no
// sample. Every case is encoded without it.
func TestLosslessFullRangeRoundTripsExactly(t *testing.T) {
	for i, c := range fullRangeCases() {
		if underRaceDetector && i%5 != 0 {
			continue
		}
		c := c
		t.Run(c.String(), func(t *testing.T) {
			want := c.planes()
			got := c.roundTrip(t, want)
			if len(got) != len(want) {
				t.Fatalf("decoded %d components, want %d", len(got), len(want))
			}
			for ci := range want {
				wrong := 0
				for i := range want[ci] {
					if got[ci][i] != want[ci][i] {
						wrong++
					}
				}
				if wrong > 0 {
					t.Errorf("component %d: %d of %d samples differ after a lossless round trip", ci, wrong, len(want[ci]))
				}
			}
		})
	}
}
