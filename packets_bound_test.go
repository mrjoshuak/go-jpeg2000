package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"testing"
)

// The packet index answers for every packet a codestream's headers describe,
// present or not, and the number is the header's to choose: a large image
// under small precincts, or many tiles opened and left empty under many
// layers. It used to make a record for each and set up every precinct, which
// let a file of 3,901 bytes have it allocate 4.7 GiB and one of 19,717 bytes
// 5.5 GiB (defect 56), and then to refuse past a budget of precincts and a
// ceiling on records. It now builds a precinct when a packet names it and
// keeps the packets a codestream does not reach as a count, so the tests here
// hold it to the count and to costing what the codestream holds.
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

// TestThePacketIndexCountsWhatAHeaderDescribesAndCostsWhatTheCodestreamHolds
// indexes headers that describe far more than the file behind them holds.
// Each is indexed, Len is the header's count, and building the index costs
// megabytes at the most. ExtractPackets, which returns a Packet for each,
// refuses the ones that describe more than 2^22 and cannot be complete.
func TestThePacketIndexCountsWhatAHeaderDescribesAndCostsWhatTheCodestreamHolds(t *testing.T) {
	underHeapGuard(t.Name(), 1<<30, func() { packetIndexCountsAndCosts(t) })
}

// packetIndexCountsAndCosts is the test, which the function above runs under
// a cap: what it indexes costs megabytes by right, and the same headers cost
// gigabytes when every packet they describe was recorded.
func packetIndexCountsAndCosts(t *testing.T) {
	// What an index of a 3,901-byte file may cost, and of one of 20 KB in
	// 1,400 tile-parts.
	const ceiling = (4 << 20) * allocBudgetScale
	// A count the platform's int cannot hold is held at its largest.
	held := func(n uint64) int { return int(min(n, uint64(math.MaxInt))) }

	// One tile, and an image larger than the file can be about.
	t.Run("precincts", func(t *testing.T) {
		// Luma 128 wide: 8x8, 4x4 and 2x2 precincts at the three
		// resolutions, 84. Each chroma, 64 wide: 4x4, 2x2 and 1, 21.
		//
		// Luma 1024 wide: 64x64, 32x32 and 16x16, 5,376. Each chroma, 512
		// wide: 32x32, 16x16 and 8x8, 1,344. That is 8,064 packets, more
		// than the file's bytes.
		//
		// Luma 16384 wide: 1024x1024, 512x512 and 256x256, 1,376,256. Each
		// chroma, 8192 wide: 512x512, 256x256 and 128x128, 344,064. That is
		// 2,064,384, which was given 4.7 GiB.
		//
		// The largest image SIZ holds here: luma is 2^27, 2^26 and 2^25
		// precincts each way at the three resolutions, and each chroma 2^26,
		// 2^25 and 2^24, 2^54 + 3*2^52 + 3*2^50 + 2^49 in all. This one
		// stopped the program in make, and then was refused.
		const most = 1<<54 + 3<<52 + 3<<50 + 1<<49
		for _, c := range []struct {
			side    int
			packets uint64
		}{{128, 84 + 2*21}, {1024, 5376 + 2*1344}, {16384, 1376256 + 2*344064}, {1<<31 - 1, most}} {
			cs := declared(t, c.side, c.side, c.side, c.side, 1)
			var idx *PacketIndex
			var err error
			grew := allocatedBy(func() { idx, err = BuildPacketIndex(cs) })
			if err != nil {
				t.Fatalf("declaring %dx%d in %d bytes: %v", c.side, c.side, len(cs), err)
			}
			if idx.Len() != held(c.packets) {
				t.Errorf("declaring %dx%d, Len is %d; the precincts number %d (B.6)", c.side, c.side, idx.Len(), c.packets)
			}
			t.Logf("declaring %dx%d: %d packets by the header, indexed for %d KiB", c.side, c.side, c.packets, grew>>10)
			if grew > ceiling {
				t.Errorf("declaring %dx%d, indexing %d bytes allocated %d KiB", c.side, c.side, len(cs), grew>>10)
			}
			// ExtractPackets returns a Packet for each, and refuses to for
			// more than 2^22 of them in a file this size, with the numbers.
			var packets []Packet
			grew = allocatedBy(func() { packets, err = ExtractPackets(cs) })
			switch {
			case c.packets <= 1<<22:
				if err != nil || uint64(len(packets)) != c.packets {
					t.Errorf("declaring %dx%d, ExtractPackets returned %d packets and %v; the header describes %d",
						c.side, c.side, len(packets), err, c.packets)
				}
			case err == nil:
				t.Errorf("declaring %dx%d, ExtractPackets returned %d packets for a %d-byte codestream", c.side, c.side, len(packets), len(cs))
			default:
				refusalSays(t, err, uint64(held(c.packets)), 1<<22, uint64(len(cs)))
				if grew > ceiling {
					t.Errorf("declaring %dx%d, ExtractPackets allocated %d KiB before it refused", c.side, c.side, grew>>10)
				}
			}
		}
	})

	// Many tiles, each opened and left empty, under a header that declares
	// several layers. The image is some hundreds of samples wide and one
	// high, in tiles of one sample, so tile x is the sample at x. Its luma
	// has a sample at the highest resolution always, at the next when x is
	// even and at the lowest when x is a multiple of four (B.5). A chroma
	// component has a sample in the tile when x is even, and then at its
	// lower resolutions when x is a multiple of four and of eight. Over 700
	// tiles that is 700 + 350 + 175 luma precincts and 350 + 175 + 88 in each
	// chroma, 2,451 packets to a layer; over 1,400 it is 1,400 + 700 + 350
	// and 700 + 350 + 175, 4,900.
	t.Run("tiles", func(t *testing.T) {
		for _, c := range []struct {
			tiles, layers int
			perLayer      uint64
		}{
			// 9,804 packets in 9,917 bytes, which may be a whole codestream.
			{700, 4, 700 + 350 + 175 + 2*(350+175+88)},
			// 12,255 in the same bytes, which cannot be.
			{700, 5, 700 + 350 + 175 + 2*(350+175+88)},
			// 9,800,000 in 19,717 bytes. This was given 5.5 GiB of records.
			{1400, 2000, 1400 + 700 + 350 + 2*(700+350+175)},
		} {
			cs := emptyTiles(t, c.tiles, c.layers)
			var idx *PacketIndex
			var err error
			grew := allocatedBy(func() { idx, err = BuildPacketIndex(cs) })
			if err != nil {
				t.Fatalf("%d empty tiles under %d layers, %d bytes: %v", c.tiles, c.layers, len(cs), err)
			}
			want := uint64(c.layers) * c.perLayer
			if idx.Len() != held(want) {
				t.Errorf("%d empty tiles under %d layers: Len is %d; the precincts number %d a layer (B.6)",
					c.tiles, c.layers, idx.Len(), c.perLayer)
			}
			t.Logf("%d empty tiles under %d layers: %d packets by the header, indexed for %d KiB", c.tiles, c.layers, want, grew>>10)
			if grew > ceiling {
				t.Errorf("%d empty tiles under %d layers: indexing %d bytes allocated %d KiB", c.tiles, c.layers, len(cs), grew>>10)
			}
			_, err = ExtractPackets(cs)
			if refused := want > 1<<22; refused != (err != nil) {
				t.Errorf("%d empty tiles under %d layers, %d packets in %d bytes: ExtractPackets returned %v",
					c.tiles, c.layers, want, len(cs), err)
			} else if refused {
				refusalSays(t, err, want, 1<<22, uint64(len(cs)))
			}
		}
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
				if strings.Contains(err.Error(), "describe") {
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
