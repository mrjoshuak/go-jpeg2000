package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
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
				for _, n := range lens {
					part.lens = append(part.lens, int(n))
				}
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

// TestPLTOfReleases159To1512IsRead reads two files release v1.5.12 of this
// library wrote with SOP and PLT (testdata/README), whose lengths leave the
// SOP segments out: 36 bytes short of the data for the six packets of the
// first one's first tile. They are told from a file written to the standard
// by their own bytes and read as what they are. Before, the index of the
// first covered 1,444 of its 1,546 bytes of packets with 4 of its 17 packets
// where they are, and the progressive decoder returned 1,912 of 1,920
// samples other than the full decode's.
func TestPLTOfReleases159To1512IsRead(t *testing.T) {
	src, w, h := readOraclePGM(t, "mixed48x40.pgm")
	for _, name := range []string{"v1.5.12-sop-plt.j2k", "v1.5.12-sop-plt-ht.j2c"} {
		cs := readFixture(t, "releases", name)
		short := 0
		for _, part := range pltParts(t, cs) {
			sum := 0
			for _, n := range part.lens {
				sum += n
			}
			if want := part.end - part.start - 6*len(part.lens); sum != want {
				t.Fatalf("%s: a tile-part's lengths add up to %d; in the form this test is about they are six short a packet, %d", name, sum, want)
			}
			short += 6 * len(part.lens)
		}
		if short == 0 {
			t.Fatalf("%s lists no packet", name)
		}
		full := requireIndexIsThePackets(t, name, cs)
		if full.Width != w || full.Height != h {
			t.Fatalf("%s: decoded as %dx%d", name, full.Width, full.Height)
		}
		for i, v := range full.Components[0] {
			if v != float32(src[i]) {
				t.Fatalf("%s: sample %d is %v, the source has %d", name, i, v, src[i])
			}
		}
	}
}

// TestPLTOnTheData works the judgement on lengths and bytes made up for it:
// three packets of 10, 20 and 30 bytes of body, each behind an SOP segment,
// in a tile whose earlier tile-parts held five packets; and the same three
// with a segment in front of the first only, which a file written to the
// standard may have (A.8.1: "each packet in any given tile-part may or may
// not be appended with an SOP marker segment").
//
// A file cut short is judged on the bytes it still has, and the cases say
// where that goes. Two of them were got wrong while the sum of the lengths
// was asked before the bytes: a file of the old form cut where its lengths
// as written add up to what is left was read as written, every packet after
// the first six bytes early for each SOP; and a file to the standard with a
// segment in front of the first packet only, cut in the six bytes after
// where a second segment would be in the old form, was read as the old form,
// its first packet six bytes too long.
func TestPLTOnTheData(t *testing.T) {
	const first = 5
	body := []int64{10, 20, 30}
	var data, firstOnly []byte
	for k, n := range body {
		sop := []byte{0xFF, 0x91, 0x00, 0x04, 0x00, byte(first + k)}
		data = append(data, sop...)
		data = append(data, bytes.Repeat([]byte{byte(0x40 + k)}, int(n))...)
		if k == 0 {
			firstOnly = append(firstOnly, sop...)
		}
		firstOnly = append(firstOnly, bytes.Repeat([]byte{byte(0x40 + k)}, int(n))...)
	}
	standard := []int64{16, 26, 36}
	some := []int64{16, 20, 30} // the lengths of firstOnly, to the standard
	same := func(a, b []int64) bool { return fmt.Sprint(a) == fmt.Sprint(b) }

	for _, c := range []struct {
		name  string
		lens  []int64
		data  []byte
		first int
		sop   bool
		want  []int64
	}{
		{"to the standard", standard, data, first, true, standard},
		{"the SOP left out", body, data, first, true, standard},
		{"the SOP left out, the file cut inside the last packet", body, data[:len(data)-12], first, true, standard},
		{"the SOP left out, the file cut where the lengths as written add up to what is left", body, data[:60], first, true, standard},
		{"the SOP left out, the file cut inside the second packet", body, data[:30], first, true, standard},
		{"the SOP left out, the file cut after the second packet's SOP", body, data[:22], first, true, standard},
		{"to the standard, the file cut inside the second packet", standard, data[:30], first, true, standard},
		{"to the standard, the file cut inside the first packet", standard, data[:9], first, true, standard},
		{"the SOP left out, and SOP not in use", body, data, first, false, body},
		{"six short of the data, and the segments not numbered from the tile's count", body, data, 0, true, body},
		{"one packet, the SOP left out", body[:1], data[:16], first, true, standard[:1]},
		{"one packet, to the standard", standard[:1], data[:16], first, true, standard[:1]},
		{"a list of two for three packets, to the standard", standard[:2], data, first, true, standard[:2]},
		{"a list of two for three packets, the SOP left out", body[:2], data, first, true, standard[:2]},
		{"no lengths", nil, data, first, true, nil},
		{"lengths and no data", body, nil, first, true, body},

		{"to the standard, an SOP on the first packet only", some, firstOnly, first, true, some},
		{"the same, cut where a second SOP would end in the old form", some, firstOnly[:28], first, true, some},
		{"the same, cut one byte before that", some, firstOnly[:27], first, true, some},
		{"the same, cut where a second SOP would begin in the old form", some, firstOnly[:22], first, true, some},

		// What the bytes that are left do not say. The second packet's SOP is
		// not all there, and the lengths are read as written.
		{"the SOP left out, the file cut one byte short of the second packet's whole SOP", body, data[:21], first, true, body},
		{"the SOP left out, nothing left but the first packet", body, data[:16], first, true, body},
		{"the SOP left out, nothing left but the first SOP", body, data[:8], first, true, body},
		{"one packet, the SOP left out, the file cut inside it", body[:1], data[:12], first, true, body[:1]},
	} {
		if got := pltOnTheData(c.lens, c.data, c.first, c.sop); !same(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// TestAPLTLengthAtTheEndOfItsRangeIsNamedAsItIs changes one length of the file of
// release v1.5.12, whose lengths leave the SOP segments out, to the largest a
// reader takes, 2^31-1, and to the two around 2^31-6, from which the length with
// its segment is more than 2^31-1. Every decode has to name that sum, and one that
// is tolerant to list what is wrong and no more: with the file cut in the packet,
// that is the cut, which the length does not contradict.
func TestAPLTLengthAtTheEndOfItsRangeIsNamedAsItIs(t *testing.T) {
	cs := readFixture(t, "releases", "v1.5.12-sop-plt.j2k")
	part := pltParts(t, cs)[0]
	third := part.lens[0] + part.lens[1] + 2*sopSegmentLen // where packet 2 begins in the data
	sot := firstSOT(cs)
	src, _, _ := readOraclePGM(t, "mixed48x40.pgm")

	for _, c := range []struct {
		iplt [5]byte // T.800 Table A.36
		held string  // the length it gives and the six bytes of the SOP segment
		psot uint32  // the length of the tile-part if its packets were as long as listed
	}{
		{[5]byte{0x87, 0xFF, 0xFF, 0xFF, 0x79}, "2147483647", 2147484348},
		{[5]byte{0x87, 0xFF, 0xFF, 0xFF, 0x7A}, "2147483648", 2147484349},
		{[5]byte{0x87, 0xFF, 0xFF, 0xFF, 0x7F}, "2147483653", 2147484354},
	} {
		at := sot + 12 + bytes.Index(cs[sot+12:], []byte{0xFF, 0x58})
		iplt := at + 5 + ipltLen(part.lens[0]) + ipltLen(part.lens[1])
		bad := append([]byte(nil), cs[:iplt]...)
		bad = append(append(bad, c.iplt[:]...), cs[iplt+2:]...) // for two bytes
		binary.BigEndian.PutUint16(bad[at+2:], binary.BigEndian.Uint16(bad[at+2:])+3)
		binary.BigEndian.PutUint32(bad[sot+6:], binary.BigEndian.Uint32(bad[sot+6:])+3)

		cut := append([]byte(nil), bad[:part.start+3+third+sopSegmentLen+1]...)
		cutByPsot := append([]byte(nil), cut...)
		binary.BigEndian.PutUint32(cutByPsot[sot+6:], c.psot)

		contradicts := "packet 2 of tile-part 0 is 239 bytes by its header and " + c.held + " by the PLT marker segments"
		const missing = "3 of the 4 tiles are not in the codestream"
		for _, f := range []struct {
			name  string
			cs    []byte
			whole bool
			says  []string // each fault a tolerant decode lists; one that is strict stops at the first
		}{
			{"whole", bad, true, []string{contradicts}},
			{"cut in the packet", cut, false,
				[]string{"tile-part 0 declares 940 bytes, and the codestream holds 291 of them", missing}},
			{"cut in the packet, Psot by the lengths", cutByPsot, false,
				[]string{fmt.Sprintf("tile-part 0 declares %d bytes, and the codestream holds 291 of them", c.psot), missing}},
		} {
			t.Run(c.held+", "+f.name, func(t *testing.T) {
				for _, r := range []struct {
					name string
					read func(*Config) ([]float32, error)
				}{
					{"DecodeConfig", func(cfg *Config) ([]float32, error) {
						img, err := DecodeConfig(bytes.NewReader(f.cs), cfg)
						if err != nil {
							return nil, err
						}
						var out []float32
						for _, v := range img.(*image.Gray).Pix {
							out = append(out, float32(v))
						}
						return out, nil
					}},
					{"DecodeFloatConfig", func(cfg *Config) ([]float32, error) {
						img, err := DecodeFloatConfig(bytes.NewReader(f.cs), cfg)
						if err != nil {
							return nil, err
						}
						return img.Components[0], nil
					}},
				} {
					if _, err := r.read(&Config{Tolerance: Strict}); err == nil || !strings.Contains(err.Error(), f.says[0]) {
						t.Errorf("%s: %v, want it to say %q", r.name, err, f.says[0])
					}
					var report Report
					got, err := r.read(&Config{Tolerance: Tolerant, Report: &report})
					if err != nil {
						t.Fatalf("%s, tolerant: %v", r.name, err)
					}
					listed := len(report.Tolerated) == len(f.says)
					for i := 0; listed && i < len(f.says); i++ {
						listed = strings.Contains(report.Tolerated[i].Error(), f.says[i])
					}
					if !listed {
						t.Errorf("%s, tolerant: the report holds %q, want %q", r.name, report.Tolerated, f.says)
					}
					for i := 0; f.whole && i < len(src); i++ {
						if got[i] != float32(src[i]) {
							t.Fatalf("%s, tolerant: sample %d is %v, the source has %d", r.name, i, got[i], src[i])
						}
					}
				}
			})
		}
	}
}

// sopOnSome returns a codestream that says what cs says with an SOP segment
// in front of only the packets keep picks, by tile-part and by the packet's
// place in it. The standard allows it: "If SOP marker segments are allowed
// (by signalling in the COD marker segment, see A.6.1), each packet in any
// given tile-part may or may not be appended with an SOP marker segment.
// However, whether or not the SOP marker segment is used, the count in the
// Nsop is incremented for each packet" (ISO/IEC 15444-1 A.8.1). So the
// segments that stay keep their numbers, the COD goes on saying SOP may be
// used, and each PLT length counts a segment where there is one.
//
// cs has to be what OpenJPEG writes: no TLM, one PLT segment a tile-part
// whose lengths add up to its data, every packet on an SOP.
func sopOnSome(t *testing.T, cs []byte, keep func(part, packet int) bool) []byte {
	t.Helper()
	p := firstSOT(cs)
	if !bytes.Equal(stripLengthMarkers(t, cs)[:p], cs[:p]) {
		t.Fatal("the main header has a TLM, which would go stale")
	}
	out := append([]byte{}, cs[:p]...)
	for part := 0; p+12 <= len(cs) && binary.BigEndian.Uint16(cs[p:]) == uint16(codestream.SOT); part++ {
		psot := int(binary.BigEndian.Uint32(cs[p+6:]))
		end := p + psot
		if psot == 0 {
			end = len(cs) - 2
		}
		tp := append([]byte{}, cs[p:p+12]...)
		pltAt := -1
		var lens []int
		q := p + 12
		for binary.BigEndian.Uint16(cs[q:]) != uint16(codestream.SOD) {
			n := 2 + int(binary.BigEndian.Uint16(cs[q+2:]))
			if binary.BigEndian.Uint16(cs[q:]) != uint16(codestream.PLT) {
				tp = append(tp, cs[q:q+n]...)
			} else if pltAt >= 0 {
				t.Fatal("a tile-part with two PLT segments")
			} else {
				pltAt = len(tp)
				for v, b := 0, cs[q+5:q+n]; len(b) > 0; b = b[1:] {
					if v = v<<7 | int(b[0]&0x7F); b[0]&0x80 == 0 {
						lens, v = append(lens, v), 0
					}
				}
			}
			q += n
		}
		data := cs[q+2 : end]
		var body []byte
		plt := []byte{0xFF, 0x58, 0, 0, 0}
		for k, n := range lens {
			if n < 6 || n > len(data) || !bytes.Equal(data[:4], []byte{0xFF, 0x91, 0x00, 0x04}) {
				t.Fatalf("tile-part %d: packet %d does not begin on an SOP", part, k)
			}
			pkt := data[:n]
			data = data[n:]
			if !keep(part, k) {
				pkt = pkt[6:]
			}
			body = append(body, pkt...)
			// Iplt: seven bits a byte, the most significant first, the high
			// bit set on every byte but the last (A.7.3, Table A.36).
			for shift := 28; shift > 0; shift -= 7 {
				if len(pkt)>>shift != 0 {
					plt = append(plt, byte(len(pkt)>>shift)&0x7F|0x80)
				}
			}
			plt = append(plt, byte(len(pkt))&0x7F)
		}
		if pltAt < 0 || len(data) != 0 {
			t.Fatalf("tile-part %d: no PLT, or one that does not add up to its data", part)
		}
		binary.BigEndian.PutUint16(plt[2:], uint16(len(plt)-2))
		tp = append(tp[:pltAt], append(plt, tp[pltAt:]...)...)
		tp = append(append(tp, 0xFF, 0x93), body...)
		if psot != 0 {
			binary.BigEndian.PutUint32(tp[6:], uint32(len(tp)))
		}
		out = append(out, tp...)
		p = end
	}
	return append(out, cs[p:]...)
}

// requireCutsAreThePackets indexes every prefix of cs from its first
// tile-part on, each one a file cut short, with a tolerant index. Each packet
// it lists has to be the same packet of the whole file, in the same place in
// the list, or have no bytes: an index that took the lengths of a cut file
// for the other form hands out other bytes.
func requireCutsAreThePackets(t *testing.T, what string, cs []byte) {
	t.Helper()
	whole, err := ExtractPackets(cs)
	if err != nil {
		t.Fatalf("%s: ExtractPackets: %v", what, err)
	}
	SetDefaultTolerance(Tolerant)
	defer SetDefaultTolerance(0)
	for c := firstSOT(cs) + 2; c <= len(cs); c++ {
		got, err := ExtractPackets(cs[:c])
		if err != nil {
			t.Fatalf("%s cut to %d bytes: %v", what, c, err)
		}
		if len(got) > len(whole) {
			t.Fatalf("%s cut to %d bytes: %d packets, and the whole file has %d", what, c, len(got), len(whole))
		}
		for i, p := range got {
			if p.Address != whole[i].Address || (len(p.Data) != 0 && !bytes.Equal(whole[i].Data, p.Data)) {
				t.Fatalf("%s cut to %d bytes: packet %d (%v) is %d bytes that are not the whole file's %d",
					what, c, i, p.Address, len(p.Data), len(whole[i].Data))
			}
		}
	}
}

// TestPLTFormIsToldAtEveryCut cuts files of both forms at every byte and
// holds the index of each prefix to the index of the whole file. Which form
// a tile-part's lengths are in is judged from its bytes (pltOnTheData), and
// a cut takes bytes away, so this is where a judgement goes wrong.
//
// To the standard: OpenJPEG's file; that file with an SOP segment in front
// of some packets only, three ways, which A.8.1 allows and which
// opj_decompress 2.5.4 decodes to the source, warning "Expected SOP marker";
// and this library's own files. Of the old form: the two files release
// v1.5.12 wrote.
//
// The whole of each file with SOP on some packets is held first to what does
// not come from its PLT: the index built by reading the packets with the
// length markers taken out, and the source image, through the progressive
// decoder. The full decoder is not asked, because it gets the file with an
// SOP on every other packet wrong (defect 73).
func TestPLTFormIsToldAtEveryCut(t *testing.T) {
	src, w, h := readOraclePGM(t, "mixed48x40.pgm")
	opj := readOracle(t, "sop-plt.j2k")
	files := map[string][]byte{"OpenJPEG's file": opj}
	for name, keep := range map[string]func(part, packet int) bool{
		"an SOP on the first packet of a tile-part only": func(_, k int) bool { return k == 0 },
		"an SOP on every other packet":                   func(_, k int) bool { return k%2 == 0 },
		"no SOP in every other tile-part":                func(part, _ int) bool { return part%2 == 0 },
	} {
		cs := sopOnSome(t, opj, keep)
		files["OpenJPEG's file with "+name] = cs

		idx, err := BuildPacketIndex(cs)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		walked, err := BuildPacketIndex(stripLengthMarkers(t, cs))
		if err != nil {
			t.Fatalf("%s, the length markers taken out: %v", name, err)
		}
		_, _, fromPLT := idx.IndexCost()
		_, _, walkedFromPLT := walked.IndexCost()
		if !fromPLT || walkedFromPLT || idx.Len() != 34 || walked.Len() != 34 {
			t.Fatalf("%s: %d packets from PLT (%v) and %d by reading them (%v); OpenJPEG wrote 34",
				name, idx.Len(), fromPLT, walked.Len(), walkedFromPLT)
		}
		pd, err := NewProgressiveDecoderFromCodestream(cs)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for i, a := range idx.AllAddresses() {
			got, _ := idx.GetPacket(a)
			want, err := walked.GetPacket(a)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("%s: packet %d (%v): PLT gives %d bytes and reading the packet gives %d, or other bytes (%v)",
					name, i, a, len(got), len(want), err)
			}
			if err := pd.FeedPacket(Packet{Address: a, Data: got}); err != nil {
				t.Fatalf("%s: FeedPacket: %v", name, err)
			}
		}
		prog, err := pd.Reconstruct()
		if err != nil || prog.Width != w || prog.Height != h {
			t.Fatalf("%s: Reconstruct: %v", name, err)
		}
		for i, v := range prog.Components[0] {
			if v != float32(src[i]) {
				t.Fatalf("%s: sample %d is %v, the source has %d", name, i, v, src[i])
			}
		}
	}
	for name, cs := range sopPLTEncodes(t) {
		files["this library's, "+name] = cs
	}
	for _, name := range []string{"v1.5.12-sop-plt.j2k", "v1.5.12-sop-plt-ht.j2c"} {
		files[name] = readFixture(t, "releases", name)
	}
	for name, cs := range files {
		requireCutsAreThePackets(t, name, cs)
	}
}

// readFixture reads a file of one of testdata's directories.
func readFixture(t *testing.T, dir, name string) []byte {
	t.Helper()
	d, err := os.ReadFile(filepath.Join("testdata", dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// pltInTwo rewrites every tile-part's one PLT segment as two that list the
// same lengths between them, Zplt 0 and Zplt 1, cut after a completed length
// (A.7.3). With swapped set the segment of Zplt 1 is written first.
func pltInTwo(t *testing.T, cs []byte, swapped bool) []byte {
	t.Helper()
	p := firstSOT(cs)
	out := append([]byte{}, cs[:p]...)
	rewritten := 0
	for p+12 <= len(cs) && binary.BigEndian.Uint16(cs[p:]) == uint16(codestream.SOT) {
		psot := int(binary.BigEndian.Uint32(cs[p+6:]))
		end := p + psot
		if psot == 0 {
			end = len(cs) - 2
		}
		part := append([]byte{}, cs[p:p+12]...)
		q := p + 12
		for binary.BigEndian.Uint16(cs[q:]) != uint16(codestream.SOD) {
			n := 2 + int(binary.BigEndian.Uint16(cs[q+2:]))
			seg := cs[q : q+n]
			q += n
			if binary.BigEndian.Uint16(seg) != uint16(codestream.PLT) {
				part = append(part, seg...)
				continue
			}
			iplt := seg[5:]
			var ends []int
			for i, b := range iplt {
				if b&0x80 == 0 {
					ends = append(ends, i+1)
				}
			}
			if len(ends) < 2 {
				t.Fatalf("a PLT segment of %d lengths cannot be cut in two", len(ends))
			}
			cut := ends[len(ends)/2-1]
			first := append([]byte{0xFF, 0x58, 0, 0, 0}, iplt[:cut]...)
			second := append([]byte{0xFF, 0x58, 0, 0, 1}, iplt[cut:]...)
			binary.BigEndian.PutUint16(first[2:], uint16(len(first)-2))
			binary.BigEndian.PutUint16(second[2:], uint16(len(second)-2))
			if swapped {
				first, second = second, first
			}
			part = append(append(part, first...), second...)
			if psot != 0 {
				binary.BigEndian.PutUint32(part[6:], uint32(psot+5))
			}
			rewritten++
		}
		out = append(append(out, part...), cs[q:end]...)
		p = end
	}
	if rewritten == 0 {
		t.Fatal("no PLT segment to cut in two")
	}
	return append(out, cs[p:]...)
}

// TestPLTSegmentsAreJoinedByZplt: the PLT segments of a tile-part header are
// one list of lengths, and the order of the list is the order of Zplt, not
// the order the segments are written in: "The sequence of (Iplt) parameters
// from this marker segment is concatenated, in the order of increasing Zplt,
// with the sequences of parameters from other marker segments" (ISO/IEC
// 15444-1 A.7.3). The lengths here are OpenJPEG's own, from the file it
// wrote with -SOP -EPH -PLT, each tile-part's list cut into two segments;
// what the index has to find is fixed by the SOP segments in that file.
//
// The index joined the segments as they came. With Zplt 1 written before
// Zplt 0 it put the packets at the lengths of the wrong half, with no error.
func TestPLTSegmentsAreJoinedByZplt(t *testing.T) {
	cs := readOracle(t, "sop-plt.j2k")
	whole := requireIndexIsThePackets(t, "one segment", cs)
	for _, c := range []struct {
		name    string
		swapped bool
	}{{"two segments, Zplt 0 then 1", false}, {"two segments, Zplt 1 then 0", true}} {
		got := requireIndexIsThePackets(t, c.name, pltInTwo(t, cs, c.swapped))
		for i, v := range got.Components[0] {
			if v != whole.Components[0][i] {
				t.Fatalf("%s: sample %d is %v, and %v with the list in one segment", c.name, i, v, whole.Components[0][i])
			}
		}
	}
	// Two segments of one index say nothing about which comes first.
	twice := pltInTwo(t, cs, false)
	p := firstSOT(twice) + 12
	for binary.BigEndian.Uint16(twice[p:]) != uint16(codestream.PLT) {
		p += 2 + int(binary.BigEndian.Uint16(twice[p+2:]))
	}
	p += 2 + int(binary.BigEndian.Uint16(twice[p+2:]))
	if binary.BigEndian.Uint16(twice[p:]) != uint16(codestream.PLT) || twice[p+4] != 1 {
		t.Fatal("the second PLT segment is not where this test put it")
	}
	twice[p+4] = 0
	if _, err := BuildPacketIndex(twice); err == nil {
		t.Error("two PLT segments with Zplt 0 in one tile-part header were indexed with no error")
	}
}
