package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"strconv"
	"strings"
	"testing"
)

// paintedImage is an image of a type no package but this test knows: a color
// model and a function for its colors.
type paintedImage struct {
	model color.Model
	rect  image.Rectangle
	at    func(x, y int) color.Color
}

func (p paintedImage) ColorModel() color.Model { return p.model }
func (p paintedImage) Bounds() image.Rectangle { return p.rect }
func (p paintedImage) At(x, y int) color.Color { return p.at(x, y) }

// gray12 is a 12-bit gray sample, the color of a caller's own type: its RGBA
// repeats the high bits below the low ones, as the image package widens 8 to
// 16.
type gray12 uint16

func (g gray12) RGBA() (r, gr, b, a uint32) {
	v := uint32(g)<<4 | uint32(g)>>8
	return v, v, v, 0xFFFF
}

// rgb565 is a color of 5, 6 and 5 bits.
type rgb565 uint16

func (c rgb565) RGBA() (r, g, b, a uint32) {
	return uint32(c>>11) * 0xFFFF / 31, uint32(c>>5&63) * 0xFFFF / 63, uint32(c&31) * 0xFFFF / 31, 0xFFFF
}

// stirred is a 16-bit value that differs between neighbors, between channels
// and between its two bytes.
func stirred(x, y, c int) uint16 {
	return uint16(uint32(x*7+y*13+c*29+100)*2654435761>>7) | 1
}

// storedSamples encodes m losslessly, in a JP2 file with both block coders
// and as a raw codestream (inks in JP2 alone), and returns the depth and the
// samples each holds, pixel by pixel, which DecodeFloat returns as they are
// stored. The file has to decode as an image too. The two formats hold the
// same samples for every image but one of Y, Cb and Cr, whose planes only a
// JP2 file can say it holds: raw is then the RGB of them.
func storedSamples(t *testing.T, m image.Image) (depth int, pixels, raw [][]int) {
	t.Helper()
	planes := m.ColorModel() == color.YCbCrModel || m.ColorModel() == color.NYCbCrAModel
	for _, o := range []Options{{Format: FormatJP2}, {Format: FormatJ2K}, {Format: FormatJP2, HighThroughput: true}} {
		if o.Format == FormatJ2K && m.ColorModel() == color.CMYKModel {
			continue
		}
		o.Lossless = true
		var buf bytes.Buffer
		if err := Encode(&buf, m, &o); err != nil {
			t.Fatalf("Encode as %v: %v", o.Format, err)
		}
		meta, err := DecodeMetadata(bytes.NewReader(buf.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		f, err := DecodeFloat(bytes.NewReader(buf.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Decode(bytes.NewReader(buf.Bytes())); err != nil {
			t.Fatalf("Decode refuses the file: %v", err)
		}
		got := make([][]int, f.Width*f.Height)
		for p := range got {
			for _, plane := range f.Components {
				got[p] = append(got[p], int(plane[p]))
			}
		}
		if meta.BitsPerComponent[0] != depth && depth != 0 {
			t.Fatalf("stored in %d bits as %v, and in %d before", meta.BitsPerComponent[0], o.Format, depth)
		}
		depth = meta.BitsPerComponent[0]
		if o.Format == FormatJ2K {
			raw = got
			if !planes && fmt.Sprint(raw) != fmt.Sprint(pixels) {
				t.Fatalf("the samples differ between formats")
			}
			continue
		}
		if pixels != nil && fmt.Sprint(got) != fmt.Sprint(pixels) {
			t.Fatalf("the samples differ between block coders")
		}
		pixels = got
	}
	return depth, pixels, raw
}

// TestEncodeStoresEveryImageTypeExactly holds a lossless encode of every
// image type of package image, and of types of a caller's own, to the depth
// and the samples written out here for each pixel from the type's own values.
// Those of a YCbCr are its Y, Cb and Cr in a JP2 file, which Decode returns
// in the type they came in (defect 148), and in a raw codestream, which
// cannot say it holds them, their RGB by color.YCbCrToRGB, the one conversion
// Encode makes. The images start away from the origin, and each is encoded
// again as a single pixel.
//
// Every type but the first six used to be stored in 8 bits, an image of
// 16-bit grays as three components (defect 127), and an image.CMYK as RGB.
func TestEncodeStoresEveryImageTypeExactly(t *testing.T) {
	const w, h = 9, 7
	rect := image.Rect(-3, 5, -3+w, 5+h)
	hi := func(x, y, c int) uint8 { return uint8(stirred(x, y, c) >> 8) }
	each := func(set func(x, y int)) {
		for y := rect.Min.Y; y < rect.Max.Y; y++ {
			for x := rect.Min.X; x < rect.Max.X; x++ {
				set(x, y)
			}
		}
	}

	gray, gray16 := image.NewGray(rect), image.NewGray16(rect)
	rgba, rgba64 := image.NewRGBA(rect), image.NewRGBA64(rect)
	nrgba, nrgba64 := image.NewNRGBA(rect), image.NewNRGBA64(rect)
	alpha, alpha16, cmyk := image.NewAlpha(rect), image.NewAlpha16(rect), image.NewCMYK(rect)
	nycbcra := image.NewNYCbCrA(rect, image.YCbCrSubsampleRatio444)
	each(func(x, y int) {
		gray.SetGray(x, y, color.Gray{Y: hi(x, y, 0)})
		gray16.SetGray16(x, y, color.Gray16{Y: stirred(x, y, 0)})
		a, a16 := hi(x, y, 3), stirred(x, y, 3)
		rgba.SetRGBA(x, y, color.RGBA{R: hi(x, y, 0) % (a/2 + 1), G: hi(x, y, 1) % (a/2 + 1), B: a, A: a})
		rgba64.SetRGBA64(x, y, color.RGBA64{R: stirred(x, y, 0) % a16, G: stirred(x, y, 1) % a16, B: a16, A: a16})
		nrgba.SetNRGBA(x, y, color.NRGBA{R: hi(x, y, 0), G: hi(x, y, 1), B: hi(x, y, 2), A: a})
		nrgba64.SetNRGBA64(x, y, color.NRGBA64{R: stirred(x, y, 0), G: stirred(x, y, 1), B: stirred(x, y, 2), A: a16})
		alpha.SetAlpha(x, y, color.Alpha{A: a})
		alpha16.SetAlpha16(x, y, color.Alpha16{A: a16})
		cmyk.SetCMYK(x, y, color.CMYK{C: hi(x, y, 0), M: hi(x, y, 1), Y: hi(x, y, 2), K: a})
		i := nycbcra.YOffset(x, y)
		nycbcra.Y[i], nycbcra.Cb[i], nycbcra.Cr[i] = hi(x, y, 0), hi(x, y, 1), hi(x, y, 2)
		nycbcra.A[nycbcra.AOffset(x, y)] = a
	})
	paletted := func(p color.Palette) *image.Paletted {
		m := image.NewPaletted(rect, p)
		each(func(x, y int) { m.SetColorIndex(x, y, uint8(int(hi(x, y, 0))%len(p))) })
		return m
	}
	own := func(model color.Model, at func(x, y int) color.Color) image.Image {
		return paintedImage{model, rect, at}
	}
	gray12Model := color.ModelFunc(func(c color.Color) color.Color {
		return gray12(color.Gray16Model.Convert(c).(color.Gray16).Y >> 4)
	})
	rgb565Model := color.ModelFunc(func(c color.Color) color.Color {
		r, g, b, _ := c.RGBA()
		return rgb565(r>>11<<11 | g>>10<<5 | b>>11)
	})

	type imageCase struct {
		name  string
		m     image.Image
		depth int
		want  func(x, y int) []int
		back  string // what Decode returns for the JP2 file
	}
	// raw is what a raw codestream holds of an image, where it is not the same.
	raw := map[string]func(x, y int) []int{}
	one := func(at func(x, y int) int) func(x, y int) []int {
		return func(x, y int) []int { return []int{at(x, y)} }
	}
	cases := []imageCase{
		{"Gray", gray, 8, one(func(x, y int) int { return int(gray.GrayAt(x, y).Y) }), "*image.Gray"},
		{"Gray16", gray16, 16, one(func(x, y int) int { return int(stirred(x, y, 0)) }), "*image.Gray16"},
		{"RGBA", rgba, 8, func(x, y int) []int {
			c := rgba.RGBAAt(x, y)
			return []int{int(c.R), int(c.G), int(c.B), int(c.A)}
		}, "*image.RGBA"},
		{"RGBA64", rgba64, 16, func(x, y int) []int {
			c := rgba64.RGBA64At(x, y)
			return []int{int(c.R), int(c.G), int(c.B), int(c.A)}
		}, "*image.RGBA64"},
		{"NRGBA", nrgba, 8, func(x, y int) []int {
			c := nrgba.NRGBAAt(x, y)
			return []int{int(c.R), int(c.G), int(c.B), int(c.A)}
		}, "*image.NRGBA"},
		{"NRGBA64", nrgba64, 16, func(x, y int) []int {
			c := nrgba64.NRGBA64At(x, y)
			return []int{int(c.R), int(c.G), int(c.B), int(c.A)}
		}, "*image.NRGBA64"},
		{"Alpha", alpha, 8, func(x, y int) []int {
			a := int(hi(x, y, 3))
			return []int{a, a, a, a}
		}, "*image.RGBA"},
		{"Alpha16", alpha16, 16, func(x, y int) []int {
			a := int(stirred(x, y, 3))
			return []int{a, a, a, a}
		}, "*image.RGBA64"},
		{"CMYK", cmyk, 8, func(x, y int) []int {
			return []int{int(hi(x, y, 0)), int(hi(x, y, 1)), int(hi(x, y, 2)), int(hi(x, y, 3))}
		}, "*image.CMYK"},
		{"NYCbCrA", nycbcra, 8, func(x, y int) []int {
			return []int{int(hi(x, y, 0)), int(hi(x, y, 1)), int(hi(x, y, 2)), int(hi(x, y, 3))}
		}, "*image.NYCbCrA"},
		{"a type of 16-bit grays", own(color.Gray16Model, func(x, y int) color.Color { return color.Gray16{Y: stirred(x, y, 0)} }),
			16, one(func(x, y int) int { return int(stirred(x, y, 0)) }), "*image.Gray16"},
		{"a type of 8-bit grays", own(color.GrayModel, func(x, y int) color.Color { return color.Gray{Y: hi(x, y, 0)} }),
			8, one(func(x, y int) int { return int(hi(x, y, 0)) }), "*image.Gray"},
		{"a type of straight 16-bit colors", own(color.NRGBA64Model, func(x, y int) color.Color { return nrgba64.NRGBA64At(x, y) }),
			16, func(x, y int) []int {
				c := nrgba64.NRGBA64At(x, y)
				return []int{int(c.R), int(c.G), int(c.B), int(c.A)}
			}, "*image.NRGBA64"},
		{"a type of inks", own(color.CMYKModel, func(x, y int) color.Color { return cmyk.CMYKAt(x, y) }),
			8, func(x, y int) []int {
				return []int{int(hi(x, y, 0)), int(hi(x, y, 1)), int(hi(x, y, 2)), int(hi(x, y, 3))}
			}, "*image.CMYK"},
		{"a gray color and model of its own", own(gray12Model, func(x, y int) color.Color { return gray12(stirred(x, y, 0) >> 4) }),
			16, one(func(x, y int) int { v := int(stirred(x, y, 0) >> 4); return v<<4 | v>>8 }), "*image.Gray16"},
		{"an opaque color and model of its own", own(rgb565Model, func(x, y int) color.Color { return rgb565(stirred(x, y, 0)) }),
			16, func(x, y int) []int {
				v := int(stirred(x, y, 0))
				return []int{v >> 11 * 0xFFFF / 31, v >> 5 & 63 * 0xFFFF / 63, v & 31 * 0xFFFF / 31}
			}, "*image.RGBA64"},
		{"colors deeper than the model says", own(color.GrayModel, func(x, y int) color.Color { return color.Gray16{Y: stirred(x, y, 0)} }),
			16, one(func(x, y int) int { return int(stirred(x, y, 0)) }), "*image.Gray16"},
		{"alpha the model does not say", own(color.GrayModel, func(x, y int) color.Color { return nrgba.NRGBAAt(x, y) }),
			8, func(x, y int) []int {
				c := nrgba.NRGBAAt(x, y)
				return []int{int(c.R), int(c.G), int(c.B), int(c.A)}
			}, "*image.NRGBA"},
		{"no model", own(nil, func(x, y int) color.Color { return color.Gray16{Y: stirred(x, y, 0)} }),
			16, func(x, y int) []int {
				v := int(stirred(x, y, 0))
				return []int{v, v, v}
			}, "*image.RGBA64"},
	}
	raw["NYCbCrA"] = func(x, y int) []int {
		r, g, b := color.YCbCrToRGB(hi(x, y, 0), hi(x, y, 1), hi(x, y, 2))
		return []int{int(r), int(g), int(b), int(hi(x, y, 3))}
	}
	for _, r := range []image.YCbCrSubsampleRatio{image.YCbCrSubsampleRatio444, image.YCbCrSubsampleRatio422,
		image.YCbCrSubsampleRatio420, image.YCbCrSubsampleRatio440, image.YCbCrSubsampleRatio411, image.YCbCrSubsampleRatio410} {
		m := image.NewYCbCr(rect, r)
		for i := range m.Y {
			m.Y[i] = hi(i, 1, 0)
		}
		for i := range m.Cb {
			m.Cb[i], m.Cr[i] = hi(i, 2, 1), hi(i, 3, 2)
		}
		cases = append(cases, imageCase{r.String(), m, 8, func(x, y int) []int {
			c := m.YCbCrAt(x, y)
			return []int{int(c.Y), int(c.Cb), int(c.Cr)}
		}, "*image.YCbCr"})
		raw[r.String()] = func(x, y int) []int {
			c := m.YCbCrAt(x, y)
			r, g, b := color.YCbCrToRGB(c.Y, c.Cb, c.Cr)
			return []int{int(r), int(g), int(b)}
		}
	}
	pal := func(name string, p color.Palette, depth int, back string, samples ...[]int) {
		m := paletted(p)
		cases = append(cases, imageCase{name, m, depth, func(x, y int) []int { return samples[m.ColorIndexAt(x, y)] }, back})
	}
	pal("Paletted of opaque colors", color.Palette{color.RGBA{1, 2, 3, 255}, color.NRGBA{200, 100, 50, 255}}, 8, "*image.RGBA",
		[]int{1, 2, 3}, []int{200, 100, 50})
	pal("Paletted of grays", color.Palette{color.Black, color.Gray{Y: 77}}, 8, "*image.RGBA", []int{0, 0, 0}, []int{77, 77, 77})
	pal("Paletted of 16-bit colors", color.Palette{color.RGBA64{0x1234, 0x5678, 0x9ABC, 0xFFFF}, color.Gray16{Y: 0x4321}}, 16, "*image.RGBA64",
		[]int{0x1234, 0x5678, 0x9ABC}, []int{0x4321, 0x4321, 0x4321})
	pal("Paletted with a transparent entry", color.Palette{color.RGBA{}, color.RGBA{9, 8, 7, 255}}, 8, "*image.RGBA",
		[]int{0, 0, 0, 0}, []int{9, 8, 7, 255})
	pal("Paletted with premultiplied entries", color.Palette{color.RGBA{100, 50, 25, 128}, color.RGBA{9, 8, 7, 255}}, 8, "*image.RGBA",
		[]int{100, 50, 25, 128}, []int{9, 8, 7, 255})
	pal("Paletted with straight entries", color.Palette{color.NRGBA{200, 100, 50, 128}, color.RGBA{9, 8, 7, 255}}, 8, "*image.NRGBA",
		[]int{200, 100, 50, 128}, []int{9, 8, 7, 255})

	for _, c := range cases {
		for _, size := range []string{"whole", "one pixel"} {
			t.Run(c.name+"/"+size, func(t *testing.T) {
				m, r := c.m, rect
				if size == "one pixel" {
					r = image.Rect(1, 6, 2, 7)
					if s, ok := m.(interface {
						SubImage(image.Rectangle) image.Image
					}); ok {
						m = s.SubImage(r)
					} else {
						p := m.(paintedImage)
						p.rect = r
						m = p
					}
				}
				depth, got, coded := storedSamples(t, m)
				if depth != c.depth {
					t.Fatalf("stored in %d bits, and the image has %d", depth, c.depth)
				}
				for i, px := range got {
					x, y := r.Min.X+i%r.Dx(), r.Min.Y+i/r.Dx()
					if want := c.want(x, y); fmt.Sprint(px) != fmt.Sprint(want) {
						t.Fatalf("pixel (%d,%d) is stored as %v, and the image has %v", x, y, px, want)
					}
					if raw[c.name] == nil {
						continue
					}
					if want := raw[c.name](x, y); fmt.Sprint(coded[i]) != fmt.Sprint(want) {
						t.Fatalf("pixel (%d,%d) is stored in a raw codestream as %v, want %v", x, y, coded[i], want)
					}
				}
				var buf bytes.Buffer
				if err := Encode(&buf, m, &Options{Format: FormatJP2, Lossless: true}); err != nil {
					t.Fatal(err)
				}
				back := decodeBytes(t, buf.Bytes())
				if name := fmt.Sprintf("%T", back); name != c.back {
					t.Errorf("Decode returns a %s, want %s", name, c.back)
				}
				for i := range got {
					x, y := i%r.Dx(), i/r.Dx()
					r1, g1, b1, a1 := back.At(x, y).RGBA()
					r2, g2, b2, a2 := m.At(r.Min.X+x, r.Min.Y+y).RGBA()
					if r1 != r2 || g1 != g2 || b1 != b2 || a1 != a2 {
						t.Fatalf("pixel %d decodes as %x, %x, %x, %x and was %x, %x, %x, %x", i, r1, g1, b1, a1, r2, g2, b2, a2)
					}
				}
			})
		}
	}
}

// TestEncodeTakesAlphaFromAPalettesEntries encodes one pixel of a palette
// whose only entry is translucent. Whether a palette has alpha used to be
// asked by converting color.Transparent with it, which answers with the
// nearest entry, so without a clear entry the alpha was dropped and the color
// left multiplied by it: 100, 50, 25 and opaque (defect 128). It is what
// image/png returns for a file whose tRNS chunk has no zero.
func TestEncodeTakesAlphaFromAPalettesEntries(t *testing.T) {
	want := color.NRGBA{R: 200, G: 100, B: 50, A: 128}
	for _, unused := range []color.Palette{nil, {color.RGBA{R: 1, G: 2, B: 3, A: 255}}} {
		m := image.NewPaletted(image.Rect(0, 0, 1, 1), append(color.Palette{want}, unused...))
		var buf bytes.Buffer
		if err := Encode(&buf, m, &Options{Format: FormatJP2, Lossless: true}); err != nil {
			t.Fatal(err)
		}
		if got := decodeBytes(t, buf.Bytes()).At(0, 0); got != want {
			t.Errorf("with %d entries the pixel decodes as %#v, want %#v", len(m.Palette), got, want)
		}
	}
	// The entry decides though no pixel has it: images that share a palette
	// are stored alike.
	m := image.NewPaletted(image.Rect(0, 0, 1, 1), color.Palette{color.RGBA{R: 1, G: 2, B: 3, A: 255}, want})
	if _, px, _ := storedSamples(t, m); len(px[0]) != 4 {
		t.Errorf("stored in %d components with a translucent entry in the palette, want 4", len(px[0]))
	}
}

// TestLosslessEncodeRefusesColorsWithNoExactForm: a straight and a
// premultiplied color that no one layout holds are refused with Lossless. A
// lossy encode takes them as their RGBA method gives them.
func TestLosslessEncodeRefusesColorsWithNoExactForm(t *testing.T) {
	m := image.NewPaletted(image.Rect(0, 0, 2, 1), color.Palette{
		color.NRGBA{R: 200, G: 100, B: 50, A: 0}, color.RGBA64{R: 1, G: 0x1235, B: 3, A: 0x8001}})
	m.Pix[1] = 1
	var buf bytes.Buffer
	err := Encode(&buf, m, &Options{Lossless: true})
	if err == nil || !strings.Contains(err.Error(), "the colors of the *image.Paletted have no exact form") {
		t.Errorf("not refused by name: %v", err)
	}
	if buf.Len() != 0 {
		t.Errorf("%d bytes written with the refusal", buf.Len())
	}
	if err := Encode(&buf, m, &Options{Quality: 90}); err != nil {
		t.Errorf("lossy: %v", err)
	}
}

// TestEncodeRefusesAnImageWithoutSamples holds the images there is nothing to
// encode in, or too much, to an error that says which. An image.Uniform, an
// empty palette and a nil image used to panic, and an empty image was written
// as a file no decoder reads (defect 139).
func TestEncodeRefusesAnImageWithoutSamples(t *testing.T) {
	short := image.NewPaletted(image.Rect(0, 0, 3, 2), color.Palette{color.Black, color.White})
	short.Pix[4] = 2
	for _, c := range []struct {
		name string
		m    image.Image
		says string
	}{
		{"Uniform", image.NewUniform(color.White), "the image is 2000000000x2000000000, more samples than"},
		{"empty palette", image.NewPaletted(image.Rect(0, 0, 4, 4), nil), "the *image.Paletted has an empty palette"},
		{"index past the palette", short, "pixel (1,1) of the *image.Paletted is index 2, and its palette has 2 colors"},
		{"nil entry", image.NewPaletted(image.Rect(0, 0, 4, 4), color.Palette{nil}), "the *image.Paletted has no color at (0,0)"},
		{"nil", nil, "the image is nil"},
		{"nil *image.Gray", (*image.Gray)(nil), "the image is a nil *image.Gray"},
		{"nil *image.Uniform", (*image.Uniform)(nil), "the image is a nil *image.Uniform"},
		{"0x0", image.NewGray(image.Rectangle{}), "the image is 0x0, and a file holds at least one sample"},
		{"0x5", image.NewRGBA(image.Rect(2, 2, 2, 7)), "the image is 0x5, and"},
		{"5x0", image.NewCMYK(image.Rect(0, 0, 5, 0)), "the image is 5x0, and"},
	} {
		for _, lossless := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/lossless=%v", c.name, lossless), func(t *testing.T) {
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("Encode panics: %v", r)
					}
				}()
				var buf bytes.Buffer
				err := Encode(&buf, c.m, &Options{Lossless: lossless, NumResolutions: 2})
				if err == nil || !strings.Contains(err.Error(), c.says) {
					t.Errorf("error %v, want one that says %q", err, c.says)
				}
				if buf.Len() != 0 {
					t.Errorf("%d bytes written with the refusal", buf.Len())
				}
			})
		}
	}
}

// TestEncodeWritesAnImageCMYKAsItsInks encodes the image.CMYK of the planes
// OpenJPEG's cmyk.jp2 was made from. The file names CMYK as that one does,
// has no channel definition box, and decodes to the same *image.CMYK, whose
// RGB TestCMYKDecodesAsImageCMYK holds to OpenJPEG's. The image used to be
// converted to RGB, and with ColorSpaceCMYK labeled CMYK over it (defect 131).
func TestEncodeWritesAnImageCMYKAsItsInks(t *testing.T) {
	m := image.NewCMYK(image.Rect(0, 0, 24, 16))
	for c := 0; c < 4; c++ {
		for i, v := range fixturePlane(c) {
			m.Pix[4*i+c] = v
		}
	}
	for _, cs := range []ColorSpace{ColorSpaceUnspecified, ColorSpaceUnknown, ColorSpaceCMYK} {
		var buf bytes.Buffer
		if err := Encode(&buf, m, &Options{Format: FormatJP2, Lossless: true, ColorSpace: cs}); err != nil {
			t.Fatalf("ColorSpace %d: %v", cs, err)
		}
		if enum, _ := colrEnumeration(buf.Bytes()); enum != 12 {
			t.Errorf("ColorSpace %d: the file holds EnumCS %d, want 12", cs, enum)
		}
		if _, ok := headerBox(t, buf.Bytes(), "cdef"); ok {
			t.Errorf("ColorSpace %d: a channel definition box was written, and K is no alpha", cs)
		}
		back, ok := decodeBytes(t, buf.Bytes()).(*image.CMYK)
		if !ok || !bytes.Equal(back.Pix, m.Pix) {
			t.Errorf("ColorSpace %d: the file does not decode to the *image.CMYK it was made from", cs)
		}
	}
	for _, cs := range []ColorSpace{ColorSpaceSRGB, ColorSpaceGray, ColorSpaceSYCC, ColorSpaceCMY, ColorSpaceYCCK} {
		err := Encode(&bytes.Buffer{}, m, &Options{Format: FormatJP2, Lossless: true, ColorSpace: cs})
		if err == nil || !strings.Contains(err.Error(), "jpeg2000: writing ") {
			t.Errorf("an image.CMYK under ColorSpace %d is not refused by name: %v", cs, err)
		}
	}
}

// TestEncodeOfAnImageCMYKWithNoLabelChosen: nil options and DefaultOptions
// name no colorspace, so they never refuse an image.CMYK. Both are lossy, at
// quality 75, whose bound at 8 bits is 2.8 counts (Options.Quality), and the
// inks come back within it.
func TestEncodeOfAnImageCMYKWithNoLabelChosen(t *testing.T) {
	m := image.NewCMYK(image.Rect(0, 0, 24, 16))
	for c := 0; c < 4; c++ {
		for i, v := range fixturePlane(c) {
			m.Pix[4*i+c] = v
		}
	}
	for name, o := range map[string]*Options{"nil": nil, "DefaultOptions": DefaultOptions()} {
		var buf bytes.Buffer
		if err := Encode(&buf, m, o); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if enum, _ := colrEnumeration(buf.Bytes()); enum != 12 {
			t.Errorf("%s: the file holds EnumCS %d, want 12", name, enum)
		}
		back, ok := decodeBytes(t, buf.Bytes()).(*image.CMYK)
		if !ok || back.Rect != m.Rect {
			t.Fatalf("%s: the file does not decode to an *image.CMYK of its size", name)
		}
		for i := range m.Pix {
			if d := int(back.Pix[i]) - int(m.Pix[i]); d < -3 || d > 3 {
				t.Fatalf("%s: sample %d is %d, encoded as %d", name, i, back.Pix[i], m.Pix[i])
			}
		}
	}
}

// TestEncodeRefusesInksWithoutTheirLabel: a raw codestream has nowhere to say
// that four components are inks, and Decode would return K as the alpha of an
// image.RGBA.
func TestEncodeRefusesInksWithoutTheirLabel(t *testing.T) {
	inks := image.NewCMYK(image.Rect(0, 0, 4, 4))
	for _, m := range []image.Image{inks, paintedImage{color.CMYKModel, inks.Rect, inks.At}} {
		for _, lossless := range []bool{true, false} {
			var buf bytes.Buffer
			err := Encode(&buf, m, &Options{Format: FormatJ2K, Lossless: lossless})
			if err == nil || !strings.Contains(err.Error(), "use FormatJP2") {
				t.Errorf("a %T as a raw codestream is not refused by name: %v", m, err)
			}
			if buf.Len() != 0 {
				t.Errorf("%d bytes written with the refusal", buf.Len())
			}
		}
	}
}

// TestAnEncodeRefusesASizeItCannotHold gives every entry point sizes with
// nothing behind them: for EncodeFloat, EncodeHalf and EncodeInt16 ones whose
// width times height wraps an int, with a plane of the length it wraps to
// where that is one to have, and for Encode an image of the same bounds. The
// plane lengths used to be held to the wrapped product, so an empty plane
// passed for 2^64 samples, and the encode asked for 32 to 131 GB and then
// panicked (defect 149). The refusal comes before any allocation the size
// decides, and each call runs under a heap guard that would show one. The last
// sizes are made from the platform's own int, so linux/386 has its own.
func TestAnEncodeRefusesASizeItCannotHold(t *testing.T) {
	const maxInt = int(^uint(0) >> 1)
	type size struct{ w, h, n int }
	half := 1 << (strconv.IntSize / 2) // half squared wraps to 0
	sizes := []size{
		{half, half, 0},
		{maxInt, maxInt, 1},     // wraps to 1
		{maxInt, 2, 0},          // to -2
		{half, half / 2, 0},     // to the least int
		{maxInt/2 + 1, 4, 0},    // to 0
		{half + 1, half - 1, 1}, // to -1
		{maxInt, 1, 0},          // does not wrap
		{half / 2, half * 2, 0}, // 2^31 by 2^33, where int has 64 bits
		{half * 2, half / 2, 0},
	}
	encoders := []struct {
		name   string
		encode func(b *bytes.Buffer, s size) error
	}{
		{"EncodeFloat", func(b *bytes.Buffer, s size) error {
			return EncodeFloat(b, &FloatImage{Width: s.w, Height: s.h, Components: [][]float32{make([]float32, s.n)}}, nil)
		}},
		{"EncodeHalf", func(b *bytes.Buffer, s size) error {
			return EncodeHalf(b, &HalfImage{Width: s.w, Height: s.h, Components: [][]uint16{make([]uint16, s.n)}}, nil)
		}},
		{"EncodeInt16", func(b *bytes.Buffer, s size) error {
			return EncodeInt16(b, &Int16Image{Width: s.w, Height: s.h, Components: [][]int16{make([]int16, s.n)}}, nil)
		}},
		{"Encode of a gray image", func(b *bytes.Buffer, s size) error {
			return Encode(b, &image.Gray{Rect: image.Rect(0, 0, s.w, s.h)}, nil)
		}},
		{"Encode of a type of its own", func(b *bytes.Buffer, s size) error {
			at := func(x, y int) color.Color { return color.Gray{} }
			return Encode(b, paintedImage{color.GrayModel, image.Rect(0, 0, s.w, s.h), at}, nil)
		}},
	}
	for _, e := range encoders {
		for _, s := range sizes {
			call := fmt.Sprintf("%s of %dx%d", e.name, s.w, s.h)
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("%s panics: %v", call, r)
					}
				}()
				var buf bytes.Buffer
				var err error
				underHeapGuard(call, 64<<20, func() { err = e.encode(&buf, s) })
				if says := fmt.Sprintf("jpeg2000: the image is %dx%d, ", s.w, s.h); err == nil || !strings.Contains(err.Error(), says) {
					t.Errorf("%s: error %v, want one that says %q", call, err, says)
				}
				if buf.Len() != 0 {
					t.Errorf("%s: %d bytes written with the refusal", call, buf.Len())
				}
			}()
		}
	}
}

// bufferedImage is an image of package image with what a caller can set wrong
// in it: its rectangle, and each buffer with its stride.
type bufferedImage struct {
	image.Image
	rect   *image.Rectangle
	planes []imagePlane
}

type imagePlane struct {
	name       string
	pix        *[]uint8
	strideName string
	stride     *int
}

// bufferedImages makes one of every type of package image that has a buffer,
// and a YCbCr of every ratio, each full of values that differ.
func bufferedImages(r image.Rectangle) []bufferedImage {
	gray, gray16, alpha, alpha16 := image.NewGray(r), image.NewGray16(r), image.NewAlpha(r), image.NewAlpha16(r)
	rgba, rgba64, nrgba, nrgba64 := image.NewRGBA(r), image.NewRGBA64(r), image.NewNRGBA(r), image.NewNRGBA64(r)
	cmyk, nycbcra := image.NewCMYK(r), image.NewNYCbCrA(r, image.YCbCrSubsampleRatio420)
	palette := make(color.Palette, 256)
	for i := range palette {
		palette[i] = color.RGBA{R: uint8(i), G: uint8(i * 7), B: uint8(i * 31), A: 255}
	}
	paletted := image.NewPaletted(r, palette)
	pix := func(p *[]uint8, stride *int) []imagePlane { return []imagePlane{{"Pix", p, "Stride", stride}} }
	// At slices a pixel out of these, which the capacity bounds.
	sliced := func(p *[]uint8, stride *int) []imagePlane { return []imagePlane{{"Pix capacity", p, "Stride", stride}} }
	ycbcr := func(m *image.YCbCr) []imagePlane {
		return []imagePlane{{"Y", &m.Y, "YStride", &m.YStride},
			{"Cb", &m.Cb, "CStride", &m.CStride}, {"Cr", &m.Cr, "CStride", &m.CStride}}
	}
	all := []bufferedImage{
		{gray, &gray.Rect, pix(&gray.Pix, &gray.Stride)},
		{gray16, &gray16.Rect, pix(&gray16.Pix, &gray16.Stride)},
		{alpha, &alpha.Rect, pix(&alpha.Pix, &alpha.Stride)},
		{alpha16, &alpha16.Rect, pix(&alpha16.Pix, &alpha16.Stride)},
		{rgba, &rgba.Rect, sliced(&rgba.Pix, &rgba.Stride)},
		{rgba64, &rgba64.Rect, sliced(&rgba64.Pix, &rgba64.Stride)},
		{nrgba, &nrgba.Rect, sliced(&nrgba.Pix, &nrgba.Stride)},
		{nrgba64, &nrgba64.Rect, sliced(&nrgba64.Pix, &nrgba64.Stride)},
		{cmyk, &cmyk.Rect, sliced(&cmyk.Pix, &cmyk.Stride)},
		{paletted, &paletted.Rect, pix(&paletted.Pix, &paletted.Stride)},
		{nycbcra, &nycbcra.Rect, append(ycbcr(&nycbcra.YCbCr), imagePlane{"A", &nycbcra.A, "AStride", &nycbcra.AStride})},
	}
	for _, ratio := range []image.YCbCrSubsampleRatio{image.YCbCrSubsampleRatio444, image.YCbCrSubsampleRatio422,
		image.YCbCrSubsampleRatio420, image.YCbCrSubsampleRatio440, image.YCbCrSubsampleRatio411, image.YCbCrSubsampleRatio410} {
		m := image.NewYCbCr(r, ratio)
		all = append(all, bufferedImage{m, &m.Rect, ycbcr(m)})
	}
	for _, m := range all {
		for c, p := range m.planes {
			for i := range *p.pix {
				(*p.pix)[i] = uint8(stirred(i, 0, c) >> 8)
			}
		}
	}
	return all
}

// storedColor is what a lossless file gives back for a color: itself, with
// the RGB of a YCbCr, and the premultiplied values of a type that has them.
func storedColor(c color.Color) color.Color {
	switch c := c.(type) {
	case color.YCbCr:
		r, g, b := color.YCbCrToRGB(c.Y, c.Cb, c.Cr)
		return storedColor(color.RGBA{R: r, G: g, B: b, A: 255})
	case color.NYCbCrA:
		r, g, b := color.YCbCrToRGB(c.Y, c.Cb, c.Cr)
		return color.NRGBA{R: r, G: g, B: b, A: c.A}
	case color.NRGBA, color.NRGBA64, color.CMYK:
		return c
	}
	return color.RGBA64Model.Convert(c)
}

// TestEncodeHoldsAnImagesBufferToItsRectangle gives Encode, of every type of
// package image that has a buffer, images whose buffer does not hold every
// pixel of the rectangle, and the three planar encoders a component short of
// theirs. Each is refused by name, with nothing written, and before the
// planes are allocated: at 8192x8192 they are 256 MiB a component, and Encode
// used to ask for them and then panic on the first pixel the buffer did not
// have (defect 139). A buffer one byte short of the last pixel is refused and
// one that ends with it is not, wherever in a larger image it begins: each
// SubImage encodes to its own pixels.
func TestEncodeHoldsAnImagesBufferToItsRectangle(t *testing.T) {
	const small, large = 1 << 20, 8192
	refused := func(t *testing.T, what string, encode func(b *bytes.Buffer) error, says ...string) {
		t.Helper()
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("%s: panics: %v", what, r)
			}
		}()
		var buf bytes.Buffer
		alloc, err := costOf(t.Name()+", "+what, 64<<20, func() error { return encode(&buf) })
		for _, s := range says {
			if err == nil || !strings.Contains(err.Error(), s) {
				t.Errorf("%s: error %v, want one that says %q", what, err, s)
			}
		}
		if alloc > small {
			t.Errorf("%s: %d bytes allocated for a refusal", what, alloc)
		}
		if buf.Len() != 0 {
			t.Errorf("%s: %d bytes written with the refusal", what, buf.Len())
		}
	}

	rect := image.Rect(3, 5, 14, 12)
	parents := bufferedImages(image.Rect(-3, -5, 21, 19))
	for i, m := range bufferedImages(rect) {
		m, parent := m, parents[i]
		name := fmt.Sprintf("%T", m.Image)
		sub := name
		if y, ok := m.Image.(*image.YCbCr); ok {
			sub += " " + y.SubsampleRatio.String()
		}
		t.Run(sub, func(t *testing.T) {
			encode := func(b *bytes.Buffer) error { return Encode(b, m.Image, &Options{Lossless: true}) }
			for _, p := range m.planes {
				pix, stride := *p.pix, *p.stride
				*p.pix = pix[: len(pix)-1 : len(pix)-1]
				refused(t, p.name+" a byte short", encode, name+" is 11x7", fmt.Sprintf("its %s of %d bytes", p.name, len(pix)-1))
				*p.pix = nil
				refused(t, "no "+p.name, encode, name+" is 11x7", "its "+p.name+" of 0 bytes")
				*p.pix = pix
				*p.stride = -stride
				refused(t, "a negative "+p.strideName, encode, name+" is 11x7",
					fmt.Sprintf("its %s of %d puts rows before the start of its ", p.strideName, -stride))
				// The largest stride: times the rows it wraps.
				*p.stride = int(^uint(0) >> 1)
				refused(t, "the largest "+p.strideName, encode, name+" is 11x7", " bytes does not hold ")
				*p.stride = stride
			}

			// A rectangle that promises far more than the buffers have.
			*m.rect = image.Rect(0, 0, large, large)
			refused(t, "a large rectangle", encode, name+" is 8192x8192", " bytes does not hold 8192 rows of")
			for _, p := range m.planes {
				*p.stride = 8 * large
			}
			refused(t, "a large rectangle and stride", encode, name+" is 8192x8192", " bytes does not hold 8192 rows of")

			for _, r := range []image.Rectangle{
				image.Rect(3, 5, 14, 12), image.Rect(-3, -5, 4, 2), image.Rect(-2, -3, 3, 1),
				image.Rect(10, 8, 21, 19), // to the last byte of the buffer
				image.Rect(5, 18, 21, 19), // its last row
			} {
				m := parent.Image.(interface {
					SubImage(image.Rectangle) image.Image
				}).SubImage(r)
				var buf bytes.Buffer
				if err := Encode(&buf, m, &Options{Format: FormatJP2, Lossless: true}); err != nil {
					t.Errorf("the SubImage %v is refused: %v", r, err)
					continue
				}
				got := decodeBytes(t, buf.Bytes())
				if got.Bounds() != image.Rect(0, 0, r.Dx(), r.Dy()) {
					t.Fatalf("the SubImage %v decodes with bounds %v", r, got.Bounds())
				}
				for y := 0; y < r.Dy(); y++ {
					for x := 0; x < r.Dx(); x++ {
						want := storedColor(parent.At(r.Min.X+x, r.Min.Y+y))
						if c := storedColor(got.At(x, y)); c != want {
							t.Fatalf("pixel (%d,%d) of the SubImage %v decodes as %#v, want %#v", x, y, r, c, want)
						}
					}
				}
			}
		})
	}

	for _, n := range []int{0, 15} {
		what := fmt.Sprintf("a second component of %d samples", n)
		says := fmt.Sprintf("component 1 has %d samples, want 16", n)
		refused(t, "EncodeFloat, "+what, func(b *bytes.Buffer) error {
			return EncodeFloat(b, &FloatImage{Width: 4, Height: 4, Components: [][]float32{make([]float32, 16), make([]float32, n)}}, nil)
		}, "float "+says)
		refused(t, "EncodeHalf, "+what, func(b *bytes.Buffer) error {
			return EncodeHalf(b, &HalfImage{Width: 4, Height: 4, Components: [][]uint16{make([]uint16, 16), make([]uint16, n)}}, nil)
		}, "half "+says)
		refused(t, "EncodeInt16, "+what, func(b *bytes.Buffer) error {
			return EncodeInt16(b, &Int16Image{Width: 4, Height: 4, Components: [][]int16{make([]int16, 16), make([]int16, n)}}, nil)
		}, "int16 "+says)
	}
	const says = "component 0 has 16 samples, want 67108864"
	refused(t, "EncodeFloat of 8192x8192", func(b *bytes.Buffer) error {
		return EncodeFloat(b, &FloatImage{Width: large, Height: large, Components: [][]float32{make([]float32, 16)}}, nil)
	}, "float "+says)
	refused(t, "EncodeHalf of 8192x8192", func(b *bytes.Buffer) error {
		return EncodeHalf(b, &HalfImage{Width: large, Height: large, Components: [][]uint16{make([]uint16, 16)}}, nil)
	}, "half "+says)
	refused(t, "EncodeInt16 of 8192x8192", func(b *bytes.Buffer) error {
		return EncodeInt16(b, &Int16Image{Width: large, Height: large, Components: [][]int16{make([]int16, 16)}}, nil)
	}, "int16 "+says)
}

// atPanics reports whether At panics on a pixel of m.
func atPanics(m image.Image) (panics bool) {
	defer func() { panics = recover() != nil }()
	b := m.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			m.At(x, y)
		}
	}
	return false
}

// TestEncodeRefusesABufferExactlyWhereAtPanics holds which images are refused
// for their buffer to package image itself. For every type and each of its
// planes, every stride from below 0 to past a row, with every length of
// buffer, with and without capacity past the length: checkBuffers refuses the
// image exactly where At panics on one of its pixels. Then Encode is given
// larger images of the shapes no constructor makes: one row repeated, rows
// that overlap, rows that run backward, and buffers short in length alone.
// Where At panics it refuses, and where At returns a lossless encode decodes
// to what it returns.
func TestEncodeRefusesABufferExactlyWhereAtPanics(t *testing.T) {
	for _, rect := range []image.Rectangle{image.Rect(-1, 1, 2, 4), image.Rect(1, 3, 4, 4), image.Rect(2, -2, 3, 2)} {
		for _, m := range bufferedImages(rect) {
			for _, p := range m.planes {
				pix, stride := *p.pix, *p.stride
				for s := -2; s <= stride+1; s++ {
					for n := 0; n <= len(pix); n++ {
						for _, buffer := range [][]uint8{pix[:n:n], pix[:n], pix[:0:n]} {
							*p.stride, *p.pix = s, buffer
							err, panics := checkBuffers(m.Image), atPanics(m.Image)
							if (err != nil) != panics {
								t.Fatalf("%T %v, %s %d and %d bytes of %s with a capacity of %d: At panics is %v, and the error is %v",
									m.Image, rect, p.strideName, s, len(buffer), p.name, cap(buffer), panics, err)
							}
						}
					}
				}
				*p.stride, *p.pix = stride, pix
			}
		}
	}

	for _, shape := range []struct {
		name string
		set  func(p imagePlane)
	}{
		{"a stride of 0", func(p imagePlane) { *p.stride = 0 }},
		{"a stride less than a row", func(p imagePlane) { *p.stride = 3 }},
		{"a negative stride", func(p imagePlane) { *p.stride = -3 }},
		{"no length and all the capacity", func(p imagePlane) { *p.pix = (*p.pix)[:0] }},
		{"a length one short and all the capacity", func(p imagePlane) { *p.pix = (*p.pix)[:len(*p.pix)-1] }},
	} {
		for _, rect := range []image.Rectangle{image.Rect(-3, 5, 14, 16), image.Rect(3, 4, 14, 5)} {
			for _, m := range bufferedImages(rect) {
				for _, p := range m.planes {
					shape.set(p)
				}
				what := fmt.Sprintf("%T %v with %s", m.Image, rect, shape.name)
				var buf bytes.Buffer
				err := Encode(&buf, m.Image, &Options{Format: FormatJP2, Lossless: true})
				if panics := atPanics(m.Image); panics || err != nil {
					if !panics || err == nil || buf.Len() != 0 {
						t.Errorf("%s: At panics is %v, the error is %v, and %d bytes are written", what, panics, err, buf.Len())
					}
					continue
				}
				got := decodeBytes(t, buf.Bytes())
				for y := 0; y < rect.Dy(); y++ {
					for x := 0; x < rect.Dx(); x++ {
						want := storedColor(m.At(rect.Min.X+x, rect.Min.Y+y))
						if c := storedColor(got.At(x, y)); c != want {
							t.Fatalf("%s: pixel (%d,%d) decodes as %#v, want %#v", what, x, y, c, want)
						}
					}
				}
			}
		}
	}
}

// TestTheFirstRefusalThatAppliesIsReported gives Encode calls that two
// refusals apply to. What needs less looked at comes first: the options by
// themselves, then whether there is an image, its size, whether its buffer
// holds that, its colors, and last the label, which needs the channels and the depth the colors are stored in.
// The order of packets does not change it.
func TestTheFirstRefusalThatAppliesIsReported(t *testing.T) {
	rect := image.Rect(0, 0, 8, 8)
	gray, inks := image.NewGray(rect), image.NewCMYK(rect)
	noColors := image.NewPaletted(rect, nil)
	short := &image.Gray{Stride: 8, Rect: rect}
	for _, c := range []struct {
		name string
		m    image.Image
		o    Options
		says string
	}{
		{"an option and no image", nil, Options{NumLayers: 65537}, "Options.NumLayers"},
		{"an option and an empty palette", noColors, Options{NumResolutions: 34}, "Options.NumResolutions"},
		{"an option and a label", gray, Options{NumLayers: 65537, Format: FormatJP2, ColorSpace: ColorSpaceSRGB}, "Options.NumLayers"},
		{"an option and inks as a raw codestream", inks, Options{NumResolutions: 34}, "Options.NumResolutions"},
		{"a size and an empty palette", image.NewPaletted(image.Rectangle{}, nil), Options{}, "the image is 0x0"},
		{"a size and a label", image.NewUniform(color.White), Options{Format: FormatJP2, ColorSpace: ColorSpaceGray}, "more samples than"},
		{"an option and a short buffer", short, Options{NumLayers: 65537}, "Options.NumLayers"},
		{"a count of tiles and a short buffer", &image.Gray{Rect: image.Rect(0, 0, 300, 300)}, Options{TileSize: image.Pt(1, 1)}, "Options.TileSize"},
		{"a short buffer and an empty palette", &image.Paletted{Stride: 8, Rect: rect}, Options{}, "its Pix of 0 bytes"},
		{"a short buffer and a label", short, Options{Format: FormatJP2, ColorSpace: ColorSpaceSRGB}, "its Pix of 0 bytes"},
		{"an empty palette and a label", noColors, Options{Format: FormatJP2, ColorSpace: ColorSpaceGray}, "has an empty palette"},
		{"a label and a profile", gray, Options{Format: FormatJP2, ColorSpace: ColorSpaceSRGB, Profile: ProfileBroadcastSingle}, "writing sRGB"},
	} {
		for order := LRCP; order <= CPRL; order++ {
			o := c.o
			o.ProgressionOrder = order
			var buf bytes.Buffer
			err := Encode(&buf, c.m, &o)
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Errorf("%s, %s: error %v, want one that says %q", c.name, order, err, c.says)
			}
			if buf.Len() != 0 {
				t.Errorf("%s, %s: %d bytes written with the refusal", c.name, order, buf.Len())
			}
		}
	}
	// The profile of the last case is refused where the label is not.
	err := Encode(&bytes.Buffer{}, gray, &Options{Format: FormatJP2, Profile: ProfileBroadcastSingle})
	if err == nil || !strings.Contains(err.Error(), "Options.Profile") {
		t.Errorf("a profile the file does not meet: %v", err)
	}
}
