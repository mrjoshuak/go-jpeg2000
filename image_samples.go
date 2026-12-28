package jpeg2000

// How Encode takes samples from an image.Image that is not one of the six
// types extractImageData reads directly.
//
// All Go says of such an image is its color model, the colors At returns, and
// what a color's RGBA method makes of it: 16-bit values, premultiplied. A
// layout is one way of storing pixels, and says of each color whether it
// holds it exactly. The layouts an image might have are tried in order, and
// the first that holds every pixel is the image's. So the model proposes and
// the pixels decide: an image whose colors are deeper than its model says, or
// have an alpha it does not have, is stored as its colors are.
//
// Every image used to be cut to 8 bits here, with a nil error (defect 127),
// and a palette was asked for alpha by converting one color with it, which
// answers with the nearest entry (defect 128).

import (
	"fmt"
	"image"
	"image/color"
	"reflect"

	"github.com/mrjoshuak/go-jpeg2000/internal/box"
)

// checkImage refuses a nil image. What size it may be is checkGrid's to say.
func checkImage(m image.Image) error {
	if m == nil {
		return fmt.Errorf("jpeg2000: the image is nil")
	}
	if v := reflect.ValueOf(m); v.Kind() == reflect.Ptr && v.IsNil() && v.Type().Elem().PkgPath() == "image" {
		return fmt.Errorf("jpeg2000: the image is a nil %T", m)
	}
	return nil
}

// checkBuffers refuses an image of package image exactly where its At panics on
// a pixel of the rectangle, for want of a buffer that holds it. It is asked before the planes, which the
// rectangle sizes, are allocated (defect 139). A type of a caller's own has only
// At, and cannot be asked. The rectangle is one checkGrid has passed.
//
// The offsets are those of the types' PixOffset, YOffset, COffset and AOffset.
// Each is 0 at Rect.Min wherever that is, so a SubImage, which cuts the front
// off its buffer and keeps the stride, is held to its own pixels only.
//
// The bound is the length of the buffer, but for the types of 4 and 8 bytes a
// pixel it is the capacity, because that is what At reads: it takes a pixel as
// Pix[i:i+4:i+4], which Go bounds by the capacity. An image of those types
// whose Pix is short in length alone has pixels, and is encoded.
func checkBuffers(m image.Image) error {
	switch p := m.(type) {
	case *image.Gray:
		return checkPlane(m, "Pix", p.Pix, "Stride", p.Stride, p.Rect.Dx(), 1, p.Rect.Dy())
	case *image.Gray16:
		return checkPlane(m, "Pix", p.Pix, "Stride", p.Stride, p.Rect.Dx(), 2, p.Rect.Dy())
	case *image.Alpha:
		return checkPlane(m, "Pix", p.Pix, "Stride", p.Stride, p.Rect.Dx(), 1, p.Rect.Dy())
	case *image.Alpha16:
		return checkPlane(m, "Pix", p.Pix, "Stride", p.Stride, p.Rect.Dx(), 2, p.Rect.Dy())
	case *image.RGBA:
		return checkPlane(m, "Pix capacity", p.Pix[:cap(p.Pix)], "Stride", p.Stride, p.Rect.Dx(), 4, p.Rect.Dy())
	case *image.RGBA64:
		return checkPlane(m, "Pix capacity", p.Pix[:cap(p.Pix)], "Stride", p.Stride, p.Rect.Dx(), 8, p.Rect.Dy())
	case *image.NRGBA:
		return checkPlane(m, "Pix capacity", p.Pix[:cap(p.Pix)], "Stride", p.Stride, p.Rect.Dx(), 4, p.Rect.Dy())
	case *image.NRGBA64:
		return checkPlane(m, "Pix capacity", p.Pix[:cap(p.Pix)], "Stride", p.Stride, p.Rect.Dx(), 8, p.Rect.Dy())
	case *image.CMYK:
		return checkPlane(m, "Pix capacity", p.Pix[:cap(p.Pix)], "Stride", p.Stride, p.Rect.Dx(), 4, p.Rect.Dy())
	case *image.Paletted:
		return checkPlane(m, "Pix", p.Pix, "Stride", p.Stride, p.Rect.Dx(), 1, p.Rect.Dy())
	case *image.YCbCr:
		return checkYCbCrPlanes(m, p)
	case *image.NYCbCrA:
		if err := checkYCbCrPlanes(m, &p.YCbCr); err != nil {
			return err
		}
		return checkPlane(m, "A", p.A, "AStride", p.AStride, p.Rect.Dx(), 1, p.Rect.Dy())
	}
	return nil
}

// checkYCbCrPlanes holds each plane of p to its own stride. COffset says how
// many chroma samples a row and a column have: with a stride of 0 it is the
// column of a sample alone, and at the first column with a stride of 1 its
// row.
func checkYCbCrPlanes(m image.Image, p *image.YCbCr) error {
	r := p.Rect
	if err := checkPlane(m, "Y", p.Y, "YStride", p.YStride, r.Dx(), 1, r.Dy()); err != nil {
		return err
	}
	grid := image.YCbCr{SubsampleRatio: p.SubsampleRatio, Rect: r}
	width := grid.COffset(r.Max.X-1, r.Min.Y) + 1
	grid.CStride = 1
	height := grid.COffset(r.Min.X, r.Max.Y-1) + 1
	if err := checkPlane(m, "Cb", p.Cb, "CStride", p.CStride, width, 1, height); err != nil {
		return err
	}
	return checkPlane(m, "Cr", p.Cr, "CStride", p.CStride, width, 1, height)
}

// checkPlane holds one buffer to height rows of width samples of size bytes,
// each row a stride after the last. Every byte read has to lie in it, and no
// more is asked: rows may overlap, or with a stride of 0 be one row repeated,
// for At returns their pixels, and an image of one row never uses its stride.
// The rows are counted by a division, since a stride may be anything and its
// product with them may wrap.
func checkPlane(m image.Image, name string, pix []uint8, strideName string, stride, width, size, height int) error {
	b := m.Bounds()
	if height > 1 && stride < 0 {
		return fmt.Errorf("jpeg2000: the %T is %dx%d, and its %s of %d puts rows before the start of its buffer",
			m, b.Dx(), b.Dy(), strideName, stride)
	}
	row, n := int64(width)*int64(size), int64(len(pix))
	if n < row || height > 1 && stride > 0 && (n-row)/int64(stride) < int64(height-1) {
		return fmt.Errorf("jpeg2000: the %T is %dx%d, and its %s of %d bytes does not hold %d rows of %d bytes with a %s of %d",
			m, b.Dx(), b.Dy(), name, n, height, row, strideName, stride)
	}
	return nil
}

// checkPaletted refuses an indexed image with a pixel its palette has no
// color for, on which At panics or returns nil.
func checkPaletted(p *image.Paletted) error {
	if len(p.Palette) == 0 {
		return fmt.Errorf("jpeg2000: the *image.Paletted has an empty palette")
	}
	for y := p.Rect.Min.Y; y < p.Rect.Max.Y; y++ {
		for x := p.Rect.Min.X; x < p.Rect.Max.X; x++ {
			if i := int(p.ColorIndexAt(x, y)); i >= len(p.Palette) {
				return fmt.Errorf("jpeg2000: pixel (%d,%d) of the *image.Paletted is index %d, and its palette has %d colors",
					x, y, i, len(p.Palette))
			}
		}
	}
	return nil
}

// sampleLayout is one way of storing an image's pixels.
type sampleLayout struct {
	components int
	precision  int
	opacity    uint16 // encoder.opacity
	cmyk       bool   // encoder.cmyk
	madeRGB    bool   // encoder.madeRGB
	ycc        bool   // encoder.ycc
	// read returns the samples of a color, and false where they would not
	// be the color exactly.
	read func(c color.Color) ([4]int32, bool)
}

// rgbaOf is what a color's RGBA method returns, and false for values that are
// not the 16 bits color.Color says they are.
func rgbaOf(c color.Color) ([4]uint32, bool) {
	r, g, b, a := c.RGBA()
	return [4]uint32{r, g, b, a}, (r|g|b|a)>>16 == 0
}

// toPrecision takes 16-bit values to samples of 16 bits, which they are, or
// of 8, and returns false for a value that is not an 8-bit one widened.
func toPrecision(v [4]uint32, precision int) (s [4]int32, ok bool) {
	for i := range v {
		if precision == 16 {
			s[i] = int32(v[i])
			continue
		}
		if v[i]%0x101 != 0 {
			return s, false
		}
		s[i] = int32(v[i] / 0x101)
	}
	return s, true
}

// straightOf returns, at 16 bits, the values of a color that stores its alpha
// straight. RGBA does not give them back: it multiplies by the alpha.
func straightOf(c color.Color) ([4]uint32, bool) {
	switch c := c.(type) {
	case color.NRGBA:
		return [4]uint32{uint32(c.R) * 0x101, uint32(c.G) * 0x101, uint32(c.B) * 0x101, uint32(c.A) * 0x101}, true
	case color.NRGBA64:
		return [4]uint32{uint32(c.R), uint32(c.G), uint32(c.B), uint32(c.A)}, true
	}
	return [4]uint32{}, false
}

// divideAlpha is the straight color the standard library makes of a
// premultiplied one.
func divideAlpha(v [4]uint32) [4]uint32 {
	c := color.NRGBA64Model.Convert(color.RGBA64{R: uint16(v[0]), G: uint16(v[1]), B: uint16(v[2]), A: uint16(v[3])})
	s, _ := straightOf(c)
	return s
}

func grayLayout(precision int) sampleLayout {
	return sampleLayout{components: 1, precision: precision, read: func(c color.Color) (s [4]int32, ok bool) {
		v, ok := rgbaOf(c)
		if !ok || v[3] != 0xFFFF || v[0] != v[1] || v[1] != v[2] {
			return s, false
		}
		return toPrecision(v, precision)
	}}
}

func rgbLayout(precision int) sampleLayout {
	return sampleLayout{components: 3, precision: precision, read: func(c color.Color) (s [4]int32, ok bool) {
		v, ok := rgbaOf(c)
		if !ok || v[3] != 0xFFFF {
			return s, false
		}
		return toPrecision(v, precision)
	}}
}

// premultipliedLayout holds what RGBA returns. A color that stores its alpha
// straight fits where dividing by the alpha gives it back.
func premultipliedLayout(precision int) sampleLayout {
	l := sampleLayout{components: 4, precision: precision, opacity: box.ChannelPremultiplied}
	l.read = func(c color.Color) (s [4]int32, ok bool) {
		v, ok := rgbaOf(c)
		if !ok {
			return s, false
		}
		if straight, ok := straightOf(c); ok && straight != divideAlpha(v) {
			return s, false
		}
		return toPrecision(v, precision)
	}
	return l
}

// straightLayout holds the values of a color that stores its alpha straight,
// and those of any other where multiplying by the alpha gives RGBA back.
func straightLayout(precision int) sampleLayout {
	l := sampleLayout{components: 4, precision: precision, opacity: box.ChannelOpacity}
	l.read = func(c color.Color) (s [4]int32, ok bool) {
		if straight, ok := straightOf(c); ok {
			return toPrecision(straight, precision)
		}
		v, ok := rgbaOf(c)
		if !ok {
			return s, false
		}
		n := divideAlpha(v)
		r, g, b, a := color.NRGBA64{R: uint16(n[0]), G: uint16(n[1]), B: uint16(n[2]), A: uint16(n[3])}.RGBA()
		if [4]uint32{r, g, b, a} != v {
			return s, false
		}
		return toPrecision(n, precision)
	}
	return l
}

// roundedLayout is what a lossy encode stores where no layout is exact: RGBA
// at 16 bits, which is all color.Color says of a color.
func roundedLayout() sampleLayout {
	l := premultipliedLayout(16)
	l.read = func(c color.Color) (s [4]int32, ok bool) {
		v, ok := rgbaOf(c)
		if !ok {
			return s, false
		}
		return toPrecision(v, 16)
	}
	return l
}

// cmykLayout holds the four inks of a color.CMYK as they are.
func cmykLayout() sampleLayout {
	return sampleLayout{components: 4, precision: 8, cmyk: true, read: func(c color.Color) (s [4]int32, ok bool) {
		k, ok := c.(color.CMYK)
		return [4]int32{int32(k.C), int32(k.M), int32(k.Y), int32(k.K)}, ok
	}}
}

// yccLayout holds the luma and the two color differences of a color.YCbCr as
// they are, which is how a file that can say what they are stores them
// (encoder.storesPlanes).
func yccLayout() sampleLayout {
	return sampleLayout{components: 3, precision: 8, ycc: true, read: func(c color.Color) (s [4]int32, ok bool) {
		y, ok := c.(color.YCbCr)
		return [4]int32{int32(y.Y), int32(y.Cb), int32(y.Cr)}, ok
	}}
}

// nyccaLayout is yccLayout with the alpha of a color.NYCbCrA, which is
// straight.
func nyccaLayout() sampleLayout {
	l := sampleLayout{components: 4, precision: 8, opacity: box.ChannelOpacity, ycc: true}
	l.read = func(c color.Color) (s [4]int32, ok bool) {
		y, ok := c.(color.NYCbCrA)
		return [4]int32{int32(y.Y), int32(y.Cb), int32(y.Cr), int32(y.A)}, ok
	}
	return l
}

// ycbcrGrid returns the factors by which an image.YCbCr or image.NYCbCrA
// holds its chroma coarser than its luma, as XRsiz and YRsiz take them, and 1
// and 1 where a component on that grid would not have each sample where Go
// reads it, or the image is of another type.
//
// A component has its samples at the multiples of XRsiz and YRsiz from the
// origin of the reference grid (ISO/IEC 15444-1 B.2), which is where this
// encoder puts the image's corner: Options.ImageOffset is not implemented. So
// the sample over column x of the image is x/XRsiz, counted from the corner.
// Go counts from the origin of the image's own coordinates
// (image.YCbCr.COffset), which is the same sample where Rect.Min is a
// multiple of the factors and not where it is odd, as in a SubImage: the
// first sample then covers one column, and no grid of the format has it so.
// It is asked of COffset, column by column and row by row, as
// checkYCbCrPlanes asks it for the size of the planes.
func ycbcrGrid(m image.Image) (dx, dy int) {
	var p *image.YCbCr
	switch m := m.(type) {
	case *image.YCbCr:
		p = m
	case *image.NYCbCrA:
		p = &m.YCbCr
	default:
		return 1, 1
	}
	switch p.SubsampleRatio {
	case image.YCbCrSubsampleRatio422:
		dx, dy = 2, 1
	case image.YCbCrSubsampleRatio420:
		dx, dy = 2, 2
	case image.YCbCrSubsampleRatio440:
		dx, dy = 1, 2
	case image.YCbCrSubsampleRatio411:
		dx, dy = 4, 1
	case image.YCbCrSubsampleRatio410:
		dx, dy = 4, 2
	default:
		return 1, 1
	}
	r := p.Rect
	grid := image.YCbCr{SubsampleRatio: p.SubsampleRatio, Rect: r}
	for x := r.Min.X; x < r.Max.X; x++ {
		if grid.COffset(x, r.Min.Y) != (x-r.Min.X)/dx {
			return 1, 1
		}
	}
	grid.CStride = 1
	for y := r.Min.Y; y < r.Max.Y; y++ {
		if grid.COffset(r.Min.X, y) != (y-r.Min.Y)/dy {
			return 1, 1
		}
	}
	return dx, dy
}

// ycbcrLayout holds the 8-bit RGB of a color.YCbCr, as color.YCbCrToRGB
// defines it: what is stored where the planes are not (encoder.storesPlanes).
func ycbcrLayout() sampleLayout {
	return sampleLayout{components: 3, precision: 8, madeRGB: true, read: func(c color.Color) (s [4]int32, ok bool) {
		y, ok := c.(color.YCbCr)
		r, g, b := color.YCbCrToRGB(y.Y, y.Cb, y.Cr)
		return [4]int32{int32(r), int32(g), int32(b)}, ok
	}}
}

// nycbcraLayout is ycbcrLayout with the alpha of a color.NYCbCrA, which is
// straight.
func nycbcraLayout() sampleLayout {
	l := sampleLayout{components: 4, precision: 8, opacity: box.ChannelOpacity, madeRGB: true}
	l.read = func(c color.Color) (s [4]int32, ok bool) {
		y, ok := c.(color.NYCbCrA)
		r, g, b := color.YCbCrToRGB(y.Y, y.Cb, y.Cr)
		return [4]int32{int32(r), int32(g), int32(b), int32(y.A)}, ok
	}
	return l
}

// sampleLayouts returns the layouts an image of this color model might have,
// in the order they are tried: the model's own first. planes is
// encoder.storesPlanes, which says whether a model of luma and chroma is
// stored as that or as its RGB.
func sampleLayouts(model color.Model, planes bool) []sampleLayout {
	if p, ok := model.(color.Palette); ok {
		return paletteLayouts(p)
	}
	others := modelLayouts(model)
	switch model {
	case color.GrayModel:
		return append([]sampleLayout{grayLayout(8)}, others...)
	case color.Gray16Model:
		return append([]sampleLayout{grayLayout(16)}, others...)
	case color.RGBAModel, color.AlphaModel:
		return append([]sampleLayout{premultipliedLayout(8)}, others...)
	case color.RGBA64Model, color.Alpha16Model:
		return append([]sampleLayout{premultipliedLayout(16)}, others...)
	case color.NRGBAModel:
		return append([]sampleLayout{straightLayout(8)}, others...)
	case color.NRGBA64Model:
		return append([]sampleLayout{straightLayout(16)}, others...)
	case color.CMYKModel:
		return append([]sampleLayout{cmykLayout()}, others...)
	case color.YCbCrModel:
		if planes {
			return append([]sampleLayout{yccLayout()}, others...)
		}
		return append([]sampleLayout{ycbcrLayout()}, others...)
	case color.NYCbCrAModel:
		if planes {
			return append([]sampleLayout{nyccaLayout()}, others...)
		}
		return append([]sampleLayout{nycbcraLayout()}, others...)
	}
	return others
}

// paletteLayouts puts first the layout that holds every entry, used or not,
// so that images that share a palette are stored alike. A gray palette is
// stored as three components, as it always has been.
func paletteLayouts(p color.Palette) []sampleLayout {
	layouts := colorLayouts(false, false, false)
	for i, l := range layouts {
		if l.holds(p) {
			return append(layouts[i:i+1:i+1], layouts...)
		}
	}
	return layouts
}

func (l sampleLayout) holds(p color.Palette) bool {
	for _, c := range p {
		if c == nil {
			continue
		}
		if _, ok := l.read(c); !ok {
			return false
		}
	}
	return true
}

// modelLayouts asks a model this package does not know what it keeps, by
// converting colors with it: a transparent one, a 16-bit one, and the three
// primaries, which a model of grays makes gray.
func modelLayouts(model color.Model) []sampleLayout {
	convert := func(c color.Color) ([4]uint32, bool) {
		if model == nil {
			return [4]uint32{}, false
		}
		got := model.Convert(c)
		if got == nil {
			return [4]uint32{}, false
		}
		return rgbaOf(got)
	}
	transparent, ok := convert(color.Transparent)
	alpha := ok && transparent[3] == 0
	fine, ok := convert(color.Gray16{Y: 0x1234})
	_, coarse := toPrecision(fine, 8)
	deep := ok && !coarse
	gray := true
	for _, c := range []color.RGBA{{R: 255, A: 255}, {G: 255, A: 255}, {B: 255, A: 255}} {
		v, ok := convert(c)
		gray = gray && ok && v[0] == v[1] && v[1] == v[2]
	}
	return colorLayouts(gray, alpha, deep)
}

// colorLayouts lists the layouts for colors of which nothing is known but
// what is given: gray where a model has only grays, alpha where it has a
// transparent color, deep where it has more than 8 bits. 8 bits come before
// 16 and premultiplied before straight, which is what was written for an
// image either of the two holds.
func colorLayouts(gray, alpha, deep bool) []sampleLayout {
	var out []sampleLayout
	add := func(layout func(precision int) sampleLayout) {
		if !deep {
			out = append(out, layout(8))
		}
		out = append(out, layout(16))
	}
	if gray && !alpha {
		add(grayLayout)
	}
	if !alpha {
		add(rgbLayout)
	}
	if !deep {
		out = append(out, premultipliedLayout(8), straightLayout(8))
	}
	return append(out, premultipliedLayout(16), straightLayout(16))
}

// extractColors reads an image through At, in the first layout that holds
// every pixel exactly. Where none does a lossless encode is refused, and a
// lossy one stores what RGBA returns.
func (e *encoder) extractColors() error {
	if p, ok := e.img.(*image.Paletted); ok {
		if err := checkPaletted(p); err != nil {
			return err
		}
	}
	layouts := sampleLayouts(e.img.ColorModel(), e.storesPlanes())
	if !e.options.Lossless {
		layouts = append(layouts, roundedLayout())
	}
	var planes [4][]int32
	for _, l := range layouts {
		ok, err := e.readColors(l, &planes)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		e.numComponents = l.components
		e.opacity = l.opacity
		e.cmyk = l.cmyk
		e.madeRGB = l.madeRGB
		e.ycc = l.ycc
		e.componentPrecision = make([]int, l.components)
		e.componentSigned = make([]bool, l.components)
		for c := range e.componentPrecision {
			e.componentPrecision[c] = l.precision
		}
		e.componentData = planes[:l.components:l.components]
		return nil
	}
	return fmt.Errorf("jpeg2000: the colors of the %T have no exact form: neither gray, RGB, premultiplied nor "+
		"straight RGBA of 8 or 16 bits holds them all", e.img)
}

// readColors fills planes with the image's pixels in one layout, and stops
// with false at the first the layout does not hold.
func (e *encoder) readColors(l sampleLayout, planes *[4][]int32) (bool, error) {
	b := e.img.Bounds()
	for c := 0; c < l.components; c++ {
		if planes[c] == nil {
			planes[c] = make([]int32, e.width*e.height)
		}
	}
	i := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			px := e.img.At(x, y)
			if px == nil {
				return false, fmt.Errorf("jpeg2000: the %T has no color at (%d,%d)", e.img, x, y)
			}
			s, ok := l.read(px)
			if !ok {
				return false, nil
			}
			for c := 0; c < l.components; c++ {
				planes[c][i] = s[c]
			}
			i++
		}
	}
	return true, nil
}
