package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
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
		if alone && p.tile == parts[i].tile {
			out[at+11] = byte(parts[i].part + 1) // TNsot, as a file written so has it
		}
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
// the packet functions return ErrTruncated. A tolerant decode of a file with
// no SOP returns the image of the file whose tile ends at the cut, which B.11
// allows and a default decode reads, and of one with SOP goes on at the next
// segment (requireResumed). It reports the loss once. A tolerant index holds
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
//
// Under the race detector it is every 51st length of each tile-part. Each cut is
// read on one goroutine, in which the detector has nothing to find; what that
// build still holds is that pooled buffers overwritten at their return change no
// answer. Every length is cut to without it.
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
		{"Part 1 in two tiles with PLT and SOP on every other packet", sopOnSome(t, two, func(_, k int) bool { return k%2 == 0 }), true},
		{"HT in two tiles", readOracle(t, "tpr-tiles.j2c"), false},
	} {
		t.Run(f.what, func(t *testing.T) {
			parts, _ := walkCodestream(t, f.cs)
			whole, err := BuildPacketIndex(f.cs)
			if err != nil {
				t.Fatal(err)
			}
			cuts, between, exact := 0, 0, 0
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
					if underRaceDetector && keep%51 != 0 {
						continue
					}
					if ends[data+keep] && !f.says {
						between++
						continue
					}
					cuts++
					what := fmt.Sprintf("tile-part %d of tile %d cut to %d bytes", p.part, p.tile, keep)
					lost := shortenPart(f.cs, parts, i, keep, false)
					if requireLostPart(t, what, whole, f.cs, lost, shortenPart(f.cs, parts, i, keep, true), p, data+keep) {
						exact++
					}
				}
			}
			t.Logf("%d cuts, %d of them the image of whole packets exactly, and %d between packets that nothing in the file tells of", cuts, exact, between)
			// The rest are in the file where not every packet has a segment.
			if everySOP := !strings.Contains(f.what, "every other"); everySOP && exact != cuts || exact < cuts/3 {
				t.Errorf("%d of %d cuts are the image of whole packets", exact, cuts)
			}
			if cuts == 0 {
				t.Error("no tile-part has another of its tile after it")
			}
		})
	}
}

// requireLostPart holds one file that lost what was at end and after it in
// tile-part part. cs is the whole file, whole its index, and alone the file
// whose tile ends there. It reports whether the tolerant decode is exactly an
// image of whole packets.
func requireLostPart(t *testing.T, what string, whole *PacketIndex, cs, lost, alone []byte, part wireTilePart, end int) bool {
	t.Helper()
	tile := part.tile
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
	exact := true
	if bytes.Contains(cs, []byte{0xFF, 0x91, 0, 4}) {
		exact = requireResumed(t, what, whole, cs, lost, got, part, end)
	} else if !sameSamples(got.Components[0], want.Components[0]) {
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
	return exact
}

// fromSource is the mean distance of an image from mixed48x40.pgm.
func fromSource(t *testing.T, f *FloatImage) float64 {
	t.Helper()
	src, _, _ := readOraclePGM(t, "mixed48x40.pgm")
	if len(src) != len(f.Components[0]) {
		t.Fatalf("%d samples; the source has %d", len(f.Components[0]), len(src))
	}
	sum := 0.0
	for i, v := range f.Components[0] {
		sum += math.Abs(float64(v) - float64(src[i]))
	}
	return sum / float64(len(src))
}

// requireResumed holds a tolerant decode of a file with SOP that lost packets
// from the end of a tile-part. It goes on at the next segment, which Resyncs
// counts, and steps over the later packets of the precincts that lost one,
// since each continues the one before. Nothing of the packet the tile-part ends
// inside is used, since it may have been misread. So the image is that of the
// file with those packets empty, which has nothing wrong in it.
//
// Where not every packet has a segment, those since the last one are given up
// too, and those after a packet that was stepped over cannot be found, so the
// image has less in it. It reports whether it is the first exactly.
//
// With the later packets added across the gap, as a decode did, the furthest
// was 69.7 from the source where stopping gave 25.2 (defect 106).
func requireResumed(t *testing.T, what string, whole *PacketIndex, cs, lost []byte, got *FloatImage, part wireTilePart, end int) bool {
	t.Helper()
	_, cost, err := DecodeConfigCost(bytes.NewReader(lost), &Config{Tolerance: Tolerant})
	if err != nil || cost.Resyncs != 1 {
		t.Fatalf("%s: %d resynchronizations and %v; the walk is to go on at the next tile-part's SOP", what, cost.Resyncs, err)
	}
	gone := map[PacketAddress]bool{}
	for _, a := range whole.AllAddresses() {
		r, _ := whole.Range(a)
		if int(a.Tile) == part.tile && r.Offset+r.Length > end && r.Offset < part.start+part.length {
			gone[a] = true
		}
	}
	want, err := DecodeFloat(bytes.NewReader(packetsEmptied(t, cs, whole, func(a PacketAddress) bool {
		for b := range gone {
			if samePrecinct(a, b) && a.Layer >= b.Layer {
				return true
			}
		}
		return false
	})))
	if err != nil {
		t.Fatal(err)
	}
	return sameSamples(want.Components[0], got.Components[0])
}

// TestACorruptLastPacketOfATilePartIsResynchronizedOnRequest corrupts the
// header of the last packet of each tile-part that has another of its tile
// after it, in OpenJPEG's file with SOP, so that it says it holds more than
// the tile-part does. It cannot be told from a tile-part that lost its end: by
// default it is refused, and a tolerant decode reports it, goes on at the next
// SOP segment, and loses that packet and the later ones of its precinct.
func TestACorruptLastPacketOfATilePartIsResynchronizedOnRequest(t *testing.T) {
	cs := withoutPLT(t, readOracle(t, "tpl-plt-sop-tiles.j2k"), func(int) bool { return true })
	parts, _ := walkCodestream(t, cs)
	whole, err := BuildPacketIndex(cs)
	if err != nil {
		t.Fatal(err)
	}
	tried := 0
	for i, p := range parts {
		if i+1 == len(parts) || parts[len(parts)-1].part == p.part {
			continue
		}
		var last PacketAddress
		at := PacketRange{}
		for _, a := range whole.AllAddresses() {
			if r, _ := whole.Range(a); r.Offset > at.Offset && r.Offset < p.start+p.length {
				last, at = a, r
			}
		}
		// Past the SOP segment, bits that are all ones as far as stuffing
		// lets them be (B.10.1): everything included, and long.
		bad := append([]byte(nil), cs...)
		for k := 6; k < at.Length; k++ {
			bad[at.Offset+k] = [2]byte{0xFF, 0x7F}[k%2]
		}
		tried++
		what := fmt.Sprintf("the last packet of tile-part %d of tile %d, %d bytes", p.part, p.tile, at.Length)
		if _, err := Decode(bytes.NewReader(bad)); !errors.Is(err, ErrTruncated) {
			t.Errorf("%s: Decode returned %v; want ErrTruncated", what, err)
		}
		var report Report
		got, err := DecodeFloatConfig(bytes.NewReader(bad), &Config{Tolerance: Tolerant, Report: &report})
		if err != nil || len(report.Tolerated) != 1 {
			t.Fatalf("%s: tolerant decode: %v, and the report holds %v; want one", what, err, report.Tolerated)
		}
		_, cost, err := DecodeConfigCost(bytes.NewReader(bad), &Config{Tolerance: Tolerant})
		if err != nil || cost.Resyncs != 1 {
			t.Errorf("%s: %d resynchronizations and %v; want one", what, cost.Resyncs, err)
		}
		var held []Packet
		for _, a := range whole.AllAddresses() {
			if data, _ := whole.GetPacket(a); a != last {
				held = append(held, Packet{Address: a, Data: data})
			}
		}
		want, err := feedInto(t, cs, held).Reconstruct()
		if err != nil {
			t.Fatal(err)
		}
		if want.Width == got.Width && !sameSamples(want.Components[0], got.Components[0]) {
			t.Errorf("%s: %.3f from the source, and %.3f for every packet but it and the later ones of its precinct", what, fromSource(t, got), fromSource(t, want))
		}
	}
	if tried == 0 {
		t.Error("no tile-part has another of its tile after it")
	}
}
