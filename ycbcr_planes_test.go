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
	"reflect"
	"testing"
)

// An image.YCbCr is its planes: defect 148.
//
// Encode stored the red, green and blue color.YCbCrToRGB makes of each pixel,
// which do not give the pixel back: from a lossless file of a 512x384
// photograph held as an image.YCbCr, 26,668 of the 196,608 pixels came back
// with another Y, Cb or Cr, by one count, and from one of noise 50,924 of
// 65,536, by up to 100. At 4:2:0 the file held twice the samples the image
// has. A JP2 file now holds Y, Cb and Cr as they are, on the grid the image
// has them on, under the sYCC label, and Decode returns such a file, whoever
// wrote it, as an image.YCbCr.

// yccRatios is every ratio image.YCbCr has, with the factors a component
// stored on that grid has in SIZ.
var yccRatios = []struct {
	ratio  image.YCbCrSubsampleRatio
	dx, dy int
}{
	{image.YCbCrSubsampleRatio444, 1, 1},
	{image.YCbCrSubsampleRatio422, 2, 1},
	{image.YCbCrSubsampleRatio420, 2, 2},
	{image.YCbCrSubsampleRatio440, 1, 2},
	{image.YCbCrSubsampleRatio411, 4, 1},
	{image.YCbCrSubsampleRatio410, 4, 2},
}

// yccRects is odd and even sizes, one sample, one column and one row, and
// corners at odd and even places, as a SubImage has them, and at negative
// ones.
var yccRects = []image.Rectangle{
	image.Rect(0, 0, 1, 1),
	image.Rect(0, 0, 1, 9),
	image.Rect(0, 0, 9, 1),
	image.Rect(0, 0, 13, 7),
	image.Rect(0, 0, 16, 12),
	image.Rect(2, 4, 15, 11),
	image.Rect(4, 2, 20, 14),
	image.Rect(3, 5, 16, 12),
	image.Rect(1, 0, 14, 7),
	image.Rect(0, 1, 13, 8),
	image.Rect(2, 0, 15, 7),
	image.Rect(6, 3, 7, 4),
	image.Rect(-4, -2, 9, 5),
	image.Rect(-5, -3, -1, -1),
	image.Rect(-3, 5, 6, 12),
}

// yccCodings is both block coders, whole and in tiles of a few samples and
// of one, in each progression that visits a component's own grid.
var yccCodings = map[string]Options{
	"Part 1":             {},
	"HT":                 {HighThroughput: true},
	"tiles of 5x3":       {TileSize: image.Pt(5, 3), NumResolutions: 2},
	"HT, tiles of 4x4":   {HighThroughput: true, TileSize: image.Pt(4, 4), NumResolutions: 2},
	"tiles of 1x1":       {TileSize: image.Pt(1, 1), NumResolutions: 1},
	"RPCL, tiles of 8x8": {ProgressionOrder: RPCL, TileSize: image.Pt(8, 8), NumResolutions: 3},
	"PCRL":               {ProgressionOrder: PCRL, NumResolutions: 2},
	"CPRL, two layers":   {ProgressionOrder: CPRL, NumLayers: 2, NumResolutions: 2},
}

// yccNoise fills planes with values that differ at every place and between
// planes, over the whole range.
func yccNoise(seed uint32, planes ...[]uint8) {
	for p, plane := range planes {
		v := seed + uint32(p)*977
		for i := range plane {
			v = v*1664525 + 1013904223
			plane[i] = uint8(v >> 24)
		}
	}
}

// yccImageOf returns an image.YCbCr of noise with the rectangle r, as a
// SubImage of a larger one where r does not begin at the origin, so that its
// planes begin inside their buffers as a caller's do.
func yccImageOf(r image.Rectangle, ratio image.YCbCrSubsampleRatio) *image.YCbCr {
	whole := image.NewYCbCr(r.Inset(-3), ratio)
	yccNoise(uint32(r.Min.X*31+r.Max.Y+99), whole.Y, whole.Cb, whole.Cr)
	return whole.SubImage(r).(*image.YCbCr)
}

// yccGrid is the factors Encode stores the chroma of an image at r by: the
// ratio's where a component on that grid has each sample over the columns and
// rows Go reads it for, and 1 and 1 where it does not. Go reads the chroma of
// column x at x/dx - Rect.Min.X/dx, each division truncated
// (image.YCbCr.COffset); a component has sample i over the dx columns from
// i*dx, counted from the image's corner.
func yccGrid(r image.Rectangle, dx, dy int) (int, int) {
	for x := r.Min.X; x < r.Max.X; x++ {
		if x/dx-r.Min.X/dx != (x-r.Min.X)/dx {
			return 1, 1
		}
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		if y/dy-r.Min.Y/dy != (y-r.Min.Y)/dy {
			return 1, 1
		}
	}
	return dx, dy
}

// sizFactors returns XRsiz and YRsiz of every component of a file.
func sizFactors(t *testing.T, file []byte) [][2]int {
	t.Helper()
	siz := mainHeaderSegment(t, codestreamOf(t, file), 0xFF51)
	n := int(siz[34])<<8 | int(siz[35])
	out := make([][2]int, n)
	for c := range out {
		out[c] = [2]int{int(siz[37+3*c]), int(siz[38+3*c])}
	}
	return out
}

// sizDepths returns the depth of every component of a file, which are all
// unsigned.
func sizDepths(t *testing.T, file []byte) []int {
	t.Helper()
	siz := mainHeaderSegment(t, codestreamOf(t, file), 0xFF51)
	out := make([]int, int(siz[34])<<8|int(siz[35]))
	for c := range out {
		if siz[36+3*c]&0x80 != 0 {
			t.Fatalf("component %d is signed", c)
		}
		out[c] = int(siz[36+3*c]) + 1
	}
	return out
}

// requireSamePixels holds a decoded image to the colors of the one encoded,
// pixel by pixel through At, the decoded one beginning at the origin.
func requireSamePixels(t *testing.T, got, want image.Image) {
	t.Helper()
	gb, wb := got.Bounds(), want.Bounds()
	if gb != image.Rect(0, 0, wb.Dx(), wb.Dy()) {
		t.Fatalf("the decoded image is %v, and %v was encoded", gb, wb)
	}
	for y := 0; y < wb.Dy(); y++ {
		for x := 0; x < wb.Dx(); x++ {
			if g, w := got.At(x, y), want.At(wb.Min.X+x, wb.Min.Y+y); g != w {
				t.Fatalf("pixel (%d,%d) is %v, encoded as %v", x, y, g, w)
			}
		}
	}
}

// TestAnImageYCbCrComesBackFromALosslessFile encodes every ratio at every
// size and corner, with both block coders and in tiles of a few samples. The
// file holds three components of 8 bits, the chroma on the image's own grid
// where the format has that grid, labeled sYCC and with no color transform.
// Decode returns an image.YCbCr of the same ratio whose At is the source's at
// every pixel, and whose planes are the source's where the grid is.
//
// Under the race detector it is three rectangles of each ratio, in every coding,
// and every rectangle with some ratio. Encode shares its blocks among goroutines
// in the same way for each; what that build still holds is that they share
// nothing unguarded, and that pooled buffers overwritten at their return change
// no sample. Every rectangle of every ratio is encoded without it.
func TestAnImageYCbCrComesBackFromALosslessFile(t *testing.T) {
	for i, ratio := range yccRatios {
		for j, r := range yccRects {
			if underRaceDetector && (i+j)%5 != 0 {
				continue
			}
			src := yccImageOf(r, ratio.ratio)
			dx, dy := yccGrid(r, ratio.dx, ratio.dy)
			for coding, o := range yccCodings {
				o.Lossless, o.Format = true, FormatJP2
				t.Run(fmt.Sprintf("%v/%v/%s", ratio.ratio, r, coding), func(t *testing.T) {
					var w bytes.Buffer
					if err := Encode(&w, src, &o); err != nil {
						t.Fatal(err)
					}
					file := w.Bytes()
					if got, want := sizFactors(t, file), [][2]int{{1, 1}, {dx, dy}, {dx, dy}}; fmt.Sprint(got) != fmt.Sprint(want) {
						t.Errorf("the components are subsampled by %v, want %v", got, want)
					}
					if got := transformByte(t, file); got != 0 {
						t.Errorf("the multiple component transformation field is %d", got)
					}
					if got := sizDepths(t, file); fmt.Sprint(got) != "[8 8 8]" {
						t.Errorf("the components are of %v bits", got)
					}
					if enum, _ := colrEnumeration(file); enum != 18 {
						t.Errorf("the file holds EnumCS %d, want 18", enum)
					}
					if _, ok := headerBox(t, file, "cdef"); ok {
						t.Error("a channel definition box was written for three colors in their order")
					}
					got, ok := decodeBytes(t, file).(*image.YCbCr)
					if !ok {
						t.Fatalf("Decode returns a %T", decodeBytes(t, file))
					}
					requireSamePixels(t, got, src)
					if dx != ratio.dx || dy != ratio.dy {
						if got.SubsampleRatio != image.YCbCrSubsampleRatio444 {
							t.Errorf("the decoded image is %v, and the file has every chroma sample", got.SubsampleRatio)
						}
						return
					}
					if got.SubsampleRatio != ratio.ratio {
						t.Fatalf("the decoded image is %v", got.SubsampleRatio)
					}
					// The planes, each sample once.
					cw, ch := (r.Dx()+dx-1)/dx, (r.Dy()+dy-1)/dy
					for y := 0; y < ch; y++ {
						for x := 0; x < cw; x++ {
							i, j := y*got.CStride+x, src.COffset(r.Min.X+x*dx, r.Min.Y+y*dy)
							if got.Cb[i] != src.Cb[j] || got.Cr[i] != src.Cr[j] {
								t.Fatalf("chroma sample (%d,%d) is %d, %d; the image has %d, %d", x, y, got.Cb[i], got.Cr[i], src.Cb[j], src.Cr[j])
							}
						}
					}
					if len(got.Cb) != cw*ch || len(got.Cr) != cw*ch {
						t.Errorf("the chroma planes hold %d and %d samples, want %d", len(got.Cb), len(got.Cr), cw*ch)
					}
				})
			}
		}
	}
}

// TestAnImageNYCbCrAComesBackFromALosslessFile is the same with an alpha,
// which is a fourth component at every sample of the image, declared a
// straight opacity.
//
// Under the race detector it is three rectangles of each ratio, in every coding,
// and every rectangle with some ratio. Encode shares its blocks among goroutines
// in the same way for each; what that build still holds is that they share
// nothing unguarded, and that pooled buffers overwritten at their return change
// no sample. Every rectangle of every ratio is encoded without it.
func TestAnImageNYCbCrAComesBackFromALosslessFile(t *testing.T) {
	for i, ratio := range yccRatios {
		for j, r := range yccRects {
			if underRaceDetector && (i+j)%5 != 0 {
				continue
			}
			whole := image.NewNYCbCrA(r.Inset(-3), ratio.ratio)
			yccNoise(uint32(r.Max.X*7+r.Min.Y+99), whole.Y, whole.Cb, whole.Cr, whole.A)
			src := whole.SubImage(r).(*image.NYCbCrA)
			dx, dy := yccGrid(r, ratio.dx, ratio.dy)
			for coding, o := range yccCodings {
				o.Lossless, o.Format = true, FormatJP2
				t.Run(fmt.Sprintf("%v/%v/%s", ratio.ratio, r, coding), func(t *testing.T) {
					var w bytes.Buffer
					if err := Encode(&w, src, &o); err != nil {
						t.Fatal(err)
					}
					file := w.Bytes()
					if got, want := sizFactors(t, file), [][2]int{{1, 1}, {dx, dy}, {dx, dy}, {1, 1}}; fmt.Sprint(got) != fmt.Sprint(want) {
						t.Errorf("the components are subsampled by %v, want %v", got, want)
					}
					if got := transformByte(t, file); got != 0 {
						t.Errorf("the multiple component transformation field is %d", got)
					}
					if enum, _ := colrEnumeration(file); enum != 18 {
						t.Errorf("the file holds EnumCS %d, want 18", enum)
					}
					// Three colors in their order, and channel 3 an opacity of
					// the whole image, not premultiplied (T.800 Table I.16).
					want := []byte{0, 4, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 2, 0, 2, 0, 0, 0, 3, 0, 3, 0, 1, 0, 0}
					if cdef, _ := headerBox(t, file, "cdef"); !bytes.Equal(cdef, want) {
						t.Errorf("the channel definition box is % X, want % X", cdef, want)
					}
					got, ok := decodeBytes(t, file).(*image.NYCbCrA)
					if !ok {
						t.Fatalf("Decode returns a %T", decodeBytes(t, file))
					}
					requireSamePixels(t, got, src)
					want444 := dx != ratio.dx || dy != ratio.dy
					if want444 && got.SubsampleRatio != image.YCbCrSubsampleRatio444 || !want444 && got.SubsampleRatio != ratio.ratio {
						t.Errorf("the decoded image is %v", got.SubsampleRatio)
					}
				})
			}
		}
	}
}

// TestAnImageOfYCbCrColorsIsStoredAsThem: an image of a caller's own type
// whose model is color.YCbCrModel has no planes to ask the grid of, and each
// pixel is stored with the color At returns.
func TestAnImageOfYCbCrColorsIsStoredAsThem(t *testing.T) {
	src := yccImageOf(image.Rect(3, 1, 16, 8), image.YCbCrSubsampleRatio420)
	for _, m := range []image.Image{
		paintedImage{color.YCbCrModel, src.Rect, src.At},
		paintedImage{color.NYCbCrAModel, src.Rect, func(x, y int) color.Color {
			return color.NYCbCrA{YCbCr: src.YCbCrAt(x, y), A: uint8(x*17 + y)}
		}},
	} {
		var w bytes.Buffer
		if err := Encode(&w, m, &Options{Lossless: true, Format: FormatJP2}); err != nil {
			t.Fatal(err)
		}
		for c, f := range sizFactors(t, w.Bytes()) {
			if f != [2]int{1, 1} {
				t.Errorf("component %d is subsampled by %v", c, f)
			}
		}
		if enum, _ := colrEnumeration(w.Bytes()); enum != 18 || transformByte(t, w.Bytes()) != 0 {
			t.Errorf("the file holds EnumCS %d and the transformation field %d", enum, transformByte(t, w.Bytes()))
		}
		requireSamePixels(t, decodeBytes(t, w.Bytes()), m)
	}
}

// TestTheChromaGridIsTheImagesWhereTheFileHoldsIt writes the grid out for
// rectangles of each kind. A component's samples are at the multiples of its
// factors from the image's corner (ISO/IEC 15444-1 B.2), and Go's are at the
// multiples from the origin of the image's coordinates, so a rectangle from an
// odd column of a ratio that halves the columns has no grid in the file, and
// its chroma is stored at every pixel. Either way the file gives the image
// back.
func TestTheChromaGridIsTheImagesWhereTheFileHoldsIt(t *testing.T) {
	const (
		r444 = image.YCbCrSubsampleRatio444
		r422 = image.YCbCrSubsampleRatio422
		r420 = image.YCbCrSubsampleRatio420
		r440 = image.YCbCrSubsampleRatio440
		r411 = image.YCbCrSubsampleRatio411
		r410 = image.YCbCrSubsampleRatio410
	)
	for _, c := range []struct {
		r      image.Rectangle
		ratio  image.YCbCrSubsampleRatio
		dx, dy int
	}{
		{image.Rect(0, 0, 13, 7), r444, 1, 1},
		{image.Rect(0, 0, 13, 7), r420, 2, 2},
		{image.Rect(2, 4, 15, 11), r420, 2, 2},
		{image.Rect(3, 4, 16, 11), r420, 1, 1}, // an odd column
		{image.Rect(2, 5, 15, 12), r420, 1, 1}, // an odd row
		{image.Rect(3, 4, 16, 11), r440, 1, 2}, // which halves no column
		{image.Rect(2, 5, 15, 12), r422, 2, 1}, // and no row
		{image.Rect(2, 0, 15, 7), r411, 1, 1},  // even, and not a multiple of 4
		{image.Rect(4, 1, 17, 8), r411, 4, 1},
		{image.Rect(4, 1, 17, 8), r410, 1, 1},
		{image.Rect(8, 2, 21, 9), r410, 4, 2},
		{image.Rect(3, 5, 4, 6), r420, 2, 2},     // one pixel is under one sample anywhere
		{image.Rect(3, 4, 4, 11), r420, 2, 2},    // and so is one column, from an even row
		{image.Rect(3, 5, 4, 12), r420, 1, 1},    // and not from an odd one
		{image.Rect(-4, -2, 9, 5), r420, 1, 1},   // Go's division truncates: -3 and -2 are apart from -4
		{image.Rect(-5, -3, -1, -1), r420, 2, 2}, // and -5 is with -4
	} {
		src := yccImageOf(c.r, c.ratio)
		var w bytes.Buffer
		if err := Encode(&w, src, &Options{Lossless: true, Format: FormatJP2}); err != nil {
			t.Fatal(err)
		}
		if got, want := sizFactors(t, w.Bytes()), [][2]int{{1, 1}, {c.dx, c.dy}, {c.dx, c.dy}}; fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%v at %v: the components are subsampled by %v, want %v", c.r, c.ratio, got, want)
		}
		requireSamePixels(t, decodeBytes(t, w.Bytes()), src)
	}
}

// TestAnImageYCbCrIsStoredAsRGBWhereItsPlanesAreNotAskedFor: a raw codestream
// has no label, and its three components are read as red, green and blue;
// ColorSpaceSRGB asks for those by name; and a Precision other than 8 asks
// for a depth the planes do not have. Each stores what it stored before, the
// RGB color.YCbCrToRGB makes of every pixel, at full resolution and with the
// color transform, and a JP2 file of it is labeled sRGB.
func TestAnImageYCbCrIsStoredAsRGBWhereItsPlanesAreNotAskedFor(t *testing.T) {
	src := yccImageOf(image.Rect(2, 4, 15, 11), image.YCbCrSubsampleRatio420)
	withAlpha := image.NewNYCbCrA(src.Rect, image.YCbCrSubsampleRatio422)
	yccNoise(5, withAlpha.Y, withAlpha.Cb, withAlpha.Cr, withAlpha.A)
	for _, c := range []struct {
		name  string
		m     image.Image
		o     Options
		depth int
		back  string
	}{
		{"a raw codestream", src, Options{Format: FormatJ2K}, 8, "*image.RGBA"},
		{"a raw codestream under ColorSpaceSYCC", src, Options{Format: FormatJ2K, ColorSpace: ColorSpaceSYCC}, 8, "*image.RGBA"},
		{"a raw codestream with an alpha", withAlpha, Options{Format: FormatJ2K}, 8, "*image.RGBA"},
		{"ColorSpaceSRGB", src, Options{Format: FormatJP2, ColorSpace: ColorSpaceSRGB}, 8, "*image.RGBA"},
		{"ColorSpaceSRGB with an alpha", withAlpha, Options{Format: FormatJP2, ColorSpace: ColorSpaceSRGB}, 8, "*image.NRGBA"},
		{"Precision 10", src, Options{Format: FormatJP2, Precision: 10}, 10, "*image.RGBA64"},
		{"Precision 12 under ColorSpaceSRGB", src, Options{Format: FormatJP2, ColorSpace: ColorSpaceSRGB, Precision: 12}, 12, "*image.RGBA64"},
		{"Precision 5", src, Options{Format: FormatJP2, Precision: 5}, 5, "*image.RGBA"},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.o.Lossless = true
			var w bytes.Buffer
			if err := Encode(&w, c.m, &c.o); err != nil {
				t.Fatal(err)
			}
			file := w.Bytes()
			for i, f := range sizFactors(t, file) {
				if f != [2]int{1, 1} || sizDepths(t, file)[i] != c.depth {
					t.Errorf("component %d is subsampled by %v at %d bits", i, f, sizDepths(t, file)[i])
				}
			}
			if got := transformByte(t, file); got != 1 {
				t.Errorf("the multiple component transformation field is %d", got)
			}
			if enum, ok := colrEnumeration(file); c.o.Format == FormatJP2 && (!ok || enum != 16) {
				t.Errorf("the file holds EnumCS %d, want 16", enum)
			}
			planes, err := DecodeFloat(bytes.NewReader(file))
			if err != nil {
				t.Fatal(err)
			}
			scale := func(v uint8) float32 {
				if c.depth < 8 {
					return float32(v >> (8 - c.depth))
				}
				return float32(int(v) * (1<<c.depth - 1) / 255)
			}
			b := c.m.Bounds()
			for i := 0; i < b.Dx()*b.Dy(); i++ {
				n := color.NYCbCrAModel.Convert(c.m.At(b.Min.X+i%b.Dx(), b.Min.Y+i/b.Dx())).(color.NYCbCrA)
				r, g, bl := color.YCbCrToRGB(n.Y, n.Cb, n.Cr)
				want := []float32{scale(r), scale(g), scale(bl), scale(n.A)}[:len(planes.Components)]
				for k := range want {
					if planes.Components[k][i] != want[k] {
						t.Fatalf("sample %d of component %d is %v, want %v", i, k, planes.Components[k][i], want[k])
					}
				}
			}
			if got := fmt.Sprintf("%T", decodeBytes(t, file)); got != c.back {
				t.Errorf("Decode returns a %s, want %s", got, c.back)
			}
		})
	}
}

// TestEncodeTakesNoImageOffsetForAnImageYCbCr: the chroma grid is counted from
// the image's corner because the corner is where the reference grid begins.
// An offset would move it, and Encode implements none, for this image as for
// any.
func TestEncodeTakesNoImageOffsetForAnImageYCbCr(t *testing.T) {
	src := yccImageOf(image.Rect(0, 0, 13, 7), image.YCbCrSubsampleRatio420)
	for _, o := range []Options{{ImageOffset: image.Pt(1, 1)}, {ImageOffset: image.Pt(2, 2)}, {TileOffset: image.Pt(1, 0), TileSize: image.Pt(5, 3)}} {
		o.Lossless, o.Format = true, FormatJP2
		var w bytes.Buffer
		requireRefused(t, Encode(&w, src, &o), &w, "Offset is not implemented")
	}
}

// TestComponentSubsamplingOfAnImageYCbCrIsTheCallers: with factors given, the
// planes are subsampled by them as any image's components are, each pixel's
// chroma decimated, and not on the image's own grid. Factors of 1 store a
// 4:2:0 image's chroma at every pixel; factors of 2 on a 4:4:4 image keep one
// sample in four, and Decode returns the 4:2:0 image of those.
func TestComponentSubsamplingOfAnImageYCbCrIsTheCallers(t *testing.T) {
	one, two := image.Pt(1, 1), image.Pt(2, 2)
	for _, c := range []struct {
		name  string
		src   *image.YCbCr
		sub   []image.Point
		ratio image.YCbCrSubsampleRatio
	}{
		{"4:2:0 at every pixel", yccImageOf(image.Rect(0, 0, 13, 7), image.YCbCrSubsampleRatio420), []image.Point{one, one, one}, image.YCbCrSubsampleRatio444},
		{"4:4:4 by two", yccImageOf(image.Rect(0, 0, 13, 7), image.YCbCrSubsampleRatio444), []image.Point{one, two, two}, image.YCbCrSubsampleRatio420},
		{"4:2:0 from an odd corner by two", yccImageOf(image.Rect(3, 5, 16, 12), image.YCbCrSubsampleRatio420), []image.Point{one, two, two}, image.YCbCrSubsampleRatio420},
		{"4:2:2 by four and two", yccImageOf(image.Rect(0, 0, 13, 7), image.YCbCrSubsampleRatio422), []image.Point{one, {X: 4, Y: 2}, {X: 4, Y: 2}}, image.YCbCrSubsampleRatio410},
	} {
		t.Run(c.name, func(t *testing.T) {
			var w bytes.Buffer
			if err := Encode(&w, c.src, &Options{Lossless: true, Format: FormatJP2, ComponentSubsampling: c.sub}); err != nil {
				t.Fatal(err)
			}
			want := [][2]int{{1, 1}, {c.sub[1].X, c.sub[1].Y}, {c.sub[2].X, c.sub[2].Y}}
			if got := sizFactors(t, w.Bytes()); fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("the components are subsampled by %v, want %v", got, want)
			}
			if enum, _ := colrEnumeration(w.Bytes()); enum != 18 || transformByte(t, w.Bytes()) != 0 {
				t.Errorf("the file holds EnumCS %d and the transformation field %d", enum, transformByte(t, w.Bytes()))
			}
			m, ok := decodeBytes(t, w.Bytes()).(*image.YCbCr)
			if !ok || m.SubsampleRatio != c.ratio {
				t.Fatalf("Decode returns a %T at %v, want an image.YCbCr at %v", decodeBytes(t, w.Bytes()), m.SubsampleRatio, c.ratio)
			}
			r, dx, dy := c.src.Rect, c.sub[1].X, c.sub[1].Y
			for y := 0; y < r.Dy(); y++ {
				for x := 0; x < r.Dx(); x++ {
					// The pixel the sample over this one was taken from.
					from := c.src.YCbCrAt(r.Min.X+x/dx*dx, r.Min.Y+y/dy*dy)
					want := color.YCbCr{Y: c.src.YCbCrAt(r.Min.X+x, r.Min.Y+y).Y, Cb: from.Cb, Cr: from.Cr}
					if got := m.YCbCrAt(x, y); got != want {
						t.Fatalf("pixel (%d,%d) is %v, want %v", x, y, got, want)
					}
				}
			}
		})
	}
	// One entry for each component, as for any image.
	var w bytes.Buffer
	withAlpha := image.NewNYCbCrA(image.Rect(0, 0, 4, 4), image.YCbCrSubsampleRatio420)
	err := Encode(&w, withAlpha, &Options{Lossless: true, Format: FormatJP2, ComponentSubsampling: []image.Point{one, two, two}})
	requireRefused(t, err, &w, "ComponentSubsampling")
}

// TestQualityBoundsTheYCbCrOfAnImageYCbCr: the difference Quality allows is in
// the samples stored, which for the planes are Y, Cb and Cr. Each sample of
// each plane comes back within the documented budget, half a count at 100 and
// twice that for each ten points below with half a count for the decoder's
// rounding, and exactly at 100.
//
// Under the race detector it is one encode in seven, of every ratio, layout and
// quality. Encode measures and codes on several goroutines in the same way for
// each; what that build still holds is that they share nothing unguarded, and
// that pooled buffers overwritten at their return take no sample past the
// budget. Every encode is made without it.
func TestQualityBoundsTheYCbCrOfAnImageYCbCr(t *testing.T) {
	const w, h = 97, 61
	tried := 0
	for _, ratio := range yccRatios {
		src := image.NewYCbCr(image.Rect(0, 0, w, h), ratio.ratio)
		for c, plane := range [][]uint8{src.Y, src.Cb, src.Cr} {
			stride := src.YStride
			if c > 0 {
				stride = src.CStride
			}
			for i := range plane {
				plane[i] = uint8(lossyTestSample(i%stride, i/stride, c, stride, len(plane)/stride, 255))
			}
		}
		for _, o := range []Options{{}, {HighThroughput: true}, {TileSize: image.Pt(32, 32)}, {TileSize: image.Pt(19, 19), NumResolutions: 2, HighThroughput: true}, {NumResolutions: 1}} {
			for _, q := range []int{100, 87, 75, 50, 21, 1} {
				if tried++; underRaceDetector && tried%7 != 1 {
					continue
				}
				o.Format, o.Quality = FormatJP2, q
				name := fmt.Sprintf("%v, tiles %v, %d resolutions, HT %v, quality %d", ratio.ratio, o.TileSize, o.NumResolutions, o.HighThroughput, q)
				var buf bytes.Buffer
				if err := Encode(&buf, src, &o); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				got, ok := decodeBytes(t, buf.Bytes()).(*image.YCbCr)
				if !ok || got.SubsampleRatio != ratio.ratio || len(got.Cb) != len(src.Cb) {
					t.Fatalf("%s: Decode returns a %T", name, decodeBytes(t, buf.Bytes()))
				}
				worst := 0
				for c, plane := range [][]uint8{got.Y, got.Cb, got.Cr} {
					for i, v := range plane {
						d := int(v) - int([][]uint8{src.Y, src.Cb, src.Cr}[c][i])
						worst = max(worst, d, -d)
					}
				}
				budget := 0.5 * math.Pow(2, float64(100-q)/10)
				if float64(worst) > budget+0.5 {
					t.Errorf("%s: a sample of Y, Cb or Cr is %d counts out, and the budget is %.2f", name, worst, budget)
				}
				if q == 100 && worst != 0 {
					t.Errorf("%s: a sample is %d counts out, want an exact image", name, worst)
				}
			}
		}
	}
}

// yccOracleImages are the images the references are given files of: each
// ratio on its own grid, from an even corner, with odd and even sizes, and
// one from an odd corner, whose chroma is stored at every pixel.
func yccOracleImages() []*image.YCbCr {
	var out []*image.YCbCr
	for _, ratio := range yccRatios {
		out = append(out, yccImageOf(image.Rect(0, 0, 13, 7), ratio.ratio), yccImageOf(image.Rect(4, 2, 20, 14), ratio.ratio))
	}
	return append(out, yccImageOf(image.Rect(3, 5, 16, 12), image.YCbCrSubsampleRatio420))
}

// yccPlanes returns the three planes a file of src holds, each sample once:
// the luma of its rectangle, and the chroma on the grid given.
func yccPlanes(src *image.YCbCr, dx, dy int) [][]int32 {
	r := src.Rect
	planes := make([][]int32, 3)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c := src.YCbCrAt(x, y)
			planes[0] = append(planes[0], int32(c.Y))
			if (x-r.Min.X)%dx == 0 && (y-r.Min.Y)%dy == 0 {
				planes[1], planes[2] = append(planes[1], int32(c.Cb)), append(planes[2], int32(c.Cr))
			}
		}
	}
	return planes
}

// TestOpenJPEGReadsThePlanesOfAnImageYCbCr has opj_decompress 2.5.4 return,
// one at a time, the components of the files Encode writes for an
// image.YCbCr, with both block coders and in tiles of a few samples: each is
// the plane the image has, sample for sample, at the size SIZ gives it.
//
// Under the race detector it is one image in four, in every coding, the one from
// an odd corner among them. Encode shares its blocks among goroutines in the same
// way for each, and the reader is another program; what that build still holds is
// that they share nothing unguarded, and that pooled buffers overwritten at their
// return change no sample. Every image is read without it.
func TestOpenJPEGReadsThePlanesOfAnImageYCbCr(t *testing.T) {
	tool := openJPEG(t)
	for i, src := range yccOracleImages() {
		if underRaceDetector && i%4 != 0 {
			continue
		}
		var ratio struct{ dx, dy int }
		for _, r := range yccRatios {
			if r.ratio == src.SubsampleRatio {
				ratio.dx, ratio.dy = yccGrid(src.Rect, r.dx, r.dy)
			}
		}
		want := yccPlanes(src, ratio.dx, ratio.dy)
		for coding, o := range yccCodings {
			o.Lossless, o.Format = true, FormatJP2
			var w bytes.Buffer
			if err := Encode(&w, src, &o); err != nil {
				t.Fatal(err)
			}
			for c := range want {
				got, cw, ch := opjComponent(t, tool, codestreamOf(t, w.Bytes()), c, 0)
				if cw*ch != len(want[c]) || !reflect.DeepEqual(got, want[c]) {
					t.Errorf("%v at %v, %s: opj_decompress returns %dx%d of other samples for component %d, which has %d",
						src.SubsampleRatio, src.Rect, coding, cw, ch, c, len(want[c]))
				}
			}
		}
	}
}

// TestOpenJPHReadsThePlanesOfAnImageYCbCr has ojph_expand 0.33.0 return the
// planes of the HT files as a .yuv file, which is the three one after the
// other, each at its own size.
func TestOpenJPHReadsThePlanesOfAnImageYCbCr(t *testing.T) {
	expand, err := exec.LookPath("ojph_expand")
	if err != nil {
		t.Skip("ojph_expand is not on PATH")
	}
	dir := t.TempDir()
	run := func(cs []byte) []byte {
		in, out := filepath.Join(dir, "in.j2c"), filepath.Join(dir, "out.yuv")
		if err := os.WriteFile(in, cs, 0o644); err != nil {
			t.Fatal(err)
		}
		if text, err := exec.Command(expand, "-i", in, "-o", out).CombinedOutput(); err != nil {
			t.Fatalf("ojph_expand: %v\n%s", err, text)
		}
		got, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if control := readOracle(t, "sycc420-odd-ht.j2c"); len(run(control)) != 13*7+2*7*4 {
		t.Fatal("control: ojph_expand does not return the planes of ojph_compress's own file")
	}
	for _, src := range yccOracleImages() {
		dx, dy := 1, 1
		for _, r := range yccRatios {
			if r.ratio == src.SubsampleRatio {
				dx, dy = yccGrid(src.Rect, r.dx, r.dy)
			}
		}
		var want []byte
		for _, plane := range yccPlanes(src, dx, dy) {
			for _, v := range plane {
				want = append(want, uint8(v))
			}
		}
		for coding, o := range yccCodings {
			if !o.HighThroughput {
				continue
			}
			o.Lossless, o.Format = true, FormatJP2
			var w bytes.Buffer
			if err := Encode(&w, src, &o); err != nil {
				t.Fatal(err)
			}
			if got := run(codestreamOf(t, w.Bytes())); !bytes.Equal(got, want) {
				t.Errorf("%v at %v, %s: ojph_expand returns %d samples that are not the image's %d", src.SubsampleRatio, src.Rect, coding, len(got), len(want))
			}
		}
	}
}
