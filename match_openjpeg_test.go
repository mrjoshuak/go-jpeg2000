package jpeg2000

import (
	"bytes"
	"errors"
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
//     samples, none differing: its coefficients in float32, cut toward zero.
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
			if furthest, _ := measure(rgba(t, m)); furthest != 0 {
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

// TestMatchOpenJPEGReturnsStoredSamplesAsOpenJPEGDoes holds the cases of
// Config.MatchOpenJPEG where OpenJPEG 2.5.4 returns the stored samples:
// testdata/oracle/ycbcr3.jp2 and photoycc.jp2 are OpenJPEG's sycc.jp2
// labelled 4 and 9, and the .ppm beside each is opj_decompress 2.5.4's decode
// of it, which equals the file's stored planes (testdata/README). With the
// option Decode returns them exactly. Without it YCbCr(3) is converted from
// its video range, and PhotoYCC is refused.
func TestMatchOpenJPEGReturnsStoredSamplesAsOpenJPEGDoes(t *testing.T) {
	const w, h = 16, 12
	for _, name := range []string{"ycbcr3", "photoycc"} {
		t.Run(name, func(t *testing.T) {
			data := readOracle(t, name+".jp2")
			ppm, err := os.ReadFile(filepath.Join("testdata", "oracle", name+".ppm"))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.HasPrefix(ppm, []byte("P6\n")) || len(ppm) < w*h*3 {
				t.Fatal("not the binary PPM opj_decompress writes")
			}
			opj := ppm[len(ppm)-w*h*3:]

			m, err := DecodeConfig(bytes.NewReader(data), &Config{MatchOpenJPEG: true})
			if err != nil {
				t.Fatal(err)
			}
			r := m.(*image.RGBA)
			differ := 0
			for i := 0; i < w*h; i++ {
				for c := 0; c < 3; c++ {
					if r.Pix[4*i+c] != opj[3*i+c] {
						differ++
					}
				}
			}
			if differ > 0 {
				t.Errorf("with MatchOpenJPEG, %d of %d samples differ from opj_decompress's", differ, 3*w*h)
			}

			m, err = Decode(bytes.NewReader(data))
			switch name {
			case "ycbcr3":
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Equal(m.(*image.RGBA).Pix, r.Pix) {
					t.Error("without MatchOpenJPEG, YCbCr(3) is returned as stored")
				}
			case "photoycc":
				if !errors.Is(err, ErrUnsupportedFeature) {
					t.Errorf("without MatchOpenJPEG, PhotoYCC is not refused: %v", err)
				}
			}
		})
	}
}
