package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
	"testing"
)

// srgbEncode is the sRGB transfer function of IEC 61966-2-1, which PIMA 7667
// Equations 2a to 2c repeat for e-sRGB: linear to non-linear.
func srgbEncode(y float64) float64 {
	if y <= 0.0031308 {
		return 12.92 * y
	}
	return 1.055*math.Pow(y, 1/2.4) - 0.055
}

// TestESRGBIsConvertedAsPIMA7667Defines holds defect 91 to the standard's own
// figures. PIMA 7667:2001, under its Equation 4, tabulates the e-sRGB10,
// e-sRGB12 and e-sRGB16 encodings of nine neutral patches of linear luminance
// Y. Each patch, as all three channels, has to come back as the sRGB encoding
// of its Y, round((2^n - 1) * f(Y)) with f the sRGB transfer function: the
// table's codes are rounded to whole counts, each worth about two at the
// output, so within two. White is exact, as is black: 3576 and 1536 at 12
// bits are 4095 and 0, where the old mapping returned 3795 for white.
//
// No oracle here converts e-sRGB, so the standard's table is the reference.
func TestESRGBIsConvertedAsPIMA7667Defines(t *testing.T) {
	table := []struct {
		y             float64
		e10, e12, e16 int32
	}{
		{0.00000, 384, 1536, 24576},
		{0.01010, 435, 1741, 27856},
		{0.03030, 481, 1925, 30803},
		{0.07071, 534, 2137, 34199},
		{0.14141, 594, 2376, 38023},
		{0.29293, 679, 2714, 43426},
		{0.59596, 790, 3158, 50536},
		{0.79798, 846, 3383, 54126},
		{1.00000, 894, 3576, 57216},
	}
	for _, bits := range []int{10, 12, 16} {
		t.Run(fmt.Sprint(bits), func(t *testing.T) {
			maxVal := float64(int(1)<<bits - 1)
			for _, p := range table {
				v := map[int]int32{10: p.e10, 12: p.e12, 16: p.e16}[bits]
				planes := [][]int32{{v}, {v}, {v}}
				convertESRGBToRGB(planes, bits)
				want := math.Round(maxVal * srgbEncode(p.y))
				tol := 2.0
				if p.y == 0 || p.y == 1 {
					tol = 0
				}
				for c := 0; c < 3; c++ {
					if d := math.Abs(float64(planes[c][0]) - want); d > tol {
						t.Errorf("Y %.5f, e-sRGB%d %d: component %d is %d, want %.0f",
							p.y, bits, v, c, planes[c][0], want)
					}
				}
			}

			// Outside sRGB's range e-sRGB holds values below 0 and above 1,
			// which the conversion to sRGB clips (Annex A.3).
			planes := [][]int32{{0}, {int32(maxVal)}, {0}}
			convertESRGBToRGB(planes, bits)
			if planes[0][0] != 0 || planes[1][0] != int32(maxVal) || planes[2][0] != 0 {
				t.Errorf("the ends of the e-sRGB range came back as %d, %d, %d, want 0, %.0f, 0",
					planes[0][0], planes[1][0], planes[2][0], maxVal)
			}
		})
	}
}

// encodeESRGB writes a JP2 labelled e-sRGB (EnumCS 20) whose samples are the
// given 8- or 16-bit value in every channel. Encode refuses to label an 8-bit
// image e-sRGB, so the file is written as sRGB and its colr box's EnumCS is
// then changed to 20, as the capability runner's derive jp2 enumcs does.
func encodeESRGB(t *testing.T, sixteen bool, v uint16) []byte {
	t.Helper()
	var m image.Image
	if sixteen {
		img := image.NewRGBA64(image.Rect(0, 0, 8, 8))
		for i := 0; i < 64; i++ {
			img.SetRGBA64(i%8, i/8, color.RGBA64{R: v, G: v, B: v, A: 0xFFFF})
		}
		m = img
	} else {
		img := image.NewRGBA(image.Rect(0, 0, 8, 8))
		for i := 0; i < 64; i++ {
			img.SetRGBA(i%8, i/8, color.RGBA{R: uint8(v), G: uint8(v), B: uint8(v), A: 0xFF})
		}
		m = img
	}
	var buf bytes.Buffer
	opts := &Options{Format: FormatJP2, Lossless: true, NumResolutions: 2, ColorSpace: ColorSpaceSRGB}
	if err := Encode(&buf, m, opts); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	i := bytes.Index(data, []byte("colr"))
	if i < 0 || data[i+4] != 1 || binary.BigEndian.Uint32(data[i+7:]) != 16 {
		t.Fatal("the file has no colr box naming sRGB")
	}
	binary.BigEndian.PutUint32(data[i+7:], 20)
	if md, err := DecodeMetadata(bytes.NewReader(data)); err != nil || md.ColorSpace != ColorSpaceESRGB {
		t.Fatalf("the file is not labelled e-sRGB: %v, %v", md, err)
	}
	return data
}

// TestEncodeRefusesESRGBAtDepthsPIMA7667DoesNotDefine: the library does not
// write a file it refuses to read. Encode refuses to label an image of three
// or four components e-sRGB in a JP2 file at a depth PIMA 7667 does not
// define (clause 4.1: 10, 12 and 16 bits), and writes nothing: an 8-bit RGBA
// image, and EncodeFloat's 32-bit samples. At 12 bits (Options.Precision) and
// 16 the file is written and decodes. Where Decode converts nothing, it is
// written as before: one component, and a raw codestream, which has no colr
// box to carry the label.
func TestEncodeRefusesESRGBAtDepthsPIMA7667DoesNotDefine(t *testing.T) {
	rgba := image.NewRGBA(image.Rect(0, 0, 8, 8))
	rgba64 := image.NewRGBA64(image.Rect(0, 0, 8, 8))
	for i := 0; i < 64; i++ {
		rgba.SetRGBA(i%8, i/8, color.RGBA{R: uint8(4 * i), G: 100, B: 200, A: 0xFF})
		rgba64.SetRGBA64(i%8, i/8, color.RGBA64{R: uint16(1000 * i), G: 30000, B: 50000, A: 0xFFFF})
	}
	esrgb := func(o Options) *Options {
		o.Lossless, o.NumResolutions, o.ColorSpace = true, 2, ColorSpaceESRGB
		return &o
	}

	refused := map[string]func(*bytes.Buffer) error{
		"8-bit RGBA": func(b *bytes.Buffer) error { return Encode(b, rgba, esrgb(Options{Format: FormatJP2})) },
		"RGBA64 at Precision 8": func(b *bytes.Buffer) error {
			return Encode(b, rgba64, esrgb(Options{Format: FormatJP2, Precision: 8}))
		},
		"EncodeFloat": func(b *bytes.Buffer) error {
			f := &FloatImage{Width: 2, Height: 2, BitDepth: 32, Signed: true,
				Components: [][]float32{{1, 2, 3, 4}, {1, 2, 3, 4}, {1, 2, 3, 4}}}
			return EncodeFloat(b, f, esrgb(Options{Format: FormatJP2}))
		},
	}
	for name, encode := range refused {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			err := encode(&buf)
			if err == nil || !strings.Contains(err.Error(), "writing e-sRGB of") ||
				!strings.Contains(err.Error(), "10, 12 and 16 bits") {
				t.Errorf("not refused by name: %v", err)
			}
			if buf.Len() != 0 {
				t.Errorf("%d bytes written with the refusal", buf.Len())
			}
		})
	}

	written := map[string]func(*bytes.Buffer) error{
		"RGBA64 at 16 bits": func(b *bytes.Buffer) error { return Encode(b, rgba64, esrgb(Options{Format: FormatJP2})) },
		"RGBA64 at Precision 12": func(b *bytes.Buffer) error {
			return Encode(b, rgba64, esrgb(Options{Format: FormatJP2, Precision: 12}))
		},
		"8-bit gray": func(b *bytes.Buffer) error {
			return Encode(b, image.NewGray(image.Rect(0, 0, 8, 8)), esrgb(Options{Format: FormatJP2}))
		},
		"8-bit RGBA as J2K": func(b *bytes.Buffer) error { return Encode(b, rgba, esrgb(Options{Format: FormatJ2K})) },
	}
	for name, encode := range written {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := encode(&buf); err != nil {
				t.Fatal(err)
			}
			if _, err := Decode(bytes.NewReader(buf.Bytes())); err != nil {
				t.Errorf("the file written does not decode: %v", err)
			}
		})
	}
}

// TestDecodeRefusesESRGBAtDepthsPIMA7667DoesNotDefine: PIMA 7667 defines
// e-sRGB at 10, 12 and 16 bits only (clause 4.1), and its offset and scale
// for any other depth are not given, so Decode refuses an 8-bit e-sRGB file by
// name rather than guess. A 16-bit one decodes, and its white, 57216 by
// Equation 3, comes back as sRGB white.
func TestDecodeRefusesESRGBAtDepthsPIMA7667DoesNotDefine(t *testing.T) {
	_, err := Decode(bytes.NewReader(encodeESRGB(t, false, 200)))
	if err == nil {
		t.Fatal("an 8-bit e-sRGB file was decoded")
	}
	if !errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), "e-sRGB of 8 bits") {
		t.Errorf("not refused by name: %v", err)
	}

	m, err := Decode(bytes.NewReader(encodeESRGB(t, true, 57216)))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := m.At(3, 3).RGBA()
	if r != 0xFFFF || g != 0xFFFF || b != 0xFFFF {
		t.Errorf("16-bit e-sRGB white came back as %d, %d, %d, want 65535 each", r, g, b)
	}
}
