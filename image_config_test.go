package jpeg2000

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// TestImageDecodeConfigModelIsDecodes holds defect 92 (a). image.DecodeConfig
// returns, for each file, the dimensions and the color model of the image
// Decode returns for it, over the image types Decode returns: Gray, Gray16,
// RGBA and RGBA64, and from a JP2 file's boxes NRGBA and NRGBA64 for a
// straight opacity, CMYK, YCbCr and NYCbCrA for the planes of an sYCC file,
// and the channels a palette makes. It used to return a nil ColorModel for
// every file.
//
// The files are written by OpenJPEG 2.5.4 and OpenJPH 0.33 (testdata/oracle,
// where each has its command) where one has the layout, and by this library
// for 16-bit three- and four-component files, which no oracle fixture has.
func TestImageDecodeConfigModelIsDecodes(t *testing.T) {
	files := map[string][]byte{}
	for _, name := range []string{"style-reset.j2k", "depth12-gray.j2k", "deep25.j2c", "depth5-rgb.j2k", "sycc.jp2",
		"alpha-straight.jp2", "cmyk.jp2", "pclr.jp2", "cdef-order.jp2", "esycc-cdef.jp2",
		"sycc420.jp2", "sycc420-off11.jp2", "sycc420-12.jp2", "sycc-apart.jp2", "sycc420-four.jp2"} {
		data, err := os.ReadFile(filepath.Join("testdata", "oracle", name))
		if err != nil {
			t.Fatal(err)
		}
		files[name] = data
	}
	encode := func(name string, m image.Image, format Format) {
		var buf bytes.Buffer
		if err := Encode(&buf, m, &Options{Format: format, Lossless: true, NumResolutions: 2}); err != nil {
			t.Fatal(err)
		}
		files[name] = buf.Bytes()
	}
	opaque := image.NewRGBA64(image.Rect(0, 0, 12, 10))
	alpha := image.NewRGBA64(image.Rect(0, 0, 12, 10))
	for i := 0; i < 120; i++ {
		v := uint16(i * 500)
		opaque.SetRGBA64(i%12, i/12, color.RGBA64{R: v, G: v / 2, B: v / 3, A: 0xFFFF})
		alpha.SetRGBA64(i%12, i/12, color.RGBA64{R: v / 2, G: v / 3, B: v / 4, A: v})
	}
	encode("RGBA64 opaque JP2", opaque, FormatJP2)
	encode("RGBA64 with alpha J2K", alpha, FormatJ2K)
	encode("NRGBA64 JP2", &image.NRGBA64{Pix: alpha.Pix, Stride: alpha.Stride, Rect: alpha.Rect}, FormatJP2)
	files["sYCC with a straight opacity"] = editJP2(t, files["sycc420-four.jp2"], withBox("cdef",
		cdefBody([3]uint16{0, 0, 1}, [3]uint16{1, 0, 2}, [3]uint16{2, 0, 3}, [3]uint16{3, 1, 0})))
	pclr := files["pclr.jp2"]
	files["a palette of one column"] = editJP2(t, pclr, edits(replacedBox("cmap", cmapBody([3]int{0, 1, 1})),
		replacedBox("colr", enumColr(17))))
	files["a palette of 16-bit columns, e-sRGB"] = editJP2(t, pclr, edits(
		replacedBox("pclr", pclrBody(256, []byte{15, 15, 15}, func(e, c int) uint64 { return uint64(e*257 - c) })),
		replacedBox("colr", enumColr(20))))

	seen := map[color.Model]bool{}
	for name, data := range files {
		t.Run(name, func(t *testing.T) {
			cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if format != "jp2" && format != "j2k" {
				t.Errorf("format %q", format)
			}
			m, err := Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.ColorModel == nil {
				t.Fatal("ColorModel is nil")
			}
			if cfg.ColorModel != m.ColorModel() {
				t.Errorf("ColorModel is %v; Decode returned a %T, whose model is %v", cfg.ColorModel, m, m.ColorModel())
			}
			if b := m.Bounds(); cfg.Width != b.Dx() || cfg.Height != b.Dy() {
				t.Errorf("Config says %dx%d; Decode returned %dx%d", cfg.Width, cfg.Height, b.Dx(), b.Dy())
			}
			seen[m.ColorModel()] = true
		})
	}
	for _, want := range []color.Model{color.GrayModel, color.Gray16Model, color.RGBAModel, color.RGBA64Model,
		color.NRGBAModel, color.NRGBA64Model, color.CMYKModel, color.YCbCrModel, color.NYCbCrAModel} {
		if !seen[want] {
			t.Errorf("no file decoded to the model %v, so it was not compared", want)
		}
	}
}

// TestImageDecodeConfigRefusesWhatDecodeRefuses holds defect 92 (b). For a
// file Decode refuses because no image.Image holds what it would return,
// image.DecodeConfig returns the same error, where it used to return a Config
// for an image nobody could have: a signed component (OpenJPEG's signed
// 12-bit file), components of different precisions, two components, and
// e-sRGB at a depth PIMA 7667 does not define. So for what a JP2 file's
// boxes describe: YCCK, CMYK of 16 bits, a gray image with an opacity, e-sRGB
// through an 8-bit palette, and a malformed channel definition box, which is
// not an unsupported feature but the file's fault. DecodeMetadata still
// reports the dimensions of each.
func TestImageDecodeConfigRefusesWhatDecodeRefuses(t *testing.T) {
	signed, err := os.ReadFile(filepath.Join("testdata", "int16", "opj_s12.j2k"))
	if err != nil {
		t.Fatal(err)
	}
	mixed := rgbaLossless(t)
	siz, _ := mainSegment(t, mixed, codestream.SIZ)
	mixed = append([]byte(nil), mixed...)
	mixed[siz+4+2+32+2+3*3] = 11 // component 3 declared 12 bits
	two := baseHeader(64, 64)
	two.comps = 2
	// Encode does not label 16 bits CMYK, so the label is put on afterward.
	var deep bytes.Buffer
	if err := Encode(&deep, image.NewRGBA64(image.Rect(0, 0, 8, 8)), &Options{Format: FormatJP2, Lossless: true}); err != nil {
		t.Fatal(err)
	}
	cmyk16 := editJP2(t, deep.Bytes(), edits(withoutBox("cdef"), replacedBox("colr", enumColr(12))))
	pclr := readOracle(t, "pclr.jp2")
	rgb := func(c, t, a uint16) [3]uint16 { return [3]uint16{c, t, a} }

	files := []struct {
		name, says string
		data       []byte
	}{
		{"signed", "signed samples as an image.Image", signed},
		{"mixed precision", "components of different precisions", mixed},
		{"two components", "2 channels as an image.Image", two.codestream()},
		{"8-bit e-sRGB", "e-sRGB of 8 bits", encodeESRGB(t, false, 200)},
		{"YCCK", "YCCK (EnumCS 13)", editJP2(t, readOracle(t, "cmyk.jp2"), replacedBox("colr", enumColr(13)))},
		{"16-bit CMYK", "CMYK of 16 bits", cmyk16},
		{"gray with an opacity", "gray image with an opacity", editJP2(t, pclr, edits(
			replacedBox("cmap", cmapBody([3]int{0, 1, 0}, [3]int{0, 1, 1})), replacedBox("colr", enumColr(17)),
			withBox("cdef", cdefBody(rgb(0, 0, 1), rgb(1, 1, 0)))))},
		{"e-sRGB through an 8-bit palette", "e-sRGB of 8 bits", editJP2(t, pclr, replacedBox("colr", enumColr(20)))},
		{"a channel described twice in the place of another", "does not describe channel 1", editJP2(t, readOracle(t, "cdef-order.jp2"),
			replacedBox("cdef", cdefBody(rgb(0, 0, 1), rgb(0, 0, 2), rgb(2, 0, 3))))},
	}
	for _, f := range files {
		t.Run(f.name, func(t *testing.T) {
			_, _, cerr := image.DecodeConfig(bytes.NewReader(f.data))
			if cerr == nil {
				t.Fatal("image.DecodeConfig returned a Config")
			}
			if !strings.Contains(cerr.Error(), f.says) {
				t.Errorf("error does not say %q: %v", f.says, cerr)
			}
			_, derr := Decode(bytes.NewReader(f.data))
			if derr == nil || !strings.HasSuffix(derr.Error(), cerr.Error()) {
				t.Errorf("Decode's error is not the same one: %v, against %v", derr, cerr)
			}
			if errors.Is(derr, ErrUnsupportedFeature) != errors.Is(cerr, ErrUnsupportedFeature) {
				t.Errorf("only one of the errors wraps ErrUnsupportedFeature: %v, %v", derr, cerr)
			}
			md, err := DecodeMetadata(bytes.NewReader(f.data))
			if err != nil || md.Width == 0 || md.Height == 0 {
				t.Errorf("DecodeMetadata does not report the dimensions: %v, %v", md, err)
			}
		})
	}
}
