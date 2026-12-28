package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"sort"
	"testing"
)

// The three progression orders that place position outside something else
// (RPCL, PCRL and CPRL) are defined by loops over the reference grid, and a
// component's precincts sit on that grid at a spacing that depends on the
// component's subsampling. The tests in this file hold the packet order this
// library writes, and the one its tile decoder and its packet index read, to
// those loops as ISO/IEC 15444-1 B.12.1.3 to B.12.1.5 state them.
//
// Nothing here takes an expected value from this library. The order comes from
// posTile.order, which is the standard's pseudocode written out with its own
// arithmetic (Equations B-12, B-14 and B-16), stepping one reference grid
// sample at a time as the standard does. Which packet is which comes from the
// image for the files this library writes (see checkWrittenPositionOrder), and
// from the lengths OpenJPEG recorded for the files it wrote.

// posPacket names one packet of a tile coded in a single layer.
type posPacket struct{ res, comp, prec int }

// posTile is the geometry of one tile as the standard's loops need it.
type posTile struct {
	x0, y0, x1, y1 int   // the tile on the reference grid (B.3)
	xr, yr         []int // XRsiz and YRsiz of each component (A.5.1)
	nl             int   // decomposition levels, the same for every component
	ppx, ppy       int   // precinct exponents, the same at every resolution
}

func posCeilDiv(a, b int) int { return (a + b - 1) / b }

// posTiles returns the tiles of a w by h image in index order (B.3), tw by th
// each, or the one tile of the whole image when tw is zero.
func posTiles(w, h, tw, th int, xr, yr []int, nl, pp int) []posTile {
	if tw == 0 {
		tw, th = w, h
	}
	var out []posTile
	for y := 0; y < h; y += th {
		for x := 0; x < w; x += tw {
			out = append(out, posTile{
				x0: x, y0: y, x1: min(x+tw, w), y1: min(y+th, h),
				xr: xr, yr: yr, nl: nl, ppx: pp, ppy: pp,
			})
		}
	}
	return out
}

// compRect returns the rectangle of component c of the tile, in the
// component's own coordinates (Equation B-12).
func (g posTile) compRect(c int) (tcx0, tcy0, tcx1, tcy1 int) {
	return posCeilDiv(g.x0, g.xr[c]), posCeilDiv(g.y0, g.yr[c]),
		posCeilDiv(g.x1, g.xr[c]), posCeilDiv(g.y1, g.yr[c])
}

// resRect returns the rectangle of resolution r of component c, in that
// resolution's own coordinates: Equation B-12 for the tile-component, then
// B-14.
func (g posTile) resRect(c, r int) (trx0, try0, trx1, try1 int) {
	tcx0, tcy0, tcx1, tcy1 := g.compRect(c)
	d := 1 << uint(g.nl-r)
	return posCeilDiv(tcx0, d), posCeilDiv(tcy0, d), posCeilDiv(tcx1, d), posCeilDiv(tcy1, d)
}

// precincts returns how many precincts wide and high resolution r of component
// c is (Equation B-16). Either is zero for a resolution with no samples.
func (g posTile) precincts(c, r int) (wide, high int) {
	trx0, try0, trx1, try1 := g.resRect(c, r)
	if trx1 <= trx0 || try1 <= try0 {
		return 0, 0
	}
	px, py := 1<<uint(g.ppx), 1<<uint(g.ppy)
	return posCeilDiv(trx1, px) - trx0/px, posCeilDiv(try1, py) - try0/py
}

// order returns every packet of the tile in the sequence one of the
// positional progression orders prescribes.
//
// The body of the standard's loops is the same in all three: two tests of
// whether a precinct of this resolution of this component starts at (x, y),
// and then "for the next precinct, k, if one exists" the packet. Only the
// nesting differs: resolution, y, x, component for RPCL (B.12.1.3); y, x,
// component, resolution for PCRL (B.12.1.4); component, y, x, resolution for
// CPRL (B.12.1.5).
//
// Each test has two halves. A precinct starts at x when x is a multiple of
// XRsiz(i)*2^(PPx+NL-r), its spacing on the reference grid. One also starts at
// the tile's own first column when the resolution's first column, trx0, is
// not on the precinct grid: when trx0*2^(NL-r) is not divisible by
// 2^(PPx+NL-r). The component's subsampling is in the first half and not in
// the second, which is written here as the standard has it.
func (g posTile) order(po ProgressionOrder) []posPacket {
	var out []posPacket
	next := map[[2]int]int{}
	at := func(x, y, c, r int) {
		n := uint(g.nl - r)
		trx0, try0, _, _ := g.resRect(c, r)
		ySpan, xSpan := 1<<(uint(g.ppy)+n), 1<<(uint(g.ppx)+n)
		if !(y%(g.yr[c]*ySpan) == 0 || (y == g.y0 && (try0<<n)%ySpan != 0)) {
			return
		}
		if !(x%(g.xr[c]*xSpan) == 0 || (x == g.x0 && (trx0<<n)%xSpan != 0)) {
			return
		}
		wide, high := g.precincts(c, r)
		k := next[[2]int{c, r}]
		if k >= wide*high {
			return
		}
		next[[2]int{c, r}] = k + 1
		out = append(out, posPacket{res: r, comp: c, prec: k})
	}
	numComp := len(g.xr)
	switch po {
	case RPCL:
		for r := 0; r <= g.nl; r++ {
			for y := g.y0; y < g.y1; y++ {
				for x := g.x0; x < g.x1; x++ {
					for c := 0; c < numComp; c++ {
						at(x, y, c, r)
					}
				}
			}
		}
	case PCRL:
		for y := g.y0; y < g.y1; y++ {
			for x := g.x0; x < g.x1; x++ {
				for c := 0; c < numComp; c++ {
					for r := 0; r <= g.nl; r++ {
						at(x, y, c, r)
					}
				}
			}
		}
	case CPRL:
		for c := 0; c < numComp; c++ {
			for y := g.y0; y < g.y1; y++ {
				for x := g.x0; x < g.x1; x++ {
					for r := 0; r <= g.nl; r++ {
						at(x, y, c, r)
					}
				}
			}
		}
	}
	return out
}

// posFilter53 runs the reversible 5-3 analysis filter over v in place, where
// v[k] is the sample at coordinate i0+k: the high-pass results are left at the
// odd coordinates and the low-pass at the even ones (F.4.8.1). The signal is
// extended by reflection about its first and last samples (F.4.7), and a
// signal of one sample is copied at an even coordinate and doubled at an odd
// one (F.4.6).
func posFilter53(v []int, i0 int) {
	n := len(v)
	if n == 1 {
		if i0&1 == 1 {
			v[0] *= 2
		}
		return
	}
	ext := func(k int) int {
		period := 2 * (n - 1)
		k = (k%period + period) % period
		if k >= n {
			k = period - k
		}
		return v[k]
	}
	// A reflection keeps a coordinate's parity, so the first pass reads only
	// samples it does not write, and the second only what the first wrote.
	for k := 0; k < n; k++ {
		if (i0+k)&1 == 1 {
			v[k] -= (ext(k-1) + ext(k+1)) >> 1
		}
	}
	for k := 0; k < n; k++ {
		if (i0+k)&1 == 0 {
			v[k] += (ext(k-1) + ext(k+1) + 2) >> 2
		}
	}
}

// reach returns the precincts of component c that hold a coefficient of one
// sample of it, the one at the component's own coordinates (cx, cy): the
// packets that must differ between an image of zeros and the same image with
// that sample set, and no others.
//
// It runs the standard's forward transform on the tile-component with the one
// sample set: each level filters every column and then every row (F.4.2), and
// leaves a low-pass coefficient where both coordinates are even and the three
// high-pass subbands of the resolution everywhere else. A coefficient at
// (x, y) of a resolution is in the precinct that contains (x, y), on a grid of
// 2^PPx by 2^PPy anchored at zero and numbered in raster order from the
// tile's first (B.6); the subbands' share of a precinct is the same rectangle
// halved (B.7), which is the same statement about the coefficient before the
// subbands are separated.
//
// The reversible filter is not linear, but it adds a constant to the low-pass
// band and to nothing else, so the level shift (G.1.2) moves no coefficient
// between zero and non-zero.
func (g posTile) reach(c, cx, cy int) []posPacket {
	x0, y0, x1, y1 := g.compRect(c)
	w, h := x1-x0, y1-y0
	a := make([]int, w*h)
	a[(cy-y0)*w+cx-x0] = 255

	hit := map[posPacket]bool{}
	mark := func(r, x, y int) {
		trx0, try0, _, _ := g.resRect(c, r)
		wide, _ := g.precincts(c, r)
		i := x>>uint(g.ppx) - trx0>>uint(g.ppx)
		j := y>>uint(g.ppy) - try0>>uint(g.ppy)
		hit[posPacket{res: r, comp: c, prec: j*wide + i}] = true
	}
	for r := g.nl; r > 0; r-- {
		col := make([]int, h)
		for x := 0; x < w; x++ {
			for y := 0; y < h; y++ {
				col[y] = a[y*w+x]
			}
			posFilter53(col, y0)
			for y := 0; y < h; y++ {
				a[y*w+x] = col[y]
			}
		}
		for y := 0; y < h; y++ {
			posFilter53(a[y*w:(y+1)*w], x0)
		}
		lx0, ly0, lx1, ly1 := posCeilDiv(x0, 2), posCeilDiv(y0, 2), posCeilDiv(x1, 2), posCeilDiv(y1, 2)
		ll := make([]int, (lx1-lx0)*(ly1-ly0))
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				v := a[(y-y0)*w+x-x0]
				if x&1 == 0 && y&1 == 0 {
					ll[(y/2-ly0)*(lx1-lx0)+x/2-lx0] = v
				} else if v != 0 {
					mark(r, x, y)
				}
			}
		}
		a, x0, y0, x1, y1 = ll, lx0, ly0, lx1, ly1
		w, h = x1-x0, y1-y0
	}
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if a[(y-y0)*w+x-x0] != 0 {
				mark(0, x, y)
			}
		}
	}
	out := make([]posPacket, 0, len(hit))
	for p := range hit {
		out = append(out, p)
	}
	sortPosPackets(out)
	return out
}

// TestPositionReachIsTheSamplesOwnPrecincts checks reach on the one case that
// can be stated without it: a sample well inside a precinct at every
// resolution has its coefficients in the precinct that contains it at each,
// because the reversible filter reaches one coefficient to either side per
// level (F.4.8.1). A sample at the edge of a precinct reaches the neighbor as
// well, and that is what reach is for.
func TestPositionReachIsTheSamplesOwnPrecincts(t *testing.T) {
	g := posTile{x0: 0, y0: 0, x1: 64, y1: 64, xr: []int{1}, yr: []int{1}, nl: 2, ppx: 4, ppy: 4}
	got := g.reach(0, 24, 40)
	want := []posPacket{{res: 0, comp: 0, prec: 0}, {res: 1, comp: 0, prec: 1 * 2}, {res: 2, comp: 0, prec: 2*4 + 1}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("a sample at (24,40), the middle of a 16x16 precinct, reaches %v; expected %v", got, want)
	}
	// Column 31 is the last of its precinct at the highest resolution, and an
	// odd one, so the row filter leaves a high-pass coefficient at 31 and
	// low-pass ones at 30 and 32. Column 32 is in the next precinct, and the
	// column filter has put high-pass coefficients in its odd rows. Columns 30
	// and 32 are then 15 and 16 of the next resolution: one precinct each.
	got = g.reach(0, 31, 40)
	want = []posPacket{
		{res: 0, comp: 0, prec: 0}, {res: 1, comp: 0, prec: 2}, {res: 1, comp: 0, prec: 3},
		{res: 2, comp: 0, prec: 2*4 + 1}, {res: 2, comp: 0, prec: 2*4 + 2},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("a sample at (31,40), the last column of a precinct, reaches %v; expected %v", got, want)
	}
}

// posCase is one image geometry for the tests below. Components 1 and 2 are
// subsampled by (dx, dy), as chroma is; components 0 and 3 are not.
type posCase struct {
	name   string
	w, h   int
	dx, dy int
	tw, th int // tile size, or zero for one tile
	ht     bool
}

const (
	posLevels  = 2 // three resolutions
	posPrecExp = 4 // 16x16 precincts at every resolution
)

func (pc posCase) subsampling() (xr, yr []int) {
	return []int{1, pc.dx, pc.dx, 1}, []int{1, pc.dy, pc.dy, 1}
}

func (pc posCase) tiles() []posTile {
	xr, yr := pc.subsampling()
	return posTiles(pc.w, pc.h, pc.tw, pc.th, xr, yr, posLevels, posPrecExp)
}

// encode writes the case's image in one progression order, with an SOP marker
// segment before every packet. The image is zero everywhere, except that a
// component at or above zero has one sample set: the one at the component's
// own coordinates (cx, cy).
//
// A subsampled component keeps every XRsiz-th column of every YRsiz-th row of
// the plane Encode is given, so that sample is the pixel at (cx*XRsiz,
// cy*YRsiz). No component transform runs over components on different grids,
// so the other three components are the same in both images.
func (pc posCase) encode(t *testing.T, po ProgressionOrder, comp, cx, cy int) []byte {
	t.Helper()
	xr, yr := pc.subsampling()
	img := image.NewNRGBA(image.Rect(0, 0, pc.w, pc.h))
	if comp >= 0 {
		img.Pix[img.PixOffset(cx*xr[comp], cy*yr[comp])+comp] = 255
	}
	opts := &Options{
		Format: FormatJ2K, Lossless: true, HighThroughput: pc.ht,
		NumResolutions:   posLevels + 1,
		ProgressionOrder: po,
		PrecinctSizes:    []PrecinctSize{{WidthExp: posPrecExp, HeightExp: posPrecExp}},
		EnableSOP:        true,
		ComponentSubsampling: []image.Point{
			{X: xr[0], Y: yr[0]}, {X: xr[1], Y: yr[1]}, {X: xr[2], Y: yr[2]}, {X: xr[3], Y: yr[3]},
		},
	}
	if pc.tw > 0 {
		opts.TileSize = image.Point{X: pc.tw, Y: pc.th}
	}
	var buf bytes.Buffer
	if err := Encode(&buf, img, opts); err != nil {
		t.Fatalf("Encode: %v", err)
	}
	return buf.Bytes()
}

// sopPackets cuts the data of one tile into its packets at the SOP marker
// segments (A.8.1: 0xFF91, a length of 4 and the packet's number in the tile).
// Neither a packet header nor coded code-block data can hold 0xFF followed by
// a byte above 0x8F, so the marker cannot occur inside a packet.
func sopPackets(t *testing.T, data []byte) [][]byte {
	t.Helper()
	var starts []int
	for i := 0; i+6 <= len(data); i++ {
		if data[i] != 0xFF || data[i+1] != 0x91 || data[i+2] != 0 || data[i+3] != 4 {
			continue
		}
		if n := int(binary.BigEndian.Uint16(data[i+4:])); n != len(starts)&0xFFFF {
			t.Fatalf("SOP at byte %d numbers its packet %d, and it is packet %d of the tile", i, n, len(starts))
		}
		starts = append(starts, i)
		i += 5
	}
	if len(starts) == 0 || starts[0] != 0 {
		t.Fatalf("the tile's data does not begin with an SOP marker segment")
	}
	packets := make([][]byte, len(starts))
	for n, s := range starts {
		end := len(data)
		if n+1 < len(starts) {
			end = starts[n+1]
		}
		packets[n] = data[s+6 : end]
	}
	return packets
}

// tilePackets returns the packets of every tile of a codestream written with
// SOP marker segments and one tile-part per tile.
func tilePackets(t *testing.T, cs []byte) [][][]byte {
	t.Helper()
	_, parts := tpSplit(t, cs)
	out := make([][][]byte, len(parts))
	for i, p := range parts {
		if p.tile != i || p.count != 1 {
			t.Fatalf("tile-part %d is part %d of %d of tile %d; expected one tile-part per tile, in order",
				i, p.index, p.count, p.tile)
		}
		out[i] = sopPackets(t, p.data)
	}
	return out
}

func posOrderClause(po ProgressionOrder) string {
	switch po {
	case RPCL:
		return "B.12.1.3"
	case PCRL:
		return "B.12.1.4"
	}
	return "B.12.1.5"
}

// checkWrittenPositionOrder checks, from the bytes of codestreams this library
// writes, that the packets of one positional order are in the sequence the
// standard prescribes for one geometry.
//
// A packet does not say which precinct it is, so the test finds out from the
// image. It encodes an image of zeros, and then the same image with a single
// sample of a single component set. The packets that differ between the two
// files are the ones that hold a coefficient of that sample, which
// posTile.reach works out with the standard's transform: at each resolution
// the precinct of that component that contains the sample, and a neighbor
// where the sample is close enough to its edge for the filter to carry it
// across. The position each of those packets has in the file must be the
// position the standard's loops give that precinct. One sample in the middle
// of every precinct of the highest resolution of every component covers every
// packet, and the test fails if it does not.
func checkWrittenPositionOrder(t *testing.T, pc posCase, po ProgressionOrder) {
	t.Helper()
	tiles := pc.tiles()
	base := tilePackets(t, pc.encode(t, po, -1, 0, 0))
	if len(base) != len(tiles) {
		t.Fatalf("the codestream has %d tiles, the image has %d", len(base), len(tiles))
	}
	want := make([][]posPacket, len(tiles))
	for ti, g := range tiles {
		want[ti] = g.order(po)
		if len(base[ti]) != len(want[ti]) {
			t.Fatalf("tile %d holds %d packets; its precincts number %d (B.6)",
				ti, len(base[ti]), len(want[ti]))
		}
	}

	seen := map[[2]int]bool{} // (tile, position in the tile) reached by some sample
	tried := 0
	for ti, g := range tiles {
		for c := range g.xr {
			trx0, try0, trx1, try1 := g.resRect(c, g.nl)
			wide, high := g.precincts(c, g.nl)
			for j := 0; j < high; j++ {
				for i := 0; i < wide; i++ {
					// Under the race detector, one precinct in seven.
					if tried++; underRaceDetector && tried%7 != 1 {
						continue
					}
					// The middle of precinct (i, j), clipped to the tile.
					px0 := max(trx0, (trx0>>posPrecExp+i)<<posPrecExp)
					px1 := min(trx1, (trx0>>posPrecExp+i+1)<<posPrecExp)
					py0 := max(try0, (try0>>posPrecExp+j)<<posPrecExp)
					py1 := min(try1, (try0>>posPrecExp+j+1)<<posPrecExp)
					cx, cy := (px0+px1)/2, (py0+py1)/2

					got := tilePackets(t, pc.encode(t, po, c, cx, cy))
					var changed []posPacket
					for tj := range tiles {
						if len(got[tj]) != len(base[tj]) {
							t.Fatalf("tile %d holds %d packets with one sample set and %d without",
								tj, len(got[tj]), len(base[tj]))
						}
						for n := range got[tj] {
							if bytes.Equal(got[tj][n], base[tj][n]) {
								continue
							}
							if tj != ti {
								t.Fatalf("a sample of tile %d changed packet %d of tile %d", ti, n, tj)
							}
							changed = append(changed, want[tj][n])
							seen[[2]int{tj, n}] = true
						}
					}
					holds := g.reach(c, cx, cy)
					sortPosPackets(changed)
					if fmt.Sprint(changed) != fmt.Sprint(holds) {
						t.Fatalf("tile %d, component %d, sample (%d,%d): its coefficients are in the precincts "+
							"%v {resolution component precinct}, and the packets that changed are at the "+
							"positions %s gives to %v",
							ti, c, cx, cy, holds, posOrderClause(po), changed)
					}
				}
			}
		}
	}
	// The fixture has to have reached every packet, or an order wrong only
	// among the ones it missed would pass.
	if underRaceDetector {
		return
	}
	for ti := range tiles {
		for n := range want[ti] {
			if !seen[[2]int{ti, n}] {
				t.Errorf("no sample reached packet %d of tile %d (%v)", n, ti, want[ti][n])
			}
		}
	}
}

// TestPositionOrdersAreWrittenOnTheSubsampledGrid checks that the packets of
// RPCL, PCRL and CPRL are written in the sequence B.12.1.3, B.12.1.4 and
// B.12.1.5 prescribe when two of the components are subsampled and a
// resolution holds several precincts.
//
// The encoder used to walk these orders as if no component were subsampled:
// it placed the precincts of a chroma component twice as close together on
// the reference grid as they are. OpenJPEG decoded such a file to another
// image with no error: 3,426 of 4,608 samples different from the source for
// RPCL and 3,623 for PCRL on a 64x48 image with 4:2:0 chroma, and 6,078 of
// 24,576 for CPRL at 128x128. CPRL keeps a component's packets together, so
// it came out right until a chroma component had two rows of precincts below
// its highest resolution, which the 64x48 image with 4:2:0 chroma does not.
func TestPositionOrdersAreWrittenOnTheSubsampledGrid(t *testing.T) {
	cases := []posCase{
		{name: "4:2:0", w: 64, h: 48, dx: 2, dy: 2},
		{name: "4:2:2", w: 64, h: 48, dx: 2, dy: 1},
		// Chroma with two rows of precincts below its highest resolution.
		// With one, the defect wrote CPRL in the right sequence by
		// coincidence, as it did for the 4:2:0 image above.
		{name: "4:2:0, tall", w: 64, h: 96, dx: 2, dy: 2},
		{name: "4:2:0, HT block coder", w: 64, h: 48, dx: 2, dy: 2, ht: true},
		// The second tile starts at x = 80: inside a chroma precinct at every
		// resolution and inside a luma precinct at the two lower ones, so a
		// precinct of each starts at the tile's own corner.
		{name: "4:2:0, tiles off the precinct grid", w: 144, h: 48, dx: 2, dy: 2, tw: 80, th: 48},
	}
	for _, pc := range cases {
		for _, po := range []ProgressionOrder{RPCL, PCRL, CPRL} {
			t.Run(pc.name+"/"+po.String(), func(t *testing.T) { checkWrittenPositionOrder(t, pc, po) })
		}
	}
}

// TestPositionOrdersAreWrittenWhereATileComponentBeginsOnAPrecinct is the same
// check where the second column and the second row of tiles begin at 62 on
// the reference grid.
//
// A 4:2:0 chroma component of such a tile begins at ceil(62/4) = 16 at its
// middle resolution, which is on the 16x16 precinct grid, so by the second
// half of the standard's test no precinct starts at the tile's corner: the
// first one starts at 64, the next multiple of the precincts' spacing on the
// reference grid. The walk used to put the component's subsampling into that
// second half as well, found 16*2 not divisible by 2*32, and took the same
// precinct to start at 62 and again at 64. Such a tile was then written with
// more packets than it has precincts, 48 for 46 in the first case here.
// OpenJPEG refused most such files and decoded the rest wrong: 45,531 of the
// 65,536 samples of an RPCL file in 62x62 tiles of a 128x128 image with 8x8
// precincts.
//
// Under the race detector it is one order of each case, another at each. Encode
// shares its blocks among goroutines in the same way for each; what that build
// still holds is that they share nothing unguarded, and that pooled buffers
// overwritten at their return move no packet. Every order of every case is
// written without it.
func TestPositionOrdersAreWrittenWhereATileComponentBeginsOnAPrecinct(t *testing.T) {
	cases := []posCase{
		{name: "4:2:0", w: 94, h: 94, dx: 2, dy: 2, tw: 62, th: 62},
		{name: "4:2:2", w: 94, h: 94, dx: 2, dy: 1, tw: 62, th: 62},
		{name: "4:2:0, HT block coder", w: 94, h: 94, dx: 2, dy: 2, tw: 62, th: 62, ht: true},
	}
	for i, pc := range cases {
		for j, po := range []ProgressionOrder{RPCL, PCRL, CPRL} {
			if underRaceDetector && i != j {
				continue
			}
			t.Run(pc.name+"/"+po.String(), func(t *testing.T) { checkWrittenPositionOrder(t, pc, po) })
		}
	}
}

func sortPosPackets(p []posPacket) {
	sort.Slice(p, func(a, b int) bool {
		if p[a].res != p[b].res {
			return p[a].res < p[b].res
		}
		if p[a].comp != p[b].comp {
			return p[a].comp < p[b].comp
		}
		return p[a].prec < p[b].prec
	})
}

// posFixture is one set of files OpenJPEG wrote, one for each positional
// order: testdata/oracle/<stem>-<order>-plt.j2k. Each is three components with
// 4:2:0 chroma, three resolutions and 8x8 precincts, losslessly coded, with
// PLT marker segments. testdata/README has the commands.
//
// label names the set's subtests. No label is part of another: go test -run
// matches each element of a subtest's path as an unanchored pattern, so
// "c420/RPCL" would run "c420-tiles30/RPCL" as well.
type posFixture struct {
	label  string
	stem   string
	w, h   int
	tw, th int // tile size, or zero for one tile
}

var posFixtures = []posFixture{
	// A chroma component is two precincts by three at its highest resolution
	// and one by two at the next, which is enough for all three orders to
	// differ from a walk that takes the components to share a grid.
	{label: "untiled", stem: "c420", w: 32, h: 48},
	// The second column and row of tiles begin at 30, where a chroma
	// component's middle resolution begins at ceil(30/4) = 8: on the precinct
	// grid, with the tile's corner short of the precinct's place on the
	// reference grid. See
	// TestPositionOrdersAreWrittenWhereATileComponentBeginsOnAPrecinct.
	{label: "tiles30", stem: "c420-tiles30", w: 60, h: 60, tw: 30, th: 30},
}

func (pf posFixture) name(po ProgressionOrder) string {
	return pf.stem + "-" + po.String() + "-plt.j2k"
}

func (pf posFixture) tiles() []posTile {
	return posTiles(pf.w, pf.h, pf.tw, pf.th, []int{1, 2, 2}, []int{1, 2, 2}, 2, 3)
}

// plane returns the sample of component c at the component's own (x, y) in
// the planes the fixtures were coded from: the expressions of the command in
// testdata/README.
func (posFixture) plane(c, x, y int) int {
	switch c {
	case 0:
		return (x*7 + y*13 + (x*y)%11*17) % 256
	case 1:
		return (x*5 + y*3 + (x^y)*29) % 256
	}
	return (x*11 + y*23 + (x*x+y)%7*31) % 256
}

// TestPositionOrdersDecodeOverSubsampledComponents decodes files OpenJPEG
// wrote in each of the three positional orders over 4:2:0 components, and
// compares every sample with the planes OpenJPEG was given. The files are
// lossless, and OpenJPEG returns those planes from each of them
// (testdata/README), so anything else is this decoder's.
func TestPositionOrdersDecodeOverSubsampledComponents(t *testing.T) {
	for _, pf := range posFixtures {
		for _, po := range []ProgressionOrder{RPCL, PCRL, CPRL} {
			t.Run(pf.label+"/"+po.String(), func(t *testing.T) {
				got := planes(t, readOracle(t, pf.name(po)))
				if got.Width != pf.w || got.Height != pf.h || len(got.Components) != 3 {
					t.Fatalf("decoded as %dx%d with %d components", got.Width, got.Height, len(got.Components))
				}
				for c := 0; c < 3; c++ {
					sub := 1
					if c > 0 {
						// A chroma sample covers two columns of two rows of
						// the reference grid (A.5.1).
						sub = 2
					}
					differ := 0
					for y := 0; y < pf.h; y++ {
						for x := 0; x < pf.w; x++ {
							if got.Components[c][y*pf.w+x] != float32(pf.plane(c, x/sub, y/sub)) {
								differ++
							}
						}
					}
					if differ != 0 {
						t.Errorf("component %d: %d of %d samples differ from the plane the file was losslessly coded from",
							c, differ, pf.w*pf.h)
					}
				}
			})
		}
	}
}

// TestPacketIndexFollowsTheSubsampledGrid holds the packet index to the
// standard's loops on the same files.
//
// OpenJPEG wrote each file with PLT marker segments, which list the length of
// every packet in the order the packets are in. The test takes the marker
// segments out, which moves no packet, and indexes what is left. Without PLT
// the index finds where a packet ends by parsing its header against the
// code-blocks of the precinct it takes the packet to be, so a walk in the
// wrong order reads lengths that are not the packets'. The index has to list
// the standard's sequence of precincts for every tile, each with exactly the
// length OpenJPEG recorded for the packet in that place.
func TestPacketIndexFollowsTheSubsampledGrid(t *testing.T) {
	for _, pf := range posFixtures {
		for _, po := range []ProgressionOrder{RPCL, PCRL, CPRL} {
			t.Run(pf.label+"/"+po.String(), func(t *testing.T) {
				tiles := pf.tiles()
				mainHeader, parts := tpSplit(t, readOracle(t, pf.name(po)))
				if len(parts) != len(tiles) {
					t.Fatalf("%s has %d tile-parts, expected one for each of %d tiles", pf.name(po), len(parts), len(tiles))
				}
				var want []posPacket // every tile's packets, in the file's order
				var wantTile, lengths []int
				for i := range parts {
					if parts[i].tile != i {
						t.Fatalf("tile-part %d is of tile %d; expected the tiles in order", i, parts[i].tile)
					}
					plt := pltLengths(t, parts[i].header)
					order := tiles[i].order(po)
					if len(plt) != len(order) {
						t.Fatalf("tile %d: OpenJPEG's PLT lists %d packets; the tile's precincts number %d (B.6)",
							i, len(plt), len(order))
					}
					total := 0
					for _, n := range plt {
						total += n
					}
					if total != len(parts[i].data) {
						t.Fatalf("tile %d: OpenJPEG's PLT lengths sum to %d and the tile-part holds %d bytes",
							i, total, len(parts[i].data))
					}
					want = append(want, order...)
					lengths = append(lengths, plt...)
					for range order {
						wantTile = append(wantTile, i)
					}
					// The same packets with nothing but SOT and SOD around them.
					parts[i].header = nil
				}

				packets, err := ExtractPackets(tpJoin(mainHeader, parts))
				if err != nil {
					t.Fatalf("ExtractPackets: %v", err)
				}
				if len(packets) != len(want) {
					t.Fatalf("the index lists %d packets; the tiles' precincts number %d (B.6)", len(packets), len(want))
				}
				for n, p := range packets {
					a := p.Address
					got := posPacket{res: int(a.Resolution), comp: int(a.Component), prec: int(a.Precinct)}
					if int(a.Tile) != wantTile[n] || got != want[n] || len(p.Data) != lengths[n] {
						t.Fatalf("packet %d: the index has %v {resolution component precinct} of tile %d in %d bytes; "+
							"%s puts %v of tile %d there, and OpenJPEG's PLT says it is %d bytes",
							n, got, a.Tile, len(p.Data), posOrderClause(po), want[n], wantTile[n], lengths[n])
					}
				}
			})
		}
	}
}

// pltLengths reads the packet lengths out of the PLT marker segments of one
// tile-part header (A.7.3): after Zplt, each length is a run of bytes of
// seven bits, the last of which has its high bit clear.
func pltLengths(t *testing.T, header []byte) []int {
	t.Helper()
	var out []int
	for p := 0; p+4 <= len(header); {
		marker := binary.BigEndian.Uint16(header[p:])
		n := int(binary.BigEndian.Uint16(header[p+2:]))
		if marker == 0xFF58 {
			v := 0
			for _, b := range header[p+5 : p+2+n] {
				v = v<<7 | int(b&0x7F)
				if b&0x80 == 0 {
					out = append(out, v)
					v = 0
				}
			}
		}
		p += 2 + n
	}
	if len(out) == 0 {
		t.Fatal("the tile-part header holds no PLT marker segment")
	}
	return out
}

// TestPositionOrderFixturesAreWhatTheyClaim checks that the files the tests
// above read declare the geometry they assume, so that neither can pass on a
// file with one precinct per resolution, where every order is the same, or on
// one whose tiles begin somewhere else.
func TestPositionOrderFixturesAreWhatTheyClaim(t *testing.T) {
	for _, pf := range posFixtures {
		g := pf.tiles()[0]
		for _, po := range []ProgressionOrder{RPCL, PCRL, CPRL} {
			name := pf.name(po)
			h := parseHeader(t, readOracle(t, name))
			if int(h.ImageWidth) != pf.w || int(h.ImageHeight) != pf.h || len(h.ComponentInfo) != len(g.xr) {
				t.Errorf("%s: %dx%d with %d components", name, h.ImageWidth, h.ImageHeight, len(h.ComponentInfo))
				continue
			}
			if int(h.TileWidth) != g.x1 || int(h.TileHeight) != g.y1 {
				t.Errorf("%s: %dx%d tiles, expected %dx%d", name, h.TileWidth, h.TileHeight, g.x1, g.y1)
			}
			for c := range g.xr {
				ci := h.ComponentInfo[c]
				if int(ci.SubsamplingX) != g.xr[c] || int(ci.SubsamplingY) != g.yr[c] {
					t.Errorf("%s: component %d is subsampled %dx%d, expected %dx%d", name, c,
						ci.SubsamplingX, ci.SubsamplingY, g.xr[c], g.yr[c])
				}
			}
			if ProgressionOrder(h.CodingStyle.ProgressionOrder) != po || int(h.CodingStyle.NumDecompositions) != g.nl ||
				h.CodingStyle.Layers() != 1 {
				t.Errorf("%s: progression %d, %d decomposition levels, %d layers", name,
					h.CodingStyle.ProgressionOrder, h.CodingStyle.NumDecompositions, h.CodingStyle.Layers())
			}
			for r := 0; r <= g.nl; r++ {
				if px, py := precinctExps(h.CodingStyle, r); px != g.ppx || py != g.ppy {
					t.Errorf("%s: resolution %d has precinct exponents %d,%d", name, r, px, py)
				}
			}
		}
	}
}
