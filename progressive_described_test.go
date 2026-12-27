package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// progressionsOfOneResolution is a header of tiles one sample across of which
// the first is there, with progressions that all name resolution 0. Only the
// first tile has a sample of that, so its packets, one for each component they
// name, are all there are.
func progressionsOfOneResolution(tiles uint32, comps, entries int) []byte {
	s := baseHeader(tiles, 1)
	s.xtsiz, s.levels, s.exponent, s.comps, s.tiles, s.data = 1, 32, 1, comps, 1, []byte{0}
	s.segments = binary.BigEndian.AppendUint16([]byte{0xFF, 0x5F}, uint16(2+7*entries))
	for i := 0; i < entries; i++ {
		s.segments = append(s.segments, pocEntry(0, 0, 1, 1, 1, LRCP)...)
	}
	return s.codestream()
}

// TestFeedingAPacketLooksForNoOther holds what it costs to feed a packet to
// what it costs to read the header. The decoder looked for the next packet that
// had not come, through every progression at every resolution of every component
// of every tile in SIZ: 0.6 s for the first file here, 50 s for one of 1.6 KB,
// and by the same law over an hour for one of 99 KB (defect 159).
func TestFeedingAPacketLooksForNoOther(t *testing.T) {
	for _, c := range []struct {
		tiles          uint32
		comps, entries int
	}{{1000, 16, 1600}, {codestream.MaxTiles, 256, 9361}} {
		cs := progressionsOfOneResolution(c.tiles, c.comps, c.entries)
		if c.tiles == codestream.MaxTiles && testing.Short() {
			continue
		}
		read := func() error { _, err := NewProgressiveDecoderFromCodestream(cs); return err }
		feed := func() error {
			d, err := NewProgressiveDecoderFromCodestream(cs)
			if err != nil {
				return err
			}
			if err := d.FeedPacket(Packet{Data: []byte{0}}); err != nil {
				return err
			}
			if !d.Complete() {
				return fmt.Errorf("the only packet was fed, and it is not complete")
			}
			return nil
		}
		if err := feed(); err != nil {
			t.Fatal(err)
		}
		took, base, ok := timesControl("one packet fed", 256<<20, 5, read, feed)
		if !ok {
			t.Fatalf("%+v: %d bytes: read and one packet fed in %v, read in %v: past five times", c, len(cs), took, base)
		}
		t.Logf("%+v: %d bytes, %v against %v", c, len(cs), took, base)
	}
}

// TestReconstructingLooksThroughNoProgressions is the same for Reconstruct, which
// asks of each resolution below what has arrived whether any tile has it: 16
// packets, of 16 tiles that have samples of the highest only, kept it 1.6 s with
// 9,000 progressions (defect 159).
func TestReconstructingLooksThroughNoProgressions(t *testing.T) {
	reconstruct := func(entries int) func() error {
		d, err := NewProgressiveDecoderFromCodestream(manyProgressions(64, 1, 256, 256, 1, entries, everything))
		if err != nil {
			t.Fatal(err)
		}
		for tile := 1; tile <= 16; tile++ {
			if err := d.FeedPacket(Packet{Address: PacketAddress{Tile: uint16(tile), Resolution: 32}, Data: []byte{0}}); err != nil {
				t.Fatal(err)
			}
		}
		return func() error { _, err := d.Reconstruct(); return err }
	}
	many, few := reconstruct(9000), reconstruct(2)
	if err := errors.Join(many(), few()); err != nil {
		t.Fatal(err)
	}
	took, base, ok := timesControl("an image of 16 packets", 256<<20, 10, few, many)
	if !ok {
		t.Errorf("reconstructed in %v with 9,000 progressions and in %v with two: past ten times", took, base)
	}
	t.Logf("%v against %v", took, base)
}

// TestFeedingATileWithItsOwnProgressionsCostsAsMuch is the same for 9,361 of
// them in the tile's header, which every packet of the tile was looked up in.
func TestFeedingATileWithItsOwnProgressionsCostsAsMuch(t *testing.T) {
	const packets = 1 << 14
	s := baseHeader(256, 256)
	s.levels, s.precincts, s.data = 0, []byte{0x11}, []byte{0}
	poc := binary.BigEndian.AppendUint16([]byte{0xFF, 0x5F}, 2+7*9361)
	for i := 0; i < 9361; i++ {
		poc = append(poc, pocEntry(0, 0, 1, 1, 1, LRCP)...)
	}
	own := s.codestream()
	sot := bytes.Index(own, []byte{0xFF, 0x90, 0, 10})
	own = append(append(append([]byte{}, own[:sot+12]...), poc...), own[sot+12:]...)
	binary.BigEndian.PutUint32(own[sot+6:], uint32(len(own)-2-sot))
	s.segments = poc
	feed := func(cs []byte) func() error {
		return func() error {
			d, err := NewProgressiveDecoderFromCodestream(cs)
			if err != nil {
				return err
			}
			for p := 0; p < packets; p++ {
				if d.Complete() {
					return fmt.Errorf("complete after %d of %d packets", p, packets)
				}
				if err := d.FeedPacket(Packet{Address: PacketAddress{Precinct: uint16(p)}, Data: []byte{0}}); err != nil {
					return err
				}
			}
			if !d.Complete() {
				return fmt.Errorf("not complete after %d packets", packets)
			}
			return nil
		}
	}
	for _, cs := range [][]byte{s.codestream(), own} {
		if err := feed(cs)(); err != nil {
			t.Fatal(err)
		}
	}
	took, base, ok := timesControl("packets of a tile with its own progressions", 256<<20, 5, feed(s.codestream()), feed(own))
	if !ok {
		t.Errorf("%d packets fed in %v, and in %v with the progressions in the main header: past five times", packets, took, base)
	}
	t.Logf("%v against %v", took, base)
}

// TestWhatAHeaderDescribesIsWhatItsWalksVisit holds the packets a progressive
// decoder takes, and how many it waits for, to a walk of every tile, over made
// headers in which some tiles have progressions of their own, few and many.
func TestWhatAHeaderDescribesIsWhatItsWalksVisit(t *testing.T) {
	rnd := rand.New(rand.NewSource(159))
	listed, packets := 0, 0
	for trial := 0; trial < 3000; trial++ {
		s := baseHeader(uint32(1+rnd.Intn(40)), uint32(1+rnd.Intn(40)))
		s.xosiz, s.yosiz = uint32(rnd.Intn(int(s.xsiz))), uint32(rnd.Intn(int(s.ysiz)))
		s.xtsiz, s.ytsiz = s.xosiz+uint32(4+rnd.Intn(20)), s.yosiz+uint32(4+rnd.Intn(20))
		s.comps, s.levels, s.layers = 1+rnd.Intn(4), rnd.Intn(5), 1+rnd.Intn(4)
		for r := 0; r <= s.levels; r++ {
			s.precincts = append(s.precincts, byte(1+rnd.Intn(4))|byte(1+rnd.Intn(4))<<4)
		}
		h, _, err := parseMainHeader(s.codestream())
		if err != nil {
			t.Fatal(err)
		}
		progressions := func() (out []codestream.ProgressionOrderChange) {
			for n := rnd.Intn(8); n > 0; n-- {
				r, c := rnd.Intn(s.levels+1), rnd.Intn(s.comps)
				out = append(out, codestream.ProgressionOrderChange{
					ResolutionStart: uint8(r), ResolutionEnd: uint8(r + 1 + rnd.Intn(4)),
					ComponentStart: uint16(c), ComponentEnd: uint16(c + 1 + rnd.Intn(4)),
					LayerEnd: uint16(1 + rnd.Intn(s.layers+1)), ProgressionOrder: uint8(rnd.Intn(5)),
				})
			}
			return out
		}
		h.ProgressionOrderChanges = progressions()
		own := map[int]*codestream.Header{}
		for tile := 0; tile < gridTiles(h); tile++ {
			o := *h
			switch rnd.Intn(4) {
			case 0:
				if p := progressions(); len(p) > 0 {
					o.ProgressionOrderChanges = p
				}
				own[tile] = &o
			case 1:
				own[tile] = &o // another header with the same ones
			}
		}
		idx, err := describedBy(h, own)
		if err != nil {
			t.Fatal(err)
		}
		listed += len(idx.own)
		want := map[PacketAddress]bool{}
		for tile := 0; tile < gridTiles(h); tile++ {
			of := own[tile]
			if of == nil {
				of = h
			}
			g, x0, y0, x1, y1 := headerGrid(of, uint16(tile))
			pos := headerPosInfo(of, x0, y0, x1, y1, s.comps, g.numRes)
			if err := forEachTilePacket(of, g.numRes, s.comps, g.count, pos, math.MaxInt, func(l, r, c, p int) bool {
				want[PacketAddress{Tile: uint16(tile), Resolution: uint8(r), Layer: uint16(l), Component: uint8(c), Precinct: uint16(p)}] = true
				return true
			}); err != nil {
				t.Fatal(err)
			}
			for r := 0; r <= g.numRes; r++ {
				for c := 0; c <= s.comps; c++ {
					for _, p := range []int{0, g.count(min(r, g.numRes-1), min(c, s.comps-1)) - 1, g.count(min(r, g.numRes-1), min(c, s.comps-1))} {
						for l := 0; l <= s.layers; l++ {
							a := PacketAddress{Tile: uint16(tile), Resolution: uint8(r), Layer: uint16(l), Component: uint8(c), Precinct: uint16(max(p, 0))}
							if got := idx.describes(a); got != want[a] {
								t.Fatalf("trial %d: %+v described: %v, want %v", trial, a, got, want[a])
							}
						}
					}
				}
			}
		}
		if idx.Len() != len(want) {
			t.Fatalf("trial %d: %d packets described, want %d", trial, idx.Len(), len(want))
		}
		packets += len(want)
	}
	if listed < 100 || packets < 100000 {
		t.Errorf("%d lists made and %d packets: too few to hold anything", listed, packets)
	}
	t.Logf("%d lists made, %d packets", listed, packets)
}
