package jpeg2000

import (
	"fmt"
	"math"
	"slices"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// packetWalk visits the packets of the tiles of a codestream, one tile at a
// time, in the order the codestream has them (ISO/IEC 15444-1 B.12): for the
// decode, which reads them, for the packet index, which finds them, and for the
// packets a header describes and the codestream does not hold.
//
// It visits what there is. A tile is the resolutions of components that have a
// sample in it, each a packet or more, and what a progression adds to one is
// asked of progressions when its turn comes. So every step is a packet: a
// reader is stopped by the end of its data, and nothing else has to stop it.
// The walk used to go through every progression and all that each names, to find
// what was new in it, under a budget by the length of the data. A tile with
// little data and much that it does not have went past that with nothing wrong.
type packetWalk struct {
	header  *codestream.Header // the main header
	sampled *sampledComponents
	main    *progressions // of header
	// known is what has been asked of main, by component and then resolution.
	known [][]sentLayers
	// own is the progressions of the tile last walked that has others.
	own *ownProgressions

	// The tile being walked: the header in force for it, its progressions,
	// the components it has a sample of, where its precincts start, and its
	// resolutions of components, in order. A component is called by its place
	// in comps, here and by visit.
	h     *codestream.Header
	by    *progressions
	comps []int
	pos   posInfo
	parts []walkPart

	queue []int32 // of parts that have more to send: see due
	now   []addition
	in    []addition
	room  []addition
}

// walkPart is one resolution of one component of a tile: how many precincts it
// has, and which of the runs of layers added to it is next.
type walkPart struct {
	comp, res int32
	count     int
	k         int32
	next      layerRun
}

// addition is what the progression being walked adds to a part: the layers from
// from up to but not including to, of every precinct.
type addition struct {
	comp, res      int32
	count          int
	from, to, part int32
}

func (a addition) at() compRes { return compRes{int(a.comp), int(a.res)} }

// sentLayers is what progressions has said of one resolution of one component:
// the runs of layers added to it, in order, and whether those are all; and how
// many layers it is sent, if that has been asked.
type sentLayers struct {
	runs    []layerRun
	all     bool
	counted bool
	layers  int32
}

// ownProgressions is the progressions of a tile that has its own, and what has
// been asked of them, by the parts of the tile. The index keeps one for a tile
// from each of its tile-parts to the next.
type ownProgressions struct {
	*progressions
	header *codestream.Header
	tile   int
	known  []sentLayers
}

// newPacketWalk returns a walk for the tiles of a codestream with the given main
// header. A tile's own headers may change its progressions, and not its
// components, resolutions or precincts (tileHeader).
func newPacketWalk(h *codestream.Header, sampled *sampledComponents) *packetWalk {
	w := &packetWalk{header: h, sampled: sampled, main: newProgressions(h)}
	if len(h.ProgressionOrderChanges) > 0 {
		w.known = make([][]sentLayers, len(h.ComponentInfo))
	}
	for r := 0; r < h.CodingStyle.NumResolutions(); r++ {
		ppx, ppy := precinctExps(h.CodingStyle, r)
		w.pos.ppx, w.pos.ppy = append(w.pos.ppx, ppx), append(w.pos.ppy, ppy)
	}
	return w
}

// moveTo makes a tile the one that is walked. h is the header in force for it.
func (w *packetWalk) moveTo(h *codestream.Header, tile int) {
	pi, numRes := &w.pos, len(w.pos.ppx)
	pi.tx0, pi.ty0, pi.tx1, pi.ty1 = h.TileBounds(tile%int(h.NumTilesX), tile/int(h.NumTilesX))
	w.comps = w.sampled.in(pi.tx0, pi.ty0, pi.tx1, pi.ty1)
	pi.dx, pi.dy = pi.dx[:0], pi.dy[:0]
	pi.gridW = slices.Grow(pi.gridW[:0], len(w.comps)*numRes)[:len(w.comps)*numRes]
	w.parts = w.parts[:0]
	for i, c := range w.comps {
		dx, dy := subsampling(h, c)
		pi.dx, pi.dy = append(pi.dx, dx), append(pi.dy, dy)
		x0, y0, x1, y1 := ceilDivInt(pi.tx0, dx), ceilDivInt(pi.ty0, dy), ceilDivInt(pi.tx1, dx), ceilDivInt(pi.ty1, dy)
		first := len(w.parts)
		for r := numRes - 1; r >= 0; r-- {
			wide, high := precinctGridDims(x0, y0, x1, y1, numRes, r, pi.ppx[r], pi.ppy[r])
			if wide <= 0 || high <= 0 {
				break // nor has any below it a sample (B-14)
			}
			pi.gridW[i*numRes+r] = wide
			w.parts = append(w.parts, walkPart{comp: int32(i), res: int32(r), count: precinctsOf(wide, high)})
		}
		slices.Reverse(w.parts[first:])
		if i == 0 {
			w.parts = slices.Grow(w.parts, (len(w.comps)-1)*len(w.parts)) // most tiles have as many of each
		}
	}

	w.h, w.by = h, w.main
	if sameProgressions(h, w.header) {
		return
	}
	if w.own == nil || w.own.tile != tile || !sameProgressions(h, w.own.header) {
		w.own = &ownProgressions{newProgressions(h), h, tile, make([]sentLayers, len(w.parts))}
	}
	w.by = w.own.progressions
}

// asked returns what progressions has said of a part.
func (w *packetWalk) asked(part int32) *sentLayers {
	if w.by != w.main {
		return &w.own.known[part]
	}
	p := &w.parts[part]
	c := w.comps[p.comp]
	if w.known[c] == nil {
		w.known[c] = make([]sentLayers, w.main.numRes)
	}
	return &w.known[c][p.res]
}

// packets returns how many packets the tile has, held at the largest int. sent
// is those its progressions send, and all those there would be without a POC.
func (w *packetWalk) packets() (sent, all int) {
	var s, a uint64
	for i, p := range w.parts {
		layers := w.by.layers
		a = addSat(a, mulSat(uint64(p.count), uint64(layers)))
		if len(w.by.pocs) > 0 {
			of := w.asked(int32(i))
			if !of.counted {
				of.counted, of.layers = true, int32(w.by.sent(w.comps[p.comp], int(p.res)))
			}
			layers = int(of.layers)
		}
		s = addSat(s, mulSat(uint64(p.count), uint64(layers)))
	}
	return int(min(s, uint64(math.MaxInt))), int(min(a, uint64(math.MaxInt)))
}

// each visits the tile's packets after the first from, until visit returns
// false. It reports whether it came to the last.
func (w *packetWalk) each(from int, visit func(layer, res, comp, prec int) bool) bool {
	// The parts the first progression adds to are found by going through
	// them. A walk may end there, and is begun again for each tile-part.
	w.queue, w.now = slices.Grow(w.queue[:0], len(w.parts)), w.now[:0]
	entry := int32(math.MaxInt32)
	for i := range w.parts {
		w.parts[i].k, w.parts[i].next = 0, layerRun{}
		if w.advance(int32(i)) {
			w.queue = append(w.queue, int32(i))
			entry = min(entry, w.parts[i].next.entry)
		}
	}
	w.now = slices.Grow(w.now, len(w.queue))
	rest := w.queue[:0]
	for _, i := range w.queue {
		if w.parts[i].next.entry == entry {
			w.add(i)
			continue
		}
		rest = append(rest, i)
	}
	w.queue = rest

	skip := func(l, r, c, p int) bool {
		if from > 0 {
			from--
			return true
		}
		return visit(l, r, c, p)
	}
	for sorted := false; len(w.now) > 0; {
		order := w.h.CodingStyle.ProgressionOrder
		if len(w.by.pocs) > 0 {
			order = w.by.pocs[entry].ProgressionOrder
		}
		adds := uint64(0)
		for _, a := range w.now {
			adds = addSat(adds, mulSat(uint64(a.count), uint64(a.to-a.from)))
		}
		if adds <= uint64(from) {
			from -= int(adds)
		} else if !w.progression(codestream.ProgressionOrder(order), w.now, skip) {
			return false
		}

		if !sorted {
			for i := len(w.queue)/2 - 1; i >= 0; i-- {
				w.sink(i)
			}
			sorted = true
		}
		for _, a := range w.now {
			w.parts[a.part].k++
			if w.advance(a.part) {
				w.wait(a.part)
			}
		}
		w.now = w.now[:0]
		if len(w.queue) > 0 {
			entry = w.parts[w.queue[0]].next.entry
		}
		for len(w.queue) > 0 && w.parts[w.queue[0]].next.entry == entry {
			w.add(w.due())
		}
	}
	return true
}

// addresses visits the packets of a tail, by their addresses.
func (w *packetWalk) addresses(t absentTail, visit func(addr PacketAddress)) {
	w.moveTo(t.header, int(t.tile))
	w.each(t.from, func(l, r, c, p int) bool {
		visit(PacketAddress{Tile: t.tile, Resolution: uint8(r), Layer: uint16(l), Component: uint8(w.comps[c]), Precinct: uint16(p)})
		return true
	})
}

// add puts what is added to a part next into the progression to be walked.
func (w *packetWalk) add(part int32) {
	p := &w.parts[part]
	w.now = append(w.now, addition{p.comp, p.res, p.count, p.next.from, p.next.to, part})
}

// advance finds run k of the layers of a part, given the one before it, and
// reports whether there is one.
func (w *packetWalk) advance(part int32) bool {
	p := &w.parts[part]
	e, reached := 0, 0
	if p.k > 0 {
		e, reached = int(p.next.entry)+1, int(p.next.to)
	}
	ok := false
	if len(w.by.pocs) == 0 {
		p.next, ok = w.by.from(w.comps[p.comp], int(p.res), e, reached)
		return ok
	}
	of := w.asked(part)
	if int(p.k) < len(of.runs) {
		p.next = of.runs[p.k]
		return true
	}
	if of.all {
		return false
	}
	if p.next, ok = w.by.from(w.comps[p.comp], int(p.res), e, reached); !ok {
		of.all = true
		return false
	}
	of.runs = append(of.runs, p.next)
	return true
}

// wait puts a part in the queue, a binary heap.
func (w *packetWalk) wait(part int32) {
	q := append(w.queue, part)
	for i := len(q) - 1; i > 0; {
		up := (i - 1) / 2
		if !w.before(q[i], q[up]) {
			break
		}
		q[up], q[i] = q[i], q[up]
		i = up
	}
	w.queue = q
}

// due takes from the queue the part whose next run is of the earliest entry,
// and of two the first in the tile.
func (w *packetWalk) due() int32 {
	first, end := w.queue[0], len(w.queue)-1
	w.queue[0] = w.queue[end]
	w.queue = w.queue[:end]
	w.sink(0)
	return first
}

func (w *packetWalk) sink(i int) {
	q := w.queue
	for {
		least := i
		for down := 2*i + 1; down <= 2*i+2 && down < len(q); down++ {
			if w.before(q[down], q[least]) {
				least = down
			}
		}
		if least == i {
			return
		}
		q[i], q[least] = q[least], q[i]
		i = least
	}
}

func (w *packetWalk) before(a, b int32) bool {
	x, y := w.parts[a].next.entry, w.parts[b].next.entry
	return x < y || x == y && a < b
}

// runOf is how many of the first of s have the key of the first.
func runOf(s []addition, key func(a addition) int32) int {
	n := 1
	for n < len(s) && key(s[n]) == key(s[0]) {
		n++
	}
	return n
}

// byRes puts resolutions in order and the components of each in order.
func byRes(a, b addition) int {
	if a.res != b.res {
		return int(a.res - b.res)
	}
	return int(a.comp - b.comp)
}

// progression visits what one progression adds to the tile, in its order
// (B.12.1), until visit returns false, and reports whether it came to the end.
// added is in order of component, and each component's resolutions in order.
func (w *packetWalk) progression(order codestream.ProgressionOrder, added []addition, visit func(l, r, c, p int) bool) bool {
	// Outside every other loop is the resolution, in two of the orders, or
	// the component, in one.
	outer := func(addition) int32 { return 0 }
	switch order {
	case codestream.RLCP, codestream.RPCL:
		outer = func(a addition) int32 { return a.res }
	case codestream.CPRL:
		outer = func(a addition) int32 { return a.comp }
	}
	if order != codestream.PCRL && order != codestream.CPRL {
		slices.SortFunc(added, byRes)
	}
	for len(added) > 0 {
		n := runOf(added, outer)
		walk := w.byLayer
		if order == codestream.RPCL || order == codestream.PCRL || order == codestream.CPRL {
			walk = w.byPosition
		}
		if !walk(added[:n], visit) {
			return false
		}
		added = added[n:]
	}
	return true
}

// byLayer visits a layer of all of them and then the next. They end at the same
// layer, the progression's, and begin where each had reached: between two of
// those the ones that take part are the same, and those that join are put in
// their places among them. That costs no more than the layer that follows.
func (w *packetWalk) byLayer(added []addition, visit func(l, r, c, p int) bool) bool {
	in, waiting := added, w.room[:0]
	if slices.ContainsFunc(added, func(a addition) bool { return a.from != added[0].from }) {
		waiting = append(waiting, added...)
		slices.SortStableFunc(waiting, func(a, b addition) int { return int(a.from - b.from) })
		w.room = waiting
		in = w.in[:0]
	}
	l, to := added[0].from, added[0].to
	for l < to {
		if len(waiting) > 0 {
			n := runOf(waiting, func(a addition) int32 { return a.from })
			l = waiting[0].from
			in = merge(in, waiting[:n])
			w.in, waiting = in, waiting[n:]
		}
		end := to
		if len(waiting) > 0 {
			end = waiting[0].from
		}
		for ; l < end; l++ {
			for i := range in {
				a := &in[i]
				for p := 0; p < a.count; p++ {
					if !visit(int(l), int(a.res), int(a.comp), p) {
						return false
					}
				}
			}
		}
	}
	return true
}

// merge puts more into in, both in the order of byRes.
func merge(in, more []addition) []addition {
	i, j := len(in)-1, len(more)-1
	in = append(in, more...)
	for at := len(in) - 1; j >= 0; at-- {
		if i >= 0 && byRes(in[i], more[j]) > 0 {
			in[at] = in[i]
			i--
			continue
		}
		in[at] = more[j]
		j--
	}
	return in
}

// byPosition visits the precincts of all of them by where they start, and the
// layers of each together.
func (w *packetWalk) byPosition(added []addition, visit func(l, r, c, p int) bool) bool {
	of := make([]compRes, len(added))
	for i, a := range added {
		of[i] = a.at()
	}
	return w.pos.eachStartOf(of, func(r, c, p int) bool {
		i, _ := slices.BinarySearchFunc(added, compRes{c, r}, func(a addition, b compRes) int { return a.at().order(b) })
		a := &added[i]
		if p >= a.count {
			return true
		}
		for l := a.from; l < a.to; l++ {
			if !visit(int(l), r, c, p) {
				return false
			}
		}
		return true
	})
}

// checkSent refuses the tile being walked where its data goes on, for after
// bytes, past the last packet its POC entries send, and they leave packets of it
// out. Those bytes are packets of no progression: "In the case where a POC marker segment is used,
// the progression of every packet in the codestream (or for that tile of the
// codestream) shall be defined in one or more POC marker segments" (ISO/IEC
// 15444-1 A.6.6). They were left out, and where an entry named nothing the tile
// was, with no error. The decode refuses it, the packet index, and a
// progressive decoder made from the codestream, whatever the tolerance.
//
// Neither half is a fault by itself. A tile whose data ends where its entries
// end holds what they define, as one cut to fewer layers does (B.11). And bytes
// after the last packet a tile has are ignored, with a POC and without one.
//
// A POC that names packets in another order than they lie in has them misread,
// and a packet misread as longer than the rest of the tile leaves no bytes after
// it. That is not told from a tile cut inside its last packet, which B.11 allows.
func (w *packetWalk) checkSent(tile, after int) error {
	if len(w.by.pocs) == 0 || after == 0 {
		return nil
	}
	if sent, all := w.packets(); sent < all {
		return fmt.Errorf("jpeg2000: tile %d: its POC marker segments define the progression of %d of its %d packets, and it holds "+
			"%d bytes more, whose progression ISO/IEC 15444-1 A.6.6 has them define too", tile, sent, all, after)
	}
	return nil
}
