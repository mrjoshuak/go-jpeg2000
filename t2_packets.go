package jpeg2000

// Standard T2 packet decoding.
//
// Tile data in a conforming JPEG 2000 codestream is a sequence of packets, each
// with a tag-tree coded header naming which code-blocks contribute, how many
// coding passes each contributes and how many bytes those passes occupy.
//
// This library previously wrote and read a private container instead — a
// two-byte code-block count followed by a fixed-width table — and silently
// returned a blank image for anything else. That is why no external decoder
// could read our output and why we recovered nothing from theirs. Both
// directions are packets now, and the private container is gone.

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
	"github.com/mrjoshuak/go-jpeg2000/internal/entropy"
	"github.com/mrjoshuak/go-jpeg2000/internal/tcd"
)

// pktReader reads packet-header bits, applying the bit-unstuffing rule: a byte
// following one equal to 0xFF carries only seven bits.
// useSOP and useEPH come from the coding style (Table A.13) and say whether the
// tile data carries the two optional packet-delimiting markers. They are not
// decorative: a decoder that reads through an SOP segment takes six bytes of
// marker as packet header and recovers nothing from that point on.
//
// ht says the code-blocks are HT ones, which changes what a packet header may
// say about them; see readPacketBody.
type pktReader struct {
	data    []byte
	pos     int
	bitBuf  uint32
	bitCnt  uint
	lastFF  bool
	overrun bool
	// short says a packet body ran past the end of the data: the header
	// named more bytes than there are. cut is what the packet just read said
	// of code-blocks whose bytes it did not deliver: every one its header
	// named, when the data ends inside the header, and the one the data ends
	// inside and those after it, when it ends inside the body. Only a
	// decode's walk reads it (takeCut).
	//
	// got is the contributions it did deliver, for a walk that finds out
	// later that the packet was not what was read (packetLog).
	short    bool
	cut, got []packetPart
	// unfinished says the data ends inside something that belongs to a
	// packet and that a decode does without: the byte stuffed after a header
	// that ends in 0xFF, or an EPH marker. Only the packet index, which hands
	// out the bytes, reads it.
	unfinished bool
	// eph is what is known of the EPH markers the coding style declares; a
	// decode takes them where they are and does not ask. Where it declares
	// none, ephAbsent says a header has ended without one.
	eph ephState
	// undeclared is the marker the packet just read has and the coding style
	// does not declare: errUndeclaredSOP or errUndeclaredEPH, or nil.
	// A packet that has one and a value no codestream holds (packetValueError)
	// is refused for what comes first in it, by every reader: an SOP marker
	// before the header is read, and the value before an EPH marker, since where
	// the header ends is then not known.
	undeclared error
	useSOP     bool
	useEPH     bool
	ht         bool
	// roiShift is the largest RGN shift of any component (A.6.3).
	roiShift uint8
}

// ephState is whether the packet headers of a tile that declares EPH markers
// have them. Releases of this library before v1.5.9 declared them and wrote
// none, and where such a file's data ends after a packet header no marker is
// missing.
type ephState int8

const (
	ephUnknown  ephState = iota // no header has shown either
	ephPresumed                 // nor has one, and the tile ends early
	ephSeen
	ephAbsent
)

// An SOP segment "shall not be used unless indicated that it is allowed", and
// an EPH marker "if and only if indicated" (ISO/IEC 15444-1 A.8.1, A.8.2), so a
// file that has either undeclared is malformed. It can be told, and is refused
// under either Tolerance: a packet header does not begin with 0xFF91, since a
// zero bit is stuffed after 0xFF (B.10.1), and what follows one, a code-block's
// data or the next header, does not begin with 0xFF92 (D.4; ISO/IEC 15444-15
// 7.1.1). Read on, the marker is taken for packet data, and every sample after
// it is wrong.
var (
	errUndeclaredSOP = errors.New("jpeg2000: malformed codestream: a packet has an SOP marker segment, " +
		"and the coding style (Scod) does not allow one")
	errUndeclaredEPH = errors.New("jpeg2000: malformed codestream: a packet header is followed by an EPH marker, " +
		"and the coding style (Scod) does not declare one")
)

// malformed reports that the packet just read shows its file to be malformed,
// and not itself to be damaged: it has a marker the file does not declare. An
// EPH marker follows every header or none, so where a header has ended without
// one, what looks like one later is damage.
func (r *pktReader) malformed() bool {
	return r.undeclared == errUndeclaredSOP || r.undeclared == errUndeclaredEPH && r.eph != ephAbsent
}

// marker reports whether the two bytes the reader stands on are 0xFF and code.
func (r *pktReader) marker(code byte) bool {
	return r.pos+2 <= len(r.data) && r.data[r.pos] == 0xFF && r.data[r.pos+1] == code
}

// newPktReader reads the packets of a tile coded as h describes.
func newPktReader(data []byte, h *codestream.Header) *pktReader {
	useSOP, useEPH := packetMarkers(h.CodingStyle.CodingStyle)
	r := &pktReader{data: data, useSOP: useSOP, useEPH: useEPH, ht: h.CodingStyle.UsesHT()}
	for _, s := range h.ROIShift {
		r.roiShift = max(r.roiShift, s)
	}
	return r
}

// packetMarkers reports whether an Scod byte declares SOP marker segments
// before packets and EPH markers after packet headers.
func packetMarkers(style uint8) (useSOP, useEPH bool) {
	return style&codestream.CodingStyleSOP != 0, style&codestream.CodingStyleEPH != 0
}

// skipSOP steps over a start-of-packet marker segment (A.8.1): the 0xFF91
// marker, a two-byte length of 4 and a two-byte packet counter, six bytes in
// all. SOP is permitted rather than required before any given packet even when
// the coding style allows it, so its absence is not an error and only an actual
// marker is consumed.
//
// One the coding style does not allow is left where it is, and noted.
func (r *pktReader) skipSOP() {
	if !r.useSOP {
		if r.marker(0x91) {
			r.undeclared = errUndeclaredSOP
		}
		return
	}
	if r.bitCnt != 0 {
		return
	}
	if r.pos+6 > len(r.data) {
		// No packet header begins with these two bytes (B.10.1), so the data
		// ends inside the segment and there is nothing of the packet to read.
		if r.marker(0x91) {
			r.pos, r.overrun = len(r.data), true
		}
		return
	}
	if !r.marker(0x91) {
		return
	}
	r.pos += 6
	r.lastFF = false
}

// skipEPH steps over the end-of-packet-header marker (A.8.2), which follows
// every packet header when the coding style declares it, including the single
// zero bit that is an empty packet's whole header. One the coding style does
// not declare is left where it is, and noted.
func (r *pktReader) skipEPH() {
	if !r.useEPH {
		if r.marker(0x92) {
			r.undeclared = errUndeclaredEPH
			return
		}
		r.eph = ephAbsent
		return
	}
	if r.pos+2 > len(r.data) {
		if r.eph == ephUnknown {
			r.eph = ephAbsent
		}
		r.unfinished = r.unfinished || r.eph != ephAbsent
		return
	}
	if !r.marker(0x92) {
		if r.eph != ephSeen {
			r.eph = ephAbsent
		}
		return
	}
	r.eph = ephSeen
	r.pos += 2
}

func (r *pktReader) readBit() uint32 {
	if r.bitCnt == 0 {
		if r.pos >= len(r.data) {
			r.overrun = true
			return 0
		}
		b := r.data[r.pos]
		r.pos++
		if r.lastFF {
			// Only seven bits after 0xFF; the high bit is the stuffed zero.
			r.bitBuf = uint32(b & 0x7F)
			r.bitCnt = 7
			r.lastFF = false
		} else {
			r.bitBuf = uint32(b)
			r.bitCnt = 8
			r.lastFF = b == 0xFF
		}
	}
	r.bitCnt--
	return (r.bitBuf >> r.bitCnt) & 1
}

func (r *pktReader) readBits(n uint) uint32 {
	v := uint32(0)
	for i := uint(0); i < n; i++ {
		v = (v << 1) | r.readBit()
	}
	return v
}

// align completes the current byte. A header ending on a 0xFF consumes the
// stuffed byte that follows it.
func (r *pktReader) align() {
	r.bitCnt = 0
	if r.lastFF {
		if r.pos < len(r.data) {
			r.pos++
		} else {
			r.unfinished = true
		}
		r.lastFF = false
	}
}

// tagTree is the tag tree of ISO/IEC 15444-1 Annex B.10. Values are coded
// incrementally against a rising threshold, and partial knowledge persists
// across queries, so a fresh unary decode per leaf is not equivalent except in
// the degenerate 1x1 case.
//
// Its nodes are made as a decode first comes down to them. A node nothing
// has come down to is as it would have been made, zero and not known, so
// when it is made changes nothing that is read; what it changes is that a
// tree costs what the packet headers have said of it and not what its band
// could hold, which is a third more nodes than code-blocks, and for the
// largest precinct there can be 2^26 of those.
type tagTree struct {
	root tagNode
	// nodes holds every node below the root, four children of one parent
	// together. They are referred to by index and never by pointer, because
	// appending moves them.
	nodes []tagNode
}

// tagNode is one node of a tag tree, and the whole of the tree of a band
// that has one code-block: a tree of one node is its root and its only leaf.
type tagNode struct {
	value int32
	known bool
	// kids is one more than the index in the tree's nodes of the first of
	// this node's four children, and 0 until a decode has come down past
	// it. A leaf has no children; the leaf of an inclusion tree keeps there
	// one more than the index of its code-block's state among the band's.
	kids int32
}

// tagRoot refers to a tree's root where an index refers to one of its nodes.
const tagRoot = -1

func (t *tagTree) node(i int32) *tagNode {
	if i == tagRoot {
		return &t.root
	}
	return &t.nodes[i]
}

// child returns the index of one of the four children of node i, making
// the four if nothing has come down past it before. across and down say
// which: 0 or 1 each.
func (t *tagTree) child(i int32, across, down int) int32 {
	n := t.node(i)
	if n.kids == 0 {
		first := int32(len(t.nodes))
		t.nodes = append(t.nodes, tagNode{}, tagNode{}, tagNode{}, tagNode{})
		n = t.node(i) // the append may have moved it
		n.kids = first + 1
	}
	return n.kids - 1 + int32(down*2+across)
}

// tagLevels returns how many levels the tag tree of a w by h band has: one
// for its leaves and one more each time halving, rounded up, leaves more
// than a single node.
func tagLevels(w, h int) int {
	levels := 1
	for w > 1 || h > 1 {
		w, h = (w+1)/2, (h+1)/2
		levels++
	}
	return levels
}

// settle brings one node up to date for a threshold: it is at least low,
// its parent's value, and bits are read until its value is known or has
// reached the threshold (B.10.2). It reports whether the value is known. A
// node already settled for this threshold is left as it is and reads
// nothing.
func (n *tagNode) settle(r *pktReader, low int32, threshold int) bool {
	if n.value < low {
		n.value = low
	}
	for !n.known && int(n.value) < threshold {
		if r.readBit() == 1 {
			n.known = true
		} else {
			n.value++
		}
		if r.overrun {
			return false
		}
	}
	return n.known
}

// decode returns the value of leaf (x, y) of a tree of the given number of
// levels and whether it is known, reading only as many bits as the standard
// requires: every node from the root down is settled for the threshold, and
// the first that is not known ends it.
func (t *tagTree) decode(r *pktReader, levels, x, y, threshold int) (int, bool) {
	low := int32(0)
	at := int32(tagRoot)
	for lvl := levels - 1; ; lvl-- {
		n := t.node(at)
		known := n.settle(r, low, threshold)
		low = n.value
		if !known || lvl == 0 {
			return int(low), known
		}
		at = t.child(at, (x>>uint(lvl-1))&1, (y>>uint(lvl-1))&1)
	}
}

// cbState is the decoder's per-code-block bookkeeping across layers. A
// code-block has one from the packet that first includes it.
type cbState struct {
	// at is the code-block's place in its band's grid, row by row.
	at         int
	zeroPlanes int
	lblock     int64
	data       []byte
	numPasses  int
	// passesSeen counts every coding pass the packet headers have signalled
	// for the block, in the layers that are kept and the ones that are not.
	passesSeen int
}

// bandGeometry describes one subband's code-block grid.
type bandGeometry struct {
	bandType int
	sb       subbandGeom
	// firstX and firstY are the indices of the first code-block of the
	// zero-anchored partition that this band overlaps; the grid below is
	// indexed from zero relative to them.
	firstX, firstY int
	cbX, cbY       int
	// cbW and cbH are the code-block dimensions actually in force here: B.7
	// clips the partition to the precinct, so a precinct smaller than the
	// declared code-block silently makes the blocks smaller.
	cbW, cbH int
	// The inclusion and zero-bit-plane tag trees (B.10.2).
	incl, imsb tagTree
	// states holds the state of each code-block a packet header has
	// included, in the order they were first included. One is referred to
	// by its index, and a pointer to one is not kept past the next
	// inclusion, which may move them all.
	states []cbState
}

// include gives code-block (x, y) its state, on the packet that first
// includes it, notes it in the block's leaf of the inclusion tree, and
// returns which of the band's states it is.
func (bg *bandGeometry) include(x, y int) int32 {
	if len(bg.states) == cap(bg.states) {
		// Room for four, and then for twice as many each time, and never
		// for more than the band has code-blocks: what is set aside follows
		// what has been included, and a band whose code-blocks are all
		// included holds exactly their states.
		grown := make([]cbState, len(bg.states), min(bg.cbX*bg.cbY, max(4, 2*len(bg.states))))
		copy(grown, bg.states)
		bg.states = grown
	}
	bg.states = append(bg.states, cbState{at: y*bg.cbX + x, lblock: 3})

	at := int32(tagRoot)
	for lvl := tagLevels(bg.cbX, bg.cbY) - 1; lvl > 0; lvl-- {
		at = bg.incl.child(at, (x>>uint(lvl-1))&1, (y>>uint(lvl-1))&1)
	}
	bg.incl.node(at).kids = int32(len(bg.states))
	return int32(len(bg.states) - 1)
}

// blocks returns the states of the band's included code-blocks in the order
// of the grid, row by row, which is the order they are decoded in. A packet
// header comes to them in that order, so they are in it already unless a
// later layer included one that lies before another's. The pointers are
// good until a packet header includes another code-block.
func (bg *bandGeometry) blocks() []*cbState {
	if len(bg.states) == 0 {
		return nil
	}
	out := make([]*cbState, len(bg.states))
	sorted := true
	for i := range out {
		out[i] = &bg.states[i]
		sorted = sorted && (i == 0 || out[i-1].at < out[i].at)
	}
	if !sorted {
		slices.SortFunc(out, func(a, b *cbState) int { return a.at - b.at })
	}
	return out
}

// bandGridFor builds the code-block grid of one resolution of one
// tile-component, which is what a packet's header describes.
//
// Every coordinate is absolute: ISO/IEC 15444-1 B.5 derives the subband
// coordinates from the tile-component's position in the image, and B.7 anchors
// the code-block partition at zero rather than at the band. A tile away from
// the image origin differs on both counts, so deriving them from the tile's
// size alone reads the packet headers of every tile but the first against the
// wrong grid.
//
// A resolution with no samples has no precinct, so the codestream holds no
// packet for it at all (B.6); that case returns nil.
// precinctExps returns the precinct exponents (PPx, PPy) in force at one
// resolution. Scod bit 0 signals an explicit partition; without it the maximal
// precinct applies (B.6), which is the single-precinct geometry this library
// used to assume everywhere.
func precinctExps(cs codestream.CodingStyleDefault, res int) (int, int) {
	if cs.CodingStyle&codestream.CodingStylePrecincts == 0 || res >= len(cs.PrecinctSizes) {
		return 15, 15
	}
	p := cs.PrecinctSizes[res]
	return int(p.WidthExp), int(p.HeightExp)
}

// precinctsFor builds the precinct partition of one resolution of one
// tile-component, and within each precinct the code-block grid of every band.
// One packet describes one precinct, so this is the unit the packet headers
// are read against.
//
// Every coordinate is absolute: ISO/IEC 15444-1 B.5 derives the subband
// coordinates from the tile-component's position in the image, B.6 anchors the
// precinct partition at zero in the resolution's own coordinates, and B.7
// anchors the code-block partition at zero as well. A tile away from the image
// origin differs on all three.
//
// Two things about a precinct are easy to get wrong and are both load-bearing
// here. Its band-space origin comes from the resolution origin halved, not from
// the band's own origin; and the code-block partition inside it is clipped to
// the precinct, so a precinct smaller than the declared code-block makes the
// blocks smaller rather than overflowing the precinct.
//
// A resolution with no samples has no precinct, so the codestream holds no
// packet for it at all (B.6); that case returns nil.
func precinctsFor(x0, y0, x1, y1, numRes, res, cbWidth, cbHeight, ppx, ppy int) [][]*bandGeometry {
	s := newPrecinctSet(x0, y0, x1, y1, numRes, res, cbWidth, cbHeight, ppx, ppy)
	if s == nil {
		return nil
	}
	precincts := make([][]*bandGeometry, s.count())
	for p := range precincts {
		precincts[p] = s.build(p)
	}
	return precincts
}

// precinctSet is the precinct partition of one resolution of one
// tile-component: how many precincts it has and where each lies, which is
// arithmetic on the header, and the precincts that have been built, which is
// memory. The two are kept apart because the first is the file's to declare
// and the second should follow what the file holds: a header may describe a
// precinct for every 2x2 samples of an image it has no data for.
//
// See precinctsFor for what a precinct is and where its coordinates come
// from. build makes one; at returns one, building it the first time it is
// asked for.
type precinctSet struct {
	numBands int
	bandType [3]int
	sb       [3]subbandGeom
	// The precinct grid of the resolution, anchored at zero (B-16).
	prcX0, prcY0 int
	npx, npy     int
	// A precinct's size in a band, as exponents, and the code-block's in
	// force there (B.7 clips the code-block partition to the precinct).
	bppx, bppy int
	ecbW, ecbH int
	// built holds the precincts that exist, by index, and is as long as the
	// highest one built: a precinct that has not been built is a nil entry
	// or past the end.
	built [][]*bandGeometry
}

// newPrecinctSet works out the partition and builds nothing. It returns nil
// for a resolution with no precincts.
func newPrecinctSet(x0, y0, x1, y1, numRes, res, cbWidth, cbHeight, ppx, ppy int) *precinctSet {
	rx0, ry0, rx1, ry1 := tileResCoords(x0, y0, x1, y1, numRes, res)
	if rx1 <= rx0 || ry1 <= ry0 {
		return nil
	}
	s := &precinctSet{numBands: 1, bppx: ppx, bppy: ppy}
	s.prcX0, s.prcY0 = rx0>>uint(ppx), ry0>>uint(ppy)
	s.npx, s.npy = precinctGridDims(x0, y0, x1, y1, numRes, res, ppx, ppy)
	if s.npx <= 0 || s.npy <= 0 {
		return nil
	}
	// In a band of resolution 0 the precinct keeps its size; above it the band
	// is half the resolution in each direction, so the precinct is too.
	if res > 0 {
		s.numBands = 3
		s.bppx, s.bppy = ppx-1, ppy-1
	}
	s.ecbW = min(cbWidth, 1<<uint(s.bppx))
	s.ecbH = min(cbHeight, 1<<uint(s.bppy))
	for b := 0; b < s.numBands; b++ {
		s.bandType[b] = entropy.BandLL
		if res > 0 {
			switch b {
			case bandHL:
				s.bandType[b] = entropy.BandHL
			case bandLH:
				s.bandType[b] = entropy.BandLH
			default:
				s.bandType[b] = entropy.BandHH
			}
		}
		s.sb[b] = tileBandGeom(x0, y0, x1, y1, numRes, res, b)
	}
	return s
}

// count is the number of precincts in the set. Where the product does not
// fit an int, which it may not on a 32-bit platform, it is the largest int: a
// walk over precincts ends where the data does, and no input held in memory
// has that many packets.
func (s *precinctSet) count() int {
	if s == nil {
		return 0
	}
	return precinctsOf(s.npx, s.npy)
}

// precinctsOf is the number of precincts in a grid of them npx across and npy
// down, held at the largest int where the product passes it.
func precinctsOf(npx, npy int) int {
	if npx <= 0 || npy <= 0 {
		return 0
	}
	if npx > math.MaxInt/npy {
		return math.MaxInt
	}
	return npx * npy
}

// precinctGrid is a tile's precincts: for each resolution of each component
// how many there are, which is all a packet walk needs to know of a
// resolution it has no packet for, and the partition itself for the
// resolutions that have had a precinct built.
//
// Only the resolutions that hold samples have a place in it, two words each,
// and only the components that have one. Those are what tileResolutions counts
// and resolutionRefusal bounds. A header may have 256 components in 33
// resolutions and a tile a sample of one of them in one: with a place for all
// 8,448, a tile-part of 14 bytes had the index keep 160 KB (defect 158).
type precinctGrid struct {
	numRes int
	comps  []gridComponent // in order of component
	counts []int
	sets   []*precinctSet
	// What a set is made from, with each component's rectangle: the precinct
	// exponents of each resolution, and the code-block's size.
	exps              func(res int) (int, int)
	cbWidth, cbHeight int
}

// gridComponent is one component of a tile's grid: its number, its lowest
// resolution that holds a sample, where that one is in counts and sets, with
// the rest up to the highest after it, and the component's rectangle.
type gridComponent struct {
	comp, lowest, at int
	rect             [4]int
}

// newPrecinctGrid works out the counts and builds nothing. rect gives the
// corners of a component of the tile on the component's own grid, and false
// for a component the tile does not have.
func newPrecinctGrid(numComp, numRes, cbWidth, cbHeight int,
	rect func(comp int) (x0, y0, x1, y1 int, ok bool), exps func(res int) (int, int)) *precinctGrid {
	g := &precinctGrid{numRes: numRes, exps: exps, cbWidth: cbWidth, cbHeight: cbHeight}
	comps, places := 0, 0
	each := func(visit func(c gridComponent)) {
		at := 0
		for c := 0; c < numComp; c++ {
			x0, y0, x1, y1, ok := rect(c)
			if !ok {
				continue
			}
			// A resolution with no samples has none below it (B-14).
			lowest := numRes
			for lowest > 0 {
				if w, h := tileResDims(x0, y0, x1, y1, numRes, lowest-1); w <= 0 || h <= 0 {
					break
				}
				lowest--
			}
			if lowest == numRes {
				continue // the component has no sample in the tile
			}
			visit(gridComponent{comp: c, lowest: lowest, at: at, rect: [4]int{x0, y0, x1, y1}})
			at += numRes - lowest
		}
	}
	each(func(c gridComponent) { comps, places = comps+1, c.at+numRes-c.lowest })
	g.comps = make([]gridComponent, 0, comps)
	g.counts, g.sets = make([]int, places), make([]*precinctSet, places)
	each(func(c gridComponent) {
		g.comps = append(g.comps, c)
		for r := c.lowest; r < numRes; r++ {
			ppx, ppy := exps(r)
			g.counts[c.at+r-c.lowest] = precinctsOf(precinctGridDims(c.rect[0], c.rect[1], c.rect[2], c.rect[3], numRes, r, ppx, ppy))
		}
	})
	return g
}

// place returns where a resolution of a component is in counts and sets, and
// the component, or false where it holds no samples.
func (g *precinctGrid) place(comp, res int) (int, *gridComponent, bool) {
	i := comp
	if i >= len(g.comps) || g.comps[i].comp != comp {
		i = sort.Search(len(g.comps), func(i int) bool { return g.comps[i].comp >= comp })
		if i == len(g.comps) || g.comps[i].comp != comp {
			return 0, nil, false
		}
	}
	c := &g.comps[i]
	return c.at + res - c.lowest, c, res >= c.lowest
}

// buildAll builds every precinct of the tile; see eagerPrecincts.
func (g *precinctGrid) buildAll() {
	for _, c := range g.comps {
		for r := c.lowest; r < g.numRes; r++ {
			if g.count(r, c.comp) > 0 {
				g.set(c.comp, r).buildAll()
			}
		}
	}
}

// count is the number of precincts of one resolution of one component.
func (g *precinctGrid) count(res, comp int) int {
	i, _, ok := g.place(comp, res)
	if !ok {
		return 0
	}
	return g.counts[i]
}

// set returns the partition of one resolution of one component, working it
// out the first time. It is nil where the resolution has no precincts.
func (g *precinctGrid) set(comp, res int) *precinctSet {
	i, c, ok := g.place(comp, res)
	if !ok {
		return nil
	}
	if g.sets[i] == nil && g.counts[i] > 0 {
		ppx, ppy := g.exps(res)
		g.sets[i] = newPrecinctSet(c.rect[0], c.rect[1], c.rect[2], c.rect[3], g.numRes, res, g.cbWidth, g.cbHeight, ppx, ppy)
	}
	return g.sets[i]
}

// reached returns the precincts of one resolution of one component that have
// been built; see precinctSet.reached.
func (g *precinctGrid) reached(comp, res int) [][]*bandGeometry {
	i, _, ok := g.place(comp, res)
	if !ok {
		return nil
	}
	return g.sets[i].reached()
}

// at returns precinct p of the set, building it the first time.
func (s *precinctSet) at(p int) []*bandGeometry {
	if p < len(s.built) {
		if bands := s.built[p]; bands != nil {
			return bands
		}
	}
	for len(s.built) <= p {
		s.built = append(s.built, nil)
	}
	s.built[p] = s.build(p)
	return s.built[p]
}

// reached returns the precincts that have been built, indexed as the set's
// are, with nil for one that has not been and nothing past the last that
// has.
func (s *precinctSet) reached() [][]*bandGeometry {
	if s == nil {
		return nil
	}
	return s.built
}

// buildAll builds every precinct of the set, as every reader did before a
// precinct was built on its first packet. Nothing but a test asks for it;
// see eagerPrecincts.
func (s *precinctSet) buildAll() {
	for p, n := 0, s.count(); p < n; p++ {
		s.at(p)
	}
}

// eagerPrecincts has every reader build all the precincts of a resolution
// when it sets the resolution up, which is what they did before. It is for
// the test that decodes each file both ways and holds the two to the same
// answer; nothing else sets it.
var eagerPrecincts bool

// build makes precinct p of the set: the code-block grid of each band, every
// block in the state it has before a packet has named it, and the two tag
// trees of each band with nothing known.
func (s *precinctSet) build(p int) []*bandGeometry {
	px, py := p%s.npx, p/s.npx
	bands := make([]*bandGeometry, 0, s.numBands)
	for b := 0; b < s.numBands; b++ {
		sb := s.sb[b]

		// The precinct's rectangle in this band's coordinates, clipped
		// to the band.
		bx0 := (s.prcX0 + px) << uint(s.bppx)
		by0 := (s.prcY0 + py) << uint(s.bppy)
		px0, px1 := max(sb.x0, bx0), endWithin(bx0, 1<<uint(s.bppx), sb.x1)
		py0, py1 := max(sb.y0, by0), endWithin(by0, 1<<uint(s.bppy), sb.y1)

		firstX, nx := codeBlockRange(px0, px1, s.ecbW)
		firstY, ny := codeBlockRange(py0, py1, s.ecbH)

		// An empty precinct in this band still takes part in the
		// packet: it contributes no code-blocks, and its tag trees are
		// never read, but the band must be present so the bands stay
		// in order. Nothing of a code-block is built here: a block's state
		// and the nodes of the two trees come with the packets that reach
		// them.
		bands = append(bands, &bandGeometry{
			bandType: s.bandType[b], sb: sb,
			firstX: firstX, firstY: firstY,
			cbX: nx, cbY: ny,
			cbW: s.ecbW, cbH: s.ecbH,
		})
	}
	return bands
}

// forEachPacket visits the (layer, resolution, component) triple of every
// packet of one tile, in the order the codestream's progression order places
// them, for the one-precinct-per-resolution geometry this library writes and
// the maximal precinct a Scod without a precinct partition declares. Visiting
// stops when visit returns false.
//
// The five orders of Table A.16 differ only in which of layer, resolution and
// component is outermost once the position index has a single value. Reading or
// writing a resolution-major sequence for a component-major order recovers the
// right packets in the wrong places, which a single layer and a single
// component hide completely.
//
// The triples are visited rather than returned as a slice because the layer
// count comes from the file: a corrupt COD declaring 65535 layers would
// otherwise buy tens of megabytes from a few hundred bytes of input.
// posInfo carries what the positional progression orders need and the others
// ignore: the tile's own coordinates, each component's subsampling, and the
// precinct exponents of each resolution.
//
// PCRL and CPRL place position outside resolution, and precinct index p means a
// different region of the image at each resolution, so those two cannot be
// walked by raster index — B.12.1.4 walks image coordinates and asks, at each
// one, which resolutions have a precinct starting there. Walking them by index
// decodes every packet against the wrong precinct from the second resolution on.
type posInfo struct {
	tx0, ty0, tx1, ty1 int
	dx, dy             []int // per component subsampling
	ppx, ppy           []int // per resolution precinct exponents
	gridW              []int // precincts across, per component and resolution
	// comps is the numbers of the components, where the walk is of some of
	// the codestream's and calls them 0, 1 and on: those a tile has samples
	// of. It is nil where the walk is of them all. A progression order change
	// names components by number.
	comps []int
}

// named returns the components a progression order change names, from start up
// to end, as the walk calls them. numComp is how many the walk has.
//
// CEpoc is one byte for fewer than 257 components, so the value that means
// "through the last component" does not fit and is written as zero (Table A.32).
func (pi *posInfo) named(start, end, numComp int) (int, int) {
	if pi != nil && pi.comps != nil {
		start, _ = slices.BinarySearch(pi.comps, start)
		if end != 0 {
			end, _ = slices.BinarySearch(pi.comps, end)
			return start, end
		}
	}
	if end == 0 || end > numComp {
		end = numComp
	}
	return start, end
}

// newPosInfo describes one tile to the positional progression orders, from the
// three things its geometry is made of: the tile's rectangle on the reference
// grid, each component's subsampling (XRsiz and YRsiz of SIZ) and each
// resolution's precinct exponents. How many precincts across a component is at
// a resolution follows from those and from nothing else (B.6), so it is
// derived here and no caller supplies it.
//
// The packet writer, the tile decoder and the packet index each used to fill
// the structure in for themselves. The two readers took the subsampling from
// SIZ and each component's own rectangle. The writer gave every component a
// subsampling of 1 and the tile's rectangle, so it placed a subsampled
// component's precincts on the reference grid as if the component were not
// subsampled: with more than one precinct at a resolution, RPCL, PCRL and CPRL
// were written in an order no decoder reads. OpenJPEG decoded 3,623 of the
// 4,608 samples of a 64x48 PCRL file with 4:2:0 chroma differently from the
// source, and this library's own decoder, which walked the right order, got
// 3,798 of 12,288 wrong reading a four-component file the same options
// wrote. One constructor is what keeps the three from disagreeing again.
func newPosInfo(tx0, ty0, tx1, ty1, numComp, numRes int,
	subsampling func(comp int) (dx, dy int), precinctExp func(res int) (ppx, ppy int)) *posInfo {

	pi := &posInfo{tx0: tx0, ty0: ty0, tx1: tx1, ty1: ty1}
	for r := 0; r < numRes; r++ {
		ppx, ppy := precinctExp(r)
		pi.ppx, pi.ppy = append(pi.ppx, ppx), append(pi.ppy, ppy)
	}
	pi.gridW = make([]int, numComp*numRes)
	for c := 0; c < numComp; c++ {
		dx, dy := subsampling(c)
		dx, dy = max(dx, 1), max(dy, 1)
		pi.dx, pi.dy = append(pi.dx, dx), append(pi.dy, dy)
		// The component's own rectangle: the tile's corners are on the
		// reference grid, and a component subsampled by XRsiz covers
		// ceil(x/XRsiz) of it (B.3).
		cx0, cy0 := ceilDiv(tx0, dx), ceilDiv(ty0, dy)
		cx1, cy1 := ceilDiv(tx1, dx), ceilDiv(ty1, dy)
		for r := 0; r < numRes; r++ {
			pi.gridW[c*numRes+r], _ = precinctGridDims(cx0, cy0, cx1, cy1,
				numRes, r, pi.ppx[r], pi.ppy[r])
		}
	}
	return pi
}

// headerPosInfo is newPosInfo for a reader, which has the subsampling in SIZ
// and the precinct exponents in the coding style in force for the tile.
func headerPosInfo(h *codestream.Header, tx0, ty0, tx1, ty1, numComp, numRes int) *posInfo {
	return newPosInfo(tx0, ty0, tx1, ty1, numComp, numRes,
		func(c int) (int, int) {
			if c >= len(h.ComponentInfo) {
				return 1, 1
			}
			return int(h.ComponentInfo[c].SubsamplingX), int(h.ComponentInfo[c].SubsamplingY)
		},
		func(r int) (int, int) { return precinctExps(h.CodingStyle, r) })
}

// moveTo makes pi that of another tile of the same header, in the room it has.
func (pi *posInfo) moveTo(tx0, ty0, tx1, ty1 int) {
	pi.tx0, pi.ty0, pi.tx1, pi.ty1 = tx0, ty0, tx1, ty1
	clear(pi.gridW)
	numRes := len(pi.ppx)
	for c, dx := range pi.dx {
		dy := pi.dy[c]
		x0, y0, x1, y1 := ceilDiv(tx0, dx), ceilDiv(ty0, dy), ceilDiv(tx1, dx), ceilDiv(ty1, dy)
		for r := numRes - 1; r >= 0; r-- {
			w, _ := precinctGridDims(x0, y0, x1, y1, numRes, r, pi.ppx[r], pi.ppy[r])
			if w <= 0 {
				break // nor has any below it a sample (B-14)
			}
			pi.gridW[c*numRes+r] = w
		}
	}
}

// pw returns how many precincts across one resolution of one component is, and
// zero for a resolution with no samples.
func (pi *posInfo) pw(res, comp int) int {
	return pi.gridW[comp*len(pi.ppx)+res]
}

// refSpan returns how many reference grid samples one sample of resolution res
// of component comp covers, across and down: XRsiz*2^(NL-r) and YRsiz*2^(NL-r).
//
// It is an int64, and so is everything multiplied from it, because it does not
// fit an int on a 32-bit target. XRsiz goes to 255 (Table A.9) and NL to 32
// (Table A.15), so the span reaches 255*2^32; a precinct of up to 2^15 samples
// of that resolution (Table A.21) is then just under 2^55 on the reference
// grid. On 386 and arm an int holds 2^31-1: 1<<32 is 0 there, and the walk
// divided by it. Any RPCL, PCRL or CPRL codestream with 18 resolutions and no
// precinct partition has a span times precinct of 2^32 at its lowest
// resolution, and stopped the decoder with an integer divide by zero. The
// coordinates these are compared with stay ints: SIZ holds them to 2^31-1
// (codestream.MaxDimension).
func (pi *posInfo) refSpan(res, comp int) (int64, int64) {
	n := uint(len(pi.ppx) - 1 - res)
	return int64(pi.dx[comp]) << n, int64(pi.dy[comp]) << n
}

// precinctAt returns the index of the precinct of one resolution of one
// component that starts at image coordinate (x, y), which the caller has
// from that resolution's startGrid, and false where the grid has a start
// the resolution has no precinct for.
func (pi *posInfo) precinctAt(x, y int64, res, comp int) (int, bool) {
	w := pi.pw(res, comp)
	if w <= 0 {
		return 0, false
	}
	dx, dy := pi.refSpan(res, comp)
	trx0 := ceilDiv64(int64(pi.tx0), dx)
	try0 := ceilDiv64(int64(pi.ty0), dy)
	ppx, ppy := uint(pi.ppx[res]), uint(pi.ppy[res])
	// A column and a row of the precinct grid. Both are below the grid's own
	// size, which is an int, whenever the caller's bound on the index holds.
	i := ceilDiv64(x, dx)>>ppx - trx0>>ppx
	j := ceilDiv64(y, dy)>>ppy - try0>>ppy
	if i < 0 || j < 0 || i >= int64(w) {
		return 0, false
	}
	return int(j*int64(w) + i), true
}

// startGrid is where the precincts of a resolution of a component start on
// the reference grid: every sx across and every sy down, and at the tile's
// own corner where the resolution does not begin on its precinct grid.
// Resolutions of components with the same spans and exponents share one.
type startGrid struct {
	sx, sy           int64
	cornerX, cornerY bool
}

// startGridOf returns the grid of one resolution of one component: the one
// place that says where its precincts start. The spans reach 2^55 (see
// refSpan), so they are 64-bit like everything formed from them.
//
// A precinct starts at a coordinate that is on the precinct grid, or at the
// tile's own first coordinate where the grid does not start on it. The two
// halves are in different units (B.12.1.3). The first is on the reference
// grid, where this component's precincts are XRsiz*2^(PPx+NL-r) apart. The
// second asks whether the resolution's own first column is on its precinct
// grid: whether trx0*2^(NL-r) is divisible by 2^(PPx+NL-r), which is trx0
// by 2^PPx, with no subsampling in it. This used to divide by the reference
// grid spacing in both. For a component that is not subsampled the two are
// the same test. For one that is they part where trx0 is a multiple of
// 2^PPx and not of XRsiz*2^PPx: the resolution begins on its precinct grid,
// so the standard has no precinct start at the tile's corner, and this had
// one start there. Unless the corner was itself a multiple of the spacing,
// the walk then came to the same precinct again at the next one: a packet
// too many, in what was written and in what was expected of a file. With
// 4:2:0 chroma and 30x30 tiles, 9,972 of the 16,384 luma samples of an RPCL
// file OpenJPEG wrote were decoded wrong, with no error.
func (pi *posInfo) startGridOf(res, comp int) startGrid {
	dx, dy := pi.refSpan(res, comp)
	trx0 := ceilDiv64(int64(pi.tx0), dx)
	try0 := ceilDiv64(int64(pi.ty0), dy)
	ppx, ppy := uint(pi.ppx[res]), uint(pi.ppy[res])
	return startGrid{
		sx: dx << ppx, sy: dy << ppy,
		cornerX: trx0%(1<<ppx) != 0,
		cornerY: try0%(1<<ppy) != 0,
	}
}

// firstStart returns the first coordinate at or after the tile's own first,
// v0, where a grid of spacing step has a precinct start: v0 itself where it
// is on the grid or the grid has a start at the tile's corner, and otherwise
// the next multiple of step.
func firstStart(v0 int, step int64, corner bool) int64 {
	if corner || int64(v0)%step == 0 {
		return int64(v0)
	}
	return (int64(v0)/step + 1) * step
}

// startEvent is the next coordinate at which one grid has precinct starts.
type startEvent struct {
	at   int64
	grid int
}

// startQueue is a binary heap of startEvents, the nearest first.
type startQueue []startEvent

func (q *startQueue) push(e startEvent) {
	h := append(*q, e)
	for i := len(h) - 1; i > 0; {
		up := (i - 1) / 2
		if h[up].at <= h[i].at {
			break
		}
		h[up], h[i] = h[i], h[up]
		i = up
	}
	*q = h
}

func (q *startQueue) pop() startEvent {
	h := *q
	top := h[0]
	last := len(h) - 1
	h[0] = h[last]
	h = h[:last]
	for i := 0; ; {
		least := i
		if l := 2*i + 1; l < len(h) && h[l].at < h[least].at {
			least = l
		}
		if r := 2*i + 2; r < len(h) && h[r].at < h[least].at {
			least = r
		}
		if least == i {
			break
		}
		h[i], h[least] = h[least], h[i]
		i = least
	}
	*q = h
	return top
}

// eachStart visits every precinct of the resolutions and components in rg
// that starts in the tile, in the order of the position loops of B.12.1.3 to
// B.12.1.5: the rows of the reference grid from the top, the positions of a
// row from the left, and at one position the components in order and the
// resolutions of each in order. Visiting stops when visit returns false, and
// eachStart then returns false.
//
// The standard writes those loops over every sample position of the tile
// and tests each resolution of each component at each one. This used to
// walk a lattice instead, stepping by the greatest spacing that could not
// miss a start, the greatest common divisor of every grid's, and tested
// every resolution of every component at each point of it. Where one grid
// is fine across and coarse down and another the reverse, almost none of
// that lattice is a start: an 87-byte file of 65536x32768 kept
// ExtractPackets for 4.3 seconds listing 49,152 packets, and one of 131 KB
// kept the index for 8.7 and a reduced decode for 11.7, where the same
// files in RPCL took milliseconds. So the walk goes from start to start: a
// queue of the grids by the next row each has starts on, and for a row a
// queue of its grids by their next column. What it visits is what the
// lattice walk visited, in the same order, since a point that is on no
// grid's row or no such grid's column was one where the test of a start
// failed for every resolution of every component.
func (pi *posInfo) eachStart(rg packetRange, visit func(res, comp, prec int) bool) bool {
	var of []compRes
	for c := max(rg.compStart, 0); c < rg.compEnd && c < len(pi.dx); c++ {
		for r := max(rg.resStart, 0); r < rg.resEnd && r < len(pi.ppx); r++ {
			if pi.pw(r, c) > 0 {
				of = append(of, compRes{c, r})
			}
		}
	}
	return pi.eachStartOf(of, visit)
}

// compRes is one resolution of one component.
type compRes struct{ comp, res int }

// order puts components in order and the resolutions of each in order.
func (a compRes) order(b compRes) int {
	if a.comp != b.comp {
		return a.comp - b.comp
	}
	return a.res - b.res
}

// eachStartOf is eachStart for the resolutions it is given, which have
// precincts in the tile and are in order.
func (pi *posInfo) eachStartOf(of []compRes, visit func(res, comp, prec int) bool) bool {
	var grids []startGrid
	var pairs [][]compRes // of each grid, components in order and resolutions within
	index := map[startGrid]int{}
	for _, cr := range of {
		g := pi.startGridOf(cr.res, cr.comp)
		i, ok := index[g]
		if !ok {
			i = len(grids)
			index[g] = i
			grids = append(grids, g)
			pairs = append(pairs, nil)
		}
		pairs[i] = append(pairs[i], cr)
	}

	var rows, cols startQueue
	for i, g := range grids {
		if y := firstStart(pi.ty0, g.sy, g.cornerY); y < int64(pi.ty1) {
			rows.push(startEvent{y, i})
		}
	}
	var here []compRes
	for len(rows) > 0 {
		y := rows[0].at
		cols = cols[:0]
		for len(rows) > 0 && rows[0].at == y {
			i := rows.pop().grid
			if next := (y/grids[i].sy + 1) * grids[i].sy; next < int64(pi.ty1) {
				rows.push(startEvent{next, i})
			}
			if x := firstStart(pi.tx0, grids[i].sx, grids[i].cornerX); x < int64(pi.tx1) {
				cols.push(startEvent{x, i})
			}
		}
		for len(cols) > 0 {
			x := cols[0].at
			here = here[:0]
			from := 0
			for len(cols) > 0 && cols[0].at == x {
				i := cols.pop().grid
				if next := (x/grids[i].sx + 1) * grids[i].sx; next < int64(pi.tx1) {
					cols.push(startEvent{next, i})
				}
				here = append(here, pairs[i]...)
				from++
			}
			if from > 1 {
				// Each grid's are in order; two grids' are not.
				slices.SortFunc(here, compRes.order)
			}
			for _, p := range here {
				pn, ok := pi.precinctAt(x, y, p.res, p.comp)
				if !ok {
					continue
				}
				if !visit(p.res, p.comp, pn) {
					return false
				}
			}
		}
	}
	return true
}

// ceilDiv returns ceil(a/b) for a coordinate a >= 0 and a divisor b >= 1,
// and a itself for a divisor that is not positive. It does not form a+b-1:
// see codestream.CeilShift.
func ceilDiv(a, b int) int {
	if b <= 0 {
		return a
	}
	return codestream.CeilDiv(a, b)
}

// ceilDiv64 is ceilDiv for the walk's 64-bit spans; b is at least 1.
func ceilDiv64(a, b int64) int64 {
	q := a / b
	if a%b > 0 {
		q++
	}
	return q
}

func forEachPacket(order codestream.ProgressionOrder, numLayers, numRes, numComp int,
	numPrec func(res, comp int) int, pos *posInfo, visit func(layer, res, comp, prec int) bool) {
	forEachPacketIn(order, packetRange{numLayers, 0, numRes, 0, numComp}, numPrec, pos, visit)
}

// packetRange is the part of a tile one progression covers: layers below
// layEnd, resolutions from resStart up to but not including resEnd, and
// components likewise. A COD's progression covers the whole tile; a POC entry
// covers what it names (A.6.6).
type packetRange struct {
	layEnd             int
	resStart, resEnd   int
	compStart, compEnd int
}

// forEachPacketIn visits the packets of one progression in its order.
func forEachPacketIn(order codestream.ProgressionOrder, rg packetRange,
	numPrec func(res, comp int) int, pos *posInfo, visit func(layer, res, comp, prec int) bool) {

	// there is the resolutions that have a precinct, each with the components
	// that do, for the orders with the layer outside the component.
	type level struct {
		res   int
		comps []int
	}
	var there []level
	if order != codestream.RPCL && order != codestream.PCRL && order != codestream.CPRL {
		for r := rg.resStart; r < rg.resEnd; r++ {
			var comps []int
			for c := rg.compStart; c < rg.compEnd; c++ {
				if numPrec(r, c) > 0 {
					comps = append(comps, c)
				}
			}
			if len(comps) > 0 {
				there = append(there, level{r, comps})
			}
		}
		if len(there) == 0 {
			return
		}
	}

	// visitAll runs the precinct dimension for one (layer, res, comp) triple.
	// A packet exists per precinct, so this is where a multi-precinct
	// codestream stops being one packet per resolution.
	visitAll := func(l, r, c int) bool {
		for p := 0; p < numPrec(r, c); p++ {
			if !visit(l, r, c, p) {
				return false
			}
		}
		return true
	}
	// layers runs the layer dimension for one precinct the position loops
	// have come to, which is innermost in all three of their orders.
	layers := func(r, c, p int) bool {
		if p >= numPrec(r, c) {
			return true
		}
		for l := 0; l < rg.layEnd; l++ {
			if !visit(l, r, c, p) {
				return false
			}
		}
		return true
	}

	switch order {
	case codestream.RLCP:
		for _, at := range there {
			for l := 0; l < rg.layEnd; l++ {
				for _, c := range at.comps {
					if !visitAll(l, at.res, c) {
						return
					}
				}
			}
		}
	case codestream.RPCL:
		if pos == nil {
			// No positional information: the caller has one precinct per
			// resolution, where the position loop has a single step.
			for r := rg.resStart; r < rg.resEnd; r++ {
				for c := rg.compStart; c < rg.compEnd; c++ {
					for p := 0; p < numPrec(r, c); p++ {
						for l := 0; l < rg.layEnd; l++ {
							if !visit(l, r, c, p) {
								return
							}
						}
					}
				}
			}
			return
		}
		// Position is outside component here, and it is a position in the
		// image, as it is for PCRL and CPRL (B.12.1.3): at each one, every
		// component with a precinct starting there contributes it. This used
		// to walk the precinct index instead, taking precinct p of every
		// component in turn. That is the same sequence while the components
		// share a precinct grid and a different one as soon as they do not:
		// with 4:2:0 chroma a resolution holds a quarter as many chroma
		// precincts as luma ones, each covering four times the image, and
		// opj_compress -p RPCL with a precinct partition decoded with two
		// thirds of every component wrong.
		for r := rg.resStart; r < rg.resEnd; r++ {
			one := rg
			one.resStart, one.resEnd = r, r+1
			if !pos.eachStart(one, layers) {
				return
			}
		}
	case codestream.CPRL:
		if pos == nil {
			// No positional information: the caller has one precinct per
			// resolution, where every order collapses to the same sequence.
			for c := rg.compStart; c < rg.compEnd; c++ {
				for r := rg.resStart; r < rg.resEnd; r++ {
					for l := 0; l < rg.layEnd; l++ {
						for p := 0; p < numPrec(r, c); p++ {
							if !visit(l, r, c, p) {
								return
							}
						}
					}
				}
			}
			return
		}
		for c := rg.compStart; c < rg.compEnd; c++ {
			one := rg
			one.compStart, one.compEnd = c, c+1
			if !pos.eachStart(one, layers) {
				return
			}
		}
	case codestream.PCRL:
		if pos == nil {
			// No positional information: the caller has one precinct per
			// resolution, where every order collapses to the same sequence.
			for c := rg.compStart; c < rg.compEnd; c++ {
				for r := rg.resStart; r < rg.resEnd; r++ {
					for l := 0; l < rg.layEnd; l++ {
						for p := 0; p < numPrec(r, c); p++ {
							if !visit(l, r, c, p) {
								return
							}
						}
					}
				}
			}
			return
		}
		pos.eachStart(rg, layers)
	default: // LRCP
		for l := 0; l < rg.layEnd; l++ {
			for _, at := range there {
				for _, c := range at.comps {
					if !visitAll(l, at.res, c) {
						return
					}
				}
			}
		}
	}
}

// precKey names a precinct of a tile: its component, resolution and number.
type precKey struct{ c, r, p int }

// forEachTilePacket visits every packet of one tile in the order the
// codestream holds them: the COD's progression order, or, where the header in
// force for the tile carries POC entries, each entry's progression in turn.
// Visiting stops when visit returns false.
//
// A POC entry names a range of resolutions and components, a layer count and
// an order, and stands for the packets of that range in that order that no
// earlier entry has already produced (A.6.6, B.12.2). Entries overlap freely:
// the standard's conformance codestream p0_07 follows resolutions 0 to 2 with
// an entry for 0 to 7, which means resolution 3. So the walk keeps, for every
// precinct, how many of its layers have gone by, and an entry skips those.
// The layers of a precinct always appear in order, so that count is all there
// is to remember.
//
// A POC also replaces the COD's progression order outright, so a tile with one
// is read in the POC's order even where a single entry covers the whole tile.
// This decoder used to parse the marker and walk the COD's order regardless.
//
// budget bounds the precincts and packets the entries may look at without
// producing anything. Every entry can name the whole tile, a marker segment
// holds thousands of entries, and a tile-part header may hold one such segment
// for each of 255 tile-parts, so without a bound a short file could ask for a
// walk of the full tile several million times over. Packets that are visited
// are bounded by the data they consume; these are not. Exceeding it is an
// error.
func forEachTilePacket(h *codestream.Header, numRes, numComp int, numPrec func(res, comp int) int,
	pos *posInfo, budget int, visit func(layer, res, comp, prec int) bool) error {

	numLayers := h.CodingStyle.Layers()
	if len(h.ProgressionOrderChanges) == 0 {
		forEachPacket(codestream.ProgressionOrder(h.CodingStyle.ProgressionOrder),
			numLayers, numRes, numComp, numPrec, pos, visit)
		return nil
	}

	done := map[precKey]int{} // layers of each precinct already visited
	skipped := 0
	stop := false
	for _, poc := range h.ProgressionOrderChanges {
		rg := packetRange{
			layEnd:   min(int(poc.LayerEnd), numLayers),
			resStart: int(poc.ResolutionStart),
			resEnd:   min(int(poc.ResolutionEnd), numRes),
		}
		rg.compStart, rg.compEnd = pos.named(int(poc.ComponentStart), int(poc.ComponentEnd), numComp)
		// An entry that names no resolution, or no component, adds nothing.
		// The loop below charges the budget for each resolution of each
		// component, so it charged such an entry nothing while it went
		// through every component of its range: 29,124 entries of 16,384
		// components each, over four tiles, kept the index 2.7 s.
		if rg.resStart >= rg.resEnd || rg.compStart >= rg.compEnd {
			// One whose components are not in the walk counts as looked at.
			if pos != nil && pos.comps != nil {
				if skipped++; skipped > budget {
					break
				}
			}
			continue
		}

		// What this entry adds. An entry that adds nothing is not walked, and
		// one that adds something is walked no further than its last packet.
		left := 0
		for c := rg.compStart; c < rg.compEnd; c++ {
			for r := rg.resStart; r < rg.resEnd && skipped <= budget; r++ {
				n := numPrec(r, c)
				// The count is the header's and may be any number, so the
				// budget is asked before the precincts are looked at, not
				// after: a resolution with more of them than the budget has
				// left is as far as this goes.
				if n >= budget-skipped {
					skipped = budget + 1
					break
				}
				skipped += n + 1
				for p := 0; p < n; p++ {
					left += max(rg.layEnd-done[precKey{c, r, p}], 0)
				}
			}
			if skipped > budget {
				break
			}
		}
		if skipped > budget {
			break
		}
		if left == 0 {
			continue
		}

		forEachPacketIn(codestream.ProgressionOrder(poc.ProgressionOrder), rg, numPrec, pos,
			func(layer, res, comp, prec int) bool {
				k := precKey{comp, res, prec}
				if layer < done[k] {
					skipped++
					return skipped <= budget
				}
				done[k] = layer + 1
				left--
				if !visit(layer, res, comp, prec) {
					stop = true
					return false
				}
				return left > 0
			})
		if stop {
			break
		}
	}
	if skipped > budget {
		return fmt.Errorf("jpeg2000: POC progressions revisit more than %d packets "+
			"of a tile, more than its data could hold", budget)
	}
	return nil
}

// pocBudget is how many precincts and already-visited packets the progressions
// of a tile with n bytes of data may look at; see forEachTilePacket. A packet
// is at least one byte, so a tile holds at most n of them, and this allows each
// to be looked at eight times, which is several entries that each name the
// whole tile. The constant covers a tile of a few empty packets.
func pocBudget(n int) int {
	return 8*n + 4096
}

// packetsOf is packetsDescribed for a tile that is set up, whose components are
// some of the codestream's. The layers are worked out once for the tiles that
// have the main header's progressions.
func (d *decoder) packetsOf(h *codestream.Header, tile *tcd.Tile, numPrec func(res, comp int) int) int {
	main := d.header
	numRes := h.CodingStyle.NumResolutions()
	own := !sameProgressions(h, main) || numRes != main.CodingStyle.NumResolutions() ||
		h.CodingStyle.Layers() != main.CodingStyle.Layers()
	layers := d.layers
	if own || layers == nil {
		layers = layersDescribed(h, numRes, len(h.ComponentInfo))
	}
	if !own {
		d.layers = layers
	}
	total := uint64(0)
	for c, tc := range tile.Components {
		for r := 0; r < numRes; r++ {
			total = addSat(total, mulSat(uint64(numPrec(r, c)), uint64(layers[tc.Index*numRes+r])))
		}
	}
	return int(min(total, uint64(math.MaxInt)))
}

// decodeStandardTileData decodes conforming T2 packets for one tile and writes
// the recovered coefficients into the tile components.
//
// h is the header in force for this tile, which is the main header unless the
// tile's own tile-part headers replace part of it.
//
// A packet the data ends inside is the codestream cut short where the tile's
// last tile-part runs to an EOC marker the codestream does not have
// (openTile), and where it ends a tile-part that has another after it.
func (d *decoder) decodeStandardTileData(h *codestream.Header, tile *tcd.Tile, tileIdx int, tileData []byte, qualityLimit int) error {
	numRes := int(h.CodingStyle.NumDecompositions) + 1
	if numRes < 1 || numRes > codestream.MaxDecompositionLevels+1 {
		return fmt.Errorf("jpeg2000: COD declares %d resolution levels", numRes)
	}
	cbWidth := h.CodingStyle.CodeBlockWidth()
	cbHeight := h.CodingStyle.CodeBlockHeight()
	if cbWidth <= 0 || cbHeight <= 0 {
		return fmt.Errorf("jpeg2000: COD declares a %dx%d code-block", cbWidth, cbHeight)
	}
	wide := h.WideSamples()
	// The block coder is the one the code-block style selects. This used to
	// ask whether the codestream declared HTJ2K at all, which a CAP marker
	// segment does on its own: a Part 1 codestream carrying one had every
	// code-block run through the HT decoder.
	ht := h.CodingStyle.UsesHT()
	cbStyle := h.CodingStyle.CodeBlockStyle

	// Build the code-block grid for every (component, resolution, band).
	//
	// Every coordinate here is absolute: ISO/IEC 15444-1 B.5 derives the
	// subband coordinates from the tile-component's position in the image, and
	// B.7 anchors the code-block partition at zero rather than at the band.
	// A tile away from the image origin differs on both counts, so deriving
	// them from the tile's size alone reads the packet headers of every tile
	// but the first against the wrong grid.
	//
	// What is set up here is each resolution's partition, which is
	// arithmetic. A precinct is built when a packet that is not empty is
	// read for it (see readPacketInto), so what a tile costs follows what
	// its data holds and not what its header describes.
	//
	// The tile's components are those with a sample in it, and c below is a
	// place among them.
	grid := newPrecinctGrid(len(tile.Components), numRes, cbWidth, cbHeight,
		func(c int) (int, int, int, int, bool) {
			tc := tile.Components[c]
			return tc.FullX0, tc.FullY0, tc.FullX1, tc.FullY1, true
		},
		func(r int) (int, int) { return precinctExps(h.CodingStyle, r) })
	if eagerPrecincts {
		grid.buildAll()
	}

	r := newPktReader(tileData[:0], h)

	// One packet per precinct. Without an explicit partition there is exactly
	// one precinct per resolution, which is the geometry this walk used to
	// assume unconditionally — and why a codestream declaring a real partition
	// was read against the wrong grid from its second packet onward.
	numPrec := grid.count

	pos := newPosInfo(tile.X0, tile.Y0, tile.X1, tile.Y1, len(tile.Components), numRes,
		func(c int) (int, int) { return subsampling(h, tile.Components[c].Index) },
		func(r int) (int, int) { return precinctExps(h.CodingStyle, r) })
	if len(tile.Components) < len(h.ComponentInfo) {
		pos.comps = make([]int, len(tile.Components))
		for i, tc := range tile.Components {
			pos.comps[i] = tc.Index
		}
	}

	var perr error
	// The SOP segments the data holds keep the walk in its place: sopWalk
	// says what is gone by.
	sops := sopWalk{r: r, limit: -1}
	if r.useSOP {
		sops.total = d.packetsOf(h, tile, numPrec)
	}
	parts := tilePartWalk{d: d, r: r, sops: &sops, tile: tileIdx, data: tileData}
	// log is the packets read since the walk last knew its place, any of
	// which may have been misread when it finds the place lost.
	var log packetLog
	// lost holds the precincts that lost a packet, or had one misread. The
	// later packets of one continue what is not there, so they are stepped
	// over. It is nil until then.
	var lost map[precKey]bool
	// lose is what follows damage: a strict decode is refused, and it returns
	// false. A tolerant one lists the damage, gives up what the packets of
	// the log contributed, and can go on where the next packet is known.
	lose := func(damage error) bool {
		if perr = d.tolerate(damage); perr != nil {
			return false
		}
		r.overrun, r.short, r.cut = false, false, nil
		r.bitCnt, r.lastFF = 0, false
		if lost == nil {
			lost = map[precKey]bool{}
		}
		log.giveUp(grid, lost)
		return true
	}
	// goOn is lose at the end of a tile-part, going on at the next SOP
	// segment, if there is one, which says what packet it is in front of.
	goOn := func(damage error) bool {
		if !lose(damage) || !r.useSOP || !parts.resume() {
			return false
		}
		sops.resyncs++
		return true
	}
	visit := func(layer, res, c, prec int) bool {
		// The walk ends where the data does. Every packet after that point
		// is absent, and reading an absent packet does nothing, so there is
		// no reason to visit the rest; and the rest is every layer of every
		// precinct the header describes, which is the file's to choose. A
		// 103-byte file declaring 65,535 layers over the 5,472 precincts of
		// a 128x128 image, with one empty packet of data, kept a decode
		// walking for six seconds, and a header may describe any number of
		// precincts.
		if r.pos >= len(tileData) {
			return false
		}
		if r.pos >= len(r.data) {
			if lost != nil {
				if !parts.resume() {
					return false
				}
			} else if damage := parts.next(); damage != nil {
				// The tile-part ended where a packet did.
				log.endsOnABoundary()
				if !goOn(damage) {
					return false
				}
			}
		}
		parts.read++
		key := precKey{c, res, prec}
		if prec >= grid.count(res, c) {
			return true
		}
		// A packet lost with the walk's place is not read: the walk goes on
		// at the packet the next SOP segment names.
		if r.useSOP {
			sops.place()
			if sops.known {
				log = nil
			}
			if sops.gone {
				if sops.onSegment {
					log.endsOnABoundary()
				}
				if !lose(placeLostError(tileIdx, sops.seq-1)) {
					return false
				}
			}
			if sops.skipped {
				lost[key] = true
				return true
			}
		}
		if lost[key] {
			sops.stepOver()
			return true
		}
		start := r.pos
		// A quality limit drops the contributions of the later layers, but
		// their packets still have to be parsed: they carry the inclusion and
		// length state the packets between them are read against, and their
		// bodies are what separates one packet from the next.
		keep := qualityLimit <= 0 || layer < qualityLimit
		// A packet this decoder cannot read is not a damaged one, and
		// stepping over it would return the image without it. One that does
		// not end where the next begins is damaged, and not what it says.
		err := readPacketInto(r, grid, c, res, prec, layer, keep)
		refused := isPacketValue(err)
		if err != nil && !refused && (r.malformed() || !(r.useSOP && sops.endsElsewhere(start))) {
			perr = err
			return false
		}
		if r.cut != nil {
			takeCut(r, grid.set(c, res).at(prec), keep)
		}
		if r.useSOP {
			if r.overrun && endsInSOP(r.data[start:]) {
				log.endsOnABoundary()
			}
			log.add(key, r.got, keep)
		}
		// With SOP the next packet boundary is findable, so a damaged packet
		// costs itself and what depends on it rather than the rest of the
		// tile. Without it there is nothing to look for: guessing at a
		// boundary in a bit stream with no self-delimiting structure would
		// turn a reported failure into a silent one, which is the worse
		// outcome of the two.
		if r.useSOP && (err != nil || r.overrun || r.short || sops.overran()) {
			if q, k, ok := sops.after(start); ok {
				damage := placeLostError(tileIdx, sops.seq-1)
				if refused {
					damage = fmt.Errorf("jpeg2000: tile %d: %w", tileIdx, err)
				}
				if !lose(damage) {
					return false
				}
				sops.jump(q, k)
				return true
			}
			// The segment it ran past is of no packet still to come.
			if sops.overran() && !r.overrun && !r.short && !refused {
				return goOn(placeLostError(tileIdx, sops.seq-1))
			}
		}
		// Where the packet with a value no codestream holds ends is not known,
		// so it is the last that can be read, whatever is left.
		if refused {
			return goOn(fmt.Errorf("jpeg2000: tile %d: %w", tileIdx, err))
		}
		// A packet that runs past the end of the data is the last there is,
		// and what follows its cut is not a packet.
		if r.overrun || r.short {
			return parts.more() && goOn(tilePartShortError(tileIdx, parts.part-1))
		}
		return true
	}
	stopped := false
	var next *packetAt // the packet it stopped at
	if err := forEachTilePacket(h, numRes, len(tile.Components), numPrec, pos, pocBudget(len(tileData)), func(layer, res, c, prec int) bool {
		if stopped = !visit(layer, res, c, prec); stopped {
			next = &packetAt{layer, res}
		}
		return !stopped
	}); err != nil {
		return err
	}
	if perr != nil {
		return perr
	}
	left := tileData[min(r.pos, len(tileData)):]
	// One byte of the EOC marker a cut left is no more of the tile.
	if tileIdx == d.openTile && len(left) == 1 && left[0] == 0xFF {
		left = nil
	}
	if !stopped && lost == nil && len(left) > 0 {
		if err := checkProgressions(h, tileIdx, numRes, len(tile.Components), numPrec, len(left)); err != nil {
			return err
		}
	}
	// It stopped at a packet still to come. Packets given up or stepped over
	// after a loss were noted when that was tolerated.
	d.leftOut = d.leftOut || stopped
	if err := d.checkParts(h, tileIdx, qualityLimit, next); err != nil {
		return err
	}
	// All the tile's packets have been read and there is more: in a file with
	// SOP segments, that is a last packet read for less than it is.
	if !stopped && sops.seen && len(left) > 0 && !lose(placeLostError(tileIdx, sops.seq-1)) {
		return perr
	}
	d.resyncs += sops.resyncs
	// Where a tile-part's length is wrong its data is what the markers around
	// it leave, and the tile is shown to be what was read only by its packets
	// being all there and ending where that does. SOP segments show it packet by
	// packet.
	if d.misstated[tileIdx] && !sops.seen && (stopped || len(left) > 0 || r.overrun || r.short) {
		return d.tolerate(packetsAdriftError(tileIdx))
	}
	if tileIdx == d.openTile && (r.overrun || r.short) {
		if err := d.tolerate(errPacketCut); err != nil {
			return err
		}
	}

	// Decode every contributing code-block and scatter its coefficients.
	for c, tc := range tile.Components {
		tcW := tc.X1 - tc.X0
		tcH := tc.Y1 - tc.Y0
		roiShift := 0
		if tc.Index < len(h.ROIShift) {
			roiShift = int(h.ROIShift[tc.Index])
		}
		for res := 0; res < numRes; res++ {
			// The precincts that were built, in their order. One that was
			// not has no block a packet included, and contributes nothing.
			for _, bands := range grid.reached(c, res) {
				for b, bg := range bands {
					sb := bg.sb
					// The code-blocks a packet has included, a row of the
					// band's grid at a time.
					for blocks, i := bg.blocks(), 0; i < len(blocks); {
						cby := blocks[i].at / bg.cbX
						by0 := max(sb.y0, (bg.firstY+cby)*bg.cbH)
						by1 := endWithin((bg.firstY+cby)*bg.cbH, bg.cbH, sb.y1)
						for ; i < len(blocks) && blocks[i].at/bg.cbX == cby; i++ {
							cb, cbx := blocks[i], blocks[i].at%bg.cbX
							if len(cb.data) == 0 {
								continue
							}
							// A reduced decode reconstructs only the lower
							// resolutions, so the blocks above them contribute
							// nothing to any output sample. Skipping them is
							// where a reduced decode's saving lives, and it is
							// the largest saving available anywhere here: the
							// finest resolution alone carries about 72% of a
							// codestream's code-block bytes.
							//
							// The packets are still parsed. Their headers
							// carry the inclusion and length state the packets
							// after them are read against, and without PLT
							// their bodies are what separates one packet from
							// the next — so what is skipped is the block
							// coder, which is where the time goes.
							if d.skipForResolution(res, numRes) {
								d.skippedBytes += len(cb.data)
								continue
							}
							// A region decode entropy-decodes only the blocks
							// that can reach it. The saving is the point: a
							// viewport should cost a viewport, and the block
							// coder is where a decode spends its time.
							if d.skipForRegion(res, numRes, bg, cbx, cby, tc) {
								d.skippedBytes += len(cb.data)
								continue
							}
							// Nothing is decoded of a tile-component outside
							// the region, and what its blocks are refused for
							// or make of the decode is as for any other.
							if tc.Outside {
								d.skippedBytes += len(cb.data)
							} else {
								d.regionBytes += len(cb.data)
							}
							bx0 := max(sb.x0, (bg.firstX+cbx)*bg.cbW)
							bx1 := endWithin((bg.firstX+cbx)*bg.cbW, bg.cbW, sb.x1)
							w, hh := bx1-bx0, by1-by0
							if w <= 0 || hh <= 0 {
								continue
							}
							// Mb is the band's total magnitude bit-planes; the
							// tag tree above gives how many leading ones are all
							// zero in this block, so the coded planes are the
							// difference. The clamp bounds a file-supplied count
							// against the coefficient word being decoded into. The
							// HT decoder is given the count itself, since what a
							// block needs of the word takes both it and the block.
							mb := h.BandMb(res, b)
							if roiShift > 0 {
								if err := checkROIBlock(roiShift, tc.Index, mb-cb.zeroPlanes, cb.numPasses, ht); err != nil {
									return err
								}
							}
							if ht {
								if err := checkHTPlacement(mb - cb.zeroPlanes); err != nil {
									return err
								}
							} else if err := checkMQPlanes(mb - cb.zeroPlanes); err != nil {
								return err
							}
							numbps := clampBitPlanes(mb-cb.zeroPlanes, wide)
							if numbps < 1 {
								continue
							}
							if !ht && cb.numPasses < entropy.NumPasses(numbps) {
								d.truncatedBlocks++
							}
							if tc.Outside {
								continue
							}
							var coeffs []int32
							var coeffs64 []int64
							var truncated []bool
							var htDec *entropy.HTDecoder
							switch {
							case wide && ht:
								// The signalled magnitude budget does not fit a
								// 32-bit coefficient word; see wide.go.
								dec := entropy.GetHTDecoder(w, hh)
								placed, need, damage := dec.DecodePlaced64(cb.data, mb-cb.zeroPlanes)
								coeffs64 = append([]int64(nil), placed...)
								entropy.PutHTDecoder(dec)
								if err := checkHTBlock(damage, need, wide); err != nil {
									if err := d.tolerate(err); err != nil {
										return err
									}
									continue // the block stays zero
								}
							case ht:
								htDec = entropy.GetHTDecoder(w, hh)
								var need int
								var damage error
								coeffs, truncated, need, damage = htDec.DecodePlaced(cb.data, mb-cb.zeroPlanes)
								if err := checkHTBlock(damage, need, wide); err != nil {
									entropy.PutHTDecoder(htDec)
									if err := d.tolerate(err); err != nil {
										return err
									}
									continue // the block stays zero
								}
							default:
								// The Part 1 MQ coder carries int32 coefficients
								// and nothing wider, which checkMQPlanes has
								// held this block to. In a wide tile-component
								// they are widened, since the inverse wavelet
								// may need the room.
								//
								// The block is decoded as far as the packets
								// that were kept carry it and no further.
								t1 := entropy.NewT1(w, hh)
								coeffs, truncated = t1.DecodePasses(cb.data, numbps, cb.numPasses, bg.bandType, cbStyle)
								d.mqBlocks++
								if wide {
									coeffs64 = make([]int64, len(coeffs))
									for i, v := range coeffs {
										coeffs64[i] = int64(v)
									}
								}
							}
							// The offsets are relative to the tile-component
							// array, which holds the subbands in the Mallat
							// layout: band origin plus the position of this
							// code-block within the band.
							for yy := 0; yy < hh; yy++ {
								for xx := 0; xx < w; xx++ {
									dx := sb.ox + bx0 - sb.x0 + xx
									dy := sb.oy + by0 - sb.y0 + yy
									if dx < 0 || dy < 0 || dx >= tcW || dy >= tcH {
										continue
									}
									if wide {
										tc.Data64[dy*tcW+dx] = coeffs64[yy*w+xx]
										continue
									}
									tc.Data[dy*tcW+dx] = coeffs[yy*w+xx]
									if truncated != nil && truncated[yy*w+xx] {
										tc.MarkTruncated(dy*tcW + dx)
									}
								}
							}
							if htDec != nil {
								entropy.PutHTDecoder(htDec)
							}
						}
					}
				}
			}
		}
	}
	return nil
}

// checkProgressions refuses a tile of h whose data goes on, for the given number
// of bytes, after the last packet its POC entries reach, where they leave packets
// of it unreached. Those bytes are packets of no progression: "In the case where
// a POC marker segment is used, the progression of every packet in the codestream
// (or for that tile of the codestream) shall be defined in one or more POC marker
// segments" (ISO/IEC 15444-1 A.6.6). They were left out, and where an entry named
// nothing the tile was, with no error.
//
// Neither half is a fault by itself. A tile whose data ends where its entries end
// holds what they define, as one cut to fewer layers does (B.11). And bytes after
// the last packet a tile has are ignored, with a POC and without one.
//
// A POC that names packets in another order than they lie in has them misread,
// and a packet misread as longer than the rest of the tile leaves no bytes after
// it. That is not told from a tile cut inside its last packet, which B.11 allows.
func checkProgressions(h *codestream.Header, tile, numRes, numComp int, numPrec func(res, comp int) int, after int) error {
	if len(h.ProgressionOrderChanges) == 0 {
		return nil
	}
	whole := *h
	whole.ProgressionOrderChanges = nil
	reached, all := packetsDescribed(h, numRes, numComp, numPrec), packetsDescribed(&whole, numRes, numComp, numPrec)
	if reached == all {
		return nil
	}
	return fmt.Errorf("jpeg2000: tile %d: its POC marker segments define the progression of %d of its %d packets, and it holds "+
		"%d bytes more, whose progression ISO/IEC 15444-1 A.6.6 has them define too", tile, reached, all, after)
}

// errPacketCut is the error for a packet the codestream ends inside where no
// tile-part length says so. The decoder and the packet index both return it.
var errPacketCut = fmt.Errorf("jpeg2000: the codestream ends inside a packet, in a tile-part that runs "+
	"to an EOC marker it does not have: %w", ErrTruncated)

// takeCut keeps of a packet the data ends inside only the contributions it
// delivered whole (r.cut has the rest). A code-block it did not is left with
// the coding passes it had before, so that it decodes as it would where the
// packet begins, and so does the one the data ends inside: what there is of
// its bytes is not used.
//
// That is what OpenJPH's resilient mode does, and what OpenJPEG's partial
// mode does but for one thing: OpenJPEG decodes every code-block the cut
// packet names to zero, with what earlier packets gave it. A Part 1 block
// could be decoded from part of its bytes, the arithmetic decoder extending
// them with 0xFF (ISO/IEC 15444-1 D.4.1). Over every cut of a Part 1 file
// that came further from the source than OpenJPEG's partial decode at 322 of
// the 986 it decodes, and up to 20.75 counts further on average over the
// image than this; this is never further than OpenJPEG. An HT block cannot be
// decoded from part of its bytes (15444-15 7.1).
func takeCut(r *pktReader, bands []*bandGeometry, keep bool) {
	if keep {
		for _, ct := range r.cut {
			bands[ct.band].states[ct.state].numPasses -= ct.passes
		}
	}
	r.cut = nil
}

// readPacketInto reads one packet of precinct prec of one resolution of one
// component of a tile, leaving the reader on the packet that follows, and
// builds the precinct, and its resolution's partition, if this is the first
// packet for it that is not empty.
//
// That is as late as a precinct can be built and it changes nothing a decode
// returns. A precinct's tag trees and the state of its code-blocks are
// changed only by its own packets, and only by the ones that are not empty:
// an empty packet is one zero bit (B.10.3) and is read without looking at
// either. So a precinct that has had only empty packets is exactly as it
// would be built, at whatever layer the first other packet comes.
func readPacketInto(r *pktReader, g *precinctGrid, comp, res, prec, layer int, keep bool) error {
	r.got = nil
	if !readPacketStart(r) {
		return r.undeclared
	}
	return readPacketBody(r, g.set(comp, res).at(prec), layer, keep)
}

// readPacketStart reads a packet as far as the bit that says whether it is
// empty, and reports whether there is more of it to read. An absent packet,
// which is one past the end of the data, and an empty one are both read in
// full here. So is one with an undeclared marker, as far as the marker: see
// pktReader.undeclared.
func readPacketStart(r *pktReader) bool {
	r.undeclared = nil
	if r.pos >= len(r.data) {
		return false
	}
	r.skipSOP()
	if r.undeclared != nil {
		return false
	}
	if r.readBit() == 0 {
		r.align()
		r.skipEPH()
		return false // empty packet
	}
	return true
}

// eagerPacketBody, where a test sets it, reads the rest of a packet in place
// of readPacketBody. It is how the reading of a packet header as it was,
// every code-block of every band looked at, is kept beside this one and the
// two held to the same answers.
var eagerPacketBody func(r *pktReader, bands []*bandGeometry, layer int, keep bool) error

// readPacketBody reads the rest of a packet that readPacketStart found not to
// be empty: the header's account of the code-blocks of the bands, and then
// the bodies.
func readPacketBody(r *pktReader, bands []*bandGeometry, layer int, keep bool) error {
	if eagerPacketBody != nil {
		return eagerPacketBody(r, bands, layer, keep)
	}
	h := headerRead{r: r, threshold: layer + 1, keep: keep}
	for b, bg := range bands {
		if bg.cbX == 0 || bg.cbY == 0 {
			continue
		}
		h.bg, h.band = bg, int32(b)
		h.levels = tagLevels(bg.cbX, bg.cbY)
		for y := 0; y < bg.cbY; {
			y = h.row(tagRoot, h.levels-1, 0, 0, y, 0)
			if h.done {
				if r.overrun || isPacketValue(h.err) {
					r.cut = h.parts
				}
				return h.err
			}
		}
	}
	// A header the data ends inside has no body after it.
	if r.overrun {
		r.cut = h.parts
		return h.err
	}

	r.align()
	r.skipEPH()
	if r.undeclared != nil {
		return r.undeclared
	}

	for i, ct := range h.parts {
		// A length that runs past the data is a codestream that ends early.
		// It is held against what is left, and not added to the position: a
		// length is up to 32 bits of the file's choosing, and in a 32-bit int
		// the sum wrapped for one near 2^31, passed this test, and the slice
		// below it stopped the program.
		//
		// It is not refused here. A tile may be cut inside the last packet it
		// has, with Psot corrected (B.11), and then the header says more than
		// there is: a length up to maxLength may be that, and only the walk
		// knows whether the packet is the last. A longer one is no cut packet's
		// and was refused when it was read (readLength).
		if ct.length > int64(len(r.data)-r.pos) {
			r.short, r.cut, r.got = true, h.parts[i:], h.parts[:i]
			return h.err
		}
		if keep {
			cb := &bands[ct.band].states[ct.state]
			cb.data = append(cb.data, r.data[r.pos:r.pos+int(ct.length)]...)
		}
		r.pos += int(ct.length)
	}
	r.got = h.parts
	return h.err
}

// headerRead is the reading of one packet's header: what it says of each
// code-block of each band of the precinct, in the order of the band's grid,
// row by row (B.10).
//
// The standard has every code-block looked at in turn. One that an earlier
// packet included has a bit that says whether this packet has more of it;
// one that none has is asked of the inclusion tag tree, where every node
// from the root down to its leaf is brought up to date for this layer and
// the first whose value is still not known says the block is not included.
// A node in that state says so of every code-block under it, without a bit
// read and without a change to the tree, for the rest of the packet. So the
// reading here goes down the tree and not along the grid: a row of the band
// is read by going to the code-blocks of that row under each node whose
// value is known, and a node that is not known is left, with everything
// under it, as soon as it has been brought up to date. The bits are the
// same and in the same order, because a node is first come to at the first
// code-block under it in the order of the grid either way.
//
// What it changes is what a packet costs. A node that is come to and is not
// already known reads at least one bit, so a header is read in time that
// follows its own length, and a code-block has a state from the packet that
// first includes it. Looking at every code-block cost a packet the size of
// its precinct, which for one byte that names the largest precinct there
// can be was 2^26 of them and 6 GiB of states and nodes (defect 59).
type headerRead struct {
	r         *pktReader
	bg        *bandGeometry
	band      int32 // which of the precinct's bands bg is
	levels    int   // of the band's tag trees
	threshold int   // the layer and one: what an inclusion value is read against
	keep      bool
	parts     []packetPart
	// done says the packet's reading has ended early, with err or without.
	done bool
	err  error
}

// packetPart is one code-block's contribution to a packet: so many bytes of
// the packet's body, in the order the header named them. The code-block is
// one of the states of one of the precinct's bands.
type packetPart struct {
	band, state int32
	length      int64 // 0 to maxLength, which a 32-bit int does not hold
	passes      int
}

// row reads what the header says of the code-blocks of row y of the band
// that lie under one node of the inclusion tree: node at, which is (nx, ny)
// of its level, level 0 being the code-blocks. low is its parent's value.
// It returns the next row of the node's that has anything to read, or the
// band's height where none has.
func (h *headerRead) row(at int32, level, nx, ny, y int, low int32) int {
	bg, r := h.bg, h.r
	none := bg.cbY
	n := bg.incl.node(at)
	if level == 0 && n.kids != 0 {
		// A code-block an earlier packet included: one bit.
		if r.readBit() == 1 {
			h.part(n.kids - 1)
		}
		return none
	}

	// Once the header has run out, nothing more is read, and the reading as
	// it was went on to look at every code-block that was left: each one not
	// yet included added one to the first node on its way down that was not
	// known and was below the threshold, up to the threshold. Every
	// code-block under such a node adds to that node and to nothing below
	// it, so the node is given, when it is first come to, what all of them
	// would have added, and is not touched again in a later row. What is
	// left is read again where a reader goes on with the precinct: a decode's
	// walk where it goes back to an SOP segment (sopWalk.recover).
	first := y == ny<<uint(level)
	known := n.known
	if !r.overrun || first {
		reads := !n.known && int(max(n.value, low)) < h.threshold
		known = n.settle(r, low, h.threshold)
		if r.overrun && reads {
			across := min((nx+1)<<uint(level), bg.cbX) - nx<<uint(level)
			down := min((ny+1)<<uint(level), bg.cbY) - ny<<uint(level)
			n.value = int32(min(int64(h.threshold), int64(n.value)+int64(across)*int64(down)-1))
		}
	}
	if !known {
		return none
	}
	if level == 0 {
		// The packet that first includes the code-block says how many of
		// its bit-planes are zero, in a tag tree of its own read with a
		// rising threshold until the value is known.
		v, err := r.readZeroPlanes(func(threshold int) (int, bool) {
			return bg.imsb.decode(r, h.levels, nx, ny, threshold)
		})
		state := bg.include(nx, ny)
		bg.states[state].zeroPlanes = v
		if err != nil {
			if h.err == nil {
				h.err = err
			}
			h.done = true
			return none
		}
		h.part(state)
		return none
	}

	// The two children that hold row y, the left one first, and after this
	// row whatever row either of them asks for next. A node's children in
	// its lower half are first come to at that half's first row.
	value := n.value
	below := level - 1
	cy := y >> uint(below)
	next := none
	if cy == 2*ny && (2*ny+1)<<uint(below) < bg.cbY {
		next = (2*ny + 1) << uint(below)
	}
	for across := 0; across < 2; across++ {
		cx := 2*nx + across
		if cx<<uint(below) >= bg.cbX {
			break
		}
		next = min(next, h.row(bg.incl.child(at, across, cy-2*ny), below, cx, cy, y, value))
		if h.done {
			return none
		}
	}
	return next
}

// part reads the rest of what the header says of a code-block the packet
// includes, which is one of the band's states: its coding passes and the
// length of its bytes.
func (h *headerRead) part(state int32) {
	r, cb := h.r, &h.bg.states[state]
	// The pass count sizes the length field that follows it, and it is how
	// far the block decoder may go: a rate-controlled encoder leaves most
	// blocks with fewer passes than their bit-planes allow, and a pass that
	// was never written cannot be decoded out of the bytes of the ones that
	// were. Only the layers whose bytes are kept count towards it.
	passes := readNumPasses(r)
	cb.passesSeen += passes
	if h.keep {
		cb.numPasses += passes
	}
	// An HT code-block is one cleanup pass, optionally followed by a
	// significance propagation and a magnitude refinement pass, and a
	// contribution of more than one pass is two codeword segments with a
	// length each (ISO/IEC 15444-15). The one length read below is then the
	// first of two, and the packet stream is lost from this code-block on.
	// The HT decoder here reads the cleanup pass only, so there is nothing to
	// read the second one for. That holds whether or not this layer's bytes
	// are kept, since the header has to be read either way.
	//
	// With SOP segments the header is read on, by all of its lengths, because
	// where the packet then ends says whether it has those passes or is
	// damaged (sopWalk.endsElsewhere).
	refined := r.ht && cb.passesSeen > 1 && !r.overrun
	if refined && h.err == nil {
		h.err = unsupportedf("an HT code-block with refinement passes "+
			"(%d coding passes signalled; only the cleanup pass is decoded)", cb.passesSeen)
	}
	if refined && !r.useSOP {
		h.done = true
		return
	}

	cb.lblock = r.growLblock(cb.lblock)
	length, err := r.readContribution(cb.lblock, cb.passesSeen-passes, passes)
	if err != nil && h.err == nil {
		h.err = err
	}
	// One whose length is refused is among what the packet does not deliver.
	h.parts = append(h.parts, packetPart{band: h.band, state: state, length: length, passes: passes})
	if r.overrun || err != nil {
		h.done = true
	}
}

func log2Floor(n int) int {
	l := 0
	for n > 1 {
		n >>= 1
		l++
	}
	return l
}

// skipForResolution reports whether a code-block belongs to a resolution the
// decode is not reconstructing.
//
// A decode reduced by k produces resolutions 0 through numRes-1-k; the bands of
// every resolution above that are discarded by the inverse wavelet, so
// entropy-decoding them is pure waste. Before this they were decoded in full
// and thrown away — a reduced decode returned the right samples at every level
// and cost exactly what a full one did, which is the shape of saving that
// isn't one.
func (d *decoder) skipForResolution(res, numRes int) bool {
	if d.reduceRes <= 0 {
		return false
	}
	return res > numRes-1-d.reduceRes
}

// skipForRegion reports whether a code-block cannot contribute to the region
// being decoded, and so need not be entropy-decoded at all.
//
// A block in a band of resolution r covers band coordinates that scale up by
// 2^(numRes-1-r) in the image. The synthesis filter spreads each coefficient
// over a few neighbouring samples at every level it passes through, so the
// block's influence is that rectangle grown by a margin — generously, since
// decoding a block that was not needed costs time and skipping one that was
// costs correctness.
//
// In a decode reduced by k the region is in the coordinates of the output, k
// levels down, and so is everything here: the scale is 2^(numRes-1-k-r).
//
// It answers false whenever anything is uncertain: no region, or a band whose
// geometry is degenerate.
func (d *decoder) skipForRegion(res, numRes int, bg *bandGeometry, cbx, cby int, tc *tcd.TileComponent) bool {
	if d.region == nil || bg == nil || tc == nil {
		return false
	}
	// Band coordinates scale to output coordinates by 2^(numRes-1-k-res) for the
	// LL band at resolution 0, and by one factor more for the detail bands of
	// every resolution above it: those sit at half the resolution's own grid,
	// so a coefficient at band coordinate b reaches resolution samples around
	// 2b before the remaining levels double it again.
	//
	// Ignoring that treats a detail band as if it were an LL band and skips
	// blocks that do reach the region — measured, when this first went in, as
	// 254 of 256 samples wrong in a corner region while the middle of the
	// image was fine.
	shift := uint(numRes - 1 - res - d.reduceRes)
	if res > 0 {
		shift++
	}

	bx0 := max(bg.sb.x0, (bg.firstX+cbx)*bg.cbW)
	bx1 := endWithin((bg.firstX+cbx)*bg.cbW, bg.cbW, bg.sb.x1)
	by0 := max(bg.sb.y0, (bg.firstY+cby)*bg.cbH)
	by1 := endWithin((bg.firstY+cby)*bg.cbH, bg.cbH, bg.sb.y1)
	if bx1 <= bx0 || by1 <= by0 {
		return false
	}

	// The margin covers the 5/3 and 9/7 synthesis support at every level this
	// band still passes through: four samples a level is more than either
	// filter reaches.
	//
	// In 64 bits: the shift goes to 32, and in a 32-bit int both the margin
	// and the scaled coordinates come out as 0 there, which put every block
	// of the lowest resolutions at the origin and skipped it for any region
	// away from it.
	margin := int64(4) << shift
	x0 := int64(bx0)<<shift - margin
	y0 := int64(by0)<<shift - margin
	x1 := int64(bx1)<<shift + margin
	y1 := int64(by1)<<shift + margin

	// That rectangle is on the component's own grid, in the codestream's
	// coordinates. The region is on the reference grid and counted from the
	// image's corner (decodeRegion), so the rectangle is taken there before
	// the two are compared: a sample of the component covers XRsiz columns
	// and YRsiz rows of the reference grid from its own coordinate times
	// those (A.5.1), and the image's corner is at XOsiz, YOsiz, k levels down.
	//
	// The two used to be compared as they stood. With a component subsampled
	// by two, a block that reaches reference column 240 was taken to end at
	// 120, and a region to the right of that lost it: OpenJPEG's 128x128 file
	// with 4:2:0 chroma came back with 772 and 784 of the 784 chroma samples
	// of its bottom right 28x28 different from a full decode. With an image
	// offset every block was displaced by the offset: 1,592 of the 1,600
	// samples of the top left 40x40 of a file written with -d 97,61. No
	// error in either case, and nothing wrong at the origin of an image
	// that has none of the two.
	sx, sy := int64(1), int64(1)
	if tc.Index < len(d.header.ComponentInfo) {
		ci := d.header.ComponentInfo[tc.Index]
		sx, sy = max(int64(ci.SubsamplingX), 1), max(int64(ci.SubsamplingY), 1)
	}
	ox := int64(codestream.CeilShift(int(d.header.ImageXOffset), d.reduceRes))
	oy := int64(codestream.CeilShift(int(d.header.ImageYOffset), d.reduceRes))
	x0, x1 = x0*sx-ox, x1*sx-ox
	y0, y1 = y0*sy-oy, y1*sy-oy

	r := *d.region
	return x1 <= int64(r.Min.X) || x0 >= int64(r.Max.X) || y1 <= int64(r.Min.Y) || y0 >= int64(r.Max.Y)
}
