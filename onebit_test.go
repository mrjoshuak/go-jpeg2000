package jpeg2000

import (
	"bytes"
	"image"
	"os"
	"path/filepath"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// TestOneBitImagesOfOpenJPHDecodeExactly holds every reader of samples to the source
// of two 1-bit files ojph_compress wrote with no decomposition. Their QCD gives the
// band no bit-plane by ISO/IEC 15444-1 Equation E-2, and the first codes one, as every
// such file with a sample of 0 does. ojph_expand 0.33.0 returns both exactly.
func TestOneBitImagesOfOpenJPHDecodeExactly(t *testing.T) {
	const w, h = 48, 40
	src, err := os.ReadFile(filepath.Join("testdata", "oracle", "onebit48x40.pgm"))
	if err != nil {
		t.Fatal(err)
	}
	src = src[len(src)-w*h:]
	if n := bytes.Count(src, []byte{0}); n != 641 {
		t.Fatalf("the source has %d samples of 0, want 641", n)
	}

	for _, f := range []struct {
		name string
		src  []byte
	}{
		{"onebit-ht.j2c", src},
		{"onebit-ones-ht.j2c", bytes.Repeat([]byte{1}, w*h)},
	} {
		cs := readOracle(t, f.name)
		pos, _ := mainSegment(t, cs, codestream.QCD)
		if cs[pos+4] != 0x20 || cs[pos+5] != 0 {
			t.Fatalf("%s: Sqcd 0x%02X and SPqcd 0x%02X, want one guard bit and an exponent of 0", f.name, cs[pos+4], cs[pos+5])
		}
		check := func(how string, area image.Rectangle, err error, at func(x, y int) int) {
			t.Helper()
			if err != nil {
				t.Errorf("%s, %s: %v", f.name, how, err)
				return
			}
			wrong := 0
			for y := area.Min.Y; y < area.Max.Y; y++ {
				for x := area.Min.X; x < area.Max.X; x++ {
					if at(x-area.Min.X, y-area.Min.Y) != int(f.src[y*w+x]) {
						wrong++
					}
				}
			}
			if wrong > 0 {
				t.Errorf("%s, %s: %d of %d samples are not the source's", f.name, how, wrong, area.Dx()*area.Dy())
			}
		}
		whole := image.Rect(0, 0, w, h)
		gray := func(m image.Image) func(x, y int) int {
			return func(x, y int) int {
				b := m.Bounds().Min
				r, _, _, _ := m.At(b.X+x, b.Y+y).RGBA()
				if r != 0 && r != 0xFFFF {
					return -1
				}
				return int(r / 0xFFFF)
			}
		}
		float := func(m *FloatImage) func(x, y int) int {
			return func(x, y int) int { return int(m.Components[0][y*m.Width+x]) }
		}

		img, err := Decode(bytes.NewReader(cs))
		check("Decode", whole, err, gray(img))
		area := image.Rect(10, 5, 45, 33)
		img, err = DecodeConfig(bytes.NewReader(cs), &Config{DecodeArea: &area})
		check("an area", area, err, gray(img))
		for how, tol := range map[string]Tolerance{"DecodeFloat, strict": Strict, "DecodeFloat, tolerant": Tolerant} {
			var r Report
			m, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{Tolerance: tol, Report: &r})
			check(how, whole, err, float(m))
			if len(r.Tolerated) > 0 {
				t.Errorf("%s, %s: the report lists %v", f.name, how, r.Tolerated)
			}
		}
		if err := progressiveMatches(cs); err != nil {
			t.Errorf("%s, ProgressiveDecoder: %v", f.name, err)
		}
	}
}
