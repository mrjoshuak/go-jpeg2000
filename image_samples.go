package jpeg2000

import (
	"fmt"
	"image"
	"reflect"
)

// maxEncodePixels bounds the image Encode allocates planes for: a plane of
// 32-bit samples at the bound is 1 TiB on a 64-bit platform and 1 GiB on a
// 32-bit one. Past it the allocation is a panic and not an error.
// image.Uniform, whose bounds are 2e9 on a side, is far past it.
const maxEncodePixels = 1 << (28 + 10*(^uint(0)>>63))

// checkImage refuses an image with no samples to encode, or with more than
// can be held.
func checkImage(m image.Image) error {
	if m == nil {
		return fmt.Errorf("jpeg2000: the image is nil")
	}
	if v := reflect.ValueOf(m); v.Kind() == reflect.Ptr && v.IsNil() && v.Type().Elem().PkgPath() == "image" {
		return fmt.Errorf("jpeg2000: the image is a nil %T", m)
	}
	b := m.Bounds()
	w, h := b.Dx(), b.Dy()
	if b.Empty() || w <= 0 || h <= 0 {
		return fmt.Errorf("jpeg2000: the image is empty: its bounds are %v", b)
	}
	if uint64(w) > maxEncodePixels/uint64(h) {
		return fmt.Errorf("jpeg2000: the %T is %dx%d, more samples than an encode can hold", m, w, h)
	}
	if p, ok := m.(*image.Paletted); ok {
		return checkPaletted(p)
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
