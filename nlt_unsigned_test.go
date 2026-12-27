package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// TestNLTOverAnUnsignedComponentChangesNothing puts an NLT segment of type 3 in
// files of unsigned components, and requires each decode to answer as it does
// without: the same samples, or the same refusal. ISO/IEC 15444-2 K.2.3 has
// type 3 change a sample only where it is negative, and its NOTE 2 calls that
// "intentionally the identity transformation for unsigned components". The files
// of 8 and 12 bits are OpenJPEG's, which ignores the segment.
func TestNLTOverAnUnsignedComponentChangesNothing(t *testing.T) {
	gray16 := image.NewGray16(image.Rect(0, 0, 32, 32))
	for i := range gray16.Pix {
		gray16.Pix[i] = uint8(i * 151)
	}
	var buf bytes.Buffer
	if err := Encode(&buf, gray16, &Options{Format: FormatJ2K, Lossless: true, NumResolutions: 3}); err != nil {
		t.Fatal(err)
	}
	top := make([]int32, 16)
	for i := range top {
		top[i] = int32(i-8) << 28 // black to white, at 32 bits
	}
	deep := rangeSpec{prec: 32, guard: 3, bands: [][][]int32{{top}}}

	for _, f := range []struct {
		name string
		bits byte
		cs   []byte
	}{
		{"8 bits", 8, readOracle(t, "blocks16.j2k")},
		{"12 bits", 12, readOracle(t, "depth12-gray.j2k")},
		{"16 bits", 16, buf.Bytes()},
		{"32 bits", 32, deep.codestream(nil)},
	} {
		// Cnlt for every component, and BDnlt equal to Ssiz.
		with := inMainHeader(t, f.cs, segment(codestream.NLT, 0xFF, 0xFF, f.bits-1, 3))
		for _, e := range []areaEntry{areaImage, areaCost, areaFloat, areaInt16, areaHalf, {"the progressive decoder",
			func(cs []byte, _ *Config) (areaPlanes, error) {
				img, err := progressiveWhole(cs)
				if err != nil {
					return areaPlanes{}, err
				}
				return planesOf(img.Width, img.Height, img.Components), nil
			}}} {
			for _, cfg := range []*Config{nil, {QualityLayers: 1}} {
				want, werr := e.decode(f.cs, cfg)
				got, err := e.decode(with, cfg)
				name := f.name + ", " + e.name
				if fmt.Sprint(err) != fmt.Sprint(werr) {
					t.Errorf("%s: %v with the segment and %v without", name, err, werr)
					continue
				}
				requireAreaPlanes(t, name, got, want)
			}
		}
	}
}
