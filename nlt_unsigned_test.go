package jpeg2000

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// TestNLTOverAnUnsignedComponentChangesNothing puts an NLT segment of type 3 in
// files of unsigned components, and requires each decode to answer as it does
// without: the same samples, or the same refusal. ISO/IEC 15444-2 K.2.3 has
// type 3 change a sample only where it is negative, and its NOTE 2 calls that
// "intentionally the identity transformation for unsigned components". The files
// of 8 and 12 bits are OpenJPEG's, which ignores the segment.
func TestNLTOverAnUnsignedComponentChangesNothing(t *testing.T) {
	gray16 := image.NewGray16(image.Rect(0, 0, 32, 32))
	for i := range gray16.Pix {
		gray16.Pix[i] = uint8(i * 151)
	}
	var buf bytes.Buffer
	if err := Encode(&buf, gray16, &Options{Format: FormatJ2K, Lossless: true, NumResolutions: 3}); err != nil {
		t.Fatal(err)
	}
	top := make([]int32, 16)
	for i := range top {
		top[i] = int32(i-8) << 28 // black to white, at 32 bits
	}
	deep := rangeSpec{prec: 32, guard: 3, bands: [][][]int32{{top}}}

	for _, f := range []struct {
		name string
		bits byte
		cs   []byte
	}{
		{"8 bits", 8, readOracle(t, "blocks16.j2k")},
		{"12 bits", 12, readOracle(t, "depth12-gray.j2k")},
		{"16 bits", 16, buf.Bytes()},
		{"32 bits", 32, deep.codestream(nil)},
	} {
		// Cnlt for every component, and BDnlt equal to Ssiz.
		with := inMainHeader(t, f.cs, segment(codestream.NLT, 0xFF, 0xFF, f.bits-1, 3))
		for _, e := range []areaEntry{areaImage, areaCost, areaFloat, areaInt16, areaHalf, {"the progressive decoder",
			func(cs []byte, _ *Config) (areaPlanes, error) {
				img, err := progressiveWhole(cs)
				if err != nil {
					return areaPlanes{}, err
				}
				return planesOf(img.Width, img.Height, img.Components), nil
			}}} {
			for _, cfg := range []*Config{nil, {QualityLayers: 1}} {
				want, werr := e.decode(f.cs, cfg)
				got, err := e.decode(with, cfg)
				name := f.name + ", " + e.name
				if fmt.Sprint(err) != fmt.Sprint(werr) {
					t.Errorf("%s: %v with the segment and %v without", name, err, werr)
					continue
				}
				requireAreaPlanes(t, name, got, want)
			}
		}
	}
}

// TestNLTOverEachSignAndDepth declares an NLT segment of type 3 over a component
// of each sign and of every depth a SIZ segment holds (1 to 38, ISO/IEC 15444-1
// Table A.11), and with a BDnlt that is not its Ssiz, which K.2.3 does not allow.
//
// Unsigned, the segment changes nothing. Signed, it maps words to samples at any
// width: those of 16 and 32 bits are taken for floats, and any other is refused
// by name by the one decode that would return it.
func TestNLTOverEachSignAndDepth(t *testing.T) {
	entries := []areaEntry{areaImage, areaFloat, areaInt16, areaHalf}
	for bits := 1; bits <= 38; bits++ {
		for _, signed := range []bool{false, true} {
			band := make([]int32, 16)
			for i := range band {
				// Half the range, so that the most of 32 bits fits 31 bit-planes.
				band[i] = int32(i-8) << uint(max(min(bits, 32)-5, 0))
			}
			s := rangeSpec{prec: bits, signed: signed, guard: 2, bands: [][][]int32{{band}}}
			cs := s.codestream(nil)
			ssiz := byte(bits - 1)
			if signed {
				ssiz |= 0x80
			}
			with := func(bdnlt byte) []byte {
				return inMainHeader(t, cs, segment(codestream.NLT, 0xFF, 0xFF, bdnlt, 3))
			}
			for _, e := range entries {
				name := fmt.Sprintf("%d bits, signed %v, %s", bits, signed, e.name)
				got, err := e.decode(with(ssiz), nil)
				switch {
				case !signed:
					want, werr := e.decode(cs, nil)
					if fmt.Sprint(err) != fmt.Sprint(werr) {
						t.Errorf("%s: %v with the segment and %v without", name, err, werr)
					} else {
						requireAreaPlanes(t, name, got, want)
					}
				case e.name == areaHalf.name && bits == 16:
					for i, v := range s.want()[0] {
						if w := wordHalf(v); err != nil || got.planes[0][i] != float64(w) {
							t.Errorf("%s: %v; sample %d is not %04x", name, err, i, w)
							break
						}
					}
				case e.name == areaFloat.name && (bits == 16 || bits == 32):
					for i, v := range s.want()[0] {
						w := wordFloat(v)
						if bits == 16 {
							w = halfToFloat32(wordHalf(v))
						}
						same := err == nil && (got.planes[0][i] == float64(w) || got.planes[0][i] != got.planes[0][i] && w != w)
						if !same {
							t.Errorf("%s: %v; sample %d is not %v", name, err, i, w)
							break
						}
					}
				case e.name == areaFloat.name:
					if !errors.Is(err, ErrUnsupportedFeature) {
						t.Errorf("%s: %v, want ErrUnsupportedFeature", name, err)
					}
				case err == nil:
					t.Errorf("%s: decoded; it returns no such samples", name)
				}
				for _, other := range []byte{ssiz ^ 0x80, ssiz ^ 1} {
					if _, err := e.decode(with(other), nil); err == nil || errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), "K.2.3") {
						t.Errorf("%s, BDnlt %02x: %v, want it refused as malformed by K.2.3", name, other, err)
					}
				}
			}
		}
	}
}

// TestSamplesUnderAnNLTAreHeldToTheirRange has the progressive decoder return every
// sample of a component inside its range, as its comment says, at each width it
// reads under an NLT segment of type 3, from coefficients that pass both ends. Of
// one signed bit it returned 7 and -8 for 0 and -1 (record 231).
//
// They are the samples of the file without the segment, which DecodeFloat returns
// too, but for the signed ones of 16 bits: those are the words of halves, and one
// past the range is that of the largest finite half and not the end of the width.
func TestSamplesUnderAnNLTAreHeldToTheirRange(t *testing.T) {
	const finite = 0x7BFF // 65504
	for bits := 1; bits <= 24; bits++ {
		half := int32(1) << uint(bits-1)
		ends := []int32{0, -1, half - 1, half, half + 1, 2*half - 1, 2 * half, 5 * half, -half + 1, -half, -half - 1, -half - 2, -2 * half, -2*half - 1, -5 * half, 1}
		steps := []int32{0, 1, -1, 2, -2, 3, -3, 63, -63, 64, -64, 100, -100, 127, -127, 10} // of 2^(bits-1)
		for _, signed := range []bool{false, true} {
			for _, f := range []struct {
				name string
				cs   []byte
			}{
				{"5/3", rangeSpec{prec: bits, signed: signed, guard: 2, bands: [][][]int32{{ends}}}.codestream(nil)},
				{"9/7", rangeSpec{prec: bits, signed: signed, guard: 7, bands: [][][]int32{{steps}}}.codestream([]uint16{1 << 11})},
			} {
				name := fmt.Sprintf("%s, %d bits, signed %v", f.name, bits, signed)
				ssiz, lo, hi := byte(bits-1), float32(0), float32(2*half-1)
				if signed {
					ssiz, lo, hi = ssiz|0x80, float32(-half), float32(half-1)
				}
				want, err := DecodeFloat(bytes.NewReader(f.cs))
				if err != nil {
					t.Fatalf("%s, without the segment: DecodeFloat: %v", name, err)
				}
				plain, err := progressiveWhole(f.cs)
				if err != nil {
					t.Fatalf("%s, without the segment: %v", name, err)
				}
				if !sameImage(plain, want) {
					t.Errorf("%s, without the segment: the progressive decoder has %v and DecodeFloat %v", name, plain.Components[0], want.Components[0])
				}
				got, err := progressiveWhole(inMainHeader(t, f.cs, segment(codestream.NLT, 0xFF, 0xFF, ssiz, 3)))
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if got.BitDepth != bits || got.Signed != signed {
					t.Errorf("%s: the image is of %d bits, signed %v", name, got.BitDepth, got.Signed)
				}
				low, high := false, false // samples at the ends of the range
				for i, v := range got.Components[0] {
					w := want.Components[0][i]
					low, high = low || w == lo, high || w == hi
					if signed && bits == 16 {
						// A whole lossless decode keeps a word of the width.
						if kept := f.name == "5/3" && ends[i] >= -half && ends[i] < half; !kept {
							w = max(-finite-1, min(w, finite))
						}
					}
					if v != w || v < lo || v > hi {
						t.Errorf("%s: sample %d is %v, want %v, in %v to %v", name, i, v, w, lo, hi)
					}
				}
				if !low || !high {
					t.Errorf("%s: the file reaches the low end %v and the high end %v, want both", name, low, high)
				}
			}
		}
	}
}
