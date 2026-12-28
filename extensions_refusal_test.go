package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// The files here were written by OpenJPEG 2.5.4 and OpenJPH 0.33.0, whole or
// with the marker segments and fields added that another part of the standard
// puts in them. Clause and table numbers are those of ITU-T T.801 (06/2021),
// which is Part 2, unless the case names another text.

func oracleFile(t testing.TB, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "oracle", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// extEdit makes one file of another.
type extEdit func(t *testing.T, cs []byte) []byte

func csEdits(list ...extEdit) extEdit {
	return func(t *testing.T, cs []byte) []byte {
		for _, e := range list {
			cs = e(t, cs)
		}
		return cs
	}
}

// patched overwrites bytes of a main header segment, from offset at of what
// follows its length.
func patched(marker codestream.Marker, at int, b ...byte) extEdit {
	return func(t *testing.T, cs []byte) []byte {
		pos, _ := mainSegment(t, cs, marker)
		out := append([]byte(nil), cs...)
		copy(out[pos+4+at:], b)
		return out
	}
}

func withRsiz(v uint16) extEdit { return patched(codestream.SIZ, 0, byte(v>>8), byte(v)) }

func addMain(marker codestream.Marker, body ...byte) extEdit {
	return func(t *testing.T, cs []byte) []byte { return inMainHeader(t, cs, segment(marker, body...)) }
}

func addTile(marker codestream.Marker, body ...byte) extEdit {
	return func(t *testing.T, cs []byte) []byte { return inTilePartHeader(t, cs, 0, segment(marker, body...)) }
}

// afterSIZ puts a segment where CAP belongs.
func afterSIZ(marker codestream.Marker, body ...byte) extEdit {
	return func(t *testing.T, cs []byte) []byte {
		pos, n := mainSegment(t, cs, codestream.SIZ)
		return splice(cs, pos+n, 0, segment(marker, body...))
	}
}

// longerCOD adds bytes to the end of the main COD.
func longerCOD(b ...byte) extEdit {
	return func(t *testing.T, cs []byte) []byte {
		pos, n := mainSegment(t, cs, codestream.COD)
		body := append(append([]byte(nil), cs[pos+4:pos+n]...), b...)
		return splice(cs, pos, n, segment(codestream.COD, body...))
	}
}

// tileCOD repeats the main COD in the first tile-part header with one byte of
// it changed.
func tileCOD(at int, v byte) extEdit {
	return func(t *testing.T, cs []byte) []byte {
		pos, n := mainSegment(t, cs, codestream.COD)
		body := append([]byte(nil), cs[pos+4:pos+n]...)
		body[at] = v
		return inTilePartHeader(t, cs, 0, segment(codestream.COD, body...))
	}
}

const (
	extGray = "blocks16.j2k"
	extRGB  = "depth5-rgb.j2k"
	extHT   = "blocks16-ht.j2c"
)

type extCase struct {
	name, base string
	edit       extEdit
	want       string // what the error has to say
	tile       bool   // only a tile-part header shows it
	// metadata: DecodeMetadata and image.DecodeConfig refuse the file too,
	// because the header does not describe the image or cannot be read
	// without the feature.
	metadata bool
}

var part2Cases = []extCase{
	// A.3.1: 100 in place of the level shift of 128.
	{"DCO", extGray, csEdits(withRsiz(0x8001), addMain(codestream.DCO, 1, 0, 100)), "a variable DC offset (DCO, ISO/IEC 15444-2)", false, false},
	{"DCO not declared by Rsiz", extGray, addMain(codestream.DCO, 1, 0, 100), "a variable DC offset (DCO", false, false},
	{"DCO in a tile-part header", extGray, addTile(codestream.DCO, 1, 0, 100), "a variable DC offset (DCO, ISO/IEC 15444-2), in tile 0, is", true, false},
	{"VMS", extGray, csEdits(withRsiz(0x8008), addMain(codestream.VMS, 0xFF, 0xFF, 1, 6, 9, 90, 26)), "visual masking (VMS", false, false},
	{"DFS", extGray, csEdits(withRsiz(0x8020), patched(codestream.COD, 5, 0x81), addMain(codestream.DFS, 0, 1, 3, 0xB4)), "an arbitrary decomposition style", false, true},
	{"ADS", extGray, csEdits(withRsiz(0x8020), tileCOD(5, 0x81), addTile(codestream.ADS, 1, 3, 0x54, 0)), "an arbitrary decomposition style", false, false},
	{"a decomposition of another style in a tile's COD", extGray, tileCOD(5, 0x81), "an arbitrary decomposition style (SPcod decomposition 0x81, ISO/IEC 15444-2), in tile 0, is", true, false},
	// A.3.5: kernel 2, the irreversible 5/3 of Kakadu's low latency file.
	{"ATK", extHT, csEdits(withRsiz(0xC040), patched(codestream.COD, 9, 2), addMain(codestream.ATK, 0x4a, 0x02, 0x3f, 0x80, 0, 0, 2, 1, 0x3e, 0x80, 0, 0, 1, 0xbf, 0, 0, 0)), "an arbitrary wavelet kernel (ATK", false, false},
	{"a kernel by its number alone", extGray, patched(codestream.COD, 9, 2), "an arbitrary wavelet kernel (SPcod transform 2", false, false},
	{"a kernel in a COC", extRGB, func(t *testing.T, cs []byte) []byte {
		sp := codSPcod(t, cs)
		sp[4] = 2
		return inMainHeader(t, cs, cocFor(1, 0, sp...))
	}, "an arbitrary wavelet kernel (SPcoc transform 2, ISO/IEC 15444-2), in the COC of component 1, is", false, false},
	{"a kernel in a tile's COD", extGray, tileCOD(9, 2), "an arbitrary wavelet kernel (SPcod transform 2, ISO/IEC 15444-2), in tile 0, is", true, false},
	// A.2.3, Table A.8. The array is the whole file of OpenJPEG's own.
	{"OpenJPEG's array-based transform", "mct-array.j2k", csEdits(), "a multiple component transform (", false, true},
	{"an array by SGcod alone", extRGB, patched(codestream.COD, 4, 2), "a multiple component transform, array-based (SGcod 2", false, true},
	{"a wavelet over the components", extRGB, csEdits(withRsiz(0x8100), patched(codestream.COD, 4, 4)), "a multiple component transform, wavelet-based (SGcod 4", false, true},
	{"the reserved component transform 3", extRGB, patched(codestream.COD, 4, 3), "a reserved component transform (SGcod 3)", false, true},
	{"the reserved component transform 5", extRGB, patched(codestream.COD, 4, 5), "a reserved component transform (SGcod 5)", false, true},
	{"a reserved component transform", extRGB, patched(codestream.COD, 4, 9), "a reserved component transform (SGcod 9)", false, true},
	{"MCC", extRGB, addMain(codestream.MCC, 0, 0), "a multiple component transform (MCC", false, true},
	{"MCO", extRGB, addMain(codestream.MCO, 1, 1), "a multiple component transform (MCO", false, true},
	{"CBD", extRGB, addMain(codestream.CBD, 0x80, 3, 7), "a multiple component transform (CBD", false, true},
	{"MCT in a tile-part header", extRGB, addTile(codestream.MCT, 0, 0), "a multiple component transform (MCT, ISO/IEC 15444-2), in tile 0, is", true, false},
	{"QPD", extGray, addTile(codestream.QPD, 0, 0), "quantization by precinct (QPD", true, false},
	{"QPC", extGray, addTile(codestream.QPC, 0, 0), "quantization by precinct (QPC", true, false},
	// A.2.3, Tables A.5, A.7 and A.11.
	{"single sample overlap", extGray, csEdits(withRsiz(0x8010), longerCOD(0x90, 0x44)), "single sample overlap (Rsiz 0x8010", false, false},
	{"a code-block partition with an offset", extGray, patched(codestream.COD, 0, 0x08), "a code-block partition with an offset (Scod 0x08", false, false},
	{"the block coder extension", extGray, csEdits(patched(codestream.COD, 0, 0x20), longerCOD(0, 1)), "a block coder extension (Scod 0x20", false, false},
	// A.2.4, Table A.12, and A.2.5, Table A.18.
	{"trellis coded quantization", extGray, csEdits(withRsiz(0x8004), patched(codestream.QCD, 0, 0x4A)), "trellis coded quantization (QCD: quantization style 10", false, true},
	{"a variable deadzone", extGray, csEdits(withRsiz(0x8002), patched(codestream.QCD, 0, 0x45)), "a variable deadzone (QCD: quantization style 5", false, true},
	{"a variable deadzone in a tile", extGray, addTile(codestream.QCD, 0x43, 0, 0, 0, 0), "a variable deadzone (QCD: quantization style 3, ISO/IEC 15444-2), in tile 0, is", true, false},
	{"a rectangular region of interest", extGray, addMain(codestream.RGN, append([]byte{0, 0, 1, 4}, make([]byte, 16)...)...), "a region of interest of arbitrary shape (RGN", false, true},
	{"an elliptical one in a tile", extGray, addTile(codestream.RGN, append([]byte{0, 0, 2, 4}, make([]byte, 16)...)...), "a region of interest of arbitrary shape (RGN, ISO/IEC 15444-2), in tile 0, is", true, false},
	// A.2.1, Table A.2: a capability "required to decode", and nothing else.
	{"Rsiz, a DC offset", extGray, withRsiz(0x8001), "a variable DC offset (Rsiz 0x8001", false, false},
	{"Rsiz, a symmetric kernel", extGray, withRsiz(0x8080), "a whole-sample symmetric wavelet kernel (Rsiz 0x8080", false, false},
	{"Rsiz, components", extGray, withRsiz(0x8100), "a multiple component transform (Rsiz 0x8100", false, true},
	{"Rsiz, by precinct", extGray, withRsiz(0x8800), "quantization by precinct (Rsiz 0x8800", false, false},
	// Part 10 (T.809) A.2.1: eight slices.
	{"a volume", extGray, afterSIZ(codestream.NSI, 3, 0, 0, 0, 8, 0, 0, 0, 0, 0, 0, 0, 8, 0, 0, 0, 0, 1), "a volume (NSI, ISO/IEC 15444-10)", false, true},
	{"OpenJPEG 2.3.1's volume", "volume.jp3d", csEdits(), "a volume (NSI", false, true},
	{"a capability of another part", extGray, csEdits(withRsiz(0x4000), afterSIZ(codestream.CAP, 0, 0, 0x80, 0, 0, 0)), "a capability of ISO/IEC 15444-17 (Pcap 0x00008000)", false, false},
}

// protectionCases are Parts 8 (T.807 5.5) and 11 (T.810 A.6).
var protectionCases = []extCase{
	{"SEC", extGray, afterSIZ(codestream.SEC, 0, 0x80, 0, 0, 0, 0, 0), "JPSEC protection (SEC, ISO/IEC 15444-8)", false, false},
	{"SEC in an HT file", extHT, addMain(codestream.SEC, 0, 0, 0, 0), "JPSEC protection (SEC", false, false},
	// Pepc 0x80 and technique 2, the arithmetic coder of T.810 Annex H,
	// behind a technique 0, which is EPB with a code of its own.
	{"another arithmetic coder", extGray, addMain(codestream.EPC, 0, 0, 0, 0, 0, 0, 0xC0, 0, 0, 0, 1, 9, 0, 2, 0, 2, 0x22, 0), "error protection technique 2 (EPC, ISO/IEC 15444-11)", false, false},
	{"errors left in the data", extGray, addTile(codestream.RED, 0x41), "data with errors left in it (RED, ISO/IEC 15444-11), in tile 0, is", true, false},
}

func checkRefusal(t *testing.T, how string, err error, want string) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: no error, want one saying %q", how, want)
		return
	}
	if !errors.Is(err, ErrUnsupportedFeature) {
		t.Errorf("%s: %v does not wrap ErrUnsupportedFeature", how, err)
	}
	if !strings.Contains(err.Error(), want) {
		t.Errorf("%s: %v, want it to say %q", how, err, want)
	}
}

func testExtCases(t *testing.T, cases []extCase) {
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cs := c.edit(t, oracleFile(t, c.base))
			for _, e := range append(append([]entryPoint(nil), sampleEntryPoints...), layoutEntryPoints...) {
				checkRefusal(t, e.name, e.run(cs), c.want)
			}
			if !c.tile {
				_, err := DecodeInt16(bytes.NewReader(cs))
				checkRefusal(t, "DecodeInt16", err, c.want)
				_, err = DecodeHalf(bytes.NewReader(cs))
				checkRefusal(t, "DecodeHalf", err, c.want)
				checkRefusal(t, "NewProgressiveDecoder", mainHeaderOnly(cs), c.want)
			}
			_, err := DecodeConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant, Report: &Report{}})
			checkRefusal(t, "a tolerant decode", err, c.want)

			_, merr := DecodeMetadata(bytes.NewReader(cs))
			_, _, cerr := image.DecodeConfig(bytes.NewReader(cs))
			if c.metadata {
				checkRefusal(t, "DecodeMetadata", merr, c.want)
				checkRefusal(t, "image.DecodeConfig", cerr, c.want)
				return
			}
			if merr != nil || cerr != nil {
				t.Errorf("the header describes the image: DecodeMetadata %v, image.DecodeConfig %v", merr, cerr)
			}
		})
	}
}

// TestPart2CodestreamsAreRefusedByName holds defect 140. Every one of these
// decoded to an image, or was refused for something it does not have.
func TestPart2CodestreamsAreRefusedByName(t *testing.T) { testExtCases(t, part2Cases) }

// TestProtectedCodestreamsAreRefusedByName holds defect 145.
func TestProtectedCodestreamsAreRefusedByName(t *testing.T) { testExtCases(t, protectionCases) }

// TestSegmentsThatChangeNothingArePassedOver puts in each file what a decoder
// may step over, and requires the samples of the file without it.
func TestSegmentsThatChangeNothingArePassedOver(t *testing.T) {
	const rlt, epb, esd, cpf, prf = codestream.Marker(0xFF94), codestream.Marker(0xFF66),
		codestream.Marker(0xFF67), codestream.Marker(0xFF59), codestream.Marker(0xFF56)
	for _, c := range []struct {
		name, base string
		edit       extEdit
	}{
		{"nothing", extGray, csEdits()},
		{"Rsiz, Part 2 with no capability", extGray, withRsiz(0x8000)},
		{"Rsiz, capabilities that are useful and not required", extGray, withRsiz(0x820C)},
		{"RLT", extGray, addTile(rlt, 0x80, 0, 0, 0, 0, 9)},
		{"EPB in both headers", extGray, csEdits(addMain(epb, make([]byte, 105)...), addTile(epb, make([]byte, 64)...))},
		{"ESD", extGray, addMain(esd, 0, 0, 0)},
		{"EPC with no technique but EPB", extGray, addMain(codestream.EPC, 0, 0, 0, 0, 0, 0, 0xC0, 0, 0, 0, 1, 9)},
		{"RED of an error-free codestream", extGray, addMain(codestream.RED, 0x40)},
		{"PRF", extGray, afterSIZ(prf, 0, 1)},
		{"CPF", extHT, addMain(cpf, 0, 5)},
		{"an HT file that declares nothing but HT", extHT, csEdits()},
		{"an HT file of a release before v1.4.0", extHT, patched(codestream.CAP, 0, 0, 0, 0x80, 0)},
	} {
		t.Run(c.name, func(t *testing.T) {
			base := oracleFile(t, c.base)
			want, err := DecodeFloat(bytes.NewReader(base))
			if err != nil {
				t.Fatal(err)
			}
			cs := c.edit(t, base)
			got, err := DecodeFloat(bytes.NewReader(cs))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Components, want.Components) {
				t.Error("the samples differ from those of the file without it")
			}
			for _, e := range append(append([]entryPoint(nil), sampleEntryPoints...), layoutEntryPoints...) {
				if err := e.run(cs); err != nil {
					t.Errorf("%s: %v", e.name, err)
				}
			}
		})
	}
}

// TestExtensionsAreRecordedOncePerMarker repeats marker segments past any
// count a list of them could be allowed to grow with.
func TestExtensionsAreRecordedOncePerMarker(t *testing.T) {
	cs := oracleFile(t, extGray)
	sot, _ := mainSegment(t, cs, codestream.SOT)
	many := bytes.Repeat(append(segment(codestream.DCO), segment(codestream.RED, 1)...), 1<<18)
	underHeapGuard("half a million extension segments", 64<<20, func() {
		h, err := codestream.NewParser(bytes.NewReader(splice(cs, sot, 0, many))).ReadHeader()
		if err != nil {
			t.Error(err)
			return
		}
		if len(h.Extensions) != 2 {
			t.Errorf("%d extensions recorded, want 2", len(h.Extensions))
		}
	})
}

// deepened makes the k-times doubled image of a lossless 8-bit OpenJPEG file
// with no decomposition: M_b and the precision are both raised by k, so each
// coefficient stands k bit-planes higher and nothing coded changes. At 8+k
// bits up to 30, opj_decompress 2.5.4 returns the same.
func deepened(t *testing.T, cs []byte, mb, precision int, signed bool) []byte {
	t.Helper()
	ssiz := byte(precision - 1)
	if signed {
		ssiz |= 0x80
	}
	guard := max(2, mb+1-31)
	return csEdits(patched(codestream.SIZ, 36, ssiz),
		patched(codestream.QCD, 0, byte(guard<<5), byte((mb+1-guard)<<3)))(t, cs)
}

// TestSamplesTooDeepAreRefused holds defect 141. Decode is exact to 31 bits
// and refuses more by name; 32 and up came back wrong, 234 of 1,024 samples
// at 33 bits, with no error.
func TestSamplesTooDeepAreRefused(t *testing.T) {
	base := oracleFile(t, "gray8-n1.j2k")
	src, err := DecodeFloat(bytes.NewReader(base))
	if err != nil {
		t.Fatal(err)
	}
	mb := parseHeader(t, base).MaxBandMb()
	for prec := 9; prec <= codestream.MaxPrecision; prec++ {
		k := prec - 8
		cs := deepened(t, base, mb+k, prec, false)
		img, err := Decode(bytes.NewReader(cs))
		_, _, cerr := image.DecodeConfig(bytes.NewReader(cs))
		if prec > 31 {
			checkRefusal(t, "Decode", err, "integer samples deeper than 31 bits")
			checkRefusal(t, "image.DecodeConfig", cerr, "integer samples deeper than 31 bits")
			continue
		}
		if err != nil || cerr != nil {
			t.Fatalf("%d bits: %v, %v", prec, err, cerr)
		}
		pix := img.(*image.Gray16).Pix
		for i, v := range src.Components[0] {
			// What lies below the last coding pass is not known, and each
			// coefficient but zero is put in the middle of it (T.800
			// E.1.1.2, r = 1/2).
			c := (int64(v) - 128) << k
			if c > 0 {
				c += 1 << (k - 1)
			} else if c < 0 {
				c -= 1 << (k - 1)
			}
			top := int64(1)<<prec - 1
			want := min(max(c+128<<k, 0), top) * 65535 / top
			if got := int64(binary.BigEndian.Uint16(pix[2*i:])); got != want {
				t.Fatalf("%d bits: sample %d is %d, want %d", prec, i, got, want)
			}
		}
	}
}

// TestPart1BlocksPastTheCoefficientWordAreRefused raises M_b alone, so that
// the blocks of a file whose samples every decode can hold need more than the
// 31 bit-planes of an int32 coefficient.
func TestPart1BlocksPastTheCoefficientWordAreRefused(t *testing.T) {
	const want = "a code-block of 32 magnitude bit-planes"
	base := oracleFile(t, "gray8-n1.j2k")
	mb := parseHeader(t, base).MaxBandMb()
	// The block's eight planes stand one below the band's nine.
	if mb != 9 {
		t.Fatalf("the base has M_b %d, want 9", mb)
	}
	_, err := Decode(bytes.NewReader(deepened(t, base, 33, 31, false)))
	checkRefusal(t, "Decode", err, want)
	_, err = DecodeFloat(bytes.NewReader(deepened(t, base, 33, 24, false)))
	checkRefusal(t, "DecodeFloat", err, want)
	_, err = DecodeInt16(bytes.NewReader(deepened(t, base, 33, 16, true)))
	checkRefusal(t, "DecodeInt16", err, want)
	if _, err := Decode(bytes.NewReader(deepened(t, base, 32, 31, false))); err != nil {
		t.Errorf("31 bit-planes: %v", err)
	}

	// The irreversible path, which the progressive decoder takes at any M_b.
	lossy := oracleFile(t, "gray8-n1-lossy.j2k")
	planes := parseHeader(t, lossy).MaxBandMb()
	cs := patched(codestream.QCD, 0, 0xE2, 31<<3)(t, lossy) // seven guard bits, exponent 31: M_b 37
	if planes > 11 {
		t.Fatalf("the lossy base has M_b %d", planes)
	}
	for _, e := range sampleEntryPoints {
		if strings.Contains(e.name, "reduced") {
			continue // no decomposition to reduce by
		}
		checkRefusal(t, e.name, e.run(cs), "magnitude bit-planes (the Part 1 block decoder holds 31)")
	}
}

// TestTheLowestComponentIsTheOneNamed holds a header with more than one component
// at fault to being refused in the same words each time. The components come from a
// map, and the error named whichever came first out of it.
func TestTheLowestComponentIsTheOneNamed(t *testing.T) {
	coc := func(component, levels byte) extEdit {
		return addMain(codestream.COC, component, 0, levels, 2, 2, 0, 1)
	}
	for _, c := range []struct {
		name string
		edit extEdit
		want string
	}{
		{"a decomposition of Part 2", csEdits(coc(2, 0x81), coc(1, 0x81), coc(0, 0x81)), "COC component 0 "},
		{"too many levels", csEdits(coc(2, 33), coc(1, 33), coc(0, 33)), "COC component 0:"},
		{"one of each", csEdits(coc(2, 0x81), coc(1, 33)), "COC component 1:"},
	} {
		cs := c.edit(t, oracleFile(t, extRGB))
		for i := 0; i < 20; i++ {
			for name, err := range everyReader(cs) {
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Fatalf("%s, run %d, %s: %v, want an error saying %q", c.name, i, name, err, c.want)
				}
			}
		}
	}
}
