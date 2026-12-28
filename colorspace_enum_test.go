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

// relabelColr returns data, a JP2 file, with the EnumCS of its colr box set to
// enumcs and nothing else changed, as the capability runner's derive jp2
// enumcs does.
func relabelColr(t *testing.T, data []byte, enumcs uint32) []byte {
	t.Helper()
	out := append([]byte(nil), data...)
	i := bytes.Index(out, []byte("colr"))
	if i < 0 || out[i+4] != 1 {
		t.Fatal("the file has no enumerated colr box")
	}
	binary.BigEndian.PutUint32(out[i+7:], enumcs)
	return out
}

// encodeJP2 writes m losslessly as a JP2 file with the default colorspace.
func encodeJP2(t *testing.T, m image.Image, precision int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := Encode(&buf, m, &Options{Format: FormatJP2, Lossless: true, NumResolutions: 2, Precision: precision}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// yccImage is an 8-bit image of four components whose first three hold the
// given triples, one a pixel in a row, and whose fourth is opaque. It is an
// image.RGBA, which decodes to one, its opacity being premultiplied.
func yccImage(triples [][3]uint8) *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, len(triples), 1))
	for x, p := range triples {
		m.SetRGBA(x, 0, color.RGBA{R: p[0], G: p[1], B: p[2], A: 255})
	}
	return m
}

// TestBilevelZeroIsDecodedWithTheStandardsPolarity holds defect 96. ISO/IEC
// 15444-2 Table M.25: EnumCS 0 is bi-level, "Each image sample is one bit:
// 0 = white, 1 = black"; 15 is bi-level(2), "1 = white, 0 = black". Decode
// returned 0 as black under both. One file of one-bit samples, labelled each
// way: under 0 its stored 0 is white, under 15 black. The stored bits come
// from DecodeFloat, which converts nothing. A file labelled 0 of any other
// shape is refused by name, since the standard defines bi-level as one bit.
// Encode writes ColorSpaceBilevel as 15, so the image it is given comes back.
func TestBilevelZeroIsDecodedWithTheStandardsPolarity(t *testing.T) {
	g := image.NewGray(image.Rect(0, 0, 8, 4))
	for i := range g.Pix {
		if i%3 == 0 {
			g.Pix[i] = 255
		}
	}
	src := encodeJP2(t, g, 1)
	stored, err := DecodeFloat(bytes.NewReader(src))
	if err != nil || stored.BitDepth != 1 {
		t.Fatalf("the file is not one bit: %v, %v", stored, err)
	}

	for _, c := range []struct {
		enumcs     uint32
		whiteStore float32
	}{{0, 0}, {15, 1}} {
		t.Run(fmt.Sprint(c.enumcs), func(t *testing.T) {
			m, err := Decode(bytes.NewReader(relabelColr(t, src, c.enumcs)))
			if err != nil {
				t.Fatal(err)
			}
			gray := m.(*image.Gray)
			bad := 0
			for i, v := range stored.Components[0] {
				want := uint8(0)
				if v == c.whiteStore {
					want = 255
				}
				if gray.Pix[i] != want {
					bad++
				}
			}
			if bad > 0 {
				t.Errorf("%d of %d samples have the wrong polarity", bad, len(gray.Pix))
			}
		})
	}

	eight := relabelColr(t, encodeJP2(t, g, 0), 0)
	_, err = Decode(bytes.NewReader(eight))
	if err == nil || errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), "calls samples of 8 bits bi-level (EnumCS 0)") {
		t.Errorf("an 8-bit file labelled 0 is not refused by name: %v", err)
	}

	var buf bytes.Buffer
	if err := Encode(&buf, g, &Options{Format: FormatJP2, Lossless: true, Precision: 1, ColorSpace: ColorSpaceBilevel}); err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(buf.Bytes(), []byte("colr"))
	if got := binary.BigEndian.Uint32(buf.Bytes()[i+7:]); got != 15 {
		t.Errorf("ColorSpaceBilevel is written as EnumCS %d, want 15", got)
	}
	back, err := Decode(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(back.(*image.Gray).Pix, g.Pix) {
		t.Error("a bi-level image Encode wrote does not come back as it was given")
	}
}

// bt601Forward and bt709Forward are the standards' forward encodings to
// digital video range at the given depth: BT.601-5 3.5.3 Y = 219 E'Y + 16,
// CR = 224 [0.713 (E'R - E'Y)] + 128, CB = 224 [0.564 (E'B - E'Y)] + 128,
// rounded to the nearest; BT.709-3 Part I items 4.2, 4.3 and 6.10 for 1125/60.
// Ten bits are the same values with two more bits below (BT.601-5 3.4).
func videoForward(rgb [3]float64, v videoYCC, bits int) [3]int32 {
	y := v.ry*rgb[0] + v.gy*rgb[1] + v.by*rgb[2]
	scale := math.Ldexp(1, bits-8)
	q := func(x float64) int32 { return int32(math.Round(x * scale)) }
	return [3]int32{q(219*y + 16), q(224*v.cb*(rgb[2]-y) + 128), q(224*v.cr*(rgb[0]-y) + 128)}
}

// TestVideoRangeIsConvertedAsTheITURTextsDefine holds defect 98. YCbCr(3)
// (EnumCS 4) is "based on Rec. ITU-R BT.601-5" with its video range,
// YPbPr(1125/60) (22) and YPbPr(1250/50) (23) are BT.709-3's, the first with
// luma 0.2126, 0.7152, 0.0722 and the second with 0.299, 0.587, 0.114
// (BT.709-3 Part I item 4.2). Every colour of a 9x9x9 grid, encoded by the
// standards' own equations (videoForward), has to come back within the rounding
// of the encoding, two counts, at 8 and 10 bits; 1250/50 at 8 only, the one
// depth Part I of BT.709-3 gives its levels at. Their nominal levels are held
// exactly: black 16 and achromatic 128 to 0, peak 235 to full scale. Decode
// returned 235 for white and 16 for black, and 1250/50 through BT.709's matrix.
func TestVideoRangeIsConvertedAsTheITURTextsDefine(t *testing.T) {
	cases := []struct {
		name  string
		conv  colorConversion
		v     videoYCC
		depth []int
	}{
		{"YCbCr(3)", convertBT601VideoToRGB, bt601Video, []int{8, 10}},
		{"YPbPr(1125/60)", convertBT709VideoToRGB, bt709Video, []int{8, 10}},
		{"YPbPr(1250/50)", convertBT601VideoToRGB, bt601Video, []int{8}},
	}
	for _, c := range cases {
		for _, bits := range c.depth {
			t.Run(fmt.Sprintf("%s/%d", c.name, bits), func(t *testing.T) {
				maxVal := float64(int(1)<<bits - 1)
				grid := sRGBGrid()
				planes := [][]int32{make([]int32, len(grid)), make([]int32, len(grid)), make([]int32, len(grid))}
				for i, rgb := range grid {
					ycc := videoForward(rgb, c.v, bits)
					for k := range planes {
						planes[k][i] = ycc[k]
					}
				}
				c.conv(planes, bits)
				bad := 0
				for i, rgb := range grid {
					for k := 0; k < 3; k++ {
						if math.Abs(float64(planes[k][i])-rgb[k]*maxVal) > 2 {
							bad++
						}
					}
				}
				if bad > 0 {
					t.Errorf("%d of %d samples off by more than 2", bad, 3*len(grid))
				}

				scale := int32(1) << (bits - 8)
				nominal := [][]int32{{16 * scale}, {128 * scale}, {128 * scale}}
				c.conv(nominal, bits)
				peak := [][]int32{{235 * scale}, {128 * scale}, {128 * scale}}
				c.conv(peak, bits)
				for k := 0; k < 3; k++ {
					if nominal[k][0] != 0 || peak[k][0] != int32(maxVal) {
						t.Errorf("black and peak white come back as %d and %d in component %d, want 0 and %.0f",
							nominal[k][0], peak[k][0], k, maxVal)
					}
				}
			})
		}
	}
}

// TestVideoRangeFilesDecodeAndRefuse holds defect 98 through Decode: a file
// labelled 4, 22 and 23 decodes BT.601-5's and BT.709-3's black, peak white
// and primaries (their forward equations at 8 bits) to sRGB within two
// counts, and is refused by name with fewer than three components or at a
// depth its standard does not define.
func TestVideoRangeFilesDecodeAndRefuse(t *testing.T) {
	prims := [][3]float64{{0, 0, 0}, {1, 1, 1}, {1, 0, 0}, {0, 1, 0}, {0, 0, 1}}
	for _, c := range []struct {
		enumcs uint32
		v      videoYCC
	}{{4, bt601Video}, {22, bt709Video}, {23, bt601Video}} {
		t.Run(fmt.Sprint(c.enumcs), func(t *testing.T) {
			var triples [][3]uint8
			for _, p := range prims {
				f := videoForward(p, c.v, 8)
				triples = append(triples, [3]uint8{uint8(f[0]), uint8(f[1]), uint8(f[2])})
			}
			data := relabelColr(t, encodeJP2(t, yccImage(triples), 0), c.enumcs)
			m, err := Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			for x, p := range prims {
				got := m.(*image.RGBA).RGBAAt(x, 0)
				for k, g := range []uint8{got.R, got.G, got.B} {
					if math.Abs(float64(g)-255*p[k]) > 2 {
						t.Errorf("%v came back as %v", p, got)
						break
					}
				}
			}

			gray := relabelColr(t, encodeJP2(t, image.NewGray(image.Rect(0, 0, 4, 4)), 0), c.enumcs)
			if _, err := Decode(bytes.NewReader(gray)); err == nil || errors.Is(err, ErrUnsupportedFeature) ||
				!strings.Contains(err.Error(), fmt.Sprintf("(EnumCS %d) has 3", c.enumcs)) {
				t.Errorf("one component is not refused by name: %v", err)
			}
			deep := relabelColr(t, encodeJP2(t, yccImage(triples), 12), c.enumcs)
			if _, err := Decode(bytes.NewReader(deep)); !errors.Is(err, ErrUnsupportedFeature) ||
				!strings.Contains(err.Error(), "of 12 bits") {
				t.Errorf("12 bits are not refused by name: %v", err)
			}
		})
	}
	ten := relabelColr(t, encodeJP2(t, yccImage([][3]uint8{{16, 128, 128}}), 10), 23)
	if _, err := Decode(bytes.NewReader(ten)); err == nil || !strings.Contains(err.Error(), "YPbPr(1250/50) (EnumCS 23) of 10 bits") {
		t.Errorf("10-bit 1250/50 is not refused by name: %v", err)
	}
	if _, err := Decode(bytes.NewReader(relabelColr(t, ten, 22))); err != nil {
		t.Errorf("10-bit 1125/60 is refused: %v", err)
	}
}

// refusedColorspaces are the colorspaces Decode refuses at every shape, with
// the name its error gives each.
var refusedColorspaces = []struct {
	enumcs uint32
	cs     ColorSpace
	name   string
	stored bool // Config.MatchOpenJPEG returns the stored samples
}{
	{1, ColorSpaceYCbCr1, "YCbCr(1) (EnumCS 1)", true},
	{9, ColorSpacePhotoYCC, "PhotoYCC (EnumCS 9)", true},
	{14, ColorSpaceCIELab, "CIELab (EnumCS 14)", false},
	{19, ColorSpaceCIEJab, "CIEJab (EnumCS 19)", true},
	{21, ColorSpaceROMMRGB, "ROMM-RGB (EnumCS 21)", true},
	{25, ColorSpaceUnknown, "scRGB (EnumCS 25)", true},
}

// TestColorspacesWithoutAReadableDefinitionAreRefusedByName holds defects 97
// 99 to 102, and 168. YCbCr(1)'s luma is not settled by ISO/IEC 15444-2; PhotoYCC,
// CIEJab, ROMM-RGB and scRGB are defined by documents that were not to be had; and
// CIELab needs the EP field and a white-point adaptation the standard leaves
// open. Every decode that returns an image.Image refuses each by name, and
// says DecodeFloat returns the stored samples, which it does, and for all but
// CIELab that Config.MatchOpenJPEG does too, which it does. CIELab is refused
// with the option as well: OpenJPEG as usually built converts it, which this
// package does not reproduce. DecodeMetadata reports each by its own
// constant: 1 is ColorSpaceYCbCr1, where it was ColorSpaceSYCC. scRGB has none,
// and is ColorSpaceUnknown.
func TestColorspacesWithoutAReadableDefinitionAreRefusedByName(t *testing.T) {
	src := encodeJP2(t, yccImage([][3]uint8{{10, 20, 30}, {200, 100, 50}, {128, 128, 128}}), 0)
	entries := map[string]func([]byte) (image.Image, error){
		"Decode": func(b []byte) (image.Image, error) { return Decode(bytes.NewReader(b)) },
		"DecodeConfig": func(b []byte) (image.Image, error) {
			return DecodeConfig(bytes.NewReader(b), &Config{Tolerance: Tolerant, Report: &Report{}})
		},
		"DecodeConfigCost": func(b []byte) (image.Image, error) {
			m, _, err := DecodeConfigCost(bytes.NewReader(b), nil)
			return m, err
		},
		"image.Decode": func(b []byte) (image.Image, error) {
			m, _, err := image.Decode(bytes.NewReader(b))
			return m, err
		},
		"image.DecodeConfig": func(b []byte) (image.Image, error) {
			_, _, err := image.DecodeConfig(bytes.NewReader(b))
			return nil, err
		},
	}
	for _, c := range refusedColorspaces {
		data := relabelColr(t, src, c.enumcs)
		t.Run(c.name, func(t *testing.T) {
			md, err := DecodeMetadata(bytes.NewReader(data))
			if err != nil || md.ColorSpace != c.cs {
				t.Errorf("DecodeMetadata reports %v, %v; want %d", md, err, c.cs)
			}
			for name, decode := range entries {
				_, err := decode(data)
				if !errors.Is(err, ErrUnsupportedFeature) {
					t.Errorf("%s: not refused as unsupported: %v", name, err)
					continue
				}
				for _, want := range []string{"converting " + c.name + " to sRGB", "DecodeFloat returns the stored samples"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("%s: error does not say %q: %v", name, want, err)
					}
				}
				if strings.Contains(err.Error(), "Config.MatchOpenJPEG") != c.stored {
					t.Errorf("%s: whether the error names Config.MatchOpenJPEG is not %v: %v", name, c.stored, err)
				}
			}
			stored, err := DecodeFloat(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			m, err := DecodeConfig(bytes.NewReader(data), &Config{MatchOpenJPEG: true})
			if !c.stored {
				if !errors.Is(err, ErrUnsupportedFeature) {
					t.Errorf("with MatchOpenJPEG, not refused: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			rgba := m.(*image.RGBA)
			for i := range stored.Components[0] {
				for k := 0; k < 3; k++ {
					if float32(rgba.Pix[4*i+k]) != stored.Components[k][i] {
						t.Fatalf("with MatchOpenJPEG, sample %d of component %d is %d, stored %v",
							i, k, rgba.Pix[4*i+k], stored.Components[k][i])
					}
				}
			}
		})
	}
}

// TestEncodeRefusesTheLabelsDecodeRefuses: the library does not write a file
// it refuses to read. Encode refuses each label Decode refuses at the image's
// shape, and writes nothing; it writes the shapes Decode reads.
func TestEncodeRefusesTheLabelsDecodeRefuses(t *testing.T) {
	rgb := yccImage([][3]uint8{{16, 128, 128}, {235, 128, 128}})
	gray := image.NewGray(image.Rect(0, 0, 4, 4))
	type enc struct {
		cs        ColorSpace
		m         image.Image
		precision int
	}
	refused := map[string]enc{
		"YCbCr1":        {ColorSpaceYCbCr1, rgb, 0},
		"PhotoYCC":      {ColorSpacePhotoYCC, rgb, 0},
		"CIELab":        {ColorSpaceCIELab, rgb, 0},
		"CIEJab":        {ColorSpaceCIEJab, rgb, 0},
		"ROMMRGB":       {ColorSpaceROMMRGB, rgb, 0},
		"PhotoYCC gray": {ColorSpacePhotoYCC, gray, 0},
		"YCbCr3 gray":   {ColorSpaceYCbCr3, gray, 0},
		"YCbCr3 12-bit": {ColorSpaceYCbCr3, rgb, 12},
		"YPbPr50 10":    {ColorSpaceYPbPr50, rgb, 10},
	}
	for name, e := range refused {
		t.Run("refused "+name, func(t *testing.T) {
			var buf bytes.Buffer
			err := Encode(&buf, e.m, &Options{Format: FormatJP2, Lossless: true, ColorSpace: e.cs, Precision: e.precision})
			if err == nil || !strings.Contains(err.Error(), "jpeg2000: writing ") {
				t.Errorf("not refused by name: %v", err)
			}
			if buf.Len() != 0 {
				t.Errorf("%d bytes written with the refusal", buf.Len())
			}
		})
	}
	written := map[string]enc{
		"YCbCr3":          {ColorSpaceYCbCr3, rgb, 0},
		"YPbPr60 10":      {ColorSpaceYPbPr60, rgb, 10},
		"YPbPr50":         {ColorSpaceYPbPr50, rgb, 0},
		"YCbCr3 as J2K":   {ColorSpaceYCbCr3, gray, 0},
		"CIELab as J2K":   {ColorSpaceCIELab, rgb, 0},
		"Bilevel one bit": {ColorSpaceBilevel, gray, 1},
	}
	for name, e := range written {
		t.Run("written "+name, func(t *testing.T) {
			format := FormatJP2
			if strings.HasSuffix(name, "J2K") {
				format = FormatJ2K
			}
			var buf bytes.Buffer
			if err := Encode(&buf, e.m, &Options{Format: format, Lossless: true, ColorSpace: e.cs, Precision: e.precision}); err != nil {
				t.Fatal(err)
			}
			if _, err := Decode(bytes.NewReader(buf.Bytes())); err != nil {
				t.Errorf("the file written does not decode: %v", err)
			}
		})
	}
}

// TestEncodeLabelsOnlyWhatTheColorspaceIs asks Encode for every ColorSpace
// constant on images of every shape it stores, at four depths, and holds what
// it writes and refuses to a table of the standards' own words: the channels
// of ISO/IEC 15444-1 Table I.18 (RGB, YCbCr and CMY three, grayscale one, CMYK
// four), "Each image sample is one bit" for bi-level (ISO/IEC 15444-2 Table
// M.25), and the depths BT.601-5, BT.709-3 and PIMA 7667 define. An opacity is
// a channel besides the colors (15444-1 Table I.16). A colorspace Decode
// converts at no shape is written for none. Decode reads every file written.
//
// Encode used to write bi-level over 8-bit samples, sRGB over one component
// and gray over four (defect 143).
func TestEncodeLabelsOnlyWhatTheColorspaceIs(t *testing.T) {
	any := []int{1, 8, 10, 12, 16}
	labels := map[ColorSpace]struct {
		colors int
		depths []int
	}{
		ColorSpaceSRGB: {3, any}, ColorSpaceSYCC: {3, any}, ColorSpaceEYCC: {3, any},
		ColorSpaceYCbCr2: {3, any}, ColorSpaceCMY: {3, any}, ColorSpaceGray: {1, any},
		ColorSpaceBilevel: {1, []int{1}}, ColorSpaceCMYK: {4, []int{8}},
		ColorSpaceESRGB: {3, []int{10, 12, 16}}, ColorSpaceYCbCr3: {3, []int{8, 10}},
		ColorSpaceYPbPr60: {3, []int{8, 10}}, ColorSpaceYPbPr50: {3, []int{8}},
		ColorSpaceYCbCr1: {}, ColorSpacePhotoYCC: {}, ColorSpaceYCCK: {}, ColorSpaceCIELab: {},
		ColorSpaceCIEJab: {}, ColorSpaceROMMRGB: {},
	}
	rect := image.Rect(0, 0, 8, 8)
	// An image.YCbCr says what its samples are, where the others leave it to
	// the label: its planes are sYCC's, at their 8 bits, and the RGB Encode
	// makes of them at another depth or under ColorSpaceSRGB is sRGB's. Under
	// any other label the file would hold neither (defect 148).
	planes := map[ColorSpace][]int{ColorSpaceSRGB: any, ColorSpaceSYCC: {8}}
	images := []struct {
		m      image.Image
		colors int
		only   map[ColorSpace][]int
	}{
		{image.NewGray(rect), 1, nil}, {image.NewGray16(rect), 1, nil},
		{image.NewYCbCr(rect, image.YCbCrSubsampleRatio444), 3, planes},
		{image.NewYCbCr(rect, image.YCbCrSubsampleRatio420), 3, planes},
		{image.NewNYCbCrA(rect, image.YCbCrSubsampleRatio422), 3, planes},
		{image.NewRGBA(rect), 3, nil}, {image.NewNRGBA(rect), 3, nil}, {image.NewNRGBA64(rect), 3, nil}, {image.NewCMYK(rect), 4, nil},
	}
	for cs := ColorSpaceSRGB; cs <= ColorSpaceYCbCr1; cs++ {
		label, ok := labels[cs]
		if !ok {
			t.Fatalf("no row for ColorSpace %d", cs)
		}
		for _, im := range images {
			for _, depth := range any {
				fits, depths := false, label.depths
				if im.only != nil {
					depths = im.only[cs]
				}
				for _, d := range depths {
					fits = fits || d == depth && label.colors == im.colors
				}
				var buf bytes.Buffer
				err := Encode(&buf, im.m, &Options{Format: FormatJP2, Lossless: true, Precision: depth, ColorSpace: cs})
				if fits != (err == nil) {
					t.Errorf("ColorSpace %d on a %T at %d bits: error %v, and the label fits: %v", cs, im.m, depth, err, fits)
				}
				if err != nil {
					if buf.Len() != 0 || !strings.Contains(err.Error(), "jpeg2000: writing ") {
						t.Errorf("ColorSpace %d on a %T at %d bits: %d bytes written with the error %v", cs, im.m, depth, buf.Len(), err)
					}
					continue
				}
				if _, err := Decode(bytes.NewReader(buf.Bytes())); err != nil {
					t.Errorf("ColorSpace %d on a %T at %d bits was written, and Decode refuses it: %v", cs, im.m, depth, err)
				}
			}
		}
		// T.800 Table I.10: "shall be used with channels carrying unsigned
		// values only".
		signed := &Int16Image{Width: 2, Height: 1, Components: [][]int16{{-1, 1}, {-1, 1}, {-1, 1}}}
		if label.colors == 1 {
			signed.Components = signed.Components[:1]
		}
		err := EncodeInt16(&bytes.Buffer{}, signed, &Options{Format: FormatJP2, ColorSpace: cs})
		if err == nil || !strings.Contains(err.Error(), "jpeg2000: writing ") {
			t.Errorf("ColorSpace %d on signed samples is not refused by name: %v", cs, err)
		}
	}
	for _, cs := range []ColorSpace{ColorSpaceUnspecified, ColorSpaceUnknown} {
		for _, im := range images {
			if err := Encode(&bytes.Buffer{}, im.m, &Options{Format: FormatJP2, Lossless: true, ColorSpace: cs}); err != nil {
				t.Errorf("a %T with no label asked for: %v", im.m, err)
			}
		}
	}
}

// TestMatchOpenJPEGListIsExact holds Config.MatchOpenJPEG's documented list
// case by case, against DecodeFloat, which returns the stored samples and
// converts nothing: opj_decompress 2.5.4 converts none of these and returns
// what DecodeFloat does (the opj_decompress fixtures for 4, 9 and 24 are in
// TestMatchOpenJPEGReturnsStoredSamplesAsOpenJPEGDoes and
// TestMatchOpenJPEGConvertsESYCCAsOpenJPEGDoes). With the option each listed
// EnumCS comes back as stored: bi-level 0 from a one-bit file, e-sRGB at 16
// bits, the rest at 8. The cases the doc says it does not change, CIELab
// (14), CMYK (12) and YCCK (13), decode as they do without it.
func TestMatchOpenJPEGListIsExact(t *testing.T) {
	rgb8 := encodeJP2(t, yccImage([][3]uint8{{16, 128, 128}, {235, 90, 240}, {81, 54, 34}, {200, 100, 50}}), 0)
	rgb16 := image.NewRGBA64(image.Rect(0, 0, 3, 1))
	for x, v := range []uint16{24576, 40000, 57216} {
		rgb16.SetRGBA64(x, 0, color.RGBA64{R: v, G: v / 2, B: v / 3, A: 0xFFFF})
	}
	g := image.NewGray(image.Rect(0, 0, 8, 2))
	for i := range g.Pix {
		if i%2 == 0 {
			g.Pix[i] = 255
		}
	}
	files := map[uint32][]byte{0: encodeJP2(t, g, 1), 20: encodeJP2(t, rgb16, 0)}
	for _, cs := range []uint32{1, 3, 4, 9, 11, 19, 21, 22, 23, 25, 26} {
		files[cs] = rgb8
	}
	for cs, src := range files {
		t.Run(fmt.Sprint(cs), func(t *testing.T) {
			data := relabelColr(t, src, cs)
			stored, err := DecodeFloat(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			m, err := DecodeConfig(bytes.NewReader(data), &Config{MatchOpenJPEG: true})
			if err != nil {
				t.Fatal(err)
			}
			maxVal := float32(int(1)<<stored.BitDepth - 1)
			b := m.Bounds()
			bad := 0
			for y := 0; y < b.Dy(); y++ {
				for x := 0; x < b.Dx(); x++ {
					r, gg, bb, _ := m.At(x, y).RGBA()
					got := []uint32{r, gg, bb}
					for k := range stored.Components {
						if k > 2 {
							break
						}
						want := uint32(stored.Components[k][y*b.Dx()+x] / maxVal * 65535)
						if got[k] != want {
							bad++
						}
					}
				}
			}
			if bad > 0 {
				t.Errorf("with MatchOpenJPEG, %d samples differ from the stored ones", bad)
			}
		})
	}
	for _, cs := range []uint32{12, 13, 14} {
		t.Run(fmt.Sprintf("unchanged %d", cs), func(t *testing.T) {
			data := relabelColr(t, rgb8, cs)
			a, aerr := DecodeConfig(bytes.NewReader(data), &Config{})
			b, berr := DecodeConfig(bytes.NewReader(data), &Config{MatchOpenJPEG: true})
			if (aerr == nil) != (berr == nil) || (aerr != nil && aerr.Error() != berr.Error()) {
				t.Fatalf("the option changes the outcome: %v against %v", aerr, berr)
			}
			if aerr == nil && !bytes.Equal(a.(*image.RGBA).Pix, b.(*image.RGBA).Pix) {
				t.Error("the option changes the samples")
			}
		})
	}
}

// TestScRGBIsRefusedInEachFormOfAFile holds defect 168 at the shapes scRGB has,
// 16 bits in three components and in one: Decode returned the stored samples as
// sRGB or gray. A reader requirements box that names scRGB (T.801 Table M.14,
// 83 and 85) says no more than the color specification, so DecodeFloat reads a
// file with one.
func TestScRGBIsRefusedInEachFormOfAFile(t *testing.T) {
	rgb, gray := image.NewRGBA64(image.Rect(0, 0, 8, 1)), image.NewGray16(image.Rect(0, 0, 8, 1))
	for x := 0; x < 8; x++ {
		v := uint16(4096 + 1170*x)
		rgb.SetRGBA64(x, 0, color.RGBA64{R: v, G: v + 1, B: v + 2, A: 0xFFFF})
		gray.SetGray16(x, 0, color.Gray16{Y: v})
	}
	for _, c := range []struct {
		enumcs  uint32
		feature byte
		src     image.Image
		says    string
	}{{25, 83, rgb, "converting scRGB (EnumCS 25) to sRGB"}, {26, 85, gray, "converting scRGB gray scale (EnumCS 26) to sRGB"}} {
		var hdr, code jp2Child
		for _, b := range splitJP2(t, relabelColr(t, encodeJP2(t, c.src, 0), c.enumcs)) {
			switch b.typ {
			case "jp2h":
				hdr = b
			case "jp2c":
				code = b
			}
		}
		// ML 1, FUAM, DCM, one feature of Table M.14 with its mask, and no vendor's.
		rreq := jp2Child{"rreq", []byte{1, 0x80, 0x80, 0, 1, 0, c.feature, 0x80, 0, 0}}
		for name, file := range map[string][]byte{
			"jp2":                    jp2File(ftypBox("jp2 ", "jp2 "), hdr, code),
			"jpx":                    jp2File(ftypBox("jpx ", "jpx "), hdr, code),
			"jpx that requires it":   jp2File(ftypBox("jpx ", "jpx "), rreq, hdr, code),
			"jpx for a JP2 reader":   jp2File(ftypBox("jpx ", "jpx ", "jp2 "), rreq, hdr, code),
			"jph":                    jp2File(ftypBox("jph ", "jph "), hdr, code),
			"jpx, header box behind": jp2File(ftypBox("jpx ", "jpx "), code, hdr),
		} {
			t.Run(fmt.Sprint(c.enumcs, " ", name), func(t *testing.T) {
				_, err := Decode(bytes.NewReader(file))
				checkRefusal(t, "Decode", err, c.says)
				_, _, err = image.DecodeConfig(bytes.NewReader(file))
				checkRefusal(t, "image.DecodeConfig", err, c.says)
				if m, err := DecodeMetadata(bytes.NewReader(file)); err != nil || m.ColorSpace != ColorSpaceUnknown {
					t.Errorf("DecodeMetadata: %+v, %v", m, err)
				}
				stored, err := DecodeFloat(bytes.NewReader(file))
				if err != nil {
					t.Fatal(err)
				}
				img, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
				if err != nil {
					t.Fatal(err)
				}
				for x := 0; x < 8; x++ {
					if img.At(x, 0) != c.src.At(x, 0) {
						t.Errorf("with MatchOpenJPEG pixel %d is %v, stored %v", x, img.At(x, 0), c.src.At(x, 0))
					}
					for k := range stored.Components[:min(3, len(stored.Components))] { // the fourth is an opacity
						if want := float32(4096 + 1170*x + k); stored.Components[k][x] != want {
							t.Errorf("DecodeFloat: component %d sample %d is %v, coded %v", k, x, stored.Components[k][x], want)
						}
					}
				}
			})
		}
	}
}
