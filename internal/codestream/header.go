package codestream

import (
	"errors"
	"fmt"
	"math/bits"
	"sort"
)

// Header represents the main header of a JPEG 2000 codestream.
type Header struct {
	// SIZ marker data
	Profile       uint16
	ImageWidth    uint32
	ImageHeight   uint32
	ImageXOffset  uint32
	ImageYOffset  uint32
	TileWidth     uint32
	TileHeight    uint32
	TileXOffset   uint32
	TileYOffset   uint32
	NumComponents uint16
	ComponentInfo []ComponentInfo

	// ROIShift is the max-shift value from an RGN marker, per component, or 0
	// where no RGN applies. See H.2: coefficients belonging to the region of
	// interest are scaled up by this many bits before encoding, and a decoder
	// must scale them back down. The decoder does not: it decodes a
	// code-block that carries nothing below the shift, for which leaving the
	// shift out is exact, and refuses any other. See checkROIBlock in the
	// package above.
	ROIShift []uint8

	// Derived values
	NumTilesX uint32
	NumTilesY uint32

	// COD marker data (default coding style)
	CodingStyle CodingStyleDefault

	// QCD marker data (default quantization)
	Quantization QuantizationDefault

	// Optional per-component coding styles (COC markers)
	ComponentCodingStyles map[uint16]CodingStyleComponent

	// Optional per-component quantization (QCC markers). In the header of a
	// tile it holds the QCCs of the tile's own tile-part headers; see
	// QuantizationFor, which is what says which is in force.
	ComponentQuantization map[uint16]QuantizationComponent

	// mainQuantization is, in the header of a tile without a QCD of its own,
	// the QCCs of the main header, which come after the tile's.
	mainQuantization map[uint16]QuantizationComponent

	// wide is WideSamples once SettleWideSamples has worked it out.
	wide *bool

	// CAP marker data (extended capabilities)
	Capabilities *CapabilitiesMarker

	// NLT markers (non-linearity point transform)
	NLTMarkers []NLTMarker

	// Optional markers
	ProgressionOrderChanges []ProgressionOrderChange
	TileLengths             []TileLength
	PacketLengths           []uint32
	PackedPacketHeaders     []byte
	Comment                 string
	CommentType             uint16

	// HasPackedPacketHeaders records that the main header carries at least one
	// PPM marker segment, which moves every packet header of the codestream
	// out of the tile data (A.7.4). It is separate from PackedPacketHeaders
	// because a PPM segment may be empty.
	HasPackedPacketHeaders bool

	// HasPPT records a PPT marker segment in the main header, where Table A.2
	// does not allow one. What it holds is packet headers wherever it stands
	// (A.7.5), so they are not in the tile data.
	HasPPT bool

	// Extensions lists what the marker segments of the main header show of
	// other parts of the standard; see UnsupportedExtension.
	Extensions []Extension

	// Length is where the main header ends: the offset of the first SOT marker
	// from the SOC marker. It is 0 in a header no parser read.
	Length int
}

// ComponentInfo holds per-component size information from the SIZ marker.
type ComponentInfo struct {
	// Bit depth of the component (Ssiz).
	// If bit 7 is set, the component is signed.
	BitDepth uint8

	// Horizontal subsampling factor (XRsiz).
	SubsamplingX uint8

	// Vertical subsampling factor (YRsiz).
	SubsamplingY uint8
}

// Precision returns the bit precision (1-38).
func (c ComponentInfo) Precision() int {
	return int(c.BitDepth&0x7F) + 1
}

// IsSigned returns true if the component values are signed.
func (c ComponentInfo) IsSigned() bool {
	return c.BitDepth&0x80 != 0
}

// CodingStyleDefault holds data from the COD marker.
type CodingStyleDefault struct {
	// Scod: Coding style flags
	CodingStyle uint8

	// SGcod: Style for progressions
	ProgressionOrder    uint8
	NumLayers           uint16
	MultipleComponentXf uint8

	// SPcod: Coding parameters
	NumDecompositions  uint8
	CodeBlockWidthExp  uint8
	CodeBlockHeightExp uint8
	CodeBlockStyle     uint8
	WaveletTransform   uint8

	// Precinct sizes (if CodingStylePrecincts is set)
	PrecinctSizes []PrecinctSize
}

// codeBlockDim converts a code-block exponent (xcb-2 / ycb-2) to a dimension.
// The exponent is clamped to the range the standard allows so that the result
// is always in [4, 1024]. An unclamped shift would silently produce 0 for a
// file-supplied exponent of 62 or more (Go defines an over-wide shift as 0),
// and every caller divides by this value.
func codeBlockDim(exp uint8) int {
	if exp > MaxCodeBlockExp {
		exp = MaxCodeBlockExp
	}
	return 1 << (exp + 2)
}

// CodeBlockWidth returns the code block width.
func (c CodingStyleDefault) CodeBlockWidth() int {
	return codeBlockDim(c.CodeBlockWidthExp)
}

// CodeBlockHeight returns the code block height.
func (c CodingStyleDefault) CodeBlockHeight() int {
	return codeBlockDim(c.CodeBlockHeightExp)
}

// Layers returns the number of quality layers, which ValidateLayers holds to at
// least one in every header that is read.
func (c CodingStyleDefault) Layers() int { return int(c.NumLayers) }

// ValidateLayers refuses a layer count of zero, which ISO/IEC 15444-1 Table
// A.14 does not have: it gives 1 to 65,535, all else the field can hold. Zero
// was read as one layer, and a file of three came back with one of them
// decoded and no error (defect 152). A COD in a tile-part header is checked
// where it is applied to its tile.
func (c CodingStyleDefault) ValidateLayers() error {
	if c.NumLayers == 0 {
		return errors.New("COD: 0 quality layers is outside the range 1 to 65535")
	}
	return nil
}

// UsesHT reports whether the code-blocks this coding style governs are coded
// with the HT block coder, which is what bit 6 of the code-block style says
// (ISO/IEC 15444-15). The CAP marker segment says less: that the codestream
// may hold HT code-blocks somewhere. A codestream can carry one and still code
// a tile-component with the Part 1 coder, so a decoder that takes CAP as the
// answer runs MQ codewords through the HT decoder.
func (c CodingStyleDefault) UsesHT() bool {
	return c.CodeBlockStyle&CodeBlockHT != 0
}

// NumResolutions returns the number of resolution levels.
func (c CodingStyleDefault) NumResolutions() int {
	return int(c.NumDecompositions) + 1
}

// IsReversible returns true if the 5-3 reversible wavelet is used.
func (c CodingStyleDefault) IsReversible() bool {
	return c.WaveletTransform == 1
}

// PrecinctSize holds the precinct dimensions for a resolution level.
type PrecinctSize struct {
	WidthExp  uint8 // PPx: width exponent
	HeightExp uint8 // PPy: height exponent
}

// CodingStyleComponent holds data from a COC marker.
type CodingStyleComponent struct {
	ComponentIndex     uint16
	CodingStyle        uint8
	NumDecompositions  uint8
	CodeBlockWidthExp  uint8
	CodeBlockHeightExp uint8
	CodeBlockStyle     uint8
	WaveletTransform   uint8
	PrecinctSizes      []PrecinctSize
}

// QuantizationDefault holds data from the QCD marker.
type QuantizationDefault struct {
	// Sqcd: Quantization style and guard bits
	QuantizationStyle uint8
	// NumGuardBits holds the raw Sqcd byte; the guard-bit count lives in its
	// top three bits and is returned by GuardBits. The parser used to store
	// the already-shifted count here, so GuardBits shifted a second time and
	// reported zero guard bits for every codestream, which in turn made the
	// per-band Mb (and so the decoded bit-plane count) too small.
	NumGuardBits uint8

	// SPqcd: Step sizes
	// For no quantization: only exponents
	// For scalar: mantissa and exponent pairs
	StepSizes []StepSize
}

// Style returns the quantization style (0, 1, or 2).
func (q QuantizationDefault) Style() uint8 {
	return q.QuantizationStyle & 0x1F
}

// GuardBits returns the number of guard bits.
func (q QuantizationDefault) GuardBits() int {
	return int(q.NumGuardBits >> 5)
}

// StepSize represents a quantization step size.
type StepSize struct {
	Mantissa uint16 // 11-bit mantissa
	Exponent uint8  // 5-bit exponent
}

// QuantizationComponent holds data from a QCC marker.
type QuantizationComponent struct {
	ComponentIndex    uint16
	QuantizationStyle uint8
	NumGuardBits      uint8
	StepSizes         []StepSize
}

// ProgressionOrderChange holds data from a POC marker.
type ProgressionOrderChange struct {
	ResolutionStart  uint8
	ComponentStart   uint16
	LayerEnd         uint16
	ResolutionEnd    uint8
	ComponentEnd     uint16
	ProgressionOrder uint8
}

// TileLength holds tile-part length information from TLM marker.
type TileLength struct {
	TileIndex uint16
	Length    uint32
}

// CapabilitiesMarker holds data from the CAP marker (extended capabilities).
// This marker is used to signal HTJ2K (Part 15) and other extended features.
type CapabilitiesMarker struct {
	// Pcap is a 32-bit field indicating which extended capabilities are used.
	// Bit 15 (0x00020000) indicates HTJ2K (Part 15) is used when set.
	Pcap uint32

	// CCAPi contains extended component capabilities.
	// Each pair of bytes provides additional information for components.
	CCAPi []uint16
}

// ccap returns the Ccap field of a part of the standard. There is one for each
// bit set in Pcap, in the order of the parts, the first bit being Part 1's.
func (c *CapabilitiesMarker) ccap(part int) (field uint16, ok bool) {
	if c == nil || c.Pcap&(1<<(32-part)) == 0 {
		return 0, false
	}
	i := bits.OnesCount32(c.Pcap >> (33 - part))
	if i >= len(c.CCAPi) {
		return 0, false
	}
	return c.CCAPi[i], true
}

// CapPcapHTJ2K is the bit in Pcap indicating HTJ2K (Part 15) is used.
// When this bit is set, the codestream uses the High-Throughput block coder.
//
// Pcap bits are numbered from the most significant bit: bit i corresponds to
// Part i+1 of the standard, so bit i has value 1<<(32-i). Part 15 is therefore
// bit 15 with value 1<<17 = 0x00020000. This constant previously held
// 0x00008000, which is 1<<15 and denotes bit 17 — two positions off. Streams
// written with the old value are not recognised as HTJ2K by any conforming
// decoder, and this library did not recognise conforming streams as HTJ2K.
// Verified against a codestream produced by OpenJPH, which emits 0x00020000.
const CapPcapHTJ2K uint32 = 0x00020000 // Bit 15, i.e. 1<<(32-15)

// CcapIrreversible is bit 5 of Ccap15: HT code-blocks can be used with the
// irreversible transform (ISO/IEC 15444-15 A.3.6).
const CcapIrreversible uint16 = 0x0020

// NLTMarker holds data from an NLT (Non-Linearity point Transform) marker.
// NLT Type 3 is used for IEEE 754 float data encoded as int32 bit patterns,
// which a decoder gets back from the coded words by a two's complement to
// sign-magnitude transform.
type NLTMarker struct {
	ComponentIndex uint16
	BitDepth       uint8 // BDnlt: bit 7 = signed, bits 0-6 = depth-1
	TransformType  uint8 // Tnlt: which non-linearity, one of the NLTType values
}

// The values of Tnlt, which says which non-linearity an NLT marker segment
// describes (ISO/IEC 15444-2 A.3.10; the names are OpenJPH's, from
// ojph_params.h). Types 0 and 3 take no parameters, so their segment is the
// six bytes of Lnlt, Cnlt, BDnlt and Tnlt. The gamma and lookup-table types
// carry their parameters after Tnlt.
//
// Only type 3 is decoded. HasNLT and NLTPrecision do not look at the type: a
// decoder has to refuse a segment of any other type before it relies on
// them, which the root package does where it refuses everything else.
const (
	NLTTypeNone             uint8 = 0 // no non-linearity for the component
	NLTTypeGamma            uint8 = 1 // a gamma-style curve
	NLTTypeLUT              uint8 = 2 // a lookup table
	NLTTypeBinaryComplement uint8 = 3 // two's complement to sign-magnitude on decoding, as float samples use
)

// NLTAllComponents is the Cnlt value that applies one NLT marker segment to
// every component of the image (ISO/IEC 15444-2 A.3.10). It is what OpenJPH
// writes for a float codestream, so a decoder that reads Cnlt as a plain
// component index rejects every conforming float file it is given: 65535 is
// out of range for any image, and validateAuxMarkers used to say so.
const NLTAllComponents = 0xFFFF

// Covers reports whether this marker segment applies to the given component.
func (n NLTMarker) Covers(component int) bool {
	return n.ComponentIndex == NLTAllComponents || int(n.ComponentIndex) == component
}

// HasNLT reports whether a component's samples go through the point transform of
// an NLT marker segment: whether one covers the component and the component is
// signed. ISO/IEC 15444-2 K.2.3 has type 3 change negative values only, and says
// of an unsigned component that the segment is "intentionally the identity
// transformation". Such a file is the one without the segment, and nothing here
// says that its samples are floating point (defect 113).
func (h *Header) HasNLT(component int) bool {
	_, ok := h.NLTPrecision(component)
	return ok
}

// NLTPrecision returns the width the point transform of an NLT marker segment runs
// at for the given component, and whether the component has one that does anything;
// see HasNLT. The width is the component's own depth: Validate holds the BDnlt of
// the segment the component goes by to it, and is the one place that says which
// segment that is.
func (h *Header) NLTPrecision(component int) (int, bool) {
	if component >= len(h.ComponentInfo) || !h.ComponentInfo[component].IsSigned() {
		return 0, false
	}
	for _, nlt := range h.NLTMarkers {
		if nlt.Covers(component) {
			return h.ComponentInfo[component].Precision(), true
		}
	}
	return 0, false
}

// TilePartHeader represents a tile-part header.
type TilePartHeader struct {
	// Optional tile-specific coding parameters
	CodingStyle             *CodingStyleDefault
	ComponentCodingStyles   map[uint16]CodingStyleComponent
	Quantization            *QuantizationDefault
	ComponentQuantization   map[uint16]QuantizationComponent
	ProgressionOrderChanges []ProgressionOrderChange
	PackedPacketHeaders     []byte

	// ROIShift is the max-shift value of each RGN marker segment in the
	// tile-part headers, by component.
	ROIShift map[uint16]uint8

	// HasPackedPacketHeaders records a PPT marker segment, which moves the
	// tile's packet headers out of its data (A.7.5).
	HasPackedPacketHeaders bool

	// HasPPM records a PPM marker segment, which Table A.2 allows in the main
	// header alone. What it holds is packet headers wherever it stands (A.7.4).
	HasPPM bool

	// HasNLT records an NLT marker segment, which is in force for the tile in
	// front of those of the main header (ISO/IEC 15444-2 A.3.10).
	HasNLT bool

	// Extensions is Header.Extensions for the tile-part headers.
	Extensions []Extension
}

// Overrides reports whether the tile-part headers declared anything that
// changes how the tile is decoded. PLT and COM do not, and are not recorded.
func (t *TilePartHeader) Overrides() bool {
	return t.CodingStyle != nil || len(t.ComponentCodingStyles) > 0 ||
		t.Quantization != nil || len(t.ComponentQuantization) > 0 ||
		len(t.ProgressionOrderChanges) > 0 || len(t.ROIShift) > 0 ||
		t.HasPackedPacketHeaders || t.HasPPM || t.HasNLT || len(t.Extensions) > 0
}

// CodingStyleFor returns the coding style in force for one component: the
// COD's, with the parameters of that component's COC in place of the COD's
// where it has one (A.6.2). A COC carries the precinct bit of the coding style
// and the SPcoc parameters and nothing else, so the progression order, the
// layer count, the component transform and the SOP and EPH bits stay the
// COD's.
func (h *Header) CodingStyleFor(component int) CodingStyleDefault {
	cs := h.CodingStyle
	coc, ok := h.ComponentCodingStyles[uint16(component)]
	if !ok || component < 0 || component > 0xFFFF {
		return cs
	}
	cs.CodingStyle = cs.CodingStyle&^CodingStylePrecincts | coc.CodingStyle&CodingStylePrecincts
	cs.NumDecompositions = coc.NumDecompositions
	cs.CodeBlockWidthExp = coc.CodeBlockWidthExp
	cs.CodeBlockHeightExp = coc.CodeBlockHeightExp
	cs.CodeBlockStyle = coc.CodeBlockStyle
	cs.WaveletTransform = coc.WaveletTransform
	cs.PrecinctSizes = coc.PrecinctSizes
	return cs
}

// QuantizationFor returns the quantization in force for one component, and is
// the one place that says which it is. A QCC of the tile comes before a QCD of
// the tile, that before a QCC of the main header, and the main header's QCD is
// last (ISO/IEC 15444-1 A.6.4 and A.6.5). ForTile leaves out of a tile's header
// what a QCD of the tile's own comes before.
func (h *Header) QuantizationFor(component int) QuantizationDefault {
	qcc, ok := h.qccFor(component)
	if !ok {
		return h.Quantization
	}
	return QuantizationDefault{
		QuantizationStyle: qcc.QuantizationStyle,
		NumGuardBits:      qcc.NumGuardBits,
		StepSizes:         qcc.StepSizes,
	}
}

// qccFor returns the QCC in force for a component, or false where the QCD is.
func (h *Header) qccFor(component int) (QuantizationComponent, bool) {
	if component < 0 || component > 0xFFFF {
		return QuantizationComponent{}, false
	}
	if qcc, ok := h.ComponentQuantization[uint16(component)]; ok {
		return qcc, true
	}
	qcc, ok := h.mainQuantization[uint16(component)]
	return qcc, ok
}

// ForTile returns the header in force for a tile whose tile-part headers
// declared t. A marker segment in a tile-part header overrides the main
// header's for that tile, and in either header a per-component segment
// overrides the default, so the order of precedence is tile-part COC, tile-part
// COD, main COC, main COD, and the same for QCC and QCD (A.6.2, A.6.5). A
// tile's RGN replaces the main header's for its component (A.6.3) and a tile's
// POC replaces the main header's whole list (A.6.6).
func (h *Header) ForTile(t *TilePartHeader) *Header {
	out := *h

	out.ComponentCodingStyles = make(map[uint16]CodingStyleComponent)
	if t.CodingStyle != nil {
		out.CodingStyle = *t.CodingStyle
	} else {
		for c, coc := range h.ComponentCodingStyles {
			out.ComponentCodingStyles[c] = coc
		}
	}
	for c, coc := range t.ComponentCodingStyles {
		out.ComponentCodingStyles[c] = coc
	}

	// The main header's QCCs are shared and not copied. A tile's header is
	// kept for the read, and a codestream may have as many tiles as it has
	// QCCs.
	out.wide = nil
	out.ComponentQuantization = make(map[uint16]QuantizationComponent, len(t.ComponentQuantization))
	if t.Quantization != nil {
		out.Quantization = *t.Quantization
	} else {
		out.mainQuantization = h.ComponentQuantization
	}
	for c, qcc := range t.ComponentQuantization {
		out.ComponentQuantization[c] = qcc
	}

	if len(t.ROIShift) > 0 {
		out.ROIShift = make([]uint8, h.NumComponents)
		copy(out.ROIShift, h.ROIShift)
		for c, s := range t.ROIShift {
			if int(c) < len(out.ROIShift) {
				out.ROIShift[c] = s
			}
		}
	}
	if len(t.ProgressionOrderChanges) > 0 {
		out.ProgressionOrderChanges = t.ProgressionOrderChanges
	}
	return &out
}

// MaxPrecision returns the largest component precision the SIZ marker
// declares. The QCD marker carries one default set of step sizes for every
// component, so the nominal dynamic range those step sizes are relative to has
// to be a single number; this encoder writes them against the widest component
// and the decoder reads them the same way.
func (h *Header) MaxPrecision() int {
	m := 0
	for _, ci := range h.ComponentInfo {
		if p := ci.Precision(); p > m {
			m = p
		}
	}
	if m == 0 {
		m = 8
	}
	return m
}

// Validate checks the header for consistency. The error is an UnsupportedError
// where the header is a valid one that this library has no room for.
//
// Every field checked here is read verbatim from the file and later used to
// size an allocation, index a slice, or divide, so a header that does not pass
// this function must never reach the tile decoder. The checks are structural
// only: limits that depend on how many bytes the input actually contains are
// applied separately by the decoder, so that metadata-only reads of a
// truncated file still work.
func (h *Header) Validate() error {
	if err := h.validateSIZ(); err != nil {
		return err
	}
	if err := h.validateCodingStyles(); err != nil {
		return err
	}
	if err := h.validateQuantization(); err != nil {
		return err
	}
	if err := h.validateAcrossSegments(); err != nil {
		return err
	}
	if err := h.validateAuxMarkers(); err != nil {
		return err
	}
	// Last, since the header is a valid one with these too.
	if err := h.eachQuantization(QuantizationDefault.supported); err != nil {
		return err
	}
	// Table A.9 allows both up to 2^32-1.
	if h.ImageWidth > MaxDimension || h.ImageHeight > MaxDimension {
		return &UnsupportedError{fmt.Sprintf("an image that ends at %dx%d on the reference grid (Xsiz and Ysiz), past this library's limit of %d,",
			h.ImageWidth, h.ImageHeight, uint32(MaxDimension))}
	}
	return nil
}

// validateAcrossSegments checks what one marker segment says against another.
// Nothing is asked of a header that uses another part of the standard, whose
// fields may mean something else.
func (h *Header) validateAcrossSegments() error {
	if h.UnsupportedExtension() != "" {
		return nil
	}
	if err := h.validateHTOnly(); err != nil {
		return err
	}
	if err := h.validateComponentTransform(); err != nil {
		return err
	}
	return h.validateNLTDepth()
}

// validateHTOnly refuses a codestream whose CAP says that every code-block is an
// HT code-block and whose COD or COC says that a component has none: Ccap15 with
// its two top bits clear (ISO/IEC 15444-15 Table A.2) and a code-block style with
// bit 6 clear (A.4).
//
// The code-block style was believed. Where the blocks were HT the Part 1 decoder
// read them, and 10,701 of 10,800 samples came back wrong with no error (defect
// 166). Where it is the CAP that is wrong the file did decode, and is refused as
// well: nothing in a header says which of the two is.
func (h *Header) validateHTOnly() error {
	ccap, ok := h.Capabilities.ccap(15)
	if !ok || ccap>>14 != 0 {
		return nil
	}
	for c := 0; c < int(h.NumComponents); c++ {
		if style := h.CodingStyleFor(c).CodeBlockStyle; style&CodeBlockHT == 0 {
			return fmt.Errorf("CAP says that every code-block is an HT code-block (Ccap15 0x%04X), and the coding style of component %d "+
				"that none of its is (0x%02X); ISO/IEC 15444-15 Table A.2 and A.4 do not allow both", ccap, c, style)
		}
	}
	return nil
}

// validateComponentTransform refuses the component transform over components on
// different grids. It takes a sample from each of the first three and gives one
// to each, and they "shall have the same separation on the reference grid"
// (ISO/IEC 15444-1 G.2 and G.3). It was undone over planes of different sizes,
// with no error: 4,590 of 4,608 samples of a 4:2:0 file were wrong (defect 169).
//
// The two clauses ask for one bit depth as well. A file whose third component is
// a bit deeper decodes as OpenJPEG decodes it, and is not refused. Nor is the
// transform in an image of fewer than three components, where it is not done.
func (h *Header) validateComponentTransform() error {
	if h.CodingStyle.MultipleComponentXf == 0 || h.NumComponents < 3 {
		return nil
	}
	a := h.ComponentInfo[0]
	for c, b := range h.ComponentInfo[1:3] {
		if a.SubsamplingX != b.SubsamplingX || a.SubsamplingY != b.SubsamplingY {
			return fmt.Errorf("COD: a component transform over components on different grids, which ISO/IEC 15444-1 G.2 and G.3 "+
				"do not allow (component %d is subsampled %dx%d, component 0 %dx%d)",
				c+1, b.SubsamplingX, b.SubsamplingY, a.SubsamplingX, a.SubsamplingY)
		}
	}
	return nil
}

// validateNLTDepth refuses an NLT marker segment of type 3 whose BDnlt is not the
// Ssiz of a component it is for. The transform keeps the depth and the sign of
// its samples, so the two "shall be equal" (ISO/IEC 15444-2 K.2.3). With a
// multiple component transform it is the depth of a CBD segment instead, and that
// file is not asked: see validateAcrossSegments.
//
// A segment for every component is not for one that has a segment of its own.
// A.3.10 allows a header one segment for each component and one for all. Where
// there are two, OpenJPH 0.33.0 goes by the last, and so does this.
func (h *Header) validateNLTDepth() error {
	if len(h.NLTMarkers) == 0 {
		return nil
	}
	// Found in one pass over the segments, of which a file may have as many as it
	// has bytes for.
	all := -1
	own := map[int]int{}
	for i, n := range h.NLTMarkers {
		if n.ComponentIndex == NLTAllComponents {
			all = i
			continue
		}
		own[int(n.ComponentIndex)] = i
	}
	for c, info := range h.ComponentInfo {
		i, ok := own[c]
		if !ok {
			i = all
		}
		if i < 0 {
			continue
		}
		if n := h.NLTMarkers[i]; n.TransformType == NLTTypeBinaryComplement && n.BitDepth != info.BitDepth {
			return fmt.Errorf("NLT type 3 over a depth or sign other than the component's, which ISO/IEC 15444-2 K.2.3 "+
				"does not allow (component %d: BDnlt 0x%02x, Ssiz 0x%02x)", c, n.BitDepth, info.BitDepth)
		}
	}
	return nil
}

// validateSIZ checks the image grid: dimensions, origins, the tile grid and
// the per-component sample grid.
func (h *Header) validateSIZ() error {
	if h.ImageWidth == 0 || h.ImageHeight == 0 {
		return fmt.Errorf("invalid image dimensions: %dx%d", h.ImageWidth, h.ImageHeight)
	}

	// Xsiz > XOsiz and Ysiz > YOsiz (ISO/IEC 15444-1 A.5.1). Without this the
	// width computation Xsiz-XOsiz wraps around and yields a multi-gigabyte
	// allocation for a tiny file.
	if h.ImageXOffset >= h.ImageWidth {
		return fmt.Errorf("SIZ: image X offset %d must be less than image width %d",
			h.ImageXOffset, h.ImageWidth)
	}
	if h.ImageYOffset >= h.ImageHeight {
		return fmt.Errorf("SIZ: image Y offset %d must be less than image height %d",
			h.ImageYOffset, h.ImageHeight)
	}

	if h.TileWidth == 0 || h.TileHeight == 0 {
		return fmt.Errorf("invalid tile dimensions: %dx%d", h.TileWidth, h.TileHeight)
	}
	// Neither has a limit of ours: Table A.9 allows both up to 2^32-1, and
	// TileBounds holds a tile to the image.

	// XTOsiz <= XOsiz and XTOsiz + XTsiz > XOsiz (A.5.1). A tile origin past
	// the image origin makes tile bounds run backwards, which then sizes a
	// negative-length coefficient slice.
	if h.TileXOffset > h.ImageXOffset {
		return fmt.Errorf("SIZ: tile X offset %d must not exceed image X offset %d",
			h.TileXOffset, h.ImageXOffset)
	}
	if h.TileYOffset > h.ImageYOffset {
		return fmt.Errorf("SIZ: tile Y offset %d must not exceed image Y offset %d",
			h.TileYOffset, h.ImageYOffset)
	}
	if uint64(h.TileXOffset)+uint64(h.TileWidth) <= uint64(h.ImageXOffset) {
		return fmt.Errorf("SIZ: tile X offset %d plus tile width %d must exceed image X offset %d",
			h.TileXOffset, h.TileWidth, h.ImageXOffset)
	}
	if uint64(h.TileYOffset)+uint64(h.TileHeight) <= uint64(h.ImageYOffset) {
		return fmt.Errorf("SIZ: tile Y offset %d plus tile height %d must exceed image Y offset %d",
			h.TileYOffset, h.TileHeight, h.ImageYOffset)
	}

	// The tile grid must be describable: Isot is a 16-bit field, so an image
	// can hold at most 65535 tiles.
	tilesX := ceilDivU32(h.ImageWidth-h.TileXOffset, h.TileWidth)
	tilesY := ceilDivU32(h.ImageHeight-h.TileYOffset, h.TileHeight)
	if tilesX == 0 || tilesY == 0 {
		return fmt.Errorf("SIZ: degenerate tile grid %dx%d", tilesX, tilesY)
	}
	if tilesX > MaxTiles || tilesY > MaxTiles || tilesX*tilesY > MaxTiles {
		return fmt.Errorf("SIZ: tile grid %dx%d exceeds the %d tile limit",
			tilesX, tilesY, MaxTiles)
	}

	if h.NumComponents == 0 || h.NumComponents > MaxComponents {
		return fmt.Errorf("invalid number of components: %d", h.NumComponents)
	}
	if len(h.ComponentInfo) != int(h.NumComponents) {
		return fmt.Errorf("component info mismatch: expected %d, got %d",
			h.NumComponents, len(h.ComponentInfo))
	}

	for i, comp := range h.ComponentInfo {
		if comp.SubsamplingX == 0 || comp.SubsamplingY == 0 {
			return fmt.Errorf("component %d: invalid subsampling: %dx%d",
				i, comp.SubsamplingX, comp.SubsamplingY)
		}
		prec := comp.Precision()
		if prec < 1 || prec > MaxPrecision {
			return fmt.Errorf("component %d: invalid precision: %d", i, prec)
		}
		// The component sample grid must be non-empty, otherwise the tile
		// component bounds collapse or invert.
		if ceilDivU32(h.ImageWidth, uint32(comp.SubsamplingX)) <= ceilDivU32(h.ImageXOffset, uint32(comp.SubsamplingX)) {
			return fmt.Errorf("component %d: subsampling %d leaves an empty sample grid in X",
				i, comp.SubsamplingX)
		}
		if ceilDivU32(h.ImageHeight, uint32(comp.SubsamplingY)) <= ceilDivU32(h.ImageYOffset, uint32(comp.SubsamplingY)) {
			return fmt.Errorf("component %d: subsampling %d leaves an empty sample grid in Y",
				i, comp.SubsamplingY)
		}
	}

	return nil
}

// validateCodingStyles checks the COD marker and every COC override.
func (h *Header) validateCodingStyles() error {
	c := h.CodingStyle
	if err := validateCodingParams("COD", c.CodingStyle, c.NumDecompositions,
		c.CodeBlockWidthExp, c.CodeBlockHeightExp, c.PrecinctSizes); err != nil {
		return err
	}
	if c.ProgressionOrder > MaxProgressionOrder {
		return fmt.Errorf("COD: progression order %d is not defined (max %d)",
			c.ProgressionOrder, MaxProgressionOrder)
	}

	if err := c.ValidateLayers(); err != nil {
		return err
	}

	for _, idx := range byComponent(h.ComponentCodingStyles) {
		coc := h.ComponentCodingStyles[idx]
		if int(idx) >= int(h.NumComponents) {
			return fmt.Errorf("COC: component index %d is out of range (%d components)",
				idx, h.NumComponents)
		}
		if err := validateCodingParams(fmt.Sprintf("COC component %d", idx),
			coc.CodingStyle, coc.NumDecompositions,
			coc.CodeBlockWidthExp, coc.CodeBlockHeightExp, coc.PrecinctSizes); err != nil {
			return err
		}
	}
	return nil
}

// byComponent returns the components m has something of, lowest first, so that a
// header with more than one at fault is always refused for the same one. A map is
// gone through in no fixed order, and the error named another of them from one run
// to the next.
func byComponent[V any](m map[uint16]V) []uint16 {
	out := make([]uint16, 0, len(m))
	for c := range m {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// validateCodingParams checks the SPcod/SPcoc parameters shared by COD and COC.
func validateCodingParams(what string, style, numDecomp, cbwExp, cbhExp uint8, precincts []PrecinctSize) error {
	if s := spcodExtension(what, numDecomp, 0); s != "" {
		return &UnsupportedError{s}
	}
	if numDecomp > MaxDecompositionLevels {
		return fmt.Errorf("%s: %d decomposition levels exceeds the %d limit",
			what, numDecomp, MaxDecompositionLevels)
	}
	if cbwExp > MaxCodeBlockExp {
		return fmt.Errorf("%s: code-block width exponent %d exceeds the %d limit",
			what, cbwExp, MaxCodeBlockExp)
	}
	if cbhExp > MaxCodeBlockExp {
		return fmt.Errorf("%s: code-block height exponent %d exceeds the %d limit",
			what, cbhExp, MaxCodeBlockExp)
	}
	if int(cbwExp)+int(cbhExp) > MaxCodeBlockExpSum {
		return fmt.Errorf("%s: code-block %dx%d exceeds the %d sample area limit",
			what, codeBlockDim(cbwExp), codeBlockDim(cbhExp), MaxCodeBlockArea)
	}
	if style&CodingStylePrecincts != 0 {
		if len(precincts) > MaxDecompositionLevels+1 {
			return fmt.Errorf("%s: %d precinct sizes for at most %d resolutions",
				what, len(precincts), MaxDecompositionLevels+1)
		}
		for i, p := range precincts {
			if p.WidthExp > MaxPrecinctExp || p.HeightExp > MaxPrecinctExp {
				return fmt.Errorf("%s: precinct %d exponent %d/%d exceeds the %d limit",
					what, i, p.WidthExp, p.HeightExp, MaxPrecinctExp)
			}
			// PPx=0 / PPy=0 is only legal for resolution level 0.
			if i > 0 && (p.WidthExp == 0 || p.HeightExp == 0) {
				return fmt.Errorf("%s: precinct %d has a zero exponent, which is only legal at resolution 0",
					what, i)
			}
		}
	}
	return nil
}

// validateQuantization checks the QCD and every QCC against the components each
// is in force for, whose decomposition levels say how many subbands there are.
//
// Nothing is asked of a header that uses another part of the standard: Part 2
// has decompositions with other subbands, and the codestream is not decoded.
func (h *Header) validateQuantization() error {
	for _, idx := range byComponent(h.ComponentQuantization) {
		if idx >= h.NumComponents {
			return fmt.Errorf("QCC: component index %d is out of range (%d components)",
				idx, h.NumComponents)
		}
	}
	return h.eachQuantization(QuantizationDefault.validate)
}

// eachQuantization calls f for the QCC in force for each component that has one,
// and for the QCD where a component has none, with the most decomposition levels
// it is used over. It stops at the first error. A header that uses another part
// of the standard has none that this package reads.
func (h *Header) eachQuantization(f func(q QuantizationDefault, what string, levels int) error) error {
	if h.UnsupportedExtension() != "" {
		return nil
	}
	most := -1 // the most levels of a component without a QCC
	for c := 0; c < int(h.NumComponents); c++ {
		levels := int(h.CodingStyleFor(c).NumDecompositions)
		if _, ok := h.qccFor(c); !ok {
			most = max(most, levels)
			continue
		}
		if err := f(h.QuantizationFor(c), fmt.Sprintf("QCC component %d", c), levels); err != nil {
			return err
		}
	}
	if most < 0 {
		return nil
	}
	return f(h.Quantization, "QCD", most)
}

// supported refuses a scalar derived quantization with a derived exponent below
// 0, or one that leaves a subband fewer than no bit-planes (Equation E-2).
//
// The header is a valid one. Equation E-5 gives the exponent of a subband as a
// difference, and ISO/IEC 15444-1 states no least value for it: the five bits of
// Table A.30 are those of the exponent that is signalled, which is that of LL.
// Nor does it for what E-2 makes of it. So it is one verdict for both.
// Nothing here has been held to a reference for it, and there is none to hold it
// to: opj_decompress takes such an exponent as 0, and ojph_expand does not read
// the derived style.
func (q QuantizationDefault) supported(what string, levels int) error {
	if q.Style() != QuantizationScalarDerived {
		return nil
	}
	// The exponents fall with the resolution, so the last is the least. Three
	// bytes stand for 97 subbands, and every component and tile may have them.
	if e := q.exponent(3 * levels); e < 0 {
		return &UnsupportedError{fmt.Sprintf("scalar derived quantization with an exponent below 0 "+
			"(%s: %d for LL gives %d after %d decomposition levels, ISO/IEC 15444-1 Equation E-5)",
			what, q.StepSizes[0].Exponent, e, levels)}
	}
	if mb := q.bitPlanes(3 * levels); mb < 0 {
		return &UnsupportedError{fmt.Sprintf("scalar derived quantization with a subband of %d magnitude bit-planes "+
			"(%s: %d for LL and %d guard bits, after %d decomposition levels, ISO/IEC 15444-1 Equations E-2 and E-5)",
			mb, what, q.StepSizes[0].Exponent, q.GuardBits(), levels)}
	}
	return nil
}

// validate checks a quantization for components of the given decomposition
// levels, which have one subband and three more for each level.
//
// There has to be a step size for each (Equations A-4 and A-5). There may be
// more: the note under A-4 says that subbands "can be truncated with no
// requirement to correct this marker segment". A step size that was not there
// used to be made up, an exponent in one place and a step of 1.0 in another.
//
// An exponent is five bits, 0 to 31 (Tables A.29 and A.30). One that is derived
// is no larger than the one it comes from, and can come out below 0: see
// supported.
//
// And a subband has G + exponent - 1 magnitude bit-planes (Equation E-2), which
// cannot be fewer than none. That was read as one, and an image came back.
func (q QuantizationDefault) validate(what string, levels int) error {
	if err := checkQuantizationStyle(what, q.Style()); err != nil {
		return err
	}
	bands, need := 3*levels+1, 3*levels+1
	if q.Style() == QuantizationScalarDerived {
		need = 1
	}
	if len(q.StepSizes) < need {
		return fmt.Errorf("%s: %d step sizes for the %d subbands of %d decomposition levels (ISO/IEC 15444-1 A.6.4)",
			what, len(q.StepSizes), bands, levels)
	}
	// A derived style states the exponent of LL, and that one is held to E-2 here.
	// The others are derived: see supported.
	for i := 0; i < need; i++ {
		if mb := q.bitPlanes(i); mb < 0 {
			return fmt.Errorf("%s: %d guard bits and an exponent of %d give subband %d %d magnitude bit-planes (ISO/IEC 15444-1 Equation E-2)",
				what, q.GuardBits(), q.exponent(i), i, mb)
		}
	}
	return nil
}

// exponent returns the exponent of a subband, numbered in the order of QCD: LL,
// and then HL, LH and HH of each resolution. Scalar derived quantization has
// that of LL alone, and one less for each resolution above the first: e_0 - N_L +
// n_b, where n_b is the decomposition level of the subband (Equation E-5).
// supported refuses the header where that is below 0.
func (q QuantizationDefault) exponent(subband int) int {
	if q.Style() == QuantizationScalarDerived {
		return int(q.StepSizes[0].Exponent) - (subband-1)/3
	}
	return int(q.StepSizes[subband].Exponent)
}

// Step returns the step size of a subband, numbered as for exponent. The mantissa
// of a derived one is that of LL (Equation E-5).
func (q QuantizationDefault) Step(subband int) StepSize {
	s := q.StepSizes[0]
	if q.Style() != QuantizationScalarDerived {
		s = q.StepSizes[subband]
	}
	s.Exponent = uint8(q.exponent(subband))
	return s
}

// bitPlanes returns M_b for a subband, numbered as for exponent.
func (q QuantizationDefault) bitPlanes(subband int) int {
	return q.GuardBits() + q.exponent(subband) - 1
}

// validateAuxMarkers checks markers that carry component indices or
// resolution indices which are later used to select a component.
func (h *Header) validateAuxMarkers() error {
	for i, nlt := range h.NLTMarkers {
		if nlt.ComponentIndex != NLTAllComponents && int(nlt.ComponentIndex) >= int(h.NumComponents) {
			return fmt.Errorf("NLT %d: component index %d is out of range (%d components)",
				i, nlt.ComponentIndex, h.NumComponents)
		}
		if p := int(nlt.BitDepth&0x7F) + 1; p > MaxPrecision {
			return fmt.Errorf("NLT %d: sample precision %d exceeds the %d limit",
				i, p, MaxPrecision)
		}
	}
	return ValidateProgressions(h.ProgressionOrderChanges)
}

// ValidateProgressions checks the entries of a POC marker segment.
//
// Only the progression order is checked. A.6.6 lets REpoc run to 33 and CEpoc
// to 255 (or 16384) whatever the image holds, and three of the standard's own
// conformance codestreams do exactly that: an end past the last resolution or
// component means all of them, and the reader clamps it. This used to compare
// both ends with the image and refuse those files as invalid. Nothing here
// sizes an allocation or indexes a slice, so there is nothing else to bound.
func ValidateProgressions(pocs []ProgressionOrderChange) error {
	for i, poc := range pocs {
		if poc.ProgressionOrder > MaxProgressionOrder {
			return fmt.Errorf("POC %d: progression order %d is not defined (max %d)",
				i, poc.ProgressionOrder, MaxProgressionOrder)
		}
	}
	return nil
}

// CalculateDerivedValues computes values derived from the main header.
//
// The tile counts are computed in 64-bit arithmetic and saturate rather than
// wrap: Xsiz-XTOsiz underflows to roughly four billion when a corrupt file
// puts the tile origin outside the image, and the result is used directly as a
// loop bound. Validate rejects such a header, but the derived values are
// computed first and must be harmless on their own.
func (h *Header) CalculateDerivedValues() {
	h.NumTilesX = saturateTileCount(ceilDivU32(subFloor(h.ImageWidth, h.TileXOffset), h.TileWidth))
	h.NumTilesY = saturateTileCount(ceilDivU32(subFloor(h.ImageHeight, h.TileYOffset), h.TileHeight))
}

// TileBounds returns the rectangle of the tile in column p and row q of the
// tile grid, on the reference grid and clipped to the image (Equations B-7 to
// B-10): from max(XTOsiz + p*XTsiz, XOsiz) up to, and not including,
// min(XTOsiz + (p+1)*XTsiz, Xsiz), and the same down.
//
// The sums are formed in 64 bits. XTOsiz + (p+1)*XTsiz passes 2^31-1 whenever
// the tile grid runs beyond the image, which a tile larger than the image does
// by itself and SIZ allows, and an int on a 32-bit target holds no more than
// that. Formed in an int there the sum wrapped, the far corner came out
// negative, and the tile was reported empty or worse. What is returned lies
// inside the image, which SIZ holds to MaxDimension, so it is an int on every
// target. A column or row beyond the grid starts past the image's far edge
// and comes out empty, with its start held to MaxDimension. The tile decoder
// and the packet index each used to write these four lines for themselves.
func (h *Header) TileBounds(p, q int) (x0, y0, x1, y1 int) {
	lo := func(off, size, first uint32, k int) int {
		return int(min(max(uint64(off)+uint64(k)*uint64(size), uint64(first)), MaxDimension))
	}
	hi := func(off, size, end uint32, k int) int {
		return int(min(uint64(off)+(uint64(k)+1)*uint64(size), uint64(end)))
	}
	return lo(h.TileXOffset, h.TileWidth, h.ImageXOffset, p),
		lo(h.TileYOffset, h.TileHeight, h.ImageYOffset, q),
		hi(h.TileXOffset, h.TileWidth, h.ImageWidth, p),
		hi(h.TileYOffset, h.TileHeight, h.ImageHeight, q)
}

// subFloor returns a-b, or 0 if b > a.
func subFloor(a, b uint32) uint32 {
	if b > a {
		return 0
	}
	return a - b
}

// saturateTileCount narrows a 64-bit tile count to uint32 without wrapping.
func saturateTileCount(n uint64) uint32 {
	if n > 1<<32-1 {
		return 1<<32 - 1
	}
	return uint32(n)
}

// BandMb returns Mb for a subband of a component: the number of bit-planes the band's
// coefficients may occupy, which is the quantisation exponent plus the guard
// bits less one.
//
// A code-block's coded bit-plane count is Mb + 1 - (its zero bit-planes), the
// value the packet header carries in the IMSB tag tree. The block decoder needs
// it to place the magnitude bits, so reading it wrong yields coefficients that
// are scaled by a power of two rather than obviously broken.
//
// The header is one Validate has passed, so that the subband has a step size.
//
// One band has a bit-plane more than ISO/IEC 15444-1 Equation E-2 gives it, which is
// none. For a 1-bit image with no decomposition, lossless and with no color transform,
// OpenJPH 0.33.0 writes one guard bit and an exponent of 0, codes the band in one
// bit-plane and reads it as one: its param_qcd::get_Kmax takes an exponent of 0 for 1.
// ojph_expand returns the source from such a file, and so do the releases of this library.
// The allowance is held to what that encoder writes. A Part 1 block in a band of none
// is zeros to OpenJPEG and here, and any other HT block in one is refused.
func (h *Header) BandMb(component, res, band int) int {
	q := h.QuantizationFor(component)
	if h.CodingStyle.UsesHT() && h.CodingStyle.NumDecompositions == 0 &&
		q.Style() == QuantizationNone && q.GuardBits() == 1 && q.exponent(0) == 0 {
		return 1
	}
	if res == 0 {
		return q.bitPlanes(0)
	}
	return q.bitPlanes(1 + (res-1)*3 + band)
}

// MaxBandMb returns the largest Mb any subband of any component declares. The
// components without a QCC have the QCD's, which is looked at once for them all.
func (h *Header) MaxBandMb() int {
	numRes := h.CodingStyle.NumResolutions()
	if numRes < 1 {
		numRes = 1
	}
	if numRes > MaxDecompositionLevels+1 {
		numRes = MaxDecompositionLevels + 1
	}
	m, sawQCD := 0, false
	for c := 0; c < max(int(h.NumComponents), 1); c++ {
		if _, own := h.qccFor(c); !own {
			if sawQCD {
				continue
			}
			sawQCD = true
		}
		m = max(m, h.BandMb(c, 0, 0))
		if h.QuantizationFor(c).Style() == QuantizationScalarDerived {
			continue // no subband has more than LL (Equation E-5)
		}
		for res := 1; res < numRes; res++ {
			for band := 0; band < 3; band++ {
				m = max(m, h.BandMb(c, res, band))
			}
		}
	}
	return m
}

// WideSamples reports whether decoding this codestream passes what a 32-bit
// sample word can carry, so that its coefficients have to be decoded into 64-bit
// words. Its own magnitude budget says so.
//
// The HT block coder works on 2·|q|, and carries the sign in the top bit, so a
// 32-bit word holds a magnitude of at most MaxBitPlanes bits. A binary32
// component after the NLT Type 3 point transform occupies the whole int32
// range, and one reversible 5/3 decomposition of that needs 33 magnitude bits —
// 35 once the RCT has widened the chrominance differences. OpenJPH signals
// exactly that (guard bits 4 or 5 against exponent 30 or 31) and moves the
// component to 64-bit lines to decode it; a decoder that stays 32-bit wraps
// every coefficient that overflows and reconstructs different samples.
//
// Only the reversible path is considered: the irreversible path carries
// quantisation indices, which this encoder keeps well inside 32 bits, and its
// dequantisation is expressed in float64 regardless. A file whose indices do
// not fit is refused at the code-block that holds one.
//
// A 32-bit component with a point transform is wide whatever the budget. Its
// coefficients may all fit 31 bits, and the lowpass values its synthesis goes
// through on the way back may still not: an image of 1e37 beside 1e30 passed
// 2^31 there, and 2,036 of its 4,096 samples came back wrong (defect 114).
//
// It is one answer for every component. One that needs the wide words puts the
// others in them, where their coefficients are the same numbers.
func (h *Header) WideSamples() bool {
	if h.wide != nil {
		return *h.wide
	}
	if !h.CodingStyle.IsReversible() {
		return false
	}
	if h.MaxBandMb() > MaxBitPlanes {
		return true
	}
	for c := range h.ComponentInfo {
		if p, ok := h.NLTPrecision(c); ok && p >= 32 {
			return true
		}
	}
	return false
}

// SettleWideSamples works out WideSamples and keeps it. It takes a pass over
// every component that has a QCC, and a decode asks for it at every tile. The
// quantization, the coding style and the components must not change after it.
func (h *Header) SettleWideSamples() {
	h.wide = nil
	wide := h.WideSamples()
	h.wide = &wide
}
