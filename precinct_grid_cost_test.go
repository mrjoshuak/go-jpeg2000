package jpeg2000

import "testing"

// TestWhatATileSetsAsideIsCounted indexes files of tiles that are there, hold
// nothing, and have samples of few of the resolutions their header describes. What
// that costs is held to the resolutions that have some, which is what the budget
// on them counts (resolutionRefusal), and to a little for each tile-part. The
// first file had the index keep 620 MiB for its 57 KB, a place for each of
// 8,448 resolutions in 4,000 tiles (defect 158).
//
// Under the race detector it is every other file. They are indexed on one
// goroutine, which takes nothing from a pool, so that build holds nothing here
// but the counts. All are indexed without it.
func TestWhatATileSetsAsideIsCounted(t *testing.T) {
	first := func(dense int) func(c int) (uint8, uint8) {
		return func(c int) (uint8, uint8) {
			if c < dense {
				return 1, 1
			}
			return 255, 1
		}
	}
	for i, c := range []struct {
		name   string
		grid   uint32
		there  int
		dense  int
		levels int
		order  byte
	}{
		{"one component of 256 in every tile", 65535, 4000, 1, 32, 0},
		{"the same, by position", 65535, 4000, 1, 32, 2},
		{"every tile there", 4096, 4096, 1, 32, 0},
		// The most the budget lets a file have set up.
		{"256 components in one resolution", 65535, 2048, 256, 0, 0},
		{"eight components in 28,000 tiles", 65535, 28000, 8, 32, 0},
	} {
		if underRaceDetector && i%2 != 1 {
			continue
		}
		s := baseHeader(c.grid, 1)
		s.xtsiz, s.levels, s.exponent, s.comps, s.order, s.tiles = 1, c.levels, 1, 256, c.order, c.there
		s.sub = first(c.dense)
		cs := s.codestream()
		var idx *PacketIndex
		var err error
		var grew uint64
		underHeapGuard(t.Name()+", "+c.name, 256<<20, func() {
			grew = allocatedBy(func() { idx, err = BuildPacketIndex(cs) })
		})
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		counted := uint64(0)
		for tile := range idx.headers {
			x0, y0, x1, y1 := idx.header.TileBounds(int(tile), 0)
			n, _ := tileResolutions(idx.header, newSampledComponents(idx.header).in(x0, y0, x1, y1), x0, y0, x1, y1)
			counted += n
		}
		allowed := 4<<20 + 200*counted + 2048*uint64(c.there)
		t.Logf("%s: %d bytes, %d resolutions counted, %d KiB allocated of %d", c.name, len(cs), counted, grew>>10, allowed>>10)
		if grew > allowed*allocBudgetScale {
			t.Errorf("%s: %d bytes and %d resolutions had the index allocate %d MiB, over %d", c.name, len(cs), counted, grew>>20, allowed>>20)
		}
	}
}
