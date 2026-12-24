package jpeg2000

import (
	"bytes"
	"image"
	"os"
	"path/filepath"
	"testing"
)

// TestMatchOpenJPEGConvertsESYCCAsOpenJPEGDoes holds Config.MatchOpenJPEG.
//
// testdata/oracle/esycc.jp2 is OpenJPEG 2.5.4's sycc.jp2 with the EnumCS of
// its colr box changed from 18 to 24, and esycc.ppm is opj_decompress 2.5.4's
// conversion of it (testdata/README has both commands). OpenJPEG converts
// e-sYCC with sYCC's matrix, where PIMA 7667 Annex B halves the chroma.
//
//   - With the option, DecodeConfig and DecodeConfigCost return OpenJPEG's
//     samples within one count: it truncates in float32, this rounds.
//   - Without it, and through image.Decode, which cannot set it, the samples
//     are the standard's conversion of the file's own planes, and far from
//     OpenJPEG's: the control that the option is what changed them.
func TestMatchOpenJPEGConvertsESYCCAsOpenJPEGDoes(t *testing.T) {
	const w, h = 16, 12
	data := readOracle(t, "esycc.jp2")
	ppm, err := os.ReadFile(filepath.Join("testdata", "oracle", "esycc.ppm"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(ppm, []byte("P6\n")) || len(ppm) < w*h*3 {
		t.Fatal("esycc.ppm is not the binary PPM opj_decompress writes")
	}
	opj := ppm[len(ppm)-w*h*3:]

	// The standard's conversion of the file's planes, which DecodeFloat
	// returns unconverted.
	f, err := DecodeFloat(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	planes := make([][]int32, 3)
	for c := range planes {
		planes[c] = make([]int32, w*h)
		for i, v := range f.Components[c] {
			planes[c][i] = int32(v)
		}
	}
	convertEYCCToRGB(planes, 8)

	rgba := func(t *testing.T, m image.Image) *image.RGBA {
		t.Helper()
		r, ok := m.(*image.RGBA)
		if !ok {
			t.Fatalf("decoded a %T, want *image.RGBA", m)
		}
		if b := r.Bounds(); b.Dx() != w || b.Dy() != h {
			t.Fatalf("decoded %dx%d, want %dx%d", b.Dx(), b.Dy(), w, h)
		}
		return r
	}
	// furthest is the largest difference from OpenJPEG's samples, and wrong
	// the number of samples that differ from the standard's conversion.
	measure := func(r *image.RGBA) (furthest, wrong int) {
		for i := 0; i < w*h; i++ {
			for c := 0; c < 3; c++ {
				v := int(r.Pix[4*i+c])
				d := v - int(opj[3*i+c])
				if d < 0 {
					d = -d
				}
				furthest = max(furthest, d)
				if int32(v) != planes[c][i] {
					wrong++
				}
			}
		}
		return furthest, wrong
	}

	match := map[string]func() (image.Image, error){
		"DecodeConfig": func() (image.Image, error) {
			return DecodeConfig(bytes.NewReader(data), &Config{MatchOpenJPEG: true})
		},
		"DecodeConfigCost": func() (image.Image, error) {
			m, _, err := DecodeConfigCost(bytes.NewReader(data), &Config{MatchOpenJPEG: true})
			return m, err
		},
	}
	for name, decode := range match {
		t.Run(name+" MatchOpenJPEG", func(t *testing.T) {
			m, err := decode()
			if err != nil {
				t.Fatal(err)
			}
			if furthest, _ := measure(rgba(t, m)); furthest > 1 {
				t.Errorf("differs from opj_decompress's conversion by up to %d", furthest)
			}
		})
	}

	standard := map[string]func() (image.Image, error){
		"Decode":       func() (image.Image, error) { return Decode(bytes.NewReader(data)) },
		"DecodeConfig": func() (image.Image, error) { return DecodeConfig(bytes.NewReader(data), &Config{}) },
		"image.Decode": func() (image.Image, error) {
			m, _, err := image.Decode(bytes.NewReader(data))
			return m, err
		},
	}
	for name, decode := range standard {
		t.Run(name+" standard", func(t *testing.T) {
			m, err := decode()
			if err != nil {
				t.Fatal(err)
			}
			furthest, wrong := measure(rgba(t, m))
			if wrong > 0 {
				t.Errorf("%d samples differ from PIMA 7667 Annex B's conversion", wrong)
			}
			if furthest < 10 {
				t.Errorf("within %d of OpenJPEG's: the fixture does not tell the two conversions apart", furthest)
			}
		})
	}
}
