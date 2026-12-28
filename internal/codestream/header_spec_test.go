package codestream

import (
	"strings"
	"testing"
)

// Header arithmetic and validation, checked against ISO/IEC 15444-1.
//
// The bit-plane count M_b is Equation E-2, M_b = G + eps_b - 1, with G and
// eps_b taken from QCD segments that OpenJPEG and OpenJPH wrote or that are
// assembled here field by field. The validation cases are the constraints of
// A.5.1 and A.6 on the fields of SIZ, COD, COC, QCD, QCC and POC, one case on
// each side of every boundary.

func TestBandMb_EquationE2(t *testing.T) {
	type band struct{ res, detail, want int }
	cases := []struct {
		name     string
		header   []byte
		bands    []band
		wantMax  int
		wantWide bool
	}{
		{
			// Sqcd 0x40: G = 2. Exponents 8, 9, 9, 10, 9, 9, 10.
			// M_b = 2 + eps - 1: 9; 10, 10, 11; 10, 10, 11.
			name:   "OpenJPEG reversible 8-bit, NL=2",
			header: opjReversibleROIHeader,
			bands: []band{
				{0, 0, 9},
				{1, DetailHL, 10}, {1, DetailLH, 10}, {1, DetailHH, 11},
				{2, DetailHL, 10}, {2, DetailLH, 10}, {2, DetailHH, 11},
			},
			wantMax: 11,
		},
		{
			// Sqcd 0x42: G = 2. Exponents 11, 10, 10, 10, 10, 10, 10.
			// M_b: 12; 11, 11, 11; 11, 11, 11.
			name:   "OpenJPEG irreversible 8-bit, NL=2",
			header: opjLossyHeader,
			bands: []band{
				{0, 0, 12},
				{1, DetailHL, 11}, {1, DetailLH, 11}, {1, DetailHH, 11},
				{2, DetailHL, 11}, {2, DetailLH, 11}, {2, DetailHH, 11},
			},
			wantMax: 12,
		},
		{
			// Sqcd 0x20: G = 1. Exponents 17, 17, 17, 17. M_b = 17 throughout.
			name:   "OpenJPH reversible 16-bit, NL=1",
			header: ojphReversible16Header,
			bands: []band{
				{0, 0, 17},
				{1, DetailHL, 17}, {1, DetailLH, 17}, {1, DetailHH, 17},
			},
			wantMax: 17,
		},
		{
			// Sqcd 0x80: G = 4. Exponents 30, 31, 31, 31, 30, 30, 30.
			// M_b: 33; 34, 34, 34; 33, 33, 33. More than the 31 magnitude
			// bits an int32 has beside its sign, so the samples are wide.
			name:   "OpenJPH reversible binary32, NL=2",
			header: ojphReversibleFloatHeader,
			bands: []band{
				{0, 0, 33},
				{1, DetailHL, 34}, {1, DetailLH, 34}, {1, DetailHH, 34},
				{2, DetailHL, 33}, {2, DetailLH, 33}, {2, DetailHH, 33},
			},
			wantMax:  34,
			wantWide: true,
		},
		{
			// Scalar expounded, assembled by hand: Sqcd 0x62 is G = 3,
			// style 2. Each SPqcd entry is eps << 11 | mu (Table A.30):
			// 0x7123 = 14, 0x123; 0x6c56 = 13, 0x456; 0x6fff = 13, 0x7ff;
			// 0x6000 = 12, 0. M_b = 3 + eps - 1: 16; 15, 15, 14.
			name: "hand-assembled scalar expounded, NL=1",
			header: specStream(hexSIZ1,
				"ff52 000c 00 00 0001 00 01 04 04 00 00",
				"ff5c 000b 62 7123 6c56 6fff 6000"),
			bands: []band{
				{0, 0, 16},
				{1, DetailHL, 15}, {1, DetailLH, 15}, {1, DetailHH, 14},
			},
			wantMax: 16,
		},
		{
			// The largest M_b sits in the finest HH band alone: G = 1,
			// exponents 5; 6, 6, 7; 6, 6, 9 (bytes eps << 3).
			// M_b: 5; 6, 6, 7; 6, 6, 9.
			name: "hand-assembled, maximum in the finest HH",
			header: specStream(hexSIZ1,
				"ff52 000c 00 00 0001 00 02 04 04 00 01",
				"ff5c 000a 20 28 30 30 38 30 30 48"),
			bands: []band{
				{0, 0, 5},
				{1, DetailHL, 6}, {1, DetailLH, 6}, {1, DetailHH, 7},
				{2, DetailHL, 6}, {2, DetailLH, 6}, {2, DetailHH, 9},
			},
			wantMax: 9,
		},
		{
			// The largest M_b is the LL band's: G = 2, exponents 12; 9, 9, 10.
			// M_b: 13; 10, 10, 11.
			name: "hand-assembled, maximum in LL",
			header: specStream(hexSIZ1,
				"ff52 000c 00 00 0001 00 01 04 04 00 01",
				"ff5c 0007 40 60 48 48 50"),
			bands: []band{
				{0, 0, 13},
				{1, DetailHL, 10}, {1, DetailLH, 10}, {1, DetailHH, 11},
			},
			wantMax: 13,
		},
	}
	for _, c := range cases {
		h := specReadHeader(t, c.header)
		for _, b := range c.bands {
			if got := h.BandMb(0, b.res, b.detail); got != b.want {
				t.Errorf("%s: BandMb(res=%d, band=%d) = %d, want %d", c.name, b.res, b.detail, got, b.want)
			}
		}
		if got := h.MaxBandMb(); got != c.wantMax {
			t.Errorf("%s: MaxBandMb = %d, want %d", c.name, got, c.wantMax)
		}
		if got := h.WideSamples(); got != c.wantWide {
			t.Errorf("%s: WideSamples = %v, want %v", c.name, got, c.wantWide)
		}
	}
}

// TestBandMb_ScalarDerived checks the derived quantization style against
// Equation E-5. QCD then carries a single (eps_0, mu_0) pair, for the LL band,
// and every other subband takes
//
//	eps_b = eps_0 - NL + n_b,   mu_b = mu_0
//
// where n_b is the subband's decomposition level: NL for LL and for the
// coarsest detail bands, down to 1 for the finest. OpenJPEG implements the
// same rule (expn = stepsizes[0].expn - (bandno - 1) / 3).
//
// Hand-assembled: Sqcd 0x41 is G = 2, style 1; SPqcd 0x6a00 is eps_0 = 13,
// mu_0 = 0x200. At NL = 3:
//
//	LL (n_b 3) eps 13, M_b = 2 + 13 - 1 = 14
//	res 1 (n_b 3) eps 13, M_b 14
//	res 2 (n_b 2) eps 12, M_b 13
//	res 3 (n_b 1) eps 11, M_b 12
func TestBandMb_ScalarDerived(t *testing.T) {
	h := specReadHeader(t, specStream(hexSIZ1,
		"ff52 000c 00 00 0001 00 03 04 04 00 00", // COD: NL = 3, 9/7
		"ff5c 0005 41 6a00"))                     // QCD: Lqcd = 5, derived
	want := []struct{ res, mb int }{{0, 14}, {1, 14}, {2, 13}, {3, 12}}
	for _, w := range want {
		for detail := 0; detail < 3; detail++ {
			if got := h.BandMb(0, w.res, detail); got != w.mb {
				t.Errorf("BandMb(res=%d, band=%d) = %d, want %d", w.res, detail, got, w.mb)
			}
		}
	}
	if got := h.MaxBandMb(); got != 14 {
		t.Errorf("MaxBandMb = %d, want 14", got)
	}
}

func TestWideSamples_Boundary(t *testing.T) {
	// A 32-bit word holds a sign and 31 magnitude bits, so M_b = 31 is the
	// last budget that fits and 32 is the first that does not. Sqcd 0x40 is
	// G = 2 and 0x60 is G = 3; exponent byte 0xf0 is eps = 30.
	// M_b = G + 30 - 1 = 31 and 32. One decomposition, so four subbands.
	fits := specReadHeader(t, specStream(hexSIZ1, hexCOD, "ff5c 0007 40 f0 f0 f0 f0"))
	if fits.MaxBandMb() != 31 || fits.WideSamples() {
		t.Errorf("G=2, eps=30: MaxBandMb = %d, WideSamples = %v; want 31, false", fits.MaxBandMb(), fits.WideSamples())
	}
	over := specReadHeader(t, specStream(hexSIZ1, hexCOD, "ff5c 0007 60 f0 f0 f0 f0"))
	if over.MaxBandMb() != 32 || !over.WideSamples() {
		t.Errorf("G=3, eps=30: MaxBandMb = %d, WideSamples = %v; want 32, true", over.MaxBandMb(), over.WideSamples())
	}
	// The same budget on the irreversible path does not ask for wide words:
	// those are quantization indices, dequantized in floating point.
	// Transformation byte 00 selects the 9/7 filter.
	irreversible := specReadHeader(t, specStream(hexSIZ1,
		"ff52 000c 00 00 0001 00 01 04 04 00 00", "ff5c 0007 60 f0 f0 f0 f0"))
	if irreversible.MaxBandMb() != 32 || irreversible.WideSamples() {
		t.Errorf("9/7 with M_b 32: MaxBandMb = %d, WideSamples = %v; want 32, false",
			irreversible.MaxBandMb(), irreversible.WideSamples())
	}
}

// TestTheWidestComponentSaysTheWordOfThemAll has a QCD of 9 bit-planes and QCCs
// of 32 and of 10, and asks for each: G = 2 with an exponent of 8, 3 with 30 and
// 3 with 8 (Equation E-2).
func TestTheWidestComponentSaysTheWordOfThemAll(t *testing.T) {
	qcd, narrow := "ff5c 0007 40 40 40 40 40", "ff5d 0008 01 60 40 40 40 40"
	for _, c := range []struct {
		header []byte
		planes [3]int
		wide   bool
	}{
		{specStream(hexSIZ3, hexCOD, qcd), [3]int{9, 9, 9}, false},
		{specStream(hexSIZ3, hexCOD, qcd, narrow), [3]int{9, 10, 9}, false},
		{specStream(hexSIZ3, hexCOD, qcd, "ff5d 0008 02 60 40 40 40 f0"), [3]int{9, 9, 32}, true},
		{specStream(hexSIZ3, hexCOD, qcd, narrow, "ff5d 0008 00 60 40 40 40 f0"), [3]int{32, 10, 9}, true},
	} {
		h := specReadHeader(t, c.header)
		most := 0
		for comp, want := range c.planes {
			if got := h.BandMb(comp, 1, DetailHH); got != want {
				t.Errorf("component %d: BandMb = %d, want %d", comp, got, want)
			}
			most = max(most, want)
		}
		if h.MaxBandMb() != most || h.WideSamples() != c.wide {
			t.Errorf("MaxBandMb = %d, WideSamples = %v; want %d, %v", h.MaxBandMb(), h.WideSamples(), most, c.wide)
		}
		h.SettleWideSamples()
		if h.WideSamples() != c.wide {
			t.Errorf("WideSamples = %v once settled, want %v", h.WideSamples(), c.wide)
		}
		// A tile's own QCD puts them all back in 32 bits.
		tile := h.ForTile(&TilePartHeader{Quantization: &QuantizationDefault{NumGuardBits: 0x40,
			StepSizes: []StepSize{{Exponent: 8}, {Exponent: 8}, {Exponent: 8}, {Exponent: 8}}}})
		if tile.WideSamples() || tile.MaxBandMb() != 9 {
			t.Errorf("under a QCD of the tile's own: MaxBandMb = %d, WideSamples = %v", tile.MaxBandMb(), tile.WideSamples())
		}
	}
}

func TestBitPlaneLimit(t *testing.T) {
	// A sign-magnitude int32 has 31 magnitude bits. The wide path holds
	// 2*|q| in an int64, which costs one more bit: 64 - 1 (sign) - 1 = 62.
	if got := BitPlaneLimit(false); got != 31 {
		t.Errorf("BitPlaneLimit(false) = %d, want 31", got)
	}
	if got := BitPlaneLimit(true); got != 62 {
		t.Errorf("BitPlaneLimit(true) = %d, want 62", got)
	}
}

func TestMaxPrecision(t *testing.T) {
	// Ssiz carries precision - 1 in its low seven bits and the sign in bit 7
	// (Table A.11).
	cases := []struct {
		name  string
		comps []ComponentInfo
		want  int
	}{
		{"8, signed 12, 16", []ComponentInfo{{BitDepth: 0x07}, {BitDepth: 0x8b}, {BitDepth: 0x0f}}, 16},
		{"widest first", []ComponentInfo{{BitDepth: 0x9f}, {BitDepth: 0x07}}, 32},
		{"widest in the middle", []ComponentInfo{{BitDepth: 0x00}, {BitDepth: 0x25}, {BitDepth: 0x0b}}, 38},
		{"one 1-bit component", []ComponentInfo{{BitDepth: 0x00}}, 1},
		// Documented fallback for a header with no component records yet.
		{"no components", nil, 8},
	}
	for _, c := range cases {
		h := &Header{ComponentInfo: c.comps}
		if got := h.MaxPrecision(); got != c.want {
			t.Errorf("%s: MaxPrecision = %d, want %d", c.name, got, c.want)
		}
	}
	// And from real headers: OpenJPEG's 8-bit RGB, OpenJPH's 16-bit and
	// binary32 greyscale.
	for _, c := range []struct {
		name   string
		header []byte
		want   int
	}{
		{"OpenJPEG 8-bit", opjLossyHeader, 8},
		{"OpenJPH 16-bit", ojphReversible16Header, 16},
		{"OpenJPH binary32", ojphReversibleFloatHeader, 32},
	} {
		if got := specReadHeader(t, c.header).MaxPrecision(); got != c.want {
			t.Errorf("%s: MaxPrecision = %d, want %d", c.name, got, c.want)
		}
	}
}

func TestNLTPrecision(t *testing.T) {
	// BDnlt is coded like Ssiz: precision - 1 in the low seven bits, sign in
	// bit 7 (ISO/IEC 15444-2 A.3.10). OpenJPH writes Cnlt = 65535, "all
	// components", and BDnlt = 0x9f for a binary32 image: signed, 32 bits.
	h := specReadHeader(t, ojphReversibleFloatHeader)
	if p, ok := h.NLTPrecision(0); p != 32 || !ok {
		t.Errorf("OpenJPH binary32: NLTPrecision(0) = %d, %v; want 32, true", p, ok)
	}

	// A marker naming one component applies to that component only.
	// 0x8f is signed 16 bits; 0x8b is signed 12 bits.
	h = &Header{
		NumComponents: 3,
		ComponentInfo: []ComponentInfo{{BitDepth: 0x8f}, {BitDepth: 0x8f}, {BitDepth: 0x8b}},
		NLTMarkers: []NLTMarker{
			{ComponentIndex: 1, BitDepth: 0x8f, TransformType: 3},
			{ComponentIndex: 2, BitDepth: 0x8b, TransformType: 3},
		},
	}
	for _, c := range []struct {
		comp   int
		want   int
		wantOK bool
	}{{0, 0, false}, {1, 16, true}, {2, 12, true}, {3, 0, false}} {
		if p, ok := h.NLTPrecision(c.comp); p != c.want || ok != c.wantOK {
			t.Errorf("NLTPrecision(%d) = %d, %v; want %d, %v", c.comp, p, ok, c.want, c.wantOK)
		}
	}

	// No NLT marker at all.
	if p, ok := specReadHeader(t, opjLossyHeader).NLTPrecision(0); p != 0 || ok {
		t.Errorf("OpenJPEG stream without NLT: NLTPrecision(0) = %d, %v; want 0, false", p, ok)
	}
}

func TestLayers(t *testing.T) {
	// opj_dump reports numlayers=3 and numlayers=1 for the two OpenJPEG
	// streams.
	if got := specReadHeader(t, opjLossyHeader).CodingStyle.Layers(); got != 3 {
		t.Errorf("OpenJPEG -r 20,10,1: Layers = %d, want 3", got)
	}
	if got := specReadHeader(t, opjReversibleROIHeader).CodingStyle.Layers(); got != 1 {
		t.Errorf("OpenJPEG -r 1: Layers = %d, want 1", got)
	}
	// Table A.14 gives the layer count the range 1 to 65535, so a zero is
	// refused and not read as anything.
	for _, n := range []uint16{0, 1, 2, 65535} {
		c := CodingStyleDefault{NumLayers: n}
		if got := c.Layers(); got != int(n) {
			t.Errorf("NumLayers field %d: Layers = %d", n, got)
		}
		if err := c.ValidateLayers(); (err != nil) != (n == 0) {
			t.Errorf("NumLayers field %d: ValidateLayers: %v", n, err)
		}
	}
}

func TestCodeBlockDimensions_TableA18(t *testing.T) {
	// The SPcod byte holds xcb - 2, and the width is 2^xcb: 0 -> 4 up to
	// 8 -> 1024 (Table A.18). opj_dump reports cblkw=2^5, cblkh=2^4 for the
	// -b 32,16 stream and 2^6 for the default.
	h := specReadHeader(t, opjLossyHeader)
	if w, hh := h.CodingStyle.CodeBlockWidth(), h.CodingStyle.CodeBlockHeight(); w != 32 || hh != 16 {
		t.Errorf("OpenJPEG -b 32,16: code-block %dx%d, want 32x16", w, hh)
	}
	h = specReadHeader(t, opjReversibleROIHeader)
	if w, hh := h.CodingStyle.CodeBlockWidth(), h.CodingStyle.CodeBlockHeight(); w != 64 || hh != 64 {
		t.Errorf("OpenJPEG default: code-block %dx%d, want 64x64", w, hh)
	}
	for _, c := range []struct {
		exp  uint8
		want int
	}{
		{0, 4}, {1, 8}, {2, 16}, {3, 32}, {4, 64}, {5, 128}, {6, 256}, {7, 512}, {8, 1024},
		// Beyond the table. A file can still carry these bytes, and an
		// unclamped shift by 64 or more is zero in Go, which every caller
		// then divides by; they are held at the table's maximum instead.
		{9, 1024}, {62, 1024}, {255, 1024},
	} {
		if got := (CodingStyleDefault{CodeBlockWidthExp: c.exp}).CodeBlockWidth(); got != c.want {
			t.Errorf("exponent %d: CodeBlockWidth = %d, want %d", c.exp, got, c.want)
		}
		if got := (CodingStyleDefault{CodeBlockHeightExp: c.exp}).CodeBlockHeight(); got != c.want {
			t.Errorf("exponent %d: CodeBlockHeight = %d, want %d", c.exp, got, c.want)
		}
	}
}

func TestCalculateDerivedValues_TileGrid(t *testing.T) {
	// B.3: numXtiles = ceil((Xsiz - XTOsiz) / XTsiz), likewise in Y.
	cases := []struct {
		name                       string
		xsiz, ysiz, xtosiz, ytosiz uint32
		xtsiz, ytsiz               uint32
		wantX, wantY               uint32
	}{
		// (200 - 3) / 64 = 3.08 -> 4; (100 - 1) / 48 = 2.06 -> 3.
		{"offset grid", 200, 100, 3, 1, 64, 48, 4, 3},
		// (65 - 1) / 64 = 1 exactly; (65 - 1) / 63 = 1.02 -> 2.
		{"exact fit and one over", 65, 65, 1, 1, 64, 63, 1, 2},
		// One tile larger than the image.
		{"single tile", 13, 11, 0, 0, 1024, 1024, 1, 1},
		// 1x1 tiles: one per sample.
		{"unit tiles", 7, 5, 0, 0, 1, 1, 7, 5},
		// The largest dimensions SIZ can state, in unit tiles: no wrap.
		{"no 32-bit wrap", 4294967295, 4294967295, 0, 0, 1, 2, 4294967295, 2147483648},
	}
	for _, c := range cases {
		h := &Header{
			ImageWidth: c.xsiz, ImageHeight: c.ysiz,
			TileXOffset: c.xtosiz, TileYOffset: c.ytosiz,
			TileWidth: c.xtsiz, TileHeight: c.ytsiz,
		}
		h.CalculateDerivedValues()
		if h.NumTilesX != c.wantX || h.NumTilesY != c.wantY {
			t.Errorf("%s: tile grid %dx%d, want %dx%d", c.name, h.NumTilesX, h.NumTilesY, c.wantX, c.wantY)
		}
	}
	// opj_dump reports tw=2, th=2 for the tiled OpenJPEG stream:
	// (18 - 2) / 8 = 2 and (14 - 1) / 8 = 1.6 -> 2.
	if h := specReadHeader(t, opjLossyHeader); h.NumTilesX != 2 || h.NumTilesY != 2 {
		t.Errorf("OpenJPEG -t 8,8 -T 2,1: tile grid %dx%d, want 2x2", h.NumTilesX, h.NumTilesY)
	}
}

// TestCalculateDerivedValues_Malformed covers headers that cannot describe a
// tile grid. The derived counts are computed before validation runs, so they
// must come out as zero rather than as a division by zero or as the four
// billion a wrapped subtraction yields, and Validate must then say what is
// wrong.
func TestCalculateDerivedValues_Malformed(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(h *Header)
		wantX   uint32
		wantY   uint32
		wantErr string
	}{
		{"zero tile width", func(h *Header) { h.TileWidth = 0 }, 0, 3, "invalid tile dimensions: 0x48"},
		{"zero tile height", func(h *Header) { h.TileHeight = 0 }, 4, 0, "invalid tile dimensions: 64x0"},
		{"tile origin right of the image", func(h *Header) { h.TileXOffset = 201 }, 0, 3,
			"SIZ: tile X offset 201 must not exceed image X offset 7"},
		{"tile origin below the image", func(h *Header) { h.TileYOffset = 101 }, 4, 0,
			"SIZ: tile Y offset 101 must not exceed image Y offset 5"},
	}
	for _, c := range cases {
		h := specValidHeader()
		c.mutate(h)
		h.CalculateDerivedValues()
		if h.NumTilesX != c.wantX || h.NumTilesY != c.wantY {
			t.Errorf("%s: tile grid %dx%d, want %dx%d", c.name, h.NumTilesX, h.NumTilesY, c.wantX, c.wantY)
		}
		err := h.Validate()
		if err == nil || !strings.Contains(err.Error(), c.wantErr) {
			t.Errorf("%s: Validate = %v, want an error containing %q", c.name, err, c.wantErr)
		}
	}
}

// specValidHeader returns a header every field of which is inside the ranges
// of Annex A: a 200x100 reference grid with the image at (7, 5), 64x48 tiles
// anchored at (3, 1), and three components of which two are subsampled.
func specValidHeader() *Header {
	return &Header{
		ImageWidth: 200, ImageHeight: 100,
		ImageXOffset: 7, ImageYOffset: 5,
		TileWidth: 64, TileHeight: 48,
		TileXOffset: 3, TileYOffset: 1,
		NumComponents: 3,
		ComponentInfo: []ComponentInfo{
			{BitDepth: 0x07, SubsamplingX: 1, SubsamplingY: 1},
			{BitDepth: 0x8b, SubsamplingX: 2, SubsamplingY: 1},
			{BitDepth: 0x0f, SubsamplingX: 2, SubsamplingY: 2},
		},
		CodingStyle: CodingStyleDefault{
			CodingStyle:        CodingStylePrecincts,
			ProgressionOrder:   2,
			NumLayers:          5,
			NumDecompositions:  2,
			CodeBlockWidthExp:  4,
			CodeBlockHeightExp: 3,
			WaveletTransform:   1,
			PrecinctSizes:      []PrecinctSize{{6, 7}, {8, 9}, {10, 11}},
		},
		Quantization:          QuantizationDefault{NumGuardBits: 0x40, StepSizes: steps(2)},
		ComponentCodingStyles: map[uint16]CodingStyleComponent{},
		ComponentQuantization: map[uint16]QuantizationComponent{},
	}
}

// steps returns the step sizes of a component of the given decomposition levels:
// one for each of its subbands, with an exponent of 8.
func steps(levels int) []StepSize {
	s := make([]StepSize, 3*levels+1)
	for i := range s {
		s[i].Exponent = 8
	}
	return s
}

// oneComponent reduces the valid header to a single full-resolution component,
// for cases that move the image origin to a coordinate subsampling would leave
// without samples.
func oneComponent(h *Header) {
	h.NumComponents = 1
	h.ComponentInfo = h.ComponentInfo[:1]
}

func TestValidate_FieldRanges(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(h *Header)
		wantErr string // empty: the header is valid and must be accepted
	}{
		{"baseline", func(h *Header) {}, ""},

		// SIZ, A.5.1 and Table A.9.
		{"Xsiz 0", func(h *Header) { h.ImageWidth = 0 }, "invalid image dimensions: 0x100"},
		{"Ysiz 0", func(h *Header) { h.ImageHeight = 0 }, "invalid image dimensions: 200x0"},
		{"Xsiz 2^31 in one tile", func(h *Header) { h.ImageWidth = 1 << 31; h.TileWidth = 1 << 31 },
			"an image that ends at 2147483648x100 on the reference grid (Xsiz and Ysiz), past this library's limit of 2147483647, is not supported"},
		{"Ysiz 2^31 in one tile", func(h *Header) { h.ImageHeight = 1 << 31; h.TileHeight = 1 << 31 },
			"an image that ends at 200x2147483648 on the reference grid (Xsiz and Ysiz), past this library's limit of 2147483647, is not supported"},
		{"Xsiz 2^31-1 in one tile", func(h *Header) { h.ImageWidth = 1<<31 - 1; h.TileWidth = 1<<31 - 1 }, ""},
		{"XOsiz = Xsiz", func(h *Header) { h.ImageXOffset = 200 },
			"SIZ: image X offset 200 must be less than image width 200"},
		{"YOsiz = Ysiz", func(h *Header) { h.ImageYOffset = 100 },
			"SIZ: image Y offset 100 must be less than image height 100"},
		{"XOsiz = Xsiz-1", func(h *Header) { oneComponent(h); h.ImageXOffset = 199; h.TileXOffset = 199 }, ""},
		{"YOsiz = Ysiz-1", func(h *Header) { oneComponent(h); h.ImageYOffset = 99; h.TileYOffset = 99 }, ""},
		{"XTsiz 0", func(h *Header) { h.TileWidth = 0 }, "invalid tile dimensions: 0x48"},
		{"YTsiz 0", func(h *Header) { h.TileHeight = 0 }, "invalid tile dimensions: 64x0"},
		{"XTsiz 2^31", func(h *Header) { h.TileWidth = 1 << 31 }, ""},
		{"YTsiz 2^31", func(h *Header) { h.TileHeight = 1 << 31 }, ""},
		{"XTsiz and YTsiz 2^32-1", func(h *Header) { h.TileWidth, h.TileHeight = 1<<32-1, 1<<32-1 }, ""},
		// XTOsiz <= XOsiz and XTOsiz + XTsiz > XOsiz: the first tile must
		// contain the image origin.
		{"XTOsiz = XOsiz", func(h *Header) { h.TileXOffset = 7 }, ""},
		{"XTOsiz > XOsiz", func(h *Header) { h.TileXOffset = 8 },
			"SIZ: tile X offset 8 must not exceed image X offset 7"},
		{"YTOsiz = YOsiz", func(h *Header) { h.TileYOffset = 5 }, ""},
		{"YTOsiz > YOsiz", func(h *Header) { h.TileYOffset = 6 },
			"SIZ: tile Y offset 6 must not exceed image Y offset 5"},
		{"XTOsiz+XTsiz = XOsiz+1", func(h *Header) { h.ImageXOffset = 66 }, ""}, // 3 + 64 = 67 > 66
		{"XTOsiz+XTsiz = XOsiz", func(h *Header) { h.ImageXOffset = 67 },
			"SIZ: tile X offset 3 plus tile width 64 must exceed image X offset 67"},
		{"YTOsiz+YTsiz = YOsiz+1", func(h *Header) { h.ImageYOffset = 48 }, ""}, // 1 + 48 = 49 > 48
		{"YTOsiz+YTsiz = YOsiz", func(h *Header) { h.ImageYOffset = 49 },
			"SIZ: tile Y offset 1 plus tile height 48 must exceed image Y offset 49"},
		// Isot is 16 bits with 65535 reserved, so 65535 tiles is the most a
		// codestream can number (A.4.2). 255 * 257 = 65535; 256 * 256 =
		// 65536.
		{"65535 tiles", func(h *Header) {
			oneComponent(h)
			h.ImageWidth, h.ImageHeight = 255, 257
			h.ImageXOffset, h.ImageYOffset, h.TileXOffset, h.TileYOffset = 0, 0, 0, 0
			h.TileWidth, h.TileHeight = 1, 1
		}, ""},
		{"65536 tiles", func(h *Header) {
			oneComponent(h)
			h.ImageWidth, h.ImageHeight = 256, 256
			h.ImageXOffset, h.ImageYOffset, h.TileXOffset, h.TileYOffset = 0, 0, 0, 0
			h.TileWidth, h.TileHeight = 1, 1
		}, "SIZ: tile grid 256x256 exceeds the 65535 tile limit"},
		{"65536 tiles in one row", func(h *Header) {
			oneComponent(h)
			h.ImageWidth, h.ImageHeight = 65536, 1
			h.ImageXOffset, h.ImageYOffset, h.TileXOffset, h.TileYOffset = 0, 0, 0, 0
			h.TileWidth, h.TileHeight = 1, 1
		}, "SIZ: tile grid 65536x1 exceeds the 65535 tile limit"},
		{"65536 tiles in one column", func(h *Header) {
			oneComponent(h)
			h.ImageWidth, h.ImageHeight = 1, 65536
			h.ImageXOffset, h.ImageYOffset, h.TileXOffset, h.TileYOffset = 0, 0, 0, 0
			h.TileWidth, h.TileHeight = 1, 1
		}, "SIZ: tile grid 1x65536 exceeds the 65535 tile limit"},
		// Csiz is 1 to 16384.
		{"Csiz 0", func(h *Header) { h.NumComponents = 0; h.ComponentInfo = nil },
			"invalid number of components: 0"},
		{"Csiz 16384", func(h *Header) {
			h.NumComponents = 16384
			h.ComponentInfo = make([]ComponentInfo, 16384)
			for i := range h.ComponentInfo {
				h.ComponentInfo[i] = ComponentInfo{BitDepth: 7, SubsamplingX: 1, SubsamplingY: 1}
			}
		}, ""},
		{"Csiz 16385", func(h *Header) { h.NumComponents = 16385 }, "invalid number of components: 16385"},
		{"component records short of Csiz", func(h *Header) { h.ComponentInfo = h.ComponentInfo[:2] },
			"component info mismatch: expected 3, got 2"},
		// XRsiz and YRsiz are 1 to 255.
		{"XRsiz 0", func(h *Header) { h.ComponentInfo[1].SubsamplingX = 0 },
			"component 1: invalid subsampling: 0x1"},
		{"YRsiz 0", func(h *Header) { h.ComponentInfo[2].SubsamplingY = 0 },
			"component 2: invalid subsampling: 2x0"},
		// Sampled at multiples of 255 only: with the image origin at 0 that is
		// column 0, one sample per row.
		{"XRsiz 255", func(h *Header) {
			h.ImageXOffset, h.TileXOffset = 0, 0
			h.ComponentInfo[1].SubsamplingX = 255
		}, ""},
		// Ssiz: 1 to 38 bits (Table A.11). The low seven bits hold depth - 1.
		{"38 bits", func(h *Header) { h.ComponentInfo[0].BitDepth = 37 }, ""},
		{"38 bits signed", func(h *Header) { h.ComponentInfo[0].BitDepth = 0x80 | 37 }, ""},
		{"39 bits", func(h *Header) { h.ComponentInfo[0].BitDepth = 38 }, "component 0: invalid precision: 39"},
		{"39 bits signed", func(h *Header) { h.ComponentInfo[2].BitDepth = 0x80 | 38 },
			"component 2: invalid precision: 39"},
		// The image area [199, 200) holds only the odd column 199, which a
		// component subsampled by two does not sample: ceil(199/2) =
		// ceil(200/2) = 100.
		{"no samples in X", func(h *Header) { h.ImageXOffset = 199; h.TileXOffset = 199 },
			"component 1: subsampling 2 leaves an empty sample grid in X"},
		{"no samples in Y", func(h *Header) { h.ImageYOffset = 99; h.TileYOffset = 99 },
			"component 2: subsampling 2 leaves an empty sample grid in Y"},

		// COD, A.6.1.
		{"NL 32", func(h *Header) {
			h.CodingStyle.NumDecompositions = 32
			h.Quantization.StepSizes = steps(32)
		}, ""},
		{"NL 33", func(h *Header) { h.CodingStyle.NumDecompositions = 33 },
			"COD: 33 decomposition levels exceeds the 32 limit"},
		// Table A.18: xcb and ycb from 2 to 10, and xcb + ycb <= 12. The
		// fields hold xcb - 2 and ycb - 2.
		{"code-block 1024x4", func(h *Header) { h.CodingStyle.CodeBlockWidthExp, h.CodingStyle.CodeBlockHeightExp = 8, 0 }, ""},
		{"code-block 4x1024", func(h *Header) { h.CodingStyle.CodeBlockWidthExp, h.CodingStyle.CodeBlockHeightExp = 0, 8 }, ""},
		{"code-block 64x64", func(h *Header) { h.CodingStyle.CodeBlockWidthExp, h.CodingStyle.CodeBlockHeightExp = 4, 4 }, ""},
		{"code-block width 2048", func(h *Header) { h.CodingStyle.CodeBlockWidthExp, h.CodingStyle.CodeBlockHeightExp = 9, 0 },
			"COD: code-block width exponent 9 exceeds the 8 limit"},
		{"code-block height 2048", func(h *Header) { h.CodingStyle.CodeBlockWidthExp, h.CodingStyle.CodeBlockHeightExp = 0, 9 },
			"COD: code-block height exponent 9 exceeds the 8 limit"},
		{"code-block 128x64", func(h *Header) { h.CodingStyle.CodeBlockWidthExp, h.CodingStyle.CodeBlockHeightExp = 5, 4 },
			"COD: code-block 128x64 exceeds the 4096 sample area limit"},
		// Table A.16: progression orders 0 to 4.
		{"progression 4", func(h *Header) { h.CodingStyle.ProgressionOrder = 4 }, ""},
		{"progression 5", func(h *Header) { h.CodingStyle.ProgressionOrder = 5 },
			"COD: progression order 5 is not defined (max 4)"},
		// Table A.21: PPx and PPy are four bits each, and may be zero only
		// for the resolution holding the LL band alone.
		{"precinct 1x1 at resolution 0", func(h *Header) { h.CodingStyle.PrecinctSizes[0] = PrecinctSize{0, 0} }, ""},
		{"PPx 0 at resolution 1", func(h *Header) { h.CodingStyle.PrecinctSizes[1] = PrecinctSize{0, 9} },
			"COD: precinct 1 has a zero exponent, which is only legal at resolution 0"},
		{"PPy 0 at resolution 2", func(h *Header) { h.CodingStyle.PrecinctSizes[2] = PrecinctSize{10, 0} },
			"COD: precinct 2 has a zero exponent, which is only legal at resolution 0"},
		{"PPx 16", func(h *Header) { h.CodingStyle.PrecinctSizes[1] = PrecinctSize{16, 9} },
			"COD: precinct 1 exponent 16/9 exceeds the 15 limit"},
		{"PPy 16", func(h *Header) { h.CodingStyle.PrecinctSizes[0] = PrecinctSize{6, 16} },
			"COD: precinct 0 exponent 6/16 exceeds the 15 limit"},
		{"34 precinct sizes", func(h *Header) {
			h.CodingStyle.PrecinctSizes = make([]PrecinctSize, 34)
			for i := range h.CodingStyle.PrecinctSizes {
				h.CodingStyle.PrecinctSizes[i] = PrecinctSize{15, 15}
			}
		}, "COD: 34 precinct sizes for at most 33 resolutions"},
		// With Scod bit 0 clear the precincts are the maximum size and the
		// list is not part of the segment, so stale entries mean nothing.
		{"precinct list ignored without the Scod flag", func(h *Header) {
			h.CodingStyle.CodingStyle = 0
			h.CodingStyle.PrecinctSizes[1] = PrecinctSize{0, 0}
		}, ""},

		// COC, A.6.2: Ccoc names a component, 0 to Csiz - 1.
		{"COC for the last component", func(h *Header) {
			h.ComponentCodingStyles[2] = CodingStyleComponent{ComponentIndex: 2, NumDecompositions: 2, CodeBlockWidthExp: 4, CodeBlockHeightExp: 4}
		}, ""},
		{"COC past the last component", func(h *Header) {
			h.ComponentCodingStyles[3] = CodingStyleComponent{ComponentIndex: 3}
		}, "COC: component index 3 is out of range (3 components)"},
		{"COC with NL 33", func(h *Header) {
			h.ComponentCodingStyles[1] = CodingStyleComponent{ComponentIndex: 1, NumDecompositions: 33}
		}, "COC component 1: 33 decomposition levels exceeds the 32 limit"},
		{"COC with a 2048-wide code-block", func(h *Header) {
			h.ComponentCodingStyles[0] = CodingStyleComponent{CodeBlockWidthExp: 9}
		}, "COC component 0: code-block width exponent 9 exceeds the 8 limit"},
		{"COC with a zero precinct exponent above resolution 0", func(h *Header) {
			h.ComponentCodingStyles[1] = CodingStyleComponent{ComponentIndex: 1, CodingStyle: CodingStylePrecincts,
				NumDecompositions: 1, PrecinctSizes: []PrecinctSize{{5, 5}, {0, 5}}}
		}, "COC component 1: precinct 1 has a zero exponent, which is only legal at resolution 0"},

		// QCD and QCC, A.6.4 and A.6.5: styles 0, 1 and 2 (Table A.28).
		{"QCD style 2", func(h *Header) { h.Quantization.QuantizationStyle = 2 }, ""},
		{"QCD style 6", func(h *Header) { h.Quantization.QuantizationStyle = 6 },
			"QCD: quantization style 6 is not defined (max 2)"},
		// A derived exponent is e_0 less a resolution above the first
		// (Equation E-5): 6 levels, 0 at the last. Below 0 it is refused by
		// name, whatever Equation E-2 then makes of it. The exponent of LL is
		// stated, and is held to E-2 as any other that is.
		{"QCD derived down to an exponent of 0", func(h *Header) {
			h.CodingStyle.NumDecompositions = 6
			h.Quantization = QuantizationDefault{QuantizationStyle: 1, NumGuardBits: 7 << 5, StepSizes: []StepSize{{Exponent: 5}}}
		}, ""},
		{"QCD derived below 0", func(h *Header) {
			h.CodingStyle.NumDecompositions = 6
			h.Quantization = QuantizationDefault{QuantizationStyle: 1, NumGuardBits: 7 << 5, StepSizes: []StepSize{{Exponent: 4}}}
		}, "scalar derived quantization with an exponent below 0 (QCD: 4 for LL gives -1 after 6 decomposition levels, " +
			"ISO/IEC 15444-1 Equation E-5) is not supported"},
		{"QCD derived below 0, and M_b with it", func(h *Header) {
			h.CodingStyle.NumDecompositions = 6
			h.Quantization = QuantizationDefault{QuantizationStyle: 1, NumGuardBits: 1 << 5, StepSizes: []StepSize{{Exponent: 4}}}
		}, "scalar derived quantization with an exponent below 0 (QCD: 4 for LL gives -1 after 6 decomposition levels, " +
			"ISO/IEC 15444-1 Equation E-5) is not supported"},
		{"QCD derived to 0, and M_b below it", func(h *Header) {
			h.CodingStyle.NumDecompositions = 6
			h.Quantization = QuantizationDefault{QuantizationStyle: 1, NumGuardBits: 0, StepSizes: []StepSize{{Exponent: 5}}}
		}, "scalar derived quantization with a subband of -1 magnitude bit-planes (QCD: 5 for LL and 0 guard bits, " +
			"after 6 decomposition levels, ISO/IEC 15444-1 Equations E-2 and E-5) is not supported"},
		{"QCD derived, and M_b of LL below 0", func(h *Header) {
			h.Quantization = QuantizationDefault{QuantizationStyle: 1, NumGuardBits: 0, StepSizes: []StepSize{{Exponent: 0}}}
		}, "QCD: 0 guard bits and an exponent of 0 give subband 0 -1 magnitude bit-planes"},
		{"QCC for the last component", func(h *Header) {
			h.ComponentQuantization[2] = QuantizationComponent{ComponentIndex: 2, QuantizationStyle: 2, StepSizes: steps(2)}
		}, ""},
		{"QCC past the last component", func(h *Header) {
			h.ComponentQuantization[3] = QuantizationComponent{ComponentIndex: 3}
		}, "QCC: component index 3 is out of range (3 components)"},
		{"QCC style 6", func(h *Header) {
			h.ComponentQuantization[1] = QuantizationComponent{ComponentIndex: 1, QuantizationStyle: 6}
		}, "QCC component 1: quantization style 6 is not defined (max 2)"},

		// NLT, ISO/IEC 15444-2 A.3.10: Cnlt names a component or is 65535 for
		// all of them; BDnlt is coded like Ssiz, and of type 3 is the Ssiz of
		// each component the segment is for (K.2.3). The components are 0x07,
		// 0x8b and 0x0f.
		{"NLT for the last component", func(h *Header) {
			h.NLTMarkers = []NLTMarker{{ComponentIndex: 2, BitDepth: 0x0f, TransformType: 3}}
		}, ""},
		{"NLT for all components", func(h *Header) {
			for c := range h.ComponentInfo {
				h.ComponentInfo[c].BitDepth = 0x9f
			}
			h.NLTMarkers = []NLTMarker{{ComponentIndex: 65535, BitDepth: 0x9f, TransformType: 3}}
		}, ""},
		{"NLT of a depth one more", func(h *Header) {
			h.NLTMarkers = []NLTMarker{{ComponentIndex: 1, BitDepth: 0x8c, TransformType: 3}}
		}, "K.2.3 does not allow (component 1: BDnlt 0x8c, Ssiz 0x8b)"},
		{"NLT of the other sign", func(h *Header) {
			h.NLTMarkers = []NLTMarker{{ComponentIndex: 1, BitDepth: 0x0b, TransformType: 3}}
		}, "K.2.3 does not allow (component 1: BDnlt 0x0b, Ssiz 0x8b)"},
		{"NLT for all components, of unlike depths", func(h *Header) {
			h.NLTMarkers = []NLTMarker{{ComponentIndex: 65535, BitDepth: 0x07, TransformType: 3}}
		}, "K.2.3 does not allow (component 1: BDnlt 0x07, Ssiz 0x8b)"},
		{"NLT for all components, and its own for each unlike it", func(h *Header) {
			h.NLTMarkers = []NLTMarker{{65535, 0x07, 3}, {1, 0x8b, 3}, {2, 0x0f, 3}}
		}, ""},
		{"NLT for all components, and none for one unlike it", func(h *Header) {
			h.NLTMarkers = []NLTMarker{{65535, 0x07, 3}, {1, 0x8b, 3}, {2, 0x9f, 0}}
		}, ""},
		{"two NLT for all components, the last right", func(h *Header) {
			oneComponent(h)
			h.NLTMarkers = []NLTMarker{{65535, 0x9f, 3}, {65535, h.ComponentInfo[0].BitDepth, 3}}
		}, ""},
		{"two NLT for all components, the first right", func(h *Header) {
			oneComponent(h)
			h.NLTMarkers = []NLTMarker{{65535, h.ComponentInfo[0].BitDepth, 3}, {65535, 0x9f, 3}}
		}, "K.2.3 does not allow (component 0: BDnlt 0x9f, "},
		{"two NLT for one component, the last right", func(h *Header) {
			h.NLTMarkers = []NLTMarker{{1, 0x9f, 3}, {1, 0x8b, 3}}
		}, ""},
		{"two NLT for one component, the first right", func(h *Header) {
			h.NLTMarkers = []NLTMarker{{1, 0x8b, 3}, {1, 0x9f, 3}}
		}, "K.2.3 does not allow (component 1: BDnlt 0x9f, Ssiz 0x8b)"},
		{"NLT of another depth under a multiple component transform", func(h *Header) {
			h.Profile = 0x8100
			h.NLTMarkers = []NLTMarker{{ComponentIndex: 1, BitDepth: 0x9f, TransformType: 3}}
		}, ""},
		{"NLT past the last component", func(h *Header) {
			h.NLTMarkers = []NLTMarker{{ComponentIndex: 2, BitDepth: 0x9f}, {ComponentIndex: 3, BitDepth: 0x9f}}
		}, "NLT 1: component index 3 is out of range (3 components)"},
		{"NLT 38 bits", func(h *Header) {
			h.NLTMarkers = []NLTMarker{{ComponentIndex: 0, BitDepth: 0x80 | 37}}
		}, ""},
		{"NLT 39 bits", func(h *Header) {
			h.NLTMarkers = []NLTMarker{{ComponentIndex: 0, BitDepth: 0x80 | 38}}
		}, "NLT 0: sample precision 39 exceeds the 38 limit"},

		// POC, A.6.6. The header has three components and NL = 2, so three
		// resolutions; the end indices are exclusive. Only the progression
		// order is checked. Table A.32 gives REpoc the range RSpoc+1 to 33
		// and CEpoc CSpoc+1 to 255 (or 16384) whatever the image holds: an
		// end past the last resolution or component means all of them, which
		// is how conformance files p0_03, p0_13 and p0_15 write it, and the
		// packet walk clamps it. A range that selects nothing is a
		// progression of no packets, not an invalid header.
		{"POC covering everything", func(h *Header) {
			h.ProgressionOrderChanges = []ProgressionOrderChange{
				{ResolutionStart: 0, ComponentStart: 0, LayerEnd: 5, ResolutionEnd: 3, ComponentEnd: 3, ProgressionOrder: 4}}
		}, ""},
		{"POC progression 5", func(h *Header) {
			h.ProgressionOrderChanges = []ProgressionOrderChange{{ResolutionEnd: 3, ComponentEnd: 3, ProgressionOrder: 5}}
		}, "POC 0: progression order 5 is not defined (max 4)"},
		{"POC progression 5 in a later entry", func(h *Header) {
			h.ProgressionOrderChanges = []ProgressionOrderChange{
				{ResolutionEnd: 3, ComponentEnd: 3}, {ResolutionEnd: 3, ComponentEnd: 3, ProgressionOrder: 5}}
		}, "POC 1: progression order 5 is not defined (max 4)"},
		{"POC ends at the largest values the fields allow", func(h *Header) {
			h.ProgressionOrderChanges = []ProgressionOrderChange{{ResolutionEnd: 33, ComponentEnd: 255, LayerEnd: 65535}}
		}, ""},
		{"POC component end past the last component", func(h *Header) {
			h.ProgressionOrderChanges = []ProgressionOrderChange{
				{ResolutionEnd: 3, ComponentEnd: 3}, {ResolutionEnd: 3, ComponentEnd: 4}}
		}, ""},
		{"POC resolution end past the last resolution", func(h *Header) {
			h.ProgressionOrderChanges = []ProgressionOrderChange{{ResolutionEnd: 4, ComponentEnd: 3}}
		}, ""},
		{"POC component start past its end", func(h *Header) {
			h.ProgressionOrderChanges = []ProgressionOrderChange{{ResolutionEnd: 3, ComponentStart: 4, ComponentEnd: 3}}
		}, ""},
		{"POC resolution start past its end", func(h *Header) {
			h.ProgressionOrderChanges = []ProgressionOrderChange{{ResolutionStart: 4, ResolutionEnd: 3, ComponentEnd: 3}}
		}, ""},
	}
	for _, c := range cases {
		h := specValidHeader()
		c.mutate(h)
		err := h.Validate()
		switch {
		case c.wantErr == "" && err != nil:
			t.Errorf("%s: Validate = %v, want the header accepted", c.name, err)
		case c.wantErr != "" && err == nil:
			t.Errorf("%s: Validate accepted the header, want an error containing %q", c.name, c.wantErr)
		case c.wantErr != "" && !strings.Contains(err.Error(), c.wantErr):
			t.Errorf("%s: Validate = %q, want an error containing %q", c.name, err, c.wantErr)
		}
	}
}

// TestTheLowestComponentOutOfRangeIsTheOneNamed holds the same for the COC and QCC
// of components the image does not have.
func TestTheLowestComponentOutOfRangeIsTheOneNamed(t *testing.T) {
	h := &Header{NumComponents: 1,
		ComponentCodingStyles: map[uint16]CodingStyleComponent{9: {}, 5: {}, 7: {}},
		ComponentQuantization: map[uint16]QuantizationComponent{8: {}, 4: {}, 6: {}},
	}
	h.CodingStyle.NumLayers = 1
	for i := 0; i < 50; i++ {
		for want, err := range map[string]error{
			"COC: component index 5 ": h.validateCodingStyles(),
			"QCC: component index 4 ": h.validateQuantization(),
		} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("run %d: %v, want an error saying %q", i, err, want)
			}
		}
	}
}

// TestOneBandHasABitPlaneMoreThanItsQCDGives holds BandMb to Equation E-2 for every
// band of no bit-plane but the one OpenJPH codes in one: HT, reversible, with no
// decomposition, one guard bit and an exponent of 0.
func TestOneBandHasABitPlaneMoreThanItsQCDGives(t *testing.T) {
	for _, c := range []struct {
		name            string
		block, levels   uint8
		style, guard    uint8
		exponent, bands int
		want            int
	}{
		{"what OpenJPH writes", CodeBlockHT, 0, QuantizationNone, 1, 0, 1, 1},
		{"an exponent of 1", CodeBlockHT, 0, QuantizationNone, 1, 1, 1, 1},
		{"Part 1", 0, 0, QuantizationNone, 1, 0, 1, 0},
		{"a decomposition", CodeBlockHT, 1, QuantizationNone, 1, 0, 4, 0},
		{"irreversible", CodeBlockHT, 0, QuantizationScalarExpounded, 1, 0, 1, 0},
		{"no guard bit", CodeBlockHT, 0, QuantizationNone, 0, 1, 1, 0},
	} {
		h := &Header{}
		h.CodingStyle.CodeBlockStyle, h.CodingStyle.NumDecompositions = c.block, c.levels
		h.Quantization.QuantizationStyle, h.Quantization.NumGuardBits = c.style, c.style|c.guard<<5
		h.Quantization.StepSizes = make([]StepSize, c.bands)
		for i := range h.Quantization.StepSizes {
			h.Quantization.StepSizes[i].Exponent = uint8(c.exponent)
		}
		if got := h.BandMb(0, 0, 0); got != c.want {
			t.Errorf("%s: %d bit-planes, want %d", c.name, got, c.want)
		}
	}
}
