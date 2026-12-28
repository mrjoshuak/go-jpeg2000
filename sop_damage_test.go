package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// Damage inside a tile whose packets have SOP segments (defect 110).

// packetsEmptied returns cs with every packet drop picks made an empty one: its
// SOP segment if it has one, a header of one zero bit (B.10.3), and an EPH
// marker if the file has them. That is a codestream with nothing wrong in it,
// which says what cs says without those packets. A PLT is taken out.
func packetsEmptied(t *testing.T, cs []byte, whole *PacketIndex, drop func(PacketAddress) bool) []byte {
	t.Helper()
	parts, _ := walkCodestream(t, cs)
	begins := map[int]PacketAddress{}
	for _, a := range whole.AllAddresses() {
		r, _ := whole.Range(a)
		begins[r.Offset] = a
	}
	eph := bytes.Contains(cs[parts[0].start:], []byte{0xFF, 0x92})
	out := append([]byte(nil), cs[:parts[0].start]...)
	for _, p := range parts {
		at := len(out)
		data := partData(cs, p)
		out = append(out, cs[p.start:p.start+12]...)
		out = append(out, 0xFF, 0x93)
		for i := data; i < p.start+p.length; {
			a, ok := begins[i]
			if !ok {
				t.Fatalf("no packet begins at %d", i)
			}
			r, _ := whole.Range(a)
			pkt := cs[i : i+r.Length]
			i += r.Length
			if !drop(a) {
				out = append(out, pkt...)
				continue
			}
			if bytes.HasPrefix(pkt, []byte{0xFF, 0x91}) {
				out = append(out, pkt[:6]...)
			}
			out = append(out, 0)
			if eph {
				out = append(out, 0xFF, 0x92)
			}
		}
		binary.BigEndian.PutUint32(out[at+6:], uint32(len(out)-at))
	}
	return append(out, 0xFF, 0xD9)
}

// TestDamageInAFileWithSOPIsRefusedOrLeftOut changes the bytes of files whose
// packets each have an SOP segment, one at a time: its top bit turned, its
// lowest bit, and every bit. Nothing is said to have been changed.
//
// By default a decode that finds its place lost is refused with ErrTruncated, or
// for the value that the change made of one in the header, where none can be so.
// Where the change moves the end of a packet, which a reading that does not look
// at SOP shows (moved), that is every time but one: a last packet of a tile that says it is longer
// than it is looks like a tile truncated as ISO/IEC 15444-1 B.11 allows.
//
// A tolerant decode goes on at the next segment, says so in Report and Resyncs,
// and returns the image of the file with nothing wrong in it in which the
// changed packet and the later ones of its precinct are empty. Where it was
// the segment that was changed, what is lost can be the packet before it or
// some after it as well: it is what stood between them. So it can where the
// packet is a tile-part's last, which no segment ends.
//
// Two kinds of change are not seen, or not where they were made, and are
// counted. One that leaves every packet as long as it was loses no place: a
// changed byte of a code-block is that. An HT code-block can be left one that
// no encoder writes, which the block decoder sees and the packet index, which
// reads no block, does not: those are counted by themselves. And one that leaves this packet as long
// as it was, and changes what the next header of its precinct is read against,
// is found there: the changed packet is in the image. So is one whose segment
// was changed, where what is then read of it ends where it does.
//
// The files are OpenJPEG's, Part 1 in LRCP, in RPCL with tile-parts, and in two
// tiles with tile-parts, and in PCRL and CPRL with segments put in; and
// OpenJPH's, HT, with segments put in, and v1.5.12's. The first Part 1 file and
// the first HT file are changed at every byte of every packet.
func TestDamageInAFileWithSOPIsRefusedOrLeftOut(t *testing.T) {
	for _, f := range []struct {
		what  string
		cs    []byte
		every int
		also  [][2]int // packets, and a byte of each, for underRace
	}{
		{"Part 1 in LRCP", readOracle(t, "layers-prec16-sop-eph.j2k"), 1, [][2]int{{69, 10}}},
		{"HT", withSOPSegments(t, readOracle(t, "ht-placement-rev.j2c")), 1, [][2]int{{0, 52}, {0, 55}, {0, 62}, {0, 64}, {2, 264}, {2, 658}, {2, 676}}},
		{"HT in 340 packets", withSOPSegments(t, readOracle(t, "smallest-precincts.j2c")), 11, [][2]int{{115, 11}, {12, 19}}},
		{"HT of v1.5.12", stripLengthMarkers(t, readFixture(t, "releases", "v1.5.12-sop-plt-ht.j2c")), 2, [][2]int{{1, 82}, {2, 59}, {3, 67}, {10, 18}, {10, 50}, {13, 24}, {13, 46}}},
		{"Part 1 in two tiles and tile-parts", stripLengthMarkers(t, readOracle(t, "tpl-plt-sop-tiles.j2k")), 3, [][2]int{{55, 12}}},
		{"Part 1 in RPCL and tile-parts", readOracle(t, "layers-tpr-RPCL.j2k"), 5, nil},
		{"Part 1 in PCRL", withSOPSegments(t, readOracle(t, "layers-c420-PCRL.j2k")), 7, nil},
		{"Part 1 in CPRL", withSOPSegments(t, readOracle(t, "layers-c420-CPRL.j2k")), 7, nil},
	} {
		t.Run(f.what, func(t *testing.T) {
			newSOPDamage(t, f.cs).sweep(t, f.every, f.also)
		})
	}
}

// sopDamage is a file to be changed: its packets in their order, and the
// decodes of the file with some of them empty.
type sopDamage struct {
	cs      []byte
	whole   *PacketIndex
	addrs   []PacketAddress
	emptied map[[2]int]*FloatImage
}

func newSOPDamage(t *testing.T, cs []byte) *sopDamage {
	t.Helper()
	whole, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatal(err)
	}
	return &sopDamage{cs: cs, whole: whole, addrs: whole.AllAddresses(), emptied: map[[2]int]*FloatImage{}}
}

// without returns the decode of the file with packets first to last, and every
// later one of their precincts, empty.
func (s *sopDamage) without(t *testing.T, first, last int) *FloatImage {
	t.Helper()
	k := [2]int{first, last}
	if s.emptied[k] == nil {
		img, err := DecodeFloat(bytes.NewReader(packetsEmptied(t, s.cs, s.whole, func(b PacketAddress) bool {
			for i := max(first, 0); i <= last && i < len(s.addrs); i++ {
				if samePrecinct(s.addrs[i], b) && b.Layer >= s.addrs[i].Layer {
					return true
				}
			}
			return false
		})))
		if err != nil {
			t.Fatal(err)
		}
		s.emptied[k] = img
	}
	return s.emptied[k]
}

// moved returns the first packet that a reading of the changed file's packets,
// one after the other and with no regard to SOP, does not find where the file
// has it, or -1. known is false where it comes to a packet that seems to use a
// feature this package does not implement.
func (s *sopDamage) moved(t *testing.T, bad []byte) (first int, known bool) {
	t.Helper()
	found := map[PacketAddress]PacketRange{}
	parts, _ := walkCodestream(t, bad)
	main, err := parseMainHeader(bad)
	if err != nil {
		t.Fatal(err)
	}
	h, err := imageHeader(main, scopeLayout)
	if err != nil {
		t.Fatal(err)
	}
	for tile := 0; tile < int(h.NumTilesX)*int(h.NumTilesY); tile++ {
		g, _, _, _, _ := headerGrid(h, uint16(tile))
		var mine []wireTilePart
		for _, p := range parts {
			if p.tile == tile {
				mine = append(mine, p)
			}
		}
		at := 0
		r := newPktReader(nil, h)
		refused := false
		referenceWalk(h, tile,
			func(layer, res, comp, prec int) bool {
				for r.pos >= len(r.data) {
					if len(mine) == 0 {
						return false
					}
					at = partData(bad, mine[0])
					r = newPktReader(bad[at:mine[0].start+mine[0].length], h)
					mine = mine[1:]
				}
				from := r.pos
				if err := readPacketInto(r, g, comp, res, prec, layer, true); err != nil && !r.overrun && !r.short {
					refused = true
					return false
				}
				if r.overrun || r.short {
					return false
				}
				found[PacketAddress{Tile: uint16(tile), Resolution: uint8(res), Layer: uint16(layer), Component: uint8(comp), Precinct: uint16(prec)}] =
					PacketRange{Offset: at + from, Length: r.pos - from}
				return true
			})
		if refused {
			return -1, false
		}
	}
	for i, a := range s.addrs {
		if want, _ := s.whole.Range(a); found[a] != want {
			return i, true
		}
	}
	return -1, true
}

// requireIndex holds the packet index of a changed file to what a decode finds:
// by default it is refused where the decode is, and a tolerant one has no
// packet where the file does not have one. A damaged code-block is not where a
// packet is, and the index has every packet of such a file.
func (s *sopDamage) requireIndex(t *testing.T, what string, bad []byte, strictErr error) {
	t.Helper()
	_, err := BuildPacketIndex(bad)
	_, extractErr := ExtractPackets(bad)
	if damagedBlock(strictErr) {
		strictErr = nil
	}
	if errors.Is(strictErr, ErrTruncated) != errors.Is(err, ErrTruncated) || (err == nil) != (extractErr == nil) {
		t.Fatalf("%s: BuildPacketIndex returned %v, and ExtractPackets %v; a decode, %v", what, err, extractErr, strictErr)
	}
	var idx *PacketIndex
	underTolerantDefault(func() { idx, err = BuildPacketIndex(bad) })
	if err != nil {
		if !errors.Is(err, ErrUnsupportedFeature) {
			t.Fatalf("%s: tolerant BuildPacketIndex: %v", what, err)
		}
		return
	}
	for _, a := range idx.AllAddresses() {
		got, ok := idx.Range(a)
		if want, _ := s.whole.Range(a); ok && got != want {
			t.Fatalf("%s: a tolerant index has packet %+v at %+v; the file has it at %+v", what, a, got, want)
		}
	}
}

// damagedBlock reports whether err is that of an HT code-block whose bytes are
// not those of one.
func damagedBlock(err error) bool {
	return err != nil && strings.Contains(err.Error(), "an HT code-block is damaged")
}

// lostPlace reports whether err is one for a packet that is not what it was: its
// place lost, or a value in its header that no codestream can hold, which a
// changed bit can make of a length (packetValueError) and which is found first.
func lostPlace(err error) bool { return errors.Is(err, ErrTruncated) || isPacketValue(err) }

// lastOfTile reports whether packet k is its tile's last.
func (s *sopDamage) lastOfTile(k int) bool {
	for _, a := range s.addrs[k+1:] {
		if a.Tile == s.addrs[k].Tile {
			return false
		}
	}
	return true
}

// underRace picks the changes made under the race detector, which is some
// twenty times slower. They are in the first packet, the second and three or
// four more spread over the file, and the last of each tile-part in its first
// half: the first byte of the segment, both of its number, and the nine after
// it, where the header is. Each of those bytes is changed in one of the three
// ways, another at the next byte, and those named in the table in all three.
// Together they reach every statement of the module that the whole sweep does,
// which is how they were chosen: the coverage profiles of the two were compared
// (go test -coverpkg=./... -coverprofile), and changes added until nothing was
// missing.
func (s *sopDamage) underRace(k, i int) bool {
	spread := max(2, len(s.addrs)/4)
	return (k == 0 || k%spread == 1 || k < len(s.addrs)/2 && s.lastOfPart(k)) &&
		(i == 0 || i >= 4 && i <= sopSegmentLen+8)
}

func (s *sopDamage) sweep(t *testing.T, every int, also [][2]int) {
	var changes, silent, truncated, found, late, inSegment, unsupported, blocks int
	at := 0
	for k, a := range s.addrs {
		r, _ := s.whole.Range(a)
		for i := 0; i < r.Length; i++ {
			if at++; !underRaceDetector && at%every != 0 || underRaceDetector && !s.underRace(k, i) && !slices.Contains(also, [2]int{k, i}) {
				continue
			}
			for j, x := range []byte{0x80, 0x01, 0xFF} {
				if underRaceDetector && (k+2*i)%3 != j && !slices.Contains(also, [2]int{k, i}) {
					continue
				}
				changes++
				bad := append([]byte(nil), s.cs...)
				bad[r.Offset+i] ^= x
				what := fmt.Sprintf("byte %d of packet %d, %+v, ^%#02x", i, k, a, x)
				strictImg, strictErr := DecodeFloat(bytes.NewReader(bad))
				var report Report
				img, err := DecodeFloatConfig(bytes.NewReader(bad), &Config{Tolerance: Tolerant, Report: &report})
				first, known := s.moved(t, bad)
				s.requireIndex(t, what, bad, strictErr)

				if strictErr == nil {
					if err != nil || len(report.Tolerated) != 0 || !sameImage(img, strictImg) {
						t.Fatalf("%s: a default decode returns no error, and a tolerant one %v, a report of %v, or another image", what, err, report.Tolerated)
					}
					if known && first >= 0 && i >= sopSegmentLen {
						if !s.lastOfTile(first) {
							t.Fatalf("%s: packet %d is not where it was, and Decode returned no error", what, first)
						}
						truncated++
						continue
					}
					silent++
					continue
				}
				if errors.Is(strictErr, ErrUnsupportedFeature) || errors.Is(err, ErrUnsupportedFeature) {
					unsupported++
					continue
				}
				if !lostPlace(strictErr) {
					t.Fatalf("%s: a default decode returned %v; want ErrTruncated, or a value no packet header can give", what, strictErr)
				}
				if damagedBlock(strictErr) {
					// Every packet was read, so there is nothing else to list.
					if err != nil || len(report.Tolerated) == 0 || slices.ContainsFunc(report.Tolerated, func(e error) bool { return !damagedBlock(e) }) {
						t.Fatalf("%s: a tolerant decode returned %v and reported %v; want damaged code-blocks", what, err, report.Tolerated)
					}
					blocks++
					continue
				}
				if err != nil || len(report.Tolerated) == 0 || !lostPlace(report.Tolerated[0]) {
					t.Fatalf("%s: a tolerant decode returned %v and reported %v", what, err, report.Tolerated)
				}
				if i < sopSegmentLen && s.lostAround(t, img, k, k-1, k, k+1) {
					inSegment++
					continue
				}
				if sameImage(img, s.without(t, k, k)) || s.lastOfPart(k) && s.lostAround(t, img, k, k) {
					found++
					continue
				}
				late++
				if known && (first < 0 || first == k || !samePrecinct(a, s.addrs[first])) {
					t.Fatalf("%s: packet %d is the first that is not where it was, and the image is not the one without packet %d and the later ones of its precinct", what, first, k)
				}
			}
		}
	}
	t.Logf("%d changes. Refused by default: %d, tolerated as the file without the packet; %d in a segment; %d found at a later packet of the precinct; %d as a feature not implemented; %d as a damaged code-block. "+
		"Not seen: %d that moved no packet, and %d that look like a truncated tile",
		changes, found, inSegment, late, unsupported, blocks, silent, truncated)
	if found == 0 || inSegment == 0 {
		t.Error("no change was found in a packet, or none in a segment")
	}
}

// lostAround reports whether an image is the one without a run of packets, and
// what depends on them, that begins at one of from and ends within a dozen
// packets after k. What a segment or the end of a tile-part does not end can be
// read as several packets.
func (s *sopDamage) lostAround(t *testing.T, img *FloatImage, k int, from ...int) bool {
	t.Helper()
	for last := k; last <= k+12; last++ {
		for _, first := range from {
			if sameImage(img, s.without(t, first, last)) {
				return true
			}
		}
	}
	return false
}

// lastOfPart reports whether packet k is the last of its tile-part.
func (s *sopDamage) lastOfPart(k int) bool {
	r, _ := s.whole.Range(s.addrs[k])
	end := r.Offset + r.Length
	return binary.BigEndian.Uint16(s.cs[end:]) == 0xFF90 || end == len(s.cs)-2
}

// TestHTRefinementPassesBehindSOPAreStillRefusedByName tells an HT packet that
// has refinement passes from one that says so because it is damaged, by where
// it ends. Each file is one code-block in two layers with an SOP segment in
// front of each packet, the second empty. The first header, by B.10 and with a
// length for each codeword segment as in ojph_precinct.cpp of OpenJPH 0.33.0:
//
//	1, not empty; 1, included; 1, no zero bit-planes; the passes (Table B.4);
//	0, Lblock stays 3; then the lengths
//
// Two passes, 10: a cleanup pass in 001, one byte, and one refinement pass in
// 001. Three, 1100: 001 and, for two passes, four bits, 0001. Four, 1101: three
// placeholder passes and a cleanup pass in five bits, 00001, one byte.
//
// Where the packet is as long as that, the feature is not implemented and both
// decodes say so. A byte longer, it is damaged: a default decode returns
// ErrTruncated, and a tolerant one goes on without it.
func TestHTRefinementPassesBehindSOPAreStillRefusedByName(t *testing.T) {
	for _, c := range []struct {
		what   string
		header []byte
		body   int
	}{
		{"two passes", []byte{0xF0, 0x90}, 2},
		{"three passes", []byte{0xF8, 0x22}, 2},
		{"four passes", []byte{0xFA, 0x08}, 1},
	} {
		for _, extra := range []int{0, 1} {
			s := baseHeader(4, 4)
			s.levels, s.layers, s.style = 0, 2, 0x40
			s.data = append([]byte{0xFF, 0x91, 0, 4, 0, 0}, c.header...)
			s.data = append(s.data, make([]byte, c.body+extra)...)
			s.data = append(s.data, 0xFF, 0x91, 0, 4, 0, 1, 0)
			cs := s.codestream()
			cs[bytes.Index(cs, []byte{0xFF, 0x52})+4] |= 0x02 // Scod: SOP

			_, strictErr := DecodeFloat(bytes.NewReader(cs))
			var report Report
			_, err := DecodeFloatConfig(bytes.NewReader(cs), &Config{Tolerance: Tolerant, Report: &report})
			if extra == 0 {
				if !errors.Is(strictErr, ErrUnsupportedFeature) || !errors.Is(err, ErrUnsupportedFeature) {
					t.Errorf("%s: a default decode returned %v and a tolerant one %v; want both to name the feature", c.what, strictErr, err)
				}
				continue
			}
			if !errors.Is(strictErr, ErrTruncated) || err != nil || len(report.Tolerated) != 1 {
				t.Errorf("%s in a packet a byte too long: a default decode returned %v, and a tolerant one %v with a report of %v",
					c.what, strictErr, err, report.Tolerated)
			}
		}
	}
}

// TestADamagedHalfFileDecodesToFiniteSamples damages OpenJPEG's half-float
// file of eight layers, with an SOP segment put in front of each packet, and
// decodes it tolerantly: at every byte of a packet, changed, which the walk
// goes on from at the next segment, stepping over the later packets of the
// precinct; and cut at every byte, which ends the tile. Every sample of the
// source is finite. A decode without some of its packets is an approximation,
// whose words can pass the largest finite value, and one that did would come
// back as an infinity, a NaN or a value of the other sign. Each way of leaving
// a packet out has to make the decode one that is held to the finite values.
//
// Only decodes that report a loss are asked. Damage that moves no packet is
// not seen, and what it gives is the file's as far as anything can tell.
func TestADamagedHalfFileDecodesToFiniteSamples(t *testing.T) {
	cs := asHalf(t, withSOPSegments(t, readOracle(t, "half-layers.j2k")))
	lost, stepped := 0, 0
	check := func(what string, bad []byte) {
		t.Helper()
		var report Report
		d := newDecoderConfig(bytes.NewReader(bad), &Config{Tolerance: Tolerant, Report: &report})
		img, err := d.decodeHalf(&Config{Tolerance: Tolerant, Report: &report})
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if len(report.Tolerated) == 0 {
			return
		}
		lost++
		if d.resyncs > 0 {
			stepped++
		}
		if !d.partial(nil) || !d.leftOut {
			t.Fatalf("%s: %v was tolerated, and the decode is not taken for an approximation", what, report.Tolerated)
		}
		for i, v := range img.Components[0] {
			if v&0x7C00 == 0x7C00 {
				t.Fatalf("%s: sample %d is %#04x, which is no finite value", what, i, v)
			}
		}
	}
	idx, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatal(err)
	}
	first := 0
	for _, a := range idx.AllAddresses() {
		r, _ := idx.Range(a)
		if first == 0 {
			first = r.Offset
		}
		for i := 0; i < r.Length; i++ {
			if underRaceDetector && i%9 != 0 {
				continue
			}
			bad := append([]byte(nil), cs...)
			bad[r.Offset+i] ^= 0x80
			check(fmt.Sprintf("byte %d of packet %+v changed", i, a), bad)
		}
	}
	changed := lost
	for n := first; n < len(cs)-2; n++ {
		if underRaceDetector && n%9 != 0 {
			continue
		}
		check(fmt.Sprintf("cut to %d bytes", n), cs[:n])
	}
	t.Logf("%d changes that lost a packet, %d of them gone on from at an SOP segment, and %d cuts", changed, stepped, lost-changed)
	if stepped == 0 || lost == changed {
		t.Error("no change was gone on from, or no cut was tolerated")
	}
}

// headerGrid is the precinct grid of one tile by its header alone, with
// nothing built, and the tile's corners.
func headerGrid(h *codestream.Header, tile uint16) (g *precinctGrid, tx0, ty0, tx1, ty1 int) {
	tx0, ty0, tx1, ty1 = h.TileBounds(int(tile)%int(h.NumTilesX), int(tile)/int(h.NumTilesX))
	g = newPrecinctGrid(int(h.NumComponents), h.CodingStyle.NumResolutions(),
		h.CodingStyle.CodeBlockWidth(), h.CodingStyle.CodeBlockHeight(),
		func(c int) (int, int, int, int, bool) {
			ci := h.ComponentInfo[c]
			return ceilDivInt(tx0, int(ci.SubsamplingX)), ceilDivInt(ty0, int(ci.SubsamplingY)),
				ceilDivInt(tx1, int(ci.SubsamplingX)), ceilDivInt(ty1, int(ci.SubsamplingY)), true
		},
		func(r int) (int, int) { return precinctExps(h.CodingStyle, r) })
	return g, tx0, ty0, tx1, ty1
}
