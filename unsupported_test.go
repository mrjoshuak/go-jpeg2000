package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// The inputs of these tests are codestreams this library writes, edited by
// hand to carry one feature each. No encoder available here writes most of
// them, and hand-editing is exact about what the input holds: one marker
// segment, laid out as Annex A of ISO/IEC 15444-1 lays it out, in a stream
// that is otherwise known to decode. The three features opj_compress does
// write, and that decode differently from how they refuse, are checked against
// its own files as well; see testdata/README.

// ---- building inputs -------------------------------------------------------

func refusalGray(w, h int) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, w, h))
	state := uint32(88172645)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			state ^= state << 13
			state ^= state >> 17
			state ^= state << 5
			img.SetGray(x, y, color.Gray{Y: uint8((x*5+y*3)%180 + int(state%40))})
		}
	}
	return img
}

func refusalRGBA(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	state := uint32(2463534242)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			state ^= state << 13
			state ^= state >> 17
			state ^= state << 5
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(x*4 + int(state%7)), G: uint8(y*5 + int(state>>8%7)),
				B: uint8((x + y) * 2), A: uint8(200 + (x*y)%50),
			})
		}
	}
	return img
}

// refusalEncode writes a raw codestream with this library's encoder.
func refusalEncode(t *testing.T, img image.Image, o Options) []byte {
	t.Helper()
	o.Format = FormatJ2K
	if o.NumResolutions == 0 {
		o.NumResolutions = 3
	}
	if o.Quality == 0 {
		o.Quality = 80
	}
	var buf bytes.Buffer
	if err := Encode(&buf, img, &o); err != nil {
		t.Fatalf("Encode: %v", err)
	}
	return buf.Bytes()
}

// The base streams the cases below edit.
func grayLossless(t *testing.T) []byte {
	return refusalEncode(t, refusalGray(48, 40), Options{Lossless: true})
}
func grayLossy(t *testing.T) []byte {
	return refusalEncode(t, refusalGray(48, 40), Options{})
}
func grayHT(t *testing.T) []byte {
	return refusalEncode(t, refusalGray(48, 40), Options{Lossless: true, HighThroughput: true})
}
func rgbaLossless(t *testing.T) []byte {
	return refusalEncode(t, refusalRGBA(40, 32), Options{Lossless: true})
}

// segment assembles a marker segment: the marker, a length that counts itself
// and the body, and the body (A.1).
func segment(marker codestream.Marker, body ...byte) []byte {
	seg := make([]byte, 4, 4+len(body))
	binary.BigEndian.PutUint16(seg, uint16(marker))
	binary.BigEndian.PutUint16(seg[2:], uint16(2+len(body)))
	return append(seg, body...)
}

// markerHasLength reports whether a segment length follows a marker: all but
// the four delimiters and the reserved markers (ISO/IEC 15444-1 A.1).
func markerHasLength(m codestream.Marker) bool {
	switch m {
	case codestream.SOC, codestream.SOD, codestream.EOC, codestream.EPH:
		return false
	}
	return !m.IsReserved()
}

// mainSegment returns the offset of the first marker segment with the given
// marker in the main header and its length including the marker, walking the
// header segment by segment.
func mainSegment(t *testing.T, cs []byte, marker codestream.Marker) (pos, n int) {
	t.Helper()
	for p := 2; p+4 <= len(cs); {
		m := codestream.Marker(binary.BigEndian.Uint16(cs[p:]))
		size := 2
		if markerHasLength(m) && m != codestream.SOT {
			size += int(binary.BigEndian.Uint16(cs[p+2:]))
		}
		if m == marker {
			if m == codestream.SOT {
				size = 12
			}
			return p, size
		}
		if m == codestream.SOT {
			break
		}
		p += size
	}
	t.Fatalf("no %s marker segment in the main header", marker)
	return 0, 0
}

// splice returns cs with ins put in at pos in place of the n bytes there.
func splice(cs []byte, pos, n int, ins []byte) []byte {
	out := make([]byte, 0, len(cs)+len(ins)-n)
	out = append(out, cs[:pos]...)
	out = append(out, ins...)
	return append(out, cs[pos+n:]...)
}

// firstSOT returns the offset of the first SOT marker, found from the lengths of
// the segments before it and nothing they hold, or 0 where that finds none.
func firstSOT(cs []byte) int {
	for p := 2; p+4 <= len(cs) && cs[p] == 0xFF; p += 2 {
		m := codestream.Marker(binary.BigEndian.Uint16(cs[p:]))
		if m == codestream.SOT {
			return p
		}
		if markerHasLength(m) {
			p += int(binary.BigEndian.Uint16(cs[p+2:]))
		}
	}
	return 0
}

// inMainHeader puts a marker segment at the end of the main header, in front
// of the first SOT.
func inMainHeader(t *testing.T, cs, seg []byte) []byte {
	t.Helper()
	sot, _ := mainSegment(t, cs, codestream.SOT)
	return splice(cs, sot, 0, seg)
}

// inTilePartHeader puts a marker segment in the header of the first tile-part
// of the given tile, in front of its SOD, and adds its length to Psot, which
// counts the tile-part from the first byte of SOT (A.4.2).
func inTilePartHeader(t *testing.T, cs []byte, tile int, seg []byte) []byte {
	t.Helper()
	p, _ := mainSegment(t, cs, codestream.SOT)
	for p+12 <= len(cs) && cs[p] == 0xFF && cs[p+1] == 0x90 {
		isot := int(binary.BigEndian.Uint16(cs[p+4:]))
		psot := int(binary.BigEndian.Uint32(cs[p+6:]))
		if isot != tile {
			if psot == 0 {
				break
			}
			p += psot
			continue
		}
		q := p + 12
		for !(cs[q] == 0xFF && cs[q+1] == 0x93) {
			q += 2 + int(binary.BigEndian.Uint16(cs[q+2:]))
		}
		out := splice(cs, q, 0, seg)
		if psot != 0 {
			binary.BigEndian.PutUint32(out[p+6:], uint32(psot+len(seg)))
		}
		return out
	}
	t.Fatalf("no tile-part of tile %d", tile)
	return nil
}

// withCodeBlockStyle sets the code-block style of the main COD: the fourth
// SPcod byte, after Scod (1), SGcod (4) and the decomposition levels and two
// code-block exponents (Tables A.12 to A.15).
func withCodeBlockStyle(t *testing.T, cs []byte, style uint8) []byte {
	t.Helper()
	pos, _ := mainSegment(t, cs, codestream.COD)
	out := append([]byte(nil), cs...)
	out[pos+4+8] = style
	return out
}

// codSPcod returns the five fixed SPcod bytes of the main COD, which are also
// the SPcoc bytes of a COC that repeats it (Table A.22), and whatever precinct
// sizes follow them.
func codSPcod(t *testing.T, cs []byte) []byte {
	t.Helper()
	pos, n := mainSegment(t, cs, codestream.COD)
	return append([]byte(nil), cs[pos+4+5:pos+n]...)
}

// cocFor assembles a COC for one component of an image of fewer than 257:
// Ccoc (1), Scoc (1), then SPcoc (A.6.2, Table A.22).
func cocFor(component uint8, scoc uint8, spcoc ...byte) []byte {
	return segment(codestream.COC, append([]byte{component, scoc}, spcoc...)...)
}

// qcdBody returns Sqcd and SPqcd of the main QCD (A.6.4, Table A.27).
func qcdBody(t *testing.T, cs []byte) []byte {
	t.Helper()
	pos, n := mainSegment(t, cs, codestream.QCD)
	return append([]byte(nil), cs[pos+4:pos+n]...)
}

// qccFor assembles a QCC for one component of an image of fewer than 257:
// Cqcc (1), then Sqcc and SPqcc as in a QCD (A.6.5, Table A.31).
func qccFor(component uint8, sqccAndSteps ...byte) []byte {
	return segment(codestream.QCC, append([]byte{component}, sqccAndSteps...)...)
}

// rgnFor assembles an RGN: Crgn (1), Srgn (1, zero for the max-shift method)
// and SPrgn, the shift (A.6.3, Table A.24).
func rgnFor(component, shift uint8) []byte {
	return segment(codestream.RGN, component, 0, shift)
}

// withRegionOfInterest turns a lossless codestream into one that reads as
// holding a real region of interest with the given shift on component 0.
//
// An RGN with a shift of s adds s to the bit-planes every subband may occupy,
// so lowering each QCD exponent by s and declaring a shift of s leaves every
// code-block with the bit-plane count it was coded with. What changes is what
// those planes mean: the bottom s of them are now below the shift, where the
// background lives, and a coefficient that reaches above them is a
// region-of-interest one to be scaled down. That is a different image from
// the one that was encoded, and a legal codestream for it. QCD style 0 holds
// one byte for each subband with the exponent in its top five bits (Table
// A.28), so the edit is a subtraction.
func withRegionOfInterest(t *testing.T, cs []byte, shift uint8, rgn func([]byte) []byte) []byte {
	t.Helper()
	pos, n := mainSegment(t, cs, codestream.QCD)
	out := append([]byte(nil), cs...)
	if out[pos+4]&0x1F != 0 {
		t.Fatal("the base stream is not reversible: its QCD is not style 0")
	}
	for i := pos + 5; i < pos+n; i++ {
		if out[i]>>3 <= shift {
			t.Fatalf("exponent %d leaves no room for a shift of %d", out[i]>>3, shift)
		}
		out[i] -= shift << 3
	}
	return rgn(out)
}

// ---- the entry points -------------------------------------------------------

type entryPoint struct {
	name string
	run  func(cs []byte) error
}

// sampleEntryPoints is every way this package returns decoded samples for a
// codestream. Each has to refuse what the decoder does not implement.
var sampleEntryPoints = []entryPoint{
	{"Decode", func(cs []byte) error {
		_, err := Decode(bytes.NewReader(cs))
		return err
	}},
	{"DecodeConfig at reduced resolution", func(cs []byte) error {
		_, err := DecodeConfig(bytes.NewReader(cs), &Config{ReduceResolution: 1})
		return err
	}},
	{"DecodeConfig of a region", func(cs []byte) error {
		area := image.Rect(0, 0, 8, 8)
		_, err := DecodeConfig(bytes.NewReader(cs), &Config{DecodeArea: &area})
		return err
	}},
	{"DecodeConfigCost", func(cs []byte) error {
		_, _, err := DecodeConfigCost(bytes.NewReader(cs), nil)
		return err
	}},
	{"DecodeFloat", func(cs []byte) error {
		_, err := DecodeFloat(bytes.NewReader(cs))
		return err
	}},
	{"DecodeFloatConfig with a layer limit", func(cs []byte) error {
		_, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{QualityLayers: 1})
		return err
	}},
	{"ProgressiveDecoder fed every packet", progressiveAll},
}

// progressiveAll builds a ProgressiveDecoder from the codestream, feeds it
// every packet and reconstructs, returning the first error on the way.
func progressiveAll(cs []byte) error {
	pd, err := NewProgressiveDecoderFromCodestream(cs)
	if err != nil {
		return err
	}
	pkts, err := ExtractPackets(cs)
	if err != nil {
		return err
	}
	for _, p := range pkts {
		if err := pd.FeedPacket(p); err != nil {
			return err
		}
	}
	_, err = pd.Reconstruct()
	return err
}

// layoutEntryPoints locate packets without decoding them. They refuse what
// moves a packet or reshapes its header, and nothing else.
var layoutEntryPoints = []entryPoint{
	{"BuildPacketIndex", func(cs []byte) error {
		_, err := BuildPacketIndex(cs)
		return err
	}},
	{"ExtractPackets", func(cs []byte) error {
		_, err := ExtractPackets(cs)
		return err
	}},
}

// mainHeaderOnly is NewProgressiveDecoder, which is handed the main header and
// nothing else.
func mainHeaderOnly(cs []byte) error {
	h, err := parseMainHeader(cs)
	if err != nil {
		return err
	}
	_, err = NewProgressiveDecoder(h)
	return err
}

// ---- the refusals -----------------------------------------------------------

type refusalCase struct {
	name  string
	build func(t *testing.T) []byte
	want  string // what the error has to say

	// layout: the feature changes where packets are, so BuildPacketIndex and
	// ExtractPackets refuse it too. Otherwise they have to succeed.
	layout bool
	// mainHeader: the main header alone shows the feature, so
	// NewProgressiveDecoder, which sees nothing else, refuses it.
	mainHeader bool
}

func refusalCases() []refusalCase {
	style := func(base func(*testing.T) []byte, s uint8) func(*testing.T) []byte {
		return func(t *testing.T) []byte { return withCodeBlockStyle(t, base(t), s) }
	}
	return []refusalCase{
		// Code-block style, SPcod (Table A.19).
		{"selective arithmetic coding bypass", style(grayLossless, 0x01),
			"code-block style 0x01: selective arithmetic coding bypass (0x01) is not supported", true, true},
		{"termination on each coding pass", style(grayLossless, 0x04),
			"code-block style 0x04: termination on each coding pass (0x04) is not supported", true, true},
		{"bypass and termination among supported bits", style(grayLossless, 0x3F),
			"code-block style 0x3F: selective arithmetic coding bypass (0x01) and termination on each coding pass (0x04) is not supported", true, true},
		{"reserved style bit", style(grayLossless, 0x80),
			"code-block style 0x80: the reserved bit 0x80 is not supported", true, true},

		// The HT block coder: bit 7 beside bit 6 says a tile-component mixes
		// HT code-blocks with Part 1 ones (ISO/IEC 15444-15).
		{"HT mixed with Part 1 code-blocks", style(grayHT, 0xC0),
			"code-block style 0xC0: HT and Part 1 code-blocks mixed (0x80) is not supported", true, true},

		// COC (A.6.2): component 1 with one decomposition level fewer.
		{"COC with different decomposition levels", func(t *testing.T) []byte {
			cs := rgbaLossless(t)
			sp := codSPcod(t, cs)
			sp[0]--
			return inMainHeader(t, cs, cocFor(1, 0, sp...))
		}, "a coding style that differs between components (COC: component 1 has 1 decomposition levels against 2 on component 0) is not supported", true, true},
		{"COC with a different code-block size", func(t *testing.T) []byte {
			cs := rgbaLossless(t)
			sp := codSPcod(t, cs)
			sp[1]--
			return inMainHeader(t, cs, cocFor(2, 0, sp...))
		}, "a coding style that differs between components (COC: component 2 has", true, true},
		// The wavelet does not move a packet, so the index is still right.
		{"COC with a different wavelet", func(t *testing.T) []byte {
			cs := rgbaLossless(t)
			sp := codSPcod(t, cs)
			sp[4] ^= 1
			return inMainHeader(t, cs, cocFor(3, 0, sp...))
		}, "a coding style that differs between components (COC: component 3 has wavelet transform 0 against 1 on component 0) is not supported", false, true},

		// PPM (A.7.4): Zppm, then the packed headers. One with none is enough
		// to say the packet headers are not where the reader looks.
		{"PPM", func(t *testing.T) []byte {
			return inMainHeader(t, grayLossless(t), segment(codestream.PPM, 0))
		}, "PPM (packet headers packed into the main header) is not supported", true, true},
		// PPT (A.7.5): Zppt, then the packed headers.
		{"PPT", func(t *testing.T) []byte {
			return inTilePartHeader(t, grayLossless(t), 0, segment(codestream.PPT, 0))
		}, "PPT (packet headers packed into a tile-part header, tile 0) is not supported", true, false},
		// Each in the header Table A.2 does not have it in.
		{"PPT in the main header", func(t *testing.T) []byte {
			return inMainHeader(t, grayLossless(t), segment(codestream.PPT, 0))
		}, "PPT in the main header (packet headers, which ISO/IEC 15444-1 Table A.2 has in a tile-part header) is not supported", true, true},
		{"PPM in a tile-part header", func(t *testing.T) []byte {
			return inTilePartHeader(t, grayLossless(t), 0, segment(codestream.PPM, 0))
		}, "PPM in a tile-part header (packet headers, which ISO/IEC 15444-1 Table A.2 has in the main header, tile 0) is not supported", true, false},

		// RGN (A.6.3) over a codestream edited to hold bit-planes below the
		// shift; see withRegionOfInterest. The headers do not show it — the
		// same marker over an unedited stream decodes — so only a decode does.
		{"region of interest, main header", func(t *testing.T) []byte {
			return withRegionOfInterest(t, grayLossless(t), 2, func(cs []byte) []byte {
				return inMainHeader(t, cs, rgnFor(0, 2))
			})
		}, "a region of interest coded below its shift (RGN with a max-shift of 2 on component 0, and a code-block carrying bit-planes below it) is not supported", false, false},
		{"region of interest, tile-part header", func(t *testing.T) []byte {
			return withRegionOfInterest(t, grayLossless(t), 3, func(cs []byte) []byte {
				return inTilePartHeader(t, cs, 0, rgnFor(0, 3))
			})
		}, "a region of interest coded below its shift (RGN with a max-shift of 3 on component 0", false, false},

		// COD and COC in a tile-part header (A.4.2) that change the tile.
		{"COD in a tile-part header with another layer count", func(t *testing.T) []byte {
			cs := grayLossless(t)
			pos, n := mainSegment(t, cs, codestream.COD)
			cod := append([]byte(nil), cs[pos:pos+n]...)
			cod[4+3]++ // SGcod: the low byte of the layer count
			return inTilePartHeader(t, cs, 0, cod)
		}, "a coding style that differs between tiles (COD or COC in a tile-part header: tile 0 has 2 layers against 1 in the main header) is not supported", true, false},
		{"COC in a tile-part header with other decomposition levels", func(t *testing.T) []byte {
			cs := grayLossless(t)
			sp := codSPcod(t, cs)
			sp[0]--
			return inTilePartHeader(t, cs, 0, cocFor(0, 0, sp...))
		}, "a coding style that differs between tiles (COD or COC in a tile-part header: tile 0 has 1 decomposition levels against 2 in the main header) is not supported", true, false},
		// Another wavelet moves no packet, so the packet readers take these two
		// files, and no main header shows them: NewProgressiveDecoderFromCodestream
		// has to refuse them itself.
		{"COD in a tile-part header with another wavelet", func(t *testing.T) []byte {
			cs := grayLossless(t)
			pos, n := mainSegment(t, cs, codestream.COD)
			cod := append([]byte(nil), cs[pos:pos+n]...)
			cod[4+9] ^= 1 // SPcod: the transformation
			return inTilePartHeader(t, cs, 0, cod)
		}, "a coding style that differs between tiles (COD or COC in a tile-part header: tile 0 has wavelet transform 0 against 1 in the main header) is not supported", false, false},
		{"COC in a tile-part header with another wavelet for one of several components", func(t *testing.T) []byte {
			cs := rgbaLossless(t)
			sp := codSPcod(t, cs)
			sp[4] ^= 1
			return inTilePartHeader(t, cs, 0, cocFor(2, 0, sp...))
		}, "a coding style that differs between components (COC: component 2 has wavelet transform 0 against 1 on component 0), in tile 0, is not supported", false, false},
	}
}

// TestUnsupportedFeaturesAreRefusedByName feeds every entry point a codestream
// carrying one feature this decoder does not implement, and holds each to an
// error that wraps ErrUnsupportedFeature and names the feature.
//
// Before these refusals every one of these inputs decoded, to samples that
// had nothing to do with the image, and returned a nil error.
func TestUnsupportedFeaturesAreRefusedByName(t *testing.T) {
	for _, c := range refusalCases() {
		t.Run(c.name, func(t *testing.T) {
			cs := c.build(t)

			check := func(e entryPoint) {
				t.Helper()
				err := e.run(cs)
				switch {
				case err == nil:
					t.Errorf("%s: returned no error", e.name)
				case !errors.Is(err, ErrUnsupportedFeature):
					t.Errorf("%s: the error does not wrap ErrUnsupportedFeature: %v", e.name, err)
				case !strings.Contains(err.Error(), c.want):
					t.Errorf("%s: the error does not name the feature.\n  got:  %v\n  want: %s", e.name, err, c.want)
				}
			}
			for _, e := range sampleEntryPoints {
				check(e)
			}
			if c.mainHeader {
				check(entryPoint{"NewProgressiveDecoder", mainHeaderOnly})
			}
			for _, e := range layoutEntryPoints {
				if c.layout {
					check(e)
					continue
				}
				if err := e.run(cs); err != nil {
					t.Errorf("%s: refused a codestream whose packets are where they always are: %v", e.name, err)
				}
			}

			// The header of a file this decoder cannot decode is still read.
			m, err := DecodeMetadata(bytes.NewReader(cs))
			if err != nil {
				t.Fatalf("DecodeMetadata: %v", err)
			}
			if m.Width < 40 || m.Height < 32 {
				t.Errorf("DecodeMetadata reports %dx%d", m.Width, m.Height)
			}
		})
	}
}

// TestHalfDecodeRefusesUnsupportedFeatures covers an entry point the table
// above cannot reach with its inputs: DecodeHalf accepts only binary16
// codestreams, so it needs one of those to refuse.
func TestHalfDecodeRefusesUnsupportedFeatures(t *testing.T) {
	const w, h = 24, 16
	img := &HalfImage{Width: w, Height: h, Components: [][]uint16{make([]uint16, w*h)}}
	for i := range img.Components[0] {
		img.Components[0][i] = uint16(0x3800 + i%300)
	}
	var buf bytes.Buffer
	if err := EncodeHalf(&buf, img, &Options{Format: FormatJ2K, Lossless: true, HighThroughput: true, NumResolutions: 3}); err != nil {
		t.Fatal(err)
	}
	base := buf.Bytes()
	if _, err := DecodeHalf(bytes.NewReader(base)); err != nil {
		t.Fatalf("the unedited half codestream does not decode: %v", err)
	}

	// A COD for the tile that asks for one more layer than the main header's.
	pos, n := mainSegment(t, base, codestream.COD)
	tileCOD := append([]byte(nil), base[pos:pos+n]...)
	tileCOD[4+3]++

	for name, cs := range map[string][]byte{
		"PPM":              inMainHeader(t, base, segment(codestream.PPM, 0)),
		"PPT":              inTilePartHeader(t, base, 0, segment(codestream.PPT, 0)),
		"a PPT in main":    inMainHeader(t, base, segment(codestream.PPT, 0)),
		"a PPM for a tile": inTilePartHeader(t, base, 0, segment(codestream.PPM, 0)),
		"HT mixed":         withCodeBlockStyle(t, base, 0xC0),
		"a COD for a tile": inTilePartHeader(t, base, 0, tileCOD),
	} {
		for entry, run := range map[string]func() error{
			"DecodeHalf":       func() error { _, err := DecodeHalf(bytes.NewReader(cs)); return err },
			"DecodeHalfConfig": func() error { _, err := DecodeHalfConfig(bytes.NewReader(cs), &Config{}); return err },
		} {
			if err := run(); !errors.Is(err, ErrUnsupportedFeature) {
				t.Errorf("%s of a codestream with %s: want an unsupported-feature error, got %v", entry, name, err)
			}
		}
	}
}

// TestInt16DecodeRefusesUnsupportedFeatures does the same for DecodeInt16,
// which accepts only signed integer codestreams of at most 16 bits.
func TestInt16DecodeRefusesUnsupportedFeatures(t *testing.T) {
	const w, h = 24, 16
	img := &Int16Image{Width: w, Height: h, Components: [][]int16{make([]int16, w*h)}, BitDepth: 12}
	for i := range img.Components[0] {
		img.Components[0][i] = int16(i*37%4096 - 2048)
	}
	var buf bytes.Buffer
	if err := EncodeInt16(&buf, img, &Options{Format: FormatJ2K, NumResolutions: 3}); err != nil {
		t.Fatal(err)
	}
	base := buf.Bytes()
	got, err := DecodeInt16(bytes.NewReader(base))
	if err != nil {
		t.Fatalf("the unedited signed codestream does not decode: %v", err)
	}
	for i, v := range got.Components[0] {
		if v != img.Components[0][i] {
			t.Fatalf("the unedited signed codestream decodes sample %d as %d, want %d", i, v, img.Components[0][i])
		}
	}

	// A COD for the tile that asks for one more layer than the main header's.
	pos, n := mainSegment(t, base, codestream.COD)
	tileCOD := append([]byte(nil), base[pos:pos+n]...)
	tileCOD[4+3]++

	for name, cs := range map[string][]byte{
		"PPM":                             inMainHeader(t, base, segment(codestream.PPM, 0)),
		"PPT":                             inTilePartHeader(t, base, 0, segment(codestream.PPT, 0)),
		"a PPT in the main header":        inMainHeader(t, base, segment(codestream.PPT, 0)),
		"a PPM for a tile":                inTilePartHeader(t, base, 0, segment(codestream.PPM, 0)),
		"termination on each coding pass": withCodeBlockStyle(t, base, 0x04),
		"a COD for a tile":                inTilePartHeader(t, base, 0, tileCOD),
	} {
		for entry, run := range map[string]func() error{
			"DecodeInt16":       func() error { _, err := DecodeInt16(bytes.NewReader(cs)); return err },
			"DecodeInt16Config": func() error { _, err := DecodeInt16Config(bytes.NewReader(cs), &Config{}); return err },
		} {
			if err := run(); !errors.Is(err, ErrUnsupportedFeature) {
				t.Errorf("%s of a codestream with %s: want an unsupported-feature error, got %v", entry, name, err)
			}
		}
	}
}

// readPacket reads one packet against bands that are already built, which is
// what the readers do with a precinct once a packet has named it: the start
// of the packet, and the rest if it is not empty.
func readPacket(r *pktReader, bands []*bandGeometry, layer int, keep bool) error {
	if !readPacketStart(r) {
		return nil
	}
	return readPacketBody(r, bands, layer, keep)
}

// TestHTRefinementPassesAreRefused gives the packet reader a header in which
// one code-block contributes two coding passes.
//
// For a Part 1 code-block that is ordinary. For an HT one it means a cleanup
// pass followed by a refinement pass, in two codeword segments with a length
// each (ISO/IEC 15444-15), and the reader takes one length. The packet is
// therefore refused, by name, rather than read as if it held one segment.
//
// The header is, bit by bit (B.10): 1, the packet is not empty; 1, the
// inclusion tag tree's only node is below the threshold, so the block is
// included; 1, its zero-bit-plane tag tree node is known at zero; 10, two
// coding passes (Table B.4); 0, Lblock stays at 3; then four bits of length,
// three for Lblock and one for floor(log2(2)): 0001, one byte. That is
// 1111 0000 0100 0000, and the byte of data follows.
func TestHTRefinementPassesAreRefused(t *testing.T) {
	packet := []byte{0xF0, 0x40, 0xAA}
	h := &codestream.Header{}
	h.CodingStyle.CodeBlockStyle = codestream.CodeBlockHT

	oneBlock := func() []*bandGeometry {
		return []*bandGeometry{{cbX: 1, cbY: 1, cbW: 4, cbH: 4}}
	}

	bands := oneBlock()
	err := readPacket(newPktReader(packet, h), bands, 0, true)
	if !errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), "an HT code-block with refinement passes (2 coding passes signalled") {
		t.Fatalf("an HT code-block with two coding passes: want a refusal naming the refinement passes, got %v", err)
	}

	// The same bytes describe an ordinary Part 1 contribution, and are read.
	h.CodingStyle.CodeBlockStyle = 0
	bands = oneBlock()
	r := newPktReader(packet, h)
	if err := readPacket(r, bands, 0, true); err != nil {
		t.Fatalf("a Part 1 code-block with two coding passes was refused: %v", err)
	}
	if cb := bands[0].blocks()[0]; cb.numPasses != 2 || !bytes.Equal(cb.data, []byte{0xAA}) || r.pos != 3 {
		t.Fatalf("the Part 1 packet read as %d passes, data %x, ending at %d; want 2 passes, aa, 3",
			cb.numPasses, cb.data, r.pos)
	}

	// One pass, an HT cleanup pass on its own, is what this decoder reads:
	// 1 1 1, then 0 for one pass, 0 for Lblock, and three bits of length 010,
	// the least it can be. That is 1110 0010.
	h.CodingStyle.CodeBlockStyle = codestream.CodeBlockHT
	bands = oneBlock()
	if err := readPacket(newPktReader([]byte{0xE2, 0xAA, 0xBB}, h), bands, 0, true); err != nil {
		t.Fatalf("an HT code-block with one coding pass was refused: %v", err)
	}
	if cb := bands[0].blocks()[0]; cb.numPasses != 1 || !bytes.Equal(cb.data, []byte{0xAA, 0xBB}) {
		t.Fatalf("the HT packet read as %d passes, data %x; want 1 pass, aabb", cb.numPasses, cb.data)
	}
}

// TestDecodeRefusesMixedPrecisionAsAnImage edits the SIZ of a four-component
// codestream so that its last component declares twelve bits (Ssiz, A.5.1,
// Table A.11: precision less one in the low seven bits).
//
// Decode builds an image.Image whose channels share one depth and scales every
// component by the first one's precision, so the twelve-bit component came
// back clamped to eight. DecodeFloat returns each component as it is.
func TestDecodeRefusesMixedPrecisionAsAnImage(t *testing.T) {
	base := rgbaLossless(t)
	siz, _ := mainSegment(t, base, codestream.SIZ)
	cs := append([]byte(nil), base...)
	// Lsiz (2), Rsiz (2), eight 32-bit fields, Csiz (2), then three bytes a
	// component: Ssiz, XRsiz, YRsiz (Table A.9).
	ssiz := siz + 4 + 2 + 32 + 2 + 3*3
	if cs[ssiz] != 7 {
		t.Fatalf("component 3 declares Ssiz %d, expected 7", cs[ssiz])
	}
	cs[ssiz] = 11

	_, err := Decode(bytes.NewReader(cs))
	want := "returning components of different precisions as an image.Image (component 3 has 12 bits, component 0 has 8"
	if !errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), want) {
		t.Fatalf("Decode of components of different precisions: want a refusal naming them, got %v", err)
	}

	got, err := DecodeFloat(bytes.NewReader(cs))
	if err != nil {
		t.Fatalf("DecodeFloat: %v", err)
	}
	ref, err := DecodeFloat(bytes.NewReader(base))
	if err != nil {
		t.Fatal(err)
	}
	// The coefficients are the same; only the inverse DC level shift moves,
	// from 2^7 to 2^11 (G.1.2).
	for c := 0; c < 4; c++ {
		shift := float32(0)
		if c == 3 {
			shift = 2048 - 128
		}
		for i, v := range got.Components[c] {
			if v != ref.Components[c][i]+shift {
				t.Fatalf("component %d sample %d: got %v, want %v", c, i, v, ref.Components[c][i]+shift)
			}
		}
	}
}

// TestProgressiveDecoderRefusesWhatItDoesNotReconstruct covers the two
// layouts the full decoder handles and Reconstruct does not.
func TestProgressiveDecoderRefusesWhatItDoesNotReconstruct(t *testing.T) {
	t.Run("subsampled components", func(t *testing.T) {
		cs := refusalEncode(t, refusalRGBA(32, 32), Options{
			Lossless:             true,
			ComponentSubsampling: []image.Point{{X: 1, Y: 1}, {X: 2, Y: 2}, {X: 2, Y: 2}, {X: 1, Y: 1}},
		})
		if _, err := DecodeFloat(bytes.NewReader(cs)); err != nil {
			t.Fatalf("the full decoder refuses a subsampled codestream: %v", err)
		}
		want := "subsampled components in the progressive decoder (component 1 is subsampled 2x2) is not supported"
		for _, e := range []entryPoint{{"NewProgressiveDecoderFromCodestream", progressiveAll}, {"NewProgressiveDecoder", mainHeaderOnly}} {
			if err := e.run(cs); !errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: want a refusal naming the subsampling, got %v", e.name, err)
			}
		}
	})

	t.Run("coefficients wider than 32 bits", func(t *testing.T) {
		const w, h = 16, 16
		img := &FloatImage{Width: w, Height: h, Components: [][]float32{make([]float32, w*h)}}
		for i := range img.Components[0] {
			img.Components[0][i] = 0.75
		}
		var buf bytes.Buffer
		if err := EncodeFloat(&buf, img, &Options{Format: FormatJ2K, Lossless: true, HighThroughput: true, NumResolutions: 3}); err != nil {
			t.Fatal(err)
		}
		cs := buf.Bytes()
		if _, err := DecodeFloat(bytes.NewReader(cs)); err != nil {
			t.Fatalf("the full decoder refuses a binary32 codestream: %v", err)
		}
		want := "coefficients wider than 32 bits in the progressive decoder"
		for _, e := range []entryPoint{{"NewProgressiveDecoderFromCodestream", progressiveAll}, {"NewProgressiveDecoder", mainHeaderOnly}} {
			if err := e.run(cs); !errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: want a refusal naming the coefficient width, got %v", e.name, err)
			}
		}
	})
}

// TestOracleWrittenRefusals holds the two code-block styles opj_compress
// writes and this decoder refuses to the same error as the hand-edited ones.
// These are real: every code-block in them is coded the way the style says.
func TestOracleWrittenRefusals(t *testing.T) {
	for file, want := range map[string]string{
		"style-bypass.j2k":  "code-block style 0x01: selective arithmetic coding bypass (0x01) is not supported",
		"style-termall.j2k": "code-block style 0x04: termination on each coding pass (0x04) is not supported",
	} {
		cs, err := os.ReadFile(filepath.Join("testdata", "oracle", file))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range append(append([]entryPoint{}, sampleEntryPoints...), layoutEntryPoints...) {
			if err := e.run(cs); !errors.Is(err, ErrUnsupportedFeature) || !strings.Contains(err.Error(), want) {
				t.Errorf("%s of %s: want %q, got %v", e.name, file, want, err)
			}
		}
	}
}

// editedInputs returns hand-edited codestreams that between them carry every
// marker segment the refusals and the tile-part header reader look at: one of
// each kind from the refusal table, and a few that are decoded rather than
// refused.
func editedInputs(t *testing.T) map[string][]byte {
	t.Helper()
	inputs := map[string][]byte{}
	keep := map[string]bool{
		"COC with different decomposition levels": true,
		"PPM":                                  true,
		"PPT":                                  true,
		"region of interest, main header":      true,
		"region of interest, tile-part header": true,
		"COD in a tile-part header with another layer count":        true,
		"COC in a tile-part header with other decomposition levels": true,
		"HT mixed with Part 1 code-blocks":                          true,
	}
	for _, c := range refusalCases() {
		if keep[c.name] {
			inputs[c.name] = c.build(t)
			delete(keep, c.name)
		}
	}
	for name := range keep {
		t.Fatalf("no refusal case named %q", name)
	}
	layered := refusalEncode(t, refusalGray(48, 40), Options{Lossless: true, NumLayers: 3, ProgressionOrder: RLCP})
	inputs["POC in the main header"] = inMainHeader(t, layered, segment(codestream.POC,
		append(pocEntry(0, 0, 3, 2, 1, RLCP), pocEntry(0, 0, 3, 33, 255, CPRL)...)...))
	inputs["POC in a tile-part header"] = inTilePartHeader(t, layered, 0, segment(codestream.POC,
		append(pocEntry(0, 0, 1, 33, 255, PCRL), pocEntry(1, 0, 3, 33, 0, RPCL)...)...))
	base := grayLossy(t)
	pos, n := mainSegment(t, base, codestream.QCD)
	inputs["QCD and RGN in a tile-part header"] = inTilePartHeader(t,
		inTilePartHeader(t, base, 0, base[pos:pos+n]), 0, rgnFor(0, 4))
	steps := qcdBody(t, rgbaLossless(t))
	steps[2] += 1 << 3
	inputs["QCC with a different exponent"] = inMainHeader(t, rgbaLossless(t), qccFor(3, steps...))
	inputs["scalar derived quantization"] = derived(t, grayLossy(t))
	inputs["QCC in a tile-part header for one of several components"] = inTilePartHeader(t, rgbaLossless(t), 0, qccFor(2, steps...))
	inputs["COC and QCC on every component"] = inMainHeader(t, inMainHeader(t, grayLossless(t),
		cocFor(0, 0, codSPcod(t, grayLossless(t))...)), qccFor(0, qcdBody(t, grayLossless(t))...))
	return inputs
}

// TestEditedCodestreamsNeverPanic damages the headers of the edited
// codestreams, one byte at a time, and runs each result through the decode,
// the packet index and the progressive decoder. The refusals and the
// tile-part header reader see file-supplied values nothing else has checked —
// component indexes, progression ranges, segment lengths — and whatever they
// make of a damaged one, it has to be an error or an image, promptly, and not
// a panic.
//
// Under the race detector it is every fifth byte of each codestream, in both
// headers. Each result is read on one goroutine, in which the detector has
// nothing to find; what that build still holds is that pooled buffers
// overwritten at their return make none of them a panic. Every byte is damaged
// without it.
func TestEditedCodestreamsNeverPanic(t *testing.T) {
	deadline := time.Now().Add(2 * time.Minute)
	for name, cs := range editedInputs(t) {
		// The end of the main header, where COD, QCD and the edits are, and
		// the first tile-part header: from 64 bytes ahead of the first SOT to
		// the first SOD and a little of the packet data after it. The image
		// geometry ahead of that is swept by the corruption tests in
		// fuzz_decode_test.go.
		sot, _ := mainSegment(t, cs, codestream.SOT)
		end := sot + bytes.Index(cs[sot:], []byte{0xFF, 0x93})
		end = min(end+24, len(cs))
		for i := max(sot-64, 2); i < end; i++ {
			if underRaceDetector && i%5 != 0 {
				continue
			}
			// Every byte inverted; the tile-part header's also changed by
			// one bit, which turns a marker into its neighbor and a length
			// into one more or less.
			flips := []byte{0xFF}
			if i >= sot+12 {
				flips = []byte{0xFF, 0x01}
			}
			for _, flip := range flips {
				damaged := append([]byte(nil), cs...)
				damaged[i] ^= flip
				func() {
					defer func() {
						if e := recover(); e != nil {
							t.Fatalf("%s: byte %d ^ 0x%02X: panic: %v\n%s", name, i, flip, e, debugStack())
						}
					}()
					_, _ = Decode(bytes.NewReader(damaged))
					_, _ = DecodeFloatConfig(bytes.NewReader(damaged), &Config{ReduceResolution: 1})
					_, _ = BuildPacketIndex(damaged)
					_ = progressiveAll(damaged)
				}()
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: the sweep did not finish within its time budget (at byte %d)", name, i)
			}
		}
	}
}
