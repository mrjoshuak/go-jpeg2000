package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"strings"
	"testing"
)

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
