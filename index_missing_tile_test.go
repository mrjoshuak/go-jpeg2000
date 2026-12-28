package jpeg2000

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// emptyPacketTiles is a made file of five tiles, 3 columns wide, whose three
// components are subsampled by 1, 2 and 7 across, so that some tiles have no
// sample of some components. Every packet is an empty one, a zero byte
// (ISO/IEC 15444-1 B.10.3); each tile has more of those than it has packets.
func emptyPacketTiles(order byte, segments []byte) []byte {
	s := baseHeader(15, 8)
	s.xtsiz = 3
	s.comps, s.levels, s.layers, s.order = 3, 2, 2, order
	s.sub = func(c int) (uint8, uint8) { return []uint8{1, 2, 7}[c], 1 }
	s.precincts = []byte{0x11, 0x11, 0x22}
	s.segments = segments
	s.tiles, s.data = 5, make([]byte, 256)
	return s.codestream()
}

// TestAnIndexListsThePacketsOfAMissingTile takes whole tiles out of files, with
// the EOC marker there and not, and holds every call of the index to the index
// of the whole file: what is there is as it was, and what is not is listed,
// last, with no bytes. A file that keeps the first tile-part of those tiles
// lists the same packets (defect 150).
func TestAnIndexListsThePacketsOfAMissingTile(t *testing.T) {
	poc := []byte{0xFF, 0x5F, 0, 2 + 3*7}
	poc = append(poc, pocEntry(0, 1, 1, 3, 2, LRCP)...)
	poc = append(poc, pocEntry(0, 0, 2, 2, 0, RPCL)...)
	poc = append(poc, pocEntry(0, 0, 2, 3, 3, CPRL)...)
	files := map[string][]byte{
		"tpl-plt-sop-tiles.j2k":       readOracle(t, "tpl-plt-sop-tiles.j2k"),
		"tpr-tiles.j2c":               readOracle(t, "tpr-tiles.j2c"),
		"c420-tiles30-RPCL-plt.j2k":   readOracle(t, "c420-tiles30-RPCL-plt.j2k"),
		"region-offset-420-tiles.j2k": readOracle(t, "region-offset-420-tiles.j2k"),
		"made, with a POC":            emptyPacketTiles(0, poc),
	}
	for order := byte(0); order < 5; order++ {
		files[fmt.Sprintf("made, order %d", order)] = emptyPacketTiles(order, nil)
	}
	for name, cs := range files {
		whole, err := BuildPacketIndex(cs)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		parts, _ := walkCodestream(t, cs)
		last := 0
		for _, p := range parts {
			last = max(last, p.tile)
		}
		for _, lost := range [][]int{{0}, {last}, {(last + 1) / 2}, {(last + 1) / 2, last}} {
			gone := map[int]bool{}
			for _, tile := range lost {
				gone[tile] = true
			}
			if len(gone) > last {
				continue // it would leave no tile
			}
			for _, eoc := range []bool{true, false} {
				at := fmt.Sprintf("%s without tiles %v, EOC %v", name, lost, eoc)
				file := withoutParts(cs, parts, eoc, func(p wireTilePart) bool { return gone[p.tile] })
				requireMissingTiles(t, at, file, whole, gone)

				some, err := BuildPacketIndex(withoutParts(cs, parts, eoc, func(p wireTilePart) bool { return gone[p.tile] && p.part > 0 }))
				if err != nil || some.Len() != whole.Len() {
					t.Errorf("%s, but for their first tile-parts: %v, or not the %d packets of the whole file", at, err, whole.Len())
				}
			}
		}
	}
}

// requireMissingTiles holds the index of a file without the tiles in gone to
// that of the whole file.
func requireMissingTiles(t *testing.T, at string, file []byte, whole *PacketIndex, gone map[int]bool) {
	t.Helper()
	idx, err := BuildPacketIndex(file)
	if err != nil {
		t.Errorf("%s: %v", at, err)
		return
	}
	// The packets that are there in their order, then the others by tile.
	var want []PacketAddress
	for _, a := range whole.AllAddresses() {
		if !gone[int(a.Tile)] {
			want = append(want, a)
		}
	}
	there := len(want)
	for tile := 0; tile < gridTiles(whole.header); tile++ {
		for _, a := range whole.AllAddresses() {
			if gone[tile] && int(a.Tile) == tile {
				want = append(want, a)
			}
		}
	}
	if there == len(want) {
		t.Fatalf("%s: the tiles have no packets, so this holds nothing", at)
	}
	if got := idx.AllAddresses(); idx.Len() != whole.Len() || !reflect.DeepEqual(got, want) {
		t.Errorf("%s: Len is %d and AllAddresses has %d; want the whole file's %d, those of the missing tiles last",
			at, idx.Len(), len(got), whole.Len())
		return
	}
	packets, err := ExtractPackets(file)
	if err != nil || len(packets) != len(want) {
		t.Errorf("%s: ExtractPackets returned %d packets and %v, want %d", at, len(packets), err, len(want))
		return
	}
	for i, a := range want {
		data, err := idx.GetPacket(a)
		if err != nil {
			t.Errorf("%s: GetPacket of %+v: %v", at, a, err)
			return
		}
		r, ok := idx.Range(a)
		if i >= there {
			if len(data) != 0 || ok || len(packets[i].Data) != 0 {
				t.Errorf("%s: packet %+v of a missing tile has %d bytes, and a range: %v", at, a, len(data), ok)
				return
			}
			continue
		}
		held, _ := whole.GetPacket(a)
		if !bytes.Equal(data, held) || !bytes.Equal(packets[i].Data, held) || packets[i].Address != a ||
			ok != (len(held) > 0) || ok && !bytes.Equal(file[r.Offset:r.Offset+r.Length], held) {
			t.Errorf("%s: packet %+v is not the whole file's", at, a)
			return
		}
	}

	// An address no such file has is still an error.
	last := want[len(want)-1]
	grid, layers := gridTiles(whole.header), whole.header.CodingStyle.Layers()
	for _, a := range []PacketAddress{
		{Tile: uint16(grid)}, {Tile: 60000, Resolution: 200}, {Tile: last.Tile, Resolution: 33},
		{Tile: last.Tile, Component: 200}, {Tile: last.Tile, Precinct: 65535},
		{Tile: last.Tile, Component: last.Component, Resolution: last.Resolution, Precinct: last.Precinct, Layer: uint16(layers)},
	} {
		if _, err := idx.GetPacket(a); err == nil {
			t.Errorf("%s: GetPacket of %+v, which no such file has, is no error", at, a)
		}
	}

	// A region has the packets the codestream holds, as it always had.
	var region []PacketAddress
	h := whole.header
	all := [2]int{int(h.ImageWidth - h.ImageXOffset), int(h.ImageHeight - h.ImageYOffset)}
	for _, a := range whole.PacketsForRegion(0, 0, all[0], all[1], -1) {
		if !gone[int(a.Tile)] {
			region = append(region, a)
		}
	}
	if got := idx.PacketsForRegion(0, 0, all[0], all[1], -1); !reflect.DeepEqual(got, region) {
		t.Errorf("%s: PacketsForRegion of the image has %d packets; the file holds %d", at, len(got), len(region))
	}
	if read, total, plt := idx.IndexCost(); read > total || total != len(file) || !plt && whole.fromPLT {
		t.Errorf("%s: IndexCost is %d of %d, PLT %v, for %d bytes", at, read, total, plt, len(file))
	}
}

// TestAnIndexLeavesOutATileWithNoSample indexes the file of
// TestATileWithNoSampleIsNotMissing: the tiles at 1 and 3 have no packet.
func TestAnIndexLeavesOutATileWithNoSample(t *testing.T) {
	s := baseHeader(4, 4)
	s.xtsiz, s.levels, s.data = 1, 0, []byte{0}
	s.sub = func(int) (uint8, uint8) { return 2, 1 }
	idx, err := BuildPacketIndex(s.codestream())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := idx.AllAddresses(), []PacketAddress{{Tile: 0}, {Tile: 2}}; idx.Len() != 2 || !reflect.DeepEqual(got, want) {
		t.Errorf("Len is %d and the addresses %+v; want %+v", idx.Len(), got, want)
	}
	if _, err := idx.GetPacket(PacketAddress{Tile: 1}); err == nil {
		t.Error("GetPacket of a tile that holds no sample is no error")
	}
}

// TestTheProgressiveDecoderIsToldOfAMissingTile feeds the decoder what
// ExtractPackets has of a file without a tile. The packets with no bytes change
// nothing: the image is that of the others alone, and is not complete until the
// tile's own arrive.
func TestTheProgressiveDecoderIsToldOfAMissingTile(t *testing.T) {
	for _, name := range []string{"tpl-plt-sop-tiles.j2k", "tpr-tiles.j2c"} {
		cs := readOracle(t, name)
		parts, _ := walkCodestream(t, cs)
		lost := withoutParts(cs, parts, true, func(p wireTilePart) bool { return p.tile == 1 })
		packets, err := ExtractPackets(lost)
		if err != nil {
			t.Fatal(err)
		}
		fed := func(cs []byte, packets []Packet, empty bool) (*ProgressiveDecoder, *FloatImage) {
			d, err := NewProgressiveDecoderFromCodestream(cs)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range packets {
				if len(p.Data) == 0 && !empty {
					continue
				}
				if err := d.FeedPacket(p); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
			}
			img, err := d.Reconstruct()
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			return d, img
		}
		_, want := fed(lost, packets, false)
		d, got := fed(lost, packets, true)
		requireSame(t, name+", with the packets that are not there", got, want)
		if d.Complete() {
			t.Errorf("%s: Complete without a tile", name)
		}
		rest, err := ExtractPackets(cs)
		if err != nil {
			t.Fatal(err)
		}
		_, want = fed(cs, rest, true)
		d, got = fed(lost, append(packets, rest...), true)
		requireSame(t, name+", with the tile's packets fed", got, want)
		if !d.Complete() {
			t.Errorf("%s: not Complete with every packet", name)
		}
	}
}

// TestMissingTilesCostTheIndexNoMoreThanTheGrid indexes headers of 65,535 tiles
// with one of them there: what they describe is counted and nothing is set up
// for it. The first three are the most a header can have it work out, 255
// samplings in 33 resolutions, over tiles one sample across and as wide as
// they come. The counts are by B.6, a tile and a resolution at a time.
//
// Under the race detector it is the first and the last. They are indexed on one
// goroutine, which takes nothing from a pool, so that build holds nothing here
// but the counts. All are indexed without it.
func TestMissingTilesCostTheIndexNoMoreThanTheGrid(t *testing.T) {
	header := func(w, h, tw, th uint32, comps, levels int, sub func(c int) (uint8, uint8)) []byte {
		s := baseHeader(w, h)
		s.xtsiz, s.ytsiz, s.exponent = tw, th, 1
		s.comps, s.levels, s.sub = comps, levels, sub
		return s.codestream()
	}
	const tiles, widest = codestream.MaxTiles, 32768
	for _, c := range []struct {
		name string
		cs   []byte
		// extract is whether ExtractPackets returns them.
		extract bool
	}{
		{"one across", header(tiles, 1, 1, 1, 256, 32, func(c int) (uint8, uint8) { return uint8(max(c, 1)), 1 }), false},
		{"widest", header(tiles*widest, 1, widest, 1, 256, 32, func(c int) (uint8, uint8) { return uint8(max(c, 1)), 1 }), false},
		{"tallest", header(1, tiles*widest, 1, widest, 256, 32, func(c int) (uint8, uint8) { return 1, uint8(max(c, 1)) }), false},
		// Every tile has the first component's packet, and few the others'.
		{"one component in each", header(tiles, 1, 1, 1, 256, 32, func(c int) (uint8, uint8) {
			if c == 0 {
				return 1, 1
			}
			return 255, 1
		}), true},
	} {
		if underRaceDetector && (c.name == "widest" || c.name == "tallest") {
			continue
		}
		var idx *PacketIndex
		var err error
		var grew uint64
		underHeapGuard(t.Name()+", "+c.name, 64<<20, func() {
			grew = allocatedBy(func() { idx, err = BuildPacketIndex(c.cs) })
		})
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		t.Logf("%s: %d bytes, %d packets, indexed for %d KiB", c.name, len(c.cs), idx.Len(), grew>>10)
		if grew > (4<<20)*allocBudgetScale {
			t.Errorf("%s: indexing %d bytes allocated %d KiB", c.name, len(c.cs), grew>>10)
		}
		if !c.extract {
			continue
		}
		h := idx.header
		want := uint64(0)
		for tile := 0; tile < tiles; tile++ {
			x0, y0, x1, y1 := h.TileBounds(tile%int(h.NumTilesX), tile/int(h.NumTilesX))
			_, n := tileResolutions(h, newSampledComponents(h).in(x0, y0, x1, y1), x0, y0, x1, y1)
			want += n
		}
		if uint64(idx.Len()) != want {
			t.Errorf("%s: Len is %d; the header describes %d", c.name, idx.Len(), want)
		}
		// Going through all 256 components for every tile allocated 13 GiB.
		var packets []Packet
		underHeapGuard(t.Name()+", "+c.name+", ExtractPackets", 512<<20, func() {
			grew = allocatedBy(func() { packets, err = ExtractPackets(c.cs) })
		})
		if err != nil || uint64(len(packets)) != want {
			t.Errorf("%s: ExtractPackets returned %d packets and %v; want %d", c.name, len(packets), err, want)
		}
		t.Logf("%s: extracted for %d MiB", c.name, grew>>20)
		if grew > (512<<20)*allocBudgetScale {
			t.Errorf("%s: extracting them allocated %d MiB", c.name, grew>>20)
		}
	}
}

// TestAMissingTileWithPacketsPastAnAddressIsRefused holds the refusal of
// TestPacketsWithNoAddressAreRefusedByName to a tile that is not there. The tile
// that is there is a column of samples, and the other 512 by 512 in precincts of
// two by two, 65,536 of them, or twice that.
func TestAMissingTileWithPacketsPastAnAddressIsRefused(t *testing.T) {
	for _, c := range []struct {
		high uint32
		want error
	}{{512, nil}, {1024, ErrUnsupportedFeature}} {
		s := baseHeader(1024, c.high)
		s.xosiz, s.xtsiz = 511, 512
		s.levels, s.precincts = 0, []byte{0x11}
		idx, err := BuildPacketIndex(s.codestream())
		if !errors.Is(err, c.want) {
			t.Errorf("a missing tile of 512x%d: %v, want %v", c.high, err, c.want)
		}
		if err == nil && idx.Len() != 256+65536 {
			t.Errorf("a missing tile of 512x%d: Len is %d, want %d", c.high, idx.Len(), 256+65536)
		}
	}
}
