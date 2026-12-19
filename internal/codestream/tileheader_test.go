package codestream

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

// seg assembles a marker segment: marker, a length counting itself and the
// body, and the body (ISO/IEC 15444-1 A.1).
func seg(m Marker, body ...byte) []byte {
	out := make([]byte, 4, 4+len(body))
	binary.BigEndian.PutUint16(out, uint16(m))
	binary.BigEndian.PutUint16(out[2:], uint16(2+len(body)))
	return append(out, body...)
}

// TestReservedMarkersHaveNoSegment puts two of the markers A.1 reserves,
// 0xFF30 to 0xFF3F, between the segments of a main header. Each is its two
// bytes and nothing else. The parser used to take the two bytes after one for
// a segment length and step over that many: conformance file p0_02, which
// ends its main header with 0xFF30, was refused for running off the end.
func TestReservedMarkersHaveNoSegment(t *testing.T) {
	for m := Marker(0xFF2E); m <= 0xFF41; m++ {
		reserved := m >= 0xFF30 && m <= 0xFF3F
		if m.IsReserved() != reserved || m.HasLength() == reserved {
			t.Errorf("marker 0x%04X: IsReserved %v, HasLength %v", uint16(m), m.IsReserved(), m.HasLength())
		}
	}

	buf := createBaseCodestream(1)
	buf.Write([]byte{0xFF, 0x30})
	addCOD(buf, false)
	buf.Write([]byte{0xFF, 0x3F})
	addQCD(buf, QuantizationNone)
	buf.Write([]byte{0xFF, 0x35})
	binary.Write(buf, binary.BigEndian, uint16(SOT))

	h, err := NewParser(bytes.NewReader(buf.Bytes())).ReadHeader()
	if err != nil {
		t.Fatalf("a main header holding reserved markers: %v", err)
	}
	if h.CodingStyle.NumDecompositions != 5 || h.Quantization.GuardBits() != 2 || len(h.Quantization.StepSizes) != 2 {
		t.Errorf("the segments around the reserved markers were misread: %d decomposition levels, %d guard bits, %d step sizes",
			h.CodingStyle.NumDecompositions, h.Quantization.GuardBits(), len(h.Quantization.StepSizes))
	}
}

// TestCOCPrecinctSizesEndWithTheSegment follows a COC that carries precinct
// sizes with another marker segment, which is how conformance file p1_07 is
// laid out.
//
// Lcoc counts itself, Ccoc, Scoc and the five fixed SPcoc bytes before the
// precinct sizes: nine bytes, or ten where Ccoc is two bytes wide (Table
// A.22). The parser subtracted seven and eight, read two bytes of the next
// segment as two more precinct sizes, and was lost from there.
func TestCOCPrecinctSizesEndWithTheSegment(t *testing.T) {
	for _, c := range []struct {
		components uint16
		coc        []byte
	}{
		// Ccoc 1, Scoc with the precinct bit, 2 levels, 64x64, style 0, 5/3,
		// then PPx/PPy for three resolutions.
		{3, seg(COC, 1, CodingStylePrecincts, 2, 4, 4, 0, 1, 0x11, 0x22, 0x33)},
		{300, seg(COC, 0, 150, CodingStylePrecincts, 2, 4, 4, 0, 1, 0x11, 0x22, 0x33)},
	} {
		buf := createBaseCodestream(c.components)
		addCOD(buf, false)
		buf.Write(c.coc)
		addQCD(buf, QuantizationScalarExpounded)
		binary.Write(buf, binary.BigEndian, uint16(SOT))

		h, err := NewParser(bytes.NewReader(buf.Bytes())).ReadHeader()
		if err != nil {
			t.Fatalf("%d components: %v", c.components, err)
		}
		var coc CodingStyleComponent
		for _, v := range h.ComponentCodingStyles {
			coc = v
		}
		if len(coc.PrecinctSizes) != 3 || coc.PrecinctSizes[2] != (PrecinctSize{WidthExp: 3, HeightExp: 3}) {
			t.Errorf("%d components: precinct sizes read as %v, want three ending in 2^3 x 2^3", c.components, coc.PrecinctSizes)
		}
		// The QCD after it is the one that was written.
		if q := h.Quantization; q.Style() != QuantizationScalarExpounded || q.GuardBits() != 2 || len(q.StepSizes) != 2 {
			t.Errorf("%d components: the QCD after the COC read as style %d, %d guard bits, %d step sizes",
				c.components, q.Style(), q.GuardBits(), len(q.StepSizes))
		}
	}

	// A COC with no precinct bit and bytes to spare still ends where its
	// length says it does.
	buf := createBaseCodestream(3)
	addCOD(buf, false)
	buf.Write(seg(COC, 2, 0, 2, 4, 4, 0, 1, 0xAA, 0xBB))
	addQCD(buf, QuantizationNone)
	binary.Write(buf, binary.BigEndian, uint16(SOT))
	h, err := NewParser(bytes.NewReader(buf.Bytes())).ReadHeader()
	if err != nil {
		t.Fatalf("a COC longer than its coding style needs: %v", err)
	}
	if len(h.ComponentCodingStyles[2].PrecinctSizes) != 0 || h.Quantization.GuardBits() != 2 {
		t.Errorf("the COC's spare bytes were not stepped over: %+v, %d guard bits",
			h.ComponentCodingStyles[2], h.Quantization.GuardBits())
	}
}

// TestPOCRangesPastTheImageAreValid reads a POC whose ranges end past the
// image: REpoc 33 and CEpoc 255 on one component with five decomposition
// levels. A.6.6 gives REpoc the range RSpoc+1 to 33 and CEpoc CSpoc+1 to 255
// regardless of the image, and three conformance codestreams write exactly
// this. Validate used to refuse them as invalid headers.
func TestPOCRangesPastTheImageAreValid(t *testing.T) {
	header := func(order byte) []byte {
		buf := createBaseCodestream(1)
		addCOD(buf, false)
		addQCD(buf, QuantizationNone)
		// RSpoc, CSpoc, LYEpoc, REpoc, CEpoc, Ppoc (Table A.32).
		buf.Write(seg(POC, 0, 0, 0, 8, 33, 255, order))
		binary.Write(buf, binary.BigEndian, uint16(SOT))
		return buf.Bytes()
	}
	h, err := NewParser(bytes.NewReader(header(0))).ReadHeader()
	if err != nil {
		t.Fatalf("a POC ending at resolution 33 and component 255: %v", err)
	}
	want := ProgressionOrderChange{ResolutionEnd: 33, ComponentEnd: 255, LayerEnd: 8}
	if len(h.ProgressionOrderChanges) != 1 || h.ProgressionOrderChanges[0] != want {
		t.Errorf("POC read as %+v, want %+v", h.ProgressionOrderChanges, want)
	}

	// An order the standard does not define is still an invalid header.
	if _, err := NewParser(bytes.NewReader(header(5))).ReadHeader(); err == nil || !strings.Contains(err.Error(), "progression order 5") {
		t.Errorf("a POC with progression order 5: want an error naming it, got %v", err)
	}
}

// TestUnknownMarkerIsNamedByNumber checks the error for a marker segment that
// cannot be skipped. Marker has a String method, so formatting one with %X
// printed the hex of its name: every unknown marker was reported as
// 0x554E4B4E4F574E, which is "UNKNOWN".
func TestUnknownMarkerIsNamedByNumber(t *testing.T) {
	buf := createBaseCodestream(1)
	addCOD(buf, false)
	buf.Write([]byte{0xFF, 0x79, 0x00, 0x40}) // 62 bytes promised, none there
	_, err := NewParser(bytes.NewReader(buf.Bytes())).ReadHeader()
	if err == nil || !strings.Contains(err.Error(), "0xFF79") {
		t.Errorf("want an error naming marker 0xFF79, got %v", err)
	}
}

// mainFor returns a parsed main header of n components to read tile-part
// headers against.
func mainFor(t *testing.T, n uint16) *Header {
	t.Helper()
	buf := createBaseCodestream(n)
	addCOD(buf, false)
	addQCD(buf, QuantizationNone)
	binary.Write(buf, binary.BigEndian, uint16(SOT))
	h, err := NewParser(bytes.NewReader(buf.Bytes())).ReadHeader()
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// TestParseTilePartHeader reads the marker segments A.4.2 allows between SOT
// and SOD. The decoder used to step over all of them, so anything one changed
// for its tile was not applied and not noticed.
func TestParseTilePartHeader(t *testing.T) {
	main := mainFor(t, 3)

	t.Run("every segment that changes the tile is recorded", func(t *testing.T) {
		var segs []byte
		segs = append(segs, seg(RGN, 1, 0, 7)...)                      // Crgn, Srgn, SPrgn (A.6.3)
		segs = append(segs, 0xFF, 0x31)                                // reserved: no segment
		segs = append(segs, seg(COM, 0, 1, 'h', 'i')...)               // Rcom, text (A.9.2)
		segs = append(segs, seg(PLT, 0, 0x05)...)                      // Zplt, one length (A.7.3)
		segs = append(segs, seg(POC, 0, 0, 0, 1, 2, 3, 1)...)          // one progression (A.6.6)
		segs = append(segs, seg(PPT, 0, 0xAB, 0xCD)...)                // Zppt, packed headers (A.7.5)
		segs = append(segs, seg(QCD, 0x60, 0x40, 0x48)...)             // Sqcd, two exponents (A.6.4)
		segs = append(segs, seg(QCC, 2, 0x20, 0x50)...)                // Cqcc, Sqcc, one exponent (A.6.5)
		segs = append(segs, seg(COC, 0, 0, 3, 3, 3, 0, 1)...)          // Ccoc, Scoc, SPcoc (A.6.2)
		segs = append(segs, seg(COD, 0, 2, 0, 4, 0, 1, 4, 4, 0, 1)...) // Scod, SGcod, SPcod (A.6.1)

		tph := &TilePartHeader{}
		if err := ParseTilePartHeader(main, segs, tph); err != nil {
			t.Fatal(err)
		}
		if tph.ROIShift[1] != 7 || len(tph.ROIShift) != 1 {
			t.Errorf("RGN read as %v, want a shift of 7 on component 1", tph.ROIShift)
		}
		if len(tph.ProgressionOrderChanges) != 1 || tph.ProgressionOrderChanges[0].ResolutionEnd != 2 {
			t.Errorf("POC read as %+v", tph.ProgressionOrderChanges)
		}
		if !tph.HasPackedPacketHeaders || !bytes.Equal(tph.PackedPacketHeaders, []byte{0xAB, 0xCD}) {
			t.Errorf("PPT read as %v %x", tph.HasPackedPacketHeaders, tph.PackedPacketHeaders)
		}
		if tph.Quantization == nil || tph.Quantization.GuardBits() != 3 || len(tph.Quantization.StepSizes) != 2 {
			t.Errorf("QCD read as %+v", tph.Quantization)
		}
		if q, ok := tph.ComponentQuantization[2]; !ok || q.NumGuardBits>>5 != 1 {
			t.Errorf("QCC read as %+v", tph.ComponentQuantization)
		}
		if c, ok := tph.ComponentCodingStyles[0]; !ok || c.NumDecompositions != 3 {
			t.Errorf("COC read as %+v", tph.ComponentCodingStyles)
		}
		if tph.CodingStyle == nil || tph.CodingStyle.NumLayers != 4 || tph.CodingStyle.ProgressionOrder != 2 {
			t.Errorf("COD read as %+v", tph.CodingStyle)
		}
		if !tph.Overrides() {
			t.Error("Overrides reports that nothing here changes the tile")
		}

		// A tile's later tile-part headers add to the same record: one POC
		// may appear in each, and together they are the tile's progressions.
		if err := ParseTilePartHeader(main, seg(POC, 2, 0, 0, 1, 9, 3, 0), tph); err != nil {
			t.Fatal(err)
		}
		if len(tph.ProgressionOrderChanges) != 2 || tph.ProgressionOrderChanges[1].ResolutionStart != 2 {
			t.Errorf("a second tile-part's POC was not appended: %+v", tph.ProgressionOrderChanges)
		}
	})

	t.Run("PLT and COM change nothing", func(t *testing.T) {
		tph := &TilePartHeader{}
		segs := append(seg(PLT, 0, 0x05, 0x81, 0x00), seg(COM, 0, 0, 0xFF, 0x90, 0xFF, 0x93)...)
		if err := ParseTilePartHeader(main, segs, tph); err != nil {
			t.Fatal(err)
		}
		if tph.Overrides() {
			t.Errorf("a header of PLT and COM is reported as changing the tile: %+v", tph)
		}
	})

	t.Run("an empty PPT is still a PPT", func(t *testing.T) {
		tph := &TilePartHeader{}
		if err := ParseTilePartHeader(main, seg(PPT, 0), tph); err != nil {
			t.Fatal(err)
		}
		if !tph.HasPackedPacketHeaders || !tph.Overrides() {
			t.Error("a PPT with no packed headers was not recorded")
		}
	})

	t.Run("malformed headers are errors", func(t *testing.T) {
		for name, segs := range map[string][]byte{
			"bytes that are not a marker":       {0x12, 0x34, 0x00, 0x02},
			"an RGN naming a missing component": seg(RGN, 9, 0, 7),
			"an RGN of an undefined style":      seg(RGN, 0, 3, 7),
			"a segment cut short":               seg(QCD, 0x60, 0x40)[:5],
			"a COD too short to hold SPcod":     seg(COD, 0, 0, 0, 1),
			// Lpoc counts itself, so nothing below two is a length; one used to
			// reach make as a negative entry count.
			"a POC whose length is below two": {0xFF, 0x5F, 0x00, 0x01},
		} {
			if err := ParseTilePartHeader(main, segs, &TilePartHeader{}); err == nil {
				t.Errorf("%s: no error", name)
			}
		}
	})

	t.Run("257 components widen the component index", func(t *testing.T) {
		tph := &TilePartHeader{}
		// Crgn is two bytes from 257 components up (Table A.24).
		if err := ParseTilePartHeader(mainFor(t, 300), seg(RGN, 1, 3, 0, 9), tph); err != nil {
			t.Fatal(err)
		}
		if tph.ROIShift[259] != 9 {
			t.Errorf("RGN read as %v, want a shift of 9 on component 259", tph.ROIShift)
		}
	})
}

// TestForTilePrecedence checks which marker segment is in force for a tile
// and component: tile-part COC, then tile-part COD, then main COC, then main
// COD, and the same for QCC and QCD (A.6.2, A.6.5).
func TestForTilePrecedence(t *testing.T) {
	main := mainFor(t, 4)
	main.CodingStyle.NumDecompositions = 5
	main.CodingStyle.NumLayers = 3
	main.CodingStyle.CodingStyle = CodingStyleSOP
	main.ComponentCodingStyles[1] = CodingStyleComponent{
		ComponentIndex: 1, NumDecompositions: 4, CodingStyle: CodingStylePrecincts,
		PrecinctSizes: []PrecinctSize{{1, 1}},
	}
	main.Quantization.NumGuardBits = 2 << 5
	main.ComponentQuantization[1] = QuantizationComponent{ComponentIndex: 1, NumGuardBits: 3 << 5}
	main.ROIShift = []uint8{0, 3, 0, 0}
	main.ProgressionOrderChanges = []ProgressionOrderChange{{ProgressionOrder: 1}}

	levels := func(h *Header) [4]uint8 {
		var out [4]uint8
		for c := range out {
			out[c] = h.CodingStyleFor(c).NumDecompositions
		}
		return out
	}
	guards := func(h *Header) [4]int {
		var out [4]int
		for c := range out {
			out[c] = h.QuantizationFor(c).GuardBits()
		}
		return out
	}

	if got := levels(main); got != [4]uint8{5, 4, 5, 5} {
		t.Errorf("main header decomposition levels by component: %v", got)
	}
	// A COC supplies the precinct bit and the SPcoc parameters; the layer
	// count and the SOP bit stay the COD's.
	if cs := main.CodingStyleFor(1); cs.NumLayers != 3 || cs.CodingStyle != CodingStyleSOP|CodingStylePrecincts || len(cs.PrecinctSizes) != 1 {
		t.Errorf("component 1's coding style: %+v", cs)
	}
	if cs := main.CodingStyleFor(0); cs.CodingStyle != CodingStyleSOP || cs.PrecinctSizes != nil {
		t.Errorf("component 0's coding style: %+v", cs)
	}

	// A tile-part COC and QCC alone: only their components change.
	tph := &TilePartHeader{
		ComponentCodingStyles: map[uint16]CodingStyleComponent{2: {ComponentIndex: 2, NumDecompositions: 2}},
		ComponentQuantization: map[uint16]QuantizationComponent{2: {ComponentIndex: 2, NumGuardBits: 5 << 5}},
		ROIShift:              map[uint16]uint8{2: 9},
	}
	h := main.ForTile(tph)
	if got := levels(h); got != [4]uint8{5, 4, 2, 5} {
		t.Errorf("with a tile-part COC: %v", got)
	}
	if got := guards(h); got != [4]int{2, 3, 5, 2} {
		t.Errorf("with a tile-part QCC: %v", got)
	}
	if !bytes.Equal(h.ROIShift, []uint8{0, 3, 9, 0}) {
		t.Errorf("with a tile-part RGN: %v", h.ROIShift)
	}
	if len(h.ProgressionOrderChanges) != 1 || h.ProgressionOrderChanges[0].ProgressionOrder != 1 {
		t.Errorf("with no tile-part POC the main header's stands: %+v", h.ProgressionOrderChanges)
	}

	// A tile-part COD and QCD replace the main header's defaults and its
	// per-component segments alike; the tile's own COC and QCC still win.
	tph.CodingStyle = &CodingStyleDefault{NumDecompositions: 3, NumLayers: 7}
	tph.Quantization = &QuantizationDefault{NumGuardBits: 4 << 5}
	tph.ProgressionOrderChanges = []ProgressionOrderChange{{ProgressionOrder: 2}, {ProgressionOrder: 3}}
	h = main.ForTile(tph)
	if got := levels(h); got != [4]uint8{3, 3, 2, 3} {
		t.Errorf("with a tile-part COD and COC: %v", got)
	}
	if got := guards(h); got != [4]int{4, 4, 5, 4} {
		t.Errorf("with a tile-part QCD and QCC: %v", got)
	}
	if h.CodingStyle.NumLayers != 7 {
		t.Errorf("the tile's layer count is %d, want its COD's 7", h.CodingStyle.NumLayers)
	}
	if len(h.ProgressionOrderChanges) != 2 || h.ProgressionOrderChanges[0].ProgressionOrder != 2 {
		t.Errorf("a tile-part POC replaces the main header's: %+v", h.ProgressionOrderChanges)
	}

	// None of it reaches back into the main header.
	if got := levels(main); got != [4]uint8{5, 4, 5, 5} {
		t.Errorf("ForTile changed the main header: %v", got)
	}
	if !bytes.Equal(main.ROIShift, []uint8{0, 3, 0, 0}) {
		t.Errorf("ForTile changed the main header's ROI shifts: %v", main.ROIShift)
	}
}
