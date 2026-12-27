package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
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

// storedSamples encodes m losslessly, in both formats and with both block
// coders, and returns the depth and the samples the codestream holds, pixel
// by pixel, which DecodeFloat returns as they are stored. The file has to
// decode as an image too.
func storedSamples(t *testing.T, m image.Image) (depth int, pixels [][]int) {
	t.Helper()
	for i, o := range []Options{{Format: FormatJP2}, {Format: FormatJ2K}, {Format: FormatJP2, HighThroughput: true}} {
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
		if i > 0 && fmt.Sprint(got) != fmt.Sprint(pixels) {
			t.Fatalf("the samples differ between formats or block coders")
		}
		depth, pixels = meta.BitsPerComponent[0], got
	}
	return depth, pixels
}

// TestEncodeStoresEveryImageTypeExactly holds a lossless encode of every
// image type of package image, and of types of a caller's own, to the depth
// and the samples written out here for each pixel from the type's own values.
// Those of a YCbCr are its RGB by color.YCbCrToRGB, the one conversion Encode
// makes. The images start away from the origin, and each is encoded again as
// a single pixel.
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
			r, g, b := color.YCbCrToRGB(hi(x, y, 0), hi(x, y, 1), hi(x, y, 2))
			return []int{int(r), int(g), int(b), int(hi(x, y, 3))}
		}, "*image.NRGBA"},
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
			r, g, b := color.YCbCrToRGB(c.Y, c.Cb, c.Cr)
			return []int{int(r), int(g), int(b)}
		}, "*image.RGBA"})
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
				depth, got := storedSamples(t, m)
				if depth != c.depth {
					t.Fatalf("stored in %d bits, and the image has %d", depth, c.depth)
				}
				for i, px := range got {
					x, y := r.Min.X+i%r.Dx(), r.Min.Y+i/r.Dx()
					if want := c.want(x, y); fmt.Sprint(px) != fmt.Sprint(want) {
						t.Fatalf("pixel (%d,%d) is stored as %v, and the image has %v", x, y, px, want)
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
				if strings.Contains(c.name, "YCbCr") {
					return // the color in 8 bits, which the samples above are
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
	if _, px := storedSamples(t, m); len(px[0]) != 4 {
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
		{"Uniform", image.NewUniform(color.White), "the *image.Uniform is 2000000000x2000000000, more samples than"},
		{"empty palette", image.NewPaletted(image.Rect(0, 0, 4, 4), nil), "the *image.Paletted has an empty palette"},
		{"index past the palette", short, "pixel (1,1) of the *image.Paletted is index 2, and its palette has 2 colors"},
		{"nil entry", image.NewPaletted(image.Rect(0, 0, 4, 4), color.Palette{nil}), "the *image.Paletted has no color at (0,0)"},
		{"nil", nil, "the image is nil"},
		{"nil *image.Gray", (*image.Gray)(nil), "the image is a nil *image.Gray"},
		{"nil *image.Uniform", (*image.Uniform)(nil), "the image is a nil *image.Uniform"},
		{"0x0", image.NewGray(image.Rectangle{}), "the image is empty"},
		{"0x5", image.NewRGBA(image.Rect(2, 2, 2, 7)), "the image is empty"},
		{"5x0", image.NewCMYK(image.Rect(0, 0, 5, 0)), "the image is empty"},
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

// TestEncodeRefusesExactlyTheInkLabelsDecodeRefuses holds Encode and Decode
// to each other for the two labels of four inks, over every count of
// components an image has and four depths. The file Encode refuses is made by
// changing the label of one it writes, and Decode has to refuse it.
func TestEncodeRefusesExactlyTheInkLabelsDecodeRefuses(t *testing.T) {
	rect := image.Rect(0, 0, 8, 8)
	images := map[string]image.Image{
		"gray": image.NewGray(rect), "gray16": image.NewGray16(rect), "rgb": image.NewYCbCr(rect, image.YCbCrSubsampleRatio444),
		"rgba": image.NewRGBA(rect), "nrgba": image.NewNRGBA(rect), "rgba64": image.NewRGBA64(rect), "cmyk": image.NewCMYK(rect),
	}
	enumCS := map[ColorSpace]uint32{ColorSpaceCMYK: 12, ColorSpaceYCCK: 13}
	written := 0
	for name, m := range images {
		for _, precision := range []int{0, 1, 8, 12} {
			for cs, enum := range enumCS {
				var labeled, raw bytes.Buffer
				err := Encode(&labeled, m, &Options{Format: FormatJP2, Lossless: true, ColorSpace: cs, Precision: precision})
				plain := &Options{Format: FormatJP2, Lossless: true, Precision: precision}
				if _, ok := m.(*image.CMYK); ok && precision%8 != 0 {
					// Not to be had from an image.CMYK, whose own label is
					// the one under test.
					plain = nil
				}
				if plain == nil {
					if err == nil {
						t.Errorf("%s at %d bits is written as ColorSpace %d", name, precision, cs)
					}
					continue
				}
				if err := Encode(&raw, m, plain); err != nil {
					t.Fatal(err)
				}
				_, derr := Decode(bytes.NewReader(editJP2(t, raw.Bytes(),
					edits(withoutBox("cdef"), replacedBox("colr", enumColr(enum))))))
				if (err == nil) != (derr == nil) {
					t.Errorf("%s at %d bits as ColorSpace %d: Encode says %v, Decode %v", name, precision, cs, err, derr)
				}
				if err != nil && (labeled.Len() != 0 || !strings.Contains(err.Error(), "jpeg2000: writing ")) {
					t.Errorf("%s at %d bits as ColorSpace %d: %d bytes written with the error %v", name, precision, cs, labeled.Len(), err)
				}
				if err == nil {
					written++
				}
			}
		}
	}
	if written == 0 {
		t.Error("no shape was written with either label")
	}
}
