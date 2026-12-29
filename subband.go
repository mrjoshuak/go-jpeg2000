package jpeg2000

import (
	"slices"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// Subband geometry.
//
// A 5/3 or 9/7 split of a signal of length W produces ceil(W/2) lowpass samples
// and floor(W/2) highpass samples. Those differ whenever W is odd, and which of
// the two applies to a subband depends on its orientation: HL is highpass
// horizontally and lowpass vertically, LH is the reverse, and HH is highpass in
// both directions.
//
// Every site in this package previously used ceil for all three detail bands.
// That is correct only when the resolution's dimensions are even, which is why
// power-of-two images interoperated and a 17-pixel image did not: the encoder
// claimed a 9-wide HL band where the standard defines an 8-wide one, so the
// code-block partition, the packet headers and the coefficient placement were
// all one column too wide.
//
// The arithmetic itself lives in internal/codestream, so that the tile decoder,
// which cannot import this package, dequantizes exactly the rectangles this one
// quantized.

// Band orientation indices, matching the order subbands appear in a packet at
// resolution levels above zero.
const (
	bandHL = 0
	bandLH = 1
	bandHH = 2
)

// Tile geometry.
//
// ISO/IEC 15444-1 B.5 derives every subband coordinate from the tile
// component's absolute coordinates, not from its size:
//
//	tbx0 = ceil((tcx0 - 2^(nb-1) * xob) / 2^nb)
//
// so two tiles of identical size split differently when their origins have
// different parity at some decomposition level. A 32x32 image cut into 20x20
// tiles puts the second column of tiles at x = 20, which is odd once halved
// twice, and its detail bands are a column narrower than the size-only rule
// predicts. Encoding it with that rule mis-sizes the code-block partition,
// the packet headers and the coefficient placement all at once.

// ceilShift returns ceil(a / 2^n) for a >= 0, without forming 2^n: see
// codestream.CeilShift for why that matters on a 32-bit target.
func ceilShift(a, n int) int {
	return codestream.CeilShift(a, n)
}

// tileResCoords returns the absolute coordinates of resolution level r of a
// tile component spanning [x0, x1) x [y0, y1), per Equation B-14.
func tileResCoords(x0, y0, x1, y1, numRes, r int) (rx0, ry0, rx1, ry1 int) {
	n := numRes - 1 - r
	return ceilShift(x0, n), ceilShift(y0, n), ceilShift(x1, n), ceilShift(y1, n)
}

// tileResDims returns the dimensions of resolution level r of a tile
// component spanning [x0, x1) x [y0, y1).
func tileResDims(x0, y0, x1, y1, numRes, r int) (int, int) {
	rx0, ry0, rx1, ry1 := tileResCoords(x0, y0, x1, y1, numRes, r)
	return rx1 - rx0, ry1 - ry0
}

// subbandGeom locates one subband of one tile component: its absolute
// coordinates, which is what the code-block partition is measured in, and its
// offset within the tile component's coefficient array, which holds the
// subbands in the Mallat layout the wavelet transform leaves them in.
type subbandGeom struct {
	x0, y0, x1, y1 int // absolute band coordinates (Equation B-15)
	ox, oy         int // offset within the tile-component array
}

func (s subbandGeom) width() int  { return s.x1 - s.x0 }
func (s subbandGeom) height() int { return s.y1 - s.y0 }

// tileBandGeom returns the geometry of the subband identified by (r, band) for
// a tile component spanning [x0, x1) x [y0, y1).
//
// band is bandHL, bandLH or bandHH for r > 0 and is ignored at r = 0, where
// the only subband is LL.
func tileBandGeom(x0, y0, x1, y1, numRes, r, band int) subbandGeom {
	rx0, ry0, rx1, ry1 := tileResCoords(x0, y0, x1, y1, numRes, r)
	if r == 0 {
		return subbandGeom{x0: rx0, y0: ry0, x1: rx1, y1: ry1}
	}
	// Halving the resolution's coordinates splits them into the even ones,
	// which are the lowpass band, and the odd ones, which are the highpass
	// band. Rounding up gives the first, rounding down the second, and the
	// two rules differ exactly when a coordinate is odd — which is the case a
	// tile away from the origin runs into and a tile at the origin never does.
	lx0, lx1 := ceilShift(rx0, 1), ceilShift(rx1, 1)
	ly0, ly1 := ceilShift(ry0, 1), ceilShift(ry1, 1)
	hx0, hx1 := rx0>>1, rx1>>1
	hy0, hy1 := ry0>>1, ry1>>1
	// The array offsets are sizes, not coordinates: the lowpass quadrant
	// occupies the top-left corner of the region this level was taken from.
	lw, lh := lx1-lx0, ly1-ly0
	switch band {
	case bandHL:
		return subbandGeom{x0: hx0, y0: ly0, x1: hx1, y1: ly1, ox: lw}
	case bandLH:
		return subbandGeom{x0: lx0, y0: hy0, x1: lx1, y1: hy1, oy: lh}
	default: // bandHH
		return subbandGeom{x0: hx0, y0: hy0, x1: hx1, y1: hy1, ox: lw, oy: lh}
	}
}

// tileBand is one subband of one tile-component.
type tileBand struct {
	res  int         // resolution level it belongs to
	band int         // bandHL, bandLH or bandHH; 0 (LL) at res 0
	sb   subbandGeom // absolute coordinates and array offset
}

// tileBands returns the subbands of one tile-component in the order the
// codestream describes them: resolution, then band within the resolution.
//
// A resolution with no samples is skipped entirely. It has no precinct, so it
// carries no packet (ISO/IEC 15444-1 B.6) — which is not the same as carrying
// an empty one, and a decoder that reads a packet for it desynchronises. This
// is reachable: a one-pixel-wide column of tiles has empty resolutions at
// every level above the finest.
//
// The wide path measures each subband's magnitudes over this list. The
// code-block partition of a band is worked out where packets are laid out,
// per precinct, and not here.
func tileBands(x0, y0, x1, y1, numRes int) []tileBand {
	var out []tileBand
	for r := 0; r < numRes; r++ {
		rw, rh := tileResDims(x0, y0, x1, y1, numRes, r)
		if rw <= 0 || rh <= 0 {
			continue
		}
		numBands := 1 // LL only
		if r > 0 {
			numBands = 3 // HL, LH, HH
		}
		for b := 0; b < numBands; b++ {
			out = append(out, tileBand{res: r, band: b, sb: tileBandGeom(x0, y0, x1, y1, numRes, r, b)})
		}
	}
	return out
}

// codeBlockRange returns the index of the first code-block covering [b0, b1)
// and how many there are, for a partition of size cb.
//
// ISO/IEC 15444-1 B.7 anchors that partition at coordinate zero, not at the
// band's own origin, so a band that starts inside a code-block gets a short
// first block. Only a band starting at zero — that is, a single tile at the
// image origin — can ignore the distinction, which is why partitioning from
// the band origin read correctly to this library and split a 65-pixel image
// into the wrong code-blocks for everyone else.
func codeBlockRange(b0, b1, cb int) (first, count int) {
	if b1 <= b0 || cb <= 0 {
		return 0, 0
	}
	first = b0 / cb
	return first, codestream.CeilDiv(b1, cb) - first
}

// endWithin returns min(start+size, end): the far edge of a code-block or a
// precinct of the given size, clipped to the band or resolution that holds
// it. It does not form the sum, which passes end by up to a code-block or a
// precinct, and end may be the largest coordinate a 32-bit int holds.
func endWithin(start, size, end int) int {
	if end-start <= size {
		return end
	}
	return start + size
}

// precinctGridDims returns how many precincts wide and high one resolution of a
// tile-component is, for the partition exponents in force there (B-16).
func precinctGridDims(x0, y0, x1, y1, numRes, res, ppx, ppy int) (pw, ph int) {
	rx0, ry0, rx1, ry1 := tileResCoords(x0, y0, x1, y1, numRes, res)
	if rx1 <= rx0 || ry1 <= ry0 {
		return 0, 0
	}
	return ceilShift(rx1, ppx) - rx0>>uint(ppx), ceilShift(ry1, ppy) - ry0>>uint(ppy)
}

// precinctCount returns how many precincts one resolution of one component
// has in the tile whose corners on the reference grid are given, by the
// header alone (B.6). A grid is below 2^31 precincts each way, so the product
// fits 64 bits on every target.
func precinctCount(h *codestream.Header, tx0, ty0, tx1, ty1, comp, res int) uint64 {
	if comp < 0 || comp >= len(h.ComponentInfo) {
		return 0
	}
	ci := h.ComponentInfo[comp]
	dx, dy := int(ci.SubsamplingX), int(ci.SubsamplingY)
	ppx, ppy := precinctExps(h.CodingStyle, res)
	pw, ph := precinctGridDims(ceilDivInt(tx0, dx), ceilDivInt(ty0, dy), ceilDivInt(tx1, dx), ceilDivInt(ty1, dy),
		h.CodingStyle.NumResolutions(), res, ppx, ppy)
	return uint64(pw) * uint64(ph)
}

// sampledComponents says which components of a codestream have a sample in a
// tile. A tile is set up for those and no others, and they are what is counted
// against the budget: the decoders ask here for both.
//
// A component has a sample in a tile where there is a multiple of XRsiz in its
// columns and one of YRsiz in its rows (B-12), so the components are kept by
// their subsampling.
type sampledComponents struct {
	columns [256][]int // of each XRsiz, the YRsiz found with it, in order
	rows    [256]bool  // the YRsiz there are
	across  []int      // the XRsiz there are, each once, in order
	down    []int      // the YRsiz there are, each once
	comps   map[[2]int][]int
	room    []int // what in returned last
}

// newSampledComponents reads the subsampling of the components from SIZ, which
// no tile's header changes.
func newSampledComponents(h *codestream.Header) *sampledComponents {
	s := &sampledComponents{comps: map[[2]int][]int{}}
	for c, ci := range h.ComponentInfo {
		dx, dy := int(ci.SubsamplingX), int(ci.SubsamplingY)
		at := [2]int{dx, dy}
		if s.comps[at] == nil {
			if len(s.columns[dx]) == 0 {
				s.across = append(s.across, dx)
			}
			if !s.rows[dy] {
				s.down = append(s.down, dy)
			}
			s.columns[dx] = append(s.columns[dx], dy)
			s.rows[dy] = true
		}
		s.comps[at] = append(s.comps[at], c)
	}
	slices.Sort(s.across) // the smallest is in the most tiles, and any stops at the first
	return s
}

// each visits the components with a sample in the tile with these corners on
// the reference grid, those of one subsampling at a time, until visit returns
// false.
func (s *sampledComponents) each(tx0, ty0, tx1, ty1 int, visit func(comps []int) bool) {
	var rows [256]bool
	some := false
	for _, dy := range s.down {
		rows[dy] = ceilDivInt(ty0, dy) < ceilDivInt(ty1, dy)
		some = some || rows[dy]
	}
	if !some {
		return
	}
	for _, dx := range s.across {
		if ceilDivInt(tx0, dx) >= ceilDivInt(tx1, dx) {
			continue
		}
		for _, dy := range s.columns[dx] {
			if rows[dy] && !visit(s.comps[[2]int{dx, dy}]) {
				return
			}
		}
	}
}

// in returns the components with a sample in a tile, in order. They are good
// until the next call.
func (s *sampledComponents) in(tx0, ty0, tx1, ty1 int) []int {
	comps, sets := s.room[:0], 0
	s.each(tx0, ty0, tx1, ty1, func(of []int) bool {
		comps = append(comps, of...)
		sets++
		return true
	})
	if sets > 1 {
		slices.Sort(comps)
	}
	s.room = comps
	return comps
}

// any reports whether any component has a sample in a tile.
func (s *sampledComponents) any(tx0, ty0, tx1, ty1 int) bool {
	found := false
	s.each(tx0, ty0, tx1, ty1, func([]int) bool {
		found = true
		return false
	})
	return found
}

// tileResolutions returns how many resolutions the given components of a tile
// have that hold samples, and how many precincts those have between them, by
// the header alone (B.5, B.6). comps is what the tile is set up for: see
// sampledComponents. The first is what a reader still sets up for a tile
// before it reads a packet; the second times the layers is the tile's
// packets. The sum is held at the largest number 64 bits have if it passes
// it.
func tileResolutions(h *codestream.Header, comps []int, tx0, ty0, tx1, ty1 int) (resolutions, precincts uint64) {
	numRes := h.CodingStyle.NumResolutions()
	for _, c := range comps {
		for r := 0; r < numRes; r++ {
			n := precinctCount(h, tx0, ty0, tx1, ty1, c, r)
			if n == 0 {
				continue
			}
			resolutions++
			precincts = addSat(precincts, n)
		}
	}
	return resolutions, precincts
}
