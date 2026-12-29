package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"math"
	"math/big"
	"reflect"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// The color specification boxes here are laid out as ITU-T T.814 (06/2019)
// D.4 and T.801 (06/2021) M.11.7.3 define them. No oracle reads a box of
// method 3 or 5, so what a decode returns is held to the texts: the
// conversions to ITU-T H.273 (07/2024) 8.3, computed here in rational numbers
// from its KR and KB and its equations.

// deepRGB is an opaque image of three 16-bit channels of a type the encoder
// does not know, so it is coded as three components and no opacity.
type deepRGB struct {
	w, h int
	at   func(x, y, c int) uint16
}

type deepRGBPixel [3]uint16

func (p deepRGBPixel) RGBA() (r, g, b, a uint32) {
	return uint32(p[0]), uint32(p[1]), uint32(p[2]), 0xFFFF
}

func (m deepRGB) ColorModel() color.Model {
	return color.ModelFunc(func(c color.Color) color.Color {
		r, g, b, _ := c.RGBA()
		return deepRGBPixel{uint16(r), uint16(g), uint16(b)}
	})
}
func (m deepRGB) Bounds() image.Rectangle { return image.Rect(0, 0, m.w, m.h) }
func (m deepRGB) At(x, y int) color.Color {
	return deepRGBPixel{m.at(x, y, 0), m.at(x, y, 1), m.at(x, y, 2)}
}

// colorMethodCodestream codes 17x13 samples of three components, from one end
// of the range to the other, and returns the samples stored, interleaved.
func colorMethodCodestream(t *testing.T, depth int, ht bool) (cs []byte, stored []int64) {
	t.Helper()
	m := deepRGB{17, 13, func(x, y, c int) uint16 {
		if (x/3+y/2)%5 == 0 {
			return []uint16{0, 0xFFFF, 0x8080}[(x+y+c)%3]
		}
		return uint16(x*9973 + y*31337 + c*21001 + x*y*577)
	}}
	var b bytes.Buffer
	if err := Encode(&b, m, &Options{Format: FormatJ2K, Lossless: true, HighThroughput: ht, NumResolutions: 2, Precision: depth}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes(), componentSamples(t, b.Bytes())
}

// componentSamples returns what DecodeFloat does, which converts no color.
func componentSamples(t *testing.T, file []byte) (s []int64) {
	t.Helper()
	f, err := DecodeFloat(bytes.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	for i := range f.Components[0] {
		for _, p := range f.Components {
			s = append(s, int64(p[i]))
		}
	}
	return s
}

// colorFile is a file of one brand around a codestream, with the given color
// specification boxes.
func colorFile(t *testing.T, brand string, cs []byte, colr ...[]byte) []byte {
	t.Helper()
	hdr := jp2hBox(t, cs)
	boxes := withoutBox("colr")(splitJP2(t, hdr.body))
	for _, c := range colr {
		boxes = append(boxes, jp2Child{"colr", c})
	}
	return jp2File(ftypBox(brand, brand), jp2Child{"jp2h", joinJP2(boxes)}, jp2Child{"jp2c", cs})
}

func parameterizedColr(primaries, transfer, matrix uint16, full bool) []byte {
	b := []byte{5, 0, 1}
	for _, v := range []uint16{primaries, transfer, matrix} {
		b = binary.BigEndian.AppendUint16(b, v)
	}
	if full {
		return append(b, 0x80)
	}
	return append(b, 0x7F) // the reserved bits set: they are not the flag
}

// lumaWeights are KR and KB of H.273 Table 4, in ten-thousandths.
type lumaWeights struct{ kr, kb int64 }

var (
	bt709  = &lumaWeights{2126, 722}
	fcc    = &lumaWeights{3000, 1100}
	bt601  = &lumaWeights{2990, 1140}
	st240  = &lumaWeights{2120, 870}
	bt2020 = &lumaWeights{2627, 593}
)

// rgb inverts H.273 equations 45 to 47, and 30 to 32 or 36 to 38, for one
// pixel. Each result is a pair, the same twice but where the value is exactly
// a half between two integers, which may go to either.
func (k *lumaWeights) rgb(y, cb, cr int64, depth int, full bool) (out [3][2]int64) {
	peak := int64(1)<<depth - 1
	rat := big.NewRat
	scaled := func(v, zero, span int64) *big.Rat { return rat((v-zero)*peak, span) }
	step := int64(1) << (depth - 8)
	ey, pb, pr := scaled(y, 0, peak), scaled(cb, 128*step, peak), scaled(cr, 128*step, peak)
	if !full {
		ey, pb, pr = scaled(y, 16*step, 219*step), scaled(cb, 128*step, 224*step), scaled(cr, 128*step, 224*step)
	}
	mul := func(a, b *big.Rat) *big.Rat { return new(big.Rat).Mul(a, b) }
	r := new(big.Rat).Add(ey, mul(rat(2*(10000-k.kr), 10000), pr))
	b := new(big.Rat).Add(ey, mul(rat(2*(10000-k.kb), 10000), pb))
	g := new(big.Rat).Sub(ey, mul(rat(k.kr, 10000), r))
	g = mul(g.Sub(g, mul(rat(k.kb, 10000), b)), rat(10000, 10000-k.kr-k.kb))
	for i, v := range []*big.Rat{r, g, b} {
		twice := new(big.Rat).Add(mul(v, rat(2, 1)), rat(1, 1)) // floor(v + 1/2) is floor(twice / 2)
		n := new(big.Int).Div(twice.Num(), new(big.Int).Mul(twice.Denom(), big.NewInt(2))).Int64()
		half := new(big.Rat).Sub(rat(n, 1), v).Cmp(rat(1, 2)) == 0
		clip := func(n int64) int64 { return max(0, min(peak, n)) }
		out[i] = [2]int64{clip(n), clip(n)}
		if half {
			out[i][1] = clip(n - 1)
		}
	}
	return out
}

// checkColors holds the pixels of an image.RGBA or image.RGBA64 to the stored
// samples, converted where k is not nil.
func checkColors(t *testing.T, img image.Image, stored []int64, depth int, k *lumaWeights, full bool) {
	t.Helper()
	b := img.Bounds()
	peak := int64(1)<<depth - 1
	differ, worst := 0, int64(0)
	for i := 0; i < len(stored)/3; i++ {
		s := stored[3*i:][:3]
		want := [3][2]int64{{s[0], s[0]}, {s[1], s[1]}, {s[2], s[2]}}
		if k != nil {
			want = k.rgb(s[0], s[1], s[2], depth, full)
		}
		var got [3]int64
		switch m := img.(type) {
		case *image.RGBA:
			p := m.Pix[4*i:]
			got = [3]int64{int64(p[0]), int64(p[1]), int64(p[2])}
		case *image.RGBA64:
			c := m.RGBA64At(i%b.Dx(), i/b.Dx())
			got = [3]int64{int64(c.R), int64(c.G), int64(c.B)}
			for c := range want {
				want[c] = [2]int64{want[c][0] * 65535 / peak, want[c][1] * 65535 / peak}
			}
		default:
			t.Fatalf("Decode returned %T", img)
		}
		for c := range got {
			if got[c] != want[c][0] && got[c] != want[c][1] {
				differ++
				worst = max(worst, int64(math.Abs(float64(got[c]-want[c][0]))))
			}
		}
	}
	if differ > 0 {
		t.Errorf("%d of %d samples differ, by up to %d", differ, len(stored), worst)
	}
}

// TestColorMethodsOfJPHAndJPX holds defect 151 over the table of brand, method,
// matrix, range and depth, and of files with several boxes. Decode ignored a
// color specification box of method 3 or 5 in every file, as T.800 Table I.9
// has a reader of a JP2 file do; T.814 Table D.1 defines both for a JPH file
// and T.801 Table M.22 for a JPX file. YCbCr came back as RGB. Every case
// holds DecodeMetadata, image.DecodeConfig and DecodeFloat as well as Decode,
// and that with Config.MatchOpenJPEG the file decodes as a JP2 file with the
// same boxes, which is how OpenJPEG reads it.
//
// Under the race detector it is one file in seven, of every brand and both
// coders. Each is read on one goroutine, in which the detector has nothing to
// find; what that build still holds is that pooled buffers overwritten at their
// return change no sample. Every file is read without it.
func TestColorMethodsOfJPHAndJPX(t *testing.T) {
	profile := []byte("a profile of any class; nothing here reads it")
	icc := func(method byte) []byte { return append([]byte{method, 0, 1}, profile...) }
	param := parameterizedColr
	points := func(p, tr, m uint16, full bool) *ColorCodePoints {
		return &ColorCodePoints{Primaries: p, Transfer: tr, Matrix: m, FullRange: full}
	}
	vendor := append([]byte{4, 0, 1}, make([]byte, 16)...)
	type result struct {
		space  ColorSpace
		icc    bool
		points *ColorCodePoints
		k      *lumaWeights
		full   bool
		sycc   bool // converted by METH 1, which other tests hold
	}
	type tcase struct {
		name  string
		depth int
		colr  [][]byte
		ext   result // for jph and jpx
		jp2   result // for jp2
	}
	unspecified := result{space: ColorSpaceUnspecified}
	profiled := result{space: ColorSpaceUnknown, icc: true}
	srgb, sycc := result{space: ColorSpaceSRGB}, result{space: ColorSpaceSYCC, sycc: true}
	cases := []tcase{
		{"METH 1 sRGB", 8, [][]byte{enumColr(16)}, srgb, srgb},
		{"METH 1 sYCC", 8, [][]byte{enumColr(18)}, sycc, sycc},
		{"METH 2", 8, [][]byte{icc(2)}, profiled, profiled},
		{"METH 3", 8, [][]byte{icc(3)}, profiled, unspecified},
		{"METH 3, 12 bits", 12, [][]byte{icc(3)}, profiled, unspecified},
		{"METH 4", 8, [][]byte{vendor}, unspecified, unspecified},
		{"METH 3, then sYCC", 8, [][]byte{icc(3), enumColr(18)}, profiled, sycc},
		{"sYCC, then METH 3", 8, [][]byte{enumColr(18), icc(3)}, sycc, sycc},
		{"sYCC, then METH 5", 8, [][]byte{enumColr(18), param(9, 16, 9, true)}, sycc, sycc},
		{"METH 5, then sYCC", 8, [][]byte{param(9, 16, 9, true), enumColr(18)},
			result{space: ColorSpaceUnknown, points: points(9, 16, 9, true), k: bt2020, full: true}, sycc},
		{"METH 4, then METH 5", 8, [][]byte{vendor, param(1, 1, 1, false)},
			result{space: ColorSpaceUnknown, points: points(1, 1, 1, false), k: bt709}, unspecified},
		{"METH 2, then METH 5", 8, [][]byte{icc(2), param(1, 1, 1, true)}, profiled, profiled},
		{"METH 5, then METH 3", 8, [][]byte{param(1, 1, 1, true), icc(3)},
			result{space: ColorSpaceUnknown, points: points(1, 1, 1, true), k: bt709, full: true}, unspecified},
		{"sRGB, then a METH 5 box cut short", 8, [][]byte{enumColr(16), {5, 0, 1, 0, 1}}, srgb, srgb},
		{"narrow range at 7 bits", 7, [][]byte{param(1, 1, 1, false)},
			result{space: ColorSpaceUnknown, points: points(1, 1, 1, false)}, unspecified},
		{"full range at 7 bits", 7, [][]byte{param(1, 1, 1, true)},
			result{space: ColorSpaceUnknown, points: points(1, 1, 1, true)}, unspecified},
		{"narrow range of no conversion at 7 bits", 7, [][]byte{param(1, 1, 8, false)},
			result{space: ColorSpaceUnknown, points: points(1, 1, 8, false)}, unspecified},
	}
	for _, m := range []struct {
		matrix uint16
		k      *lumaWeights
	}{{0, nil}, {1, bt709}, {2, nil}, {4, fcc}, {5, bt601}, {6, bt601}, {7, st240}, {8, nil}, {9, bt2020}, {10, nil}, {14, nil}, {999, nil}} {
		for _, full := range []bool{true, false} {
			for _, depth := range []int{8, 10, 12, 16} {
				cases = append(cases, tcase{fmt.Sprintf("METH 5, matrix %d, full %v, %d bits", m.matrix, full, depth), depth,
					[][]byte{param(9, 16, m.matrix, full)},
					result{space: ColorSpaceUnknown, points: points(9, 16, m.matrix, full), k: m.k, full: full}, unspecified})
			}
		}
	}
	type key struct {
		depth int
		ht    bool
	}
	streams := map[key][]byte{}
	samples := map[key][]int64{}
	tried := 0
	for _, c := range cases {
		for _, ht := range []bool{true, false} {
			k := key{c.depth, ht}
			if streams[k] == nil {
				streams[k], samples[k] = colorMethodCodestream(t, c.depth, ht)
			}
			for _, brand := range []string{"jph ", "jpx ", "jp2 "} {
				if tried++; underRaceDetector && tried%7 != 1 {
					continue
				}
				want := c.ext
				if brand == "jp2 " {
					want = c.jp2
				}
				t.Run(fmt.Sprintf("%s/HT %v/%s", c.name, ht, brand), func(t *testing.T) {
					stored := samples[k]
					file := colorFile(t, brand, streams[k], c.colr...)
					md, err := DecodeMetadata(bytes.NewReader(file))
					if err != nil {
						t.Fatal(err)
					}
					if md.ColorSpace != want.space || bytes.Equal(md.ICCProfile, profile) != want.icc || (md.ICCProfile != nil) != want.icc {
						t.Errorf("DecodeMetadata: ColorSpace %d and a %d-byte profile, want %d and a profile %v",
							md.ColorSpace, len(md.ICCProfile), want.space, want.icc)
					}
					converted := false
					if md.CodePoints != nil {
						converted, md.CodePoints.Converted = md.CodePoints.Converted, false
					}
					if !reflect.DeepEqual(md.CodePoints, want.points) {
						t.Errorf("DecodeMetadata: CodePoints %+v, want %+v", md.CodePoints, want.points)
					}
					if got := componentSamples(t, file); !reflect.DeepEqual(got, stored) {
						t.Error("DecodeFloat does not return the stored samples")
					}

					matched, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
					if err != nil {
						t.Fatalf("with MatchOpenJPEG: %v", err)
					}
					// A JP2 file of sYCC comes back as its planes, and as
					// OpenJPEG's RGB only with the option (defect 148).
					asJP2, err := DecodeConfig(bytes.NewReader(colorFile(t, "jp2 ", streams[k], c.colr...)), &Config{MatchOpenJPEG: c.jp2.sycc})
					if err != nil || !reflect.DeepEqual(matched, asJP2) {
						t.Errorf("with MatchOpenJPEG the image is not that of a JP2 file with the same boxes (%v)", err)
					}

					img, err := Decode(bytes.NewReader(file))
					cfg, _, cerr := image.DecodeConfig(bytes.NewReader(file))
					if err != nil || cerr != nil {
						t.Fatalf("Decode: %v; image.DecodeConfig: %v", err, cerr)
					}
					if cfg.ColorModel != img.ColorModel() {
						t.Errorf("image.DecodeConfig's color model is not that of the %T Decode returns", img)
					}
					// Held to the samples: a file with no color box has the stored ones.
					if want.points != nil {
						asStored := decodeBytes(t, colorFile(t, "jp2 ", streams[k]))
						if changed := !reflect.DeepEqual(img, asStored); converted != changed {
							t.Errorf("CodePoints.Converted is %v, and that Decode changed the samples is %v", converted, changed)
						}
					}
					if want.sycc {
						asSYCC := decodeBytes(t, colorFile(t, "jp2 ", streams[k], enumColr(18)))
						if !reflect.DeepEqual(img, asSYCC) {
							t.Error("the image is not that of a JP2 file with an sYCC box alone")
						}
						return
					}
					if c.depth < 8 { // scaled to 8 bits, so held to a file that names no color
						if !reflect.DeepEqual(img, decodeBytes(t, colorFile(t, "jp2 ", streams[k]))) {
							t.Error("the image is not the stored samples")
						}
						return
					}
					checkColors(t, img, stored, c.depth, want.k, want.full)
				})
			}
		}
	}
}

// TestCodePointsAreAppliedToTheChannels holds METH 5 where the components are
// not simply three of one size: one component, which has no color to convert;
// one of which a palette makes three colors;
// the three stored in another order, which the channel definition box gives;
// a straight opacity beside them; and chroma on a grid of half the size, whose
// samples are repeated over the pixels each covers before the conversion, as
// they are for sYCC.
func TestCodePointsAreAppliedToTheChannels(t *testing.T) {
	full, narrow := parameterizedColr(1, 1, 1, true), parameterizedColr(1, 1, 1, false)
	cs, stored := colorMethodCodestream(t, 8, true)

	t.Run("channel definition order", func(t *testing.T) {
		file := editJP2(t, colorFile(t, "jph ", cs, narrow), withBox("cdef", cdefBody([3]uint16{0, 0, 3}, [3]uint16{1, 0, 1}, [3]uint16{2, 0, 2})))
		var ordered []int64
		for i := 0; i < len(stored); i += 3 {
			ordered = append(ordered, stored[i+1], stored[i+2], stored[i])
		}
		checkColors(t, decodeBytes(t, file), ordered, 8, bt709, false)
	})

	t.Run("one component", func(t *testing.T) {
		g := image.NewGray(image.Rect(0, 0, 9, 7))
		for i := range g.Pix {
			g.Pix[i] = uint8(i * 4)
		}
		var b bytes.Buffer
		if err := Encode(&b, g, &Options{Format: FormatJ2K, Lossless: true, HighThroughput: true, NumResolutions: 2}); err != nil {
			t.Fatal(err)
		}
		for _, colr := range [][]byte{full, narrow} {
			file := colorFile(t, "jph ", b.Bytes(), colr)
			if m, ok := decodeBytes(t, file).(*image.Gray); !ok || !bytes.Equal(m.Pix, g.Pix) {
				t.Errorf("flag %#x: not the gray image coded", colr[len(colr)-1])
			}
			if cfg, _, err := image.DecodeConfig(bytes.NewReader(file)); err != nil || cfg.ColorModel != color.GrayModel {
				t.Errorf("flag %#x: image.DecodeConfig: %v, or not the gray model", colr[len(colr)-1], err)
			}
			checkConverted(t, file, false)
		}
	})

	// The rule is about the image's colors, which a palette makes of one
	// component: three columns of 8 bits are converted, and of 7 bits are not.
	for _, depth := range []int{8, 7} {
		t.Run(fmt.Sprintf("a palette of %d bits", depth), func(t *testing.T) {
			entry := func(e, c int) uint64 { return uint64((e*(97+31*c) + 11*c) % (1 << depth)) }
			bi := byte(depth - 1)
			indexed := editJP2(t, readOracle(t, "pclr.jp2"), replacedBox("pclr", pclrBody(256, []byte{bi, bi, bi}, entry)))
			parts := splitJP2(t, indexed)
			for i := range parts {
				if parts[i].typ == "ftyp" {
					parts[i] = ftypBox("jph ", "jph ")
				}
			}
			file := editJP2(t, joinJP2(parts), replacedBox("colr", narrow))
			checkConverted(t, file, !reflect.DeepEqual(decodeBytes(t, file), decodeBytes(t, indexed)))
			if depth < 8 {
				if !reflect.DeepEqual(decodeBytes(t, file), decodeBytes(t, indexed)) {
					t.Error("the image is not the stored samples")
				}
				return
			}
			var want []int64
			for _, v := range componentSamples(t, indexed) {
				want = append(want, int64(entry(int(v), 0)), int64(entry(int(v), 1)), int64(entry(int(v), 2)))
			}
			checkColors(t, decodeBytes(t, file), want, 8, bt709, false)
		})
	}

	for _, subsampled := range []bool{false, true} {
		t.Run(fmt.Sprintf("with an opacity, subsampled %v", subsampled), func(t *testing.T) {
			src := transformImage(12, 10)
			o := &Options{Format: FormatJ2K, Lossless: true, HighThroughput: true, NumResolutions: 2}
			if subsampled {
				o.ComponentSubsampling = []image.Point{{X: 1, Y: 1}, {X: 2, Y: 2}, {X: 2, Y: 2}, {X: 1, Y: 1}}
			}
			var b bytes.Buffer
			if err := Encode(&b, src, o); err != nil {
				t.Fatal(err)
			}
			opacity := withBox("cdef", cdefBody([3]uint16{0, 0, 1}, [3]uint16{1, 0, 2}, [3]uint16{2, 0, 3}, [3]uint16{3, 1, 0}))
			file := editJP2(t, colorFile(t, "jph ", b.Bytes(), full), opacity)
			checkConverted(t, file, true)
			img, ok := decodeBytes(t, file).(*image.NRGBA)
			if !ok {
				t.Fatal("not an *image.NRGBA")
			}
			var want []int64
			for y := 0; y < 10; y++ {
				for x := 0; x < 12; x++ {
					cx, cy := x, y
					if subsampled {
						cx, cy = x&^1, y&^1 // Encode subsamples by taking the first of each two
					}
					want = append(want, int64(src.NRGBAAt(x, y).R), int64(src.NRGBAAt(cx, cy).G), int64(src.NRGBAAt(cx, cy).B))
					if got := img.NRGBAAt(x, y).A; got != src.NRGBAAt(x, y).A {
						t.Fatalf("the opacity at (%d, %d) is %d, coded %d", x, y, got, src.NRGBAAt(x, y).A)
					}
				}
			}
			checkColors(t, &image.RGBA{Pix: img.Pix, Stride: img.Stride, Rect: img.Rect}, want, 8, bt709, true)
		})
	}
}

// checkConverted holds Metadata.CodePoints.Converted to what Decode did.
func checkConverted(t *testing.T, file []byte, want bool) {
	t.Helper()
	md, err := DecodeMetadata(bytes.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	if md.CodePoints == nil || md.CodePoints.Converted != want {
		t.Errorf("CodePoints is %+v, want Converted %v", md.CodePoints, want)
	}
}

// TestAFileDecodeRefusesIsNotConverted holds Converted of a file of signed
// samples, which Decode refuses and DecodeInt16 returns as coded.
//
// It holds defect 223 as well: Converted was worked out from the channels alone,
// and was true for a file that Decode refuses for its main header. There is a
// file here for each kind of refusal that the boxes and the main header show,
// each made from one that is converted. A file too large to decode whole is
// converted, since an area of it is returned so.
func TestAFileDecodeRefusesIsNotConverted(t *testing.T) {
	src := &Int16Image{Width: 4, Height: 4, BitDepth: 12, Components: make([][]int16, 3)}
	for c := range src.Components {
		for i := 0; i < 16; i++ {
			src.Components[c] = append(src.Components[c], int16(i*200-1500+c))
		}
	}
	var b bytes.Buffer
	if err := EncodeInt16(&b, src, &Options{Format: FormatJ2K, HighThroughput: true, NumResolutions: 1}); err != nil {
		t.Fatal(err)
	}
	file := colorFile(t, "jph ", b.Bytes(), parameterizedColr(1, 1, 1, true))
	if _, err := Decode(bytes.NewReader(file)); err == nil {
		t.Fatal("Decode returned signed samples as an image.Image")
	}
	checkConverted(t, file, false)
	m, err := DecodeInt16(bytes.NewReader(file))
	if err != nil || !reflect.DeepEqual(m.Components, src.Components) {
		t.Errorf("DecodeInt16 does not return the samples coded: %v", err)
	}

	t.Cleanup(func() { SetDefaultTolerance(0) })
	part1, _ := colorMethodCodestream(t, 8, false)
	ht, _ := colorMethodCodestream(t, 8, true)
	full := parameterizedColr(1, 13, 1, true)
	// The palette makes three planes beside the one of the component.
	palette := func(t *testing.T, cs []byte) []byte {
		pclr := pclrBody(256, []byte{7, 7, 7}, func(e, c int) uint64 { return uint64((e*(97+31*c) + 11*c) % 256) })
		boxes := edits(withBox("pclr", pclr), withBox("cmap", cmapBody([3]int{0, 1, 0}, [3]int{0, 1, 1}, [3]int{0, 1, 2})))
		return editJP2(t, colorFile(t, "jpx ", cs, full), boxes)
	}
	inFile := func(t *testing.T, cs []byte) []byte { return colorFile(t, "jpx ", cs, full) }
	style := func(v byte) extEdit { return patched(codestream.COD, 8, v) }
	coc := func(at int, by byte, comps ...uint8) extEdit {
		return func(t *testing.T, cs []byte) []byte {
			sp := append([]byte(nil), codSPcod(t, cs)...)
			sp[at] ^= by
			for _, c := range comps {
				cs = inMainHeader(t, cs, cocFor(c, 0, sp...))
			}
			return cs
		}
	}
	nlt := func(kind byte) extEdit { return addMain(codestream.NLT, 0xFF, 0xFF, 7, kind) }
	// tiles makes the image one of n by n tiles, the first of which is the image
	// that was there, or as much of it as a tile w by h has, and the others
	// tile-parts of the given bytes.
	tiles := func(n, w, h int, body ...byte) extEdit {
		return func(t *testing.T, cs []byte) []byte {
			u32 := func(a, b int) []byte {
				return binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, uint32(a)), uint32(b))
			}
			cs = csEdits(patched(codestream.SIZ, 2, u32(n*w, n*h)...), patched(codestream.SIZ, 18, u32(w, h)...))(t, cs)
			out := bytes.TrimSuffix(cs, []byte{0xFF, 0xD9})
			for i := 1; i < n*n; i++ {
				out = append(out, 0xFF, 0x90, 0, 10, byte(i>>8), byte(i), 0, 0, 0, byte(14+len(body)), 0, 1, 0xFF, 0x93)
				out = append(out, body...)
			}
			return append(out, 0xFF, 0xD9)
		}
	}
	// 3x4096 samples in a tile, and 1x1920: 160x160 and 256x256 tiles of them are
	// more than 2^28, the second with its palette's planes.
	// 172x172 tiles of 32x32 in six resolutions have 532,512 of them, and as many
	// packets, over the 2^19 a decode sets up for a file with fewer bytes.
	var large, deep bytes.Buffer
	for b, size := range map[*bytes.Buffer][2]int{&large: {64, 1}, &deep: {32, 6}} {
		m := deepRGB{size[0], size[0], func(x, y, c int) uint16 { return uint16(x*9973 + y*31337 + c*21001) }}
		if err := Encode(b, m, &Options{Format: FormatJ2K, Lossless: true, NumResolutions: size[1], Precision: 8}); err != nil {
			t.Fatal(err)
		}
	}
	type refusal struct {
		name string
		base []byte
		edit extEdit
		file func(*testing.T, []byte) []byte
		want string // what Decode says, or "" where it returns the image
		// converted is what the headers show.
		converted bool
	}
	gray := oracleFile(t, extGray)
	for _, c := range []refusal{
		{"as it is", part1, csEdits(), inFile, "", true},
		{"HT as it is", ht, csEdits(), inFile, "", true},
		{"a palette as it is", gray, csEdits(), palette, "", true},
		// checkFeatures.
		{"bypass", part1, style(0x01), inFile, "code-block style 0x01", false},
		{"termination on each pass", part1, style(0x04), inFile, "code-block style 0x04", false},
		{"the reserved style bit", part1, style(0x80), inFile, "code-block style 0x80", false},
		{"HT and Part 1 mixed", ht, style(0xC0), inFile, "code-block style 0xC0", false},
		{"PPM", part1, addMain(codestream.PPM, 0), inFile, "PPM (packet headers", false},
		{"PPT in the main header", part1, addMain(codestream.PPT, 0), inFile, "PPT in the main header", false},
		{"NLT type 0", part1, nlt(0), inFile, "NLT type 0", false},
		{"NLT type 1", part1, nlt(1), inFile, "NLT type 1", false},
		{"NLT type 2", part1, nlt(2), inFile, "NLT type 2", false},
		{"a reserved NLT type", part1, nlt(7), inFile, "NLT type 7", false},
		// foldComponents, and a COC on each component that says one thing.
		{"a COC of other levels", part1, coc(0, 1, 1), inFile, "decomposition levels against", false},
		{"a COC of another code-block size", part1, coc(1, 7, 1), inFile, "code-blocks against", false},
		{"a COC of another wavelet", part1, coc(4, 1, 1), inFile, "wavelet transform", false},
		{"COCs that say what the COD does", part1, coc(0, 0, 0, 1, 2), inFile, "", true},
		// checkExtensions: by Rsiz, by a segment, by a field and by CAP.
		{"Rsiz, a DC offset", part1, withRsiz(0x8001), inFile, "a variable DC offset (Rsiz 0x8001", false},
		{"DCO", part1, addMain(codestream.DCO, 1, 0, 100, 0, 100, 0, 100), inFile, "a variable DC offset (DCO", false},
		{"SEC", part1, afterSIZ(codestream.SEC, 0, 0x80, 0, 0, 0, 0, 0), inFile, "JPSEC protection", false},
		{"a kernel of Part 2", part1, patched(codestream.COD, 9, 2), inFile, "an arbitrary wavelet kernel", false},
		{"a code-block partition with an offset", part1, patched(codestream.COD, 0, 0x08), inFile, "a code-block partition with an offset", false},
		{"a capability of Part 17", part1, csEdits(withRsiz(0x4000), afterSIZ(codestream.CAP, 0, 0, 0x80, 0, 0, 0)), inFile, "a capability of ISO/IEC 15444-17", false},
		// planChannels. A signed channel is above.
		{"components of two depths", part1, patched(codestream.SIZ, 36+3, 8), inFile, "components of different precisions", false},
		// The samples a decode may hold, which an area of the file is within.
		{"three planes past the limit", large.Bytes(), tiles(160, 64, 64, 0, 0, 0), inFile, "are more than the 268435456 samples", true},
		{"a palette past the limit", gray, tiles(200, 48, 40, 0, 0, 0), palette, "1 component planes and 3 palette channels", true},
		// What the headers do not show.
		{"bypass in a tile-part header", part1, tileCOD(8, 0x01), inFile, "code-block style 0x01", true},
		{"more tiles than its bytes hold", part1, patched(codestream.SIZ, 18, 0, 0, 0, 1, 0, 0, 0, 1), inFile, "220 of the 221 tiles are not in the codestream", true},
		{"more resolutions than its bytes hold", deep.Bytes(), tiles(172, 32, 32, 0), inFile, "set up for a codestream that is not complete", true},
		{"a codestream cut short", part1, func(_ *testing.T, cs []byte) []byte { return cs[:len(cs)-40] }, inFile, "is cut short", true},
	} {
		file := c.file(t, c.edit(t, c.base))
		for _, tol := range []Tolerance{Strict, Tolerant} {
			SetDefaultTolerance(tol)
			t.Run(fmt.Sprintf("%s, %v", c.name, tol), func(t *testing.T) {
				checkConverted(t, file, c.converted)
				_, err := Decode(bytes.NewReader(file))
				switch {
				case c.want == "" || tol == Tolerant && (c.name == "a codestream cut short" || c.name == "more tiles than its bytes hold"):
					if err != nil {
						t.Errorf("Decode: %v", err)
					}
				case err == nil || !strings.Contains(err.Error(), c.want):
					t.Errorf("Decode: %v, want one that says %q", err, c.want)
				}
				if !strings.HasSuffix(c.name, "past the limit") {
					return
				}
				// The first tile is the file it was made from.
				area := image.Rect(5, 3, 37, 29)
				got, err := DecodeConfig(bytes.NewReader(file), &Config{DecodeArea: &area})
				if err != nil {
					t.Fatalf("DecodeConfig of an area: %v", err)
				}
				small := c.file(t, c.base)
				checkConverted(t, small, true)
				want, err := DecodeConfig(bytes.NewReader(small), &Config{DecodeArea: &area})
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Error("an area of the file is not that area of the image in its first tile")
				}
				asStored, err := DecodeConfig(bytes.NewReader(file), &Config{DecodeArea: &area, MatchOpenJPEG: true})
				if err != nil || reflect.DeepEqual(got, asStored) {
					t.Errorf("an area of the file is as stored, and not converted (%v)", err)
				}
			})
		}
	}
}

// TestAShortParameterizedColorIsAnError holds a METH 5 box that ends before
// its last field to an error in the formats that define it. A JP2 file's is
// ignored like any other of that method.
func TestAShortParameterizedColorIsAnError(t *testing.T) {
	cs, _ := colorMethodCodestream(t, 8, true)
	box := parameterizedColr(1, 1, 1, true)
	for _, brand := range []string{"jph ", "jpx ", "jp2 "} {
		file := colorFile(t, brand, cs, box[:len(box)-1])
		for _, e := range fileDecodes {
			if e.name == "DecodeInt16" || e.name == "DecodeHalf" {
				continue // the samples are neither
			}
			if err := e.run(file); (err != nil) != (brand != "jp2 ") {
				t.Errorf("%s, %s: %v", brand, e.name, err)
			}
		}
	}
}
