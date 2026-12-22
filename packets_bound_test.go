package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
)

// The packet index makes a record for every packet a codestream's headers
// describe, present or not, and sets up every precinct, so those two counts
// are all that stand between a small file and whatever its header cares to
// claim. They are the header's to choose: a large image under small
// precincts, or many tiles opened and left empty under many layers.
//
// A packet is at least one byte: an empty one is the single bit that says so,
// padded to a byte (ISO/IEC 15444-1 B.10.3). So a codestream with a byte or
// more for each packet may be complete, and is indexed whatever it declares.
// One with fewer was cut short or is not a codestream, and is held to the
// precinct budget the decoders use and to a ceiling on packet records. A
// prefix of a real file is within both, and is indexed with what it does not
// reach recorded as absent.
//
// How many packets a header describes is B.6 and B.10: for each tile, each
// layer of each precinct of each resolution of each component, where a
// resolution of trx0 <= x < trx1 has ceil(trx1/2^PPx) - floor(trx0/2^PPx)
// precincts across, and none if it has no samples. The counts below are that
// arithmetic done by hand.
//
// The file is OpenJPH's, testdata/oracle/edge-top-PCRL.j2c: three components
// with 4:2:0 chroma, three resolutions, 16x16 precincts at each, one layer,
// 3,901 bytes. The tests rewrite what its main header declares and leave the
// rest alone.

// declared returns the fixture with SIZ rewritten to a w by h image at the
// origin in tiles of tw by th, and COD to the given number of layers.
func declared(t *testing.T, w, h, tw, th, layers int) []byte {
	t.Helper()
	cs := edgeFixtures[0].read(t, PCRL)
	// SOC, then SIZ: marker, Lsiz, Rsiz, Xsiz, Ysiz, XOsiz, YOsiz, XTsiz,
	// YTsiz, XTOsiz, YTOsiz (A.5.1).
	if binary.BigEndian.Uint16(cs[2:]) != 0xFF51 {
		t.Fatalf("no SIZ after SOC")
	}
	for i, v := range []int{w, h, 0, 0, tw, th, 0, 0} {
		binary.BigEndian.PutUint32(cs[8+4*i:], uint32(v))
	}
	// COD: marker, Lcod, Scod, the progression order, then the layers (A.6.1).
	cod := bytes.Index(cs, []byte{0xFF, 0x52})
	if cod < 0 || binary.BigEndian.Uint16(cs[cod+6:]) != 1 {
		t.Fatalf("no COD with one layer")
	}
	binary.BigEndian.PutUint16(cs[cod+6:], uint16(layers))
	return cs
}

// refusalSays holds a refusal to naming the numbers it rests on.
func refusalSays(t *testing.T, err error, numbers ...uint64) {
	t.Helper()
	for _, n := range numbers {
		if !strings.Contains(err.Error(), fmt.Sprint(n)) {
			t.Errorf("the refusal does not give %d: %v", n, err)
		}
	}
}

// emptyTiles returns the fixture's header declaring a tiles by 1 image in
// tiles of one sample and the given layers, followed by a tile-part for each
// tile that holds nothing: SOT with Psot of 14, the first of one, and SOD.
func emptyTiles(t *testing.T, tiles, layers int) []byte {
	t.Helper()
	cs := declared(t, tiles, 1, 1, 1, layers)
	cs = cs[:bytes.Index(cs, []byte{0xFF, 0x90, 0x00, 0x0A})]
	for i := 0; i < tiles; i++ {
		cs = append(cs, 0xFF, 0x90, 0, 10, byte(i>>8), byte(i), 0, 0, 0, 14, 0, 1, 0xFF, 0x93)
	}
	return append(cs, 0xFF, 0xD9)
}

func TestPacketIndexIsHeldToItsBudgets(t *testing.T) {
	underHeapGuard(t.Name(), 1<<30, func() { packetIndexIsHeldToItsBudgets(t) })
}

// packetIndexIsHeldToItsBudgets is the test, which the function above runs
// under a cap: what it indexes by right is under 64 MiB, and a header that
// a budget no longer stops would be gigabytes.
func packetIndexIsHeldToItsBudgets(t *testing.T) {
	// Refusing is counting from the headers, before anything is built.
	const refusalCeiling = (1 << 20) * allocBudgetScale

	// One tile, and an image larger than the file can be about.
	t.Run("precincts", func(t *testing.T) {
		// Luma 128 wide: 8x8, 4x4 and 2x2 precincts at the three
		// resolutions, 84. Each chroma, 64 wide: 4x4, 2x2 and 1, 21. Fewer
		// packets than the file's 3,901 bytes.
		cs := declared(t, 128, 128, 128, 128, 1)
		idx, err := BuildPacketIndex(cs)
		if err != nil {
			t.Fatalf("declaring 128x128, %d packets in %d bytes: %v", 84+2*21, len(cs), err)
		}
		if idx.Len() != 84+2*21 {
			t.Errorf("declaring 128x128, the index lists %d packets; the precincts number %d (B.6)", idx.Len(), 84+2*21)
		}

		// Luma 1024 wide: 64x64, 32x32 and 16x16, 5,376. Each chroma, 512
		// wide: 32x32, 16x16 and 8x8, 1,344. That is 8,064 packets, more
		// than the bytes, so the file cannot be complete; and it is within
		// both budgets, so it is indexed, as a prefix of a real file is.
		const big = 5376 + 2*1344
		cs = declared(t, 1024, 1024, 1024, 1024, 1)
		grew := allocatedBy(func() { idx, err = BuildPacketIndex(cs) })
		if err != nil {
			t.Fatalf("declaring 1024x1024, %d precincts, within the budget of %d: %v", big, precinctBudget, err)
		}
		if idx.Len() != big {
			t.Errorf("declaring 1024x1024, the index lists %d packets; the precincts number %d (B.6)", idx.Len(), big)
		}
		// About 2.3 KB a precinct here.
		if grew > (64<<20)*allocBudgetScale {
			t.Errorf("indexing %d precincts allocated %d MiB", big, grew>>20)
		}

		// The same header under a budget it is past is refused, with the
		// feature, the count and the budget, having built nothing.
		func() {
			defer func(was uint64) { precinctBudget = was }(precinctBudget)
			precinctBudget = 1000
			grew := allocatedBy(func() { idx, err = BuildPacketIndex(cs) })
			if err == nil {
				t.Fatalf("declaring 1024x1024 in %d bytes, %d precincts under a budget of 1000: indexed %d packets",
					len(cs), big, idx.Len())
			}
			if !strings.Contains(err.Error(), "precinct partition") {
				t.Errorf("the refusal does not name the precinct partition: %v", err)
			}
			refusalSays(t, err, big, 1000, uint64(len(cs)))
			if grew > refusalCeiling {
				t.Errorf("refusing it allocated %d KiB", grew>>10)
			}
		}()

		// The largest image SIZ holds here, under the budget as it ships.
		// Luma is 2^27, 2^26 and 2^25 precincts each way at the three
		// resolutions, and each chroma 2^26, 2^25 and 2^24: 2^54 + 3*2^52 +
		// 3*2^50 + 2^49 in all. Both entry points that build an index refuse
		// it. This one stopped the program in make.
		const most = 1<<54 + 3<<52 + 3<<50 + 1<<49
		cs = declared(t, 1<<31-1, 1<<31-1, 1<<31-1, 1<<31-1, 1)
		for name, build := range map[string]func() error{
			"BuildPacketIndex": func() error { _, err := BuildPacketIndex(cs); return err },
			"ExtractPackets":   func() error { _, err := ExtractPackets(cs); return err },
		} {
			var err error
			grew := allocatedBy(func() { err = build() })
			if err == nil {
				t.Fatalf("%s indexed a %d-byte codestream that declares 2^31-1 square, %d precincts", name, len(cs), uint64(most))
			}
			refusalSays(t, err, most, maxDecodedPrecincts, uint64(len(cs)))
			if grew > refusalCeiling {
				t.Errorf("%s: refusing it allocated %d KiB", name, grew>>10)
			}
		}
	})

	// Many tiles, each opened and left empty, under a header that declares
	// several layers. The image is 700 samples wide and one high, in tiles of
	// one sample, so tile x is the sample at x. Its luma has a sample at the
	// highest resolution always, at the next when x is even and at the lowest
	// when x is a multiple of four (B.5): 700 + 350 + 175 precincts over the
	// 700 tiles. A chroma component has a sample in the tile when x is even,
	// and then at its lower resolutions when x is a multiple of four and of
	// eight: 350 + 175 + 88 each. That is 2,451 packets to a layer.
	t.Run("tiles", func(t *testing.T) {
		const tiles, perLayer = 700, 700 + 350 + 175 + 2*(350+175+88)

		// Four layers are 9,804 packets in 9,917 bytes, which may be a
		// complete codestream, and it is indexed whatever the ceiling.
		func() {
			defer func(was uint64) { packetRecordCeiling = was }(packetRecordCeiling)
			packetRecordCeiling = 100
			cs := emptyTiles(t, tiles, 4)
			idx, err := BuildPacketIndex(cs)
			if err != nil {
				t.Fatalf("%d packets in %d bytes, under a ceiling of 100 records: %v", 4*perLayer, len(cs), err)
			}
			if idx.Len() != 4*perLayer {
				t.Errorf("the index lists %d packets; the precincts number %d a layer (B.6) and there are 4", idx.Len(), perLayer)
			}
		}()

		// Five layers are 12,255 packets in the same bytes. That cannot be
		// complete; it is within the ceiling of 2^22 records, and is indexed.
		cs := emptyTiles(t, tiles, 5)
		idx, err := BuildPacketIndex(cs)
		if err != nil {
			t.Fatalf("%d packets in %d bytes: %v", 5*perLayer, len(cs), err)
		}
		if idx.Len() != 5*perLayer {
			t.Errorf("the index lists %d packets; the precincts number %d a layer (B.6) and there are 5", idx.Len(), perLayer)
		}

		// Under a ceiling of 10,000 records it is refused, at the tile that
		// takes the count past it. The tiles are counted as they are opened.
		// The 571 up to tile 570 have 571 + 286 + 143 luma precincts and
		// 286 + 143 + 72 in each chroma, 2,002 packets to a layer and 10,010
		// in all; the 570 before it have 9,990. A count kept for each tile by
		// itself never passes anything: no tile has more than 45.
		func() {
			defer func(was uint64) { packetRecordCeiling = was }(packetRecordCeiling)
			packetRecordCeiling = 10000
			var err error
			grew := allocatedBy(func() { idx, err = BuildPacketIndex(cs) })
			if err == nil {
				t.Fatalf("a %d-byte codestream of %d empty tiles and 5 layers was given an index of %d packets "+
					"under a ceiling of 10000", len(cs), tiles, idx.Len())
			}
			refusalSays(t, err, 5*(571+286+143+2*(286+143+72)), 10000, uint64(len(cs)))
			// The 570 tiles before it were indexed first, 9,990 records.
			if grew > (16<<20)*allocBudgetScale {
				t.Errorf("refusing it allocated %d MiB", grew>>20)
			}
		}()
	})
}

// TestAPrefixIndexesWhatItHolds cuts the oracles' files under the smallest
// precincts at every length and indexes each prefix. These are the files
// with the most packets to a byte: OpenJPEG's has 1,408 in 2,136 bytes, so
// two thirds of its prefixes have fewer bytes than packets.
//
// Every prefix that reaches the first tile-part's data is indexed and lists
// every packet the headers describe (B.6), and every packet that lies wholly
// inside the prefix is where the whole file's index has it, at the same
// length.
//
// Nothing is asserted of the packet the cut falls in or of those after it.
// The reader goes on from inside the cut packet's body as if the next packet
// began there, so what it lists past the cut is not the file's packets
// (defect 63, open). The count of packets it lists is right all the same.
func TestAPrefixIndexesWhatItHolds(t *testing.T) {
	for _, f := range smallestPrecinctFixtures {
		cs := readOracle(t, f.name)
		whole, err := BuildPacketIndex(cs)
		if err != nil {
			t.Fatalf("%s: %v", f.name, err)
		}
		if whole.Len() != f.precincts {
			t.Fatalf("%s: the index lists %d packets; the precincts number %d (B.6)", f.name, whole.Len(), f.precincts)
		}
		addrs := whole.AllAddresses()
		sot := bytes.Index(cs, []byte{0xFF, 0x90, 0x00, 0x0A})
		sod := sot + bytes.Index(cs[sot:], []byte{0xFF, 0x93}) + 2
		// Every length of OpenJPEG's file, and every eleventh of OpenJPH's,
		// which is three times as long.
		step := 1
		if f.name != "smallest-precincts.j2k" {
			step = 11
		}
		indexed := 0
		for n := sod; n < len(cs); n += step {
			idx, err := BuildPacketIndex(cs[:n])
			if err != nil {
				// A prefix of the HT file that ends inside a packet is
				// refused for what the bytes after the cut packet's header
				// appear to say, which is the same defect. It is the count
				// that must not refuse.
				if strings.Contains(err.Error(), "describe") || strings.Contains(err.Error(), "precinct partition") {
					t.Fatalf("%s cut to %d bytes: %v", f.name, n, err)
				}
				continue
			}
			indexed++
			if idx.Len() != f.precincts {
				t.Fatalf("%s cut to %d bytes: the index lists %d packets, not the %d the headers describe",
					f.name, n, idx.Len(), f.precincts)
			}
			for _, addr := range addrs {
				want, ok := whole.Range(addr)
				if !ok || want.Offset+want.Length > n {
					continue
				}
				if got, _ := idx.Range(addr); got != want {
					t.Fatalf("%s cut to %d bytes: packet %+v, which ends at %d, is at %d for %d bytes; in the whole file "+
						"it is at %d for %d", f.name, n, addr, want.Offset+want.Length, got.Offset, got.Length, want.Offset, want.Length)
				}
			}
		}
		// Every prefix of OpenJPEG's file is indexed.
		if f.name == "smallest-precincts.j2k" && indexed != len(cs)-sod {
			t.Errorf("%s: %d of its %d prefixes were indexed", f.name, indexed, len(cs)-sod)
		}
		if indexed == 0 {
			t.Errorf("%s: no prefix was indexed", f.name)
		}
	}
}
