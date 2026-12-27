package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// requireTheTilesOrder holds what w lists of tiles of a header to the walk a
// reader makes of a tile that is there (forEachTilePacket), with no bound on
// it. It returns how many packets it compared.
func requireTheTilesOrder(t *testing.T, name string, w *absentWalk, h *codestream.Header, tiles, most int) int {
	t.Helper()
	compared := 0
	for tile := 0; tile < min(tiles, gridTiles(h)); tile++ {
		g, x0, y0, x1, y1 := headerGrid(h, uint16(tile))
		numComp := int(h.NumComponents)
		if packetsDescribed(h, g.numRes, numComp, g.count) > most {
			continue
		}
		var want, got []PacketAddress
		pos := headerPosInfo(h, x0, y0, x1, y1, numComp, g.numRes)
		if err := forEachTilePacket(h, g.numRes, numComp, g.count, pos, math.MaxInt, func(l, r, c, p int) bool {
			want = append(want, PacketAddress{Tile: uint16(tile), Resolution: uint8(r), Layer: uint16(l), Component: uint8(c), Precinct: uint16(p)})
			return true
		}); err != nil {
			t.Fatal(err)
		}
		w.each(absentTail{tile: uint16(tile), header: h}, func(a PacketAddress) { got = append(got, a) })
		if len(got) != len(want) {
			t.Fatalf("%s, tile %d: %d packets, want %d", name, tile, len(got), len(want))
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s, tile %d: packet %d is %+v, want %+v", name, tile, i, got[i], want[i])
			}
		}
		if n := len(want) / 2; n > 0 {
			i := n
			w.each(absentTail{tile: uint16(tile), header: h, from: n}, func(a PacketAddress) {
				if a != want[i] {
					t.Fatalf("%s, tile %d from packet %d: packet %d is %+v, want %+v", name, tile, n, i, a, want[i])
				}
				i++
			})
			if i != len(want) {
				t.Fatalf("%s, tile %d from packet %d: it ends at %d of %d", name, tile, n, i, len(want))
			}
		}
		compared += len(want)
	}
	return compared
}

// TestAbsentPacketsAreInTheOrderOfTheFile holds the order in which the packets
// that are not there are listed to that in which a reader reads them, over
// every codestream in testdata and, where they have been fetched, the
// conformance codestreams of ISO/IEC 15444-4.
func TestAbsentPacketsAreInTheOrderOfTheFile(t *testing.T) {
	files, packets := 0, 0
	conformance := os.Getenv("J2K_CONFORMANCE_DIR")
	if conformance == "" {
		conformance = filepath.Join("reference", "openjpeg-data")
	}
	for _, dir := range []string{"testdata", conformance} {
		before := files
		filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			at := bytes.Index(data, []byte{0xFF, 0x4F, 0xFF, 0x51}) // SOC and SIZ
			if at < 0 {
				return nil
			}
			idx, err := BuildPacketIndex(data[at:])
			if err != nil {
				return nil
			}
			files++
			w := newAbsentWalk(idx.header)
			packets += requireTheTilesOrder(t, path, w, idx.header, 100, 1<<17)
			for _, h := range idx.headers {
				if h != idx.header {
					packets += requireTheTilesOrder(t, path+", a tile's header", w, h, 100, 1<<17)
				}
			}
			return nil
		})
		t.Logf("%s: %d files", dir, files-before)
	}
	if files < 100 || packets < 5000 {
		t.Errorf("%d files and %d packets compared", files, packets)
	}
}

// TestAbsentPacketsAreInTheOrderOfAnyProgressions is the same over made headers,
// each with the main header's progressions and then a tile's own: with entries
// that add nothing, that overlap, and that reach past what the image has, and
// with components that have no sample in a tile.
func TestAbsentPacketsAreInTheOrderOfAnyProgressions(t *testing.T) {
	rnd := rand.New(rand.NewSource(157))
	packets := 0
	seen := map[string]int{}
	for trial := 0; trial < 3000; trial++ {
		s := baseHeader(uint32(1+rnd.Intn(60)), uint32(1+rnd.Intn(60)))
		s.xosiz, s.yosiz = uint32(rnd.Intn(int(s.xsiz))), uint32(rnd.Intn(int(s.ysiz)))
		s.xtsiz, s.ytsiz = s.xosiz+uint32(1+rnd.Intn(20)), s.yosiz+uint32(1+rnd.Intn(20))
		s.comps, s.levels, s.layers, s.order = 1+rnd.Intn(4), rnd.Intn(5), 1+rnd.Intn(4), byte(rnd.Intn(5))
		var by [8]uint8
		for i := range by {
			by[i] = uint8(1 + rnd.Intn(4))
		}
		s.sub = func(c int) (uint8, uint8) { return by[c], by[c+4] }
		if rnd.Intn(3) > 0 {
			for r := 0; r <= s.levels; r++ {
				s.precincts = append(s.precincts, byte(1+rnd.Intn(4))|byte(1+rnd.Intn(4))<<4)
			}
		}
		h, _, err := parseMainHeader(s.codestream())
		if err != nil {
			continue // a subsampling that leaves the image no sample
		}
		entries := func() (out []codestream.ProgressionOrderChange) {
			for n := rnd.Intn(7); n > 0; n-- {
				r, c := rnd.Intn(s.levels+1), rnd.Intn(s.comps)
				e := codestream.ProgressionOrderChange{
					ResolutionStart: uint8(r), ResolutionEnd: uint8(r + rnd.Intn(5)),
					ComponentStart: uint16(c), ComponentEnd: uint16(c + rnd.Intn(5)),
					LayerEnd: uint16(1 + rnd.Intn(s.layers+1)), ProgressionOrder: uint8(rnd.Intn(5)),
				}
				if int(e.ResolutionEnd) > s.levels+1 || int(e.ComponentEnd) > s.comps || int(e.LayerEnd) > s.layers {
					seen["past what the image has"]++
				}
				out = append(out, e)
			}
			return out
		}
		h.ProgressionOrderChanges = entries()
		w := newAbsentWalk(h)
		packets += requireTheTilesOrder(t, fmt.Sprintf("trial %d", trial), w, h, 40, 1<<16)
		own := *h
		own.ProgressionOrderChanges = append(h.ProgressionOrderChanges[:len(h.ProgressionOrderChanges):len(h.ProgressionOrderChanges)], entries()...)
		packets += requireTheTilesOrder(t, fmt.Sprintf("trial %d, a tile's own", trial), w, &own, 40, 1<<16)
		packets += requireTheTilesOrder(t, fmt.Sprintf("trial %d, the main header again", trial), w, h, 40, 1<<16)

		if len(h.ProgressionOrderChanges) == 0 {
			seen["no entries"]++
			continue
		}
		added := map[int]bool{}
		for _, of := range w.added {
			if of == nil {
				seen["a resolution of a component in no tile"]++
			}
			for _, a := range of {
				added[a.entry] = true
				if a.from > 0 {
					seen["overlapping"]++
				}
			}
		}
		if len(added) < len(h.ProgressionOrderChanges) {
			seen["an entry that adds nothing"]++
		}
	}
	for _, shape := range []string{"no entries", "past what the image has", "a resolution of a component in no tile", "overlapping", "an entry that adds nothing"} {
		if seen[shape] < 100 {
			t.Errorf("%s: %d times, too few to hold anything", shape, seen[shape])
		}
	}
	t.Logf("%d packets; %v", packets, seen)
}

// manyProgressions is a header of tiles one sample across with there of them in
// the codestream, each holding nothing, and as many progressions as it is asked
// for, in as many POC segments as they need. A.6.6 allows a header one, and
// this reader joins what more there are, as OpenJPEG does.
func manyProgressions(tiles uint32, there, comps, dense, layers, entries int, entry func(i int) []byte) []byte {
	s := baseHeader(tiles, 1)
	s.xtsiz, s.levels, s.exponent, s.comps, s.layers, s.tiles = 1, 32, 1, comps, layers, there
	s.sub = func(c int) (uint8, uint8) {
		if c < dense {
			return 1, 1
		}
		return 255, 1
	}
	const most = (math.MaxUint16 - 2) / 7
	for i := 0; i < entries; i++ {
		if i%most == 0 {
			s.segments = binary.BigEndian.AppendUint16(append(s.segments, 0xFF, 0x5F), uint16(2+7*min(entries-i, most)))
		}
		s.segments = append(s.segments, entry(i)...)
	}
	return s.codestream()
}

// everything is progressions over all there is, after one over component 0,
// where the reading of a tile that holds nothing ends.
func everything(i int) []byte {
	if i == 0 {
		return pocEntry(0, 0, 1, 33, 1, LRCP)
	}
	return pocEntry(0, 0, 1, 33, 0, LRCP)
}

// withRegions gives every tile-part an RGN segment, which changes the tile's
// header and none of its progressions.
func withRegions(cs []byte) []byte {
	first := bytes.Index(cs, []byte{0xFF, 0x90, 0, 10})
	out := append([]byte{}, cs[:first]...)
	for at := first; at+14 <= len(cs); at += 14 {
		part := append([]byte{}, cs[at:at+12]...)
		binary.BigEndian.PutUint32(part[6:], 14+7)
		out = append(append(out, part...), 0xFF, 0x5E, 0, 5, 0, 0, 1, 0xFF, 0x93)
	}
	return append(out, 0xFF, 0xD9)
}

// TestProgressionsAreGoneThroughOnceForAllTiles holds what 7,000 and 28,083
// progressions add to the reading of thousands of tiles that hold nothing. The index
// sorted them again for each, 2.5 s for the first file, and did still for a tile
// with a header of its own that has the same ones (defect 157).
func TestProgressionsAreGoneThroughOnceForAllTiles(t *testing.T) {
	// 2,000 with a header of their own: more, of 256 components, are refused.
	const own = 2000
	file := func(tiles, entries int) []byte {
		return manyProgressions(uint32(tiles), tiles, 256, 1, 1, entries, everything)
	}
	// Two are the least that give every component its packets.
	for _, c := range []struct {
		name        string
		cs, control []byte
	}{
		{"7,000", file(3400, 7000), file(3400, 2)},
		{"three POC segments", file(3400, 3*9361), file(3400, 2)},
		{"7,000, each tile with an RGN", withRegions(file(own, 7000)), withRegions(file(own, 2))},
	} {
		run := func(cs []byte) func() error {
			return func() error { _, err := BuildPacketIndex(cs); return err }
		}
		if err := errors.Join(run(c.control)(), run(c.cs)()); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		took, base, ok := timesControl("progressions of the main header, "+c.name, 512<<20, 10, run(c.control), run(c.cs))
		if !ok {
			t.Errorf("%s: a %d-byte codestream took %v, and with two progressions %v: past ten times", c.name, len(c.cs), took, base)
		}
		t.Logf("%s: %d bytes, %v against %v", c.name, len(c.cs), took, base)
	}

	idx, err := BuildPacketIndex(withRegions(file(own, 7000)))
	if err != nil {
		t.Fatal(err)
	}
	w := newAbsentWalk(idx.header)
	w.moveTo(idx.header, 0)
	listed := &w.added[32][0]
	h := idx.headers[1]
	if h == nil || h == idx.header || len(h.ROIShift) == 0 {
		t.Fatal("tile 1 has no header of its own")
	}
	if w.moveTo(h, 0); &w.added[32][0] != listed {
		t.Error("a tile with a header of its own had the main header's progressions listed again")
	}
}

// TestListingAbsentPacketsCostsWhatItLists counts the work of the walk over
// the worst headers found, and not the time: what a tile goes through is
// never more than its packets. It then lists the packets of whole grids, which
// took minutes to hours when every tile went through every progression, and
// holds what that and the index allocate (defect 157).
func TestListingAbsentPacketsCostsWhatItLists(t *testing.T) {
	const tiles = codestream.MaxTiles
	for _, c := range []struct {
		name  string
		file  func(there int) []byte
		there int
	}{
		// Every entry names the whole tile, and only the first adds to it.
		{"the same entry again", func(there int) []byte {
			return manyProgressions(tiles, there, 8, 8, 1, 9000, func(int) []byte { return pocEntry(0, 0, 1, 33, 0, LRCP) })
		}, 2000},
		// Each adds to a component that few tiles have, and names others that
		// all have and that it adds nothing to.
		{"entries for what few tiles have", func(there int) []byte {
			return manyProgressions(tiles, there, 256, 8, 2, 9000, func(i int) []byte {
				switch i {
				case 0:
					return pocEntry(0, 0, 1, 33, 31, PCRL)
				case 8999:
					return pocEntry(0, 0, 2, 33, 0, PCRL)
				}
				return pocEntry(0, 0, 1, uint8(1+(i/224)%32), uint8(32+i%224), PCRL)
			})
		}, 200},
		// 255 of 256 components are in one tile of 255, and take three bytes.
		{"few components in most tiles", func(there int) []byte {
			return manyProgressions(3400, there, 256, 1, 1, 7000, everything)
		}, 3400},
		{"three POC segments", func(there int) []byte {
			return manyProgressions(3400, there, 256, 1, 1, 3*9361, everything)
		}, 3400},
	} {
		idx, err := BuildPacketIndex(c.file(2))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		w := newAbsentWalk(idx.header)
		for tile := 0; tile < 300; tile++ {
			packets := 0
			w.each(absentTail{tile: uint16(tile), header: idx.header}, func(PacketAddress) { packets++ })
			if len(w.here) > packets {
				t.Fatalf("%s: tile %d goes through %d additions for %d packets", c.name, tile, len(w.here), packets)
			}
		}
		for _, there := range []int{1, c.there} {
			cs := c.file(there)
			var packets []Packet
			var grew uint64
			underHeapGuard(t.Name()+", "+c.name, 1<<30, func() {
				grew = allocatedBy(func() { packets, err = ExtractPackets(cs) })
			})
			if err != nil || len(packets) != idx.Len() {
				t.Errorf("%s, %d tiles there: %d packets and %v, want %d", c.name, there, len(packets), err, idx.Len())
			}
			t.Logf("%s, %d tiles there: %d bytes, %d packets, %d MiB allocated", c.name, there, len(cs), len(packets), grew>>20)
			if grew > (512<<20)*allocBudgetScale {
				t.Errorf("%s, %d tiles there: %d bytes had it allocate %d MiB", c.name, there, len(cs), grew>>20)
			}
		}
	}
}
