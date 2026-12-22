package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
)

// A packet is at least one byte: an empty one is the single bit that says so,
// padded to a byte (ISO/IEC 15444-1 B.10.3). A codestream therefore holds no
// more packets than it has bytes, and a header that describes more describes
// packets that are not there. The packet index makes a record for every packet
// the headers describe, present or not, so that count is all that stands
// between a small file and whatever its header cares to claim.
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

// refusalNames holds a refusal to naming both numbers it rests on: how many
// packets the headers describe and how many bytes there are.
func refusalNames(t *testing.T, err error, packets uint64, length int) {
	t.Helper()
	for _, want := range []string{fmt.Sprintf("describe %d packets", packets), fmt.Sprintf("%d-byte", length)} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
}

func TestPacketIndexIsHeldToTheCodestreamsLength(t *testing.T) {
	// One tile, and an image larger than the file can be about.
	t.Run("precincts", func(t *testing.T) {
		for _, tc := range []struct {
			n       int
			packets uint64 // by B.6
			refused bool
		}{
			// Luma 128 wide: 8x8, 4x4 and 2x2 precincts at the three
			// resolutions, 84. Each chroma, 64 wide: 4x4, 2x2 and 1, 21.
			{n: 128, packets: 84 + 2*21},
			// Luma 1024 wide: 64x64, 32x32 and 16x16, 5,376. Each chroma, 512
			// wide: 32x32, 16x16 and 8x8, 1,344. More than 3,901.
			{n: 1024, packets: 5376 + 2*1344, refused: true},
			// The largest image SIZ holds here. Luma is 2^27, 2^26 and 2^25
			// precincts each way at the three resolutions, and each chroma
			// 2^26, 2^25 and 2^24: 2^54 + 3*2^52 + 3*2^50 + 2^49 in all.
			{n: 1<<31 - 1, packets: 1<<54 + 3<<52 + 3<<50 + 1<<49, refused: true},
		} {
			cs := declared(t, tc.n, tc.n, tc.n, tc.n, 1)
			idx, err := BuildPacketIndex(cs)
			if tc.refused {
				if err == nil {
					t.Errorf("a %d-byte codestream that declares %dx%d was given an index of %d packets; "+
						"it cannot hold more packets than it has bytes (B.10.3), and its header describes %d",
						len(cs), tc.n, tc.n, idx.Len(), tc.packets)
					continue
				}
				refusalNames(t, err, tc.packets, len(cs))
				continue
			}
			if err != nil {
				t.Fatalf("a %d-byte codestream that declares %dx%d, %d packets: %v", len(cs), tc.n, tc.n, tc.packets, err)
			}
			if uint64(idx.Len()) != tc.packets {
				t.Errorf("declaring %dx%d, the index lists %d packets; the precincts number %d (B.6)",
					tc.n, tc.n, idx.Len(), tc.packets)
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
		for _, layers := range []int{4, 5} {
			cs := declared(t, tiles, 1, 1, 1, layers)
			cs = cs[:bytes.Index(cs, []byte{0xFF, 0x90, 0x00, 0x0A})]
			for i := 0; i < tiles; i++ {
				// SOT with Psot of 14, the first of one tile-part, and SOD.
				cs = append(cs, 0xFF, 0x90, 0, 10, byte(i>>8), byte(i), 0, 0, 0, 14, 0, 1, 0xFF, 0x93)
			}
			cs = append(cs, 0xFF, 0xD9)
			packets := perLayer * layers
			idx, err := BuildPacketIndex(cs)
			if packets > len(cs) {
				if err == nil {
					t.Errorf("a %d-byte codestream of %d empty tiles and %d layers was given an index of %d packets; "+
						"it cannot hold more packets than it has bytes (B.10.3), and its headers describe %d",
						len(cs), tiles, layers, idx.Len(), packets)
					continue
				}
				// The tiles are counted as they are opened, so the refusal
				// comes at the first one that takes the count past the
				// codestream's length, and names the count so far. With five
				// layers and 9,917 bytes that is tile 566: the 567 tiles up to
				// it have 567 + 284 + 142 luma precincts and 284 + 142 + 71
				// in each chroma, 1,987 packets to a layer and 9,935 in all,
				// where the 566 before it have 9,915.
				refusalNames(t, err, 5*(567+284+142+2*(284+142+71)), len(cs))
				continue
			}
			if err != nil {
				t.Fatalf("a %d-byte codestream of %d empty tiles and %d layers, %d packets: %v",
					len(cs), tiles, layers, packets, err)
			}
			if idx.Len() != packets {
				t.Errorf("%d empty tiles and %d layers: the index lists %d packets; the precincts number %d (B.6)",
					tiles, layers, idx.Len(), packets)
			}
		}
	})
}
