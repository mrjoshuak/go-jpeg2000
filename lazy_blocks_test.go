package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// A packet header is read by going down the inclusion tag tree to the
// code-blocks it lets the reading reach, and a code-block has a state, and a
// tag tree a node, from the packet that first comes to it. The claim is that
// this reads what looking at every code-block of every band read, bit for
// bit, and leaves the same behind, and it is an argument from B.10.2. This
// file holds the claim to the code: the reading as it was is kept here, and
// both are given the same bytes.

// gridTagTree is the tag tree as it was: every node of every level made with
// the tree.
type gridTagTree struct {
	levels int
	value  [][]int
	known  [][]bool
	dimW   []int
}

func newGridTagTree(w, h int) *gridTagTree {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	t := &gridTagTree{}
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

func (t *gridTagTree) decode(r *pktReader, x, y, threshold int) (int, bool) {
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

// gridBlock is a code-block's state as it was: one for every code-block of a
// band, made with the band.
type gridBlock struct {
	included   bool
	zeroPlanes int
	lblock     int
	data       []byte
	numPasses  int
	passesSeen int
	// state is which of the states of the band a reader was given is this
	// block's, once this reading has included it and it has been carried
	// there.
	state   int32
	carried bool
}

// gridBand is a band as it was built: every code-block's state and both tag
// trees whole.
type gridBand struct {
	cbX, cbY   int
	blocks     []*gridBlock
	incl, imsb *gridTagTree
}

func newGridBand(cbX, cbY int) *gridBand {
	bg := &gridBand{cbX: cbX, cbY: cbY, blocks: make([]*gridBlock, cbX*cbY)}
	for i := range bg.blocks {
		bg.blocks[i] = &gridBlock{lblock: 3}
	}
	bg.incl, bg.imsb = newGridTagTree(cbX, cbY), newGridTagTree(cbX, cbY)
	return bg
}

// gridReadPacketBody is readPacketBody as it was before the reading went
// down the tree: every code-block of every band in turn.
func gridReadPacketBody(r *pktReader, bands []*gridBand, layer int, keep bool) error {
	var order []gridContrib
	var refusal error
	gridCut, gridGot = nil, nil

	for band, bg := range bands {
		for cby := 0; cby < bg.cbY; cby++ {
			for cbx := 0; cbx < bg.cbX; cbx++ {
				cb := bg.blocks[cby*bg.cbX+cbx]

				var included bool
				if !cb.included {
					// First inclusion is coded in the inclusion tag tree: the
					// value is the layer in which the block first appears.
					_, below := bg.incl.decode(r, cbx, cby, layer+1)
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
						v, ok = bg.imsb.decode(r, cbx, cby, th)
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

				passes := readNumPasses(r)
				cb.passesSeen += passes
				if keep {
					cb.numPasses += passes
				}
				refined := r.ht && cb.passesSeen > 1 && !r.overrun
				if refined && refusal == nil {
					refusal = unsupportedf("an HT code-block with refinement passes "+
						"(%d coding passes signalled; only the cleanup pass is decoded)", cb.passesSeen)
				}
				if refined && !r.useSOP {
					return refusal
				}

				// Lblock grows by the number of leading one bits.
				for r.readBit() == 1 {
					cb.lblock++
					if r.overrun || cb.lblock > 32 {
						break
					}
				}
				length := 0
				if refined {
					length = htLengths(r, uint(cb.lblock), cb.passesSeen-passes, passes)
				} else {
					length = int(r.readBits(uint(cb.lblock) + uint(log2Floor(passes))))
				}
				order = append(order, gridContrib{band: band, cb: cb, length: length, passes: passes})
				if r.overrun {
					gridCut = order
					return refusal
				}
			}
		}
	}

	if r.overrun {
		gridCut = order
		return refusal
	}

	r.align()
	r.skipEPH()

	for i, ct := range order {
		if ct.length < 0 || ct.length > len(r.data)-r.pos {
			r.short, gridCut, gridGot = true, order[i:], order[:i]
			return refusal
		}
		if keep {
			ct.cb.data = append(ct.cb.data, r.data[r.pos:r.pos+ct.length]...)
		}
		r.pos += ct.length
	}
	gridGot = order
	return refusal
}

// gridContrib is one code-block's contribution to a packet read along the
// grid: which band, the block, its length and its coding passes.
type gridContrib struct {
	band           int
	cb             *gridBlock
	length, passes int
}

// gridCut is, after gridReadPacketBody, what it read of a packet the data
// ends inside and did not deliver, which gridPacketBody gives the reader as
// readPacketBody gives it (pktReader.cut).
// gridGot is what it did deliver (pktReader.got).
var gridCut, gridGot []gridContrib

// treeNodeAt returns node (nx, ny) of one level of a tag tree made on
// descent, level 0 being the leaves, and whether anything has come down to
// it. One nothing has come down to is zero and not known.
func treeNodeAt(t *tagTree, levels, level, nx, ny int) (tagNode, bool) {
	n := t.root
	for lvl := levels - 1; lvl > level; lvl-- {
		if n.kids == 0 {
			return tagNode{}, false
		}
		across, down := (nx>>uint(lvl-1-level))&1, (ny>>uint(lvl-1-level))&1
		n = t.nodes[int(n.kids)-1+down*2+across]
	}
	return n, true
}

// sameAsGrid compares a band read down the tree with one read along the
// grid: every code-block's state, and every node of both tag trees. It
// returns the first difference.
func sameAsGrid(bg *bandGeometry, ref *gridBand) error {
	states := make([]*cbState, len(ref.blocks))
	last := -1
	for _, cb := range bg.blocks() {
		if cb.at < 0 || cb.at >= len(states) {
			return fmt.Errorf("a state for code-block %d of %d", cb.at, len(states))
		}
		// In the order of the grid, which is the order they are decoded
		// in, and each once.
		if cb.at <= last {
			return fmt.Errorf("code-block %d comes after %d among the included", cb.at, last)
		}
		last = cb.at
		states[cb.at] = cb
	}
	for at, want := range ref.blocks {
		got := states[at]
		if (got != nil) != want.included {
			return fmt.Errorf("code-block %d: included %v down the tree and %v along the grid", at, got != nil, want.included)
		}
		if got == nil {
			continue
		}
		if got.zeroPlanes != want.zeroPlanes || got.lblock != want.lblock || got.numPasses != want.numPasses ||
			got.passesSeen != want.passesSeen || !bytes.Equal(got.data, want.data) {
			return fmt.Errorf("code-block %d: zero planes %d, lblock %d, passes %d of %d, %d bytes down the tree; %d, %d, %d of %d, %d along the grid",
				at, got.zeroPlanes, got.lblock, got.numPasses, got.passesSeen, len(got.data),
				want.zeroPlanes, want.lblock, want.numPasses, want.passesSeen, len(want.data))
		}
	}
	if bg.cbX == 0 || bg.cbY == 0 {
		return nil
	}
	levels := tagLevels(bg.cbX, bg.cbY)
	for _, pair := range []struct {
		name string
		tree *tagTree
		grid *gridTagTree
	}{{"inclusion", &bg.incl, ref.incl}, {"zero bit-plane", &bg.imsb, ref.imsb}} {
		if pair.grid.levels != levels {
			return fmt.Errorf("the %s tree has %d levels along the grid and %d down the tree", pair.name, pair.grid.levels, levels)
		}
		for lvl := 0; lvl < levels; lvl++ {
			w := pair.grid.dimW[lvl]
			for i, v := range pair.grid.value[lvl] {
				n, _ := treeNodeAt(pair.tree, levels, lvl, i%w, i/w)
				if int(n.value) != v || n.known != pair.grid.known[lvl][i] {
					return fmt.Errorf("the %s tree's node %d of level %d: value %d, known %v down the tree; %d, %v along the grid",
						pair.name, i, lvl, n.value, n.known, v, pair.grid.known[lvl][i])
				}
			}
		}
	}
	return nil
}

// packetStream is a precinct's packets, one a layer, as bytes, with the
// shapes of its bands.
type packetStream struct {
	name   string
	shapes [][2]int // code-blocks across and down, a band each
	layers int
	data   []byte
	ht     bool
}

// writtenStream has this package's packet writer write a precinct's packets
// for code-blocks that begin in a layer drawn for each, or in none, with
// contributions of drawn lengths: packets that mean something, with bands
// mostly empty where sparse says so.
func writtenStream(rng *rand.Rand, name string, shapes [][2]int, layers int, sparse bool) packetStream {
	var bands []*t2Band
	for _, sh := range shapes {
		bg := &t2Band{cbX: sh[0], cbY: sh[1], incl: newTagTreeEnc(sh[0], sh[1]), imsb: newTagTreeEnc(sh[0], sh[1])}
		for i := 0; i < sh[0]*sh[1]; i++ {
			cb := &t2Block{zeroPlanes: rng.Intn(12), layers: make([]t2Contribution, layers), lblock: 3}
			first := rng.Intn(layers + 1) // layers: never
			if sparse && rng.Intn(40) != 0 {
				first = layers
			}
			for l := first; l < layers; l++ {
				if l > first && rng.Intn(3) == 0 {
					continue
				}
				n := 1 + rng.Intn(6)
				if rng.Intn(8) == 0 {
					n = 1 + rng.Intn(700) // long enough to raise Lblock
				}
				data := make([]byte, n)
				rng.Read(data)
				cb.layers[l] = t2Contribution{data: data, passes: 1 + rng.Intn(40)}
			}
			bg.blocks = append(bg.blocks, cb)
		}
		bg.setTagTreeLeaves(layers)
		bands = append(bands, bg)
	}
	s := packetStream{name: name, shapes: shapes, layers: layers}
	for l := 0; l < layers; l++ {
		s.data = append(s.data, encodePacket(bands, l, false)...)
	}
	return s
}

// drawnStream is bytes that mean nothing, drawn with ones as likely as
// weight says: what a reader makes of a header it cannot trust.
func drawnStream(rng *rand.Rand, name string, shapes [][2]int, layers, n int, weight float64) packetStream {
	data := make([]byte, n)
	for i := range data {
		for b := 0; b < 8; b++ {
			if rng.Float64() < weight {
				data[i] |= 1 << uint(b)
			}
		}
	}
	return packetStream{name: name, shapes: shapes, layers: layers, data: data}
}

// readTally counts what a comparison went through.
type readTally struct {
	streams, packets, included, overruns, resumed, refused int
}

// readBothWays reads a stream's packets down the tree and along the grid,
// from the same bytes, and compares after every packet: the error, where
// the reader is and whether it ran out, every code-block's state and every
// node of both trees. The stream is cut at cut bytes; what follows the cut
// is given to a second reader that takes the reading up at the next packet,
// with the bands as the first left them, which is what the packet index
// does at a tile-part's end, where what a reading leaves behind after it
// has run out is read again.
func readBothWays(s packetStream, cut int, keepLayers int, tally *readTally) error {
	h := &codestream.Header{}
	if s.ht {
		h.CodingStyle.CodeBlockStyle = codestream.CodeBlockHT
	}
	var tree []*bandGeometry
	var grid []*gridBand
	for _, sh := range s.shapes {
		tree = append(tree, &bandGeometry{cbX: sh[0], cbY: sh[1], cbW: 4, cbH: 4})
		grid = append(grid, newGridBand(sh[0], sh[1]))
	}
	parts := [][]byte{s.data[:cut], s.data[cut:]}
	part := 0
	// A small precinct is compared after every packet. A large one is
	// compared when a reading runs out, when it is taken up again and at
	// the end, since a comparison looks at every code-block and every node.
	blocks := 0
	for _, sh := range s.shapes {
		blocks += sh[0] * sh[1]
	}
	rt, rg := newPktReader(parts[0], h), newPktReader(parts[0], h)
	tally.streams++
	for layer := 0; layer < s.layers; layer++ {
		if (rt.overrun || rt.pos >= len(rt.data)) && part == 0 && len(parts[1]) > 0 {
			part = 1
			rt, rg = newPktReader(parts[1], h), newPktReader(parts[1], h)
			tally.resumed++
		}
		keep := layer < keepLayers
		taken := part == 1 && rt.pos == 0
		var et, eg error
		if readPacketStart(rt) {
			et = readPacketBody(rt, tree, layer, keep)
		}
		if readPacketStart(rg) {
			eg = gridReadPacketBody(rg, grid, layer, keep)
		}
		tally.packets++
		where := fmt.Sprintf("%s, cut at %d of %d, layer %d", s.name, cut, len(s.data), layer)
		if (et == nil) != (eg == nil) || (et != nil && et.Error() != eg.Error()) {
			return fmt.Errorf("%s: down the tree %v, along the grid %v", where, et, eg)
		}
		if rt.pos != rg.pos || rt.overrun != rg.overrun || rt.bitCnt != rg.bitCnt || rt.lastFF != rg.lastFF {
			return fmt.Errorf("%s: the reader is at %d (run out: %v) down the tree and at %d (%v) along the grid",
				where, rt.pos, rt.overrun, rg.pos, rg.overrun)
		}
		if blocks <= 128 || rt.overrun || taken || et != nil || layer == s.layers-1 {
			for b := range tree {
				if err := sameAsGrid(tree[b], grid[b]); err != nil {
					return fmt.Errorf("%s, band %d of %dx%d: %v", where, b, s.shapes[b][0], s.shapes[b][1], err)
				}
			}
		}
		if rt.overrun {
			tally.overruns++
		}
		if et != nil {
			tally.refused++
			break
		}
	}
	for _, bg := range tree {
		tally.included += len(bg.blocks())
	}
	return nil
}

// packetStreams returns the streams the two readings are compared on.
func packetStreams() []packetStream {
	rng := rand.New(rand.NewSource(59))
	shapeSets := [][][2]int{
		{{1, 1}},
		{{1, 1}, {1, 1}, {1, 1}},
		{{2, 2}},
		{{3, 1}, {1, 3}, {3, 3}},
		{{5, 3}},
		{{4, 4}, {0, 3}, {4, 4}},
		{{8, 8}},
		{{9, 7}, {7, 9}, {9, 9}},
		{{17, 5}},
		{{1, 33}},
		{{33, 1}},
		{{32, 32}},
		{{40, 24}, {24, 40}, {40, 40}},
	}
	var out []packetStream
	for i, shapes := range shapeSets {
		for _, layers := range []int{1, 3, 8} {
			out = append(out, writtenStream(rng, fmt.Sprintf("written %d in %d layers", i, layers), shapes, layers, false))
			out = append(out, writtenStream(rng, fmt.Sprintf("written sparse %d in %d layers", i, layers), shapes, layers, true))
		}
		for j, weight := range []float64{0.5, 0.1, 0.9, 0.02, 0.3} {
			out = append(out, drawnStream(rng, fmt.Sprintf("drawn %d at %.2f", i, weight), shapes, 6, 12+rng.Intn(120), weight))
			if j == 0 {
				ht := drawnStream(rng, fmt.Sprintf("drawn %d as HT", i), shapes, 6, 12+rng.Intn(60), 0.5)
				ht.ht = true
				out = append(out, ht)
			}
		}
	}
	return out
}

// TestAPacketHeaderReadDownTheTreeIsTheOneReadAlongTheGrid reads packet
// headers both ways and holds the reading that goes down the inclusion tree
// to the one that looks at every code-block: the same error, the reader in
// the same place, the same state for every code-block and the same value in
// every node of both tag trees, after every packet.
//
// The streams are packets this package's writer wrote, for bands from one
// code-block to 40x40, full and nearly empty, in one, three and eight
// layers; and bytes that mean nothing, drawn with few ones, many and half,
// which is what takes the reading into the corners a writer never does.
// Each is read whole and cut at every byte, and where it is cut the rest
// is given to a second reader that goes on from the next packet with the
// bands as they were left, because what a reading leaves in the trees after
// it has run out of bytes is read again there.
func TestAPacketHeaderReadDownTheTreeIsTheOneReadAlongTheGrid(t *testing.T) {
	var tally readTally
	failures := 0
	for i, s := range packetStreams() {
		// Under the race detector, every tenth stream.
		if underRaceDetector && i%10 != 0 {
			continue
		}
		// Every cut of a short stream; of a long one every cut of its first
		// 64 bytes and 64 more spread over the rest.
		cuts := []int{len(s.data)}
		stride := max(1, (len(s.data)-64)/64)
		for c := 0; c < len(s.data); c++ {
			if len(s.data) <= 160 || c < 64 || c%stride == 0 {
				cuts = append(cuts, c)
			}
		}
		for n, cut := range cuts {
			// Every layer's bytes kept, and for the whole stream and every
			// eighth cut the later half's not.
			keeps := []int{s.layers}
			if n%8 == 0 {
				keeps = append(keeps, s.layers/2)
			}
			for _, keep := range keeps {
				if err := readBothWays(s, cut, keep, &tally); err != nil {
					failures++
					if failures <= 8 {
						t.Error(err)
					}
				}
			}
		}
	}
	if failures > 8 {
		t.Errorf("%d readings differ in all", failures)
	}
	t.Logf("%d readings of %d packets: %d code-blocks included, %d packets that ran out of bytes, %d readings taken up by a second reader, %d refused",
		tally.streams, tally.packets, tally.included, tally.overruns, tally.resumed, tally.refused)
	if !underRaceDetector && (tally.included < 1000000 || tally.overruns < 5000 || tally.resumed < 2000 || tally.refused < 100) {
		t.Errorf("the streams are not what the test says they are: %+v", tally)
	}
}

// gridBands holds, for each band a reader has been given while
// gridPacketBody stands in for readPacketBody, the band as it used to be
// built: every code-block's state and both tag trees whole.
var gridBands map[*bandGeometry]*gridBand

// gridPacketsRead counts the packets gridPacketBody has read, so that a
// test can say the reading along the grid is what it compared with.
var gridPacketsRead int

// gridPacketBody reads the rest of a packet as it was read before the
// reading went down the tree, against a band built whole, and carries what
// it finds into the band the reader was given: a state for each code-block
// it has included, with what the headers have said of it. What decodes the
// code-blocks afterwards is the same either way, so a decode through this
// differs from one through readPacketBody in the reading of packet headers
// and in nothing else.
func gridPacketBody(r *pktReader, bands []*bandGeometry, layer int, keep bool) error {
	refs := make([]*gridBand, len(bands))
	for i, bg := range bands {
		if gridBands[bg] == nil {
			gridBands[bg] = newGridBand(bg.cbX, bg.cbY)
		}
		refs[i] = gridBands[bg]
	}
	err := gridReadPacketBody(r, refs, layer, keep)
	gridPacketsRead++
	for i, bg := range bands {
		for at, b := range refs[i].blocks {
			if !b.included {
				continue
			}
			if !b.carried {
				b.state, b.carried = bg.include(at%bg.cbX, at/bg.cbX), true
			}
			s := &bg.states[b.state]
			s.zeroPlanes, s.lblock, s.data = b.zeroPlanes, b.lblock, b.data
			s.numPasses, s.passesSeen = b.numPasses, b.passesSeen
		}
	}
	parts := func(contribs []gridContrib) []packetPart {
		var out []packetPart
		for _, ct := range contribs {
			out = append(out, packetPart{band: int32(ct.band), state: ct.cb.state, length: ct.length, passes: ct.passes})
		}
		return out
	}
	r.got = parts(gridGot)
	if gridCut != nil {
		r.cut = parts(gridCut)
	}
	return err
}

// alongTheGrid runs f with packet headers read as they were, every
// code-block of every band looked at.
func alongTheGrid(f func()) {
	gridBands, eagerPacketBody = map[*bandGeometry]*gridBand{}, gridPacketBody
	defer func() { gridBands, eagerPacketBody = nil, nil }()
	f()
}

// TestAPacketCostsWhatItIncludes reads the packets of a precinct of 512x512
// code-blocks of which 24 are included, as this package's writer wrote
// them, in three layers, and holds what the reading allocates to those 24:
// their states, and the nodes of the two tag trees on the way down to them.
//
// A precinct used to be built with a state for every code-block and both
// trees whole, 96 bytes a code-block: 24 MiB for this one before a bit of
// it was read, which the reading along the grid kept here still costs and
// is measured to. The limit is 128 KiB, and a hundredth of that reading.
//
// What is read has to be what was written: each of the 24 with its zero
// bit-planes and its bytes, and the other 262,120 with nothing.
func TestAPacketCostsWhatItIncludes(t *testing.T) {
	const side, layers, included = 512, 3, 24
	rng := rand.New(rand.NewSource(24))
	band := &t2Band{cbX: side, cbY: side, incl: newTagTreeEnc(side, side), imsb: newTagTreeEnc(side, side)}
	never := make([]t2Contribution, layers)
	for i := 0; i < side*side; i++ {
		band.blocks = append(band.blocks, &t2Block{layers: never, lblock: 3})
	}
	wrote := map[int]*t2Block{}
	for len(wrote) < included {
		at := rng.Intn(side * side)
		if wrote[at] != nil {
			continue
		}
		cb := &t2Block{zeroPlanes: rng.Intn(9), layers: make([]t2Contribution, layers), lblock: 3}
		for l := rng.Intn(layers); l < layers; l++ {
			data := make([]byte, 1+rng.Intn(40))
			rng.Read(data)
			cb.layers[l] = t2Contribution{data: data, passes: 1 + rng.Intn(6)}
		}
		band.blocks[at], wrote[at] = cb, cb
	}
	band.setTagTreeLeaves(layers)
	var stream []byte
	for l := 0; l < layers; l++ {
		stream = append(stream, encodePacket([]*t2Band{band}, l, false)...)
	}

	read := func(body func(r *pktReader, layer int) error) uint64 {
		t.Helper()
		var grew uint64
		underHeapGuard(t.Name(), 256<<20, func() {
			grew = allocatedBy(func() {
				r := newPktReader(stream, &codestream.Header{})
				for l := 0; l < layers; l++ {
					if !readPacketStart(r) {
						t.Fatalf("layer %d: the packet is empty", l)
					}
					if err := body(r, l); err != nil {
						t.Fatalf("layer %d: %v", l, err)
					}
				}
				if r.overrun || r.pos != len(stream) {
					t.Fatalf("the reader ended at %d of %d (run out: %v)", r.pos, len(stream), r.overrun)
				}
			})
		})
		return grew
	}
	tree := &bandGeometry{cbX: side, cbY: side, cbW: 4, cbH: 4}
	down := read(func(r *pktReader, l int) error { return readPacketBody(r, []*bandGeometry{tree}, l, true) })
	var grid *gridBand
	along := read(func(r *pktReader, l int) error {
		if grid == nil {
			grid = newGridBand(side, side)
		}
		return gridReadPacketBody(r, []*gridBand{grid}, l, true)
	})

	blocks := tree.blocks()
	if len(blocks) != included {
		t.Fatalf("%d code-blocks read as included; %d were written", len(blocks), included)
	}
	for _, cb := range blocks {
		w := wrote[cb.at]
		if w == nil {
			t.Fatalf("code-block %d read as included; it was not written", cb.at)
		}
		var data []byte
		for _, ct := range w.layers {
			data = append(data, ct.data...)
		}
		if cb.zeroPlanes != w.zeroPlanes || !bytes.Equal(cb.data, data) {
			t.Errorf("code-block %d: %d zero bit-planes and %d bytes read; %d and %d written", cb.at, cb.zeroPlanes, len(cb.data), w.zeroPlanes, len(data))
		}
	}
	if err := sameAsGrid(tree, grid); err != nil {
		t.Errorf("down the tree and along the grid: %v", err)
	}
	t.Logf("%d of %d code-blocks in %d bytes: %d KiB read down the tree, %d KiB along the grid", included, side*side, len(stream), down>>10, along>>10)
	if limit := min(uint64(128<<10), along/100); down > limit {
		t.Errorf("reading %d code-blocks of %d allocated %d KiB, and %d KiB along the grid; a packet is to cost what it includes", included, side*side, down>>10, along>>10)
	}
}

// TestAPacketThatIncludesNothingIsReadInNoTime reads 2,000 packets of the
// largest precinct there can be, 8192x8192 code-blocks, each of which is
// not empty and includes nothing, and holds the reading to the time the
// same bytes take for a precinct of 2x2.
//
// The bytes are 0xC0 and then 0x80 over again. The first says, after the
// bit for a packet that is not empty, that the inclusion tree's root is
// known and its four children are not below the layer's threshold; each of
// the rest says the four children are still not. That is the same four
// nodes for a tree of two levels and for one of fourteen, so the two
// readings do the same work, and the reading that looked at every
// code-block did 2^26 times as much for the one as for the other: 6 GiB
// before the first packet, and sixteen packets in 8.6 s (main at 87e3006,
// through BuildPacketIndex).
//
// The limit is twenty times the small precinct's time, and 50 ms, and 64
// KiB allocated for the large one.
func TestAPacketThatIncludesNothingIsReadInNoTime(t *testing.T) {
	const packets = 2000
	stream := bytes.Repeat([]byte{0x80}, packets)
	stream[0] = 0xC0
	read := func(side int) func() {
		return func() {
			band := []*bandGeometry{{cbX: side, cbY: side, cbW: 4, cbH: 4}}
			r := newPktReader(stream, &codestream.Header{})
			for l := 0; l < packets; l++ {
				if !readPacketStart(r) {
					t.Fatalf("%dx%d, layer %d: the packet is empty", side, side, l)
				}
				if err := readPacketBody(r, band, l, true); err != nil {
					t.Fatalf("%dx%d, layer %d: %v", side, side, l, err)
				}
			}
			if r.overrun || r.pos != packets || len(band[0].blocks()) != 0 {
				t.Fatalf("%dx%d: the reader ended at %d of %d (run out: %v) with %d code-blocks included",
					side, side, r.pos, packets, r.overrun, len(band[0].blocks()))
			}
			if n, _ := treeNodeAt(&band[0].incl, tagLevels(side, side), tagLevels(side, side)-2, 1, 1); n.known || n.value != packets {
				t.Fatalf("%dx%d: the root's last child is at %d (known: %v) after %d layers", side, side, n.value, n.known, packets)
			}
		}
	}
	control := timeOf(read(2))
	limit := 20*control + 50*time.Millisecond
	var grew uint64
	took, ok := within(limit, func() {
		underHeapGuard(t.Name(), 256<<20, func() { grew = allocatedBy(read(8192)) })
	})
	t.Logf("%d packets: %v and %d KiB for 8192x8192 code-blocks, %v for 2x2", packets, took, grew>>10, control)
	if !ok {
		t.Errorf("%d packets that include nothing took %v for 8192x8192 code-blocks and %v for 2x2: the reading is going where the tree does not send it", packets, took, control)
	}
	if grew > 64<<10 {
		t.Errorf("%d packets that include nothing allocated %d KiB for 8192x8192 code-blocks", packets, grew>>10)
	}
}

// TestATilePartThatEndsInsideAPacketEndsTheTileBothWays takes the bytes
// off the end of a tile-part that has another after it, and holds every
// entry point to the same answer with packet headers read down the tree and
// along the grid.
//
// It is where what a reading leaves in a precinct's tag trees after its
// bytes have run out used to be read again: the index went on with the next
// tile-part from the packet after the lost one, against trees that one had
// left half read. Now the tile ends there (defect 106), in the index and in a
// decode, and what is held here besides the agreement is that no packet after
// the lost one is found. The files are OpenJPEG's, four layers in a
// tile-part each and three resolutions in a tile-part each
// (testdata/README), so a precinct's later packets are in the tile-parts
// that follow; every tile-part but the last is shortened by each of its
// first 48 bytes from the end and by 48 lengths more.
//
// That the packets before the cut are the file's is
// TestATilePartThatLostItsEndIsRefused.
func TestATilePartThatEndsInsideAPacketEndsTheTileBothWays(t *testing.T) {
	shortened, lostThenFound := 0, 0
	for _, name := range []string{"layers-tpl.j2k", "layers-tpr-RPCL.j2k"} {
		cs, err := os.ReadFile(filepath.Join("testdata", "oracle", name))
		if err != nil {
			t.Fatal(err)
		}
		parts, _ := walkCodestream(t, cs)
		if len(parts) < 3 {
			t.Fatalf("%s has %d tile-parts; it was written with three or four", name, len(parts))
		}
		for i, tp := range parts[:len(parts)-1] {
			// Its data is what follows SOD (A.4.2).
			p := tp.start + 12
			for binary.BigEndian.Uint16(cs[p:]) != 0xFF93 {
				p += 2 + int(binary.BigEndian.Uint16(cs[p+2:]))
			}
			end := tp.start + tp.length
			data := end - (p + 2)
			stride := max(1, (data-48)/48)
			for k := 1; k <= data; k++ {
				if k > 48 && k%stride != 0 {
					continue
				}
				// Under the race detector, one in thirty-two.
				if underRaceDetector && k%32 != 1 {
					continue
				}
				cut := append(append([]byte(nil), cs[:end-k]...), cs[end:]...)
				binary.BigEndian.PutUint32(cut[tp.start+6:], uint32(tp.length-k))
				answersBothWays(t, fmt.Sprintf("%s with %d bytes off the end of tile-part %d", name, k, i), cut)
				shortened++

				var idx *PacketIndex
				underTolerantDefault(func() { idx, err = BuildPacketIndex(cut) })
				if err != nil {
					t.Fatalf("%s with %d bytes off the end of tile-part %d: %v", name, k, i, err)
				}
				lost := false
				for _, a := range idx.AllAddresses() {
					rg, ok := idx.Range(a)
					found := ok && rg.Length > 0
					if lost && found {
						lostThenFound++
						break
					}
					lost = lost || !found
				}
			}
		}
	}
	t.Logf("%d shortened tile-parts read both ways, %d of them with a packet lost and a later one found", shortened, lostThenFound)
	if lostThenFound != 0 || !underRaceDetector && shortened < 300 {
		t.Errorf("%d shortened tile-parts, %d with a packet lost and a later one found; the files have five tile-parts to shorten, 388 cuts between them and none of the kind",
			shortened, lostThenFound)
	}
}

// twoTileParts returns a codestream of one tile in two tile-parts, the first
// holding first and the second second, under the header s describes.
func twoTileParts(s headerSpec, first, second []byte) []byte {
	s.tiles, s.data, s.psot = 1, first, psotExact
	cs := s.codestream()
	sot := len(cs) - 2 - len(first) - 14
	cs[sot+11] = 2 // TNsot: two tile-parts (A.4.2)
	cs = cs[:len(cs)-2]
	cs = append(cs, 0xFF, 0x90, 0, 10, 0, 0)
	cs = binary.BigEndian.AppendUint32(cs, uint32(14+len(second)))
	cs = append(cs, 1, 2, 0xFF, 0x93)
	cs = append(cs, second...)
	return append(cs, 0xFF, 0xD9)
}

// TestAPrecinctIsNotReadAgainAfterAPacketRanOut reads, both
// ways, codestreams in which a packet header runs past the end of its
// tile-part and the next has more packets of its precinct: one precinct of
// 8x8 code-blocks in twelve layers, and two tile-parts of bytes that mean
// nothing, the first from one byte long to forty; and the same after three,
// six and nine empty packets, where the packet that runs out is the first
// to come to the trees and finds every node as far below the layer's
// threshold as it can be.
//
// The files of the test before this one do not reach what this does. Their
// bands are 2x2 code-blocks, a tag tree of a root and four leaves, and a
// header that runs out in one leaves every node it had not come to where
// one more bit would have left it. In a tree of four levels a node can be
// left further behind than that: the reading along the grid went on to
// look at every code-block under it and each added one, up to the layer's
// threshold, and the reading down the tree gives the node the same in one
// step and leaves what is under it alone. A later packet of the precinct
// showed whether it does, while the index read one. It does not now: the
// tile ends at the packet that ran out (defect 106). That the two leave the
// same is TestAPacketHeaderReadDownTheTreeIsTheOneReadAlongTheGrid.
func TestAPrecinctIsNotReadAgainAfterAPacketRanOut(t *testing.T) {
	s := baseHeader(32, 32)
	s.levels, s.layers = 0, 12
	s.xcb, s.ycb = 2, 2
	rng := rand.New(rand.NewSource(63))
	type lengths struct{ empty, drawn int }
	var firsts []lengths
	for n := 1; n <= 40; n++ {
		firsts = append(firsts, lengths{0, n})
	}
	for _, empty := range []int{3, 6, 9} {
		for n := 1; n <= 8; n++ {
			firsts = append(firsts, lengths{empty, n})
		}
	}
	files, lostThenFound, alongGrid := 0, 0, gridPacketsRead
	for _, weight := range []float64{0.5, 0.3, 0.1, 0.7} {
		for i, l := range firsts {
			// Under the race detector, every fifth.
			if underRaceDetector && i%5 != 0 {
				continue
			}
			// An empty packet is a byte of zero (B.10.3). The one after
			// them is not empty, so that its header is read.
			first := append(make([]byte, l.empty), drawnStream(rng, "", nil, 0, l.drawn, weight).data...)
			first[l.empty] |= 0x80
			second := drawnStream(rng, "", nil, 0, 64, weight).data
			cs := twoTileParts(s, first, second)
			answersBothWays(t, fmt.Sprintf("two tile-parts, %d empty packets and %d bytes and then %d, drawn at %.1f", l.empty, l.drawn, len(second), weight), cs)
			files++

			var idx *PacketIndex
			var err error
			underTolerantDefault(func() { idx, err = BuildPacketIndex(cs) })
			if err != nil {
				t.Fatalf("BuildPacketIndex: %v", err)
			}
			lost := false
			for _, a := range idx.AllAddresses() {
				_, found := idx.Range(a)
				if lost && found {
					lostThenFound++
					break
				}
				lost = lost || !found
			}
		}
	}
	alongGrid = gridPacketsRead - alongGrid
	t.Logf("%d codestreams read both ways, %d of them with a packet lost in the first tile-part and one found in the second; %d packets read along the grid",
		files, lostThenFound, alongGrid)
	// A comparison of the reading down the tree with itself would pass too.
	if alongGrid == 0 {
		t.Errorf("no packet was read along the grid for %d codestreams: the two readings compared are not two", files)
	}
	if !underRaceDetector && files != 256 || lostThenFound != 0 {
		t.Errorf("%d codestreams, %d with a packet lost and a later one found; made for 256 and for none", files, lostThenFound)
	}
}

// TestOfTwoCodeBlocksADecodeCannotReadTheFirstInTheGridIsTheOneNamed holds
// the order a band's included code-blocks are decoded in to the order of
// the grid, row by row, by the one thing that shows it: which of two that
// cannot be decoded the error names.
//
// A code-block has a state from the packet that first includes it, and the
// states are kept as they come, so a band's are in the order of the grid
// only while no later layer includes a code-block that lies before one an
// earlier layer did. Here the second code-block of a band of two comes in
// the first layer and the first in the second, both HT and both placed
// below the lowest bit-plane, which is refused (ht_placement_test.go): the
// first by three bit-planes and the second by five. The decode that looked
// at every code-block of a band in turn refused the first: main at 87e3006,
// the last to do so, refuses this file by three.
//
// The packets are this package's writer's; where each code-block is placed
// is its count of missing bit-planes, Mb less one and the distance below
// (unsupported.go, checkHTPlacement), with Mb the guard bits and the
// exponent less one (E-2).
func TestOfTwoCodeBlocksADecodeCannotReadTheFirstInTheGridIsTheOneNamed(t *testing.T) {
	s := baseHeader(8, 4)
	s.levels, s.layers = 0, 2
	s.xcb, s.ycb = 2, 2
	s.style = 0x40
	s.guard, s.exponent = 2, 8
	const mb = 2 + 8 - 1
	band := &t2Band{cbX: 2, cbY: 1, incl: newTagTreeEnc(2, 1), imsb: newTagTreeEnc(2, 1)}
	for _, c := range []struct{ layer, below int }{{1, 3}, {0, 5}} {
		cb := &t2Block{zeroPlanes: mb - 1 + c.below, layers: make([]t2Contribution, 2), lblock: 3}
		cb.layers[c.layer] = t2Contribution{data: []byte{0x12, 0x34}, passes: 1}
		band.blocks = append(band.blocks, cb)
	}
	band.setTagTreeLeaves(2)
	for l := 0; l < 2; l++ {
		s.data = append(s.data, encodePacket([]*t2Band{band}, l, false)...)
	}
	cs := s.codestream()

	// Both code-blocks are in the file, each in its layer: the index finds
	// two packets that are not empty.
	if packets := packetsOf(t, cs); len(packets) != 2 || !packets[0].notEmpty || !packets[1].notEmpty {
		t.Fatalf("the file's packets are %+v; it was written as two that are not empty", packets)
	}
	const want = "an HT code-block whose cleanup pass is placed below the lowest bit-plane (by 3)"
	refusal := func() string {
		_, err := Decode(bytes.NewReader(cs))
		if err == nil || !errors.Is(err, ErrUnsupportedFeature) {
			t.Fatalf("Decode: %v; both code-blocks are placed below the lowest bit-plane", err)
		}
		return err.Error()
	}
	if got := refusal(); !strings.Contains(got, want) {
		t.Errorf("Decode refused with %q; the first code-block of the grid is %q", got, want)
	}
	answersBothWays(t, "two HT code-blocks placed below the lowest bit-plane", cs)
}
