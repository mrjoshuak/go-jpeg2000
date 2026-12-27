package jpeg2000

import (
	"slices"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// absentWalk lists the packets of tails, in the order of their tiles' walks and
// at the cost of what it lists.
//
// It is forEachTilePacket's order come at from the other side. That goes
// through the progressions of a tile, and every resolution of every component
// each one names, to find what is new in it. Where nothing is, it has still
// looked, which its budget holds to the bytes of the tile. A tail has no bytes,
// and there may be 65,535 of them under one header: 9,000 progressions that all
// name the whole tile kept ExtractPackets 5 s for 3,408 packets of 200 tiles,
// from 66 KB (defect 157).
//
// What a progression adds to a resolution of a component is the layers past the
// most an earlier one reached there (A.6.6), and that is the header's to say,
// the same in every tile. So it is worked out once, for the resolutions some
// tile has samples of, and a tile goes through what is added to the ones it
// has. Each of those is a packet or more.
type absentWalk struct {
	header *codestream.Header
	// added is what the progressions of header add to each resolution of each
	// component, at comp*numRes+res, nil until a tile has samples there.
	added [][]addition
	// The tile being walked: where its precincts start, how many of them each
	// resolution has, and what is added to the ones that have any.
	pos    posInfo
	counts []int
	here   []addition
}

// addition is what one progression adds to a resolution of a component: the
// layers from from up to but not including to, of every precinct.
type addition struct {
	compRes
	entry, from, to int
}

// newAbsentWalk returns a walk for the tiles of a codestream with the given main
// header. A tile's own headers may change its progressions, and not its
// components, resolutions or precincts (tileHeader).
func newAbsentWalk(h *codestream.Header) *absentWalk {
	n := h.CodingStyle.NumResolutions() * len(h.ComponentInfo)
	w := &absentWalk{header: h, added: make([][]addition, n), counts: make([]int, n)}
	w.pos.gridW = make([]int, n)
	for r := 0; r < h.CodingStyle.NumResolutions(); r++ {
		ppx, ppy := precinctExps(h.CodingStyle, r)
		w.pos.ppx, w.pos.ppy = append(w.pos.ppx, ppx), append(w.pos.ppy, ppy)
	}
	for _, ci := range h.ComponentInfo {
		w.pos.dx, w.pos.dy = append(w.pos.dx, int(ci.SubsamplingX)), append(w.pos.dy, int(ci.SubsamplingY))
	}
	return w
}

// addedTo returns what is added to a resolution of a component.
func (w *absentWalk) addedTo(at compRes) []addition {
	i := at.comp*len(w.pos.ppx) + at.res
	if w.added[i] != nil {
		return w.added[i]
	}
	layers := w.header.CodingStyle.Layers()
	pocs := w.header.ProgressionOrderChanges
	added := []addition{}
	if len(pocs) == 0 {
		added = append(added, addition{compRes: at, to: layers})
	}
	reached := 0
	for e := range pocs {
		poc := &pocs[e]
		// A component end of zero is the last component (Table A.32).
		if at.res < int(poc.ResolutionStart) || at.res >= int(poc.ResolutionEnd) ||
			at.comp < int(poc.ComponentStart) || at.comp >= int(poc.ComponentEnd) && poc.ComponentEnd != 0 {
			continue
		}
		if to := min(int(poc.LayerEnd), layers); to > reached {
			added = append(added, addition{compRes: at, entry: e, from: reached, to: to})
			reached = to
		}
	}
	w.added[i] = added
	return added
}

// moveTo makes a tile the one that is walked.
func (w *absentWalk) moveTo(h *codestream.Header, tile int) {
	if !sameProgressions(h, w.header) {
		clear(w.added)
	}
	w.header = h
	pi, numRes := &w.pos, len(w.pos.ppx)
	pi.tx0, pi.ty0, pi.tx1, pi.ty1 = h.TileBounds(tile%int(h.NumTilesX), tile/int(h.NumTilesX))
	w.here = w.here[:0]
	for c, dx := range pi.dx {
		dy := pi.dy[c]
		x0, y0, x1, y1 := ceilDivInt(pi.tx0, dx), ceilDivInt(pi.ty0, dy), ceilDivInt(pi.tx1, dx), ceilDivInt(pi.ty1, dy)
		// A resolution with no samples has none below it either (B-14).
		for r := numRes - 1; r >= 0; r-- {
			wide, high := precinctGridDims(x0, y0, x1, y1, numRes, r, pi.ppx[r], pi.ppy[r])
			if wide <= 0 || high <= 0 {
				break
			}
			i := c*numRes + r
			pi.gridW[i], w.counts[i] = wide, precinctsOf(wide, high)
			w.here = append(w.here, w.addedTo(compRes{c, r})...)
		}
	}
	slices.SortFunc(w.here, func(a, b addition) int { return a.entry - b.entry })
}

// each visits a tail's packets.
func (w *absentWalk) each(t absentTail, visit func(addr PacketAddress)) {
	w.moveTo(t.header, int(t.tile))
	seq := 0
	packet := func(l, r, c, p int) {
		if seq++; seq > t.from {
			visit(PacketAddress{Tile: t.tile, Resolution: uint8(r), Layer: uint16(l), Component: uint8(c), Precinct: uint16(p)})
		}
	}
	order := t.header.CodingStyle.ProgressionOrder
	for rest := w.here; len(rest) > 0; {
		n := runOf(rest, func(a addition) int { return a.entry })
		if pocs := t.header.ProgressionOrderChanges; len(pocs) > 0 {
			order = pocs[rest[0].entry].ProgressionOrder
		}
		w.progression(codestream.ProgressionOrder(order), rest[:n], packet)
		rest = rest[n:]
	}
}

// runOf is how many of the first of s have the key of the first.
func runOf(s []addition, key func(a addition) int) int {
	n := 1
	for n < len(s) && key(s[n]) == key(s[0]) {
		n++
	}
	return n
}

// progression visits what one progression adds to the tile, in its order
// (B.12.1). forEachPacketIn has the same orders over a whole range.
func (w *absentWalk) progression(order codestream.ProgressionOrder, added []addition, visit func(l, r, c, p int)) {
	byComp := order == codestream.PCRL || order == codestream.CPRL
	slices.SortFunc(added, func(a, b addition) int {
		if a.res != b.res && !byComp {
			return a.res - b.res
		}
		return a.compRes.order(b.compRes)
	})
	// Outside every other loop is the resolution, in two of the orders, or
	// the component, in one.
	outer := func(addition) int { return 0 }
	switch order {
	case codestream.RLCP, codestream.RPCL:
		outer = func(a addition) int { return a.res }
	case codestream.CPRL:
		outer = func(a addition) int { return a.comp }
	}
	for len(added) > 0 {
		n := runOf(added, outer)
		if byComp || order == codestream.RPCL {
			w.byPosition(added[:n], visit)
		} else {
			w.byLayer(added[:n], visit)
		}
		added = added[n:]
	}
}

// byLayer visits a layer of all of them and then the next. They end at the same
// layer, the progression's, and begin where each had reached: between two of
// those the ones that take part are the same, and are looked for once.
func (w *absentWalk) byLayer(added []addition, visit func(l, r, c, p int)) {
	starts := make([]int, 0, len(added)+1)
	for _, a := range added {
		starts = append(starts, a.from)
	}
	slices.Sort(starts)
	starts = append(slices.Compact(starts), added[0].to)
	in := make([]addition, 0, len(added))
	for i, start := range starts[:len(starts)-1] {
		in = in[:0]
		for _, a := range added {
			if a.from <= start {
				in = append(in, a)
			}
		}
		for l := start; l < starts[i+1]; l++ {
			for _, a := range in {
				for p := 0; p < w.counts[a.comp*len(w.pos.ppx)+a.res]; p++ {
					visit(l, a.res, a.comp, p)
				}
			}
		}
	}
}

// byPosition visits the precincts of all of them by where they start, and the
// layers of each together.
func (w *absentWalk) byPosition(added []addition, visit func(l, r, c, p int)) {
	of := make([]compRes, len(added))
	for i, a := range added {
		of[i] = a.compRes
	}
	w.pos.eachStartOf(of, func(r, c, p int) bool {
		if p >= w.counts[c*len(w.pos.ppx)+r] {
			return true
		}
		i, _ := slices.BinarySearchFunc(added, compRes{c, r}, func(a addition, b compRes) int { return a.compRes.order(b) })
		for l := added[i].from; l < added[i].to; l++ {
			visit(l, r, c, p)
		}
		return true
	})
}
