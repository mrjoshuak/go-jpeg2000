package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// oneSampleTiles returns a file of so many tiles of one sample, each with one
// packet of the byte given, that declares so many layers.
func oneSampleTiles(tiles, layers int, packet byte) []byte {
	s := baseHeader(uint32(tiles), 1)
	s.xtsiz, s.levels, s.tiles, s.data = 1, 0, tiles, []byte{packet}
	cs := s.codestream()
	cod := bytes.Index(cs, []byte{0xFF, 0x52})
	binary.BigEndian.PutUint16(cs[cod+6:], uint16(layers)) // SGcod, after Lcod, Scod and the order
	return cs
}

// fedByTile returns a decoder of oneSampleTiles fed each packet, the last
// tile first.
func fedByTile(t *testing.T, tiles, layers int, packet byte) *ProgressiveDecoder {
	t.Helper()
	d, err := NewProgressiveDecoderFromCodestream(oneSampleTiles(tiles, layers, packet))
	if err != nil {
		t.Fatal(err)
	}
	for i := tiles - 1; i >= 0; i-- {
		if err := d.FeedPacket(Packet{Address: PacketAddress{Tile: uint16(i)}, Data: []byte{packet}}); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

// TestReconstructTakesTheReceivedPacketsInOrder counts the packets a
// reconstruction goes through. It is a fixed number of times what was
// received, whatever the number of tiles.
func TestReconstructTakesTheReceivedPacketsInOrder(t *testing.T) {
	defer func() { countGoneThrough = nil }()
	const passes = 3 // the check for short packets, the order, and the tiles
	for _, tiles := range []int{64, 1024} {
		d := fedByTile(t, tiles, 1, 0)
		through := 0
		countGoneThrough = func(n int) { through += n }
		if _, err := d.Reconstruct(); err != nil {
			t.Fatal(err)
		}
		if through != passes*tiles {
			t.Errorf("%d packets of %d tiles: %d gone through; want %d", tiles, tiles, through, passes*tiles)
		}
	}
}

// TestReconstructOfShortPacketsAsksForNoLayerNotReceived holds a tolerant
// reconstruction of packets that are not whole to the same one of a file that
// declares one layer.
func TestReconstructOfShortPacketsAsksForNoLayerNotReceived(t *testing.T) {
	reconstruct := func(layers int) func() error {
		d := fedByTile(t, 512, layers, 0xC0)
		return func() (err error) {
			underTolerantDefault(func() { _, err = d.Reconstruct() })
			return err
		}
	}
	one, most := reconstruct(1), reconstruct(65535)
	if err := one(); err != nil {
		t.Fatal(err)
	}
	if took, base, ok := timesControl("short packets", 256<<20, 20, one, most); !ok {
		t.Errorf("reconstructed in %v with 65,535 layers declared and in %v with one", took, base)
	}
}
