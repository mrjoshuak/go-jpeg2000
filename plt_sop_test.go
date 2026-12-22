package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"image"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// PLT lengths where the packets have SOP segments in front of them.
//
// A PLT lists "the length of the packets" (ISO/IEC 15444-1 A.7), and a reader
// adds the lengths up to find where each packet is, which is what the marker
// is for. An SOP marker segment "marks the beginning of a packet" (A.8.1), six
// bytes in front of its header. The standard does not say in so many words
// that a length counts those six bytes, but lengths that leave them out do
// not add up to where the packets are, and OpenJPEG, the one reference that
// writes PLT, counts them: in a file of its own with both markers the lengths
// lead from one SOP to the next and add up to the tile-part's data. OpenJPH
// writes neither marker, and neither reference's decoder uses the lengths.
//
// This library left the SOP out, in v1.5.9 to v1.5.12. The index it built
// from its own files then had every packet after the first six bytes early
// for each SOP before it.

// pltPart is one tile-part as the markers describe it: which tile, the
// lengths its PLT segments list in the order of the segments, and where its
// packet data is.
type pltPart struct {
	tile       int
	lens       []int
	start, end int // the data, from after SOD to the end of the tile-part
}

// pltParts walks a codestream's tile-parts by their Psot.
func pltParts(t *testing.T, cs []byte) []pltPart {
	t.Helper()
	var out []pltPart
	p := firstSOT(cs)
	for p+12 <= len(cs) && binary.BigEndian.Uint16(cs[p:]) == uint16(codestream.SOT) {
		part := pltPart{tile: int(binary.BigEndian.Uint16(cs[p+4:]))}
		end := len(cs) - 2
		if psot := int(binary.BigEndian.Uint32(cs[p+6:])); psot != 0 {
			end = p + psot
		}
		q := p + 12
		for binary.BigEndian.Uint16(cs[q:]) != uint16(codestream.SOD) {
			n := int(binary.BigEndian.Uint16(cs[q+2:]))
			if binary.BigEndian.Uint16(cs[q:]) == uint16(codestream.PLT) {
				_, lens, err := parsePLT(cs[q+4 : q+2+n])
				if err != nil {
					t.Fatal(err)
				}
				part.lens = append(part.lens, lens...)
			}
			q += 2 + n
		}
		part.start, part.end = q+2, end
		out = append(out, part)
		p = end
	}
	if len(out) == 0 {
		t.Fatal("no tile-part found")
	}
	return out
}

// requireSOPToSOP fails unless every tile-part's PLT lengths add up to its
// data and lead from one SOP marker segment to the next, each segment
// carrying the number of its packet within its tile (A.8.1: Nsop counts from
// zero in each tile).
func requireSOPToSOP(t *testing.T, what string, cs []byte) (packets int) {
	t.Helper()
	inTile := map[int]int{}
	for i, part := range pltParts(t, cs) {
		if len(part.lens) == 0 && part.end > part.start {
			t.Fatalf("%s: tile-part %d has data and no PLT", what, i)
		}
		pos := part.start
		for k, n := range part.lens {
			want := []byte{0xFF, 0x91, 0x00, 0x04, byte(inTile[part.tile] >> 8), byte(inTile[part.tile])}
			if pos+6 > part.end || !bytes.Equal(cs[pos:pos+6], want) {
				t.Fatalf("%s: tile-part %d (tile %d): the lengths put packet %d at offset %d, which is not the SOP segment numbered %d",
					what, i, part.tile, k, pos, inTile[part.tile])
			}
			pos += n
			inTile[part.tile]++
			packets++
		}
		if pos != part.end {
			t.Fatalf("%s: tile-part %d (tile %d): %d lengths add up to %d bytes, and the tile-part holds %d",
				what, i, part.tile, len(part.lens), pos-part.start, part.end-part.start)
		}
	}
	return packets
}

// stripLengthMarkers returns the codestream without its TLM and PLT marker
// segments, each tile-part's Psot corrected for what was taken out: the same
// packets, found only by reading them.
func stripLengthMarkers(t *testing.T, cs []byte) []byte {
	t.Helper()
	out := append([]byte(nil), cs[:2]...)
	p := 2
	for binary.BigEndian.Uint16(cs[p:]) != uint16(codestream.SOT) {
		n := int(binary.BigEndian.Uint16(cs[p+2:]))
		if binary.BigEndian.Uint16(cs[p:]) != uint16(codestream.TLM) {
			out = append(out, cs[p:p+2+n]...)
		}
		p += 2 + n
	}
	for _, part := range pltParts(t, cs) {
		// The tile-part's own start: back from its data to its SOT.
		sot := bytes.LastIndex(cs[:part.start], []byte{0xFF, 0x90, 0x00, 0x0A})
		at := len(out)
		out = append(out, cs[sot:sot+12]...)
		for q := sot + 12; q < part.start-2; {
			n := int(binary.BigEndian.Uint16(cs[q+2:]))
			if binary.BigEndian.Uint16(cs[q:]) != uint16(codestream.PLT) {
				out = append(out, cs[q:q+2+n]...)
			}
			q += 2 + n
		}
		out = append(out, cs[part.start-2:part.end]...)
		binary.BigEndian.PutUint32(out[at+6:], uint32(len(out)-at))
	}
	return append(out, 0xFF, 0xD9)
}

// requireIndexIsThePackets holds the packet index of a codestream with SOP and
// PLT to two things that do not come from its PLT: the SOP segments in the
// file, each packet having to begin on the one that carries its number, and
// the index of the same packets with the length markers taken out, which is
// built by parsing every packet header. Then every packet is fed to the
// progressive decoder, which has to return what the full decode does.
func requireIndexIsThePackets(t *testing.T, what string, cs []byte) *FloatImage {
	t.Helper()
	idx, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatalf("%s: BuildPacketIndex: %v", what, err)
	}
	if _, _, fromPLT := idx.IndexCost(); !fromPLT {
		t.Fatalf("%s: the index was not built from the file's PLT", what)
	}
	walked, err := BuildPacketIndex(stripLengthMarkers(t, cs))
	if err != nil {
		t.Fatalf("%s: BuildPacketIndex with the length markers taken out: %v", what, err)
	}
	if _, _, fromPLT := walked.IndexCost(); fromPLT {
		t.Fatalf("%s: the index of the file without PLT says it was built from PLT", what)
	}
	addrs := idx.AllAddresses()
	if len(addrs) == 0 || len(addrs) != walked.Len() {
		t.Fatalf("%s: %d packets from PLT, %d by reading them", what, len(addrs), walked.Len())
	}
	inTile := map[uint16]int{}
	covered := 0
	for i, a := range addrs {
		got, _ := idx.GetPacket(a)
		want, err := walked.GetPacket(a)
		if err != nil {
			t.Fatalf("%s: packet %v is not in the index built by reading: %v", what, a, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%s: packet %d (%v): PLT gives %d bytes and reading the packet gives %d, or other bytes",
				what, i, a, len(got), len(want))
		}
		sop := []byte{0xFF, 0x91, 0x00, 0x04, byte(inTile[a.Tile] >> 8), byte(inTile[a.Tile])}
		if len(got) < 6 || !bytes.Equal(got[:6], sop) {
			t.Fatalf("%s: packet %d (%v) does not begin on the SOP segment numbered %d", what, i, a, inTile[a.Tile])
		}
		if r, ok := idx.Range(a); !ok || !bytes.Equal(cs[r.Offset:r.Offset+r.Length], got) {
			t.Fatalf("%s: packet %d (%v): its range in the file is not its bytes", what, i, a)
		}
		inTile[a.Tile]++
		covered += len(got)
	}
	data := 0
	for _, part := range pltParts(t, cs) {
		data += part.end - part.start
	}
	if covered != data {
		t.Fatalf("%s: the packets hold %d bytes and the tile-parts %d", what, covered, data)
	}

	full, err := DecodeFloat(bytes.NewReader(cs))
	if err != nil {
		t.Fatalf("%s: DecodeFloat: %v", what, err)
	}
	pd, err := NewProgressiveDecoderFromCodestream(cs)
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	pkts, err := ExtractPackets(cs)
	if err != nil {
		t.Fatalf("%s: ExtractPackets: %v", what, err)
	}
	for _, p := range pkts {
		if err := pd.FeedPacket(p); err != nil {
			t.Fatalf("%s: FeedPacket: %v", what, err)
		}
	}
	prog, err := pd.Reconstruct()
	if err != nil {
		t.Fatalf("%s: Reconstruct: %v", what, err)
	}
	if differ, total := samePlanes(full, prog); differ != 0 {
		t.Fatalf("%s: %d of %d samples of the progressive reconstruction differ from the full decode", what, differ, total)
	}
	return full
}

// sopPLTEncodes are files this library writes with SOP and PLT, in the ways a
// tile's packets can be laid out.
func sopPLTEncodes(t *testing.T) map[string][]byte {
	t.Helper()
	src, w, h := readOraclePGM(t, "mixed48x40.pgm")
	img := image.NewGray(image.Rect(0, 0, w, h))
	copy(img.Pix, src)
	prec := []PrecinctSize{{WidthExp: 4, HeightExp: 4}, {WidthExp: 4, HeightExp: 4}, {WidthExp: 4, HeightExp: 4}}
	out := map[string][]byte{}
	for name, o := range map[string]Options{
		"Part 1":                         {},
		"Part 1, EPH, precincts":         {EnableEPH: true, PrecinctSizes: prec},
		"Part 1, tiles, precincts":       {TileSize: image.Pt(32, 32), PrecinctSizes: prec},
		"Part 1, a tile-part a level":    {TilePartsPerResolution: true, PrecinctSizes: prec},
		"Part 1, two layers, precincts":  {NumLayers: 2, PrecinctSizes: prec},
		"HT":                             {HighThroughput: true},
		"HT, EPH, tiles, precincts":      {HighThroughput: true, EnableEPH: true, TileSize: image.Pt(32, 32), PrecinctSizes: prec},
		"HT, a tile-part a level, tiles": {HighThroughput: true, TilePartsPerResolution: true, TileSize: image.Pt(32, 32)},
	} {
		o.Format, o.Lossless, o.NumResolutions = FormatJ2K, true, 3
		o.EnableSOP, o.WritePacketLengths = true, true
		var buf bytes.Buffer
		if err := Encode(&buf, img, &o); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out[name] = buf.Bytes()
	}
	return out
}

// TestPLTLengthsLeadFromSOPToSOP reads the bytes. In OpenJPEG's file, written
// with -SOP -EPH -PLT in four tiles and two layers, the lengths of every
// tile-part add up to its data and each packet they point at begins with the
// SOP segment of its number: 34 packets. A file this library writes has to
// have the same property, in each way it lays a tile's packets out.
func TestPLTLengthsLeadFromSOPToSOP(t *testing.T) {
	if n := requireSOPToSOP(t, "OpenJPEG's file", readOracle(t, "sop-plt.j2k")); n != 34 {
		t.Fatalf("OpenJPEG's file lists %d packets, and it holds 34", n)
	}
	for name, cs := range sopPLTEncodes(t) {
		if n := requireSOPToSOP(t, name, cs); n < 3 {
			t.Fatalf("%s: %d packets; the layout has at least one a resolution", name, n)
		}
	}
}

// TestPacketIndexOfSOPAndPLTFilesIsThePackets holds the index, and what the
// progressive decoder makes of the packets it hands out, on OpenJPEG's file
// and on this library's own. OpenJPEG's is the file that says what the index
// has to find: its packets are where its SOP segments are.
func TestPacketIndexOfSOPAndPLTFilesIsThePackets(t *testing.T) {
	requireIndexIsThePackets(t, "OpenJPEG's file", readOracle(t, "sop-plt.j2k"))

	src, w, h := readOraclePGM(t, "mixed48x40.pgm")
	for name, cs := range sopPLTEncodes(t) {
		full := requireIndexIsThePackets(t, name, cs)
		if full.Width != w || full.Height != h || len(full.Components) != 1 {
			t.Fatalf("%s: decoded as %dx%d with %d components", name, full.Width, full.Height, len(full.Components))
		}
		for i, v := range full.Components[0] {
			if v != float32(src[i]) {
				t.Fatalf("%s: sample %d is %v, the source has %d", name, i, v, src[i])
			}
		}
	}
}
