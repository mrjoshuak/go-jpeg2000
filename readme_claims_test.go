package jpeg2000

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Statements of the README that no other test holds. Each test is named in
// the comment of the bullet it is for.

// TestEveryJP2FileIsOfTheJP2Brand holds the file type box of a JP2 file to
// the one brand of ISO/IEC 15444-1 (I.5.2) whatever the file carries: every
// colorspace Encode labels, those that Part 2 defines included, both block
// coders, and the float, half and signed samples of the other encodes.
func TestEveryJP2FileIsOfTheJP2Brand(t *testing.T) {
	const want = "jp2 \x00\x00\x00\x00jp2 "
	check := func(t *testing.T, file []byte) {
		t.Helper()
		// The signature box is 12 bytes and the file type box follows it
		// (I.5.2), 8 of header and 12 of contents with one compatible brand.
		if len(file) < 32 || string(file[12:20]) != "\x00\x00\x00\x14ftyp" {
			t.Fatalf("no 20-byte file type box behind the signature: % x", file[:min(len(file), 32)])
		}
		if got := string(file[20:32]); got != want {
			t.Errorf("the file type box holds %q, want %q", got, want)
		}
	}

	rgb := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := range rgb.Pix {
		rgb.Pix[i] = 255
	}
	gray := image.NewGray(rgb.Rect)
	for name, c := range map[string]struct {
		cs        ColorSpace
		m         image.Image
		precision int
		enumcs    uint32
	}{
		"sRGB":     {ColorSpaceSRGB, rgb, 0, 16},
		"gray":     {ColorSpaceGray, gray, 0, 17},
		"sYCC":     {ColorSpaceSYCC, rgb, 0, 18},
		"bi-level": {ColorSpaceBilevel, gray, 1, 15},
		"YCbCr(2)": {ColorSpaceYCbCr2, rgb, 0, 3},
		"YCbCr(3)": {ColorSpaceYCbCr3, rgb, 0, 4},
		"CMY":      {ColorSpaceCMY, rgb, 0, 11},
		"CMYK":     {ColorSpaceCMYK, image.NewCMYK(rgb.Rect), 0, 12},
		"e-sRGB":   {ColorSpaceESRGB, rgb, 10, 20},
		"YPbPr60":  {ColorSpaceYPbPr60, rgb, 0, 22},
		"YPbPr50":  {ColorSpaceYPbPr50, rgb, 0, 23},
		"e-sYCC":   {ColorSpaceEYCC, rgb, 0, 24},
	} {
		for _, ht := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/ht=%v", name, ht), func(t *testing.T) {
				var buf bytes.Buffer
				o := &Options{Format: FormatJP2, Lossless: true, HighThroughput: ht, ColorSpace: c.cs, Precision: c.precision}
				if err := Encode(&buf, c.m, o); err != nil {
					t.Fatal(err)
				}
				if got, ok := colrEnumeration(buf.Bytes()); !ok || got != c.enumcs {
					t.Fatalf("the file is labelled %d (%v), want %d", got, ok, c.enumcs)
				}
				check(t, buf.Bytes())
			})
		}
	}

	o := DefaultOptions()
	o.Format = FormatJP2
	for name, encode := range map[string]func(*bytes.Buffer) error{
		"EncodeFloat": func(w *bytes.Buffer) error {
			return EncodeFloat(w, &FloatImage{Width: 8, Height: 8, Components: [][]float32{make([]float32, 64)}, BitDepth: 32, Signed: true}, o)
		},
		"EncodeHalf": func(w *bytes.Buffer) error {
			return EncodeHalf(w, &HalfImage{Width: 8, Height: 8, Components: [][]uint16{make([]uint16, 64)}}, o)
		},
		"EncodeInt16": func(w *bytes.Buffer) error {
			return EncodeInt16(w, &Int16Image{Width: 8, Height: 8, Components: [][]int16{make([]int16, 64)}}, o)
		},
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := encode(&buf); err != nil {
				t.Fatal(err)
			}
			check(t, buf.Bytes())
		})
	}
}

// openJPEGColorSpaces is OPJ_COLOR_SPACE as openjpeg.h 2.5.4 declares it.
const openJPEGColorSpaces = `
    OPJ_CLRSPC_UNKNOWN = -1,    /**< not supported by the library */
    OPJ_CLRSPC_UNSPECIFIED = 0, /**< not specified in the codestream */
    OPJ_CLRSPC_SRGB = 1,        /**< sRGB */
    OPJ_CLRSPC_GRAY = 2,        /**< grayscale */
    OPJ_CLRSPC_SYCC = 3,        /**< YUV */
    OPJ_CLRSPC_EYCC = 4,        /**< e-YCC */
    OPJ_CLRSPC_CMYK = 5         /**< CMYK */
`

// TestColorSpacesAreOpenJPEGsEnumeration holds the constants to OpenJPEG's
// own declaration, quoted above, and the quotation to the header of the
// OpenJPEG installed, where there is one.
func TestColorSpacesAreOpenJPEGsEnumeration(t *testing.T) {
	declared := func(text string) map[string]int {
		out := map[string]int{}
		for _, m := range regexp.MustCompile(`\bOPJ_CLRSPC_(\w+)\s*=\s*(-?\d+)`).FindAllStringSubmatch(text, -1) {
			out[m[1]], _ = strconv.Atoi(m[2])
		}
		return out
	}
	quoted := declared(openJPEGColorSpaces)
	ours := map[string]int{
		"UNKNOWN":     int(ColorSpaceUnknown),
		"UNSPECIFIED": int(ColorSpaceUnspecified),
		"SRGB":        int(ColorSpaceSRGB),
		"GRAY":        int(ColorSpaceGray),
		"SYCC":        int(ColorSpaceSYCC),
		"EYCC":        int(ColorSpaceEYCC),
		"CMYK":        int(ColorSpaceCMYK),
	}
	if fmt.Sprint(ours) != fmt.Sprint(quoted) {
		t.Errorf("the constants are %v, OpenJPEG's are %v", ours, quoted)
	}

	dir, err := exec.Command("pkg-config", "--variable=includedir", "libopenjp2").Output()
	if err != nil {
		t.Log("no OpenJPEG header here: the constants are held to the quotation only")
		return
	}
	path := filepath.Join(strings.TrimSpace(string(dir)), "openjpeg.h")
	header, err := os.ReadFile(path)
	if err != nil {
		t.Logf("%v: the constants are held to the quotation only", err)
		return
	}
	if got := declared(string(header)); fmt.Sprint(got) != fmt.Sprint(quoted) {
		t.Errorf("%s declares %v; the quotation in this test is %v", path, got, quoted)
	}
}

// TestNoDecodeReturnsTheYCbCrAnImageHeld encodes an image.YCbCr, whole and
// subsampled, and an image.NYCbCrA, and asks every decode for the file. What
// each returns is the RGB that color.YCbCrToRGB gives, or a refusal, and never
// the Y, Cb and Cr that went in.
func TestNoDecodeReturnsTheYCbCrAnImageHeld(t *testing.T) {
	rect := image.Rect(0, 0, 16, 12)
	fill := func(m *image.YCbCr) *image.YCbCr {
		for i := range m.Y {
			m.Y[i] = uint8(60 + i*5%120)
		}
		for i := range m.Cb {
			m.Cb[i], m.Cr[i] = uint8(90+i*3%30), uint8(150+i*7%30)
		}
		return m
	}
	nycbcra := image.NewNYCbCrA(rect, image.YCbCrSubsampleRatio444)
	fill(&nycbcra.YCbCr)
	for i := range nycbcra.A {
		nycbcra.A[i] = 255
	}
	for name, c := range map[string]struct {
		m   image.Image
		ycc *image.YCbCr
	}{
		"YCbCr 4:4:4": {fill(image.NewYCbCr(rect, image.YCbCrSubsampleRatio444)), nil},
		"YCbCr 4:2:0": {fill(image.NewYCbCr(rect, image.YCbCrSubsampleRatio420)), nil},
		"NYCbCrA":     {nycbcra, &nycbcra.YCbCr},
	} {
		ycc := c.ycc
		if ycc == nil {
			ycc = c.m.(*image.YCbCr)
		}
		// sample compares the first three components at a pixel.
		sample := func(t *testing.T, x, y int, got [3]uint8) {
			t.Helper()
			v := ycc.YCbCrAt(x, y)
			r, g, b := color.YCbCrToRGB(v.Y, v.Cb, v.Cr)
			if want := [3]uint8{r, g, b}; got != want {
				t.Fatalf("(%d,%d) is %v, want the RGB %v of Y, Cb and Cr %v", x, y, got, want, v)
			}
			if got == [3]uint8{v.Y, v.Cb, v.Cr} {
				t.Fatalf("(%d,%d): the RGB is the Y, Cb and Cr, so this pixel tells nothing", x, y)
			}
		}
		planar := func(t *testing.T, f *FloatImage, err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
			for i := range f.Components[0] {
				sample(t, i%f.Width, i/f.Width, [3]uint8{uint8(f.Components[0][i]), uint8(f.Components[1][i]), uint8(f.Components[2][i])})
			}
		}
		pixels := func(t *testing.T, m image.Image, err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
			for y := 0; y < rect.Dy(); y++ {
				for x := 0; x < rect.Dx(); x++ {
					p := color.NRGBAModel.Convert(m.At(x, y)).(color.NRGBA)
					sample(t, x, y, [3]uint8{p.R, p.G, p.B})
				}
			}
			switch m.(type) {
			case *image.YCbCr, *image.NYCbCrA:
				t.Errorf("returned %T", m)
			}
		}
		for _, format := range []Format{FormatJP2, FormatJ2K} {
			var buf bytes.Buffer
			if err := Encode(&buf, c.m, &Options{Format: format, Lossless: true}); err != nil {
				t.Fatal(err)
			}
			file := buf.Bytes()
			entries := map[string]func(t *testing.T){
				"Decode": func(t *testing.T) {
					m, err := Decode(bytes.NewReader(file))
					pixels(t, m, err)
				},
				"image.Decode": func(t *testing.T) {
					m, _, err := image.Decode(bytes.NewReader(file))
					pixels(t, m, err)
				},
				"DecodeConfig MatchOpenJPEG": func(t *testing.T) {
					m, err := DecodeConfig(bytes.NewReader(file), &Config{MatchOpenJPEG: true})
					pixels(t, m, err)
				},
				"DecodeFloat": func(t *testing.T) {
					f, err := DecodeFloat(bytes.NewReader(file))
					planar(t, f, err)
				},
				"DecodeInt16": func(t *testing.T) {
					if _, err := DecodeInt16(bytes.NewReader(file)); err == nil {
						t.Error("returned samples of an unsigned file")
					}
				},
				"DecodeHalf": func(t *testing.T) {
					if _, err := DecodeHalf(bytes.NewReader(file)); err == nil {
						t.Error("returned samples of an integer file")
					}
				},
			}
			if format == FormatJ2K { // the progressive decoder reads a codestream
				entries["ProgressiveDecoder"] = func(t *testing.T) {
					pd, err := NewProgressiveDecoderFromCodestream(file)
					if err != nil {
						t.Fatal(err)
					}
					packets, err := ExtractPackets(file)
					if err != nil {
						t.Fatal(err)
					}
					for _, p := range packets {
						if err := pd.FeedPacket(p); err != nil {
							t.Fatal(err)
						}
					}
					f, err := pd.Reconstruct()
					planar(t, f, err)
				}
			}
			for entry, run := range entries {
				t.Run(fmt.Sprintf("%s/%v/%s", name, format, entry), run)
			}
		}
	}
}
