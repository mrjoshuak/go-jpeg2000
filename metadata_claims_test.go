package jpeg2000

import (
	"bytes"
	"image"
	"image/color"
	"reflect"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// What the comments of Metadata, Format, Profile and FloatImage say of a file
// (record 225). Each sentence that no other test holds has its assertion here.

// TestMetadataFormatIsBoxesOrNone holds Metadata.Format: FormatJP2 for a file of
// boxes whatever its brand, FormatJPX never.
func TestMetadataFormatIsBoxesOrNone(t *testing.T) {
	cs := oracleFile(t, extGray)
	files := map[string]Format{string(cs): FormatJ2K}
	for _, brand := range []string{"jp2 ", "jpx ", "jph "} {
		files[string(colorFile(t, brand, cs, enumColr(17)))] = FormatJP2
	}
	if len(files) != 4 {
		t.Fatalf("%d files", len(files))
	}
	for data, want := range files {
		m, err := DecodeMetadata(bytes.NewReader([]byte(data)))
		if err != nil || m.Format != want {
			t.Errorf("a file that starts % x: %+v, %v, want %v", data[:24], m, err, want)
		}
	}
}

// TestMetadataOfAPaletteIsItsIndex holds NumComponents, BitsPerComponent and
// Signed to the codestream's components, which of a file with a palette are its
// index, and image.DecodeConfig to the color Decode returns.
func TestMetadataOfAPaletteIsItsIndex(t *testing.T) {
	pclr := readOracle(t, "pclr.jp2")
	deep := editJP2(t, pclr, replacedBox("pclr", pclrBody(256, []byte{15, 15, 15}, func(e, c int) uint64 { return uint64(e*257 - e*c) })))
	for _, c := range []struct {
		name  string
		file  []byte
		model color.Model
	}{{"8-bit columns", pclr, color.RGBAModel}, {"16-bit columns", deep, color.RGBA64Model}} {
		m, err := DecodeMetadata(bytes.NewReader(c.file))
		if err != nil {
			t.Fatal(err)
		}
		if m.NumComponents != 1 || !reflect.DeepEqual(m.BitsPerComponent, []int{8}) || !reflect.DeepEqual(m.Signed, []bool{false}) {
			t.Errorf("%s: %d components of %v bits, signed %v; want the index", c.name, m.NumComponents, m.BitsPerComponent, m.Signed)
		}
		img, err := Decode(bytes.NewReader(c.file))
		if err != nil {
			t.Fatal(err)
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(c.file))
		if err != nil || cfg.ColorModel != c.model || img.ColorModel() != c.model {
			t.Errorf("%s: Decode returns a %T; image.DecodeConfig: %v", c.name, img, err)
		}
	}
}

// TestMetadataProfileIsRsizAsItIs holds Metadata.Profile to the sixteen bits of
// Rsiz: the capability bits, and the level of a broadcast or an IMF profile.
func TestMetadataProfileIsRsizAsItIs(t *testing.T) {
	gray := oracleFile(t, extGray)
	for _, c := range []struct {
		name string
		file []byte
		want Profile
	}{
		{"no profile", gray, ProfileNone},
		{"OpenJPH's HT file", oracleFile(t, extHT), 0x4000},
		{"OpenJPH's file of 16-bit floats", oracleFile(t, "float24x16-depth16.j2c"), 0xC200},
		{"broadcast, single tile, level 3", withRsiz(0x0103)(t, gray), ProfileBroadcastSingle | 3},
		{"IMF 2K, levels 1 and 2", withRsiz(0x0412)(t, gray), ProfileIMF2K | 0x12},
	} {
		m, err := DecodeMetadata(bytes.NewReader(c.file))
		if err != nil || m.Profile != c.want {
			t.Errorf("%s: %+v, %v, want Profile 0x%04X", c.name, m, err, uint16(c.want))
		}
	}
}

// TestFloatImageSaysWhatItsSamplesAre holds FloatImage.BitDepth and Signed: 32
// and true of floating-point samples whatever their width in the file, and the
// first component's of integers, which is all the progressive decoder returns.
func TestFloatImageSaysWhatItsSamplesAre(t *testing.T) {
	// Component 1 of an image of 5-bit samples called signed and of 6 bits.
	unlike := patched(codestream.SIZ, 36+3, 0x80|5)(t, oracleFile(t, extRGB))
	for _, c := range []struct {
		name    string
		file    []byte
		inFile  []int
		depth   int
		signed  bool
		integer int // the progressive decoder's depth, 0 where it refuses
	}{
		{"16-bit floats", oracleFile(t, "float24x16-depth16.j2c"), []int{16}, 32, true, 16},
		{"32-bit floats", oracleFile(t, "float24x16.j2c"), []int{32}, 32, true, 0},
		{"signed integers", readFixture(t, "int16", "opj_s12.j2k"), []int{12}, 12, true, 12},
		{"unlike components", unlike, []int{5, 6, 5}, 5, false, 5},
	} {
		m, err := DecodeMetadata(bytes.NewReader(c.file))
		if err != nil || !reflect.DeepEqual(m.BitsPerComponent, c.inFile) {
			t.Fatalf("%s: %+v, %v, want %v bits", c.name, m, err, c.inFile)
		}
		f, err := DecodeFloat(bytes.NewReader(c.file))
		if err != nil {
			t.Fatal(err)
		}
		if f.BitDepth != c.depth || f.Signed != c.signed {
			t.Errorf("%s: DecodeFloat says %d bits, signed %v; want %d, %v", c.name, f.BitDepth, f.Signed, c.depth, c.signed)
		}
		if c.integer == 0 {
			continue
		}
		pd, err := NewProgressiveDecoderFromCodestream(c.file)
		if err != nil {
			t.Fatal(err)
		}
		if f, err = pd.Reconstruct(); err != nil || f.BitDepth != c.integer || f.Signed != c.signed {
			t.Errorf("%s: Reconstruct: %+v, %v; want %d bits, signed %v", c.name, f, err, c.integer, c.signed)
		}
	}
}
