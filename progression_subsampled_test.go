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
// library writes, and the one its packet index reads, to those loops as
// ISO/IEC 15444-1 B.12.1.3 to B.12.1.5 state them.
//
// Nothing here takes an expected value from this library. The order comes from
// posTile.order, which is the standard's pseudocode written out with its own
// arithmetic (Equations B-12, B-14 and B-16), stepping one reference grid
// sample at a time as the standard does. Which packet is which comes from the
// image: see TestPositionOrdersAreWrittenOnTheSubsampledGrid.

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

// resRect returns the rectangle of resolution r of component c, in that
// resolution's own coordinates: Equation B-12 for the tile-component, then
// B-14.
func (g posTile) resRect(c, r int) (trx0, try0, trx1, try1 int) {
	tcx0, tcy0 := posCeilDiv(g.x0, g.xr[c]), posCeilDiv(g.y0, g.yr[c])
	tcx1, tcy1 := posCeilDiv(g.x1, g.xr[c]), posCeilDiv(g.y1, g.yr[c])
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

// chain returns the packets that hold the coefficients of one sample of
// component c, at the component's own coordinates (cx, cy): at each resolution,
// the precinct whose rectangle contains the sample's position there. A
// precinct is 2^PPx by 2^PPy samples of its resolution, on a grid anchored at
// zero and numbered in raster order from the tile's first (B.6).
func (g posTile) chain(c, cx, cy int) []posPacket {
	var out []posPacket
	for r := 0; r <= g.nl; r++ {
		n := uint(g.nl - r)
		trx0, try0, _, _ := g.resRect(c, r)
		wide, _ := g.precincts(c, r)
		i := (cx>>n)>>uint(g.ppx) - trx0>>uint(g.ppx)
		j := (cy>>n)>>uint(g.ppy) - try0>>uint(g.ppy)
		out = append(out, posPacket{res: r, comp: c, prec: j*wide + i})
	}
	return out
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

// tiles returns the tiles of the image in index order (B.3).
func (pc posCase) tiles() []posTile {
	tw, th := pc.tw, pc.th
	if tw == 0 {
		tw, th = pc.w, pc.h
	}
	xr, yr := pc.subsampling()
	var out []posTile
	for y := 0; y < pc.h; y += th {
		for x := 0; x < pc.w; x += tw {
			out = append(out, posTile{
				x0: x, y0: y, x1: min(x+tw, pc.w), y1: min(y+th, pc.h),
				xr: xr, yr: yr, nl: posLevels, ppx: posPrecExp, ppy: posPrecExp,
			})
		}
	}
	return out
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

// TestPositionOrdersAreWrittenOnTheSubsampledGrid checks, from the bytes of
// codestreams this library writes, that the packets of RPCL, PCRL and CPRL are
// in the sequence B.12.1.3, B.12.1.4 and B.12.1.5 prescribe when two of the
// components are subsampled and a resolution holds several precincts.
//
// A packet does not say which precinct it is, so the test finds out from the
// image. It encodes an image of zeros, and then the same image with a single
// sample of a single component set. The packets that differ between the two
// files are the ones that sample's coefficients are in: at each resolution,
// the precinct of that component that contains it (B.6), and no other. The
// position each of those packets has in the file must be the position the
// standard's loops give that precinct. One sample in the middle of every
// precinct of the highest resolution of every component covers every packet.
//
// The sample is in the middle of its precinct so that the reversible filter,
// which reaches one coefficient to either side at each level (F.3.8.1), does
// not carry it into a neighboring precinct at any of the three resolutions.
//
// The encoder used to walk these orders as if no component were subsampled:
// it placed the precincts of a chroma component twice as close together on
// the reference grid as they are. OpenJPEG decoded such a file to another
// image with no error: 3,426 of 4,608 samples different from the source for
// RPCL and 3,623 for PCRL on a 64x48 image with 4:2:0 chroma, and 6,078 of
// 24,576 for CPRL at 128x128. CPRL keeps a component's packets together, so
// it came out right until a chroma component had two rows of precincts below
// its highest resolution, which the smaller image does not.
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
		// resolution and inside a luma precinct at the two lower ones, which
		// is the other half of each of the standard's two tests.
		{name: "4:2:0, tiles off the precinct grid", w: 144, h: 48, dx: 2, dy: 2, tw: 80, th: 48},
	}
	for _, pc := range cases {
		for _, po := range []ProgressionOrder{RPCL, PCRL, CPRL} {
			t.Run(pc.name+"/"+po.String(), func(t *testing.T) {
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
				for ti, g := range tiles {
					for c := range g.xr {
						trx0, try0, trx1, try1 := g.resRect(c, g.nl)
						wide, high := g.precincts(c, g.nl)
						for j := 0; j < high; j++ {
							for i := 0; i < wide; i++ {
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
								holds := g.chain(c, cx, cy)
								sortPosPackets(changed)
								sortPosPackets(holds)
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
				// The fixture has to have reached every packet, or an order
				// wrong only among the ones it missed would pass.
				for ti := range tiles {
					for n := range want[ti] {
						if !seen[[2]int{ti, n}] {
							t.Errorf("no sample reached packet %d of tile %d (%v)", n, ti, want[ti][n])
						}
					}
				}
			})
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

// TestPacketIndexFollowsTheSubsampledGrid holds the packet index to the same
// loops on files OpenJPEG wrote: 32x48 with 4:2:0 components, three
// resolutions and 8x8 precincts, in each of the three positional orders. A
// chroma component is two precincts by three at its highest resolution and
// one by two at the next, which is enough for all three orders to differ from
// a walk that takes the components to share a grid.
//
// OpenJPEG wrote each file with PLT marker segments, which list the length of
// every packet in the order the packets are in. The test takes the marker
// segments out, which moves no packet, and indexes what is left. Without PLT
// the index finds where a packet ends by parsing its header against the
// code-blocks of the precinct it takes the packet to be, so a walk in the
// wrong order reads lengths that are not the packets'. The index has to list
// the standard's sequence of precincts, each with exactly the length OpenJPEG
// recorded for the packet in that place.
func TestPacketIndexFollowsTheSubsampledGrid(t *testing.T) {
	g := posFixtureTile
	for _, po := range []ProgressionOrder{RPCL, PCRL, CPRL} {
		t.Run(po.String(), func(t *testing.T) {
			name := "c420-" + po.String() + "-plt.j2k"
			mainHeader, parts := tpSplit(t, readOracle(t, name))
			if len(parts) != 1 {
				t.Fatalf("%s has %d tile-parts, expected 1", name, len(parts))
			}
			lengths := pltLengths(t, parts[0].header)
			want := g.order(po)
			if len(lengths) != len(want) {
				t.Fatalf("OpenJPEG's PLT lists %d packets; the tile's precincts number %d (B.6)", len(lengths), len(want))
			}
			total := 0
			for _, n := range lengths {
				total += n
			}
			if total != len(parts[0].data) {
				t.Fatalf("OpenJPEG's PLT lengths sum to %d and the tile-part holds %d bytes", total, len(parts[0].data))
			}

			// The same packets with nothing but SOT and SOD around them.
			parts[0].header = nil
			plain := tpJoin(mainHeader, parts)
			packets, err := ExtractPackets(plain)
			if err != nil {
				t.Fatalf("ExtractPackets: %v", err)
			}
			if len(packets) != len(want) {
				t.Fatalf("the index lists %d packets; the tile's precincts number %d (B.6)", len(packets), len(want))
			}
			for n, p := range packets {
				a := p.Address
				got := posPacket{res: int(a.Resolution), comp: int(a.Component), prec: int(a.Precinct)}
				if got != want[n] || len(p.Data) != lengths[n] {
					t.Fatalf("packet %d: the index has %v {resolution component precinct} in %d bytes; "+
						"%s puts %v there, and OpenJPEG's PLT says it is %d bytes",
						n, got, len(p.Data), posOrderClause(po), want[n], lengths[n])
				}
			}
		})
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

// posFixtureTile is the geometry of testdata/oracle/c420-*-plt.j2k.
var posFixtureTile = posTile{
	x0: 0, y0: 0, x1: 32, y1: 48,
	xr: []int{1, 2, 2}, yr: []int{1, 2, 2},
	nl: 2, ppx: 3, ppy: 3,
}

// TestPositionOrderFixturesAreWhatTheyClaim checks that the files the test
// above reads declare the geometry it assumes, so that it cannot pass on a
// file with one precinct per resolution, where every order is the same.
func TestPositionOrderFixturesAreWhatTheyClaim(t *testing.T) {
	g := posFixtureTile
	for _, po := range []ProgressionOrder{RPCL, PCRL, CPRL} {
		name := "c420-" + po.String() + "-plt.j2k"
		h := parseHeader(t, readOracle(t, name))
		if int(h.ImageWidth) != g.x1 || int(h.ImageHeight) != g.y1 || len(h.ComponentInfo) != len(g.xr) {
			t.Errorf("%s: %dx%d with %d components", name, h.ImageWidth, h.ImageHeight, len(h.ComponentInfo))
			continue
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
