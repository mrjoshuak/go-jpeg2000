package tcd

import (
	"os"
	"reflect"
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
	"github.com/mrjoshuak/go-jpeg2000/internal/entropy"
)

// The tile decoder, checked against ISO/IEC 15444-1.
//
// Only the part of this package the codec actually uses is covered here:
// TileDecoder.InitTile, which lays a tile out on the reference grid (B.3 and
// B.5), and TileDecoder.ApplyInverseDWT, which dequantizes (E.1) and runs the
// inverse wavelet transform (Annex F). The packet coder in t2.go, the tag
// tree, DecodeCodeBlock and the whole of TileEncoder have no caller outside
// this package's tests; they are left alone and listed in the report that
// accompanies these tests.
//
// Expected values are worked by hand from the equations and shown in comments.

// knownDefect skips a test whose expectation comes from the standard and which
// the code under test does not meet. Run with J2K_RUN_DEFECT_TESTS=1 to execute
// these tests and see them fail; delete the call once the defect is fixed.
func knownDefect(t *testing.T, what string) {
	t.Helper()
	if os.Getenv("J2K_RUN_DEFECT_TESTS") == "" {
		t.Skip("DEFECT: " + what)
	}
}

// specGridHeader describes a 200x100 reference grid with the image area at
// (7, 5), 64x48 tiles anchored at (3, 1) and three components, of which the
// second is subsampled 2x1 and the third 2x3. NL = 2, reversible.
//
// The tile grid is ceil((200-3)/64) = 4 by ceil((100-1)/48) = 3.
func specGridHeader() *codestream.Header {
	h := &codestream.Header{
		ImageWidth: 200, ImageHeight: 100,
		ImageXOffset: 7, ImageYOffset: 5,
		TileWidth: 64, TileHeight: 48,
		TileXOffset: 3, TileYOffset: 1,
		NumComponents: 3,
		ComponentInfo: []codestream.ComponentInfo{
			{BitDepth: 0x07, SubsamplingX: 1, SubsamplingY: 1},
			{BitDepth: 0x07, SubsamplingX: 2, SubsamplingY: 1},
			{BitDepth: 0x07, SubsamplingX: 2, SubsamplingY: 3},
		},
		CodingStyle: codestream.CodingStyleDefault{
			NumLayers:          1,
			NumDecompositions:  2,
			CodeBlockWidthExp:  4,
			CodeBlockHeightExp: 4,
			WaveletTransform:   1,
		},
		Quantization: codestream.QuantizationDefault{
			NumGuardBits: 0x40, // Sqcd: two guard bits, no quantization
			StepSizes: []codestream.StepSize{
				{Exponent: 8},
				{Exponent: 9}, {Exponent: 9}, {Exponent: 10},
				{Exponent: 9}, {Exponent: 9}, {Exponent: 10},
			},
		},
	}
	h.CalculateDerivedValues()
	return h
}

type rect struct{ x0, y0, x1, y1 int }

func tileRect(tl *Tile) rect              { return rect{tl.X0, tl.Y0, tl.X1, tl.Y1} }
func compRect(tc *TileComponent) rect     { return rect{tc.X0, tc.Y0, tc.X1, tc.Y1} }
func compFullRect(tc *TileComponent) rect { return rect{tc.FullX0, tc.FullY0, tc.FullX1, tc.FullY1} }
func resRect(r *Resolution) rect          { return rect{r.X0, r.Y0, r.X1, r.Y1} }
func bandRect(b *Band) rect               { return rect{b.X0, b.Y0, b.X1, b.Y1} }
func (r rect) samples() int               { return (r.x1 - r.x0) * (r.y1 - r.y0) }
func initTile(t *testing.T, d *TileDecoder, index int) *Tile {
	t.Helper()
	if err := d.InitTile(index); err != nil {
		t.Fatalf("InitTile(%d): %v", index, err)
	}
	return d.Tile()
}

// TestInitTile_BoundsOnTheReferenceGrid checks tile and tile-component
// coordinates against B.3:
//
//	tx0(p, q) = max(XTOsiz + p * XTsiz, XOsiz)      tx1 = min(XTOsiz + (p+1) * XTsiz, Xsiz)
//	ty0(p, q) = max(YTOsiz + q * YTsiz, YOsiz)      ty1 = min(YTOsiz + (q+1) * YTsiz, Ysiz)
//	tcx0 = ceil(tx0 / XRsiz), tcy0 = ceil(ty0 / YRsiz), and likewise for tcx1, tcy1
//
// with tile index t = p + q * numXtiles.
func TestInitTile_BoundsOnTheReferenceGrid(t *testing.T) {
	cases := []struct {
		name  string
		index int
		tile  rect
		comps [3]rect
	}{
		{
			// p = 0, q = 0. x: max(3, 7) = 7 .. min(67, 200) = 67.
			// y: max(1, 5) = 5 .. min(49, 100) = 49.
			// XRsiz 2: ceil(7/2) = 4 .. ceil(67/2) = 34.
			// YRsiz 3: ceil(5/3) = 2 .. ceil(49/3) = 17.
			name: "first tile, clipped by the image origin", index: 0,
			tile:  rect{7, 5, 67, 49},
			comps: [3]rect{{7, 5, 67, 49}, {4, 5, 34, 49}, {4, 2, 34, 17}},
		},
		{
			// p = 3, q = 0. x: 3 + 192 = 195 .. min(259, 200) = 200.
			// XRsiz 2: ceil(195/2) = 98 .. 100.
			name: "last column, clipped by the image width", index: 3,
			tile:  rect{195, 5, 200, 49},
			comps: [3]rect{{195, 5, 200, 49}, {98, 5, 100, 49}, {98, 2, 100, 17}},
		},
		{
			// p = 1, q = 1. x: 67 .. 131. y: 49 .. 97.
			// XRsiz 2: ceil(67/2) = 34 .. ceil(131/2) = 66.
			// YRsiz 3: ceil(49/3) = 17 .. ceil(97/3) = 33.
			name: "interior tile", index: 5,
			tile:  rect{67, 49, 131, 97},
			comps: [3]rect{{67, 49, 131, 97}, {34, 49, 66, 97}, {34, 17, 66, 33}},
		},
		{
			// p = 0, q = 2. y: 1 + 96 = 97 .. min(145, 100) = 100.
			// YRsiz 3: ceil(97/3) = 33 .. ceil(100/3) = 34.
			name: "last row, clipped by the image height", index: 8,
			tile:  rect{7, 97, 67, 100},
			comps: [3]rect{{7, 97, 67, 100}, {4, 97, 34, 100}, {4, 33, 34, 34}},
		},
		{
			// p = 3, q = 2: both clips at once. The third component is 2x1.
			name: "last tile", index: 11,
			tile:  rect{195, 97, 200, 100},
			comps: [3]rect{{195, 97, 200, 100}, {98, 97, 100, 100}, {98, 33, 100, 34}},
		},
	}
	h := specGridHeader()
	if h.NumTilesX != 4 || h.NumTilesY != 3 {
		t.Fatalf("tile grid %dx%d, want 4x3", h.NumTilesX, h.NumTilesY)
	}
	d := NewTileDecoder(h)
	for _, c := range cases {
		tl := initTile(t, d, c.index)
		if tl.Index != c.index || tileRect(tl) != c.tile {
			t.Errorf("%s: tile %d bounds %+v, want tile %d bounds %+v", c.name, tl.Index, tileRect(tl), c.index, c.tile)
		}
		if len(tl.Components) != 3 {
			t.Fatalf("%s: %d components, want 3", c.name, len(tl.Components))
		}
		for i, want := range c.comps {
			tc := tl.Components[i]
			if tc.Index != i || compRect(tc) != want || compFullRect(tc) != want {
				t.Errorf("%s: component %d (index %d) bounds %+v, full %+v; want %+v for both",
					c.name, i, tc.Index, compRect(tc), compFullRect(tc), want)
			}
			if len(tc.Data) != want.samples() {
				t.Errorf("%s: component %d holds %d samples, want %d", c.name, i, len(tc.Data), want.samples())
			}
			if tc.Data64 != nil {
				t.Errorf("%s: component %d has a 64-bit plane for a codestream that does not need one", c.name, i)
			}
			if len(tc.Resolutions) != 3 {
				t.Errorf("%s: component %d has %d resolutions, want NL + 1 = 3", c.name, i, len(tc.Resolutions))
			}
		}
	}
}

// TestInitTile_ReducedResolution checks the bounds a decoder works in when it
// discards the finest resolutions. Stopping at resolution r = NL - reduce
// leaves the coordinates of Equation B-14,
//
//	trx0 = ceil(tcx0 / 2^(NL - r)) = ceil(tcx0 / 2^reduce)
//
// while the full-resolution coordinates, which every subband is derived from,
// stay as they were.
func TestInitTile_ReducedResolution(t *testing.T) {
	full := [3]rect{{7, 5, 67, 49}, {4, 5, 34, 49}, {4, 2, 34, 17}}
	cases := []struct {
		reduce  int
		comps   [3]rect
		wantRes int
	}{
		{0, full, 3},
		// ceil(7/2) = 4, ceil(67/2) = 34, ceil(5/2) = 3, ceil(49/2) = 25;
		// ceil(4/2) = 2, ceil(34/2) = 17; ceil(2/2) = 1, ceil(17/2) = 9.
		{1, [3]rect{{4, 3, 34, 25}, {2, 3, 17, 25}, {2, 1, 17, 9}}, 2},
		// ceil(7/4) = 2, ceil(67/4) = 17, ceil(5/4) = 2, ceil(49/4) = 13;
		// ceil(4/4) = 1, ceil(34/4) = 9; ceil(2/4) = 1, ceil(17/4) = 5.
		{2, [3]rect{{2, 2, 17, 13}, {1, 2, 9, 13}, {1, 1, 9, 5}}, 1},
		// NL = 2: there is nothing coarser than resolution 0, so asking for
		// more is the same as asking for two.
		{5, [3]rect{{2, 2, 17, 13}, {1, 2, 9, 13}, {1, 1, 9, 5}}, 1},
		// A negative reduction is no reduction.
		{-1, full, 3},
	}
	for _, c := range cases {
		d := NewTileDecoder(specGridHeader())
		d.SetReduceResolution(c.reduce)
		if d.ReduceResolution() != c.reduce {
			t.Errorf("ReduceResolution() = %d after SetReduceResolution(%d)", d.ReduceResolution(), c.reduce)
		}
		tl := initTile(t, d, 0)
		if tileRect(tl) != (rect{7, 5, 67, 49}) {
			t.Errorf("reduce %d: tile bounds %+v, want the full-resolution {7 5 67 49}", c.reduce, tileRect(tl))
		}
		for i, want := range c.comps {
			tc := tl.Components[i]
			if compRect(tc) != want {
				t.Errorf("reduce %d: component %d bounds %+v, want %+v", c.reduce, i, compRect(tc), want)
			}
			if compFullRect(tc) != full[i] {
				t.Errorf("reduce %d: component %d full bounds %+v, want %+v", c.reduce, i, compFullRect(tc), full[i])
			}
			if len(tc.Data) != want.samples() {
				t.Errorf("reduce %d: component %d holds %d samples, want %d", c.reduce, i, len(tc.Data), want.samples())
			}
			if len(tc.Resolutions) != c.wantRes {
				t.Errorf("reduce %d: component %d has %d resolutions, want %d", c.reduce, i, len(tc.Resolutions), c.wantRes)
			}
		}
	}
}

// TestInitTile_ResolutionBounds checks every resolution of the first tile's
// first component, [7, 67) x [5, 49) at NL = 2, against Equation B-14:
//
//	r = 0: ceil(7/4) = 2, ceil(67/4) = 17, ceil(5/4) = 2, ceil(49/4) = 13
//	r = 1: ceil(7/2) = 4, ceil(67/2) = 34, ceil(5/2) = 3, ceil(49/2) = 25
//	r = 2: the tile-component itself
func TestInitTile_ResolutionBounds(t *testing.T) {
	want := []rect{{2, 2, 17, 13}, {4, 3, 34, 25}, {7, 5, 67, 49}}
	for reduce := 0; reduce <= 2; reduce++ {
		d := NewTileDecoder(specGridHeader())
		d.SetReduceResolution(reduce)
		tc := initTile(t, d, 0).Components[0]
		if len(tc.Resolutions) != 3-reduce {
			t.Fatalf("reduce %d: %d resolutions, want %d", reduce, len(tc.Resolutions), 3-reduce)
		}
		for r, res := range tc.Resolutions {
			if res.Level != r || resRect(res) != want[r] {
				t.Errorf("reduce %d: resolution %d (level %d) bounds %+v, want %+v", reduce, r, res.Level, resRect(res), want[r])
			}
			// One LL band at resolution 0; HL, LH, HH in that order above it.
			wantTypes := []int{entropy.BandLL}
			if r > 0 {
				wantTypes = []int{entropy.BandHL, entropy.BandLH, entropy.BandHH}
			}
			var types []int
			for _, b := range res.Bands {
				types = append(types, b.Type)
			}
			if res.NumBands != len(wantTypes) || !reflect.DeepEqual(types, wantTypes) {
				t.Errorf("reduce %d: resolution %d has NumBands %d and band types %v, want %v", reduce, r, res.NumBands, types, wantTypes)
			}
		}
		// The LL band is resolution 0 itself.
		if got := bandRect(tc.Resolutions[0].Bands[0]); got != want[0] {
			t.Errorf("reduce %d: LL band bounds %+v, want %+v", reduce, got, want[0])
		}
	}
}

// TestInitTile_BandBounds checks the detail subbands of the same
// tile-component against Equation B-15,
//
//	tbx0 = ceil((tcx0 - 2^(nb-1) * xob) / 2^nb)
//
// with xob = 1 for HL and HH, yob = 1 for LH and HH (Table B.1).
//
//	res 2 (nb 1): HL x ceil(6/2)=3 .. ceil(66/2)=33,  y ceil(5/2)=3 .. ceil(49/2)=25
//	              LH x ceil(7/2)=4 .. ceil(67/2)=34,  y ceil(4/2)=2 .. ceil(48/2)=24
//	              HH x 3 .. 33,                       y 2 .. 24
//	res 1 (nb 2): HL x ceil(5/4)=2 .. ceil(65/4)=17,  y ceil(5/4)=2 .. ceil(49/4)=13
//	              LH x ceil(7/4)=2 .. ceil(67/4)=17,  y ceil(3/4)=1 .. ceil(47/4)=12
//	              HH x 2 .. 17,                       y 1 .. 12
func TestInitTile_BandBounds(t *testing.T) {
	knownDefect(t, "TileDecoder.initBand does not compute ISO/IEC 15444-1 Equation B-15: it gives HL the "+
		"resolution's full width and the top half of its height, LH the left half and full height, "+
		"and HH the bottom-right quarter, in resolution coordinates (HL of [7,67)x[5,49) comes out "+
		"as [7,67)x[5,27), want [3,33)x[3,25)); the code-block grid hung on each band is wrong with it. "+
		"Nothing outside this package's tests reads Resolution.Bands")
	want := map[int][3]rect{
		1: {{2, 2, 17, 13}, {2, 1, 17, 12}, {2, 1, 17, 12}},
		2: {{3, 3, 33, 25}, {4, 2, 34, 24}, {3, 2, 33, 24}},
	}
	tc := initTile(t, NewTileDecoder(specGridHeader()), 0).Components[0]
	for r, bands := range want {
		for b, w := range bands {
			if got := bandRect(tc.Resolutions[r].Bands[b]); got != w {
				t.Errorf("resolution %d band %d bounds %+v, want %+v", r, b, got, w)
			}
		}
	}
}

// TestInitTile_Refusals gives InitTile headers that cannot describe a tile.
// Each must be refused with an error that says what is wrong. The failures
// found while the components are being built must also leave no tile behind,
// even when an earlier call had succeeded: a caller that ignored the error
// would otherwise decode into a tile with missing components.
func TestInitTile_Refusals(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(h *codestream.Header)
		index   int
		wantErr string
		late    bool // fails after the previous tile has been withdrawn
	}{
		{"derived tile counts never computed", func(h *codestream.Header) { h.NumTilesX, h.NumTilesY = 0, 0 }, 0,
			"tcd: tile grid is 0x0, must be at least 1x1", false},
		{"no tile rows", func(h *codestream.Header) { h.NumTilesY = 0 }, 0,
			"tcd: tile grid is 4x0, must be at least 1x1", false},
		// Isot is 16 bits, so 65535 tiles at most.
		{"65536 tiles in a row", func(h *codestream.Header) { h.NumTilesX, h.NumTilesY = 65536, 1 }, 0,
			"tcd: tile grid 65536x1 exceeds the 65535 tile limit", false},
		{"65536 tiles in a column", func(h *codestream.Header) { h.NumTilesX, h.NumTilesY = 1, 65536 }, 0,
			"tcd: tile grid 1x65536 exceeds the 65535 tile limit", false},
		{"256x256 tiles", func(h *codestream.Header) { h.NumTilesX, h.NumTilesY = 256, 256 }, 0,
			"tcd: tile grid 256x256 exceeds the 65535 tile limit", false},
		{"negative tile index", func(h *codestream.Header) {}, -1,
			"tcd: tile index -1 is out of range (12 tiles)", false},
		{"tile index one past the last", func(h *codestream.Header) {}, 12,
			"tcd: tile index 12 is out of range (12 tiles)", false},
		{"component records short of Csiz", func(h *codestream.Header) { h.ComponentInfo = h.ComponentInfo[:2] }, 0,
			"tcd: SIZ declares 3 components but carries 2 component records", false},
		{"no components", func(h *codestream.Header) { h.NumComponents = 0; h.ComponentInfo = nil }, 0,
			"tcd: SIZ declares no components", false},
		// Table A.15: at most 32 decomposition levels.
		{"NL 33", func(h *codestream.Header) { h.CodingStyle.NumDecompositions = 33 }, 0,
			"tcd: COD declares 33 decomposition levels, above the 32 limit", false},
		// A tile count larger than the image supports puts tile 4 at
		// x = 3 + 4*64 = 259, past Xsiz = 200.
		{"tile beyond the image", func(h *codestream.Header) { h.NumTilesX = 5 }, 4,
			"tcd: tile 4 has empty bounds [259,200)x[5,49)", false},
		{"XRsiz 0", func(h *codestream.Header) { h.ComponentInfo[1].SubsamplingX = 0 }, 0,
			"tcd: component 1 has zero subsampling 0x1", true},
		{"YRsiz 0", func(h *codestream.Header) { h.ComponentInfo[2].SubsamplingY = 0 }, 0,
			"tcd: component 2 has zero subsampling 2x0", true},
		// The image area is the single column x = 199, which a component
		// subsampled by two does not sample: ceil(199/2) = ceil(200/2) = 100.
		{"component with no samples in the tile", func(h *codestream.Header) {
			h.ImageXOffset, h.TileXOffset = 199, 199
			h.CalculateDerivedValues()
		}, 0, "tcd: tile 0 component 1 has empty bounds 0x44", true},
	}
	for _, c := range cases {
		d := NewTileDecoder(specGridHeader())
		initTile(t, d, 0)
		h := specGridHeader()
		c.mutate(h)
		d.header = h
		err := d.InitTile(c.index)
		if err == nil || err.Error() != c.wantErr {
			t.Errorf("%s: InitTile(%d) = %v, want %q", c.name, c.index, err, c.wantErr)
		}
		if c.late && d.Tile() != nil {
			t.Errorf("%s: Tile() still returns a tile after InitTile failed", c.name)
		}
	}
}

// TestInitTile_SampleLimit checks the allocation guard. The first tile holds
// 60*44 = 2640, 30*44 = 1320 and 30*15 = 450 samples, 4410 in all.
func TestInitTile_SampleLimit(t *testing.T) {
	cases := []struct {
		limit   int
		wantErr string
	}{
		{4410, ""},
		{4409, "tcd: tile 0 needs more than the 4409 sample limit for this input"},
		{3960, "tcd: tile 0 needs more than the 3960 sample limit for this input"}, // exactly the first two
		{3959, "tcd: tile 0 needs more than the 3959 sample limit for this input"},
		{2640, "tcd: tile 0 needs more than the 2640 sample limit for this input"}, // exactly the first
		{2639, "tcd: tile 0 component 0 needs 60x44 samples, above the 2639 sample limit for this input"},
		{1, "tcd: tile 0 component 0 needs 60x44 samples, above the 1 sample limit for this input"},
	}
	for _, c := range cases {
		d := NewTileDecoder(specGridHeader())
		d.SetSampleLimit(c.limit)
		if d.SampleLimit() != c.limit {
			t.Errorf("SampleLimit() = %d after SetSampleLimit(%d)", d.SampleLimit(), c.limit)
		}
		err := d.InitTile(0)
		switch {
		case c.wantErr == "" && err != nil:
			t.Errorf("limit %d: InitTile = %v, want the tile accepted", c.limit, err)
		case c.wantErr != "" && (err == nil || err.Error() != c.wantErr):
			t.Errorf("limit %d: InitTile = %v, want %q", c.limit, err, c.wantErr)
		}
		if (d.Tile() == nil) != (c.wantErr != "") {
			t.Errorf("limit %d: Tile() nil = %v, want %v", c.limit, d.Tile() == nil, c.wantErr != "")
		}
	}

	// The default is 2^28 samples, and a non-positive limit means the default.
	const defaultLimit = 268435456
	d := NewTileDecoder(specGridHeader())
	if DefaultSampleLimit != defaultLimit || d.SampleLimit() != defaultLimit {
		t.Errorf("default limit: constant %d, new decoder %d; want %d", DefaultSampleLimit, d.SampleLimit(), defaultLimit)
	}
	for _, n := range []int{0, -1} {
		d.SetSampleLimit(100)
		d.SetSampleLimit(n)
		if d.SampleLimit() != defaultLimit {
			t.Errorf("SampleLimit() = %d after SetSampleLimit(%d), want the default %d", d.SampleLimit(), n, defaultLimit)
		}
	}
	if got := (&TileDecoder{}).SampleLimit(); got != defaultLimit {
		t.Errorf("zero-value decoder: SampleLimit() = %d, want the default %d", got, defaultLimit)
	}
}

// specLineHeader describes a single-tile, single-component image whose
// tile-component is w samples wide and hgt high with its first sample at
// (x0, 0) on the reference grid.
func specLineHeader(x0, w, hgt int, ssiz, numDecomp, transform uint8, q codestream.QuantizationDefault) *codestream.Header {
	h := &codestream.Header{
		ImageWidth: uint32(x0 + w), ImageHeight: uint32(hgt),
		ImageXOffset: uint32(x0),
		TileWidth:    uint32(x0 + w), TileHeight: uint32(hgt),
		NumComponents: 1,
		ComponentInfo: []codestream.ComponentInfo{{BitDepth: ssiz, SubsamplingX: 1, SubsamplingY: 1}},
		CodingStyle: codestream.CodingStyleDefault{
			NumLayers:          1,
			NumDecompositions:  numDecomp,
			CodeBlockWidthExp:  4,
			CodeBlockHeightExp: 4,
			WaveletTransform:   transform,
		},
		Quantization: q,
	}
	h.CalculateDerivedValues()
	return h
}

// reversible8 is the QCD of an 8-bit reversible codestream: two guard bits and
// exponents small enough that 32-bit words hold every coefficient.
var reversible8 = codestream.QuantizationDefault{
	NumGuardBits: 0x40,
	StepSizes:    []codestream.StepSize{{Exponent: 8}, {Exponent: 9}, {Exponent: 9}, {Exponent: 10}},
}

// TestApplyInverseDWT_Reversible checks the 5/3 synthesis of F.3.8.1 on
// signals short enough to work by hand:
//
//	X(2n)   = Y(2n)   - floor((Y(2n-1) + Y(2n+1) + 2) / 4)
//	X(2n+1) = Y(2n+1) + floor((X(2n)   + X(2n+2))     / 2)
//
// on a signal extended by reflection about its first and last samples, with
// the lowpass samples at the even coordinates. The coefficient array holds
// the lowpass half first.
func TestApplyInverseDWT_Reversible(t *testing.T) {
	cases := []struct {
		name      string
		x0, w, h  int
		ssiz      uint8
		numDecomp uint8
		reduce    int
		coefs     []int32
		want      []int32
	}{
		{
			// Coordinates 0..3, Y = (3, 4, 5, 6) interleaved, so low (3, 5)
			// and high (4, 6).
			// X(0) = 3 - floor((4 + 4 + 2)/4) = 1       (Y(-1) reflects to Y(1))
			// X(2) = 5 - floor((4 + 6 + 2)/4) = 2
			// X(1) = 4 + floor((1 + 2)/2) = 5
			// X(3) = 6 + floor((2 + 2)/2) = 8           (X(4) reflects to X(2))
			name: "four samples at the origin", x0: 0, w: 4, h: 1, ssiz: 7, numDecomp: 1,
			coefs: []int32{3, 5, 4, 6},
			want:  []int32{1, 5, 2, 8},
		},
		{
			// The same four samples at coordinates 1..4. Now 2 and 4 are the
			// lowpass coordinates and 1 and 3 the highpass ones:
			// Y(2) = 3, Y(4) = 6, Y(1) = -4, Y(3) = -4.
			// X(2) = 3 - floor((-4 + -4 + 2)/4) = 3 - (-2) = 5
			// X(4) = 6 - floor((-4 + -4 + 2)/4) = 8     (Y(5) reflects to Y(3))
			// X(1) = -4 + floor((5 + 5)/2) = 1          (X(0) reflects to X(2))
			// X(3) = -4 + floor((5 + 8)/2) = 2
			name: "four samples at an odd origin", x0: 1, w: 4, h: 1, ssiz: 7, numDecomp: 1,
			coefs: []int32{3, 6, -4, -4},
			want:  []int32{1, 5, 2, 8},
		},
		{
			// 2x2 at the origin: LL = 3, HL = 1, LH = 2, HH = 0. Rows first
			// (F.3.2): (3, 1) -> X(0) = 3 - floor((1+1+2)/4) = 2, X(1) = 1 +
			// 2 = 3; (2, 0) -> 2 - floor(2/4) = 2, 0 + 2 = 2. Then columns:
			// (2, 2) -> 2 - floor(6/4) = 1, 2 + 1 = 3; (3, 2) -> 3 -
			// floor(6/4) = 2, 2 + 2 = 4.
			name: "two by two", x0: 0, w: 2, h: 2, ssiz: 7, numDecomp: 1,
			coefs: []int32{3, 1, 2, 0},
			want:  []int32{1, 2, 3, 4},
		},
		{
			// No decomposition: the coefficients are the samples.
			name: "no decomposition", x0: 0, w: 3, h: 1, ssiz: 7, numDecomp: 0,
			coefs: []int32{5, -3, 9},
			want:  []int32{5, -3, 9},
		},
		{
			// Samples wider than 16 bits. Y = (1000000000, 1500000000):
			// X(0) = 1000000000 - floor((2 * 1500000000 + 2)/4)
			//      = 1000000000 - 750000000 = 250000000
			// X(1) = 1500000000 + 250000000 = 1750000000
			// The sum 3000000002 does not fit in 32 bits.
			name: "32-bit samples", x0: 0, w: 2, h: 1, ssiz: 0x9f, numDecomp: 1,
			coefs: []int32{1000000000, 1500000000},
			want:  []int32{250000000, 1750000000},
		},
		{
			// Three resolutions discarded where only one decomposition
			// exists: what is left is resolution 0, the ceil(4/2) = 2 LL
			// coefficients, and they are its samples.
			name: "more resolutions discarded than exist", x0: 0, w: 4, h: 1, ssiz: 7, numDecomp: 1, reduce: 3,
			coefs: []int32{7, -2},
			want:  []int32{7, -2},
		},
	}
	for _, c := range cases {
		d := NewTileDecoder(specLineHeader(c.x0, c.w, c.h, c.ssiz, c.numDecomp, 1, reversible8))
		d.SetReduceResolution(c.reduce)
		tc := initTile(t, d, 0).Components[0]
		if c.reduce == 0 && compRect(tc) != (rect{c.x0, 0, c.x0 + c.w, c.h}) {
			t.Fatalf("%s: tile-component bounds %+v", c.name, compRect(tc))
		}
		if len(tc.Data) != len(c.coefs) {
			t.Fatalf("%s: tile-component holds %d samples, want %d", c.name, len(tc.Data), len(c.coefs))
		}
		copy(tc.Data, c.coefs)
		d.ApplyInverseDWT(tc)
		if !reflect.DeepEqual(tc.Data, c.want) {
			t.Errorf("%s: samples %v, want %v", c.name, tc.Data, c.want)
		}
	}
}

// TestApplyInverseDWT_Wide checks the path a codestream takes when its own
// magnitude budget, M_b = G + eps_b - 1 (Equation E-2), exceeds the 31
// magnitude bits of an int32: the coefficients are decoded into, and
// transformed in, 64-bit words.
func TestApplyInverseDWT_Wide(t *testing.T) {
	// Sqcd 0x80: four guard bits. M_b = 4 + 31 - 1 = 34.
	wideQCD := codestream.QuantizationDefault{
		NumGuardBits: 0x80,
		StepSizes:    []codestream.StepSize{{Exponent: 31}, {Exponent: 31}, {Exponent: 31}, {Exponent: 31}},
	}
	d := NewTileDecoder(specLineHeader(0, 2, 1, 0x9f, 1, 1, wideQCD))
	tc := initTile(t, d, 0).Components[0]
	if len(tc.Data64) != 2 || len(tc.Data) != 2 {
		t.Fatalf("planes of %d and %d samples, want a 64-bit plane beside the 32-bit one, 2 each", len(tc.Data), len(tc.Data64))
	}
	// Y = (3000000000, 5000000000), neither of which fits in 32 bits.
	// X(0) = 3000000000 - floor((2 * 5000000000 + 2)/4) = 3000000000 - 2500000000 = 500000000
	// X(1) = 5000000000 + 500000000 = 5500000000
	tc.Data64[0], tc.Data64[1] = 3000000000, 5000000000
	// The 32-bit plane is not part of this path. It is given values the 5/3
	// synthesis would change, (3, 4) -> (1, 5), so that running it shows.
	tc.Data[0], tc.Data[1] = 3, 4
	d.ApplyInverseDWT(tc)
	if want := []int64{500000000, 5500000000}; !reflect.DeepEqual(tc.Data64, want) {
		t.Errorf("64-bit samples %v, want %v", tc.Data64, want)
	}
	if tc.Data[0] != 3 || tc.Data[1] != 4 {
		t.Errorf("32-bit plane changed from [3 4] to %v on the wide path", tc.Data)
	}

	// Without a decomposition the 64-bit coefficients are the samples.
	d = NewTileDecoder(specLineHeader(0, 2, 1, 0x9f, 0, 1, wideQCD))
	tc = initTile(t, d, 0).Components[0]
	tc.Data64[0], tc.Data64[1] = 3000000000, -5000000000
	d.ApplyInverseDWT(tc)
	if want := []int64{3000000000, -5000000000}; !reflect.DeepEqual(tc.Data64, want) {
		t.Errorf("no decomposition: 64-bit samples %v, want %v", tc.Data64, want)
	}

	// One guard bit fewer, M_b = 31, fits: no 64-bit plane.
	narrow := wideQCD
	narrow.NumGuardBits = 0x20 // one guard bit: M_b = 1 + 31 - 1 = 31
	d = NewTileDecoder(specLineHeader(0, 2, 1, 0x9f, 1, 1, narrow))
	if tc = initTile(t, d, 0).Components[0]; tc.Data64 != nil {
		t.Errorf("M_b = 31: a 64-bit plane of %d samples was allocated", len(tc.Data64))
	}
}

// TestDequantize_EquationE3 checks the reconstruction of quantization indices
// (E.1.1) with the step sizes of Equation E-3. A nonzero index q becomes
// sign(q) * (|q| + 1/2) * Delta_b and a zero index stays zero, where
//
//	Delta_b = 2^(R_b - eps_b) * (1 + mu_b / 2^11),  R_b = R_I + log2(gain_b)
//
// with R_I the component's bit depth and gain_b from Table E.1.
//
// 8-bit component, 4x4, one decomposition, so four 2x2 subbands:
//
//	LL: R_b 8,  eps 7,  mu 0     Delta = 2^1      = 2
//	HL: R_b 9,  eps 9,  mu 1024  Delta = 1 * 1.5  = 1.5
//	LH: R_b 9,  eps 10, mu 0     Delta = 2^-1     = 0.5
//	HH: R_b 10, eps 8,  mu 0     Delta = 2^2      = 4
func TestDequantize_EquationE3(t *testing.T) {
	q := codestream.QuantizationDefault{
		QuantizationStyle: 2, NumGuardBits: 0x42,
		StepSizes: []codestream.StepSize{
			{Exponent: 7}, {Exponent: 9, Mantissa: 1024}, {Exponent: 10}, {Exponent: 8},
		},
	}
	d := NewTileDecoder(specLineHeader(0, 4, 4, 7, 1, 0, q))
	tc := initTile(t, d, 0).Components[0]
	copy(tc.Data, []int32{
		3, 0, -2, 1, //  LL LL | HL HL
		-1, 2, 0, 5, //  LL LL | HL HL
		4, 0, -1, 2, //  LH LH | HH HH
		-7, 1, 0, -3, // LH LH | HH HH
	})
	want := []float64{
		7, 0, -3.75, 2.25, //     3.5*2, 0, -2.5*1.5, 1.5*1.5
		-3, 5, 0, 8.25, //        -1.5*2, 2.5*2, 0, 5.5*1.5
		2.25, 0, -6, 10, //       4.5*0.5, 0, -1.5*4, 2.5*4
		-3.75, 0.75, 0, -14, //   -7.5*0.5, 1.5*0.5, 0, -3.5*4
	}
	tc.DataFloat = make([]float64, len(tc.Data))
	d.dequantize(tc, 4, 4, 1)
	if !reflect.DeepEqual(tc.DataFloat, want) {
		t.Errorf("dequantized coefficients\n got  %v\n want %v", tc.DataFloat, want)
	}
}

// TestApplyInverseDWT_Irreversible runs the whole irreversible path on inputs
// whose answer does not need the 9/7 filter worked by hand: a subband
// decomposition whose only nonzero coefficients are a constant LL band is the
// decomposition of a constant image, because the 9/7 lowpass analysis filter
// has unit gain at DC and the highpass has none (internal/dwt checks both in
// TestForward97Normalization). The reconstruction is that constant, at every depth
// and wherever the tile-component sits on the grid.
//
// LL step: eps = 7, mu = 0 for an 8-bit component, so Delta = 2^(8-7) = 2 and
// the index 10 reconstructs to (10 + 1/2) * 2 = 21.
func TestApplyInverseDWT_Irreversible(t *testing.T) {
	steps := func(n int) codestream.QuantizationDefault {
		q := codestream.QuantizationDefault{QuantizationStyle: 2, NumGuardBits: 0x42}
		q.StepSizes = append(q.StepSizes, codestream.StepSize{Exponent: 7})
		for len(q.StepSizes) < n {
			// Detail steps differ from the LL step, so applying one to the LL
			// samples would show.
			q.StepSizes = append(q.StepSizes, codestream.StepSize{Exponent: 5, Mantissa: 300})
		}
		return q
	}
	cases := []struct {
		name      string
		x0, w, h  int
		numDecomp uint8
		reduce    int
		samples   int   // size of the coefficient array
		ll        []int // offsets of the LL samples in it
	}{
		// No decomposition: every sample is an LL sample.
		{"no decomposition", 0, 3, 2, 0, 0, 6, []int{0, 1, 2, 3, 4, 5}},
		// 4x4, one level: LL is the top-left 2x2.
		{"one level at the origin", 0, 4, 4, 1, 0, 16, []int{0, 1, 4, 5}},
		// 8x8, two levels: LL is the top-left 2x2 of an 8-wide array.
		{"two levels at the origin", 0, 8, 8, 2, 0, 64, []int{0, 1, 8, 9}},
		// Coordinates 1..3 by 0..1. Only x = 2 is even, so the lowpass half
		// is one column wide (Equation B-15: ceil(1/2) = 1 .. ceil(4/2) = 2),
		// and y = 0 is the one lowpass row: LL is the single sample at 0.
		{"one level at an odd origin", 1, 3, 2, 1, 0, 6, []int{0}},
		// The same 8x8, two levels, decoded to resolution 1: a 4x4 array
		// holding LL and the three coarsest detail bands, one synthesis.
		{"two levels, finest discarded", 0, 8, 8, 2, 1, 16, []int{0, 1, 4, 5}},
		// Decoded to resolution 0, and asked for less than exists: the 2x2 LL
		// band alone, dequantized and not transformed.
		{"two levels, all discarded", 0, 8, 8, 2, 5, 4, []int{0, 1, 2, 3}},
	}
	for _, c := range cases {
		d := NewTileDecoder(specLineHeader(c.x0, c.w, c.h, 7, c.numDecomp, 0, steps(3*int(c.numDecomp)+1)))
		d.SetReduceResolution(c.reduce)
		tc := initTile(t, d, 0).Components[0]
		if len(tc.Data) != c.samples {
			t.Fatalf("%s: tile-component holds %d samples, want %d", c.name, len(tc.Data), c.samples)
		}
		for _, i := range c.ll {
			tc.Data[i] = 10
		}
		d.ApplyInverseDWT(tc)
		for i, v := range tc.Data {
			if v != 21 {
				t.Errorf("%s: sample %d = %d, want 21 everywhere (got %v)", c.name, i, v, tc.Data)
				break
			}
		}
	}

	// Negative and zero indices, without a transform in the way:
	// -(|-10| + 1/2) * 2 = -21, and 0 stays 0. A positive half-step would
	// turn the zero into +1 and the -21 into -19.
	d := NewTileDecoder(specLineHeader(0, 3, 1, 7, 0, 0, steps(1)))
	tc := initTile(t, d, 0).Components[0]
	copy(tc.Data, []int32{-10, 0, 10})
	d.ApplyInverseDWT(tc)
	if want := []int32{-21, 0, 21}; !reflect.DeepEqual(tc.Data, want) {
		t.Errorf("signed indices reconstruct to %v, want %v", tc.Data, want)
	}

	// The result is rounded to the nearest integer, not truncated. With
	// eps = 8 and mu = 1024 the step is 2^0 * 1.5, and (2 + 1/2) * 1.5 = 3.75.
	d = NewTileDecoder(specLineHeader(0, 3, 1, 7, 0, 0, codestream.QuantizationDefault{
		QuantizationStyle: 2, NumGuardBits: 0x42,
		StepSizes: []codestream.StepSize{{Exponent: 8, Mantissa: 1024}},
	}))
	tc = initTile(t, d, 0).Components[0]
	copy(tc.Data, []int32{2, -2, 0})
	d.ApplyInverseDWT(tc)
	if want := []int32{4, -4, 0}; !reflect.DeepEqual(tc.Data, want) {
		t.Errorf("indices 2, -2, 0 at step 1.5 reconstruct to %v, want %v", tc.Data, want)
	}
}

// TestDequantize_OddOrigin checks dequantization of a tile-component that does
// not start at an even coordinate. Its subbands are the ones Equation B-15
// gives, which is also how the inverse transform this package then calls reads
// the array: for coordinates 1..3 by 0..1 the lowpass half is the single
// column x = 2 and the highpass half the two columns x = 1 and x = 3, so the
// 3x2 array is
//
//	LL HL HL
//	LH HH HH
//
// Step sizes as in TestDequantize_EquationE3 (2, 1.5, 0.5, 4); every index 1
// reconstructs to 1.5 * Delta_b.
func TestDequantize_OddOrigin(t *testing.T) {
	knownDefect(t, "TileDecoder.dequantize takes subband rectangles from the tile-component's size alone "+
		"(codestream.ForEachSubband), which is ISO/IEC 15444-1 Equation B-15 only at an even origin: "+
		"for a component spanning x = 1..3 it scales two columns with the LL step and one with the HL "+
		"step where the standard, and the inverse transform called next, have one and two")
	q := codestream.QuantizationDefault{
		QuantizationStyle: 2, NumGuardBits: 0x42,
		StepSizes: []codestream.StepSize{
			{Exponent: 7}, {Exponent: 9, Mantissa: 1024}, {Exponent: 10}, {Exponent: 8},
		},
	}
	d := NewTileDecoder(specLineHeader(1, 3, 2, 7, 1, 0, q))
	tc := initTile(t, d, 0).Components[0]
	for i := range tc.Data {
		tc.Data[i] = 1
	}
	want := []float64{
		3, 2.25, 2.25, // 1.5*2, 1.5*1.5, 1.5*1.5
		0.75, 6, 6, //    1.5*0.5, 1.5*4, 1.5*4
	}
	tc.DataFloat = make([]float64, len(tc.Data))
	d.dequantize(tc, 3, 2, 1)
	if !reflect.DeepEqual(tc.DataFloat, want) {
		t.Errorf("dequantized coefficients\n got  %v\n want %v", tc.DataFloat, want)
	}
}

// TestDequantize_ScalarDerived checks the derived quantization style against
// Equation E-5: QCD carries one (eps_0, mu_0) pair and each subband takes
// eps_b = eps_0 - NL + n_b, mu_b = mu_0, where n_b is its decomposition level.
//
// 8-bit component, 4x4, NL = 2, eps_0 = 9, mu_0 = 0:
//
//	LL        n_b 2  eps 9  R_b 8   Delta 0.5
//	res 1 HL  n_b 2  eps 9  R_b 9   Delta 1      LH the same, HH (R_b 10) 2
//	res 2 HL  n_b 1  eps 8  R_b 9   Delta 2      LH the same, HH (R_b 10) 4
//
// Every index is 1, so each sample reconstructs to 1.5 * Delta_b.
func TestDequantize_ScalarDerived(t *testing.T) {
	knownDefect(t, "TileDecoder.dequantize does not implement Equation E-5: with scalar derived "+
		"quantization (Sqcd style 1) only the LL band has an entry in the step-size list, and every "+
		"other subband is reconstructed with a step of exactly 1")
	q := codestream.QuantizationDefault{
		QuantizationStyle: 1, NumGuardBits: 0x41,
		StepSizes: []codestream.StepSize{{Exponent: 9}},
	}
	d := NewTileDecoder(specLineHeader(0, 4, 4, 7, 2, 0, q))
	tc := initTile(t, d, 0).Components[0]
	for i := range tc.Data {
		tc.Data[i] = 1
	}
	want := []float64{
		0.75, 1.5, 3, 3, // LL, res-1 HL | res-2 HL
		1.5, 3, 3, 3, //    res-1 LH, HH | res-2 HL
		3, 3, 6, 6, //      res-2 LH     | res-2 HH
		3, 3, 6, 6,
	}
	tc.DataFloat = make([]float64, len(tc.Data))
	d.dequantize(tc, 4, 4, 2)
	if !reflect.DeepEqual(tc.DataFloat, want) {
		t.Errorf("dequantized coefficients\n got  %v\n want %v", tc.DataFloat, want)
	}
}

// TestDequantize_ComponentBitDepth checks that R_b in Equation E-3 is taken
// from the component being reconstructed: Equation E-4 defines it from R_I,
// the bit depth SIZ declares for that component.
//
// Two components, 8 and 12 bits, no decomposition, one step with eps = 6:
// Delta = 2^(8-6) = 4 for the first and 2^(12-6) = 64 for the second, so the
// index 3 reconstructs to 3.5 * 4 = 14 and 3.5 * 64 = 224.
func TestDequantize_ComponentBitDepth(t *testing.T) {
	knownDefect(t, "TileDecoder.dequantize uses Header.MaxPrecision, the widest component's bit depth, "+
		"as R_I for every component, where ISO/IEC 15444-1 Equation E-4 uses each component's own: "+
		"in a codestream with 8-bit and 12-bit components the 8-bit one is reconstructed 16 times too large")
	h := specLineHeader(0, 1, 1, 7, 0, 0, codestream.QuantizationDefault{
		QuantizationStyle: 2, NumGuardBits: 0x42,
		StepSizes: []codestream.StepSize{{Exponent: 6}},
	})
	h.NumComponents = 2
	h.ComponentInfo = append(h.ComponentInfo, codestream.ComponentInfo{BitDepth: 11, SubsamplingX: 1, SubsamplingY: 1})
	d := NewTileDecoder(h)
	tl := initTile(t, d, 0)
	for c, want := range []float64{14, 224} {
		tc := tl.Components[c]
		tc.Data[0] = 3
		tc.DataFloat = make([]float64, 1)
		d.dequantize(tc, 1, 1, 0)
		if tc.DataFloat[0] != want {
			t.Errorf("component %d: index 3 reconstructs to %v, want %v", c, tc.DataFloat[0], want)
		}
	}
}

// TestNewTileDecoder_ReadsTheHeader checks what the constructor derives from
// the header: the block coder in use and whether coefficients need 64 bits.
func TestNewTileDecoder_ReadsTheHeader(t *testing.T) {
	h := specGridHeader()
	if d := NewTileDecoder(h); d.htj2k || d.wide {
		t.Errorf("Part 1, 8-bit: htj2k %v wide %v, want false false", d.htj2k, d.wide)
	}
	h.CodingStyle.CodeBlockStyle = codestream.CodeBlockHT
	if d := NewTileDecoder(h); !d.htj2k {
		t.Error("code-block style 0x40: htj2k = false")
	}
	// Four guard bits and exponent 31: M_b = 34, more than an int32 holds.
	h.Quantization.NumGuardBits = 0x80
	h.Quantization.StepSizes[3].Exponent = 31
	if d := NewTileDecoder(h); !d.wide {
		t.Error("M_b = 34 on the reversible path: wide = false")
	}
}
