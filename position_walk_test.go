package jpeg2000

import (
	"bytes"
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// The positional progression orders are written in the standard as loops
// over every sample position of a tile, with a test at each one of whether a
// precinct starts there (ISO/IEC 15444-1 B.12.1.3 to B.12.1.5). The library
// does not visit every position. This file holds what it does visit to those
// loops written out as the standard has them, and to the walk it replaced.

// walkTile is a tile's geometry as the position loops need it.
type walkTile struct {
	tx0, ty0, tx1, ty1 int
	sub                [][2]int // XRsiz and YRsiz of each component
	exps               [][2]int // PPx and PPy of each resolution, lowest first
}

func (g walkTile) String() string {
	return fmt.Sprintf("tile (%d,%d)-(%d,%d), subsampling %v, precinct exponents %v", g.tx0, g.ty0, g.tx1, g.ty1, g.sub, g.exps)
}

func (g walkTile) posInfo() *posInfo {
	return newPosInfo(g.tx0, g.ty0, g.tx1, g.ty1, len(g.sub), len(g.exps),
		func(c int) (int, int) { return g.sub[c][0], g.sub[c][1] },
		func(r int) (int, int) { return g.exps[r][0], g.exps[r][1] })
}

// corners returns the corners of resolution r of component c, by B.5: the
// tile's corners over the subsampling, rounded up, and that over
// 2^(NL-r), rounded up.
func (g walkTile) corners(r, c int) (trx0, try0, trx1, try1 int) {
	up := func(a, b int) int { return (a + b - 1) / b }
	n := 1 << (len(g.exps) - 1 - r)
	return up(up(g.tx0, g.sub[c][0]), n), up(up(g.ty0, g.sub[c][1]), n),
		up(up(g.tx1, g.sub[c][0]), n), up(up(g.ty1, g.sub[c][1]), n)
}

// precincts returns how many precincts resolution r of component c has, by
// B.6: numprecinctswide is ceil(trx1/2^PPx) - floor(trx0/2^PPx) where the
// resolution has samples across and 0 where it has none, and the same down.
func (g walkTile) precincts(r, c int) int {
	if c >= len(g.sub) || r >= len(g.exps) {
		return 0
	}
	trx0, try0, trx1, try1 := g.corners(r, c)
	if trx1 <= trx0 || try1 <= try0 {
		return 0
	}
	px, py := 1<<g.exps[r][0], 1<<g.exps[r][1]
	return ((trx1+px-1)/px - trx0/px) * ((try1+py-1)/py - try0/py)
}

type walked struct{ l, r, c, p int }

// standardWalk is the loops of B.12.1.3 (RPCL), B.12.1.4 (PCRL) and
// B.12.1.5 (CPRL) as the standard writes them: every position of the tile,
// and at each one the test
//
//	(y divisible by YRsiz*2^(PPy+NL-r)) OR
//	((y = ty0) AND (try0*2^(NL-r) NOT divisible by 2^(PPy+NL-r)))
//
// and the same in x, followed by "for the next precinct, k, if one exists".
// The precinct is therefore a count kept for each resolution of each
// component and not a figure worked from the position.
func standardWalk(order codestream.ProgressionOrder, rg packetRange, g walkTile) []walked {
	nl := len(g.exps) - 1
	next := map[[2]int]int{}
	var out []walked
	at := func(x, y, r, c int) {
		if c >= len(g.sub) || r >= len(g.exps) {
			return
		}
		trx0, try0, _, _ := g.corners(r, c)
		n := nl - r
		spanY, spanX := g.sub[c][1]<<(g.exps[r][1]+n), g.sub[c][0]<<(g.exps[r][0]+n)
		okY := y%spanY == 0 || (y == g.ty0 && (try0<<n)%(1<<(g.exps[r][1]+n)) != 0)
		okX := x%spanX == 0 || (x == g.tx0 && (trx0<<n)%(1<<(g.exps[r][0]+n)) != 0)
		if !okY || !okX {
			return
		}
		k := next[[2]int{r, c}]
		if k >= g.precincts(r, c) {
			return
		}
		next[[2]int{r, c}] = k + 1
		for l := 0; l < rg.layEnd; l++ {
			out = append(out, walked{l, r, c, k})
		}
	}
	switch order {
	case codestream.RPCL:
		for r := rg.resStart; r < rg.resEnd; r++ {
			for y := g.ty0; y < g.ty1; y++ {
				for x := g.tx0; x < g.tx1; x++ {
					for c := rg.compStart; c < rg.compEnd; c++ {
						at(x, y, r, c)
					}
				}
			}
		}
	case codestream.PCRL:
		for y := g.ty0; y < g.ty1; y++ {
			for x := g.tx0; x < g.tx1; x++ {
				for c := rg.compStart; c < rg.compEnd; c++ {
					for r := rg.resStart; r < rg.resEnd; r++ {
						at(x, y, r, c)
					}
				}
			}
		}
	case codestream.CPRL:
		for c := rg.compStart; c < rg.compEnd; c++ {
			for y := g.ty0; y < g.ty1; y++ {
				for x := g.tx0; x < g.tx1; x++ {
					for r := rg.resStart; r < rg.resEnd; r++ {
						at(x, y, r, c)
					}
				}
			}
		}
	}
	return out
}

// latticeWalk is the walk as it was before it went from start to start: a
// stride across and a stride down, each the greatest common divisor of the
// spacing of every resolution of every component the progression covers,
// and every one of them tested at every point of that lattice.
func latticeWalk(order codestream.ProgressionOrder, rg packetRange, g walkTile, numPrec func(r, c int) int) []walked {
	pos := g.posInfo()
	gcd := func(a, b int64) int64 {
		for b != 0 {
			a, b = b, a%b
		}
		return a
	}
	stride := func(rg packetRange) (int64, int64) {
		var sx, sy int64
		for c := rg.compStart; c < rg.compEnd && c < len(pos.dx); c++ {
			for r := rg.resStart; r < rg.resEnd && r < len(pos.ppx); r++ {
				dx, dy := pos.refSpan(r, c)
				sx, sy = gcd(sx, dx<<uint(pos.ppx[r])), gcd(sy, dy<<uint(pos.ppy[r]))
			}
		}
		return max(sx, 1), max(sy, 1)
	}
	after := func(v int, step int64, end int) int {
		if n := (int64(v)/step + 1) * step; n < int64(end) {
			return int(n)
		}
		return end
	}
	// The test the lattice walk made at each point, as it was: whether a
	// precinct of resolution r of component c starts at (x, y), and which.
	precAt := func(x, y, r, c int) (int, bool) {
		if c >= len(pos.dx) || r >= len(pos.ppx) {
			return 0, false
		}
		dx, dy := pos.refSpan(r, c)
		trx0, try0 := ceilDiv64(int64(pos.tx0), dx), ceilDiv64(int64(pos.ty0), dy)
		ppx, ppy := uint(pos.ppx[r]), uint(pos.ppy[r])
		okX := int64(x)%(dx<<ppx) == 0 || (x == pos.tx0 && trx0%(1<<ppx) != 0)
		okY := int64(y)%(dy<<ppy) == 0 || (y == pos.ty0 && try0%(1<<ppy) != 0)
		w := pos.pw(r, c)
		if !okX || !okY || w <= 0 {
			return 0, false
		}
		i := ceilDiv64(int64(x), dx)>>ppx - trx0>>ppx
		j := ceilDiv64(int64(y), dy)>>ppy - try0>>ppy
		if i < 0 || j < 0 || i >= int64(w) {
			return 0, false
		}
		return int(j*int64(w) + i), true
	}
	var out []walked
	at := func(x, y, r, c int) {
		pn, ok := precAt(x, y, r, c)
		if !ok || pn >= numPrec(r, c) {
			return
		}
		for l := 0; l < rg.layEnd; l++ {
			out = append(out, walked{l, r, c, pn})
		}
	}
	switch order {
	case codestream.RPCL:
		for r := rg.resStart; r < rg.resEnd; r++ {
			one := rg
			one.resStart, one.resEnd = r, r+1
			sx, sy := stride(one)
			for y := g.ty0; y < g.ty1; y = after(y, sy, g.ty1) {
				for x := g.tx0; x < g.tx1; x = after(x, sx, g.tx1) {
					for c := rg.compStart; c < rg.compEnd; c++ {
						at(x, y, r, c)
					}
				}
			}
		}
	case codestream.PCRL:
		sx, sy := stride(rg)
		for y := g.ty0; y < g.ty1; y = after(y, sy, g.ty1) {
			for x := g.tx0; x < g.tx1; x = after(x, sx, g.tx1) {
				for c := rg.compStart; c < rg.compEnd; c++ {
					for r := rg.resStart; r < rg.resEnd; r++ {
						at(x, y, r, c)
					}
				}
			}
		}
	case codestream.CPRL:
		sx, sy := stride(rg)
		for c := rg.compStart; c < rg.compEnd; c++ {
			for y := g.ty0; y < g.ty1; y = after(y, sy, g.ty1) {
				for x := g.tx0; x < g.tx1; x = after(x, sx, g.tx1) {
					for r := rg.resStart; r < rg.resEnd; r++ {
						at(x, y, r, c)
					}
				}
			}
		}
	}
	return out
}

// libraryWalk is what forEachPacket visits of a range, up to limit packets (all of
// them for a limit below zero), and the count of this package's own
// precincts it was given.
func libraryWalk(order codestream.ProgressionOrder, rg packetRange, g walkTile, limit int) ([]walked, func(r, c int) int) {
	pos := g.posInfo()
	numPrec := func(r, c int) int {
		if c >= len(g.sub) || r >= len(g.exps) {
			return 0
		}
		up := func(a, b int) int { return (a + b - 1) / b }
		return precinctsOf(precinctGridDims(up(g.tx0, g.sub[c][0]), up(g.ty0, g.sub[c][1]),
			up(g.tx1, g.sub[c][0]), up(g.ty1, g.sub[c][1]), len(g.exps), r, g.exps[r][0], g.exps[r][1]))
	}
	inRange := func(r, c int) int {
		if r < rg.resStart || r >= rg.resEnd || c < rg.compStart || c >= rg.compEnd {
			return 0
		}
		return numPrec(r, c)
	}
	var out []walked
	forEachPacket(order, rg.layEnd, len(g.exps), len(g.sub), inRange, pos, func(l, r, c, p int) bool {
		if limit >= 0 && len(out) == limit {
			return false
		}
		out = append(out, walked{l, r, c, p})
		return true
	})
	return out, numPrec
}

func sameWalk(a, b []walked) (int, bool) {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return i, false
		}
	}
	return min(len(a), len(b)), len(a) == len(b)
}

// walkTiles returns the geometries the walks are compared on: a few written
// to be awkward, and 600 drawn from a fixed seed. Tiles are at most 80
// samples a side so that the standard's loops, which look at every one, stay
// cheap; a tile need not begin at the origin, components are subsampled by
// up to 7 and once by 255, and the precinct exponents differ across and
// down and from one resolution to the next, which is what leaves most of a
// common lattice without a precinct on it.
func walkTiles() []walkTile {
	out := []walkTile{
		// One grid fine across and coarse down, the other the reverse.
		{0, 0, 64, 64, [][2]int{{1, 1}}, [][2]int{{5, 0}, {1, 5}}},
		{0, 0, 64, 64, [][2]int{{1, 7}, {7, 1}}, [][2]int{{4, 0}, {1, 4}}},
		// A tile that begins off every grid, and a component whose first
		// column is on its precinct grid where the tile's corner is not.
		{3, 5, 70, 61, [][2]int{{1, 1}, {2, 2}}, [][2]int{{1, 1}, {1, 2}, {2, 1}}},
		{30, 30, 60, 60, [][2]int{{1, 1}, {2, 2}, {2, 2}}, [][2]int{{2, 2}, {2, 2}}},
		// A component with no samples, and one of a single sample.
		{1, 1, 40, 40, [][2]int{{1, 1}, {255, 255}}, [][2]int{{0, 0}, {1, 1}}},
		{250, 250, 260, 260, [][2]int{{255, 255}, {1, 1}}, [][2]int{{0, 0}, {1, 1}}},
		// No partition at all: one precinct to a resolution.
		{0, 0, 80, 50, [][2]int{{1, 1}, {2, 1}}, [][2]int{{15, 15}, {15, 15}, {15, 15}}},
	}
	rng := rand.New(rand.NewSource(67))
	subs := []int{1, 1, 1, 2, 2, 3, 4, 5, 7}
	for len(out) < 607 {
		g := walkTile{tx0: 0, ty0: 0}
		if rng.Intn(3) == 0 {
			g.tx0, g.ty0 = rng.Intn(40), rng.Intn(40)
		}
		g.tx1, g.ty1 = g.tx0+1+rng.Intn(80), g.ty0+1+rng.Intn(80)
		for c := 1 + rng.Intn(3); c > 0; c-- {
			g.sub = append(g.sub, [2]int{subs[rng.Intn(len(subs))], subs[rng.Intn(len(subs))]})
		}
		for r, n := 0, 1+rng.Intn(4); r < n; r++ {
			// An exponent of 0 is for the lowest resolution only (B.6).
			low := 1
			if r == 0 {
				low = 0
			}
			g.exps = append(g.exps, [2]int{low + rng.Intn(6), low + rng.Intn(6)})
		}
		out = append(out, g)
	}
	return out
}

// TestThePositionWalkVisitsWhatTheStandardsLoopsVisit holds the walk of the
// three positional orders to the loops of B.12.1.3 to B.12.1.5 written out,
// which look at every position of the tile, on 607 tiles and, for each, the
// whole tile and a part of it such as a progression order change names.
// The same packets have to come in the same order.
//
// It also holds it to the walk it replaced, which stepped a lattice, on the
// same tiles: the change was to be one of cost alone.
func TestThePositionWalkVisitsWhatTheStandardsLoopsVisit(t *testing.T) {
	rng := rand.New(rand.NewSource(12))
	packets, differ := 0, 0
	for i, g := range walkTiles() {
		// Under the race detector, the tiles written by hand and every
		// fourth of the rest: the whole of it is 2.6 s there.
		if underRaceDetector && i >= 7 && i%4 != 0 {
			continue
		}
		whole := packetRange{layEnd: 2, resEnd: len(g.exps), compEnd: len(g.sub)}
		part := packetRange{layEnd: 1 + rng.Intn(2)}
		part.resStart = rng.Intn(len(g.exps))
		part.resEnd = part.resStart + 1 + rng.Intn(len(g.exps)-part.resStart+1) // may name one resolution too many
		part.compStart = rng.Intn(len(g.sub))
		part.compEnd = part.compStart + 1 + rng.Intn(len(g.sub)-part.compStart+1)
		for _, rg := range []packetRange{whole, part} {
			for _, order := range []codestream.ProgressionOrder{codestream.RPCL, codestream.PCRL, codestream.CPRL} {
				got, numPrec := libraryWalk(order, rg, g, -1)
				packets += len(got)
				want := standardWalk(order, rg, g)
				if i, ok := sameWalk(got, want); !ok {
					differ++
					if differ <= 5 {
						t.Errorf("order %d over %+v of %v: %d packets where the standard's loops have %d, the same for the first %d",
							order, rg, g, len(got), len(want), i)
					}
					continue
				}
				was := latticeWalk(order, rg, g, numPrec)
				if i, ok := sameWalk(got, was); !ok {
					differ++
					if differ <= 5 {
						t.Errorf("order %d over %+v of %v: %d packets where the lattice walk had %d, the same for the first %d",
							order, rg, g, len(got), len(was), i)
					}
				}
			}
		}
	}
	if differ > 5 {
		t.Errorf("%d walks differ in all", differ)
	}
	if packets < 100000 && !underRaceDetector {
		t.Errorf("only %d packets were compared; the tiles are not what the test says they are", packets)
	}
	t.Logf("%d packets compared", packets)
}

// TestThePositionWalkStopsWhenItIsTold holds the walk to stopping where its
// visitor says to, which is how a reader ends it where the data ends: what
// it has visited by then is the beginning of the whole walk.
func TestThePositionWalkStopsWhenItIsTold(t *testing.T) {
	g := walkTile{3, 5, 70, 61, [][2]int{{1, 1}, {2, 2}}, [][2]int{{1, 1}, {1, 2}, {2, 1}}}
	rg := packetRange{layEnd: 2, resEnd: 3, compEnd: 2}
	for _, order := range []codestream.ProgressionOrder{codestream.RPCL, codestream.PCRL, codestream.CPRL} {
		all, _ := libraryWalk(order, rg, g, -1)
		if len(all) < 100 {
			t.Fatalf("order %d: %d packets in all", order, len(all))
		}
		for _, limit := range []int{0, 1, 2, 3, 17, len(all) / 2, len(all) - 1, len(all)} {
			got, _ := libraryWalk(order, rg, g, limit)
			if i, ok := sameWalk(got, all[:limit]); !ok {
				t.Errorf("order %d, told to stop at %d: visited %d, the same as the whole walk for the first %d", order, limit, len(got), i)
			}
		}
	}
}

// timeOf returns the least time f takes in three goes.
func timeOf(f func()) time.Duration {
	least := time.Duration(1 << 62)
	for i := 0; i < 3; i++ {
		start := time.Now()
		f()
		least = min(least, time.Since(start))
	}
	return least
}

// within reports whether f returns within limit, and how long it took. It
// is tried once, and twice more only if that was over, so that a stall on a
// busy machine is not taken for a cost and a cost is not waited for six
// times.
func within(limit time.Duration, f func()) (time.Duration, bool) {
	least := time.Duration(1 << 62)
	for i := 0; i < 3; i++ {
		start := time.Now()
		f()
		least = min(least, time.Since(start))
		if least <= limit {
			return least, true
		}
	}
	return least, false
}

// TestThePositionWalkTakesTheTimeOfWhatItVisits holds the walk of the three
// positional orders to the time as many packets take in LRCP, on tiles
// where the lattice PCRL and CPRL used to step is almost empty: the precincts of one resolution
// are two samples across and the full height, and those of the other the
// full width and two samples down, so a lattice fine enough for both has
// 8,192 points to a row and, after the first row, one precinct on each.
// The first 16,384 packets are 8,193 from the first row and one from each
// of 8,191 more. The lattice walk looked at 67 million points for them,
// half a second; going from start to start it is the 16,384.
//
// The second tile has two components subsampled 1x255 and 255x1 in place
// of two resolutions, which is the same shape from the other of the two
// things a precinct's spacing is made of.
//
// The limit is twenty times what LRCP takes for as many packets of the same
// tile, and 50 ms. LRCP has no position in it, so nothing that goes wrong
// with the walk of positions slows the measure it is held to; RPCL, which
// was never slow here, is walked by the same code now and is held with the
// other two.
func TestThePositionWalkTakesTheTimeOfWhatItVisits(t *testing.T) {
	const packets = 16384
	tiles := []walkTile{
		{0, 0, 16384, 1 << 20, [][2]int{{1, 1}}, [][2]int{{15, 0}, {1, 15}}},
		{0, 0, 16384, 1 << 20, [][2]int{{1, 255}, {255, 1}}, [][2]int{{15, 0}, {1, 15}}},
	}
	for _, g := range tiles {
		rg := packetRange{layEnd: 1, resEnd: len(g.exps), compEnd: len(g.sub)}
		n := 0
		walk := func(order codestream.ProgressionOrder) func() {
			return func() {
				got, _ := libraryWalk(order, rg, g, packets)
				n = len(got)
			}
		}
		control := timeOf(walk(codestream.LRCP))
		if n != packets {
			t.Fatalf("%v: LRCP has %d packets, and the test is built on %d", g, n, packets)
		}
		limit := 20*control + 50*time.Millisecond
		for _, order := range []codestream.ProgressionOrder{codestream.RPCL, codestream.PCRL, codestream.CPRL} {
			took, ok := within(limit, walk(order))
			if n != packets {
				t.Fatalf("%v: order %d has %d packets, and the test is built on %d", g, order, n, packets)
			}
			t.Logf("order %d: %d packets in %v; LRCP %v", order, n, took, control)
			if !ok {
				t.Fatalf("%v: the first %d packets in order %d took %v and in LRCP %v: the walk is looking at more than it visits",
					g, packets, order, took, control)
			}
		}
	}
}

// TestAPositionalOrderIsReadInTheTimeOfItsPackets holds the entry points
// that walk a tile's packets to the time they take for the same header in
// LRCP, on three codestreams in each positional order whose precincts
// leave the old walk's lattice nearly empty (defect 67). Each is a header and empty
// packets, a zero byte apiece (B.10.3).
//
// Listing the packets a codestream describes walks them all, so it needs no
// data to be slow: 86 bytes took ExtractPackets and AllAddresses 1.1 s
// each. An index and a decode walk as far as their data goes: 16,384 empty
// packets took BuildPacketIndex 1.2 s, and 12,288 took a decode at a
// reduction of five 0.8 s, in PCRL and CPRL. Each takes a few milliseconds
// now, as it always did in LRCP, which has no position in it and is the
// control and the limit: twenty times its time, and 100 ms.
func TestAPositionalOrderIsReadInTheTimeOfItsPackets(t *testing.T) {
	type file struct {
		name string
		spec headerSpec
		run  func(cs []byte) error
	}
	listing := baseHeader(32768, 16384)
	listing.levels, listing.precincts, listing.data = 1, []byte{0x0f, 0xf1}, nil

	indexed := baseHeader(16384, 1<<17)
	indexed.levels, indexed.precincts, indexed.data = 1, []byte{0x0f, 0xf1}, make([]byte, 16384)
	indexed.comps = 2
	indexed.sub = func(c int) (uint8, uint8) {
		if c == 0 {
			return 1, 255
		}
		return 255, 1
	}

	reduced := baseHeader(12288, 65536)
	reduced.precincts, reduced.data = []byte{0xff, 0xff, 0xff, 0xff, 0x1f, 0xf1}, make([]byte, 12288)

	files := []file{
		{"ExtractPackets of a header with no data", listing, func(cs []byte) error {
			ps, err := ExtractPackets(cs)
			if err == nil && len(ps) != 24576 {
				err = fmt.Errorf("%d packets; the header describes 16,384 and 8,192", len(ps))
			}
			return err
		}},
		{"AllAddresses of a header with no data", listing, func(cs []byte) error {
			idx, err := BuildPacketIndex(cs)
			if err == nil && len(idx.AllAddresses()) != 24576 {
				err = fmt.Errorf("%d addresses; the header describes 16,384 and 8,192", len(idx.AllAddresses()))
			}
			return err
		}},
		{"BuildPacketIndex of 16,384 empty packets", indexed, func(cs []byte) error {
			idx, err := BuildPacketIndex(cs)
			if err == nil && len(idx.entries) != 16384 {
				err = fmt.Errorf("%d packets read; the codestream holds 16,384", len(idx.entries))
			}
			return err
		}},
		{"a decode at a reduction of five of 12,288 empty packets", reduced, func(cs []byte) error {
			_, err := DecodeConfig(bytes.NewReader(cs), &Config{ReduceResolution: 5})
			return err
		}},
	}
	for _, f := range files {
		under := func(order byte) func() {
			s := f.spec
			s.order = order
			cs := s.codestream()
			return func() {
				underHeapGuard(t.Name()+", "+f.name, 512<<20, func() {
					if err := f.run(cs); err != nil {
						t.Fatalf("%s, order %d: %v", f.name, order, err)
					}
				})
			}
		}
		control := timeOf(under(0)) // LRCP
		limit := 20*control + 100*time.Millisecond
		for _, order := range []byte{2, 3, 4} { // RPCL, PCRL, CPRL
			took, ok := within(limit, under(order))
			t.Logf("%s, order %d: %v; LRCP %v", f.name, order, took, control)
			if !ok {
				t.Fatalf("%s: %v in order %d and %v in LRCP: the walk is looking at more than it visits", f.name, took, order, control)
			}
		}
	}
}
