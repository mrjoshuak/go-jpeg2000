package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"testing"
)

// Decode then Encode at the file's depth.
//
// Decode returns an 8-bit image, or a 16-bit one for a file deeper than 8
// bits. A sample s of a file of p bits comes back as s * (2^n - 1) / (2^p -
// 1), truncated, n being 8 or 16. That is OpenJPEG's own scaling
// (scale_component_up in its convert.c, opj_decompress -p 8S and -p 16S), and
// the gate holds Decode to it at every depth. Options.Precision takes such an
// image back down to p bits, and what it writes has to be s again: OpenJPEG's
// scaling down is the shift v >> (n - p), and its pair returns every sample
// of every depth.
//
// The encoder used to divide where OpenJPEG shifts, v * (2^p - 1) / (2^n -
// 1) truncated. Scaled up and truncated, a sample is short of the whole
// number that divides back exactly unless 2^p - 1 divides 2^n - 1, so at 3
// bits, 5 to 7 and 9 to 15 the file came back with most of its samples one
// count low: 698 to 958 of 960 on one component through OpenJPEG at both
// ends, and as many in proportion on three and four.

// scaledUp returns sample s of a p-bit file as Decode returns it. The
// product passes 2^31 at 16 bits, so it is formed in 64.
func scaledUp(s, p int) int {
	n := 8
	if p > 8 {
		n = 16
	}
	return int(int64(s) * (1<<n - 1) / (1<<p - 1))
}

// TestPrecisionScalesBackWhatDecodeScaledUp encodes, at each depth from 1 to
// 16 bits, the image Decode returns for a file holding every value the depth
// has, with Options.Precision at that depth, and reads back what the file
// holds. One component and three: a three-component file decodes to an
// image with an alpha channel at its maximum, and that is encoded as a
// fourth component, which has to hold the depth's maximum.
//
// The file is read back by this package's planar decode, which returns each
// sample as it was coded. The gate makes the same round trip with OpenJPEG at
// both ends, from files opj_compress wrote and with opj_decompress reading
// what Encode wrote.
func TestPrecisionScalesBackWhatDecodeScaledUp(t *testing.T) {
	for p := 1; p <= 16; p++ {
		values := 1 << p
		total := max(values, 256)
		w := 16
		if total > 256 {
			w = 256
		}
		h := total / w
		// Channel c holds the depth's values in its own order, so that a
		// channel taken for another is seen.
		sample := func(c, i int) int { return (i*(2*c+1) + c*5) % values }

		for _, comps := range []int{1, 3} {
			t.Run(fmt.Sprintf("%d bits, %d components", p, comps), func(t *testing.T) {
				var img image.Image
				switch {
				case comps == 1 && p <= 8:
					m := image.NewGray(image.Rect(0, 0, w, h))
					for i := 0; i < w*h; i++ {
						m.Pix[i] = uint8(scaledUp(sample(0, i), p))
					}
					img = m
				case comps == 1:
					m := image.NewGray16(image.Rect(0, 0, w, h))
					for i := 0; i < w*h; i++ {
						v := scaledUp(sample(0, i), p)
						m.Pix[2*i], m.Pix[2*i+1] = uint8(v>>8), uint8(v)
					}
					img = m
				case p <= 8:
					m := image.NewRGBA(image.Rect(0, 0, w, h))
					for i := 0; i < w*h; i++ {
						for c := 0; c < 3; c++ {
							m.Pix[4*i+c] = uint8(scaledUp(sample(c, i), p))
						}
						m.Pix[4*i+3] = 0xff
					}
					img = m
				default:
					m := image.NewRGBA64(image.Rect(0, 0, w, h))
					for i := 0; i < w*h; i++ {
						for c := 0; c < 3; c++ {
							v := scaledUp(sample(c, i), p)
							m.Pix[8*i+2*c], m.Pix[8*i+2*c+1] = uint8(v>>8), uint8(v)
						}
						m.Pix[8*i+6], m.Pix[8*i+7] = 0xff, 0xff
					}
					img = m
				}

				var buf bytes.Buffer
				if err := Encode(&buf, img, &Options{Format: FormatJ2K, Lossless: true, Precision: p}); err != nil {
					t.Fatal(err)
				}
				got := planes(t, buf.Bytes())
				if got.BitDepth != p || got.Width != w || got.Height != h {
					t.Fatalf("the file is %dx%d at %d bits, want %dx%d at %d", got.Width, got.Height, got.BitDepth, w, h, p)
				}
				wantComps := comps
				if comps == 3 {
					wantComps = 4
				}
				if len(got.Components) != wantComps {
					t.Fatalf("the file has %d components, want %d", len(got.Components), wantComps)
				}
				for c := 0; c < wantComps; c++ {
					low := 0
					for i, v := range got.Components[c] {
						want := values - 1 // the alpha Decode adds, at the depth's maximum
						if c < comps {
							want = sample(c, i)
						}
						if v != float32(want) {
							if low == 0 {
								t.Errorf("component %d: sample %d is %v in the file, it was %d before Decode scaled it up", c, i, v, want)
							}
							low++
						}
					}
					if low != 0 {
						t.Errorf("component %d: %d of %d samples are not the ones scaled up", c, low, w*h)
					}
				}

				// And the file decodes to the image it was made from, so the
				// round trip can be made again and loses nothing the second time.
				back, err := Decode(bytes.NewReader(buf.Bytes()))
				if err != nil {
					t.Fatal(err)
				}
				if !samePix(img, back) {
					t.Errorf("Decode of the re-encoded file returns %T with other samples than the %T it was encoded from", back, img)
				}
			})
		}
	}
}

// samePix reports whether two images are of the same type and hold the same
// bytes. The image types here are stored without padding between rows.
func samePix(a, b image.Image) bool {
	switch x := a.(type) {
	case *image.Gray:
		y, ok := b.(*image.Gray)
		return ok && bytes.Equal(x.Pix, y.Pix)
	case *image.Gray16:
		y, ok := b.(*image.Gray16)
		return ok && bytes.Equal(x.Pix, y.Pix)
	case *image.RGBA:
		y, ok := b.(*image.RGBA)
		return ok && bytes.Equal(x.Pix, y.Pix)
	case *image.RGBA64:
		y, ok := b.(*image.RGBA64)
		return ok && bytes.Equal(x.Pix, y.Pix)
	}
	return false
}

// TestDecodeThenEncodeReturnsOpenJPEGsSamples makes the round trip from two
// files opj_compress wrote at depths the image types do not have: three
// components of 5 bits, and one of 12 (testdata/README). Each is decoded,
// the image encoded at the depth DecodeMetadata reports, and the file read
// back. Its samples have to be the ones OpenJPEG was given, which the files
// hold exactly.
func TestDecodeThenEncodeReturnsOpenJPEGsSamples(t *testing.T) {
	const w, h = 16, 12
	for _, c := range []struct {
		file   string
		depth  int
		comps  int
		sample func(c, i int) int
	}{
		{"depth5-rgb.j2k", 5, 3, func(c, i int) int { return (i*7 + c*11) % 32 }},
		{"depth12-gray.j2k", 12, 1, func(c, i int) int { return (i*173 + 29) % 4096 }},
	} {
		t.Run(c.file, func(t *testing.T) {
			cs := readOracle(t, c.file)
			same := func(what string, f *FloatImage) {
				t.Helper()
				if f.Width != w || f.Height != h || f.BitDepth != c.depth || len(f.Components) < c.comps {
					t.Fatalf("%s: %dx%d at %d bits with %d components", what, f.Width, f.Height, f.BitDepth, len(f.Components))
				}
				differ := 0
				for k := 0; k < c.comps; k++ {
					for i, v := range f.Components[k] {
						if v != float32(c.sample(k, i)) {
							differ++
						}
					}
				}
				if differ != 0 {
					t.Errorf("%s: %d of %d samples are not the ones OpenJPEG was given", what, differ, c.comps*w*h)
				}
			}
			same("OpenJPEG's file", planes(t, cs))

			meta, err := DecodeMetadata(bytes.NewReader(cs))
			if err != nil {
				t.Fatal(err)
			}
			img, err := Decode(bytes.NewReader(cs))
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			if err := Encode(&buf, img, &Options{Format: FormatJ2K, Lossless: true, Precision: meta.BitsPerComponent[0]}); err != nil {
				t.Fatal(err)
			}
			same("the file decoded and encoded again", planes(t, buf.Bytes()))
		})
	}
}
