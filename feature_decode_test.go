package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// What the decoder took on rather than refuse: each of these was parsed and
// ignored, and decoded to the wrong samples with no error. Where an encoder
// available here writes the feature the test reads its file (testdata/README
// gives the command for each); where none does, the input is a codestream
// this library wrote, edited so that the feature carries the truth and what
// the decoder used to read instead carries something else.

// planes decodes a codestream to its component planes, on the reference grid.
func planes(t *testing.T, cs []byte) *FloatImage {
	t.Helper()
	img, err := DecodeFloat(bytes.NewReader(cs))
	if err != nil {
		t.Fatalf("DecodeFloat: %v", err)
	}
	return img
}

// samePlanes reports how many samples differ between two decodes.
func samePlanes(a, b *FloatImage) (differ, total int) {
	if a.Width != b.Width || a.Height != b.Height || len(a.Components) != len(b.Components) {
		return -1, 0
	}
	for c := range a.Components {
		for i, v := range a.Components[c] {
			total++
			if v != b.Components[c][i] {
				differ++
			}
		}
	}
	return differ, total
}

// requireSame fails unless two decodes are the same samples.
func requireSame(t *testing.T, what string, got, want *FloatImage) {
	t.Helper()
	if d, n := samePlanes(got, want); d != 0 {
		t.Errorf("%s: %d of %d samples differ", what, d, n)
	}
}

// readOraclePGM reads a binary PGM from testdata/oracle.
func readOraclePGM(t *testing.T, name string) (pix []byte, w, h int) {
	t.Helper()
	d, err := os.ReadFile(filepath.Join("testdata", "oracle", name))
	if err != nil {
		t.Fatal(err)
	}
	f := strings.Fields(string(d[:20]))
	if len(f) < 4 || f[0] != "P5" || f[3] != "255" {
		t.Fatalf("%s: not an 8-bit binary PGM", name)
	}
	w, _ = strconv.Atoi(f[1])
	h, _ = strconv.Atoi(f[2])
	return d[len(d)-w*h:], w, h
}

func readOracle(t *testing.T, name string) []byte {
	t.Helper()
	cs, err := os.ReadFile(filepath.Join("testdata", "oracle", name))
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

// requireOraclePGM fails unless the codestream decodes to exactly the image
// the oracle encoded it from, without loss.
func requireOraclePGM(t *testing.T, what string, cs []byte, pix []byte, w, h int) {
	t.Helper()
	got := planes(t, cs)
	if got.Width != w || got.Height != h || len(got.Components) != 1 {
		t.Fatalf("%s: decoded as %dx%d with %d components", what, got.Width, got.Height, len(got.Components))
	}
	differ := 0
	for i, v := range got.Components[0] {
		if v != float32(pix[i]) {
			differ++
		}
	}
	if differ != 0 {
		t.Errorf("%s: %d of %d samples differ from the image it was losslessly encoded from", what, differ, w*h)
	}
}

// TestCodeBlockStylesDecodeExactly decodes OpenJPEG-written codestreams whose
// code-blocks use the three style options that change what the arithmetic
// decoder is asked: reset of context probabilities, vertically causal
// context, and segmentation symbols (Table A.19), alone and all together with
// predictable termination. Each is lossless, so each has to come back as the
// image it was made from.
//
// Until T1.DecodePasses the block decoder was never told the style. Every one
// of these decoded with more than 1900 of its 1920 samples wrong, and no
// error.
func TestCodeBlockStylesDecodeExactly(t *testing.T) {
	pix, w, h := readOraclePGM(t, "mixed48x40.pgm")
	for _, f := range []struct {
		file  string
		style uint8
	}{
		{"style-reset.j2k", 0x02},
		{"style-causal.j2k", 0x08},
		{"style-segsym.j2k", 0x20},
		{"style-reset-causal-pterm-segsym.j2k", 0x3A},
	} {
		cs := readOracle(t, f.file)
		// The fixture is what its name says it is.
		pos, _ := mainSegment(t, cs, codestream.COD)
		if got := cs[pos+4+8]; got != f.style {
			t.Fatalf("%s declares code-block style 0x%02X, expected 0x%02X", f.file, got, f.style)
		}
		requireOraclePGM(t, f.file, cs, pix, w, h)

		// And through the other block-decoding path, the progressive decoder.
		if err := progressiveMatches(cs); err != nil {
			t.Errorf("%s through the progressive decoder: %v", f.file, err)
		}
	}
}

// TestBlockCoderFollowsTheCodeBlockStyle gives OpenJPEG-written Part 1
// codestreams a CAP marker segment that declares HTJ2K, and decodes them.
//
// CAP says a codestream may hold HT code-blocks; bit 6 of the code-block style
// is what says a tile-component's are (ISO/IEC 15444-15). The decoder used to
// take either as meaning every code-block is HT, so these files, whose style
// has no bit 6, had their MQ codewords run through the HT decoder: more than
// 1900 of 1920 samples wrong and no error. opj_decompress reads each of them
// exactly, whatever the Ccap field holds and with or without the Part 15 bit
// in Rsiz, and the coder is now chosen the way it chooses: by the style.
//
// The Ccap fields here are those that allow Part 1 code-blocks. One that says
// every code-block is HT contradicts the style and is refused, though OpenJPEG
// reads these files with it: over HT code-blocks the same headers gave a wrong
// image (defect 166; see headerCases).
func TestBlockCoderFollowsTheCodeBlockStyle(t *testing.T) {
	pix, w, h := readOraclePGM(t, "mixed48x40.pgm")
	// withCAP puts a CAP marker segment after SIZ: Pcap with the bit for Part
	// 15 set, which is codestream.CapPcapHTJ2K, then the one Ccap field that
	// bit calls for. It also sets bit 14 of Rsiz, the first field of SIZ,
	// which a Part 15 codestream carries.
	withCAP := func(cs []byte, ccap uint16) []byte {
		pos, n := mainSegment(t, cs, codestream.SIZ)
		out := splice(cs, pos+n, 0, segment(codestream.CAP, 0x00, 0x02, 0x00, 0x00, byte(ccap>>8), byte(ccap)))
		out[pos+4] |= 0x40
		return out
	}
	for _, file := range []string{"style-reset-causal-pterm-segsym.j2k", "style-causal.j2k", "poc.j2k"} {
		for _, ccap := range []uint16{0x8000, 0xC000} {
			cs := withCAP(readOracle(t, file), ccap)
			hdr, err := parseMainHeader(cs)
			if err != nil {
				t.Fatal(err)
			}
			if hdr.Capabilities == nil || hdr.Capabilities.Pcap&codestream.CapPcapHTJ2K == 0 || hdr.CodingStyle.UsesHT() {
				t.Fatalf("%s: the edit did not make a codestream that declares HTJ2K and codes with the Part 1 coder", file)
			}
			what := file + " with CAP"
			requireOraclePGM(t, what, cs, pix, w, h)
			for _, e := range append(append([]entryPoint{}, sampleEntryPoints...), layoutEntryPoints...) {
				if err := e.run(cs); err != nil {
					t.Errorf("%s: %s: %v", what, e.name, err)
				}
			}
			if err := progressiveMatches(cs); err != nil {
				t.Errorf("%s through the progressive decoder: %v", what, err)
			}
		}
	}

	// An HT codestream is unaffected: it carries both, and bit 6 is what it
	// is decoded by.
	ht := grayHT(t)
	hdr, err := parseMainHeader(ht)
	if err != nil {
		t.Fatal(err)
	}
	if !hdr.CodingStyle.UsesHT() || hdr.Capabilities == nil {
		t.Fatal("this library's HT codestream does not carry both CAP and the HT style bit")
	}
	requireSame(t, "HT and Part 1 encodes of one image", planes(t, ht), planes(t, grayLossless(t)))
}

// progressiveMatches feeds every packet of a codestream to the progressive
// decoder and compares the reconstruction with the full decode.
func progressiveMatches(cs []byte) error {
	want, err := DecodeFloat(bytes.NewReader(cs))
	if err != nil {
		return err
	}
	pd, err := NewProgressiveDecoderFromCodestream(cs)
	if err != nil {
		return err
	}
	pkts, err := ExtractPackets(cs)
	if err != nil {
		return err
	}
	for _, p := range pkts {
		pd.FeedPacket(p)
	}
	got, err := pd.Reconstruct()
	if err != nil {
		return err
	}
	if d, n := samePlanes(got, want); d != 0 {
		return errors.New(strconv.Itoa(d) + " of " + strconv.Itoa(n) + " samples differ from the full decode")
	}
	return nil
}

// TestSupportedNeighborsDecodeAsBefore is the other half of the refusals: for
// every feature that is refused, the nearest thing that is legal and
// implemented still decodes, to exactly the samples of the unedited stream.
func TestSupportedNeighborsDecodeAsBefore(t *testing.T) {
	type neighbor struct {
		name  string
		base  func(*testing.T) []byte
		build func(t *testing.T, cs []byte) []byte
	}
	codWith := func(t *testing.T, cs []byte, sp ...byte) []byte {
		pos, _ := mainSegment(t, cs, codestream.COD)
		out := append([]byte(nil), cs...)
		copy(out[pos+4+5:], sp)
		return out
	}
	for _, n := range []neighbor{
		// Code-block style: predictable termination is something an encoder
		// does and a decoder reads the same either way (D.4.2).
		{"predictable termination bit", grayLossless, func(t *testing.T, cs []byte) []byte {
			return withCodeBlockStyle(t, cs, 0x10)
		}},
		// ISO/IEC 15444-15 allows the vertically causal bit beside HT, where
		// it governs the refinement passes; a cleanup pass ignores it.
		{"HT with vertically causal context", grayHT, func(t *testing.T, cs []byte) []byte {
			return withCodeBlockStyle(t, cs, 0x48)
		}},
		// The other five Part 1 bits it requires to be zero beside HT. They
		// describe nothing an HT code-block has, opj_decompress reads such a
		// codestream as if they were clear, and so has this decoder always.
		{"HT with the five Part 1 bits that should be clear", grayHT, func(t *testing.T, cs []byte) []byte {
			return withCodeBlockStyle(t, cs, 0x77)
		}},

		// Reserved markers are two bytes and no more (A.1).
		{"reserved marker 0xFF30 in the main header", grayLossless, func(t *testing.T, cs []byte) []byte {
			return inMainHeader(t, cs, []byte{0xFF, 0x30})
		}},
		{"reserved marker 0xFF3F ahead of the COD", grayLossless, func(t *testing.T, cs []byte) []byte {
			pos, _ := mainSegment(t, cs, codestream.COD)
			return splice(cs, pos, 0, []byte{0xFF, 0x3F})
		}},
		{"reserved marker in a tile-part header", grayLossless, func(t *testing.T, cs []byte) []byte {
			return inTilePartHeader(t, cs, 0, []byte{0xFF, 0x35})
		}},

		// COC and QCC that change nothing (A.6.2, A.6.5).
		{"COC repeating the COD", rgbaLossless, func(t *testing.T, cs []byte) []byte {
			return inMainHeader(t, cs, cocFor(2, 0, codSPcod(t, cs)...))
		}},
		{"QCC repeating the QCD", rgbaLossless, func(t *testing.T, cs []byte) []byte {
			return inMainHeader(t, cs, qccFor(1, qcdBody(t, cs)...))
		}},
		// COC and QCC that carry the truth while the default says something
		// else: on the only component of an image, and on every component of
		// one, the per-component segment is what is in force.
		{"COC overriding a different COD on the only component", grayLossless, func(t *testing.T, cs []byte) []byte {
			real := codSPcod(t, cs)
			return inMainHeader(t, codWith(t, cs, 5, 1, 2, 0, 0), cocFor(0, 0, real...))
		}},
		{"COC overriding a different COD on every component", rgbaLossless, func(t *testing.T, cs []byte) []byte {
			real := codSPcod(t, cs)
			out := codWith(t, cs, 4, 3, 3, 0, 0)
			for c := uint8(0); c < 4; c++ {
				out = inMainHeader(t, out, cocFor(c, 0, real...))
			}
			return out
		}},
		{"QCC overriding a different QCD on the only component", grayLossless, func(t *testing.T, cs []byte) []byte {
			real := qcdBody(t, cs)
			pos, _ := mainSegment(t, cs, codestream.QCD)
			out := append([]byte(nil), cs...)
			out[pos+4] += 2 << 5 // two more guard bits than were used
			out[pos+5] += 1 << 3 // and another exponent for the LL band
			return inMainHeader(t, out, qccFor(0, real...))
		}},

		// RGN (A.6.3): a shift of zero, and a shift over a codestream none of
		// whose code-blocks reaches below it, which is what opj_compress -ROI
		// writes. Decoding either as if the marker were absent is exact; see
		// checkROIBlock.
		{"RGN with no shift", grayLossless, func(t *testing.T, cs []byte) []byte {
			return inMainHeader(t, cs, rgnFor(0, 0))
		}},
		{"RGN over an unshifted codestream", grayLossless, func(t *testing.T, cs []byte) []byte {
			return inMainHeader(t, cs, rgnFor(0, 5))
		}},
		{"RGN over an unshifted codestream, in a tile-part header", grayLossless, func(t *testing.T, cs []byte) []byte {
			return inTilePartHeader(t, cs, 0, rgnFor(0, 5))
		}},
		{"RGN over an unshifted HT codestream", grayHT, func(t *testing.T, cs []byte) []byte {
			return inMainHeader(t, cs, rgnFor(0, 8))
		}},
		{"RGN over an unshifted irreversible codestream", grayLossy, func(t *testing.T, cs []byte) []byte {
			return inMainHeader(t, cs, rgnFor(0, 3))
		}},

		// Tile-part header segments that repeat the main header (A.4.2).
		{"COD repeated in a tile-part header", grayLossless, func(t *testing.T, cs []byte) []byte {
			pos, n := mainSegment(t, cs, codestream.COD)
			return inTilePartHeader(t, cs, 0, cs[pos:pos+n])
		}},
		{"QCD and a COC repeated in a tile-part header", rgbaLossless, func(t *testing.T, cs []byte) []byte {
			pos, n := mainSegment(t, cs, codestream.QCD)
			out := inTilePartHeader(t, cs, 0, cs[pos:pos+n])
			return inTilePartHeader(t, out, 0, cocFor(3, 0, codSPcod(t, cs)...))
		}},

		// Scalar derived quantization with nothing to derive: with no
		// decomposition there is only the LL band, whose step size is the one
		// that is signalled (E.1.1.1).
		{"scalar derived quantization with no decomposition levels", func(t *testing.T) []byte {
			return refusalEncode(t, refusalGray(48, 40), Options{NumResolutions: 1})
		}, func(t *testing.T, cs []byte) []byte {
			return derived(t, cs)
		}},
	} {
		t.Run(n.name, func(t *testing.T) {
			base := n.base(t)
			edited := n.build(t, base)
			if bytes.Equal(base, edited) {
				t.Fatal("the edit changed nothing")
			}
			want := planes(t, base)
			requireSame(t, "DecodeFloat", planes(t, edited), want)

			// Decode, the reduced and region decodes, the packet index and
			// the progressive decoder all accept it too.
			for _, e := range append(append([]entryPoint{}, sampleEntryPoints...), layoutEntryPoints...) {
				// One of them reduces by a level, which a file with none
				// refuses for that and not for its features.
				if codSPcod(t, edited)[0] == 0 && e.name == "DecodeConfig at reduced resolution" {
					continue
				}
				if err := e.run(edited); err != nil {
					t.Errorf("%s: %v", e.name, err)
				}
			}
			if err := progressiveMatches(edited); err != nil {
				t.Errorf("progressive decoder: %v", err)
			}
		})
	}
}

// pocEntry assembles one progression of a POC marker segment for an image of
// fewer than 257 components: RSpoc (1), CSpoc (1), LYEpoc (2), REpoc (1),
// CEpoc (1), Ppoc (1) (A.6.6, Table A.32).
func pocEntry(resStart, compStart uint8, layEnd uint16, resEnd, compEnd uint8, order ProgressionOrder) []byte {
	return []byte{resStart, compStart, byte(layEnd >> 8), byte(layEnd), resEnd, compEnd, byte(order)}
}

// withCODProgression sets the progression order of the main COD, the first
// SGcod byte (Table A.14).
func withCODProgression(t *testing.T, cs []byte, order ProgressionOrder) []byte {
	t.Helper()
	pos, _ := mainSegment(t, cs, codestream.COD)
	out := append([]byte(nil), cs...)
	out[pos+4+1] = byte(order)
	return out
}

// TestPOCReplacesTheCODProgression takes codestreams written in one
// progression order, rewrites the COD to claim another, and adds a POC that
// states the real one. A POC overrides the COD's order (A.6.6), so each has to
// decode to the samples of the original; a decoder that reads the COD reads
// the packets in the wrong order, which the control at the end of each case
// establishes is a different decode.
func TestPOCReplacesTheCODProgression(t *testing.T) {
	gray := func(t *testing.T) []byte {
		return refusalEncode(t, refusalGray(48, 40), Options{Lossless: true, NumLayers: 3, ProgressionOrder: RLCP})
	}
	rgba := func(t *testing.T) []byte {
		return refusalEncode(t, refusalRGBA(40, 32), Options{Lossless: true, NumLayers: 2, ProgressionOrder: CPRL})
	}
	for _, c := range []struct {
		name  string
		base  func(*testing.T) []byte
		wrong ProgressionOrder
		poc   func(t *testing.T, cs []byte) []byte
	}{
		// REpoc of 33 and CEpoc of 255 are what an encoder writes for "all of
		// them"; three conformance codestreams do, on images with two
		// resolutions and one component.
		{"one progression in the main header", gray, LRCP, func(t *testing.T, cs []byte) []byte {
			return inMainHeader(t, cs, segment(codestream.POC, pocEntry(0, 0, 3, 33, 255, RLCP)...))
		}},
		{"one progression in the tile-part header", gray, LRCP, func(t *testing.T, cs []byte) []byte {
			return inTilePartHeader(t, cs, 0, segment(codestream.POC, pocEntry(0, 0, 3, 33, 255, RLCP)...))
		}},
		// CEpoc is one byte here and zero stands for 256 (Table A.32).
		{"a component end of zero", gray, LRCP, func(t *testing.T, cs []byte) []byte {
			return inMainHeader(t, cs, segment(codestream.POC, pocEntry(0, 0, 3, 3, 0, RLCP)...))
		}},
		// The second progression names resolutions the first already
		// produced, and adds only what is new, as conformance file p0_07's do.
		{"two progressions that overlap", gray, LRCP, func(t *testing.T, cs []byte) []byte {
			return inMainHeader(t, cs, segment(codestream.POC,
				append(pocEntry(0, 0, 3, 2, 1, RLCP), pocEntry(0, 0, 3, 33, 1, RLCP)...)...))
		}},
		// A tile-part header's POC replaces the main header's.
		{"a tile-part POC over a wrong main-header POC", gray, LRCP, func(t *testing.T, cs []byte) []byte {
			out := inMainHeader(t, cs, segment(codestream.POC, pocEntry(0, 0, 3, 33, 255, CPRL)...))
			out = inMainHeader(t, out, segment(codestream.POC, pocEntry(0, 0, 3, 33, 255, LRCP)...))
			return inTilePartHeader(t, out, 0, segment(codestream.POC, pocEntry(0, 0, 3, 33, 255, RLCP)...))
		}},
		{"progressions split by component", rgba, LRCP, func(t *testing.T, cs []byte) []byte {
			return inMainHeader(t, cs, segment(codestream.POC,
				append(pocEntry(0, 0, 2, 33, 2, CPRL), pocEntry(0, 2, 2, 33, 4, CPRL)...)...))
		}},
		{"progressions that repeat what is already read", rgba, RLCP, func(t *testing.T, cs []byte) []byte {
			var entries []byte
			for i := 0; i < 6; i++ {
				entries = append(entries, pocEntry(0, 0, 2, 33, 255, CPRL)...)
			}
			return inTilePartHeader(t, cs, 0, segment(codestream.POC, entries...))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			base := c.base(t)
			want := planes(t, base)

			// Control: the COD's order matters. Read in the wrong one, the
			// same packets are a different image or no image.
			miscoded := withCODProgression(t, base, c.wrong)
			if got, err := DecodeFloat(bytes.NewReader(miscoded)); err == nil {
				if d, _ := samePlanes(got, want); d == 0 {
					t.Fatal("the control decodes the same in the wrong order; this case cannot tell a POC from none")
				}
			}

			cs := c.poc(t, miscoded)
			requireSame(t, "DecodeFloat", planes(t, cs), want)
			for _, e := range append(append([]entryPoint{}, sampleEntryPoints...), layoutEntryPoints...) {
				if err := e.run(cs); err != nil {
					t.Errorf("%s: %v", e.name, err)
				}
			}
			// The packet index follows the POC too: its addresses are what
			// the progressive decoder places packets by.
			if err := progressiveMatches(cs); err != nil {
				t.Errorf("packet index and progressive decoder: %v", err)
			}
		})
	}
}

// TestPOCFromOpenJPEG decodes a codestream opj_compress wrote with two
// progressions, in a tile-part header and across two tile-parts, over two
// layers and a precinct partition. It is lossless.
func TestPOCFromOpenJPEG(t *testing.T) {
	pix, w, h := readOraclePGM(t, "mixed48x40.pgm")
	cs := readOracle(t, "poc.j2k")
	if !bytes.Contains(cs, []byte{0xFF, 0x5F}) {
		t.Fatal("the fixture holds no POC marker")
	}
	requireOraclePGM(t, "poc.j2k", cs, pix, w, h)
	if err := progressiveMatches(cs); err != nil {
		t.Errorf("packet index and progressive decoder: %v", err)
	}
}

// inTwoParts cuts the one tile-part of a file in two in front of packet k, puts
// the POC in the header of one of them, and sets the COD to another order. With plt
// each has the PLT of its packets.
func inTwoParts(t *testing.T, cs []byte, k int, cod ProgressionOrder, where headerPlace, poc []byte, plt bool) []byte {
	t.Helper()
	idx, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatal(err)
	}
	sot := firstSOT(cs)
	out := append([]byte(nil), withCODProgression(t, cs, cod)[:sot]...)
	for i, part := range [][]packetEntry{idx.entries[:k], idx.entries[k:]} {
		var segments, data []byte
		var lengths []int
		for _, e := range part {
			data, lengths = append(data, e.data...), append(lengths, len(e.data))
		}
		if where == [2]headerPlace{firstTilePart, laterTilePart}[i] {
			segments = segment(codestream.POC, poc...)
		}
		if plt {
			list, err := generatePLT(lengths)
			if err != nil {
				t.Fatal(err)
			}
			segments = append(segments, list...)
		}
		head := joined(cs[sot:sot+12], segments, []byte{0xFF, 0x93})
		binary.BigEndian.PutUint32(head[6:], uint32(len(head)+len(data)))
		head[10], head[11] = byte(i), 2
		out = joined(out, head, data)
	}
	return joined(out, eocMarker)
}

// TestAPOCBehindPacketsIsIndexedByNoReader: A.6.6 has the first POC of a tile in
// its first tile-part header. A decode has every header of a tile before it reads a
// packet and reads a file with it in the second, as opj_decompress 2.5.4 does. The
// packet index had walked the first tile-part in the order of the COD by then: its
// addresses were of other packets, with no error, or it called the file cut short.
// What reads packets refuses it, and the decodes read it to the source's samples.
func TestAPOCBehindPacketsIsIndexedByNoReader(t *testing.T) {
	readsPackets := map[string]bool{"BuildPacketIndex": true, "ExtractPackets": true, "ProgressiveDecoder fed every packet": true}
	poc := readOracle(t, "poc.j2k")
	pix, w, h := readOraclePGM(t, "mixed48x40.pgm")
	sot := firstSOT(poc)
	entries := append([]byte(nil), poc[sot+12+4:sot+12+4+14]...)
	bare := splice(poc, sot+12, 18, nil)
	if poc[sot+13] != 0x5F || bare[sot+12] != 0xFF || bare[sot+13] != 0x93 {
		t.Fatal("poc.j2k has more or less in its first tile-part header than a POC of two entries")
	}
	binary.BigEndian.PutUint32(bare[sot+6:], binary.BigEndian.Uint32(bare[sot+6:])-18)
	in := func(cs []byte, where headerPlace, entries ...byte) []byte {
		return putIn(t, cs, where, segment(codestream.POC, entries...))
	}

	// A file with SOP segments whose COD has another order than its packets: the
	// first tile-part is misread before the POC is come to.
	sops := oracleFile(t, "layers-tpr-RPCL.j2k")
	inOrder := pocEntry(0, 0, 0xFFFF, 33, 255, RPCL)
	miscoded := withCODProgression(t, sops, LRCP)

	// The tile with a first tile-part that has no packet, and the POC in its
	// second: it is in front of every packet.
	noPacket := append(append([]byte(nil), poc[sot:sot+12]...), 0xFF, 0x93)
	binary.BigEndian.PutUint32(noPacket[6:], uint32(len(noPacket)))
	behindNone := splice(poc, sot, 0, noPacket)
	for p, i := sot, byte(0); behindNone[p+1] == 0x90; i++ {
		behindNone[p+10], behindNone[p+11] = i, 3
		p += int(binary.BigEndian.Uint32(behindNone[p+6:]))
	}

	// Six packets of three components in two resolutions. In front of the last,
	// the order of the COD has others of the same form: the progressive decoder
	// returned 562 of 576 samples wrong and no error. The first is the same in both
	// orders, so with that alone in front the index was right, and the file is as
	// much at odds with A.6.6.
	rgb := oracleFile(t, "depth5-rgb.j2k")
	whole := pocEntry(0, 0, 1, 33, 255, LRCP)
	split := func(k int, where headerPlace, plt bool) []byte { return inTwoParts(t, rgb, k, CPRL, where, whole, plt) }

	for _, c := range []struct {
		name     string
		of, file []byte
		refused  bool
	}{
		{"packets of the same form", rgb, split(5, laterTilePart, false), true},
		{"packets of the same form, with PLT", rgb, split(5, laterTilePart, true), true},
		{"a packet that is first in both orders", rgb, split(1, laterTilePart, false), true},
		{"a packet that is first in both orders, with PLT", rgb, split(1, laterTilePart, true), true},
		{"in two tile-parts, the POC in the first", rgb, split(5, firstTilePart, false), false},
		{"in two tile-parts with PLT, the POC in the first", rgb, split(5, firstTilePart, true), false},
		{"the POC in the second tile-part header", poc, in(bare, laterTilePart, entries...), true},
		{"the first progression in the main header", sops, in(in(sops, mainHeader, inOrder...), laterTilePart, inOrder...), true},
		{"packets misread before the POC", sops, in(miscoded, laterTilePart, inOrder...), true},
		{"a progression in each header", poc, in(in(bare, firstTilePart, entries[:7]...), laterTilePart, entries[7:]...), false},
		{"every progression in the first, and again in the second", poc, in(poc, laterTilePart, entries...), false},
		{"no packet in front of the POC", poc, behindNone, false},
	} {
		if &c.of[0] == &poc[0] {
			requireOraclePGM(t, c.name, c.file, pix, w, h)
		} else {
			requireSame(t, c.name, planes(t, c.file), planes(t, c.of))
		}
		for _, tol := range []Tolerance{Strict, Tolerant} {
			img, err := DecodeFloatConfig(bytes.NewReader(c.file), &Config{Tolerance: tol})
			if err != nil {
				t.Errorf("%s, %v: %v", c.name, tol, err)
				continue
			}
			requireSame(t, c.name, img, planes(t, c.of))
			func() {
				SetDefaultTolerance(tol)
				defer SetDefaultTolerance(0)
				for _, e := range append(append([]entryPoint(nil), sampleEntryPoints...), layoutEntryPoints...) {
					err := e.run(c.file)
					if !c.refused || !readsPackets[e.name] {
						if err != nil {
							t.Errorf("%s, %v: %s: %v", c.name, tol, e.name, err)
						}
						continue
					}
					if err == nil || !strings.Contains(err.Error(), "its first POC is in the header of tile-part 1") || !strings.Contains(err.Error(), "A.6.6") ||
						errors.Is(err, ErrTruncated) || errors.Is(err, ErrUnsupportedFeature) {
						t.Errorf("%s, %v: %s: %v, want it malformed by A.6.6", c.name, tol, e.name, err)
					}
				}
				if _, err := DecodeMetadata(bytes.NewReader(c.file)); err != nil {
					t.Errorf("%s, %v: DecodeMetadata: %v", c.name, tol, err)
				}
				if c.refused {
					return
				}
				got, err := ExtractPackets(c.file)
				want, wantErr := ExtractPackets(c.of)
				if err != nil || wantErr != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("%s, %v: not the packets of the file it was made from (%v, %v)", c.name, tol, err, wantErr)
				}
			}()
		}
	}
}

// TestPOCWalkOrder pins the order packetWalk visits packets in for a
// POC whose second progression overlaps its first, worked out by hand from
// A.6.6 and B.12.2: two layers, three resolutions, two components, one
// precinct each. The first progression is resolutions 0 and 1 in RLCP; the
// second is everything in LRCP, of which only resolution 2 is new.
func TestPOCWalkOrder(t *testing.T) {
	h := &codestream.Header{ImageWidth: 8, ImageHeight: 8, TileWidth: 8, TileHeight: 8, NumComponents: 2,
		ComponentInfo: []codestream.ComponentInfo{{BitDepth: 7, SubsamplingX: 1, SubsamplingY: 1}, {BitDepth: 7, SubsamplingX: 1, SubsamplingY: 1}}}
	h.CalculateDerivedValues()
	h.CodingStyle.NumDecompositions = 2
	h.CodingStyle.NumLayers = 2
	h.CodingStyle.ProgressionOrder = uint8(CPRL) // ignored: a POC is present
	h.ProgressionOrderChanges = []codestream.ProgressionOrderChange{
		{ResolutionStart: 0, ResolutionEnd: 2, ComponentStart: 0, ComponentEnd: 2, LayerEnd: 2, ProgressionOrder: uint8(RLCP)},
		{ResolutionStart: 0, ResolutionEnd: 33, ComponentStart: 0, ComponentEnd: 0, LayerEnd: 9, ProgressionOrder: uint8(LRCP)},
	}
	type pk struct{ l, r, c, p int }
	want := []pk{
		{0, 0, 0, 0}, {0, 0, 1, 0}, {1, 0, 0, 0}, {1, 0, 1, 0}, // resolution 0, layer by layer
		{0, 1, 0, 0}, {0, 1, 1, 0}, {1, 1, 0, 0}, {1, 1, 1, 0}, // resolution 1
		{0, 2, 0, 0}, {0, 2, 1, 0}, // layer 0 of what is left
		{1, 2, 0, 0}, {1, 2, 1, 0}, // layer 1 of it
	}
	w := newPacketWalk(h, newSampledComponents(h))
	w.moveTo(h, 0)
	var got []pk
	w.each(0, func(l, r, c, p int) bool {
		got = append(got, pk{l, r, c, p})
		return true
	})
	if len(got) != len(want) {
		t.Fatalf("visited %d packets, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("packet %d is %+v, want %+v\n got: %v", i, got[i], want[i], got)
		}
	}

	// A visitor that stops ends the walk at once, in whichever progression.
	n := 0
	w.each(0, func(l, r, c, p int) bool {
		n++
		return n < 3
	})
	if n != 3 {
		t.Errorf("a visitor that stopped at the third packet was called %d times", n)
	}
}

// TestPOCProgressionsThatAddNothingCostNothing gives a small codestream a POC of
// nine thousand progressions that each name the whole tile. The first reads
// every packet and the rest have nothing to add, which is a file A.6.6 allows.
// It was refused, for more looking than its data could pay for.
func TestPOCProgressionsThatAddNothingCostNothing(t *testing.T) {
	base := grayLossless(t)
	want, err := DecodeFloat(bytes.NewReader(base))
	if err != nil {
		t.Fatal(err)
	}
	h, err := parseMainHeader(base)
	if err != nil {
		t.Fatal(err)
	}
	entry := pocEntry(0, 0, 1, 33, 255, ProgressionOrder(h.CodingStyle.ProgressionOrder))
	cs := inMainHeader(t, base, segment(codestream.POC, bytes.Repeat(entry, 9000)...))
	got, err := DecodeFloat(bytes.NewReader(cs))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Components, want.Components) {
		t.Error("it decodes to other samples than the file without the POC")
	}
	with, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatal(err)
	}
	without, err := BuildPacketIndex(base)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(with.AllAddresses(), without.AllAddresses()) {
		t.Error("its index lists other packets than that of the file without the POC")
	}
}

// tilePartRange returns the bytes of the first tile-part of a tile, from its
// SOT marker to the byte before the next one.
func tilePartRange(t *testing.T, cs []byte, tile int) (start, end int) {
	t.Helper()
	p, _ := mainSegment(t, cs, codestream.SOT)
	for p+12 <= len(cs) && cs[p] == 0xFF && cs[p+1] == 0x90 {
		isot := int(binary.BigEndian.Uint16(cs[p+4:]))
		psot := int(binary.BigEndian.Uint32(cs[p+6:]))
		if psot == 0 {
			psot = len(cs) - 2 - p
		}
		if isot == tile {
			return p, p + psot
		}
		p += psot
	}
	t.Fatalf("no tile-part of tile %d", tile)
	return 0, 0
}

// TestTilePartQuantizationIsApplied builds a two-tile codestream whose second
// tile was quantized with other step sizes than the main header declares, and
// says so in its tile-part header — with a QCD in one case and a QCC in the
// other (A.6.4, A.6.5: either overrides the main header for that tile).
//
// It is made from two encodes of one image at different qualities: the main
// header and the first tile of the finer one, then the second tile of the
// coarser one with the coarser one's step sizes in its tile-part header. Each
// tile then has to decode as it does in the codestream it came from.
//
// This is the layout of conformance file p1_04, 63 of whose 64 tiles carry
// their own QCD. The decoder used to read every tile with the main header's,
// which the control here shows to be a different decode.
func TestTilePartQuantizationIsApplied(t *testing.T) {
	img := refusalGray(64, 32)
	tiled := func(quality int) []byte {
		return refusalEncode(t, img, Options{Quality: quality, TileSize: image.Point{X: 32, Y: 32}})
	}
	fine, coarse := tiled(95), tiled(30)
	wantFine, wantCoarse := planes(t, fine), planes(t, coarse)

	// The fine codestream up to its second tile, then the coarse one's second
	// tile-part, then EOC.
	f1, _ := tilePartRange(t, fine, 1)
	c1, c1end := tilePartRange(t, coarse, 1)
	graft := append(append(append([]byte(nil), fine[:f1]...), coarse[c1:c1end]...), 0xFF, 0xD9)

	sameTile := func(got, want *FloatImage, tile int) int {
		differ := 0
		for y := 0; y < 32; y++ {
			for x := tile * 32; x < tile*32+32; x++ {
				if got.Components[0][y*64+x] != want.Components[0][y*64+x] {
					differ++
				}
			}
		}
		return differ
	}

	// Control: without its step sizes the grafted tile is read with the fine
	// ones, and is not the tile that was encoded.
	if d := sameTile(planes(t, graft), wantCoarse, 1); d == 0 {
		t.Fatal("the two qualities quantize the second tile identically; the test cannot tell")
	}

	pos, n := mainSegment(t, coarse, codestream.QCD)
	for name, seg := range map[string][]byte{
		"QCD": coarse[pos : pos+n],
		"QCC": qccFor(0, qcdBody(t, coarse)...),
	} {
		cs := inTilePartHeader(t, graft, 1, seg)
		got := planes(t, cs)
		if d := sameTile(got, wantFine, 0); d != 0 {
			t.Errorf("%s in the second tile's header: %d of 1024 samples of the first tile changed", name, d)
		}
		if d := sameTile(got, wantCoarse, 1); d != 0 {
			t.Errorf("%s in the second tile's header: %d of 1024 samples of that tile differ from the codestream it came from", name, d)
		}
		for _, e := range append(append([]entryPoint{}, sampleEntryPoints...), layoutEntryPoints...) {
			if err := e.run(cs); err != nil {
				t.Errorf("%s: %s: %v", name, e.name, err)
			}
		}
		if err := progressiveMatches(cs); err != nil {
			t.Errorf("%s: progressive decoder: %v", name, err)
		}
	}
}

// TestRPCLWalksImagePositions decodes a codestream opj_compress wrote in RPCL
// order with a precinct partition and two components, the second subsampled
// 2x1. Its first component is (3x + y) mod 256 and its second (5x + 7y) mod
// 256 on its own grid, coded without loss.
//
// RPCL puts position outside component, and the position is one in the image
// (B.12.1.3): the luma component has four precincts across at full resolution
// and the chroma one two, each covering twice the width, so the order is Y0
// C0, Y1, Y2 C1, Y3. Walking the precinct index instead gives Y0 C0, Y1 C1,
// Y2, Y3, and decoded 839 of these 2048 samples wrong.
func TestRPCLWalksImagePositions(t *testing.T) {
	cs := readOracle(t, "rpcl-subsampled.j2k")
	got := planes(t, cs)
	const w, h = 64, 16
	if got.Width != w || got.Height != h || len(got.Components) != 2 {
		t.Fatalf("decoded as %dx%d with %d components", got.Width, got.Height, len(got.Components))
	}
	differ := 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			// The second component's samples each cover two reference-grid
			// columns (A.5.1).
			if got.Components[0][y*w+x] != float32((x*3+y)%256) {
				differ++
			}
			if got.Components[1][y*w+x] != float32(((x/2)*5+y*7)%256) {
				differ++
			}
		}
	}
	if differ != 0 {
		t.Errorf("%d of %d samples differ from the planes the codestream was losslessly encoded from", differ, 2*w*h)
	}
	if _, err := BuildPacketIndex(cs); err != nil {
		t.Errorf("BuildPacketIndex: %v", err)
	}
}

// TestDequantizationUsesEachComponentsPrecision edits the SIZ of an
// irreversible four-component codestream so that its last component declares
// twelve bits, and decodes the other three.
//
// A subband's step size is relative to the dynamic range of its own component
// (E.1.1.1, Equation E-3). The dequantizer used the widest component's for
// every component, so widening one scaled the coefficients of all the others
// by sixteen: measured against OpenJPEG on an OpenJPEG-written file edited the
// same way, every sample of the eight-bit components was wrong, by up to 1927.
// The first three components here have nothing changed about them and have to
// decode exactly as before.
func TestDequantizationUsesEachComponentsPrecision(t *testing.T) {
	base := refusalEncode(t, refusalRGBA(40, 32), Options{Quality: 90})
	siz, _ := mainSegment(t, base, codestream.SIZ)
	cs := append([]byte(nil), base...)
	ssiz := siz + 4 + 2 + 32 + 2 + 3*3 // Ssiz of component 3; see Table A.9
	if cs[ssiz] != 7 {
		t.Fatalf("component 3 declares Ssiz %d, expected 7", cs[ssiz])
	}
	cs[ssiz] = 11

	want, got := planes(t, base), planes(t, cs)
	for c := 0; c < 3; c++ {
		differ := 0
		for i, v := range got.Components[c] {
			if v != want.Components[c][i] {
				differ++
			}
		}
		if differ != 0 {
			t.Errorf("component %d: %d of %d samples changed when component 3 was declared twelve bits wide",
				c, differ, len(got.Components[c]))
		}
	}
	// The widened component is the same coefficients against a range sixteen
	// times as large, so the same image scaled by sixteen about mid-range.
	for i, v := range got.Components[3] {
		scaled := (want.Components[3][i]-128)*16 + 2048
		if d := v - scaled; d < -8 || d > 8 {
			t.Fatalf("component 3 sample %d: got %v, want about %v", i, v, scaled)
		}
	}
}

// TestProgressiveDecoderReadsLayersInOrder feeds the progressive decoder
// codestreams of several quality layers: one this library wrote, in three,
// and one opj_compress wrote, in two, where a code-block may first appear in
// the second.
//
// Every layer after a precinct's first is read against the state the earlier
// ones left, and a code-block's first appearance is coded against the layer
// it happens in (B.10). The decoder used to read each packet as if it were a
// first: fed every packet, it reconstructed nearly every sample wrong. Now a
// precinct's packets are read in layer order, as far as they run without a
// gap.
func TestProgressiveDecoderReadsLayersInOrder(t *testing.T) {
	for name, cs := range map[string][]byte{
		"three layers from this library": refusalEncode(t, refusalGray(48, 40), Options{Lossless: true, NumLayers: 3}),
		"two layers from OpenJPEG":       readOracle(t, "poc.j2k"),
	} {
		pkts, err := ExtractPackets(cs)
		if err != nil {
			t.Fatal(err)
		}
		numLayers := 0
		for _, p := range pkts {
			numLayers = max(numLayers, int(p.Address.Layer)+1)
		}
		reconstruct := func(keep func(layer int) bool) *FloatImage {
			pd, err := NewProgressiveDecoderFromCodestream(cs)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range pkts {
				if keep(int(p.Address.Layer)) {
					pd.FeedPacket(p)
				}
			}
			img, err := pd.Reconstruct()
			if err != nil {
				t.Fatal(err)
			}
			return img
		}
		layers := func(n int) *FloatImage {
			img, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{QualityLayers: n})
			if err != nil {
				t.Fatal(err)
			}
			return img
		}

		full := planes(t, cs)
		if d, _ := samePlanes(layers(1), full); d == 0 {
			t.Fatalf("%s: one layer decodes to the same samples as all of them; the codestream does not exercise layers", name)
		}
		requireSame(t, name+": every packet", reconstruct(func(int) bool { return true }), full)
		for n := 1; n < numLayers; n++ {
			requireSame(t, name+": the first "+strconv.Itoa(n)+" layer(s)",
				reconstruct(func(l int) bool { return l < n }), layers(n))
		}
		// The last layer cannot be read without the ones before it, so it
		// waits, and the reconstruction is that of the first layer alone.
		requireSame(t, name+": the first and last layers",
			reconstruct(func(l int) bool { return l == 0 || (l == numLayers-1 && numLayers > 2) }), layers(1))
	}
}

// TestProgressiveDecoderPlacesClippedCodeBlocks feeds the progressive decoder
// a codestream whose precincts are narrower than its code-blocks, so that the
// code-block partition is clipped to them (B.7). The decoder used to place
// every block by the declared width rather than the clipped one.
func TestProgressiveDecoderPlacesClippedCodeBlocks(t *testing.T) {
	cs := refusalEncode(t, refusalGray(48, 40), Options{
		Lossless:      true,
		PrecinctSizes: []PrecinctSize{{WidthExp: 4, HeightExp: 4}},
	})
	idx, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatal(err)
	}
	if idx.Len() <= 3 {
		t.Fatalf("the codestream holds %d packets; it has no precinct partition to speak of", idx.Len())
	}
	if err := progressiveMatches(cs); err != nil {
		t.Error(err)
	}
}
