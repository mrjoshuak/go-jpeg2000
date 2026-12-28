package jpeg2000

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"
)

// TestJP2ColourspaceEnumerationIsCorrect reads the colr box out of the bytes
// this library writes and checks the enumeration against the standard's values.
//
// ISO/IEC 15444-1 I.5.3.3: EnumCS is 16 for sRGB, 17 for greyscale, 18 for
// sYCC. That value describes the codestream to every reader except this one —
// our decoder takes the component count from the codestream's SIZ marker, so a
// swapped enumeration round-trips through this library perfectly while telling
// another implementation that a three-component image is greyscale.
//
// The JP2 boxes went unchecked by anything external for a long time while the
// codestreams inside them were verified against two oracles across the whole
// capability matrix. A container both halves of one library agree on is exactly
// what an external oracle is for, and this test is the cheap half of that: it
// reads the bytes rather than trusting a round trip.
func TestJP2ColourspaceEnumerationIsCorrect(t *testing.T) {
	const size = 16

	gray := image.NewGray(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			gray.Set(x, y, color.Gray{Y: uint8(20 + (x*13+y*3)%200)})
		}
	}
	rgb := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			rgb.Set(x, y, color.NRGBA{
				R: uint8(20 + (x*13)%200), G: uint8(20 + (y*7)%200),
				B: uint8(20 + (x*y)%200), A: 255,
			})
		}
	}

	// The values the standard assigns, written out rather than referenced, so
	// this test still means something if the constants are renamed.
	const enumSRGB = 16
	const enumGrey = 17

	for _, c := range []struct {
		name string
		img  image.Image
		want uint32
	}{
		{"greyscale", gray, enumGrey},
		{"colour", rgb, enumSRGB},
	} {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := Encode(&buf, c.img, &Options{
				HighThroughput: true, Lossless: true,
				Format: FormatJP2, NumResolutions: 2,
			}); err != nil {
				t.Fatalf("Encode: %v", err)
			}
			got, ok := colrEnumeration(buf.Bytes())
			if !ok {
				t.Fatal("no colr box found in the JP2 this library wrote")
			}
			if got != c.want {
				t.Errorf("colr box declares EnumCS %d for a %s image, want %d "+
					"(16 sRGB, 17 greyscale, ISO/IEC 15444-1 I.5.3.3); our own "+
					"decoder reads the component count from SIZ, so this is "+
					"invisible to a round trip through this library",
					got, c.name, c.want)
			}
		})
	}
}

// TestColorSpaceOptionWritesTheStandardsEnumeration checks the number the colr
// box holds for each ColorSpace that ISO/IEC 15444-1 gives a number to in a
// JP2 file, and that the file is read back as the constant that wrote it.
//
// I.5.3.3 defines three: EnumCS is 16 for sRGB, 17 for grayscale and 18 for
// sYCC. ColorSpaceSYCC used to write 1. That is YCbCr(1) of ISO/IEC 15444-2,
// a different colorspace and not one a JP2 file can name. This library reads 1
// back as ColorSpaceSYCC, so its own round trip showed nothing, while OpenJPEG
// took the file for one of unknown colorspace and returned the Y, Cb and Cr
// samples as stored, where it converts an sYCC file to RGB.
func TestColorSpaceOptionWritesTheStandardsEnumeration(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 16, 12))
	for i := range img.Pix {
		img.Pix[i] = uint8(20 + i*7%200)
	}
	gray := image.NewGray(img.Rect)
	copy(gray.Pix, img.Pix)
	for _, c := range []struct {
		name string
		cs   ColorSpace
		m    image.Image
		want uint32 // ISO/IEC 15444-1 I.5.3.3
	}{
		{"sRGB", ColorSpaceSRGB, img, 16},
		{"grayscale", ColorSpaceGray, gray, 17},
		{"sYCC", ColorSpaceSYCC, img, 18},
	} {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := Encode(&buf, c.m, &Options{Format: FormatJP2, Lossless: true, ColorSpace: c.cs}); err != nil {
				t.Fatalf("Encode: %v", err)
			}
			got, ok := colrEnumeration(buf.Bytes())
			if !ok {
				t.Fatal("no colr box with an enumerated colorspace in the JP2 file this library wrote")
			}
			if got != c.want {
				t.Errorf("the colr box holds EnumCS %d for %s; ISO/IEC 15444-1 I.5.3.3 gives it %d", got, c.name, c.want)
			}
			m, err := DecodeMetadata(bytes.NewReader(buf.Bytes()))
			if err != nil {
				t.Fatalf("DecodeMetadata: %v", err)
			}
			if m.ColorSpace != c.cs {
				t.Errorf("written as ColorSpace %d and read back as %d", c.cs, m.ColorSpace)
			}
		})
	}
}

// TestSYCCIsWrittenAndReadAsOpenJPEGWritesIt holds both directions to a JP2
// file opj_compress wrote for sYCC (testdata/README has the command).
//
// Writing: the colr box this library writes for ColorSpaceSYCC has to be the
// box in OpenJPEG's file, byte for byte: enumerated method, no precedence, no
// approximation, EnumCS 18. Reading: DecodeMetadata has to report OpenJPEG's
// file as ColorSpaceSYCC.
func TestSYCCIsWrittenAndReadAsOpenJPEGWritesIt(t *testing.T) {
	ref := readOracle(t, "sycc.jp2")
	want, ok := colrBody(ref)
	if !ok {
		t.Fatal("OpenJPEG's file has no colr box")
	}
	if enum, ok := colrEnumeration(ref); !ok || enum != 18 {
		t.Fatalf("OpenJPEG's file holds EnumCS %d (enumerated: %v); the fixture is meant to be its sYCC file, 18", enum, ok)
	}

	img := image.NewNRGBA(image.Rect(0, 0, 16, 12))
	for i := range img.Pix {
		img.Pix[i] = uint8(20 + i*7%200)
	}
	var buf bytes.Buffer
	if err := Encode(&buf, img, &Options{Format: FormatJP2, Lossless: true, ColorSpace: ColorSpaceSYCC}); err != nil {
		t.Fatalf("Encode: %v", err)
	}
	got, ok := colrBody(buf.Bytes())
	if !ok {
		t.Fatal("no colr box in the JP2 file this library wrote")
	}
	if !bytes.Equal(got, want) {
		t.Errorf("the colr box written for ColorSpaceSYCC holds % x; OpenJPEG's sYCC file holds % x", got, want)
	}

	m, err := DecodeMetadata(bytes.NewReader(ref))
	if err != nil {
		t.Fatalf("DecodeMetadata of OpenJPEG's file: %v", err)
	}
	if m.ColorSpace != ColorSpaceSYCC {
		t.Errorf("OpenJPEG's sYCC file is reported as ColorSpace %d, expected ColorSpaceSYCC (%d)", m.ColorSpace, ColorSpaceSYCC)
	}
}

// colrBody finds the first colr box of a JP2 file and returns its contents.
//
// It walks the box structure rather than searching for the four bytes "colr",
// which can occur inside a codestream by chance.
func colrBody(d []byte) ([]byte, bool) {
	var walk func(b []byte) ([]byte, bool)
	walk = func(b []byte) ([]byte, bool) {
		for len(b) >= 8 {
			size := int(binary.BigEndian.Uint32(b[0:4]))
			typ := string(b[4:8])
			if size == 0 {
				size = len(b)
			}
			if size < 8 || size > len(b) {
				return nil, false
			}
			body := b[8:size]
			switch typ {
			case "colr":
				return body, true
			case "jp2h":
				if v, ok := walk(body); ok {
					return v, true
				}
			}
			b = b[size:]
		}
		return nil, false
	}
	return walk(d)
}

// colrEnumeration returns the EnumCS of the first colr box, if its method is
// the enumerated one: Method(1) Precedence(1) Approximation(1), then EnumCS(4)
// (I.5.3.3).
func colrEnumeration(d []byte) (uint32, bool) {
	body, ok := colrBody(d)
	if !ok || len(body) < 7 || body[0] != 1 {
		return 0, false
	}
	return binary.BigEndian.Uint32(body[3:7]), true
}

// TestAnICCProfiledFileIsOfUnknownColorSpace reads files whose color
// specification box gives an ICC profile (METH 2, T.800 Table I.9) and so
// holds no EnumCS. DecodeMetadata reports ColorSpaceUnknown with the profile,
// as OpenJPEG reports OPJ_CLRSPC_UNKNOWN (jp2.c, opj_jp2_read_header), where
// it reported ColorSpaceBilevel for the absent field's zero. Decode returns
// the samples unconverted, as before: the profile is the caller's to apply.
// The derived file is OpenJPEG's cdef-order.jp2 with its colr box replaced,
// and its decode is held to OpenJPEG's decode of that file before the change.
func TestAnICCProfiledFileIsOfUnknownColorSpace(t *testing.T) {
	profile := []byte("a profile, by METH 2; nothing here reads it")
	file := editJP2(t, readOracle(t, "cdef-order.jp2"), replacedBox("colr", append([]byte{2, 0, 0}, profile...)))
	m, err := DecodeMetadata(bytes.NewReader(file))
	if err != nil {
		t.Fatalf("DecodeMetadata: %v", err)
	}
	if m.ColorSpace != ColorSpaceUnknown || !bytes.Equal(m.ICCProfile, profile) {
		t.Errorf("reported ColorSpace %d with a %d-byte profile, want ColorSpaceUnknown (%d) with %d",
			m.ColorSpace, len(m.ICCProfile), ColorSpaceUnknown, len(profile))
	}
	w, h, rgb := oraclePPM(t, "cdef-order.opj.ppm")
	requireRGB(t, decodeBytes(t, file), w, h, rgb)
}

// TestTheConformanceICCFileIsOfUnknownColorSpace reads file8.jp2 of ISO/IEC
// 15444-4, whose only color specification is a profile, and holds
// DecodeMetadata to ColorSpaceUnknown with the profile. Skipped where the
// conformance data is not fetched.
func TestTheConformanceICCFileIsOfUnknownColorSpace(t *testing.T) {
	root, err := isoConformanceRoot()
	if err != nil {
		t.Skip(err)
	}
	for _, name := range []string{"file8.jp2"} {
		data, err := os.ReadFile(filepath.Join(root, "input", "conformance", name))
		if err != nil {
			t.Fatal(err)
		}
		m, err := DecodeMetadata(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if m.ColorSpace != ColorSpaceUnknown || len(m.ICCProfile) == 0 {
			t.Errorf("%s: ColorSpace %d with a %d-byte profile, want ColorSpaceUnknown and its profile",
				name, m.ColorSpace, len(m.ICCProfile))
		}
	}
}

// TestTheFirstColorSpecificationIsUsed holds a JP2 file with two color
// specification boxes to the first, as T.800 (08/2002) I.5.3.3 says: "A
// conforming JP2 reader shall ignore all Colour Specification boxes after the
// first." OpenJPEG's cdef-order.jp2 names sRGB; with a second box naming sYCC
// after it, Decode returns the samples unconverted, which is OpenJPEG's
// decode of that file too (opj_decompress returns cdef-order.opj.ppm from
// it), where the last box used to win and convert them as sYCC. With the
// boxes the other way round the file is sYCC. A box after the first is not
// read at all, so a malformed one does not stop the decode.
func TestTheFirstColorSpecificationIsUsed(t *testing.T) {
	file := readOracle(t, "cdef-order.jp2")
	w, h, rgb := oraclePPM(t, "cdef-order.opj.ppm")
	srgbFirst := editJP2(t, file, withBox("colr", enumColr(18)))
	requireRGB(t, decodeBytes(t, srgbFirst), w, h, rgb)
	syccFirst := editJP2(t, file, func(in []jp2Child) []jp2Child {
		return append([]jp2Child{in[0], {"colr", enumColr(18)}}, in[1:]...)
	})
	for _, c := range []struct {
		name string
		file []byte
		want ColorSpace
	}{
		{"sRGB, then sYCC", srgbFirst, ColorSpaceSRGB},
		{"sYCC, then sRGB", syccFirst, ColorSpaceSYCC},
		{"sRGB, then a malformed box", editJP2(t, file, withBox("colr", []byte{1, 0})), ColorSpaceSRGB},
	} {
		m, err := DecodeMetadata(bytes.NewReader(c.file))
		if err != nil {
			t.Fatalf("%s: DecodeMetadata: %v", c.name, err)
		}
		if m.ColorSpace != c.want {
			t.Errorf("%s: ColorSpace %d, want %d", c.name, m.ColorSpace, c.want)
		}
	}
	requireRGB(t, decodeBytes(t, editJP2(t, file, withBox("colr", []byte{1, 0}))), w, h, rgb)

	// A first box that directs a type: OpenJPEG's cmyk.jp2, then a second box
	// too short for its method, or for the EnumCS its method calls for. The
	// file decodes as CMYK says, to the image.CMYK of its samples. OpenJPEG
	// decodes the second file so (cmyk.opj.ppm) and refuses the first, whose
	// box it measures before it checks whether it is the first (jp2.c,
	// opj_jp2_read_colr); the standard has every box after the first ignored.
	for _, bad := range [][]byte{{1, 0}, {1, 0, 0, 0}} {
		cmyk := editJP2(t, readOracle(t, "cmyk.jp2"), withBox("colr", bad))
		img, err := Decode(bytes.NewReader(cmyk))
		if err != nil {
			t.Fatalf("CMYK, then the malformed box % x: Decode: %v", bad, err)
		}
		m, ok := img.(*image.CMYK)
		if !ok {
			t.Fatalf("CMYK, then the malformed box % x: Decode returned %T, want *image.CMYK", bad, img)
		}
		for c := 0; c < 4; c++ {
			if got, want := m.Pix[c], fixturePlane(c)[0]; got != want {
				t.Errorf("CMYK, then the malformed box % x: channel %d of the first pixel is %d, the file stores %d",
					bad, c, got, want)
			}
		}
	}
}

// TestTheConformanceFilesUseTheirFirstColorSpecification reads file5.jp2 and
// file7.jp2 of ISO/IEC 15444-4. Each gives an ICC profile first and then a
// number, ROMM-RGB (21) and e-sRGB (20), which this package used to apply by
// converting the pixels with its own arithmetic. By the first box each is of
// a profile: DecodeMetadata reports ColorSpaceUnknown with it, and Decode
// returns the samples unconverted. The digests are of opj_decompress 2.5.4's
// decode of each file's codestream alone, the RGB samples of the PPM it
// writes, 8 and 16 bits big-endian. Skipped where the conformance data is not
// fetched.
//
// Under the race detector it is file5.jp2 alone. A decode is one goroutine, in
// which the detector has nothing to find; what that build still holds is that
// pooled buffers overwritten at their return change no sample. Both are decoded
// without it.
func TestTheConformanceFilesUseTheirFirstColorSpecification(t *testing.T) {
	root, err := isoConformanceRoot()
	if err != nil {
		t.Skip(err)
	}
	for _, c := range []struct{ name, sum string }{
		{"file5.jp2", "93fdd6ed3c35b7fdcd754935cbe9c5c9ea80bc187721106ec1497246aa08999c"},
		{"file7.jp2", "7c38221b0d16ac930a92880e02a95ee52058034859db8dc2ce11cfef9f07b94d"},
	} {
		if underRaceDetector && c.name != "file5.jp2" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, "input", "conformance", c.name))
		if err != nil {
			t.Fatal(err)
		}
		m, err := DecodeMetadata(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if m.ColorSpace != ColorSpaceUnknown || len(m.ICCProfile) == 0 {
			t.Errorf("%s: ColorSpace %d with a %d-byte profile, want ColorSpaceUnknown and the first box's profile",
				c.name, m.ColorSpace, len(m.ICCProfile))
		}
		var rgb []byte
		switch img := decodeBytes(t, data).(type) {
		case *image.RGBA:
			for i := 0; i < len(img.Pix); i += 4 {
				rgb = append(rgb, img.Pix[i:i+3]...)
			}
		case *image.RGBA64:
			for i := 0; i < len(img.Pix); i += 8 {
				rgb = append(rgb, img.Pix[i:i+6]...)
			}
		default:
			t.Fatalf("%s: Decode returned %T", c.name, img)
		}
		sum := sha256.Sum256(rgb)
		if got := hex.EncodeToString(sum[:]); got != c.sum {
			t.Errorf("%s: the RGB samples hash to %s, not to OpenJPEG's decode of the codestream", c.name, got)
		}
	}
}

// TestAColorSpecificationOfAnotherMethodIsIgnored holds a color specification
// box whose METH is not 1 or 2 to T.800 (08/2002) Table I.9: "a conforming
// JP2 reader shall ignore the entire Colour Specification box". Such a box is
// as if absent: put before the CMYK box of OpenJPEG's cmyk.jp2 the CMYK box is
// the first, and the file decodes to the image.CMYK of its samples
// (opj_decompress returns cmyk.opj.ppm from each of these files, as from
// cmyk.jp2); as the only box of cdef-order.jp2 it leaves the file with no
// colorspace and no profile, and the samples unconverted. Method 3 used to be
// read as a profile and the file reported as bi-level.
func TestAColorSpecificationOfAnotherMethodIsIgnored(t *testing.T) {
	cmyk := readOracle(t, "cmyk.jp2")
	rgbFile := readOracle(t, "cdef-order.jp2")
	w, h, rgb := oraclePPM(t, "cdef-order.opj.ppm")
	for _, meth := range []byte{0, 3, 4, 255} {
		t.Run(fmt.Sprintf("METH %d", meth), func(t *testing.T) {
			box := append([]byte{meth, 0, 0}, "a profile or fields of another part"...)
			first := editJP2(t, cmyk, func(in []jp2Child) []jp2Child {
				return append([]jp2Child{in[0], {"colr", box}}, in[1:]...)
			})
			m, err := DecodeMetadata(bytes.NewReader(first))
			if err != nil {
				t.Fatalf("DecodeMetadata: %v", err)
			}
			if m.ColorSpace != ColorSpaceCMYK || m.ICCProfile != nil {
				t.Errorf("before the CMYK box: ColorSpace %d with a %d-byte profile, want ColorSpaceCMYK and none",
					m.ColorSpace, len(m.ICCProfile))
			}
			img, ok := decodeBytes(t, first).(*image.CMYK)
			if !ok {
				t.Fatalf("before the CMYK box: Decode returned %T, want *image.CMYK", img)
			}
			for c := 0; c < 4; c++ {
				if got, want := img.Pix[c], fixturePlane(c)[0]; got != want {
					t.Errorf("before the CMYK box: channel %d of the first pixel is %d, the file stores %d", c, got, want)
				}
			}

			only := editJP2(t, rgbFile, replacedBox("colr", box))
			m, err = DecodeMetadata(bytes.NewReader(only))
			if err != nil {
				t.Fatalf("DecodeMetadata: %v", err)
			}
			if m.ColorSpace != ColorSpaceUnspecified || m.ICCProfile != nil {
				t.Errorf("as the only box: ColorSpace %d with a %d-byte profile, want ColorSpaceUnspecified and none",
					m.ColorSpace, len(m.ICCProfile))
			}
			requireRGB(t, decodeBytes(t, only), w, h, rgb)
		})
	}
}
