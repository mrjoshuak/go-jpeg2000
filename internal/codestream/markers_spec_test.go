package codestream

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

// Main-header marker segments, checked field by field.
//
// Two kinds of input are used. The first is the start of real codestreams from
// OpenJPEG and OpenJPH (fixtures_spec_test.go), where the expected values are
// what opj_dump printed or what the tables of Annex A give for those bytes.
// The second is segments assembled here by hand from the same tables, one per
// marker, for the fields and field widths no available encoder will write.
//
// Only the main header is covered here. Tile-part headers are in
// tileheader_test.go, read through ParseTilePartHeader as the decoder reads
// them.

func TestMarkerCodes_TableA2(t *testing.T) {
	// ISO/IEC 15444-1 Table A.2 for the first twenty and CAP; ISO/IEC 15444-2
	// Table A.19 for the six extension markers after it.
	cases := []struct {
		marker Marker
		code   uint16
		name   string
	}{
		{SOC, 0xFF4F, "SOC"}, {SOT, 0xFF90, "SOT"}, {SOD, 0xFF93, "SOD"}, {EOC, 0xFFD9, "EOC"},
		{SIZ, 0xFF51, "SIZ"},
		{COD, 0xFF52, "COD"}, {COC, 0xFF53, "COC"}, {RGN, 0xFF5E, "RGN"},
		{QCD, 0xFF5C, "QCD"}, {QCC, 0xFF5D, "QCC"}, {POC, 0xFF5F, "POC"},
		{TLM, 0xFF55, "TLM"}, {PLM, 0xFF57, "PLM"}, {PLT, 0xFF58, "PLT"},
		{PPM, 0xFF60, "PPM"}, {PPT, 0xFF61, "PPT"},
		{SOP, 0xFF91, "SOP"}, {EPH, 0xFF92, "EPH"},
		{CRG, 0xFF63, "CRG"}, {COM, 0xFF64, "COM"},
		{CAP, 0xFF50, "CAP"}, {PRF, 0xFF56, "PRF"}, {CPF, 0xFF59, "CPF"},
		{ADS, 0xFF73, "ADS"}, {MCT, 0xFF74, "MCT"}, {MCC, 0xFF75, "MCC"},
		{NLT, 0xFF76, "NLT"}, {MCO, 0xFF77, "MCO"}, {CBD, 0xFF78, "CBD"},
	}
	for _, c := range cases {
		if uint16(c.marker) != c.code {
			t.Errorf("%s = %#04x, want %#04x", c.name, uint16(c.marker), c.code)
		}
		if got := Marker(c.code).String(); got != c.name {
			t.Errorf("Marker(%#04x).String() = %q, want %q", c.code, got, c.name)
		}
	}
	for _, c := range cases {
		if got, want := c.marker.IsDelimiter(), c.marker == SOC || c.marker == SOD || c.marker == EOC || c.marker == EPH; got != want {
			t.Errorf("%s: IsDelimiter = %v", c.name, got)
		}
	}
	// 0xFF30 to 0xFF3F are reserved markers without a segment (A.1); none has
	// a name here.
	if got := Marker(0xFF30).String(); got != "UNKNOWN" {
		t.Errorf("Marker(0xff30).String() = %q, want UNKNOWN", got)
	}
}

func TestMainHeader_OpenJPEGLossy(t *testing.T) {
	h := specReadHeader(t, opjLossyHeader)

	// SIZ. opj_dump: x0=5, y0=3, x1=18, y1=14; tx0=2, ty0=1, tdx=8, tdy=8;
	// tw=2, th=2; three components, dx=1 dy=1 prec=8 sgnd=0.
	want := Header{
		Profile:    0,
		ImageWidth: 18, ImageHeight: 14,
		ImageXOffset: 5, ImageYOffset: 3,
		TileWidth: 8, TileHeight: 8,
		TileXOffset: 2, TileYOffset: 1,
		NumComponents: 3,
		NumTilesX:     2, NumTilesY: 2,
	}
	if h.Profile != want.Profile || h.ImageWidth != want.ImageWidth || h.ImageHeight != want.ImageHeight ||
		h.ImageXOffset != want.ImageXOffset || h.ImageYOffset != want.ImageYOffset ||
		h.TileWidth != want.TileWidth || h.TileHeight != want.TileHeight ||
		h.TileXOffset != want.TileXOffset || h.TileYOffset != want.TileYOffset ||
		h.NumComponents != want.NumComponents || h.NumTilesX != want.NumTilesX || h.NumTilesY != want.NumTilesY {
		t.Errorf("SIZ fields = %+v\nwant Xsiz=18 Ysiz=14 XOsiz=5 YOsiz=3 XTsiz=8 YTsiz=8 XTOsiz=2 YTOsiz=1 Csiz=3 tiles 2x2", *h)
	}
	wantComps := []ComponentInfo{{7, 1, 1}, {7, 1, 1}, {7, 1, 1}}
	if !reflect.DeepEqual(h.ComponentInfo, wantComps) {
		t.Errorf("ComponentInfo = %+v, want %+v", h.ComponentInfo, wantComps)
	}
	for i, c := range h.ComponentInfo {
		if c.Precision() != 8 || c.IsSigned() {
			t.Errorf("component %d: precision %d signed %v, want 8 unsigned", i, c.Precision(), c.IsSigned())
		}
	}

	// COD. opj_dump: csty=0x7, prg=0x2, numlayers=3, mct=1, numresolutions=3,
	// cblkw=2^5, cblkh=2^4, cblksty=0x8, qmfbid=0 (the 9/7 filter),
	// precinct sizes (4,4) (5,5) (6,6) as exponents.
	wantCOD := CodingStyleDefault{
		CodingStyle:         0x07,
		ProgressionOrder:    2,
		NumLayers:           3,
		MultipleComponentXf: 1,
		NumDecompositions:   2,
		CodeBlockWidthExp:   3, // xcb - 2
		CodeBlockHeightExp:  2, // ycb - 2
		CodeBlockStyle:      0x08,
		WaveletTransform:    0,
		PrecinctSizes:       []PrecinctSize{{4, 4}, {5, 5}, {6, 6}},
	}
	if !reflect.DeepEqual(h.CodingStyle, wantCOD) {
		t.Errorf("COD = %+v\nwant  %+v", h.CodingStyle, wantCOD)
	}
	if h.CodingStyle.NumResolutions() != 3 || h.CodingStyle.IsReversible() {
		t.Errorf("NumResolutions = %d, IsReversible = %v; want 3, false",
			h.CodingStyle.NumResolutions(), h.CodingStyle.IsReversible())
	}

	// QCD. opj_dump: qntsty=2, numgbits=2,
	// stepsizes (m,e)=(1874,11) (5,10) (5,10) (71,10) (2003,10) (2003,10) (1890,10).
	wantSteps := []StepSize{
		{Mantissa: 1874, Exponent: 11},
		{Mantissa: 5, Exponent: 10}, {Mantissa: 5, Exponent: 10}, {Mantissa: 71, Exponent: 10},
		{Mantissa: 2003, Exponent: 10}, {Mantissa: 2003, Exponent: 10}, {Mantissa: 1890, Exponent: 10},
	}
	if h.Quantization.Style() != 2 || h.Quantization.GuardBits() != 2 {
		t.Errorf("QCD style %d guard bits %d, want 2 and 2", h.Quantization.Style(), h.Quantization.GuardBits())
	}
	if !reflect.DeepEqual(h.Quantization.StepSizes, wantSteps) {
		t.Errorf("QCD step sizes = %+v\nwant %+v", h.Quantization.StepSizes, wantSteps)
	}

	// TLM, written with -TLM. Stlm = 0x50: one-byte tile index, four-byte
	// length. opj_dump places the four tile-parts at 123, 466, 876, 1273 and
	// the end at 1728, so their lengths are 343, 410, 397 and 455.
	wantTLM := []TileLength{{0, 343}, {1, 410}, {2, 397}, {3, 455}}
	if !reflect.DeepEqual(h.TileLengths, wantTLM) {
		t.Errorf("TLM = %+v, want %+v", h.TileLengths, wantTLM)
	}

	// COM, written with -C hand.
	if h.Comment != "hand" || h.CommentType != CommentLatin9 {
		t.Errorf("COM = %q type %d, want %q type 1", h.Comment, h.CommentType, "hand")
	}

	// Nothing else was in the header.
	if declaresHT(h) || h.Capabilities != nil || len(h.NLTMarkers) != 0 || len(h.ROIShift) != 0 ||
		len(h.ComponentCodingStyles) != 0 || len(h.ComponentQuantization) != 0 ||
		len(h.ProgressionOrderChanges) != 0 {
		t.Errorf("header carries markers the stream does not have: %+v", *h)
	}
}

func TestMainHeader_OpenJPEGReversibleROI(t *testing.T) {
	h := specReadHeader(t, opjReversibleROIHeader)

	if h.ImageWidth != 13 || h.ImageHeight != 11 || h.ImageXOffset != 0 || h.ImageYOffset != 0 ||
		h.TileWidth != 13 || h.TileHeight != 11 || h.TileXOffset != 0 || h.TileYOffset != 0 ||
		h.NumComponents != 3 || h.NumTilesX != 1 || h.NumTilesY != 1 {
		t.Errorf("SIZ fields = %+v\nwant a 13x11 three-component image in one 13x11 tile at the origin", *h)
	}

	// opj_dump: csty=0, prg=0, numlayers=1, mct=1, numresolutions=3,
	// cblkw=2^6, cblkh=2^6, cblksty=0, qmfbid=1 (the 5/3 filter).
	wantCOD := CodingStyleDefault{
		NumLayers:           1,
		MultipleComponentXf: 1,
		NumDecompositions:   2,
		CodeBlockWidthExp:   4,
		CodeBlockHeightExp:  4,
		WaveletTransform:    1,
	}
	if !reflect.DeepEqual(h.CodingStyle, wantCOD) {
		t.Errorf("COD = %+v\nwant  %+v", h.CodingStyle, wantCOD)
	}
	if !h.CodingStyle.IsReversible() {
		t.Error("IsReversible = false for a stream opj_dump reports as qmfbid=1")
	}

	// opj_dump: qntsty=0, numgbits=2,
	// stepsizes (m,e)=(0,8) (0,9) (0,9) (0,10) (0,9) (0,9) (0,10).
	wantSteps := []StepSize{
		{Exponent: 8},
		{Exponent: 9}, {Exponent: 9}, {Exponent: 10},
		{Exponent: 9}, {Exponent: 9}, {Exponent: 10},
	}
	if h.Quantization.Style() != 0 || h.Quantization.GuardBits() != 2 {
		t.Errorf("QCD style %d guard bits %d, want 0 and 2", h.Quantization.Style(), h.Quantization.GuardBits())
	}
	if !reflect.DeepEqual(h.Quantization.StepSizes, wantSteps) {
		t.Errorf("QCD step sizes = %+v\nwant %+v", h.Quantization.StepSizes, wantSteps)
	}

	// RGN, written with -ROI c=1,U=5. opj_dump: roishift=5 for component 1
	// and 0 for the other two.
	if want := []uint8{0, 5, 0}; !reflect.DeepEqual(h.ROIShift, want) {
		t.Errorf("ROIShift = %v, want %v", h.ROIShift, want)
	}

	if want := "Created by OpenJPEG version 2.5.4"; h.Comment != want || h.CommentType != CommentLatin9 {
		t.Errorf("COM = %q type %d, want %q type 1", h.Comment, h.CommentType, want)
	}
}

func TestMainHeader_OpenJPH(t *testing.T) {
	// The binary32 stream: CAP, an HT code-block style, and one NLT segment
	// for all components.
	h := specReadHeader(t, ojphReversibleFloatHeader)
	if h.Profile != 0xc200 || h.ImageWidth != 13 || h.ImageHeight != 11 || h.NumComponents != 1 {
		t.Errorf("SIZ: Rsiz %#x, %dx%d, %d components; want 0xc200, 13x11, 1",
			h.Profile, h.ImageWidth, h.ImageHeight, h.NumComponents)
	}
	if c := h.ComponentInfo[0]; c != (ComponentInfo{0x9f, 1, 1}) || c.Precision() != 32 || !c.IsSigned() {
		t.Errorf("component 0 = %+v precision %d signed %v, want Ssiz 0x9f: 32 bits signed", c, c.Precision(), c.IsSigned())
	}
	if h.Capabilities == nil || h.Capabilities.Pcap != 0x00020000 ||
		!reflect.DeepEqual(h.Capabilities.CCAPi, []uint16{0x0015}) {
		t.Errorf("CAP = %+v, want Pcap 0x00020000 and one Ccap 0x0015", h.Capabilities)
	}
	if !declaresHT(h) {
		t.Error("the header does not declare HT for a stream whose Pcap has bit 15, Part 15, set")
	}
	wantCOD := CodingStyleDefault{
		ProgressionOrder:   2,
		NumLayers:          1,
		NumDecompositions:  2,
		CodeBlockWidthExp:  4,
		CodeBlockHeightExp: 4,
		CodeBlockStyle:     0x40,
		WaveletTransform:   1,
	}
	if !reflect.DeepEqual(h.CodingStyle, wantCOD) {
		t.Errorf("COD = %+v\nwant  %+v", h.CodingStyle, wantCOD)
	}
	wantSteps := []StepSize{
		{Exponent: 30},
		{Exponent: 31}, {Exponent: 31}, {Exponent: 31},
		{Exponent: 30}, {Exponent: 30}, {Exponent: 30},
	}
	if h.Quantization.Style() != 0 || h.Quantization.GuardBits() != 4 ||
		!reflect.DeepEqual(h.Quantization.StepSizes, wantSteps) {
		t.Errorf("QCD style %d guard bits %d steps %+v\nwant 0, 4, %+v",
			h.Quantization.Style(), h.Quantization.GuardBits(), h.Quantization.StepSizes, wantSteps)
	}
	wantNLT := []NLTMarker{{ComponentIndex: 0xffff, BitDepth: 0x9f, TransformType: 3}}
	if !reflect.DeepEqual(h.NLTMarkers, wantNLT) {
		t.Errorf("NLT = %+v, want %+v", h.NLTMarkers, wantNLT)
	}
	if !h.HasNLT(0) {
		t.Error("HasNLT(0) = false with an NLT segment for all components")
	}
	if want := "OpenJPH Ver 0.33.0."; h.Comment != want {
		t.Errorf("COM = %q, want %q", h.Comment, want)
	}

	// The 16-bit stream: no NLT, a different Ccap.
	h = specReadHeader(t, ojphReversible16Header)
	if h.Profile != 0x4000 {
		t.Errorf("Rsiz = %#x, want 0x4000", h.Profile)
	}
	if c := h.ComponentInfo[0]; c.Precision() != 16 || c.IsSigned() {
		t.Errorf("component 0 precision %d signed %v, want 16 unsigned", c.Precision(), c.IsSigned())
	}
	if h.Capabilities == nil || h.Capabilities.Pcap != 0x00020000 ||
		!reflect.DeepEqual(h.Capabilities.CCAPi, []uint16{0x0009}) {
		t.Errorf("CAP = %+v, want Pcap 0x00020000 and one Ccap 0x0009", h.Capabilities)
	}
	if h.Quantization.GuardBits() != 1 ||
		!reflect.DeepEqual(h.Quantization.StepSizes, []StepSize{{Exponent: 17}, {Exponent: 17}, {Exponent: 17}, {Exponent: 17}}) {
		t.Errorf("QCD guard bits %d steps %+v, want 1 and four exponents of 17",
			h.Quantization.GuardBits(), h.Quantization.StepSizes)
	}
	if len(h.NLTMarkers) != 0 || h.HasNLT(0) {
		t.Errorf("NLT = %+v for a stream without one", h.NLTMarkers)
	}
	if !declaresHT(h) || h.CodingStyle.CodeBlockStyle != 0x40 {
		t.Errorf("declares HT %v, code-block style %#x; want true, 0x40", declaresHT(h), h.CodingStyle.CodeBlockStyle)
	}
}

func TestSIZ_HandAssembled(t *testing.T) {
	// Table A.9. Subsampled and signed components, and a tile grid that does
	// not start at the image origin, none of which the encoders above wrote.
	siz := "ff51 002f" + // SIZ, Lsiz = 38 + 3*3 = 47
		"0002" + // Rsiz = 2
		"000000c8" + // Xsiz = 200
		"00000064" + // Ysiz = 100
		"00000007" + // XOsiz = 7
		"00000005" + // YOsiz = 5
		"00000040" + // XTsiz = 64
		"00000030" + // YTsiz = 48
		"00000003" + // XTOsiz = 3
		"00000001" + // YTOsiz = 1
		"0003" + // Csiz = 3
		"07 01 01" + // 8 bits unsigned, not subsampled
		"8b 02 01" + // 12 bits signed, XRsiz = 2
		"0f 02 03" // 16 bits unsigned, XRsiz = 2, YRsiz = 3
	h := specReadHeader(t, specStream(siz, hexCOD, hexQCD))

	if h.Profile != 2 || h.ImageWidth != 200 || h.ImageHeight != 100 ||
		h.ImageXOffset != 7 || h.ImageYOffset != 5 ||
		h.TileWidth != 64 || h.TileHeight != 48 ||
		h.TileXOffset != 3 || h.TileYOffset != 1 || h.NumComponents != 3 {
		t.Errorf("SIZ fields = %+v", *h)
	}
	// ceil((200 - 3) / 64) = 4, ceil((100 - 1) / 48) = 3.
	if h.NumTilesX != 4 || h.NumTilesY != 3 {
		t.Errorf("tile grid %dx%d, want 4x3", h.NumTilesX, h.NumTilesY)
	}
	want := []struct {
		info   ComponentInfo
		prec   int
		signed bool
	}{
		{ComponentInfo{0x07, 1, 1}, 8, false},
		{ComponentInfo{0x8b, 2, 1}, 12, true},
		{ComponentInfo{0x0f, 2, 3}, 16, false},
	}
	if len(h.ComponentInfo) != 3 {
		t.Fatalf("%d component records, want 3", len(h.ComponentInfo))
	}
	for i, w := range want {
		c := h.ComponentInfo[i]
		if c != w.info || c.Precision() != w.prec || c.IsSigned() != w.signed {
			t.Errorf("component %d = %+v precision %d signed %v, want %+v precision %d signed %v",
				i, c, c.Precision(), c.IsSigned(), w.info, w.prec, w.signed)
		}
	}
}

func TestCOD_HandAssembled(t *testing.T) {
	// Tables A.12 to A.21, with every field given a value different from its
	// neighbours so a swapped pair shows.
	cod := "ff52 000f" + // COD, Lcod = 12 + (NL + 1) = 15
		"07" + // Scod: user-defined precincts, SOP, EPH
		"02" + // progression order 2, RPCL
		"0105" + // 261 layers
		"01" + // multiple component transformation
		"02" + // NL = 2
		"04" + // xcb - 2 = 4
		"03" + // ycb - 2 = 3
		"2a" + // code-block style: reset, vertically causal, segmentation symbols
		"01" + // transformation 1, the 5/3 filter
		"76 98 ba" // PPx in the low nibble, PPy in the high: (6,7) (8,9) (10,11)
	qcd := "ff5c 000a 40 40 48 48 50 48 48 50" // seven subbands for NL = 2
	h := specReadHeader(t, specStream(hexSIZ3, cod, qcd))

	want := CodingStyleDefault{
		CodingStyle:         CodingStylePrecincts | CodingStyleSOP | CodingStyleEPH,
		ProgressionOrder:    uint8(RPCL),
		NumLayers:           261,
		MultipleComponentXf: 1,
		NumDecompositions:   2,
		CodeBlockWidthExp:   4,
		CodeBlockHeightExp:  3,
		CodeBlockStyle:      CodeBlockReset | CodeBlockVerticalCausal | CodeBlockSegmentationSymbols,
		WaveletTransform:    1,
		PrecinctSizes:       []PrecinctSize{{WidthExp: 6, HeightExp: 7}, {WidthExp: 8, HeightExp: 9}, {WidthExp: 10, HeightExp: 11}},
	}
	if !reflect.DeepEqual(h.CodingStyle, want) {
		t.Errorf("COD = %+v\nwant  %+v", h.CodingStyle, want)
	}
	// 2^(4+2) by 2^(3+2).
	if w, hh := h.CodingStyle.CodeBlockWidth(), h.CodingStyle.CodeBlockHeight(); w != 64 || hh != 32 {
		t.Errorf("code-block %dx%d, want 64x32", w, hh)
	}
	if h.CodingStyle.Layers() != 261 || h.CodingStyle.NumResolutions() != 3 || !h.CodingStyle.IsReversible() {
		t.Errorf("Layers %d NumResolutions %d IsReversible %v, want 261, 3, true",
			h.CodingStyle.Layers(), h.CodingStyle.NumResolutions(), h.CodingStyle.IsReversible())
	}

	// Without Scod bit 0 the segment ends after the transformation byte and
	// there are no precinct sizes.
	h = specReadHeader(t, specStream(hexSIZ3, hexCOD, hexQCD))
	if h.CodingStyle.CodingStyle != 0 || h.CodingStyle.PrecinctSizes != nil {
		t.Errorf("COD without precincts: Scod %#x, precinct sizes %+v", h.CodingStyle.CodingStyle, h.CodingStyle.PrecinctSizes)
	}
}

func TestCOC_HandAssembled(t *testing.T) {
	// Tables A.22 and A.23. Ccoc is one byte below 257 components.
	coc := "ff53 0009" + // COC, Lcoc = 9
		"01" + // Ccoc = 1
		"00" + // Scoc: maximum precincts
		"01" + // NL = 1
		"02" + // xcb - 2 = 2
		"05" + // ycb - 2 = 5
		"21" + // code-block style: bypass, segmentation symbols
		"00" // transformation 0, the 9/7 filter
	h := specReadHeader(t, specStream(hexSIZ3, hexCOD, hexQCD, coc))
	want := map[uint16]CodingStyleComponent{1: {
		ComponentIndex:     1,
		NumDecompositions:  1,
		CodeBlockWidthExp:  2,
		CodeBlockHeightExp: 5,
		CodeBlockStyle:     CodeBlockBypass | CodeBlockSegmentationSymbols,
		WaveletTransform:   0,
	}}
	if !reflect.DeepEqual(h.ComponentCodingStyles, want) {
		t.Errorf("COC = %+v\nwant  %+v", h.ComponentCodingStyles, want)
	}

	// Two bytes from 257 components up. Component 256 is the last of 257 and
	// cannot be written in one byte.
	coc = "ff53 000a" + // COC, Lcoc = 10
		"0100" + // Ccoc = 256
		"00" + // Scoc
		"01 03 04 08 01" // NL = 1, xcb - 2 = 3, ycb - 2 = 4, vertically causal, 5/3
	h = specReadHeader(t, specStream(hexSIZ257, hexCOD, hexQCD, coc))
	want = map[uint16]CodingStyleComponent{256: {
		ComponentIndex:     256,
		NumDecompositions:  1,
		CodeBlockWidthExp:  3,
		CodeBlockHeightExp: 4,
		CodeBlockStyle:     CodeBlockVerticalCausal,
		WaveletTransform:   1,
	}}
	if !reflect.DeepEqual(h.ComponentCodingStyles, want) {
		t.Errorf("COC with 257 components = %+v\nwant  %+v", h.ComponentCodingStyles, want)
	}
}

// TestCOC_UserDefinedPrecincts checks a COC segment that carries precinct
// sizes. Table A.22 gives its length: Lcoc = 9 + (NL + 1) below 257
// components and 10 + (NL + 1) from 257 up, that is the nine or ten bytes of
// Lcoc, Ccoc, Scoc and the five SPcoc parameters, then one byte per
// resolution.
//
// A COM segment follows so that a reader which consumes the wrong number of
// bytes is caught by what it does to the next marker.
func TestCOC_UserDefinedPrecincts(t *testing.T) {
	com := "ff64 0009 0001 6166746572" // COM, Lcom = 9, Latin-1, "after"

	coc := "ff53 000b" + // COC, Lcoc = 9 + 2 = 11
		"02" + // Ccoc = 2
		"01" + // Scoc: user-defined precincts
		"01" + // NL = 1, so two resolutions
		"03 04 00 01" + // xcb - 2, ycb - 2, style, 5/3
		"43" + // resolution 0: PPx = 3, PPy = 4
		"65" // resolution 1: PPx = 5, PPy = 6
	h, err := NewParser(bytes.NewReader(specStream(hexSIZ3, hexCOD, hexQCD, coc, com))).ReadHeader()
	if err != nil {
		t.Fatalf("ReadHeader: %v", err)
	}
	want := map[uint16]CodingStyleComponent{2: {
		ComponentIndex:     2,
		CodingStyle:        CodingStylePrecincts,
		NumDecompositions:  1,
		CodeBlockWidthExp:  3,
		CodeBlockHeightExp: 4,
		WaveletTransform:   1,
		PrecinctSizes:      []PrecinctSize{{WidthExp: 3, HeightExp: 4}, {WidthExp: 5, HeightExp: 6}},
	}}
	if !reflect.DeepEqual(h.ComponentCodingStyles, want) {
		t.Errorf("COC = %+v\nwant  %+v", h.ComponentCodingStyles, want)
	}
	if h.Comment != "after" {
		t.Errorf("the COM segment after COC read as %q, want %q", h.Comment, "after")
	}

	coc = "ff53 000c" + // COC, Lcoc = 10 + 2 = 12
		"0100" + // Ccoc = 256
		"01" + // Scoc: user-defined precincts
		"01 03 04 00 01" +
		"43 65"
	h, err = NewParser(bytes.NewReader(specStream(hexSIZ257, hexCOD, hexQCD, coc, com))).ReadHeader()
	if err != nil {
		t.Fatalf("ReadHeader with 257 components: %v", err)
	}
	want = map[uint16]CodingStyleComponent{256: {
		ComponentIndex:     256,
		CodingStyle:        CodingStylePrecincts,
		NumDecompositions:  1,
		CodeBlockWidthExp:  3,
		CodeBlockHeightExp: 4,
		WaveletTransform:   1,
		PrecinctSizes:      []PrecinctSize{{WidthExp: 3, HeightExp: 4}, {WidthExp: 5, HeightExp: 6}},
	}}
	if !reflect.DeepEqual(h.ComponentCodingStyles, want) {
		t.Errorf("COC with 257 components = %+v\nwant  %+v", h.ComponentCodingStyles, want)
	}
	if h.Comment != "after" {
		t.Errorf("with 257 components the COM segment after COC read as %q, want %q", h.Comment, "after")
	}
}

func TestQCD_HandAssembled(t *testing.T) {
	// Tables A.27 to A.30. Sqcd holds the guard bits in its top three bits
	// and the style in its low five. An entry is one byte with the exponent
	// in its top five bits when there is no quantization, and sixteen bits
	// with the exponent in the top five and the mantissa in the low eleven
	// otherwise.
	cases := []struct {
		name      string
		cod, qcd  string
		wantStyle uint8
		wantGuard int
		wantSteps []StepSize
	}{
		{
			name:      "no quantization",
			cod:       hexCOD,
			qcd:       "ff5c 0007 e0 08 10 18 f8", // Lqcd = 3 + 4; G = 7; 1, 2, 3, 31
			wantStyle: 0, wantGuard: 7,
			wantSteps: []StepSize{{Exponent: 1}, {Exponent: 2}, {Exponent: 3}, {Exponent: 31}},
		},
		{
			name:      "scalar derived",
			cod:       "ff52 000c 00 00 0001 00 03 04 04 00 00", // NL = 3, 9/7
			qcd:       "ff5c 0005 41 6a00",                      // Lqcd = 5; G = 2; 0x6a00 = 13 << 11 | 0x200
			wantStyle: 1, wantGuard: 2,
			wantSteps: []StepSize{{Exponent: 13, Mantissa: 0x200}},
		},
		{
			name: "scalar expounded",
			cod:  "ff52 000c 00 00 0001 00 01 04 04 00 00", // NL = 1, 9/7
			// Lqcd = 3 + 2*4; G = 3. 0x7123 = 14 << 11 | 0x123,
			// 0x6c56 = 13 << 11 | 0x456, 0x6fff = 13 << 11 | 0x7ff,
			// 0x0800 = 1 << 11 | 0.
			qcd:       "ff5c 000b 62 7123 6c56 6fff 0800",
			wantStyle: 2, wantGuard: 3,
			wantSteps: []StepSize{
				{Exponent: 14, Mantissa: 0x123}, {Exponent: 13, Mantissa: 0x456},
				{Exponent: 13, Mantissa: 0x7ff}, {Exponent: 1, Mantissa: 0},
			},
		},
		{
			name:      "scalar expounded, extreme fields",
			cod:       "ff52 000c 00 00 0001 00 00 04 04 00 00", // NL = 0: one subband
			qcd:       "ff5c 0005 02 ffff",                      // G = 0; eps = 31, mu = 2047
			wantStyle: 2, wantGuard: 0,
			wantSteps: []StepSize{{Exponent: 31, Mantissa: 2047}},
		},
	}
	for _, c := range cases {
		h := specReadHeader(t, specStream(hexSIZ1, c.cod, c.qcd))
		q := h.Quantization
		if q.Style() != c.wantStyle || q.QuantizationStyle != c.wantStyle || q.GuardBits() != c.wantGuard {
			t.Errorf("%s: style %d (field %d) guard bits %d, want style %d guard bits %d",
				c.name, q.Style(), q.QuantizationStyle, q.GuardBits(), c.wantStyle, c.wantGuard)
		}
		if !reflect.DeepEqual(q.StepSizes, c.wantSteps) {
			t.Errorf("%s: step sizes %+v, want %+v", c.name, q.StepSizes, c.wantSteps)
		}
	}
}

func TestQCC_HandAssembled(t *testing.T) {
	// Table A.31: as QCD, with Cqcc before Sqcc: one byte below 257
	// components, two from 257 up.
	cases := []struct {
		name string
		siz  string
		qcc  string
		want QuantizationComponent
	}{
		{
			name: "no quantization",
			siz:  hexSIZ3,
			qcc:  "ff5d 0008 01 20 50 58 58 60", // Lqcc = 4 + 4; Cqcc = 1; G = 1; 10, 11, 11, 12
			want: QuantizationComponent{ComponentIndex: 1, QuantizationStyle: 0, NumGuardBits: 0x20,
				StepSizes: []StepSize{{Exponent: 10}, {Exponent: 11}, {Exponent: 11}, {Exponent: 12}}},
		},
		{
			name: "scalar derived",
			siz:  hexSIZ3,
			qcc:  "ff5d 0006 02 41 7155", // Lqcc = 4 + 2; Cqcc = 2; G = 2; 0x7155 = 14 << 11 | 0x155
			want: QuantizationComponent{ComponentIndex: 2, QuantizationStyle: 1, NumGuardBits: 0x41,
				StepSizes: []StepSize{{Exponent: 14, Mantissa: 0x155}}},
		},
		{
			name: "scalar expounded",
			siz:  hexSIZ3,
			// Lqcc = 4 + 2*4; Cqcc = 0; G = 4. 0x4801 = 9 << 11 | 1, 0x5002 =
			// 10 << 11 | 2, 0x5803 = 11 << 11 | 3, 0x6004 = 12 << 11 | 4.
			qcc: "ff5d 000c 00 82 4801 5002 5803 6004",
			want: QuantizationComponent{ComponentIndex: 0, QuantizationStyle: 2, NumGuardBits: 0x82,
				StepSizes: []StepSize{
					{Exponent: 9, Mantissa: 1}, {Exponent: 10, Mantissa: 2},
					{Exponent: 11, Mantissa: 3}, {Exponent: 12, Mantissa: 4}}},
		},
		{
			name: "no quantization, 257 components",
			siz:  hexSIZ257,
			qcc:  "ff5d 0009 0100 40 40 48 48 50", // Lqcc = 5 + 4; Cqcc = 256; G = 2
			want: QuantizationComponent{ComponentIndex: 256, QuantizationStyle: 0, NumGuardBits: 0x40,
				StepSizes: []StepSize{{Exponent: 8}, {Exponent: 9}, {Exponent: 9}, {Exponent: 10}}},
		},
		{
			name: "scalar derived, 257 components",
			siz:  hexSIZ257,
			qcc:  "ff5d 0007 0080 41 6a00", // Lqcc = 5 + 2; Cqcc = 128; G = 2; 13, 0x200
			want: QuantizationComponent{ComponentIndex: 128, QuantizationStyle: 1, NumGuardBits: 0x41,
				StepSizes: []StepSize{{Exponent: 13, Mantissa: 0x200}}},
		},
		{
			name: "scalar expounded, 257 components",
			siz:  hexSIZ257,
			qcc:  "ff5d 000d 0005 62 7123 6c56 6c57 6458", // Lqcc = 5 + 2*4; Cqcc = 5; G = 3
			want: QuantizationComponent{ComponentIndex: 5, QuantizationStyle: 2, NumGuardBits: 0x62,
				StepSizes: []StepSize{{Exponent: 14, Mantissa: 0x123}, {Exponent: 13, Mantissa: 0x456},
					{Exponent: 13, Mantissa: 0x457}, {Exponent: 12, Mantissa: 0x458}}},
		},
	}
	for _, c := range cases {
		h := specReadHeader(t, specStream(c.siz, hexCOD, hexQCD, c.qcc))
		want := map[uint16]QuantizationComponent{c.want.ComponentIndex: c.want}
		if !reflect.DeepEqual(h.ComponentQuantization, want) {
			t.Errorf("%s: QCC = %+v\nwant  %+v", c.name, h.ComponentQuantization, want)
		}
		// QCC overrides one component; the default from QCD is untouched.
		if h.Quantization.NumGuardBits != 0x40 || len(h.Quantization.StepSizes) != 4 {
			t.Errorf("%s: QCD changed by a QCC segment: %+v", c.name, h.Quantization)
		}
	}
}

func TestRGN_HandAssembled(t *testing.T) {
	// A.6.3, Table A.24: Lrgn, Crgn (one byte below 257 components, two from
	// 257 up), Srgn = 0 for the max-shift method, SPrgn the shift.
	h := specReadHeader(t, specStream(hexSIZ3, hexCOD, hexQCD,
		"ff5e 0005 02 00 07",  // Lrgn = 5; component 2; implicit ROI; shift 7
		"ff5e 0005 00 00 25")) // component 0; shift 37
	if want := []uint8{37, 0, 7}; !reflect.DeepEqual(h.ROIShift, want) {
		t.Errorf("ROIShift = %v, want %v", h.ROIShift, want)
	}

	h = specReadHeader(t, specStream(hexSIZ257, hexCOD, hexQCD,
		"ff5e 0006 0100 00 09")) // Lrgn = 6; component 256; shift 9
	if len(h.ROIShift) != 257 {
		t.Fatalf("ROIShift has %d entries for 257 components", len(h.ROIShift))
	}
	for c, s := range h.ROIShift {
		want := uint8(0)
		if c == 256 {
			want = 9
		}
		if s != want {
			t.Errorf("ROIShift[%d] = %d, want %d", c, s, want)
		}
	}

	// No RGN, no shifts.
	if h := specReadHeader(t, specStream(hexSIZ3, hexCOD, hexQCD)); h.ROIShift != nil {
		t.Errorf("ROIShift = %v without an RGN segment", h.ROIShift)
	}
}

func TestPOC_HandAssembled(t *testing.T) {
	// A.6.6, Table A.32: each progression is RSpoc, CSpoc, LYEpoc, REpoc,
	// CEpoc, Ppoc; seven bytes below 257 components, nine from 257 up, where
	// the two component fields widen.
	poc := "ff5f 0010" + // POC, Lpoc = 2 + 7*2 = 16
		"00 00 0102 01 02 03" + // res 0, comp 0, layer end 258, res end 1, comp end 2, PCRL
		"01 01 0005 02 03 04" //   res 1, comp 1, layer end 5,   res end 2, comp end 3, CPRL
	h := specReadHeader(t, specStream(hexSIZ3, hexCOD, hexQCD, poc))
	want := []ProgressionOrderChange{
		{ResolutionStart: 0, ComponentStart: 0, LayerEnd: 258, ResolutionEnd: 1, ComponentEnd: 2, ProgressionOrder: uint8(PCRL)},
		{ResolutionStart: 1, ComponentStart: 1, LayerEnd: 5, ResolutionEnd: 2, ComponentEnd: 3, ProgressionOrder: uint8(CPRL)},
	}
	if !reflect.DeepEqual(h.ProgressionOrderChanges, want) {
		t.Errorf("POC = %+v\nwant  %+v", h.ProgressionOrderChanges, want)
	}

	poc = "ff5f 000b" + // POC, Lpoc = 2 + 9 = 11
		"01 0003 0007 02 0101 02" // res 1, comp 3, layer end 7, res end 2, comp end 257, RPCL
	h = specReadHeader(t, specStream(hexSIZ257, hexCOD, hexQCD, poc))
	want = []ProgressionOrderChange{
		{ResolutionStart: 1, ComponentStart: 3, LayerEnd: 7, ResolutionEnd: 2, ComponentEnd: 257, ProgressionOrder: uint8(RPCL)},
	}
	if !reflect.DeepEqual(h.ProgressionOrderChanges, want) {
		t.Errorf("POC with 257 components = %+v\nwant  %+v", h.ProgressionOrderChanges, want)
	}
}

func TestTLM_HandAssembled(t *testing.T) {
	// A.7.1, Table A.34. Stlm bits 5-4 (ST) give the size of the tile index:
	// none, one byte or two. Bit 6 (SP) gives the size of the length: two
	// bytes or four. OpenJPEG's stream above covers ST = 1, SP = 1.
	cases := []struct {
		name string
		tlm  string
		want []TileLength
	}{
		{"ST=0 SP=0", "ff55 0008 00 00 0123 0456", // Ltlm = 4 + 2*2; lengths only, tiles in order
			[]TileLength{{0, 0x123}, {1, 0x456}}},
		{"ST=0 SP=1", "ff55 0008 00 40 00010000", // Ltlm = 4 + 4
			[]TileLength{{0, 65536}}},
		{"ST=1 SP=0", "ff55 000a 00 10 02 0400 07 ffff", // Ltlm = 4 + 3*2
			[]TileLength{{2, 0x400}, {7, 0xffff}}},
		{"ST=2 SP=0", "ff55 0008 01 20 0102 0bcd", // Ztlm = 1; Ltlm = 4 + 4; tile 258
			[]TileLength{{258, 0xbcd}}},
		{"ST=2 SP=1", "ff55 0010 00 60 0003 00012345 fffe 89abcdef", // Ltlm = 4 + 6*2
			[]TileLength{{3, 0x12345}, {65534, 0x89abcdef}}},
	}
	for _, c := range cases {
		h := specReadHeader(t, specStream(hexSIZ1, hexCOD, hexQCD, c.tlm))
		if !reflect.DeepEqual(h.TileLengths, c.want) {
			t.Errorf("%s: TLM = %+v, want %+v", c.name, h.TileLengths, c.want)
		}
	}
}

// TestPLM_HandAssembled checks the packet-length marker against A.7.2. After
// Zplm the segment is a sequence of tile-parts, each a one-byte count Nplm of
// the bytes that follow for it and then that many bytes of packet lengths,
// seven bits to a byte with the top bit set on every byte but the last of a
// length.
//
//	ff57 0009        PLM, Lplm = 2 + 1 + (1 + 3) + (1 + 1) = 9
//	00               Zplm
//	03               Nplm: three bytes for the first tile-part
//	05               packet length 5
//	81 00            packet length 1 << 7 | 0 = 128
//	01               Nplm: one byte for the second tile-part
//	07               packet length 7
func TestPLM_HandAssembled(t *testing.T) {
	knownDefect(t, "Parser.readPLM does not read the Nplm byte that ISO/IEC 15444-1 A.7.2 "+
		"puts before each tile-part's packet lengths: it decodes every byte after Zplm as "+
		"a length, so the counts 3 and 1 come back as packets (got 3, 5, 128, 1, 7)")
	h := specReadHeader(t, specStream(hexSIZ1, hexCOD, hexQCD, "ff57 0009 00 03 05 8100 01 07"))
	if want := []uint32{5, 128, 7}; !reflect.DeepEqual(h.PacketLengths, want) {
		t.Errorf("PacketLengths = %v, want %v", h.PacketLengths, want)
	}
}

func TestPacketLengthEncoding(t *testing.T) {
	// The variable-length code of A.7.2 on its own, with Nplm out of the
	// picture: these are consecutive lengths of one tile-part, which is the
	// part of the segment readPLM does decode. 0x7f = 127; 0x81 0x00 = 128;
	// 0xff 0x7f = 127 << 7 | 127 = 16383; 0x81 0x80 0x00 = 1 << 14 = 16384;
	// 0x8f 0xff 0xff 0xff 0x7f = 15 << 28 | 2^28 - 1 = 4294967295.
	s := &segment{b: specHex("7f 8100 ff7f 818000 8fffffff7f 00")}
	want := []struct {
		value uint32
		bytes int
	}{{127, 1}, {128, 2}, {16383, 2}, {16384, 3}, {4294967295, 5}, {0, 1}}
	for i, w := range want {
		before := len(s.b)
		v := s.packetLength()
		if n := before - len(s.b); s.short || v != w.value || n != w.bytes {
			t.Errorf("length %d: value %d from %d bytes, short %v; want %d from %d bytes", i, v, n, s.short, w.value, w.bytes)
		}
	}
	if s.packetLength(); !s.short {
		t.Error("reading past the last length is not told")
	}
}

func TestCOM_HandAssembled(t *testing.T) {
	// A.9.2: Lcom, Rcom (0 binary, 1 ISO/IEC 8859-15), then Lcom - 4 bytes.
	cases := []struct {
		name     string
		com      string
		wantText string
		wantType uint16
	}{
		{"8859-15", "ff64 0009 0001 4a 32 4b 21 e9", "J2K!é", 1}, // Lcom = 4 + 5
		{"empty 8859-15", "ff64 0004 0001", "", 1},
		// The eight codes that 8859-15 does not share with 8859-1.
		{"8859-15 alone", "ff64 000c 0001 a4 a6 a8 b4 b8 bc bd be", "€ŠšŽžŒœŸ", 1},
		// The label is what counts: these bytes are "é" in UTF-8.
		{"UTF-8 under the 8859-15 label", "ff64 0006 0001 c3 a9", "Ã©", 1},
		// Binary data is a comment only where it is valid UTF-8.
		{"binary", "ff64 0006 0000 ffad", "", 0},
		{"binary UTF-8", "ff64 0007 0000 e6 97 a5", "日", 0},
		{"text before binary", "ff64 0005 0001 41 ff64 0005 0000 42", "A", 0},
		{"binary before text", "ff64 0005 0000 42 ff64 0005 0001 41", "A", 1},
		{"the last of two texts", "ff64 0005 0001 41 ff64 0005 0001 42", "B", 1},
		{"the first of two binaries", "ff64 0005 0000 41 ff64 0005 0000 42", "A", 0},
		{"binary that is not UTF-8 before one that is", "ff64 0005 0000 ff ff64 0005 0000 42", "B", 0},
		// A segment of no bytes is one of them (defect 224).
		{"empty text before binary", "ff64 0004 0001 ff64 0005 0000 42", "", 0},
		{"empty binary before binary", "ff64 0004 0000 ff64 0005 0000 42", "", 0},
		{"empty text after text", "ff64 0005 0001 41 ff64 0004 0001", "", 1},
		{"empty binary before text", "ff64 0004 0000 ff64 0005 0001 41", "A", 1},
	}
	for _, c := range cases {
		// A segment follows the comment: reading one byte too many or too few
		// loses the QCD marker.
		h := specReadHeader(t, specStream(hexSIZ1, hexCOD, c.com, hexQCD))
		if h.Comment != c.wantText || h.CommentType != c.wantType {
			t.Errorf("%s: comment %q type %d, want %q type %d", c.name, h.Comment, h.CommentType, c.wantText, c.wantType)
		}
		if len(h.Quantization.StepSizes) != 4 {
			t.Errorf("%s: the QCD segment after COM was not read: %+v", c.name, h.Quantization)
		}
	}
}

func TestCAP_HandAssembled(t *testing.T) {
	// The CAP segment of ISO/IEC 15444-1 A.5.2, which 15444-15 requires: Lcap, a 32-bit Pcap,
	// then one 16-bit Ccap for each bit set in Pcap. Bit i of Pcap, counted
	// from the most significant bit as 1, stands for Part i, so Part 15 is
	// 1 << 17. The coding style is that of HT code-blocks, which a Ccap15 with
	// its two top bits clear says every code-block is.
	htCOD := strings.Replace(hexCOD, "04 04 00 01", "04 04 40 01", 1)
	cases := []struct {
		name     string
		cap      string
		wantPcap uint32
		wantCcap []uint16
		wantHT   bool
	}{
		{"no capabilities", "ff50 0006 00000000", 0, nil, false},
		{"Part 15", "ff50 0008 00020000 0028", 0x00020000, []uint16{0x0028}, true},
		{"Parts 15 and 17", "ff50 000a 00028000 0001 a5c3", 0x00028000, []uint16{0x0001, 0xa5c3}, true},
		{"Part 17 alone", "ff50 0008 00008000 0001", 0x00008000, []uint16{0x0001}, false},
	}
	for _, c := range cases {
		cod := hexCOD
		if c.wantHT {
			cod = htCOD
		}
		h := specReadHeader(t, specStream(hexSIZ1, c.cap, cod, hexQCD))
		if h.Capabilities == nil {
			t.Errorf("%s: no CAP in the header", c.name)
			continue
		}
		if h.Capabilities.Pcap != c.wantPcap || !reflect.DeepEqual(h.Capabilities.CCAPi, c.wantCcap) {
			t.Errorf("%s: Pcap %#x Ccap %#x, want %#x %#x", c.name, h.Capabilities.Pcap, h.Capabilities.CCAPi, c.wantPcap, c.wantCcap)
		}
		if declaresHT(h) != c.wantHT {
			t.Errorf("%s: declares HT = %v, want %v", c.name, declaresHT(h), c.wantHT)
		}
		if h.CodingStyle.NumDecompositions != 1 {
			t.Errorf("%s: the COD segment after CAP was not read: %+v", c.name, h.CodingStyle)
		}
	}
}

func TestNLT_HandAssembled(t *testing.T) {
	// ISO/IEC 15444-2 A.3.10: Lnlt = 6, a 16-bit Cnlt, BDnlt, Tnlt.
	// SIZ gives each component the depth and sign its segment has (K.2.3).
	siz := strings.TrimSuffix(hexSIZ3, "07 01 01"+"07 01 01") + "0f 01 01" + "9f 01 01"
	h := specReadHeader(t, specStream(siz, hexCOD, hexQCD,
		"ff76 0006 0001 0f 03",  // component 1, 16 bits unsigned, type 3
		"ff76 0006 0002 9f 03")) // component 2, 32 bits signed, type 3
	want := []NLTMarker{
		{ComponentIndex: 1, BitDepth: 0x0f, TransformType: 3},
		{ComponentIndex: 2, BitDepth: 0x9f, TransformType: 3},
	}
	if !reflect.DeepEqual(h.NLTMarkers, want) {
		t.Errorf("NLT = %+v, want %+v", h.NLTMarkers, want)
	}
	// K.2.3: type 3 changes nothing of an unsigned component, which these are
	// by SIZ until their Ssiz is given the sign bit.
	for _, signed := range []bool{false, true} {
		for c := range h.ComponentInfo {
			h.ComponentInfo[c].BitDepth &= 0x7f
			if signed {
				h.ComponentInfo[c].BitDepth |= 0x80
			}
		}
		for c, covered := range []bool{false, true, true} {
			if want := covered && signed; h.HasNLT(c) != want {
				t.Errorf("signed %v: HasNLT(%d) = %v, want %v", signed, c, h.HasNLT(c), want)
			}
		}
	}
}

func TestSkippedSegmentsKeepTheirPlace(t *testing.T) {
	// CRG (A.9.1) is informational and CBD (ISO/IEC 15444-2) is not
	// implemented; both are stepped over by their length. The COM after each
	// shows the parser landed on the next marker.
	h := specReadHeader(t, specStream(hexSIZ1, hexCOD, hexQCD,
		"ff63 0006 0001 0002",       // CRG, Lcrg = 2 + 4*1: Xcrg = 1, Ycrg = 2
		"ff78 0005 01 0f 07",        // CBD, five bytes
		"ff64 0009 0001 6166746572", // COM "after"
	))
	if h.Comment != "after" {
		t.Errorf("COM after CRG and an unknown segment read as %q, want %q", h.Comment, "after")
	}
}

// TestMalformedSegments feeds the parser segments that break a rule of Annex
// A, and requires the refusal to name the rule. None of these may be read as
// something else, and none may panic.
func TestMalformedSegments(t *testing.T) {
	cases := []struct {
		name    string
		stream  []byte
		wantErr string
	}{
		// The marker codes these three messages print are checked separately,
		// in TestErrorsNameMarkerCodes.
		{"no SOC", specHex("ff51 0029"), "expected SOC marker: expected marker 0x"},
		{"SIZ not first", specHex(hexSOC, hexCOD), "failed to read SIZ marker: expected marker 0x"},
		// Lsiz must be 38 + 3*Csiz; 42 for one component is a byte too many.
		{"Lsiz does not match Csiz", specHex(hexSOC, "ff51 002a 0000 00000010 00000010 00000000 00000000",
			"00000010 00000010 00000000 00000000 0001 070101 00"), "SIZ length mismatch: expected 41, got 42"},
		{"Xsiz 0", specStream("ff51 0029 0000 00000000 00000010 00000000 00000000",
			"00000010 00000010 00000000 00000000 0001 070101", hexCOD, hexQCD), "invalid header: invalid image dimensions: 0x16"},
		// A fixed part cut short by the length field.
		{"Lcod 11", specStream(hexSIZ1, "ff52 000b 00 00 0001 00 01 04 04 00"),
			"failed to read COD marker: COD marker segment length 11 is too short for its fields"},
		{"Lcoc 8", specStream(hexSIZ3, hexCOD, hexQCD, "ff53 0008 01 00 01 04 04 00"),
			"failed to read COC marker: COC marker segment length 8 is too short for its fields"},
		{"Lcoc 9 with 257 components", specStream(hexSIZ257, hexCOD, hexQCD, "ff53 0009 0001 00 01 04 04 00"),
			"failed to read COC marker: COC marker segment length 9 is too short for its fields"},
		{"Lqcd 2", specStream(hexSIZ1, hexCOD, "ff5c 0002 40"),
			"failed to read QCD marker: QCD marker segment length 2 is too short for its fields"},
		{"Lqcc 3", specStream(hexSIZ3, hexCOD, hexQCD, "ff5d 0003 01 40"),
			"failed to read QCC marker: QCC component 1 marker segment length 3 is too short for its fields"},
		{"Lqcc 4 with 257 components", specStream(hexSIZ257, hexCOD, hexQCD, "ff5d 0004 0001 40"),
			"failed to read QCC marker: QCC component 1 marker segment length 4 is too short for its fields"},
		{"Lplm 2", specStream(hexSIZ1, hexCOD, hexQCD, "ff57 0002 00"),
			"failed to read PLM marker: PLM marker segment length 2 is too short for its fields"},
		{"Lppm 2", specStream(hexSIZ1, hexCOD, hexQCD, "ff60 0002 00"),
			"failed to read PPM marker: PPM marker segment length 2 is too short for its fields"},
		{"Lcom 3", specStream(hexSIZ1, hexCOD, hexQCD, "ff64 0003 00"),
			"failed to read COM marker: COM marker segment length 3 is too short for its fields"},
		{"Lcap 5", specStream(hexSIZ1, "ff50 0005 000200"),
			"failed to read CAP marker: CAP marker segment length 5 is too short for its fields"},
		{"Lnlt 5", specStream(hexSIZ1, hexCOD, hexQCD, "ff76 0005 0000 9f"),
			"failed to read NLT marker: NLT marker segment length 5 is too short for its fields"},
		{"skipped segment with length 1", specStream(hexSIZ1, hexCOD, hexQCD, "ff78 0001"),
			"failed to skip marker 0xFF78: CBD marker segment length 1 is too short (minimum 2)"},
		{"PRF length", specHex(hexSOC, hexSIZ1, "ff56 0000"),
			"failed to skip marker 0xFF56: PRF marker segment length 0 is too short (minimum 2)"},
		{"CPF length", specHex(hexSOC, hexSIZ1, "ff59 0001"),
			"failed to skip marker 0xFF59: CPF marker segment length 1 is too short (minimum 2)"},
		// Field values outside their tables.
		{"Sqcd style 6", specStream(hexSIZ1, hexCOD, "ff5c 0004 46 40"),
			"failed to read QCD marker: QCD: quantization style 6 is not defined (max 2)"},
		{"Sqcc style 31", specStream(hexSIZ3, hexCOD, hexQCD, "ff5d 0005 01 5f 40"),
			"failed to read QCC marker: QCC component 1: quantization style 31 is not defined (max 2)"},
		{"Sqcc style 6 with 257 components", specStream(hexSIZ257, hexCOD, hexQCD, "ff5d 0006 0100 46 40"),
			"failed to read QCC marker: QCC component 256: quantization style 6 is not defined (max 2)"},
		{"Stlm ST = 3", specStream(hexSIZ1, hexCOD, hexQCD, "ff55 0006 00 30 0000"),
			"failed to read TLM marker: invalid ST value in TLM: 3"},
		// RGN: Lrgn is 5 below 257 components and 6 from 257 up; Srgn has one
		// defined value; Crgn names a component.
		{"Lrgn 6 with 3 components", specStream(hexSIZ3, hexCOD, hexQCD, "ff5e 0006 02 00 07 00"),
			"failed to read RGN marker: RGN: segment is 6 bytes, expected 5 for 3 components"},
		{"Lrgn 5 with 257 components", specStream(hexSIZ257, hexCOD, hexQCD, "ff5e 0005 02 00 07"),
			"failed to read RGN marker: RGN: segment is 5 bytes, expected 6 for 257 components"},
		{"Srgn 1", specStream(hexSIZ3, hexCOD, hexQCD, "ff5e 0005 02 01 07"),
			"failed to read RGN marker: RGN: ROI style 1 is not defined"},
		{"Crgn past the last component", specStream(hexSIZ3, hexCOD, hexQCD, "ff5e 0005 03 00 07"),
			"failed to read RGN marker: RGN: names component 3 of 3"},
		{"Crgn past the last of 257", specStream(hexSIZ257, hexCOD, hexQCD, "ff5e 0006 0101 00 07"),
			"failed to read RGN marker: RGN: names component 257 of 257"},
		// Values the parser stores and Validate then refuses.
		{"COD with NL 33", specStream(hexSIZ1, "ff52 000c 00 00 0001 00 21 04 04 00 01", hexQCD),
			"invalid header: COD: 33 decomposition levels exceeds the 32 limit"},
		{"COC for component 3 of 3", specStream(hexSIZ3, hexCOD, hexQCD, "ff53 0009 03 00 01 04 04 00 01"),
			"invalid header: COC: component index 3 is out of range (3 components)"},
		{"QCC for component 3 of 3", specStream(hexSIZ3, hexCOD, hexQCD, "ff5d 0005 03 40 40"),
			"invalid header: QCC: component index 3 is out of range (3 components)"},
		{"NLT for component 3 of 3", specStream(hexSIZ3, hexCOD, hexQCD, "ff76 0006 0003 9f 03"),
			"invalid header: NLT 0: component index 3 is out of range (3 components)"},
		{"POC with progression order 5", specStream(hexSIZ3, hexCOD, hexQCD, "ff5f 0009 00 00 0001 01 01 05"),
			"invalid header: POC 0: progression order 5 is not defined (max 4)"},
	}
	for _, c := range cases {
		h, err := NewParser(bytes.NewReader(c.stream)).ReadHeader()
		if err == nil {
			t.Errorf("%s: ReadHeader accepted the stream (header %+v), want %q", c.name, h, c.wantErr)
			continue
		}
		if !strings.Contains(err.Error(), c.wantErr) {
			t.Errorf("%s: error %q, want it to contain %q", c.name, err, c.wantErr)
		}
	}
}

// TestErrorsNameMarkerCodes checks that an error about an unexpected marker
// identifies it by its code. The three messages are formatted with 0x%04X, and
// the codes involved are SOC 0xFF4F, SIZ 0xFF51, COD 0xFF52 and CBD 0xFF78
// (Table A.2 and ISO/IEC 15444-2).
//
// Marker has a String method, so formatting one with %X prints the hex of its
// name: SOC came out as 0x534F43 and every unnamed marker as 0x554E4B4E4F574E,
// which is "UNKNOWN". The messages format the number.
func TestErrorsNameMarkerCodes(t *testing.T) {
	cases := []struct {
		name    string
		stream  []byte
		wantErr string
	}{
		{"SIZ where SOC belongs", specHex("ff51 0029"), "expected marker 0xFF4F, got 0xFF51"},
		{"COD where SIZ belongs", specHex(hexSOC, hexCOD), "expected marker 0xFF51, got 0xFF52"},
		{"skipped CBD with length 1", specStream(hexSIZ1, hexCOD, hexQCD, "ff78 0001"), "failed to skip marker 0xFF78"},
		// 0xFF79 is not a marker this package has a name for. (0xFF30 to
		// 0xFF3F would not do: they are reserved, have no segment, and are
		// stepped over without one being read.)
		{"skipped unnamed marker with length 1", specStream(hexSIZ1, hexCOD, hexQCD, "ff79 0001"), "failed to skip marker 0xFF79"},
	}
	for _, c := range cases {
		_, err := NewParser(bytes.NewReader(c.stream)).ReadHeader()
		if err == nil || !strings.Contains(err.Error(), c.wantErr) {
			t.Errorf("%s: error %v, want it to contain %q", c.name, err, c.wantErr)
		}
	}
}

// everySegment is a main header holding one or more of every marker segment
// the parser reads, each valid on its own terms, as (reader, hex) pairs. The
// reader name is what ReadHeader wraps that segment's errors with.
func everySegment(siz string, wide bool) [][2]string {
	coc, qcc0, qcc1, qcc2, rgn, poc := "ff53 0009 01 00 01 04 04 00 01", // Ccoc = 1
		"ff5d 0008 01 20 50 58 58 60", // no quantization
		"ff5d 0006 02 41 7155", // derived
		"ff5d 000c 00 82 4801 5002 5803 6004", // expounded
		"ff5e 0005 02 00 07",
		"ff5f 0010 00 00 0102 01 02 03 01 01 0005 02 03 04"
	if wide {
		coc = "ff53 000a 0100 00 01 04 04 00 01"
		qcc0 = "ff5d 0009 0100 40 40 48 48 50"
		qcc1 = "ff5d 0007 0080 41 6a00"
		qcc2 = "ff5d 0009 0005 62 7123 6c56"
		rgn = "ff5e 0006 0100 00 09"
		poc = "ff5f 000b 01 0003 0007 02 0101 02"
	}
	return [][2]string{
		{"SIZ", siz},
		{"CAP", "ff50 0008 00020000 0028"},
		{"COD", hexCOD}, // ends at the transformation byte
		{"COD", "ff52 000e 01 00 0001 00 01 04 04 00 01 76 98"}, // Lcod = 12 + 2; replaces the first
		{"COC", coc},
		{"QCD", hexQCD},
		{"QCD", "ff5c 0005 41 6a00"}, // derived; replaces the first
		{"QCD", "ff5c 000b 42 7123 6c56 6fff 0800"}, // expounded; replaces the second
		{"QCC", qcc0},
		{"QCC", qcc1},
		{"QCC", qcc2},
		{"RGN", rgn},
		{"POC", poc},
		{"TLM", "ff55 000e 00 50 00 00000157 01 0000019a"}, // ST = 1, SP = 1
		{"TLM", "ff55 0008 01 20 0102 0bcd"},               // ST = 2, SP = 0
		{"TLM", "ff55 0008 02 00 0123 0456"},               // ST = 0, SP = 0
		{"PLM", "ff57 0009 00 03 05 8100 01 07"},
		{"PPM", "ff60 000b 00 00000004 deadbeef"}, // Lppm = 2 + 1 + 4 + 4; Nppm = 4
		{"CRG", "ff63 0006 0001 0002"},
		{"COM", "ff64 0009 0001 6166746572"},
		{"NLT", "ff76 0006 0001 9f 03"},
		{"skip", "ff78 0005 01 0f 07"},
		{"COM", "ff64 0008 0001 6c617374"}, // "last"
	}
}

// TestEverySegmentIsConsumedExactly parses a header that chains every segment
// type. A reader that takes one byte more or less than its segment holds
// misreads the marker after it, so the fields of the later segments, and the
// final comment, only come out right if every reader kept to its length.
func TestEverySegmentIsConsumedExactly(t *testing.T) {
	for _, wide := range []bool{false, true} {
		siz, comps := hexSIZ3, 3
		if wide {
			siz, comps = hexSIZ257, 257
		}
		var parts []string
		for _, s := range everySegment(siz, wide) {
			parts = append(parts, s[1])
		}
		h := specReadHeader(t, specStream(parts...))

		if int(h.NumComponents) != comps {
			t.Errorf("%d components: Csiz read as %d", comps, h.NumComponents)
		}
		if h.Capabilities == nil || h.Capabilities.Pcap != 0x00020000 {
			t.Errorf("%d components: CAP = %+v", comps, h.Capabilities)
		}
		if want := []PrecinctSize{{6, 7}, {8, 9}}; !reflect.DeepEqual(h.CodingStyle.PrecinctSizes, want) {
			t.Errorf("%d components: COD precincts %+v, want %+v", comps, h.CodingStyle.PrecinctSizes, want)
		}
		// The last QCD in the header is the expounded one.
		if h.Quantization.Style() != 2 || len(h.Quantization.StepSizes) != 4 ||
			h.Quantization.StepSizes[3] != (StepSize{Exponent: 1, Mantissa: 0}) {
			t.Errorf("%d components: QCD = %+v, want the expounded segment", comps, h.Quantization)
		}
		if len(h.ComponentCodingStyles) != 1 || len(h.ComponentQuantization) != 3 {
			t.Errorf("%d components: %d COC and %d QCC entries, want 1 and 3",
				comps, len(h.ComponentCodingStyles), len(h.ComponentQuantization))
		}
		if len(h.ProgressionOrderChanges) != map[bool]int{false: 2, true: 1}[wide] {
			t.Errorf("%d components: %d POC progressions", comps, len(h.ProgressionOrderChanges))
		}
		wantTLM := []TileLength{{0, 343}, {1, 410}, {258, 0xbcd}, {0, 0x123}, {1, 0x456}}
		if !reflect.DeepEqual(h.TileLengths, wantTLM) {
			t.Errorf("%d components: TLM = %+v, want %+v", comps, h.TileLengths, wantTLM)
		}
		if want := []NLTMarker{{1, 0x9f, 3}}; !reflect.DeepEqual(h.NLTMarkers, want) {
			t.Errorf("%d components: NLT = %+v, want %+v", comps, h.NLTMarkers, want)
		}
		if h.Comment != "last" {
			t.Errorf("%d components: final COM read as %q, want %q", comps, h.Comment, "last")
		}
	}
}

// TestTruncatedMainHeader cuts that header short at every byte. Each cut must
// be reported as an unexpected end of input by the reader of the segment the
// cut falls in: a reader that swallowed the short read would pass the failure
// on to a later segment, and one that trusted a length over the data would
// panic or return a header.
func TestTruncatedMainHeader(t *testing.T) {
	for _, wide := range []bool{false, true} {
		siz := hexSIZ3
		if wide {
			siz = hexSIZ257
		}
		type span struct {
			name       string
			start, end int
		}
		stream := specHex(hexSOC)
		spans := []span{{"SOC", 0, 2}}
		for _, s := range everySegment(siz, wide) {
			b := specHex(s[1])
			spans = append(spans, span{s[0], len(stream), len(stream) + len(b)})
			stream = append(stream, b...)
		}
		spans = append(spans, span{"SOT", len(stream), len(stream) + 2})
		stream = append(stream, specHex(hexSOT)...)

		for cut := 0; cut < len(stream); cut++ {
			var in span
			for _, s := range spans {
				if cut >= s.start && cut < s.end {
					in = s
				}
			}
			var want string
			switch {
			case in.name == "SOC":
				want = "expected SOC marker: "
			case in.name == "SIZ":
				want = "failed to read SIZ marker: "
			case cut < in.start+2:
				want = "failed to read marker: " // the marker code itself is cut
			case in.name == "skip":
				want = "failed to skip marker 0x"
			default:
				want = "failed to read " + in.name + " marker: "
			}
			h, err := NewParser(bytes.NewReader(stream[:cut])).ReadHeader()
			if err == nil {
				t.Fatalf("wide=%v: header cut at byte %d of %d (in %s) was accepted: %+v", wide, cut, len(stream), in.name, h)
			}
			if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Errorf("wide=%v: cut at byte %d (in %s): error %q is not an end-of-input error", wide, cut, in.name, err)
			}
			if !strings.HasPrefix(err.Error(), want) {
				t.Errorf("wide=%v: cut at byte %d (in %s): error %q, want it to start %q", wide, cut, in.name, err, want)
			}
		}
	}
}

// declaresHT reports whether a parsed header says its code-blocks are HT
// ones, in either place a codestream can say so: bit 15 of Pcap in a CAP
// marker, which stands for Part 15 (ISO/IEC 15444-1 A.5.2), or the HT bit of
// a code-block style in COD or COC (ISO/IEC 15444-15 A.6). The library asks
// the coding style alone, through UsesHT, since that is what says which
// coder a code-block went through; this is for the tests that check both
// were read.
func declaresHT(h *Header) bool {
	if h.Capabilities != nil && h.Capabilities.Pcap&CapPcapHTJ2K != 0 {
		return true
	}
	if h.CodingStyle.UsesHT() {
		return true
	}
	for _, coc := range h.ComponentCodingStyles {
		if coc.CodeBlockStyle&CodeBlockHT != 0 {
			return true
		}
	}
	return false
}

// TestATLMSegmentShorterThanItsFixedFieldsIsRefused: Ltlm counts itself,
// Ztlm and Stlm, so it is at least 4 (A.7.1, Table A.33). Each of these was
// read as a list of -1 or -2 entries, or of none with Ztlm and Stlm taken
// from the segment after it, and a negative count was a panic in make. Stlm
// 0 is ST = 0 and SP = 0, entries of two bytes.
func TestATLMSegmentShorterThanItsFixedFieldsIsRefused(t *testing.T) {
	for _, ltlm := range []string{"0000", "0001", "0002", "0003"} {
		stream := specStream(hexSIZ1, hexCOD, hexQCD, "ff55 "+ltlm+" 00 00")
		var err error
		func() {
			defer func() {
				if p := recover(); p != nil {
					t.Fatalf("Ltlm 0x%s: ReadHeader panicked: %v", ltlm, p)
				}
			}()
			_, err = NewParser(bytes.NewReader(stream)).ReadHeader()
		}()
		if err == nil || !strings.Contains(err.Error(), "TLM marker segment length") {
			t.Errorf("Ltlm 0x%s: error %v, want the TLM segment refused as too short", ltlm, err)
		}
	}
}
