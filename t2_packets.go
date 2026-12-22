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
	useSOP  bool
	useEPH  bool
	ht      bool
}

// newPktReader reads the packets of a tile coded as h describes.
func newPktReader(data []byte, h *codestream.Header) *pktReader {
	useSOP, useEPH := packetMarkers(h.CodingStyle.CodingStyle)
	return &pktReader{data: data, useSOP: useSOP, useEPH: useEPH, ht: h.CodingStyle.UsesHT()}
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
func (r *pktReader) skipSOP() {
	if !r.useSOP || r.bitCnt != 0 || r.pos+6 > len(r.data) {
		return
	}
	if r.data[r.pos] != 0xFF || r.data[r.pos+1] != 0x91 {
		return
	}
	r.pos += 6
	r.lastFF = false
}

// skipEPH steps over the end-of-packet-header marker (A.8.2), which follows
// every packet header when the coding style declares it, including the single
// zero bit that is an empty packet's whole header.
func (r *pktReader) skipEPH() {
	if !r.useEPH || r.pos+2 > len(r.data) {
		return
	}
	if r.data[r.pos] != 0xFF || r.data[r.pos+1] != 0x92 {
		return
	}
	r.pos += 2
}

// resyncToSOP scans forward for the next start-of-packet marker and positions
// the reader on it, reporting whether one was found.
//
// This is what SOP is for. Without it a packet whose header cannot be parsed
// ends the tile: the decoder has lost its place in a bit stream with no
// self-delimiting structure, and every later packet is unreachable however
// intact it is. With SOP the boundaries are findable, so the damage is bounded
// by the packets it actually touched.
//
// The scan starts one byte past the current position so a failure at a marker
// cannot match itself and loop. Nsop is not checked against an expected value:
// the counter wraps at 16 bits and a stream may legitimately omit SOP before
// any given packet, so a mismatch is not evidence of anything, whereas the
// marker itself is a two-byte sequence the codestream cannot otherwise contain
// — 0xFF91 is a reserved marker and code-block data is bit-stuffed to keep any
// byte after 0xFF below 0x90.
// atSOP reports whether the reader is positioned on a start-of-packet marker.
func (r *pktReader) atSOP() bool {
	return r.bitCnt == 0 && r.pos+1 < len(r.data) &&
		r.data[r.pos] == 0xFF && r.data[r.pos+1] == 0x91
}

func (r *pktReader) resyncToSOP() bool {
	if !r.useSOP {
		return false
	}
	for p := r.pos + 1; p+1 < len(r.data); p++ {
		if r.data[p] == 0xFF && r.data[p+1] == 0x91 {
			r.pos = p
			r.bitCnt = 0
			r.lastFF = false
			r.overrun = false
			return true
		}
	}
	return false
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
		}
		r.lastFF = false
	}
}

// tagTree is the tag tree of ISO/IEC 15444-1 Annex B.10. Values are coded
// incrementally against a rising threshold, and partial knowledge persists
// across queries, so a fresh unary decode per leaf is not equivalent except in
// the degenerate 1x1 case.
type tagTree struct {
	levels int
	value  [][]int
	known  [][]bool
	dimW   []int
}

func newTagTree(w, h int) *tagTree {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	t := &tagTree{}
	lw, lh := w, h
	for {
		t.dimW = append(t.dimW, lw)
		t.value = append(t.value, make([]int, lw*lh))
		t.known = append(t.known, make([]bool, lw*lh))
		if lw == 1 && lh == 1 {
			break
		}
		lw = (lw + 1) / 2
		lh = (lh + 1) / 2
	}
	t.levels = len(t.dimW)
	return t
}

// decode returns whether the leaf's value is below threshold, reading only as
// many bits as the standard requires.
func (t *tagTree) decode(r *pktReader, x, y, threshold int) (int, bool) {
	// Walk root to leaf, carrying each node's lower bound downward.
	low := 0
	for lvl := t.levels - 1; lvl >= 0; lvl-- {
		xx := x >> uint(lvl)
		yy := y >> uint(lvl)
		idx := yy*t.dimW[lvl] + xx
		if idx < 0 || idx >= len(t.value[lvl]) {
			return 0, false
		}
		if t.value[lvl][idx] < low {
			t.value[lvl][idx] = low
		}
		for !t.known[lvl][idx] && t.value[lvl][idx] < threshold {
			if r.readBit() == 1 {
				t.known[lvl][idx] = true
			} else {
				t.value[lvl][idx]++
			}
			if r.overrun {
				return t.value[lvl][idx], false
			}
		}
		low = t.value[lvl][idx]
		if !t.known[lvl][idx] {
			// Value is at least threshold; nothing below is determined yet.
			return low, false
		}
	}
	return low, true
}

// tagNode is one node of a tag tree, and the whole of the tree of a band
// that has one code-block: a tree of one node is its root and its only leaf.
// Such a band is three of every four in a precinct of 2x2 samples, and a
// tagTree for it is six allocations to hold one number and one flag.
type tagNode struct {
	value int
	known bool
}

// decode is tagTree.decode for the tree of one node.
func (n *tagNode) decode(r *pktReader, threshold int) (int, bool) {
	for !n.known && n.value < threshold {
		if r.readBit() == 1 {
			n.known = true
		} else {
			n.value++
		}
		if r.overrun {
			return n.value, false
		}
	}
	return n.value, n.known
}

// cbState is the decoder's per-code-block bookkeeping across layers.
type cbState struct {
	included   bool
	zeroPlanes int
	lblock     int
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
	blocks   []*cbState
	// The inclusion and zero-bit-plane tag trees (B.10.2). A band of one
	// code-block has no tree built and keeps the one node of each in
	// inclOne and imsbOne; see inclusion and zeroBitPlanes.
	incl, imsb       *tagTree
	inclOne, imsbOne tagNode
}

// inclusion reads, from the band's inclusion tag tree, whether the layer in
// which code-block (x, y) first appears is below threshold.
func (bg *bandGeometry) inclusion(r *pktReader, x, y, threshold int) (int, bool) {
	if bg.incl == nil {
		return bg.inclOne.decode(r, threshold)
	}
	return bg.incl.decode(r, x, y, threshold)
}

// zeroBitPlanes reads, from the band's zero-bit-plane tag tree, whether the
// number of code-block (x, y) is below threshold.
func (bg *bandGeometry) zeroBitPlanes(r *pktReader, x, y, threshold int) (int, bool) {
	if bg.imsb == nil {
		return bg.imsbOne.decode(r, threshold)
	}
	return bg.imsb.decode(r, x, y, threshold)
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
// resolutions that have had a precinct built. A tile has a resolution for
// every component times every decomposition level its header declares,
// 16,384 times 33 at the most, so what is kept for each before then is two
// words.
type precinctGrid struct {
	numRes int
	counts []int
	sets   []*precinctSet
	// What a set is made from: each component's rectangle, the precinct
	// exponents of each resolution, and the code-block's size.
	rects             [][4]int
	exps              func(res int) (int, int)
	cbWidth, cbHeight int
}

// newPrecinctGrid works out the counts and builds nothing. rect gives the
// corners of a component of the tile on the component's own grid, and false
// for a component the tile does not have.
func newPrecinctGrid(numComp, numRes, cbWidth, cbHeight int,
	rect func(comp int) (x0, y0, x1, y1 int, ok bool), exps func(res int) (int, int)) *precinctGrid {
	g := &precinctGrid{
		numRes: numRes, exps: exps, cbWidth: cbWidth, cbHeight: cbHeight,
		counts: make([]int, numComp*numRes),
		sets:   make([]*precinctSet, numComp*numRes),
		rects:  make([][4]int, numComp),
	}
	for c := 0; c < numComp; c++ {
		x0, y0, x1, y1, ok := rect(c)
		if !ok {
			continue
		}
		g.rects[c] = [4]int{x0, y0, x1, y1}
		for r := 0; r < numRes; r++ {
			ppx, ppy := exps(r)
			g.counts[c*numRes+r] = precinctsOf(precinctGridDims(x0, y0, x1, y1, numRes, r, ppx, ppy))
		}
	}
	return g
}

// buildAll builds every precinct of the tile; see eagerPrecincts.
func (g *precinctGrid) buildAll() {
	for i, n := range g.counts {
		if n > 0 {
			g.set(i/g.numRes, i%g.numRes).buildAll()
		}
	}
}

// count is the number of precincts of one resolution of one component.
func (g *precinctGrid) count(res, comp int) int {
	return g.counts[comp*g.numRes+res]
}

// set returns the partition of one resolution of one component, working it
// out the first time. It is nil where the resolution has no precincts.
func (g *precinctGrid) set(comp, res int) *precinctSet {
	i := comp*g.numRes + res
	if g.sets[i] == nil && g.counts[i] > 0 {
		rc := g.rects[comp]
		ppx, ppy := g.exps(res)
		g.sets[i] = newPrecinctSet(rc[0], rc[1], rc[2], rc[3], g.numRes, res, g.cbWidth, g.cbHeight, ppx, ppy)
	}
	return g.sets[i]
}

// reached returns the precincts of one resolution of one component that have
// been built; see precinctSet.reached.
func (g *precinctGrid) reached(comp, res int) [][]*bandGeometry {
	return g.sets[comp*g.numRes+res].reached()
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

		bg := &bandGeometry{
			bandType: s.bandType[b], sb: sb,
			firstX: firstX, firstY: firstY,
			cbX: nx, cbY: ny,
			cbW: s.ecbW, cbH: s.ecbH,
		}
		bg.blocks = make([]*cbState, nx*ny)
		for i := range bg.blocks {
			bg.blocks[i] = &cbState{lblock: 3}
		}
		// An empty precinct in this band still takes part in the
		// packet: it contributes no code-blocks, and its tag trees are
		// never read, but the band must be present so the bands stay
		// in order. A band of one code-block, or of none, has its trees
		// in the band itself.
		if nx*ny > 1 {
			bg.incl = newTagTree(nx, ny)
			bg.imsb = newTagTree(nx, ny)
		}
		bands = append(bands, bg)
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

// precAt returns the precinct index that covers image coordinate (x, y) at one
// resolution of one component, and whether a precinct actually starts there.
func (pi *posInfo) precAt(x, y, res, comp int) (int, bool) {
	if pi == nil || comp >= len(pi.dx) || res >= len(pi.ppx) {
		return 0, false
	}
	dx, dy := pi.refSpan(res, comp)
	trx0 := ceilDiv64(int64(pi.tx0), dx)
	try0 := ceilDiv64(int64(pi.ty0), dy)
	ppx, ppy := uint(pi.ppx[res]), uint(pi.ppy[res])

	// A precinct starts here when the coordinate is on the precinct grid, or
	// when it is the tile's own first coordinate and the grid does not start
	// on it.
	//
	// The two halves are in different units (B.12.1.3). The first is on the
	// reference grid, where this component's precincts are XRsiz*2^(PPx+NL-r)
	// apart. The second asks whether the resolution's own first column is on
	// its precinct grid: whether trx0*2^(NL-r) is divisible by 2^(PPx+NL-r),
	// which is trx0 by 2^PPx, with no subsampling in it. This used to divide
	// by the reference grid spacing in both. For a component that is not
	// subsampled the two are the same test. For one that is they part where
	// trx0 is a multiple of 2^PPx and not of XRsiz*2^PPx: the resolution
	// begins on its precinct grid, so the standard has no precinct start at
	// the tile's corner, and this had one start there. Unless the corner was
	// itself a multiple of the spacing, the walk then came to the same
	// precinct again at the next one: a packet too many, in what was written
	// and in what was expected of a file. With 4:2:0 chroma and 30x30 tiles,
	// 9,972 of the 16,384 luma samples of an RPCL file OpenJPEG wrote were
	// decoded wrong, with no error.
	okX := int64(x)%(dx<<ppx) == 0 || (x == pi.tx0 && trx0%(1<<ppx) != 0)
	okY := int64(y)%(dy<<ppy) == 0 || (y == pi.ty0 && try0%(1<<ppy) != 0)
	if !okX || !okY {
		return 0, false
	}
	w := pi.pw(res, comp)
	if w <= 0 {
		return 0, false
	}
	// A column and a row of the precinct grid. Both are below the grid's own
	// size, which is an int, whenever the caller's bound on the index holds.
	i := ceilDiv64(int64(x), dx)>>ppx - trx0>>ppx
	j := ceilDiv64(int64(y), dy)>>ppy - try0>>ppy
	if i < 0 || j < 0 || i >= int64(w) {
		return 0, false
	}
	return int(j*int64(w) + i), true
}

// startGrid is where the precincts of a resolution of a component start on
// the reference grid: every sx across and every sy down, and at the tile's
// own corner where the resolution does not begin on its precinct grid. It is
// the test precAt makes of a coordinate, and resolutions of components with
// the same spans and exponents share one.
type startGrid struct {
	sx, sy           int64
	cornerX, cornerY bool
}

// startGridOf returns the grid of one resolution of one component. The spans
// reach 2^55 (see refSpan), so they are 64-bit like everything formed from
// them.
func (pi *posInfo) startGridOf(res, comp int) startGrid {
	dx, dy := pi.refSpan(res, comp)
	ppx, ppy := uint(pi.ppx[res]), uint(pi.ppy[res])
	return startGrid{
		sx: dx << ppx, sy: dy << ppy,
		cornerX: ceilDiv64(int64(pi.tx0), dx)%(1<<ppx) != 0,
		cornerY: ceilDiv64(int64(pi.ty0), dy)%(1<<ppy) != 0,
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
// grid's row or no such grid's column was one where precAt said no for
// every resolution of every component.
func (pi *posInfo) eachStart(rg packetRange, visit func(res, comp, prec int) bool) bool {
	type pair struct{ comp, res int }
	var grids []startGrid
	var pairs [][]pair // of each grid, components in order and resolutions within
	index := map[startGrid]int{}
	for c := max(rg.compStart, 0); c < rg.compEnd && c < len(pi.dx); c++ {
		for r := max(rg.resStart, 0); r < rg.resEnd && r < len(pi.ppx); r++ {
			if pi.pw(r, c) <= 0 {
				continue
			}
			g := pi.startGridOf(r, c)
			i, ok := index[g]
			if !ok {
				i = len(grids)
				index[g] = i
				grids = append(grids, g)
				pairs = append(pairs, nil)
			}
			pairs[i] = append(pairs[i], pair{c, r})
		}
	}

	var rows, cols startQueue
	for i, g := range grids {
		if y := firstStart(pi.ty0, g.sy, g.cornerY); y < int64(pi.ty1) {
			rows.push(startEvent{y, i})
		}
	}
	var here []pair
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
				slices.SortFunc(here, func(a, b pair) int {
					if a.comp != b.comp {
						return a.comp - b.comp
					}
					return a.res - b.res
				})
			}
			for _, p := range here {
				pn, ok := pi.precAt(int(x), int(y), p.res, p.comp)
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
		for r := rg.resStart; r < rg.resEnd; r++ {
			for l := 0; l < rg.layEnd; l++ {
				for c := rg.compStart; c < rg.compEnd; c++ {
					if !visitAll(l, r, c) {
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
			for r := rg.resStart; r < rg.resEnd; r++ {
				for c := rg.compStart; c < rg.compEnd; c++ {
					if !visitAll(l, r, c) {
						return
					}
				}
			}
		}
	}
}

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

	type precKey struct{ c, r, p int }
	done := map[precKey]int{} // layers of each precinct already visited
	skipped := 0
	stop := false
	for _, poc := range h.ProgressionOrderChanges {
		rg := packetRange{
			layEnd:    min(int(poc.LayerEnd), numLayers),
			resStart:  int(poc.ResolutionStart),
			resEnd:    min(int(poc.ResolutionEnd), numRes),
			compStart: int(poc.ComponentStart),
			compEnd:   int(poc.ComponentEnd),
		}
		// CEpoc is one byte for fewer than 257 components, so the value that
		// means "through the last component" does not fit and is written as
		// zero (Table A.32).
		if rg.compEnd == 0 || rg.compEnd > numComp {
			rg.compEnd = numComp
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

// decodeStandardTileData decodes conforming T2 packets for one tile and writes
// the recovered coefficients into the tile components.
//
// h is the header in force for this tile, which is the main header unless the
// tile's own tile-part headers replace part of it.
func (d *decoder) decodeStandardTileData(h *codestream.Header, tile *tcd.Tile, tileData []byte, qualityLimit int) error {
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
	grid := newPrecinctGrid(len(tile.Components), numRes, cbWidth, cbHeight,
		func(c int) (int, int, int, int, bool) {
			tc := tile.Components[c]
			if tc == nil {
				return 0, 0, 0, 0, false
			}
			return tc.FullX0, tc.FullY0, tc.FullX1, tc.FullY1, true
		},
		func(r int) (int, int) { return precinctExps(h.CodingStyle, r) })
	if eagerPrecincts {
		grid.buildAll()
	}

	r := newPktReader(tileData, h)

	// One packet per precinct. Without an explicit partition there is exactly
	// one precinct per resolution, which is the geometry this walk used to
	// assume unconditionally — and why a codestream declaring a real partition
	// was read against the wrong grid from its second packet onward.
	numPrec := grid.count

	pos := headerPosInfo(h, tile.X0, tile.Y0, tile.X1, tile.Y1, len(tile.Components), numRes)

	var perr error
	resynced := 0
	// sopSeen becomes true once a packet has actually been preceded by SOP.
	// The standard permits a stream to omit the marker before any given packet
	// even when the coding style allows it, so the absence of SOP is only
	// evidence of trouble in a stream that has been writing it.
	sopSeen := false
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
		if prec >= grid.count(res, c) {
			return true
		}
		// A quality limit drops the contributions of the later layers, but
		// their packets still have to be parsed: they carry the inclusion and
		// length state the packets between them are read against, and their
		// bodies are what separates one packet from the next.
		// SOP is a positive check, not a fallback. Waiting for a parse error
		// to trigger resynchronisation does not work: a packet header is a bit
		// stream with no self-delimiting structure, so damaged bits produce a
		// different-but-readable header rather than a failure, and the decoder
		// marches on with wrong inclusion decisions and never knows. Measured
		// on this library before the check below existed, corrupting a packet
		// header with two flipped bytes, four 0xFFs, sixteen 0xFFs or sixteen
		// zeros produced no error and no resynchronisation in any case — the
		// decode simply returned wrong pixels.
		//
		// So when a stream has been putting SOP before every packet, a packet
		// that does not begin with one is the evidence that the position is
		// wrong, and that is checkable before parsing anything.
		if r.useSOP && sopSeen && !r.atSOP() {
			if r.resyncToSOP() {
				resynced++
			}
		}
		if r.useSOP && r.atSOP() {
			sopSeen = true
		}
		keep := qualityLimit <= 0 || layer < qualityLimit
		if err := readPacketInto(r, grid, c, res, prec, layer, keep); err != nil {
			// A packet this decoder cannot read is not a damaged one, and
			// stepping over it would return the image without it.
			if errors.Is(err, ErrUnsupportedFeature) {
				perr = err
				return false
			}
			// With SOP the next packet boundary is findable, so a damaged
			// packet costs its own contents rather than the rest of the tile.
			// Without it there is nothing to look for and the error stands:
			// guessing at a boundary in a bit stream with no self-delimiting
			// structure would turn a reported failure into a silent one, which
			// is the worse outcome of the two.
			if r.resyncToSOP() {
				resynced++
				return true
			}
			perr = err
			return false
		}
		if r.overrun && r.resyncToSOP() {
			resynced++
			return true
		}
		return !r.overrun
	}
	if err := forEachTilePacket(h, numRes, len(tile.Components), numPrec, pos, pocBudget(len(tileData)), visit); err != nil {
		return err
	}
	if perr != nil {
		return perr
	}
	d.resyncs += resynced

	// Decode every contributing code-block and scatter its coefficients.
	for c := 0; c < len(tile.Components); c++ {
		tc := tile.Components[c]
		if tc == nil {
			continue
		}
		tcW := tc.X1 - tc.X0
		tcH := tc.Y1 - tc.Y0
		roiShift := 0
		if c < len(h.ROIShift) {
			roiShift = int(h.ROIShift[c])
		}
		for res := 0; res < numRes; res++ {
			// The precincts that were built, in their order. One that was
			// not has no block a packet included, and contributes nothing.
			for _, bands := range grid.reached(c, res) {
				for b, bg := range bands {
					sb := bg.sb
					for cby := 0; cby < bg.cbY; cby++ {
						by0 := max(sb.y0, (bg.firstY+cby)*bg.cbH)
						by1 := endWithin((bg.firstY+cby)*bg.cbH, bg.cbH, sb.y1)
						for cbx := 0; cbx < bg.cbX; cbx++ {
							cb := bg.blocks[cby*bg.cbX+cbx]
							if !cb.included || len(cb.data) == 0 {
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
							d.regionBytes += len(cb.data)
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
							// against the coefficient word being decoded into.
							mb := h.BandMb(res, b)
							if roiShift > 0 {
								if err := checkROIBlock(roiShift, c, mb-cb.zeroPlanes, cb.numPasses, ht); err != nil {
									return err
								}
							}
							if ht {
								if err := checkHTPlacement(mb - cb.zeroPlanes); err != nil {
									return err
								}
							}
							numbps := clampBitPlanes(mb-cb.zeroPlanes, wide)
							if numbps < 1 {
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
								coeffs64 = append([]int64(nil),
									dec.DecodePlaced64(cb.data, numbps)...)
								entropy.PutHTDecoder(dec)
							case ht:
								htDec = entropy.GetHTDecoder(w, hh)
								coeffs, truncated = htDec.DecodePlaced(cb.data, numbps)
							default:
								// The Part 1 MQ coder carries int32 coefficients
								// and nothing wider. A codestream that declares a
								// budget above 32 bits and codes it with MQ is out
								// of this decoder's reach; widening what MQ
								// produces at least keeps the data flow consistent
								// with the wide tile-component, rather than
								// running the HT decoder over MQ bytes.
								//
								// The block is decoded as far as the packets
								// that were kept carry it and no further.
								t1 := entropy.NewT1(w, hh)
								coeffs, truncated = t1.DecodePasses(cb.data, numbps, cb.numPasses, bg.bandType, cbStyle)
								d.mqBlocks++
								if cb.numPasses < entropy.NumPasses(numbps) {
									d.truncatedBlocks++
								}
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
	if !readPacketStart(r) {
		return nil
	}
	return readPacketBody(r, g.set(comp, res).at(prec), layer, keep)
}

// readPacketStart reads a packet as far as the bit that says whether it is
// empty, and reports whether there is more of it to read. An absent packet,
// which is one past the end of the data, and an empty one are both read in
// full here.
func readPacketStart(r *pktReader) bool {
	if r.pos >= len(r.data) {
		return false
	}
	r.skipSOP()
	if r.readBit() == 0 {
		r.align()
		r.skipEPH()
		return false // empty packet
	}
	return true
}

// readPacketBody reads the rest of a packet that readPacketStart found not to
// be empty: the header's account of each code-block of the bands, and then
// the bodies.
func readPacketBody(r *pktReader, bands []*bandGeometry, layer int, keep bool) error {
	type contrib struct {
		cb     *cbState
		length int
	}
	var order []contrib

	for _, bg := range bands {
		for cby := 0; cby < bg.cbY; cby++ {
			for cbx := 0; cbx < bg.cbX; cbx++ {
				cb := bg.blocks[cby*bg.cbX+cbx]

				var included bool
				if !cb.included {
					// First inclusion is coded in the inclusion tag tree: the
					// value is the layer in which the block first appears.
					_, below := bg.inclusion(r, cbx, cby, layer+1)
					included = below
				} else {
					included = r.readBit() == 1
				}
				if !included {
					continue
				}

				if !cb.included {
					// Zero bit-planes, coded in its own tag tree with a rising
					// threshold until the value is fully determined.
					v := 0
					for th := 1; ; th++ {
						var ok bool
						v, ok = bg.zeroBitPlanes(r, cbx, cby, th)
						if ok || r.overrun {
							break
						}
						if th > 74 {
							break
						}
					}
					cb.zeroPlanes = v
					cb.included = true
				}

				// The pass count sizes the length field that follows it, and
				// it is how far the block decoder may go: a rate-controlled
				// encoder leaves most blocks with fewer passes than their
				// bit-planes allow, and a pass that was never written cannot
				// be decoded out of the bytes of the ones that were. Only
				// the layers whose bytes are kept count towards it.
				passes := readNumPasses(r)
				cb.passesSeen += passes
				if keep {
					cb.numPasses += passes
				}
				// An HT code-block is one cleanup pass, optionally followed by
				// a significance propagation and a magnitude refinement pass,
				// and a contribution of more than one pass is two codeword
				// segments with a length each (ISO/IEC 15444-15). The one
				// length read below is then the first of two, and the packet
				// stream is lost from this code-block on. The HT decoder here
				// reads the cleanup pass only, so there is nothing to read the
				// second one for. That holds whether or not this layer's bytes
				// are kept, since the header has to be read either way.
				if r.ht && cb.passesSeen > 1 && !r.overrun {
					return unsupportedf("an HT code-block with refinement passes "+
						"(%d coding passes signalled; only the cleanup pass is decoded)", cb.passesSeen)
				}

				// Lblock grows by the number of leading one bits.
				for r.readBit() == 1 {
					cb.lblock++
					if r.overrun || cb.lblock > 32 {
						break
					}
				}
				nbits := uint(cb.lblock) + uint(log2Floor(passes))
				length := int(r.readBits(nbits))
				order = append(order, contrib{cb: cb, length: length})
				if r.overrun {
					return nil
				}
			}
		}
	}

	r.align()
	r.skipEPH()

	for _, ct := range order {
		// A length that runs past the data is a codestream that ends early.
		// It is held against what is left, and not added to the position: a
		// length is up to 32 bits of the file's choosing, and in a 32-bit int
		// the sum wrapped for one near 2^31, passed this test, and the slice
		// below it stopped the program.
		if ct.length < 0 || ct.length > len(r.data)-r.pos {
			return nil
		}
		if keep {
			ct.cb.data = append(ct.cb.data, r.data[r.pos:r.pos+ct.length]...)
		}
		r.pos += ct.length
	}
	return nil
}

// readNumPasses decodes the coding-pass count, per Table B.4.
func readNumPasses(r *pktReader) int {
	if r.readBit() == 0 {
		return 1
	}
	if r.readBit() == 0 {
		return 2
	}
	if v := r.readBits(2); v < 3 {
		return int(v) + 3
	}
	if v := r.readBits(5); v < 31 {
		return int(v) + 6
	}
	return int(r.readBits(7)) + 37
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
// It answers false whenever anything is uncertain: no region, a reduced decode
// (where the resolution count the region was expressed against is not this
// one), or a band whose geometry is degenerate.
func (d *decoder) skipForRegion(res, numRes int, bg *bandGeometry, cbx, cby int, tc *tcd.TileComponent) bool {
	if d.region == nil || bg == nil || tc == nil {
		return false
	}
	// Band coordinates scale to output coordinates by 2^(numRes-1-res) for the
	// LL band at resolution 0, and by one factor more for the detail bands of
	// every resolution above it: those sit at half the resolution's own grid,
	// so a coefficient at band coordinate b reaches resolution samples around
	// 2b before the remaining levels double it again.
	//
	// Ignoring that treats a detail band as if it were an LL band and skips
	// blocks that do reach the region — measured, when this first went in, as
	// 254 of 256 samples wrong in a corner region while the middle of the
	// image was fine.
	shift := uint(numRes - 1 - res)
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
	// those (A.5.1), and the image's corner is at XOsiz, YOsiz.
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
	ox, oy := int64(d.header.ImageXOffset), int64(d.header.ImageYOffset)
	x0, x1 = x0*sx-ox, x1*sx-ox
	y0, y1 = y0*sy-oy, y1*sy-oy

	r := *d.region
	return x1 <= int64(r.Min.X) || x0 >= int64(r.Max.X) || y1 <= int64(r.Min.Y) || y0 >= int64(r.Max.Y)
}
