package jpeg2000

import (
	"bytes"
	"errors"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestImageDecodesRefuseSignedComponents holds defect 15. Every entry point
// that returns one of Go's image types refuses a file with a signed
// component, by name, and points to the decodes that return its samples whole.
//
// The image types are unsigned, and Decode used to clamp a signed sample below
// zero to zero: of the 2,623 samples of a signed 12-bit file OpenJPEG 2.5.4
// wrote, 2,621 differed from opj_decompress's own decode of it, with a nil
// error. The files here are the signed ones in testdata/int16, written by
// OpenJPEG 2.5.4 and OpenJPH 0.33 (scripts/mkint16fixtures.sh), and one JP2
// this library wrote, for the JP2 registration with the image package.
//
// The refusal is the same under Strict and Tolerant: tolerance is about files
// cut short, and this file is whole.
func TestImageDecodesRefuseSignedComponents(t *testing.T) {
	files := map[string][]byte{}
	for _, name := range []string{"opj_s12.j2k", "ojph_s12.j2c", "opj_s16.j2k"} {
		data, err := os.ReadFile(filepath.Join("testdata", "int16", name))
		if err != nil {
			t.Fatal(err)
		}
		files[name] = data
	}
	var jp2 bytes.Buffer
	src := &Int16Image{Width: 24, Height: 20, BitDepth: 12,
		Components: [][]int16{readInt16Raw(t, "s12.raw")}}
	if err := EncodeInt16(&jp2, src, &Options{Format: FormatJP2, NumResolutions: 3}); err != nil {
		t.Fatal(err)
	}
	files["EncodeInt16 FormatJP2"] = jp2.Bytes()

	entries := map[string]func([]byte) (image.Image, error){
		"Decode": func(b []byte) (image.Image, error) { return Decode(bytes.NewReader(b)) },
		"DecodeConfig Strict": func(b []byte) (image.Image, error) {
			return DecodeConfig(bytes.NewReader(b), &Config{Tolerance: Strict})
		},
		"DecodeConfig Tolerant": func(b []byte) (image.Image, error) {
			return DecodeConfig(bytes.NewReader(b), &Config{Tolerance: Tolerant, Report: &Report{}})
		},
		"DecodeConfigCost": func(b []byte) (image.Image, error) {
			m, _, err := DecodeConfigCost(bytes.NewReader(b), nil)
			return m, err
		},
		"image.Decode": func(b []byte) (image.Image, error) {
			m, _, err := image.Decode(bytes.NewReader(b))
			return m, err
		},
	}
	for file, data := range files {
		for entry, decode := range entries {
			t.Run(file+"/"+entry, func(t *testing.T) {
				m, err := decode(data)
				if err == nil {
					t.Fatalf("returned a %T with no error", m)
				}
				if m != nil {
					t.Errorf("returned a %T with the error", m)
				}
				if !errors.Is(err, ErrUnsupportedFeature) {
					t.Errorf("error does not wrap ErrUnsupportedFeature: %v", err)
				}
				for _, want := range []string{"signed samples as an image.Image", "DecodeInt16", "DecodeFloat"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error does not say %q: %v", want, err)
					}
				}
			})
		}
	}
}

// TestTheDecodesTheSignedRefusalNamesReturnTheSamples holds the error's
// pointers to account: DecodeInt16 and DecodeFloat each return the samples of
// OpenJPEG's signed 12-bit file exactly, against the raster it was encoded
// from, which opj_decompress 2.5.4 returns from it as well.
func TestTheDecodesTheSignedRefusalNamesReturnTheSamples(t *testing.T) {
	want := readInt16Raw(t, "s12.raw")
	data, err := os.ReadFile(filepath.Join("testdata", "int16", "opj_s12.j2k"))
	if err != nil {
		t.Fatal(err)
	}
	i16, err := DecodeInt16(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	f, err := DecodeFloat(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(i16.Components[0]) != len(want) || len(f.Components[0]) != len(want) {
		t.Fatalf("decoded %d and %d samples, want %d", len(i16.Components[0]), len(f.Components[0]), len(want))
	}
	bad := 0
	for i, w := range want {
		if i16.Components[0][i] != w || f.Components[0][i] != float32(w) {
			bad++
		}
	}
	if bad > 0 {
		t.Errorf("%d of %d samples differ from the source", bad, len(want))
	}
}
