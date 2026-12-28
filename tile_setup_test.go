package jpeg2000

import (
	"bytes"
	"math"
	"math/rand"
	"slices"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
	"github.com/mrjoshuak/go-jpeg2000/internal/tcd"
)

// The setup of a tile's components is held to the budget: what a decode counts
// against maxDecodedResolutions is what it sets up.

// setupHeader is a header of a random grid of small tiles, whose components
// are subsampled by up to 7, 4 of them or up to 40.
func setupHeader(r *rand.Rand) *codestream.Header {
	h := &codestream.Header{
		ImageWidth: uint32(20 + r.Intn(30)), ImageHeight: uint32(20 + r.Intn(30)),
		ImageXOffset: uint32(r.Intn(9)), ImageYOffset: uint32(r.Intn(9)),
		TileWidth: uint32(1 + r.Intn(9)), TileHeight: uint32(1 + r.Intn(9)),
	}
	h.TileXOffset = h.ImageXOffset - min(h.ImageXOffset, uint32(r.Intn(int(h.TileWidth))))
	h.TileYOffset = h.ImageYOffset - min(h.ImageYOffset, uint32(r.Intn(int(h.TileHeight))))
	comps := 4
	if r.Intn(2) == 0 {
		comps = 1 + r.Intn(40)
	}
	for c := 0; c < comps; c++ {
		h.ComponentInfo = append(h.ComponentInfo, codestream.ComponentInfo{
			BitDepth: 7, SubsamplingX: uint8(1 + r.Intn(7)), SubsamplingY: uint8(1 + r.Intn(7))})
	}
	h.NumComponents = uint16(comps)
	h.CodingStyle.NumDecompositions = uint8(r.Intn(5))
	h.CodingStyle.NumLayers = uint16(1 + r.Intn(3))
	h.CodingStyle.WaveletTransform = 1
	h.CodingStyle.CodeBlockWidthExp, h.CodingStyle.CodeBlockHeightExp = 2, 2
	h.CodingStyle.ProgressionOrder = uint8(r.Intn(5))
	if r.Intn(2) == 0 {
		h.CodingStyle.CodingStyle = codestream.CodingStylePrecincts
		for i := 0; i <= int(h.CodingStyle.NumDecompositions); i++ {
			h.CodingStyle.PrecinctSizes = append(h.CodingStyle.PrecinctSizes,
				codestream.PrecinctSize{WidthExp: uint8(1 + r.Intn(3)), HeightExp: uint8(1 + r.Intn(3))})
		}
	}
	for i := 0; i < 1+3*int(h.CodingStyle.NumDecompositions); i++ {
		h.Quantization.StepSizes = append(h.Quantization.StepSizes, codestream.StepSize{Exponent: 9})
	}
	h.CalculateDerivedValues()
	return h
}

func TestWhatIsCountedOfATileIsWhatIsSetUp(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	none, some, all := 0, 0, 0
	for trial := 0; trial < 60; trial++ {
		h := setupHeader(r)
		sampled := newSampledComponents(h)
		numRes := h.CodingStyle.NumResolutions()
		for tile := 0; tile < int(h.NumTilesX*h.NumTilesY); tile++ {
			x0, y0, x1, y1 := h.TileBounds(tile%int(h.NumTilesX), tile/int(h.NumTilesX))
			var want []int
			resolutions, precincts := uint64(0), uint64(0)
			for c := range h.ComponentInfo {
				for res := 0; res < numRes; res++ {
					n := precinctCount(h, x0, y0, x1, y1, c, res)
					if precincts += n; n > 0 {
						resolutions++
					}
				}
				if precinctCount(h, x0, y0, x1, y1, c, numRes-1) > 0 {
					want = append(want, c)
				}
			}
			switch len(want) {
			case 0:
				none++
			case len(h.ComponentInfo):
				all++
			default:
				some++
			}
			comps := sampled.in(x0, y0, x1, y1)
			if !slices.Equal(comps, want) || sampled.any(x0, y0, x1, y1) != (len(want) > 0) {
				t.Fatalf("trial %d, tile %d: components %v, want %v", trial, tile, comps, want)
			}
			if n, p := tileResolutions(h, comps, x0, y0, x1, y1); n != resolutions || p != precincts {
				t.Fatalf("trial %d, tile %d: %d resolutions with %d precincts counted, want %d with %d", trial, tile, n, p, resolutions, precincts)
			}
			td := tcd.NewTileDecoder(h)
			if err := td.InitTileOf(tile, comps); err != nil {
				t.Fatal(err)
			}
			for i, tc := range td.Tile().Components {
				if tc.Index != want[i] || td.Tile().Component(tc.Index) != tc || len(tc.Data) == 0 {
					t.Fatalf("trial %d, tile %d: component %d of the tile is number %d with %d samples", trial, tile, i, tc.Index, len(tc.Data))
				}
			}
			if len(td.Tile().Components) != len(want) || td.Tile().Component(len(h.ComponentInfo)) != nil {
				t.Fatalf("trial %d, tile %d: %d components set up, want %d", trial, tile, len(td.Tile().Components), len(want))
			}
		}
	}
	if none == 0 || some == 0 || all == 0 {
		t.Errorf("%d tiles with no component, %d with some, %d with all: want some of each", none, some, all)
	}
}

// TestTheWalkOfATilesComponentsIsTheWalkOfThemAll: a tile's packets are walked
// over the components it is set up for, and are those of a walk over all, in
// the same order, with progression order changes and without.
func TestTheWalkOfATilesComponentsIsTheWalkOfThemAll(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	type packet struct{ l, r, c, p int }
	changed := 0
	for trial := 0; trial < 300; trial++ {
		h := setupHeader(r)
		numRes, numComp := h.CodingStyle.NumResolutions(), len(h.ComponentInfo)
		if r.Intn(2) == 0 {
			for i := 0; i < 1+r.Intn(4); i++ {
				from := r.Intn(numComp)
				poc := codestream.ProgressionOrderChange{
					ResolutionStart: uint8(r.Intn(numRes)), ResolutionEnd: uint8(1 + r.Intn(numRes+1)),
					ComponentStart: uint16(from), LayerEnd: uint16(1 + r.Intn(3)), ProgressionOrder: uint8(r.Intn(5)),
				}
				if r.Intn(3) > 0 {
					poc.ComponentEnd = uint16(from + 1 + r.Intn(numComp))
				}
				h.ProgressionOrderChanges = append(h.ProgressionOrderChanges, poc)
			}
		}
		tile := r.Intn(int(h.NumTilesX * h.NumTilesY))
		x0, y0, x1, y1 := h.TileBounds(tile%int(h.NumTilesX), tile/int(h.NumTilesX))
		comps := newSampledComponents(h).in(x0, y0, x1, y1)
		walk := func(n int, pos *posInfo, number func(c int) int) (seen []packet) {
			err := forEachTilePacket(h, numRes, n, func(res, c int) int {
				return int(precinctCount(h, x0, y0, x1, y1, number(c), res))
			}, pos, math.MaxInt32, func(l, res, c, p int) bool {
				seen = append(seen, packet{l, res, number(c), p})
				return true
			})
			if err != nil {
				t.Fatal(err)
			}
			return seen
		}
		whole := headerPosInfo(h, x0, y0, x1, y1, numComp, numRes)
		want := walk(numComp, whole, func(c int) int { return c })
		of := newPosInfo(x0, y0, x1, y1, len(comps), numRes,
			func(c int) (int, int) { return subsampling(h, comps[c]) },
			func(res int) (int, int) { return precinctExps(h.CodingStyle, res) })
		of.comps = append([]int{}, comps...)
		got := walk(len(comps), of, func(c int) int { return comps[c] })
		if !slices.Equal(got, want) {
			t.Fatalf("trial %d: order %d, changes %+v, components %v of %d: %d packets, want %d, or another order",
				trial, h.CodingStyle.ProgressionOrder, h.ProgressionOrderChanges, comps, numComp, len(got), len(want))
		}
		if len(h.ProgressionOrderChanges) > 0 && len(comps) < numComp && len(want) > 0 {
			changed++
		}

		// The tile's packets are counted by the same components.
		td := tcd.NewTileDecoder(h)
		if err := td.InitTileOf(tile, comps); err != nil {
			t.Fatal(err)
		}
		d := &decoder{header: h}
		for i := 0; i < 2; i++ { // the second by the layers kept from the first
			n := d.packetsOf(h, td.Tile(), func(res, c int) int { return int(precinctCount(h, x0, y0, x1, y1, comps[c], res)) })
			if n != len(want) {
				t.Fatalf("trial %d: %d packets counted, want %d", trial, n, len(want))
			}
		}
	}
	if changed == 0 {
		t.Error("no walk of some components had a progression order change")
	}
}

// setupStream is a row of one-sample tiles, each with n bytes of empty packets.
// The first dense components have a sample in every tile and the others in one
// of 255.
func setupStream(tiles, comps, dense, levels, layers int, order byte, n int) []byte {
	be16 := func(b []byte, v int) []byte { return append(b, byte(v>>8), byte(v)) }
	be32 := func(b []byte, v int) []byte { return be16(be16(b, v>>16), v&0xFFFF) }
	b := be16([]byte{0xFF, 0x4F, 0xFF, 0x51}, 38+3*comps)
	b = be16(b, 0)
	for _, v := range []int{tiles + 1, 1, 1, 0, 1, 1, 1, 0} {
		b = be32(b, v)
	}
	b = be16(b, comps)
	for c := 0; c < comps; c++ {
		s := byte(255)
		if c < dense {
			s = 1
		}
		b = append(b, 7, s, s)
	}
	b = append(be16(append(b, 0xFF, 0x52, 0, 12, 0, order), layers), 0, byte(levels), 4, 4, 0, 1)
	b = append(b, 0xFF, 0x5C, 0, byte(4+3*levels), 2<<5)
	b = append(b, bytes.Repeat([]byte{9 << 3}, 1+3*levels)...)
	for t := 0; t < tiles; t++ {
		b = be16(append(b, 0xFF, 0x90, 0, 10), t)
		b = append(be32(b, 14+n), 0, 1, 0xFF, 0x93)
		b = append(b, make([]byte, n)...)
	}
	return append(b, 0xFF, 0xD9)
}

// TestTheSetupOfATilesComponentsFollowsWhatIsCounted holds a decode to
// allocating for the components counted, and for the planes it returns.
func TestTheSetupOfATilesComponentsFollowsWhatIsCounted(t *testing.T) {
	const tiles, comps = 600, 3000
	for _, dense := range []int{1, comps} {
		n := 0
		if dense == 1 {
			n = 1
		}
		cs := setupStream(tiles, comps, dense, 1, 1, 0, n)
		var err error
		grew := allocatedBy(func() { _, err = DecodeFloat(bytes.NewReader(cs)) })
		if err != nil {
			t.Fatal(err)
		}
		// 16 bytes a sample returned, or 32 under the race detector, and 2 KiB
		// a tile and a component.
		if limit := uint64(tiles*comps*40 + (tiles+comps)*2048); grew > limit {
			t.Errorf("%d bytes a tile: a %d-byte codestream had %d KiB allocated, more than the %d KiB of what it returns and is counted",
				n, len(cs), grew>>10, limit>>10)
		}
	}
}
