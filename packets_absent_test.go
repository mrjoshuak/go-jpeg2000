package jpeg2000

import (
	"bytes"
	"encoding/binary"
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
	if files < 100 || packets < 10000 {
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
// the codestream, each holding nothing, and 9,000 progressions.
func manyProgressions(tiles uint32, there, comps, dense, layers int, entry func(i int) []byte) []byte {
	const entries = 9000
	s := baseHeader(tiles, 1)
	s.xtsiz, s.levels, s.exponent, s.comps, s.layers, s.tiles = 1, 32, 1, comps, layers, there
	s.sub = func(c int) (uint8, uint8) {
		if c < dense {
			return 1, 1
		}
		return 255, 1
	}
	s.segments = binary.BigEndian.AppendUint16([]byte{0xFF, 0x5F}, 2+7*entries)
	for i := 0; i < entries; i++ {
		s.segments = append(s.segments, entry(i)...)
	}
	return s.codestream()
}

// TestListingAbsentPacketsCostsWhatItLists counts the work of the walk over
// the two worst headers found, and not the time: what a tile goes through is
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
			return manyProgressions(tiles, there, 8, 8, 1, func(int) []byte { return pocEntry(0, 0, 1, 33, 0, LRCP) })
		}, 2000},
		// Each adds to a component that few tiles have, and names others that
		// all have and that it adds nothing to.
		{"entries for what few tiles have", func(there int) []byte {
			return manyProgressions(tiles, there, 256, 8, 2, func(i int) []byte {
				switch i {
				case 0:
					return pocEntry(0, 0, 1, 33, 31, PCRL)
				case 8999:
					return pocEntry(0, 0, 2, 33, 0, PCRL)
				}
				return pocEntry(0, 0, 1, uint8(1+(i/224)%32), uint8(32+i%224), PCRL)
			})
		}, 200},
	} {
		idx, err := BuildPacketIndex(c.file(1))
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
