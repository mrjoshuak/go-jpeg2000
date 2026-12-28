package jpeg2000

import (
	"math"
	"slices"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// progressions is what the progression order changes of a header say, for any
// tile it is in force for: which layers of a resolution of a component each of
// them sends.
//
// A POC entry names a range of resolutions and components, a layer count and an
// order, and stands for the packets of that range that no earlier entry has
// already sent (ISO/IEC 15444-1 A.6.6, B.12.2). So what an entry adds to a
// resolution of a component is the layers past the most an earlier one reached
// there. Entries overlap freely: the standard's conformance codestream p0_07
// follows resolutions 0 to 2 with an entry for 0 to 7, which means resolution
// 3. Without a POC there is one entry, for everything.
//
// It answers for one resolution of one component at a time, and only when it is
// asked, so an entry that adds nothing to a tile costs the tile nothing.
type progressions struct {
	pocs   []codestream.ProgressionOrderChange
	layers int
	numRes int
	// looked counts the entries gone through one by one. Once that is what an
	// entryTree costs to make, one is made.
	looked uint64
	tree   *entryTree
}

// layerRun is the layers from from up to but not including to, which one entry
// adds to a resolution of a component.
type layerRun struct{ entry, from, to int32 }

func newProgressions(h *codestream.Header) *progressions {
	return &progressions{
		pocs:   h.ProgressionOrderChanges,
		layers: h.CodingStyle.Layers(),
		numRes: h.CodingStyle.NumResolutions(),
	}
}

// sameProgressions reports whether two headers of one codestream, the main one
// or a tile's, have the same progressions: a tile's header holds the main one's
// own list unless a tile-part header gives it another (Header.ForTile). Being
// another header is not enough to go through 9,000 progressions again. A
// quantization of its own costs a tile six bytes.
func sameProgressions(a, b *codestream.Header) bool {
	p, q := a.ProgressionOrderChanges, b.ProgressionOrderChanges
	return len(p) == len(q) && (len(p) == 0 || &p[0] == &q[0])
}

// from returns the first layers past reached that the entries from e on add to
// a resolution of a component, or false where they add none.
func (p *progressions) from(comp, res, e, reached int) (layerRun, bool) {
	if reached >= p.layers {
		return layerRun{}, false
	}
	if len(p.pocs) == 0 {
		return layerRun{to: int32(p.layers)}, true
	}
	if e = p.find(comp, res, e, reached); e < 0 {
		return layerRun{}, false
	}
	return layerRun{int32(e), int32(reached), int32(min(int(p.pocs[e].LayerEnd), p.layers))}, true
}

// sent returns how many layers of a resolution of a component the entries send
// between them.
func (p *progressions) sent(comp, res int) int {
	if len(p.pocs) == 0 {
		return p.layers
	}
	if p.tree != nil {
		return min(int(p.tree.at(comp, p.numRes)[res]), p.layers)
	}
	n := 0
	for i := range p.pocs {
		if poc := &p.pocs[i]; int(poc.LayerEnd) > n && names(poc, comp, res) {
			n = int(poc.LayerEnd)
		}
	}
	p.lookedAt(len(p.pocs))
	return min(n, p.layers)
}

// names reports whether an entry's range has a resolution of a component. A
// component end of 0 is the last component: CEpoc is one byte for fewer than
// 257 components, so the value that means that does not fit it (Table A.32).
func names(poc *codestream.ProgressionOrderChange, comp, res int) bool {
	return res >= int(poc.ResolutionStart) && res < int(poc.ResolutionEnd) &&
		comp >= int(poc.ComponentStart) && (comp < int(poc.ComponentEnd) || poc.ComponentEnd == 0)
}

// find returns the first entry from from on that names a resolution of a
// component with more than reached layers, or -1.
func (p *progressions) find(comp, res, from, reached int) int {
	if p.tree != nil {
		return p.tree.find(p.pocs, comp, res, from, reached)
	}
	for e := from; e < len(p.pocs); e++ {
		if poc := &p.pocs[e]; int(poc.LayerEnd) > reached && names(poc, comp, res) {
			p.lookedAt(e + 1 - from)
			return e
		}
	}
	p.lookedAt(len(p.pocs) - from)
	return -1
}

// treeCost is about what an entryTree takes to make, in entries looked at, for
// each entry it is of.
const treeCost = 1024

func (p *progressions) lookedAt(n int) {
	p.looked += uint64(n)
	if len(p.pocs) > entryLeaf && p.looked/treeCost > uint64(len(p.pocs)) {
		p.tree = newEntryTree(p.pocs, 0, len(p.pocs), p.numRes)
	}
}

// entryTree finds an entry without going through those before it. A header may
// have tens of thousands of entries, and a tile thousands of resolutions of
// components that only the last of them names.
//
// It is a binary tree over the entries in their order, and has for each half of
// them the most layers that any gives a resolution of a component. That changes
// from one component to the next only where a range begins or ends, so it is
// kept once for each stretch between two of those.
type entryTree struct {
	lo, hi      int      // the entries, from lo up to hi
	starts      []uint16 // the component each stretch begins at, 0 first
	most        []uint16 // of each stretch, the most layers at each resolution
	left, right *entryTree
}

// entryLeaf is how many entries are gone through one by one at the end of a
// search.
const entryLeaf = 16

func newEntryTree(pocs []codestream.ProgressionOrderChange, lo, hi, numRes int) *entryTree {
	t := &entryTree{lo: lo, hi: hi}
	starts := []uint16{0}
	if hi-lo > entryLeaf {
		mid := (lo + hi) / 2
		t.left, t.right = newEntryTree(pocs, lo, mid, numRes), newEntryTree(pocs, mid, hi, numRes)
		starts = append(append(starts, t.left.starts...), t.right.starts...)
	} else {
		for _, poc := range pocs[lo:hi] {
			starts = append(starts, poc.ComponentStart, poc.ComponentEnd)
		}
	}
	slices.Sort(starts)
	t.starts = slices.Clone(slices.Compact(starts))
	t.most = make([]uint16, len(t.starts)*numRes)
	for i, start := range t.starts {
		most := t.most[i*numRes:][:numRes]
		if t.left != nil {
			l, r := t.left.at(int(start), numRes), t.right.at(int(start), numRes)
			for res := range most {
				most[res] = max(l[res], r[res])
			}
			continue
		}
		for e := lo; e < hi; e++ {
			poc := &pocs[e]
			if !names(poc, int(start), int(poc.ResolutionStart)) {
				continue
			}
			for res := int(poc.ResolutionStart); res < min(int(poc.ResolutionEnd), numRes); res++ {
				most[res] = max(most[res], poc.LayerEnd)
			}
		}
	}
	return t
}

// at returns the most layers at each resolution of a component.
func (t *entryTree) at(comp, numRes int) []uint16 {
	i, ok := slices.BinarySearch(t.starts, uint16(min(comp, math.MaxUint16)))
	if !ok {
		i--
	}
	return t.most[i*numRes:][:numRes]
}

func (t *entryTree) find(pocs []codestream.ProgressionOrderChange, comp, res, from, reached int) int {
	if t.hi <= from || int(t.at(comp, len(t.most)/len(t.starts))[res]) <= reached {
		return -1
	}
	if t.left != nil {
		if e := t.left.find(pocs, comp, res, from, reached); e >= 0 {
			return e
		}
		return t.right.find(pocs, comp, res, from, reached)
	}
	for e := max(t.lo, from); e < t.hi; e++ {
		if poc := &pocs[e]; int(poc.LayerEnd) > reached && names(poc, comp, res) {
			return e
		}
	}
	return -1
}
