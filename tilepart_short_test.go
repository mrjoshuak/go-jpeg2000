package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"testing"
)

// A tile-part that lost its end and has another of its tile after it (defect
// 106). "The divisions between tile-parts must occur at packet boundaries"
// (ISO/IEC 15444-1 B.11), so such a file is damaged; its lengths agree, and
// the next tile-part's bytes were read as the rest of the cut packet.

// shortenPart returns cs with tile-part i keeping the first keep bytes of its
// data, its Psot corrected, and, with alone set, without the later tile-parts
// of the same tile.
func shortenPart(cs []byte, parts []wireTilePart, i, keep int, alone bool) []byte {
	out := append([]byte(nil), cs[:parts[0].start]...)
	for j, p := range parts {
		if alone && j > i && p.tile == parts[i].tile {
			continue
		}
		at, end := len(out), p.start+p.length
		if j == i {
			end = partData(cs, p) + keep
		}
		out = append(out, cs[p.start:end]...)
		binary.BigEndian.PutUint32(out[at+6:], uint32(len(out)-at))
	}
	return append(out, 0xFF, 0xD9)
}

// partData is where the data of a tile-part begins.
func partData(cs []byte, p wireTilePart) int {
	q := p.start + 12
	for binary.BigEndian.Uint16(cs[q:]) != 0xFF93 {
		q += 2 + int(binary.BigEndian.Uint16(cs[q+2:]))
	}
	return q + 2
}

// TestATilePartThatLostItsEndIsRefused cuts each tile-part that has another
// of its tile after it to every shorter length. By default the decodes and
// the packet functions return ErrTruncated. A tolerant decode returns the
// image of the file whose tile ends at the cut, which B.11 allows and a
// default decode reads, and reports the loss once; a tolerant index holds
// that tile's packets as far as the first that is not whole, and every packet
// of the other tiles.
//
// The files are OpenJPEG's, with PLT, with SOP and with neither, in one tile
// and in two, and OpenJPH's, HT in two tiles (testdata/README).
//
// A cut between two packets leaves a file in which nothing is wrong but the
// packets that are not there, and only PLT or SOP says so. Without them it is
// not told from a file written that way, here or by opj_decompress 2.5.4, and
// those cuts are counted and not judged.
func TestATilePartThatLostItsEndIsRefused(t *testing.T) {
	noPLT := func(cs []byte) []byte { return withoutPLT(t, cs, func(int) bool { return true }) }
	one, two := readOracle(t, "tpl-plt.j2k"), readOracle(t, "tpl-plt-sop-tiles.j2k")
	for _, f := range []struct {
		what string
		cs   []byte
		says bool // whether PLT or SOP tells of a cut between packets
	}{
		{"Part 1", noPLT(one), false},
		{"Part 1 with PLT", one, true},
		{"Part 1 in two tiles with SOP", noPLT(two), true},
		{"Part 1 in two tiles with PLT and SOP", two, true},
		{"HT in two tiles", readOracle(t, "tpr-tiles.j2c"), false},
	} {
		t.Run(f.what, func(t *testing.T) {
			parts, _ := walkCodestream(t, f.cs)
			whole, err := BuildPacketIndex(f.cs)
			if err != nil {
				t.Fatal(err)
			}
			cuts, between := 0, 0
			for i, p := range parts {
				hasNext := false
				for _, q := range parts[i+1:] {
					hasNext = hasNext || q.tile == p.tile
				}
				if !hasNext {
					continue
				}
				data := partData(f.cs, p)
				ends := map[int]bool{data: true}
				for _, a := range whole.AllAddresses() {
					r, _ := whole.Range(a)
					ends[r.Offset+r.Length] = true
				}
				for keep := 0; keep < p.start+p.length-data; keep++ {
					if underRaceDetector && keep%11 != 0 {
						continue
					}
					if ends[data+keep] && !f.says {
						between++
						continue
					}
					cuts++
					what := fmt.Sprintf("tile-part %d of tile %d cut to %d bytes", p.part, p.tile, keep)
					lost := shortenPart(f.cs, parts, i, keep, false)
					requireLostPart(t, what, whole, f.cs, lost, shortenPart(f.cs, parts, i, keep, true), p.tile, data+keep)
				}
			}
			t.Logf("%d cuts, and %d between packets that nothing in the file tells of", cuts, between)
			if cuts == 0 {
				t.Error("no tile-part has another of its tile after it")
			}
		})
	}
}

// requireLostPart holds one file whose tile lost what was at end and after it
// in one of its tile-parts. cs is the whole file, whole its index, and alone
// the file whose tile ends there.
func requireLostPart(t *testing.T, what string, whole *PacketIndex, cs, lost, alone []byte, tile, end int) {
	t.Helper()
	_, decodeErr := Decode(bytes.NewReader(lost))
	_, floatErr := DecodeFloat(bytes.NewReader(lost))
	_, indexErr := BuildPacketIndex(lost)
	_, extractErr := ExtractPackets(lost)
	for entry, err := range map[string]error{
		"Decode": decodeErr, "DecodeFloat": floatErr, "BuildPacketIndex": indexErr, "ExtractPackets": extractErr,
	} {
		if !errors.Is(err, ErrTruncated) {
			t.Fatalf("%s: %s returned %v; want ErrTruncated", what, entry, err)
		}
	}

	var report Report
	got, err := DecodeFloatConfig(bytes.NewReader(lost), &Config{Tolerance: Tolerant, Report: &report})
	if err != nil {
		t.Fatalf("%s: tolerant decode: %v", what, err)
	}
	if len(report.Tolerated) != 1 || !errors.Is(report.Tolerated[0], ErrTruncated) {
		t.Fatalf("%s: the report holds %v; want one ErrTruncated", what, report.Tolerated)
	}
	want, err := DecodeFloat(bytes.NewReader(alone))
	if err != nil {
		t.Fatalf("%s, the tile ended there: %v", what, err)
	}
	if !sameSamples(got.Components[0], want.Components[0]) {
		t.Fatalf("%s: the tolerant decode is not that of the file whose tile ends there", what)
	}

	var packets []Packet
	underTolerantDefault(func() { packets, err = ExtractPackets(lost) })
	if err != nil {
		t.Fatalf("%s: tolerant ExtractPackets: %v", what, err)
	}
	if len(packets) != whole.Len() {
		t.Fatalf("%s: %d packets listed; the headers describe %d", what, len(packets), whole.Len())
	}
	for _, p := range packets {
		r, _ := whole.Range(p.Address)
		held := int(p.Address.Tile) != tile || r.Offset+r.Length <= end
		if held != (len(p.Data) != 0) || held && !bytes.Equal(p.Data, cs[r.Offset:r.Offset+r.Length]) {
			t.Fatalf("%s: packet %+v, %d bytes at %d of the whole file, is listed with %d bytes", what, p.Address, r.Length, r.Offset, len(p.Data))
		}
	}
}
