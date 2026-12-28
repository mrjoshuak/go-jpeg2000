package jpeg2000

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"image"
	"math"
	"reflect"
	"testing"
)

// The color transform is for red, green and blue: defect 133.
//
// It was applied to any three components on one grid, whatever the caller said
// they were, and could not be turned off. A photograph as luma and chroma
// under the sYCC label came out 16% larger lossless and 60% larger at Quality
// 75 than without it, and the inks of an image.CMYK 25% and 47% larger. ITU-T
// T.800 I.5.3.6: "If a multiple component transform is specified within the
// codestream, the image must be in an RGB colourspace".
//
// What is held here is the field of SGcod that says whether the transform was
// used, read from the bytes, and that a reference decoder returns the samples
// of the files. The sizes are in the record.

// codestreamOf returns the codestream of a file Encode wrote: the file, or the
// contents of its codestream box.
func codestreamOf(t *testing.T, file []byte) []byte {
	t.Helper()
	if len(file) < 12 || string(file[4:8]) != "jP  " {
		return file
	}
	for _, b := range splitJP2(t, file) {
		if b.typ == "jp2c" {
			return b.body
		}
	}
	t.Fatal("the file has no codestream box")
	return nil
}

// transformByte is the multiple component transformation field of SGcod
// (ISO/IEC 15444-1 Table A.17): 1 where the transform was used.
func transformByte(t *testing.T, file []byte) byte {
	t.Helper()
	return mainHeaderSegment(t, codestreamOf(t, file), 0xFF52)[4]
}

// transformLabels is every value Options.ColorSpace has, a depth Encode takes
// it at, whether the color transform goes with it, and whether a JP2 file of
// three colors takes it. The transform goes with no label and with the RGB
// colorspaces, and with nothing else: ITU-T T.800 I.5.3.6, "If a multiple
// component transform is specified within the codestream, the image must be
// in an RGB colourspace". A raw codestream takes every value, since it writes
// none of them, and is where the others are read from.
//
// TestEveryColorSpaceIsOnOneSideOfTheColorTransform holds this list to the
// constants jpeg2000.go declares, so that one added later is put on a side.
var transformLabels = []struct {
	name      string
	constant  string
	label     ColorSpace
	precision int
	transform byte
	jp2       bool
}{
	{"no label", "ColorSpaceUnspecified", ColorSpaceUnspecified, 0, 1, true},
	{"unknown", "ColorSpaceUnknown", ColorSpaceUnknown, 0, 1, true},
	{"sRGB", "ColorSpaceSRGB", ColorSpaceSRGB, 0, 1, true},
	{"e-sRGB", "ColorSpaceESRGB", ColorSpaceESRGB, 10, 1, true},
	{"ROMM-RGB", "ColorSpaceROMMRGB", ColorSpaceROMMRGB, 0, 1, false},
	{"CMY", "ColorSpaceCMY", ColorSpaceCMY, 0, 0, true},
	{"sYCC", "ColorSpaceSYCC", ColorSpaceSYCC, 0, 0, true},
	{"e-sYCC", "ColorSpaceEYCC", ColorSpaceEYCC, 0, 0, true},
	{"YCbCr(1)", "ColorSpaceYCbCr1", ColorSpaceYCbCr1, 0, 0, false},
	{"YCbCr(2)", "ColorSpaceYCbCr2", ColorSpaceYCbCr2, 0, 0, true},
	{"YCbCr(3)", "ColorSpaceYCbCr3", ColorSpaceYCbCr3, 0, 0, true},
	{"YPbPr(1125/60)", "ColorSpaceYPbPr60", ColorSpaceYPbPr60, 10, 0, true},
	{"YPbPr(1250/50)", "ColorSpaceYPbPr50", ColorSpaceYPbPr50, 0, 0, true},
	{"PhotoYCC", "ColorSpacePhotoYCC", ColorSpacePhotoYCC, 0, 0, false},
	{"CIELab", "ColorSpaceCIELab", ColorSpaceCIELab, 0, 0, false},
	{"CIEJab", "ColorSpaceCIEJab", ColorSpaceCIEJab, 0, 0, false},
	// The colorspaces of one color and of four, which are no RGB one either.
	{"grayscale", "ColorSpaceGray", ColorSpaceGray, 0, 0, false},
	{"bi-level", "ColorSpaceBilevel", ColorSpaceBilevel, 0, 0, false},
	{"CMYK", "ColorSpaceCMYK", ColorSpaceCMYK, 0, 0, false},
	{"YCCK", "ColorSpaceYCCK", ColorSpaceYCCK, 0, 0, false},
}

// TestEveryColorSpaceIsOnOneSideOfTheColorTransform reads the ColorSpace
// constants out of jpeg2000.go: each is in transformLabels once, under its own
// name, and rgbLabel, which is what mctApplies asks, says of each what the
// list does. The side "on" is exactly no label, unknown, and the three RGB
// colorspaces.
func TestEveryColorSpaceIsOnOneSideOfTheColorTransform(t *testing.T) {
	src, err := parser.ParseFile(token.NewFileSet(), "jpeg2000.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var declared []string
	for _, d := range src.Decls {
		block, ok := d.(*ast.GenDecl)
		if !ok || block.Tok != token.CONST || len(block.Specs) == 0 {
			continue
		}
		if typ, ok := block.Specs[0].(*ast.ValueSpec).Type.(*ast.Ident); !ok || typ.Name != "ColorSpace" {
			continue
		}
		for _, s := range block.Specs {
			for _, n := range s.(*ast.ValueSpec).Names {
				declared = append(declared, n.Name)
			}
		}
	}
	if len(declared) < 20 {
		t.Fatalf("found %d ColorSpace constants in jpeg2000.go: %v", len(declared), declared)
	}
	listed, on := map[string]int{}, []string{}
	for _, l := range transformLabels {
		listed[l.constant]++
		if got := rgbLabel(l.label); got != (l.transform == 1) {
			t.Errorf("rgbLabel(%s) is %t, and the list has the transform at %d", l.constant, got, l.transform)
		}
		if l.transform == 1 {
			on = append(on, l.constant)
		}
	}
	for _, name := range declared {
		if listed[name] != 1 {
			t.Errorf("%s is in transformLabels %d times: say whether the color transform goes with it", name, listed[name])
		}
		delete(listed, name)
	}
	for name := range listed {
		t.Errorf("transformLabels has %s, which jpeg2000.go does not declare", name)
	}
	want := []string{"ColorSpaceUnspecified", "ColorSpaceUnknown", "ColorSpaceSRGB", "ColorSpaceESRGB", "ColorSpaceROMMRGB"}
	if !reflect.DeepEqual(on, want) {
		t.Errorf("the transform goes with %v, want %v", on, want)
	}
}

// transformCodings is both wavelets with both block coders, and tiles of a
// few samples.
var transformCodings = map[string]Options{
	"5/3":               {Lossless: true},
	"9/7":               {Quality: 60},
	"5/3, HT":           {Lossless: true, HighThroughput: true},
	"9/7, HT":           {Quality: 60, HighThroughput: true},
	"5/3, tiles of 5x3": {Lossless: true, TileSize: image.Pt(5, 3), NumResolutions: 2},
	"9/7, tiles of 5x3": {Quality: 60, TileSize: image.Pt(5, 3), NumResolutions: 2},
}

// TestTheColorTransformIsLeftOffLumaAndChroma reads the field out of a file
// for each value of Options.ColorSpace, as a raw codestream, which has no
// label and takes every one, and as a JP2 file where a JP2 file of three
// colors takes it. It is 1 with no label and under an RGB colorspace, and 0
// under a luma and two color differences, under CMY, and under every other.
// With Options.DisableColorTransform it is 0 under every label.
func TestTheColorTransformIsLeftOffLumaAndChroma(t *testing.T) {
	opaque, _, _ := lossyTestImage("rgb8", 13, 7)
	images := map[string]image.Image{"three colors": opaque, "three colors and an alpha": transformImage(13, 7)}
	for _, l := range transformLabels {
		for shape, img := range images {
			for coding, o := range transformCodings {
				for _, format := range []Format{FormatJ2K, FormatJP2} {
					t.Run(fmt.Sprintf("%s/%s/%s/%s", l.name, shape, coding, format), func(t *testing.T) {
						o := o
						o.Format, o.ColorSpace, o.Precision = format, l.label, l.precision
						var w, off bytes.Buffer
						err := Encode(&w, img, &o)
						if format == FormatJP2 && !l.jp2 {
							if err == nil {
								t.Error("a JP2 file of three colors is written under this label")
							}
							return
						}
						if err != nil {
							t.Fatal(err)
						}
						if got := transformByte(t, w.Bytes()); got != l.transform {
							t.Errorf("the multiple component transformation field is %d, want %d", got, l.transform)
						}
						o.DisableColorTransform = true
						if err := Encode(&off, img, &o); err != nil {
							t.Fatal(err)
						}
						if got := transformByte(t, off.Bytes()); got != 0 {
							t.Errorf("with DisableColorTransform the field is %d", got)
						}
						if l.transform == 0 && !bytes.Equal(w.Bytes(), off.Bytes()) {
							t.Error("DisableColorTransform changes a file the label had left the transform out of")
						}
					})
				}
			}
		}
	}
}

// TestALumaChromaLabelMakesTheFileSmaller is the direction of the sizes, on
// an image whose three colors go up and down together as a photograph's do:
// as luma and chroma it is smaller without the transform, and as red, green
// and blue smaller with it.
func TestALumaChromaLabelMakesTheFileSmaller(t *testing.T) {
	const w, h = 96, 64
	rgb, ycc := &opaqueRGB{w: w, h: h, pix: make([]uint8, 3*w*h)}, &opaqueRGB{w: w, h: h, pix: make([]uint8, 3*w*h)}
	for i := 0; i < w*h; i++ {
		x, y := i%w, i/w
		light := 128 + 90*math.Sin(float64(x)/9)*math.Cos(float64(y)/7) + float64(lossyTestSample(x, y, 0, w, h, 24))
		r := uint8(min(max(light+20*math.Sin(float64(x+y)/23), 0), 255))
		g := uint8(min(max(light, 0), 255))
		b := uint8(min(max(light-25*math.Cos(float64(x-y)/19), 0), 255))
		rgb.pix[3*i], rgb.pix[3*i+1], rgb.pix[3*i+2] = r, g, b
		// IEC 61966-2-1 Amendment 1 Equation F.12, at 8 bits.
		ycc.pix[3*i] = uint8(0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b) + 0.5)
		ycc.pix[3*i+1] = uint8(-0.1687*float64(r) - 0.3312*float64(g) + 0.5*float64(b) + 128.5)
		ycc.pix[3*i+2] = uint8(0.5*float64(r) - 0.4187*float64(g) - 0.0813*float64(b) + 128.5)
	}
	size := func(img image.Image, o Options) int {
		var buf bytes.Buffer
		if err := Encode(&buf, img, &o); err != nil {
			t.Fatal(err)
		}
		return buf.Len()
	}
	for name, o := range map[string]Options{"lossless": {Lossless: true}, "quality 75": {Quality: 75}} {
		o.Format = FormatJ2K
		labeled, off := o, o
		labeled.ColorSpace, off.DisableColorTransform = ColorSpaceSYCC, true
		if with, without := size(ycc, o), size(ycc, labeled); without >= with {
			t.Errorf("%s: luma and chroma take %d bytes under the sYCC label and %d with the transform", name, without, with)
		}
		if with, without := size(rgb, o), size(rgb, off); with >= without {
			t.Errorf("%s: red, green and blue take %d bytes with the transform and %d without", name, with, without)
		}
	}
}

// transformEntry is one encode entry point on three components, their samples
// as 32-bit words, and the decode that returns them.
type transformEntry struct {
	name   string
	encode func(w *bytes.Buffer, o *Options) error
	words  [][]uint32
	decode func(file []byte) ([][]uint32, error)
}

// transformEntries is every encode entry point, on components of w by h
// samples that have nothing to do with each other.
func transformEntries(w, h int) []transformEntry {
	n := w * h
	noise := func(c int) []uint32 {
		p, v := make([]uint32, n), uint32(7*c+1)
		for i := range p {
			v = v*1664525 + 1013904223
			p[i] = v
		}
		return p
	}
	words := func(count int, word func(v uint32) uint32) [][]uint32 {
		out := make([][]uint32, count)
		for c := range out {
			out[c] = noise(c)
			for i, v := range out[c] {
				out[c][i] = word(v)
			}
		}
		return out
	}
	fromFloat := func(f *FloatImage, err error) ([][]uint32, error) {
		if err != nil {
			return nil, err
		}
		out := make([][]uint32, len(f.Components))
		for c, p := range f.Components {
			out[c] = make([]uint32, len(p))
			for i, v := range p {
				out[c][i] = uint32(int32(v))
			}
		}
		return out, nil
	}
	integers := func(file []byte) ([][]uint32, error) { return fromFloat(DecodeFloat(bytes.NewReader(file))) }

	eight := words(3, func(v uint32) uint32 { return v >> 24 })
	rgb := &opaqueRGB{w: w, h: h, pix: make([]uint8, 3*n)}
	four := words(4, func(v uint32) uint32 { return v >> 24 })
	nrgba := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < n; i++ {
		for c := 0; c < 3; c++ {
			rgb.pix[3*i+c] = uint8(eight[c][i])
		}
		for c := 0; c < 4; c++ {
			nrgba.Pix[4*i+c] = uint8(four[c][i])
		}
	}

	twelve := words(3, func(v uint32) uint32 { return uint32(int32(v) >> 20) }) // signed, 12 bits
	signed := &Int16Image{Width: w, Height: h, BitDepth: 12}
	// Finite values only: the top bit of the exponent is cleared, which leaves
	// every other pattern, either sign.
	halves := words(3, func(v uint32) uint32 { return v >> 16 & 0xBFFF })
	half := &HalfImage{Width: w, Height: h}
	floats := words(3, func(v uint32) uint32 { return v & 0xBFFFFFFF })
	float := &FloatImage{Width: w, Height: h}
	for c := 0; c < 3; c++ {
		s, hp, fp := make([]int16, n), make([]uint16, n), make([]float32, n)
		for i := 0; i < n; i++ {
			s[i], hp[i], fp[i] = int16(int32(twelve[c][i])), uint16(halves[c][i]), math.Float32frombits(floats[c][i])
		}
		signed.Components, half.Components, float.Components = append(signed.Components, s), append(half.Components, hp), append(float.Components, fp)
	}
	return []transformEntry{
		{"Encode, three components", func(b *bytes.Buffer, o *Options) error { return Encode(b, rgb, o) }, eight, integers},
		{"Encode, four components", func(b *bytes.Buffer, o *Options) error { return Encode(b, nrgba, o) }, four, integers},
		{"EncodeInt16", func(b *bytes.Buffer, o *Options) error { return EncodeInt16(b, signed, o) }, twelve, integers},
		{"EncodeHalf", func(b *bytes.Buffer, o *Options) error { return EncodeHalf(b, half, o) }, halves,
			func(file []byte) ([][]uint32, error) {
				m, err := DecodeHalf(bytes.NewReader(file))
				if err != nil {
					return nil, err
				}
				out := make([][]uint32, len(m.Components))
				for c, p := range m.Components {
					for _, v := range p {
						out[c] = append(out[c], uint32(v))
					}
				}
				return out, nil
			}},
		{"EncodeFloat", func(b *bytes.Buffer, o *Options) error { return EncodeFloat(b, float, o) }, floats,
			func(file []byte) ([][]uint32, error) {
				m, err := DecodeFloat(bytes.NewReader(file))
				if err != nil {
					return nil, err
				}
				out := make([][]uint32, len(m.Components))
				for c, p := range m.Components {
					for _, v := range p {
						out[c] = append(out[c], math.Float32bits(v))
					}
				}
				return out, nil
			}},
	}
}

// TestDisableColorTransformInEveryEncoder sets the option in each entry point,
// with each block coder, in each format and in tiles of a few samples: the
// field says that no transform was used, and the samples come back. Without
// the option the same call writes the transform.
func TestDisableColorTransformInEveryEncoder(t *testing.T) {
	for _, e := range transformEntries(13, 7) {
		for coding, o := range map[string]Options{
			"Part 1":            {Lossless: true},
			"HT":                {Lossless: true, HighThroughput: true},
			"tiles of 5x3":      {Lossless: true, TileSize: image.Pt(5, 3), NumResolutions: 2},
			"HT, tiles of 5x3":  {Lossless: true, HighThroughput: true, TileSize: image.Pt(5, 3), NumResolutions: 2},
			"one sample a tile": {Lossless: true, TileSize: image.Pt(1, 1), NumResolutions: 1},
		} {
			for _, format := range []Format{FormatJ2K, FormatJP2} {
				for _, disable := range []bool{false, true} {
					o.Format, o.DisableColorTransform = format, disable
					t.Run(fmt.Sprintf("%s/%s/%s/disable=%t", e.name, coding, format, disable), func(t *testing.T) {
						var w bytes.Buffer
						if err := e.encode(&w, &o); err != nil {
							t.Fatal(err)
						}
						want := byte(1)
						if disable {
							want = 0
						}
						if got := transformByte(t, w.Bytes()); got != want {
							t.Errorf("the multiple component transformation field is %d, want %d", got, want)
						}
						got, err := e.decode(w.Bytes())
						if err != nil {
							t.Fatal(err)
						}
						if !reflect.DeepEqual(got, e.words) {
							t.Error("the decode returns other samples")
						}
					})
				}
			}
		}
	}
}

// TestDisableColorTransformGoesWithEveryProfile: no profile of ISO/IEC
// 15444-1 requires the transform. Of the tables of A.10 only A.46 has a row
// for it, "All component transforms defined in this Recommendation |
// International Standard may be used". So the option changes no verdict:
// a profile takes or refuses an image as it does without it, with the same
// words, and where it takes one of three components the file has no transform.
func TestDisableColorTransformGoesWithEveryProfile(t *testing.T) {
	bases := profileBases()
	for _, p := range []Profile{ProfileCinema2K, ProfileCinema4K, ProfileCinemaS2K, ProfileCinemaS4K} {
		bases[fmt.Sprintf("cinema 0x%04X", uint16(p))] = Options{Profile: p}
	}
	gray, color := optionNoise(200, 120), transformImage(200, 120)
	taken := 0
	for name, o := range bases {
		for shape, img := range map[string]image.Image{"gray": gray, "color": color} {
			t.Run(name+"/"+shape, func(t *testing.T) {
				o := o
				var with, without bytes.Buffer
				errWith := Encode(&with, img, &o)
				o.DisableColorTransform = true
				errWithout := Encode(&without, img, &o)
				if fmt.Sprint(errWith) != fmt.Sprint(errWithout) {
					t.Fatalf("the option changes the verdict: %v without it, %v with it", errWith, errWithout)
				}
				if errWith != nil || img != image.Image(color) {
					return
				}
				taken++
				if a, b := transformByte(t, with.Bytes()), transformByte(t, without.Bytes()); a != 1 || b != 0 {
					t.Errorf("the multiple component transformation field is %d, and %d with the option", a, b)
				}
				siz := mainHeaderSegment(t, without.Bytes(), 0xFF51)
				if got := Profile(siz[0])<<8 | Profile(siz[1]); got != o.Profile {
					t.Errorf("Rsiz is 0x%04X, want 0x%04X", uint16(got), uint16(o.Profile))
				}
			})
		}
	}
	if taken != 2 {
		t.Errorf("%d profiles took an image of three colors; Profile-0 and Profile-1 do", taken)
	}
}

// TestOpenJPEGReadsFilesWithoutTheColorTransform has opj_decompress return
// the samples of files the transform was left out of: by the option in each
// entry point whose samples it reads, with both block coders and in tiles of
// a few samples, and by a label. A lossy file of 8 bits at Quality 100 is
// exact.
func TestOpenJPEGReadsFilesWithoutTheColorTransform(t *testing.T) {
	tool := openJPEG(t)
	planes := func(words [][]uint32) [][]int32 {
		out := make([][]int32, len(words))
		for c, p := range words {
			out[c] = make([]int32, len(p))
			for i, v := range p {
				out[c][i] = int32(v)
			}
		}
		return out
	}
	entries := transformEntries(13, 7)[:3] // the integers
	for _, e := range entries {
		for coding, o := range map[string]Options{
			"5/3":               {Lossless: true, DisableColorTransform: true},
			"9/7":               {Quality: 100, DisableColorTransform: true},
			"5/3, HT":           {Lossless: true, HighThroughput: true, DisableColorTransform: true},
			"9/7, HT":           {Quality: 100, HighThroughput: true, DisableColorTransform: true},
			"5/3, tiles of 5x3": {Lossless: true, TileSize: image.Pt(5, 3), NumResolutions: 2, DisableColorTransform: true},
			"9/7, tiles of 5x3": {Quality: 100, TileSize: image.Pt(5, 3), NumResolutions: 2, DisableColorTransform: true},
			"under sYCC":        {Lossless: true, ColorSpace: ColorSpaceSYCC},
			"under YCbCr(3)":    {Quality: 100, ColorSpace: ColorSpaceYCbCr3},
		} {
			o.Format = FormatJ2K
			t.Run(e.name+"/"+coding, func(t *testing.T) {
				var w bytes.Buffer
				if err := e.encode(&w, &o); err != nil {
					t.Fatal(err)
				}
				if got := transformByte(t, w.Bytes()); got != 0 {
					t.Fatalf("the multiple component transformation field is %d", got)
				}
				if got := opjPlanes(t, tool, w.Bytes(), len(e.words)); !reflect.DeepEqual(got, planes(e.words)) {
					t.Error("opj_decompress returns other samples")
				}
			})
		}
	}

	// And a JP2 file under a label OpenJPEG returns as stored: its colr box
	// names the luma and chroma and its COD no transform.
	e := entries[0]
	for _, l := range []ColorSpace{ColorSpaceYCbCr2, ColorSpaceYPbPr50} {
		var w bytes.Buffer
		if err := e.encode(&w, &Options{Format: FormatJP2, Lossless: true, ColorSpace: l}); err != nil {
			t.Fatal(err)
		}
		if got := opjPlanes(t, tool, w.Bytes(), 3); !reflect.DeepEqual(got, planes(e.words)) {
			t.Errorf("%v as a JP2 file: opj_decompress returns other samples", l)
		}
	}
}

// TestTheColorTransformIsLeftOffInks: an image.CMYK is stored as its four
// inks, which are no RGB colorspace, and the transform took the first three.
// The field is 0 with either wavelet and either block coder, and OpenJPEG
// returns the inks from the codestream. That half is a subtest, which skips
// where OpenJPEG is not installed; the field is checked everywhere.
func TestTheColorTransformIsLeftOffInks(t *testing.T) {
	m := image.NewCMYK(image.Rect(0, 0, 24, 16))
	want := make([][]int32, 4)
	for c := range want {
		for i, v := range fixturePlane(c) {
			m.Pix[4*i+c] = v
			want[c] = append(want[c], int32(v))
		}
	}
	files := map[string][]byte{}
	for coding, o := range transformCodings {
		o.Format = FormatJP2 // a raw codestream of inks is refused
		var w bytes.Buffer
		if err := Encode(&w, m, &o); err != nil {
			t.Fatalf("%s: %v", coding, err)
		}
		if got := transformByte(t, w.Bytes()); got != 0 {
			t.Errorf("%s: the multiple component transformation field is %d", coding, got)
		}
		if o.Lossless {
			files[coding] = codestreamOf(t, w.Bytes())
		}
	}
	t.Run("OpenJPEG", func(t *testing.T) {
		tool := openJPEG(t)
		for coding, cs := range files {
			if got := opjPlanes(t, tool, cs, 4); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: opj_decompress returns other samples", coding)
			}
		}
	})
}

// TestTheColorTransformStaysOnRGBEncodeMade: where Encode stores an
// image.YCbCr as the red, green and blue color.YCbCrToRGB makes of it, a label
// that is not an RGB colorspace is not true of those, whoever chose it. That
// is every raw codestream, where the transform is used under every value of
// Options.ColorSpace, and a JP2 file under ColorSpaceSRGB or, with no label,
// at a depth the planes are not stored at. The option still leaves it out. A
// JP2 file otherwise holds the planes, with no transform, under no label or
// ColorSpaceSYCC, and under any other label is refused, the image saying
// what its samples are by its type.
func TestTheColorTransformStaysOnRGBEncodeMade(t *testing.T) {
	r := image.Rect(0, 0, 13, 7)
	full, half, alpha := image.NewYCbCr(r, image.YCbCrSubsampleRatio444), image.NewYCbCr(r, image.YCbCrSubsampleRatio420), image.NewNYCbCrA(r, image.YCbCrSubsampleRatio422)
	for _, planes := range [][]uint8{full.Y, full.Cb, full.Cr, half.Y, half.Cb, half.Cr, alpha.Y, alpha.Cb, alpha.Cr, alpha.A} {
		for i := range planes {
			planes[i] = uint8(lossyTestSample(i%13, i/13, len(planes), 13, 7, 255))
		}
	}
	images := map[string]image.Image{"4:4:4": full, "4:2:0": half, "4:2:2 with an alpha": alpha}
	type row struct {
		name      string
		format    Format
		label     ColorSpace
		precision int
		transform int // the field, or -1 for a refusal
	}
	rows := []row{
		{"sRGB at 10 bits", FormatJP2, ColorSpaceSRGB, 10, 1},
		{"no label at 10 bits", FormatJP2, ColorSpaceUnspecified, 10, 1},
		{"unknown at 12 bits", FormatJP2, ColorSpaceUnknown, 12, 1},
		{"sYCC at 10 bits", FormatJP2, ColorSpaceSYCC, 10, -1},
		{"sYCC at 8 bits", FormatJP2, ColorSpaceSYCC, 8, 0},
		{"no label at 8 bits", FormatJP2, ColorSpaceUnspecified, 8, 0},
	}
	for _, l := range transformLabels {
		rows = append(rows, row{l.name, FormatJ2K, l.label, l.precision, 1})
		if !l.jp2 {
			continue // refused for any image of three colors; TestEncodeRefusesAnImageYCbCrUnderAnyOtherLabel has each
		}
		jp2 := row{l.name, FormatJP2, l.label, l.precision, -1}
		switch l.label {
		case ColorSpaceSRGB:
			jp2.transform = 1
		case ColorSpaceUnspecified, ColorSpaceUnknown, ColorSpaceSYCC:
			jp2.transform = 0
		}
		rows = append(rows, jp2)
	}
	for _, l := range rows {
		for shape, img := range images {
			for _, lossless := range []bool{true, false} {
				name := fmt.Sprintf("%s, %s, %v, lossless %t", l.name, shape, l.format, lossless)
				o := Options{Format: l.format, Lossless: lossless, ColorSpace: l.label, Precision: l.precision}
				var w, off bytes.Buffer
				err := Encode(&w, img, &o)
				if l.transform < 0 {
					requireRefused(t, err, &w, "an image.YCbCr", "ColorSpaceSYCC", "ColorSpaceSRGB")
					continue
				}
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if got := transformByte(t, w.Bytes()); int(got) != l.transform {
					t.Errorf("%s: the multiple component transformation field is %d", name, got)
				}
				o.DisableColorTransform = true
				if err := Encode(&off, img, &o); err != nil {
					t.Fatal(err)
				}
				if got := transformByte(t, off.Bytes()); got != 0 {
					t.Errorf("%s: with DisableColorTransform the field is %d", name, got)
				}
				if l.transform == 0 && !bytes.Equal(w.Bytes(), off.Bytes()) {
					t.Errorf("%s: DisableColorTransform changes a file that has no transform", name)
				}
			}
		}
	}
}
