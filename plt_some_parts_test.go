package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
)

// A tile whose tile-parts do not all list their packet lengths (defect 103).
// "Both the PLM and PLT marker segments are optional", and one "shall appear
// in any tile-part header before the packets whose lengths are described
// herein" (ISO/IEC 15444-1 A.7.3): nothing asks for one in the tile's others.

// withoutPLT returns cs with the PLT segments taken out of the tile-parts
// drop picks, by their place in the codestream, and Psot made to agree.
func withoutPLT(t *testing.T, cs []byte, drop func(part int) bool) []byte {
	t.Helper()
	parts, tlms := walkCodestream(t, cs)
	if len(tlms) != 0 {
		t.Fatal("the main header has a TLM, which would go stale")
	}
	out := append([]byte(nil), cs[:parts[0].start]...)
	for i, p := range parts {
		at := len(out)
		out = append(out, cs[p.start:p.start+12]...)
		q := p.start + 12
		for binary.BigEndian.Uint16(cs[q:]) != 0xFF93 {
			n := 2 + int(binary.BigEndian.Uint16(cs[q+2:]))
			if !drop(i) || binary.BigEndian.Uint16(cs[q:]) != 0xFF58 {
				out = append(out, cs[q:q+n]...)
			}
			q += n
		}
		out = append(out, cs[q:p.start+p.length]...)
		binary.BigEndian.PutUint32(out[at+6:], uint32(len(out)-at))
	}
	return append(out, 0xFF, 0xD9)
}

// partPackets returns the packets of each tile-part of cs by the lengths of
// its own PLT, read here and not by the package, and the bytes from Psot.
func partPackets(t *testing.T, cs []byte) (parts []wireTilePart, packets [][][]byte) {
	t.Helper()
	parts, _ = walkCodestream(t, cs)
	for _, p := range parts {
		var lens []int
		q := p.start + 12
		for binary.BigEndian.Uint16(cs[q:]) != 0xFF93 {
			n := 2 + int(binary.BigEndian.Uint16(cs[q+2:]))
			if binary.BigEndian.Uint16(cs[q:]) == 0xFF58 {
				v := 0
				for _, b := range cs[q+5 : q+n] {
					if v = v<<7 | int(b&0x7F); b&0x80 == 0 {
						lens, v = append(lens, v), 0
					}
				}
			}
			q += n
		}
		var ps [][]byte
		data := cs[q+2 : p.start+p.length]
		for _, n := range lens {
			ps = append(ps, data[:n])
			data = data[n:]
		}
		if len(data) != 0 || len(ps) == 0 {
			t.Fatalf("the PLT of the tile-part at %d does not add up to its data", p.start)
		}
		packets = append(packets, ps)
	}
	return parts, packets
}

// TestATileWithPLTInSomeOfItsTilePartsIsIndexedRight takes the PLT out of
// every choice of the tile-parts of OpenJPEG's files, whose layers are in a
// tile-part each, so a precinct's packets are in all of a tile's. The packets
// are the ones the PLT segments OpenJPEG wrote divide its bytes into, at
// every choice. opj_decompress 2.5.4 decodes each choice to the source.
func TestATileWithPLTInSomeOfItsTilePartsIsIndexedRight(t *testing.T) {
	for _, name := range []string{"tpl-plt.j2k", "tpl-plt-sop-tiles.j2k"} {
		cs := readOracle(t, name)
		parts, wrote := partPackets(t, cs)
		// The packets of each tile in order.
		want := map[int][][]byte{}
		for i, p := range parts {
			want[p.tile] = append(want[p.tile], wrote[i]...)
		}
		for choice := 0; choice < 1<<len(parts); choice++ {
			what := fmt.Sprintf("%s, no PLT in the tile-parts of %b", name, choice)
			some := withoutPLT(t, cs, func(i int) bool { return choice>>i&1 == 1 })
			got, err := ExtractPackets(some)
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			next := map[int]int{}
			for _, p := range got {
				tile := int(p.Address.Tile)
				k := next[tile]
				next[tile]++
				if k >= len(want[tile]) || !bytes.Equal(p.Data, want[tile][k]) {
					t.Fatalf("%s: packet %d of tile %d (%+v) is %d bytes that are not OpenJPEG's", what, k, tile, p.Address, len(p.Data))
				}
			}
			for tile := range want {
				if next[tile] != len(want[tile]) {
					t.Errorf("%s: %d packets in tile %d; OpenJPEG wrote %d", what, next[tile], tile, len(want[tile]))
				}
			}
		}
	}
}

// TestAPLTThatIsNotThePacketsIsRefusedWhereALaterTilePartHasNone gives the
// first tile-part of OpenJPEG's file a PLT that takes a byte from its second
// packet for its first, and the next tile-part none. The packets of that one
// can only be read after those, and those are not where the PLT says.
func TestAPLTThatIsNotThePacketsIsRefusedWhereALaterTilePartHasNone(t *testing.T) {
	cs := withoutPLT(t, readOracle(t, "tpl-plt.j2k"), func(i int) bool { return i == 1 })
	plt := bytes.Index(cs, []byte{0xFF, 0x58})
	if cs[plt+5]&0x80 != 0 || cs[plt+6]&0x80 != 0 || cs[plt+6] < 2 {
		t.Fatal("expected two lengths of a byte each at the start of the PLT")
	}
	cs[plt+5]++
	cs[plt+6]--
	if _, err := BuildPacketIndex(cs); err == nil || !strings.Contains(err.Error(), "its PLT lists") {
		t.Errorf("BuildPacketIndex returned %v; the first packet is not as long as its PLT says", err)
	}
}
