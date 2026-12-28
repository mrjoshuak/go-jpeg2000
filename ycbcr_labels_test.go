package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// An image.YCbCr says what its samples are by its type: defect 188.
//
// Encode stored the red, green and blue it made of the image and wrote
// whichever label the caller asked for. Under ColorSpaceSYCC that was RGB in
// a file that says sYCC, which every reader converts once more: a photograph
// came back a mean of 59 counts from itself, by Decode and by opj_decompress.
// Under e-sYCC, YCbCr(2), YCbCr(3), both YPbPr, CMY and e-sRGB it was the same
// RGB under a label as false.
//
// What is held here: under ColorSpaceSYCC the file holds the image's own Y,
// Cb and Cr, which Decode returns exactly and which opj_decompress converts
// to the image's colors; and under every label but that one and
// ColorSpaceSRGB, a JP2 file of an image.YCbCr is refused by name.

// yccPhotograph returns an image.YCbCr with the look of a photograph, three
// colors that go up and down together over smooth light and some grain, as a
// JPEG decoder hands one over: the Y, Cb and Cr of each pixel by
// color.RGBToYCbCr, and for a subsampled ratio the mean of the chroma each
// sample covers.
func yccPhotograph(w, h int, ratio image.YCbCrSubsampleRatio) *image.YCbCr {
	m := image.NewYCbCr(image.Rect(0, 0, w, h), ratio)
	sum := make([][3]int, len(m.Cb))
	for i := 0; i < w*h; i++ {
		x, y := i%w, i/w
		light := 128 + 90*math.Sin(float64(x)/9)*math.Cos(float64(y)/7) + float64(lossyTestSample(x, y, 0, w, h, 24))
		r := uint8(min(max(light+20*math.Sin(float64(x+y)/23), 0), 255))
		g := uint8(min(max(light, 0), 255))
		b := uint8(min(max(light-25*math.Cos(float64(x-y)/19), 0), 255))
		yy, cb, cr := color.RGBToYCbCr(r, g, b)
		m.Y[m.YOffset(x, y)] = yy
		c := m.COffset(x, y)
		sum[c][0] += int(cb)
		sum[c][1] += int(cr)
		sum[c][2]++
	}
	for i, s := range sum {
		m.Cb[i], m.Cr[i] = uint8((s[0]+s[2]/2)/s[2]), uint8((s[1]+s[2]/2)/s[2])
	}
	return m
}

// opjPicture returns the picture opj_decompress makes of a JP2 file, as 8-bit
// red, green and blue: asked for the image and not for a component, it
// converts a file labeled sYCC to RGB by its own conversion.
func opjPicture(t *testing.T, tool string, file []byte) (w, h int, rgb []int) {
	t.Helper()
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in.jp2"), filepath.Join(dir, "out.ppm")
	if err := os.WriteFile(in, file, 0o644); err != nil {
		t.Fatal(err)
	}
	text, err := exec.Command(tool, "-i", in, "-o", out).CombinedOutput()
	if err != nil {
		t.Fatalf("opj_decompress: %v\n%s", err, text[max(0, len(text)-600):])
	}
	w, h, chans, maxv, rgb := readOracleRaster(t, out)
	if chans != 3 || maxv != 255 {
		t.Fatalf("opj_decompress wrote %d channels of maxval %d, and an sYCC file is 8-bit RGB to it", chans, maxv)
	}
	return w, h, rgb
}

// TestOpenJPEGShowsAnImageYCbCrWrittenUnderSYCCInItsColors writes an
// image.YCbCr under ColorSpaceSYCC, losslessly. Decode returns its Y, Cb and
// Cr, every sample, on the image's own grid. opj_decompress 2.5.4, shown the
// file as it is, converts it by its own sYCC conversion to the image's colors:
// each red, green and blue is within one count of what color.YCbCrToRGB makes
// of the pixel, one count being what the two conversions round apart by.
//
// Before, the file under this label held RGB and both readers converted that
// again: a mean of 59 counts off on a photograph, and up to 156.
//
// The half with opj_decompress is a subtest, which skips where OpenJPEG is not
// installed; what Decode returns is checked everywhere.
func TestOpenJPEGShowsAnImageYCbCrWrittenUnderSYCCInItsColors(t *testing.T) {
	sources := []struct {
		name string
		src  *image.YCbCr
		ht   bool
	}{
		{"a photograph at 4:4:4", yccPhotograph(64, 48, image.YCbCrSubsampleRatio444), false},
		{"a photograph at 4:2:2", yccPhotograph(64, 48, image.YCbCrSubsampleRatio422), false},
		{"a photograph at 4:2:0", yccPhotograph(64, 48, image.YCbCrSubsampleRatio420), false},
		{"a photograph of 13x7 at 4:2:0", yccPhotograph(13, 7, image.YCbCrSubsampleRatio420), false},
		{"a photograph at 4:2:0, HT", yccPhotograph(64, 48, image.YCbCrSubsampleRatio420), true},
		{"noise in every plane at 4:4:4", yccImageOf(image.Rect(0, 0, 32, 24), image.YCbCrSubsampleRatio444), false},
		{"noise in every plane at 4:2:0", yccImageOf(image.Rect(0, 0, 32, 24), image.YCbCrSubsampleRatio420), false},
		{"noise from an even corner at 4:2:0", yccImageOf(image.Rect(4, 2, 36, 26), image.YCbCrSubsampleRatio420), false},
	}
	files := make([][]byte, len(sources))
	for i, s := range sources {
		// Decode: the planes, exactly.
		var buf bytes.Buffer
		if err := Encode(&buf, s.src, &Options{Format: FormatJP2, Lossless: true, ColorSpace: ColorSpaceSYCC, HighThroughput: s.ht}); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		files[i] = buf.Bytes()
		if enum, ok := colrEnumeration(files[i]); !ok || enum != 18 {
			t.Fatalf("%s: the file holds EnumCS %d, want 18", s.name, enum)
		}
		back := decodeBytes(t, files[i])
		got, ok := back.(*image.YCbCr)
		if !ok {
			t.Fatalf("%s: Decode returns a %T, want *image.YCbCr", s.name, back)
		}
		b := s.src.Bounds()
		if got.SubsampleRatio != s.src.SubsampleRatio || got.Bounds().Dx() != b.Dx() || got.Bounds().Dy() != b.Dy() {
			t.Fatalf("%s: Decode returns %v of %v, want %v of %dx%d", s.name, got.SubsampleRatio, got.Bounds(), s.src.SubsampleRatio, b.Dx(), b.Dy())
		}
		for p := 0; p < b.Dx()*b.Dy(); p++ {
			x, y := p%b.Dx(), p/b.Dx()
			if g, w := got.YCbCrAt(x, y), s.src.YCbCrAt(b.Min.X+x, b.Min.Y+y); g != w {
				t.Fatalf("%s: Decode returns %v at (%d,%d), and the image has %v", s.name, g, x, y, w)
			}
		}
	}

	// OpenJPEG: the file as it is, to the image's colors.
	t.Run("OpenJPEG", func(t *testing.T) {
		tool := openJPEG(t)
		for i, s := range sources {
			b := s.src.Bounds()
			w, h, rgb := opjPicture(t, tool, files[i])
			if w != b.Dx() || h != b.Dy() {
				t.Fatalf("%s: opj_decompress returns %dx%d, want %dx%d", s.name, w, h, b.Dx(), b.Dy())
			}
			differ, worst := 0, 0
			for p := 0; p < w*h; p++ {
				px := s.src.YCbCrAt(b.Min.X+p%w, b.Min.Y+p/w)
				r, g, bl := color.YCbCrToRGB(px.Y, px.Cb, px.Cr)
				for c, want := range []uint8{r, g, bl} {
					d := rgb[3*p+c] - int(want)
					if d != 0 {
						differ++
					}
					worst = max(worst, d, -d)
				}
			}
			if worst > 1 {
				t.Errorf("%s: opj_decompress shows %d of %d samples another color than the image's, by up to %d: want within 1", s.name, differ, 3*w*h, worst)
			}
		}
	})
}

// TestEncodeRefusesAnImageYCbCrUnderAnyOtherLabel goes through every value
// Options.ColorSpace has, the list TestEveryColorSpaceIsOnOneSideOfTheColorTransform
// holds to the constants declared. A JP2 file of an image.YCbCr or
// image.NYCbCrA is written with no label, ColorSpaceUnknown and ColorSpaceSYCC,
// which store its planes and say sYCC, and with ColorSpaceSRGB, which stores
// the RGB of its colors and says sRGB. Under every other it is refused, and
// nothing is written: in the words about the image's type where the label is
// one a JP2 file of some image takes, and where it is one no file is written
// with, in the words any image gets.
//
// A raw codestream writes no label, and holds the RGB whatever is asked.
func TestEncodeRefusesAnImageYCbCrUnderAnyOtherLabel(t *testing.T) {
	alpha := image.NewNYCbCrA(image.Rect(0, 0, 13, 7), image.YCbCrSubsampleRatio422)
	yccNoise(188, alpha.Y, alpha.Cb, alpha.Cr, alpha.A)
	images := map[string]image.Image{
		"4:4:4":               yccImageOf(image.Rect(0, 0, 13, 7), image.YCbCrSubsampleRatio444),
		"4:2:0":               yccImageOf(image.Rect(0, 0, 13, 7), image.YCbCrSubsampleRatio420),
		"4:2:2 with an alpha": alpha,
	}
	rgb, _, _ := lossyTestImage("rgb8", 13, 7)
	written := map[ColorSpace]uint32{ColorSpaceUnspecified: 18, ColorSpaceUnknown: 18, ColorSpaceSYCC: 18, ColorSpaceSRGB: 16}
	for _, l := range transformLabels {
		for shape, img := range images {
			for _, lossless := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/%s/lossless %t", l.name, shape, lossless), func(t *testing.T) {
					o := Options{Format: FormatJP2, Lossless: lossless, ColorSpace: l.label, Precision: l.precision}
					var buf bytes.Buffer
					err := Encode(&buf, img, &o)
					if enum, ok := written[l.label]; ok {
						if err != nil {
							t.Fatal(err)
						}
						if got, _ := colrEnumeration(buf.Bytes()); got != enum {
							t.Errorf("the file holds EnumCS %d, want %d", got, enum)
						}
						return
					}
					// A label that an image of three colors takes, or that takes an
					// image of another shape, is refused for what this image is.
					var plain bytes.Buffer
					if byType := Encode(&plain, rgb, &o) == nil || l.label == ColorSpaceGray || l.label == ColorSpaceBilevel || l.label == ColorSpaceCMYK; byType {
						requireRefused(t, err, &buf, "on an image.YCbCr", "its samples are sYCC by its type", "ColorSpaceSYCC", "ColorSpaceSRGB")
					} else {
						requireRefused(t, err, &buf)
					}

					// A raw codestream has no label to be false.
					o.Format = FormatJ2K
					if err := Encode(&buf, img, &o); err != nil {
						t.Fatalf("as a raw codestream: %v", err)
					}
					if got := transformByte(t, buf.Bytes()); got != 1 {
						t.Errorf("the raw codestream has the transform field at %d, and it holds RGB", got)
					}
				})
			}
		}
	}
	// ColorSpaceSYCC is for the planes, which are 8 bits.
	for _, precision := range []int{5, 10, 12} {
		var buf bytes.Buffer
		err := Encode(&buf, images["4:2:0"], &Options{Format: FormatJP2, Lossless: true, ColorSpace: ColorSpaceSYCC, Precision: precision})
		requireRefused(t, err, &buf, fmt.Sprintf("on an image.YCbCr at %d bits", precision), "ColorSpaceSYCC", "ColorSpaceSRGB")
	}
}
