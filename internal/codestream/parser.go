package codestream

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"unicode/utf8"
)

// Parser reads JPEG 2000 codestreams.
type Parser struct {
	r      io.Reader
	buf    []byte
	header *Header
	// tlm holds the entries of each TLM segment read so far under its Ztlm,
	// for joining in that order (see readTLM). A segment that is there is
	// not nil, whatever it holds.
	tlm [][]TileLength
}

// NewParser creates a new codestream parser.
func NewParser(r io.Reader) *Parser {
	return &Parser{
		r:   r,
		buf: make([]byte, 4096),
		header: &Header{
			ComponentCodingStyles: make(map[uint16]CodingStyleComponent),
			ComponentQuantization: make(map[uint16]QuantizationComponent),
		},
	}
}

// ReadHeader reads and parses the main header.
func (p *Parser) ReadHeader() (*Header, error) {
	// Read SOC marker
	if err := p.expectMarker(SOC); err != nil {
		return nil, fmt.Errorf("expected SOC marker: %w", err)
	}

	// Read SIZ marker
	if err := p.readSIZ(); err != nil {
		return nil, fmt.Errorf("failed to read SIZ marker: %w", err)
	}

	// Read remaining main header markers
	for {
		marker, err := p.readMarker()
		if err != nil {
			return nil, fmt.Errorf("failed to read marker: %w", err)
		}

		switch marker {
		case COD:
			if err := p.readCOD(); err != nil {
				return nil, fmt.Errorf("failed to read COD marker: %w", err)
			}
		case COC:
			if err := p.readCOC(); err != nil {
				return nil, fmt.Errorf("failed to read COC marker: %w", err)
			}
		case QCD:
			if err := p.readQCD(); err != nil {
				return nil, fmt.Errorf("failed to read QCD marker: %w", err)
			}
		case QCC:
			if err := p.readQCC(); err != nil {
				return nil, fmt.Errorf("failed to read QCC marker: %w", err)
			}
		case POC:
			if err := p.readPOC(); err != nil {
				return nil, fmt.Errorf("failed to read POC marker: %w", err)
			}
		case TLM:
			if err := p.readTLM(); err != nil {
				return nil, fmt.Errorf("failed to read TLM marker: %w", err)
			}
		case PLM:
			if err := p.readPLM(); err != nil {
				return nil, fmt.Errorf("failed to read PLM marker: %w", err)
			}
		case PPM:
			if err := p.readPPM(); err != nil {
				return nil, fmt.Errorf("failed to read PPM marker: %w", err)
			}
		case RGN:
			if err := p.readRGN(); err != nil {
				return nil, fmt.Errorf("failed to read RGN marker: %w", err)
			}
		case CRG:
			if err := p.readCRG(); err != nil {
				return nil, fmt.Errorf("failed to read CRG marker: %w", err)
			}
		case COM:
			if err := p.readCOM(); err != nil {
				return nil, fmt.Errorf("failed to read COM marker: %w", err)
			}
		case CAP:
			if err := p.readCAP(); err != nil {
				return nil, fmt.Errorf("failed to read CAP marker: %w", err)
			}
		case NLT:
			if err := p.readNLT(); err != nil {
				return nil, fmt.Errorf("failed to read NLT marker: %w", err)
			}
		case SOT:
			// Start of tile-part header - main header is complete
			p.joinTLM()
			p.header.CalculateDerivedValues()
			if err := p.header.Validate(); err != nil {
				return nil, fmt.Errorf("invalid header: %w", err)
			}
			return p.header, nil
		default:
			// A reserved marker is two bytes with no segment behind it (A.1).
			if marker.IsReserved() {
				continue
			}
			// Skip unknown markers. The marker is printed as a number: Marker
			// has a String method, and %X of that is the hex of its name.
			if err := p.skipMarkerSegment(); err != nil {
				return nil, fmt.Errorf("failed to skip marker 0x%04X: %w", uint16(marker), err)
			}
		}
	}
}

// expectMarker reads and verifies the next marker.
func (p *Parser) expectMarker(expected Marker) error {
	marker, err := p.readMarker()
	if err != nil {
		return err
	}
	if marker != expected {
		return fmt.Errorf("expected marker 0x%04X, got 0x%04X", uint16(expected), uint16(marker))
	}
	return nil
}

// readMarker reads the next marker.
func (p *Parser) readMarker() (Marker, error) {
	if _, err := io.ReadFull(p.r, p.buf[:2]); err != nil {
		return 0, err
	}
	return Marker(binary.BigEndian.Uint16(p.buf[:2])), nil
}

// readUint16 reads a big-endian uint16.
func (p *Parser) readUint16() (uint16, error) {
	if _, err := io.ReadFull(p.r, p.buf[:2]); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint16(p.buf[:2]), nil
}

// readUint32 reads a big-endian uint32.
func (p *Parser) readUint32() (uint32, error) {
	if _, err := io.ReadFull(p.r, p.buf[:4]); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(p.buf[:4]), nil
}

// readByte reads a single byte.
func (p *Parser) readByte() (byte, error) {
	if _, err := io.ReadFull(p.r, p.buf[:1]); err != nil {
		return 0, err
	}
	return p.buf[0], nil
}

// readBytes reads n bytes. A negative count is a caller that subtracted a
// fixed header size from a file-supplied segment length without checking it
// first; make would panic on it, so it is reported as a malformed segment.
func (p *Parser) readBytes(n int) ([]byte, error) {
	if n < 0 {
		return nil, fmt.Errorf("marker segment length underflow: %d bytes", n)
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(p.r, data); err != nil {
		return nil, err
	}
	return data, nil
}

// checkSegmentLen verifies that a marker segment is long enough to hold the
// fixed fields the reader is about to consume. length includes its own two
// bytes, as the codestream encodes it.
func checkSegmentLen(what string, length uint16, min int) error {
	if int(length) < min {
		return fmt.Errorf("%s marker segment length %d is too short (minimum %d)",
			what, length, min)
	}
	return nil
}

// skipMarkerSegment skips the current marker segment.
func (p *Parser) skipMarkerSegment() error {
	length, err := p.readUint16()
	if err != nil {
		return err
	}
	if length < 2 {
		return fmt.Errorf("invalid marker segment length: %d", length)
	}
	_, err = io.CopyN(io.Discard, p.r, int64(length-2))
	return err
}

// readSIZ reads the SIZ (image and tile size) marker segment.
func (p *Parser) readSIZ() error {
	if err := p.expectMarker(SIZ); err != nil {
		return err
	}

	length, err := p.readUint16()
	if err != nil {
		return err
	}

	// Read capability (Rsiz)
	rsiz, err := p.readUint16()
	if err != nil {
		return err
	}
	p.header.Profile = rsiz

	// Read image size
	p.header.ImageWidth, err = p.readUint32()
	if err != nil {
		return err
	}
	p.header.ImageHeight, err = p.readUint32()
	if err != nil {
		return err
	}

	// Read image offset
	p.header.ImageXOffset, err = p.readUint32()
	if err != nil {
		return err
	}
	p.header.ImageYOffset, err = p.readUint32()
	if err != nil {
		return err
	}

	// Read tile size
	p.header.TileWidth, err = p.readUint32()
	if err != nil {
		return err
	}
	p.header.TileHeight, err = p.readUint32()
	if err != nil {
		return err
	}

	// Read tile offset
	p.header.TileXOffset, err = p.readUint32()
	if err != nil {
		return err
	}
	p.header.TileYOffset, err = p.readUint32()
	if err != nil {
		return err
	}

	// Read number of components
	p.header.NumComponents, err = p.readUint16()
	if err != nil {
		return err
	}

	// Validate length
	expectedLen := 38 + 3*int(p.header.NumComponents)
	if int(length) != expectedLen {
		return fmt.Errorf("SIZ length mismatch: expected %d, got %d", expectedLen, length)
	}

	// Read component info
	p.header.ComponentInfo = make([]ComponentInfo, p.header.NumComponents)
	for i := range p.header.ComponentInfo {
		ssiz, err := p.readByte()
		if err != nil {
			return err
		}
		xrsiz, err := p.readByte()
		if err != nil {
			return err
		}
		yrsiz, err := p.readByte()
		if err != nil {
			return err
		}
		p.header.ComponentInfo[i] = ComponentInfo{
			BitDepth:     ssiz,
			SubsamplingX: xrsiz,
			SubsamplingY: yrsiz,
		}
	}

	return nil
}

// readCOD reads the COD (coding style default) marker segment.
func (p *Parser) readCOD() error {
	length, err := p.readUint16()
	if err != nil {
		return err
	}
	if err := checkSegmentLen("COD", length, 12); err != nil {
		return err
	}

	// Read Scod
	scod, err := p.readByte()
	if err != nil {
		return err
	}
	p.header.CodingStyle.CodingStyle = scod

	// Read SGcod
	progOrder, err := p.readByte()
	if err != nil {
		return err
	}
	p.header.CodingStyle.ProgressionOrder = progOrder

	numLayers, err := p.readUint16()
	if err != nil {
		return err
	}
	p.header.CodingStyle.NumLayers = numLayers

	mct, err := p.readByte()
	if err != nil {
		return err
	}
	p.header.CodingStyle.MultipleComponentXf = mct

	// Read SPcod
	numDecomp, err := p.readByte()
	if err != nil {
		return err
	}
	p.header.CodingStyle.NumDecompositions = numDecomp

	cbWidth, err := p.readByte()
	if err != nil {
		return err
	}
	p.header.CodingStyle.CodeBlockWidthExp = cbWidth

	cbHeight, err := p.readByte()
	if err != nil {
		return err
	}
	p.header.CodingStyle.CodeBlockHeightExp = cbHeight

	cbStyle, err := p.readByte()
	if err != nil {
		return err
	}
	p.header.CodingStyle.CodeBlockStyle = cbStyle

	wavelet, err := p.readByte()
	if err != nil {
		return err
	}
	p.header.CodingStyle.WaveletTransform = wavelet

	// Read precinct sizes if present
	if scod&CodingStylePrecincts != 0 {
		numPrecinct := int(length) - 12
		if numPrecinct > 0 {
			p.header.CodingStyle.PrecinctSizes = make([]PrecinctSize, numPrecinct)
			for i := 0; i < numPrecinct; i++ {
				pp, err := p.readByte()
				if err != nil {
					return err
				}
				p.header.CodingStyle.PrecinctSizes[i] = PrecinctSize{
					WidthExp:  pp & 0x0F,
					HeightExp: (pp >> 4) & 0x0F,
				}
			}
		}
	}

	return nil
}

// readCOC reads the COC (coding style component) marker segment.
func (p *Parser) readCOC() error {
	return p.readCOCInto(p.header.ComponentCodingStyles)
}

// readQCD reads the QCD (quantization default) marker segment.
func (p *Parser) readQCD() error {
	length, err := p.readUint16()
	if err != nil {
		return err
	}

	sqcd, err := p.readByte()
	if err != nil {
		return err
	}
	if st := sqcd & 0x1F; st > MaxQuantizationStyle {
		return fmt.Errorf("QCD: quantization style %d is not defined (max %d)", st, MaxQuantizationStyle)
	}
	p.header.Quantization.QuantizationStyle = sqcd & 0x1F
	p.header.Quantization.NumGuardBits = sqcd

	// Read step sizes based on quantization style
	remaining := int(length) - 3
	if remaining < 0 {
		return fmt.Errorf("marker segment length %d is too short", length)
	}
	style := sqcd & 0x1F

	switch style {
	case QuantizationNone:
		// No quantization: one exponent byte per subband
		numBands := remaining
		p.header.Quantization.StepSizes = make([]StepSize, numBands)
		for i := 0; i < numBands; i++ {
			exp, err := p.readByte()
			if err != nil {
				return err
			}
			p.header.Quantization.StepSizes[i] = StepSize{
				Exponent: exp >> 3,
			}
		}

	case QuantizationScalarDerived:
		// Scalar derived: one base step size
		val, err := p.readUint16()
		if err != nil {
			return err
		}
		p.header.Quantization.StepSizes = []StepSize{{
			Mantissa: val & 0x07FF,
			Exponent: uint8(val >> 11),
		}}

	case QuantizationScalarExpounded:
		// Scalar expounded: step size per subband
		numBands := remaining / 2
		p.header.Quantization.StepSizes = make([]StepSize, numBands)
		for i := 0; i < numBands; i++ {
			val, err := p.readUint16()
			if err != nil {
				return err
			}
			p.header.Quantization.StepSizes[i] = StepSize{
				Mantissa: val & 0x07FF,
				Exponent: uint8(val >> 11),
			}
		}
	}

	return nil
}

// readQCC reads the QCC (quantization component) marker segment.
func (p *Parser) readQCC() error {
	length, err := p.readUint16()
	if err != nil {
		return err
	}

	var compIndex uint16
	var headerBytes int
	if p.header.NumComponents < 257 {
		b, err := p.readByte()
		if err != nil {
			return err
		}
		compIndex = uint16(b)
		headerBytes = 3
	} else {
		compIndex, err = p.readUint16()
		if err != nil {
			return err
		}
		headerBytes = 4
	}

	sqcc, err := p.readByte()
	if err != nil {
		return err
	}

	if st := sqcc & 0x1F; st > MaxQuantizationStyle {
		return fmt.Errorf("QCC component %d: quantization style %d is not defined (max %d)",
			compIndex, st, MaxQuantizationStyle)
	}
	qcc := QuantizationComponent{
		ComponentIndex:    compIndex,
		QuantizationStyle: sqcc & 0x1F,
		NumGuardBits:      sqcc,
	}

	remaining := int(length) - headerBytes - 1
	if remaining < 0 {
		return fmt.Errorf("QCC marker segment length %d is too short", length)
	}
	style := sqcc & 0x1F

	switch style {
	case QuantizationNone:
		numBands := remaining
		qcc.StepSizes = make([]StepSize, numBands)
		for i := 0; i < numBands; i++ {
			exp, err := p.readByte()
			if err != nil {
				return err
			}
			qcc.StepSizes[i] = StepSize{
				Exponent: exp >> 3,
			}
		}

	case QuantizationScalarDerived:
		val, err := p.readUint16()
		if err != nil {
			return err
		}
		qcc.StepSizes = []StepSize{{
			Mantissa: val & 0x07FF,
			Exponent: uint8(val >> 11),
		}}

	case QuantizationScalarExpounded:
		numBands := remaining / 2
		qcc.StepSizes = make([]StepSize, numBands)
		for i := 0; i < numBands; i++ {
			val, err := p.readUint16()
			if err != nil {
				return err
			}
			qcc.StepSizes[i] = StepSize{
				Mantissa: val & 0x07FF,
				Exponent: uint8(val >> 11),
			}
		}
	}

	p.header.ComponentQuantization[compIndex] = qcc
	return nil
}

// readPOC reads the POC (progression order change) marker segment.
func (p *Parser) readPOC() error {
	length, err := p.readUint16()
	if err != nil {
		return err
	}

	entrySize := 7
	if p.header.NumComponents >= 257 {
		entrySize = 9
	}

	numEntries := (int(length) - 2) / entrySize
	for i := 0; i < numEntries; i++ {
		poc := ProgressionOrderChange{}

		poc.ResolutionStart, err = p.readByte()
		if err != nil {
			return err
		}

		if p.header.NumComponents < 257 {
			b, err := p.readByte()
			if err != nil {
				return err
			}
			poc.ComponentStart = uint16(b)
		} else {
			poc.ComponentStart, err = p.readUint16()
			if err != nil {
				return err
			}
		}

		poc.LayerEnd, err = p.readUint16()
		if err != nil {
			return err
		}

		poc.ResolutionEnd, err = p.readByte()
		if err != nil {
			return err
		}

		if p.header.NumComponents < 257 {
			b, err := p.readByte()
			if err != nil {
				return err
			}
			poc.ComponentEnd = uint16(b)
		} else {
			poc.ComponentEnd, err = p.readUint16()
			if err != nil {
				return err
			}
		}

		poc.ProgressionOrder, err = p.readByte()
		if err != nil {
			return err
		}

		p.header.ProgressionOrderChanges = append(p.header.ProgressionOrderChanges, poc)
	}

	return nil
}

// readTLM reads the TLM (tile-part lengths) marker segment.
//
// A main header may hold several, and they are one list: "The sequence of
// (Ttlm_i, Ptlm_i) pairs from this marker segment is concatenated, in order
// of increasing Ztlm, with the sequences of pairs from other marker
// segments. The j-th entry in the resulting list contains the tile index and
// tile-part length pair for the j-th tile-part appearing in the codestream"
// (A.7.1). The order of the list is therefore the order of Ztlm, which need
// not be the order the segments are written in. They used to be joined as
// they came. Nothing in this library reads the list yet, so nothing came of
// it; opj_decompress 2.5.4, which seeks by it to decode one tile, joins the
// segments as they come and fails on a file with Ztlm 1 written before Ztlm
// 0 ("Did not get expected SOT marker"). Two segments with one index say
// nothing about which comes first, and are an error.
func (p *Parser) readTLM() error {
	length, err := p.readUint16()
	if err != nil {
		return err
	}
	// Ltlm counts itself, Ztlm and Stlm. Less than that left the entry count
	// negative, and make panicked on it.
	if err := checkSegmentLen("TLM", length, 4); err != nil {
		return err
	}

	ztlm, err := p.readByte()
	if err != nil {
		return err
	}
	for len(p.tlm) <= int(ztlm) {
		p.tlm = append(p.tlm, nil)
	}
	if p.tlm[ztlm] != nil {
		return fmt.Errorf("two TLM segments with Ztlm %d in the main header", ztlm)
	}

	stlm, err := p.readByte()
	if err != nil {
		return err
	}

	// Determine sizes
	st := (stlm >> 4) & 0x03
	sp := (stlm >> 6) & 0x01

	var tileIndexSize int
	switch st {
	case 0:
		tileIndexSize = 0
	case 1:
		tileIndexSize = 1
	case 2:
		tileIndexSize = 2
	default:
		return fmt.Errorf("invalid ST value in TLM: %d", st)
	}

	lengthSize := 2
	if sp == 1 {
		lengthSize = 4
	}

	entrySize := tileIndexSize + lengthSize
	numEntries := (int(length) - 4) / entrySize

	entries := make([]TileLength, 0, numEntries)
	for i := 0; i < numEntries; i++ {
		tl := TileLength{}

		switch tileIndexSize {
		case 0:
			// Implicit tile index
			tl.TileIndex = uint16(i)
		case 1:
			b, err := p.readByte()
			if err != nil {
				return err
			}
			tl.TileIndex = uint16(b)
		case 2:
			tl.TileIndex, err = p.readUint16()
			if err != nil {
				return err
			}
		}

		switch lengthSize {
		case 2:
			val, err := p.readUint16()
			if err != nil {
				return err
			}
			tl.Length = uint32(val)
		case 4:
			tl.Length, err = p.readUint32()
			if err != nil {
				return err
			}
		}

		entries = append(entries, tl)
	}
	p.tlm[ztlm] = entries
	return nil
}

// joinTLM makes the TLM segments read into the one list A.7.1 describes, in
// the order of their Ztlm. It is done once, at the end of the main header:
// joining at every segment copied the list so far each time, which for 256
// segments is 128 times what they hold.
func (p *Parser) joinTLM() {
	var joined []TileLength
	for _, seg := range p.tlm {
		joined = append(joined, seg...)
	}
	p.header.TileLengths = joined
}

// readPLM reads the PLM (packet lengths, main header) marker segment.
func (p *Parser) readPLM() error {
	length, err := p.readUint16()
	if err != nil {
		return err
	}

	// Skip Zplm (index)
	if _, err := p.readByte(); err != nil {
		return err
	}

	// Read packet lengths (variable length encoded)
	remaining := int(length) - 3
	if remaining < 0 {
		return fmt.Errorf("marker segment length %d is too short", length)
	}
	for remaining > 0 {
		val, n, err := p.readVariableLength()
		if err != nil {
			return err
		}
		p.header.PacketLengths = append(p.header.PacketLengths, val)
		remaining -= n
	}

	return nil
}

// readVariableLength reads a variable-length encoded value.
func (p *Parser) readVariableLength() (uint32, int, error) {
	var value uint32
	n := 0
	for {
		b, err := p.readByte()
		if err != nil {
			return 0, n, err
		}
		n++
		value = (value << 7) | uint32(b&0x7F)
		if b&0x80 == 0 {
			break
		}
	}
	return value, n, nil
}

// readPPM reads the PPM (packed packet headers, main header) marker segment.
func (p *Parser) readPPM() error {
	length, err := p.readUint16()
	if err != nil {
		return err
	}

	// Skip Zppm (index)
	if _, err := p.readByte(); err != nil {
		return err
	}

	// Read packed data
	if int(length) < 3 {
		return fmt.Errorf("marker segment length %d is too short", length)
	}
	data, err := p.readBytes(int(length) - 3)
	if err != nil {
		return err
	}
	p.header.HasPackedPacketHeaders = true
	p.header.PackedPacketHeaders = append(p.header.PackedPacketHeaders, data...)

	return nil
}

// readCRG reads the CRG (component registration) marker segment.
// readRGN reads the RGN (region of interest) marker segment.
//
// Lrgn(2) Crgn(1 or 2) Srgn(1) SPrgn(1). Crgn is two bytes when the image has
// 257 components or more, which is the same width rule COC and QCC use. Srgn
// selects the ROI style and 0 is the only one the standard defines: the
// max-shift method, where SPrgn is the number of bits ROI coefficients were
// scaled up by.
//
// An undefined Srgn is refused rather than ignored. Ignoring it would mean
// decoding with a scaling rule we did not understand and returning samples
// that look plausible, which is the failure this marker causes when it is
// skipped entirely: on a lossy stream, 94% of samples wrong with nothing
// reported.
func (p *Parser) readRGN() error {
	comp, sprgn, err := p.readRGNSegment()
	if err != nil {
		return err
	}
	if len(p.header.ROIShift) < int(p.header.NumComponents) {
		grown := make([]uint8, p.header.NumComponents)
		copy(grown, p.header.ROIShift)
		p.header.ROIShift = grown
	}
	p.header.ROIShift[comp] = sprgn
	return nil
}

// readRGNSegment reads one RGN marker segment, from the main header or a
// tile-part header, and returns the component it names and its shift.
func (p *Parser) readRGNSegment() (comp uint16, sprgn uint8, err error) {
	length, err := p.readUint16()
	if err != nil {
		return 0, 0, err
	}
	if p.header == nil {
		return 0, 0, fmt.Errorf("RGN: no SIZ marker seen before it")
	}
	crgnWidth := 1
	if p.header.NumComponents >= 257 {
		crgnWidth = 2
	}
	want := 2 + crgnWidth + 2
	if int(length) != want {
		return 0, 0, fmt.Errorf("RGN: segment is %d bytes, expected %d for %d components",
			length, want, p.header.NumComponents)
	}

	if crgnWidth == 1 {
		b, err := p.readByte()
		if err != nil {
			return 0, 0, err
		}
		comp = uint16(b)
	} else {
		v, err := p.readUint16()
		if err != nil {
			return 0, 0, err
		}
		comp = v
	}
	srgn, err := p.readByte()
	if err != nil {
		return 0, 0, err
	}
	sprgn, err = p.readByte()
	if err != nil {
		return 0, 0, err
	}
	if srgn != 0 {
		return 0, 0, fmt.Errorf("RGN: ROI style %d is not defined; only 0, the "+
			"max-shift method, exists in ISO/IEC 15444-1", srgn)
	}
	if int(comp) >= int(p.header.NumComponents) {
		return 0, 0, fmt.Errorf("RGN: names component %d of %d", comp, p.header.NumComponents)
	}
	return comp, sprgn, nil
}

func (p *Parser) readCRG() error {
	// We don't currently use CRG data, just skip it
	return p.skipMarkerSegment()
}

// readCOM reads the COM (comment) marker segment.
func (p *Parser) readCOM() error {
	length, err := p.readUint16()
	if err != nil {
		return err
	}

	if err := checkSegmentLen("COM", length, 4); err != nil {
		return err
	}

	rcom, err := p.readUint16()
	if err != nil {
		return err
	}
	p.header.CommentType = rcom

	data, err := p.readBytes(int(length) - 4)
	if err != nil {
		return err
	}

	// Binary data is a comment only if it reads as text, and gives way to a
	// segment that is labeled as text.
	switch {
	case rcom == CommentLatin9:
		p.header.Comment = DecodeLatin9(data)
	case rcom == CommentBinary && p.header.Comment == "" && utf8.Valid(data):
		p.header.Comment = string(data)
	}

	return nil
}

// readCAP reads the CAP (extended capabilities) marker segment.
// The CAP marker is defined in ISO/IEC 15444-2 (Part 2) and is required
// for HTJ2K (Part 15) to indicate High-Throughput mode.
func (p *Parser) readCAP() error {
	length, err := p.readUint16()
	if err != nil {
		return err
	}

	// Minimum length is 6 bytes: 2 for length + 4 for Pcap
	if length < 6 {
		return fmt.Errorf("CAP marker too short: %d bytes", length)
	}

	cap := &CapabilitiesMarker{}

	// Read Pcap (32-bit capabilities flags)
	cap.Pcap, err = p.readUint32()
	if err != nil {
		return err
	}

	// Read CCAPi entries if present (remaining bytes after length and Pcap)
	// Each CCAPi is 2 bytes
	remaining := int(length) - 6
	if remaining > 0 {
		numCCAPi := remaining / 2
		cap.CCAPi = make([]uint16, numCCAPi)
		for i := 0; i < numCCAPi; i++ {
			cap.CCAPi[i], err = p.readUint16()
			if err != nil {
				return err
			}
		}
	}

	p.header.Capabilities = cap
	return nil
}

// readNLT reads the NLT (Non-Linearity point Transform) marker segment.
func (p *Parser) readNLT() error {
	length, err := p.readUint16()
	if err != nil {
		return err
	}
	// ISO/IEC 15444-2 A.3.10: Lnlt(2) + Cnlt(2) + BDnlt(1) + Tnlt(1) = 6,
	// with Lnlt counting itself. Cnlt is a 16-bit component index.
	if length < 6 {
		return fmt.Errorf("NLT marker too short: %d bytes", length)
	}

	nlt := NLTMarker{}

	// Read Cnlt (component index, 16 bits)
	cnlt, err := p.readUint16()
	if err != nil {
		return err
	}
	nlt.ComponentIndex = cnlt

	// Read BDnlt (bit depth)
	bdnlt, err := p.readByte()
	if err != nil {
		return err
	}
	nlt.BitDepth = bdnlt

	// Read Tnlt (transform type)
	tnlt, err := p.readByte()
	if err != nil {
		return err
	}
	nlt.TransformType = tnlt

	// Types 0 and 3 take no parameters, so their segment ends here; OpenJPH
	// refuses one of another length. The other types carry parameters after
	// Tnlt, and Lnlt counts them. Those are read past, so that the header is
	// parsed to its end and the decoder can refuse the type by name: stopping
	// at Tnlt left the parameters to be taken for the next marker.
	if rest := int(length) - 6; rest > 0 {
		if tnlt == NLTTypeNone || tnlt == NLTTypeBinaryComplement {
			return fmt.Errorf("NLT marker segment of type %d is %d bytes long, want 6", tnlt, length)
		}
		if _, err := io.CopyN(io.Discard, p.r, int64(rest)); err != nil {
			return err
		}
	}

	p.header.NLTMarkers = append(p.header.NLTMarkers, nlt)
	return nil
}

// readTilePartSegment reads the marker segment that follows marker in a
// tile-part header into tph. A.4.2 lets COD, COC, QCD, QCC, RGN, POC, PPT, PLT
// and COM appear there; each of the first seven changes how the tile is
// decoded, so each is recorded, and one that is merely stepped over is a
// silent wrong decode waiting for the file that carries it.
func (p *Parser) readTilePartSegment(tph *TilePartHeader, marker Marker) error {
	switch marker {
	case COD:
		cod := &CodingStyleDefault{}
		if err := p.readCODInto(cod); err != nil {
			return err
		}
		tph.CodingStyle = cod
	case COC:
		return p.readCOCInto(tph.ComponentCodingStyles)
	case QCD:
		qcd := &QuantizationDefault{}
		if err := p.readQCDInto(qcd); err != nil {
			return err
		}
		tph.Quantization = qcd
	case QCC:
		return p.readQCCInto(tph.ComponentQuantization)
	case RGN:
		comp, shift, err := p.readRGNSegment()
		if err != nil {
			return err
		}
		if tph.ROIShift == nil {
			tph.ROIShift = make(map[uint16]uint8)
		}
		tph.ROIShift[comp] = shift
	case POC:
		poc, err := p.readPOCEntries()
		if err != nil {
			return err
		}
		// One POC is allowed in each tile-part header, and together they list
		// the tile's progressions in order (A.6.6).
		tph.ProgressionOrderChanges = append(tph.ProgressionOrderChanges, poc...)
	case PPT:
		data, err := p.readPPT()
		if err != nil {
			return err
		}
		tph.HasPackedPacketHeaders = true
		tph.PackedPacketHeaders = append(tph.PackedPacketHeaders, data...)
	default:
		// A reserved marker is two bytes with no segment behind it (A.1).
		if marker.IsReserved() {
			return nil
		}
		return p.skipMarkerSegment()
	}
	return nil
}

// ParseTilePartHeader reads the marker segments of one tile-part header — the
// bytes between its SOT marker segment and its SOD marker — and adds what they
// declare to tph, so that a tile split across tile-parts accumulates one
// record. main supplies the component count, which fixes how wide a component
// index is in COC, QCC, RGN and POC.
func ParseTilePartHeader(main *Header, segments []byte, tph *TilePartHeader) error {
	if tph.ComponentCodingStyles == nil {
		tph.ComponentCodingStyles = make(map[uint16]CodingStyleComponent)
	}
	if tph.ComponentQuantization == nil {
		tph.ComponentQuantization = make(map[uint16]QuantizationComponent)
	}
	p := &Parser{r: bytes.NewReader(segments), buf: make([]byte, 8), header: main}
	for {
		marker, err := p.readMarker()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if marker>>8 != 0xFF {
			return fmt.Errorf("expected a marker, found 0x%04X", uint16(marker))
		}
		if err := p.readTilePartSegment(tph, marker); err != nil {
			return fmt.Errorf("%s marker segment: %w", marker, err)
		}
	}
}

// readCODInto reads COD marker data into the provided struct.
func (p *Parser) readCODInto(cod *CodingStyleDefault) error {
	length, err := p.readUint16()
	if err != nil {
		return err
	}
	if err := checkSegmentLen("COD", length, 12); err != nil {
		return err
	}

	scod, err := p.readByte()
	if err != nil {
		return err
	}
	cod.CodingStyle = scod

	cod.ProgressionOrder, err = p.readByte()
	if err != nil {
		return err
	}

	cod.NumLayers, err = p.readUint16()
	if err != nil {
		return err
	}

	cod.MultipleComponentXf, err = p.readByte()
	if err != nil {
		return err
	}

	cod.NumDecompositions, err = p.readByte()
	if err != nil {
		return err
	}

	cod.CodeBlockWidthExp, err = p.readByte()
	if err != nil {
		return err
	}

	cod.CodeBlockHeightExp, err = p.readByte()
	if err != nil {
		return err
	}

	cod.CodeBlockStyle, err = p.readByte()
	if err != nil {
		return err
	}

	cod.WaveletTransform, err = p.readByte()
	if err != nil {
		return err
	}

	if scod&CodingStylePrecincts != 0 {
		numPrecinct := int(length) - 12
		if numPrecinct > 0 {
			cod.PrecinctSizes = make([]PrecinctSize, numPrecinct)
			for i := 0; i < numPrecinct; i++ {
				pp, err := p.readByte()
				if err != nil {
					return err
				}
				cod.PrecinctSizes[i] = PrecinctSize{
					WidthExp:  pp & 0x0F,
					HeightExp: (pp >> 4) & 0x0F,
				}
			}
		}
	}

	return nil
}

// readCOCInto reads a COC marker into the provided map.
func (p *Parser) readCOCInto(m map[uint16]CodingStyleComponent) error {
	length, err := p.readUint16()
	if err != nil {
		return err
	}
	minLen := 9
	if p.header.NumComponents >= 257 {
		minLen = 10
	}
	if err := checkSegmentLen("COC", length, minLen); err != nil {
		return err
	}

	var compIndex uint16
	if p.header.NumComponents < 257 {
		b, err := p.readByte()
		if err != nil {
			return err
		}
		compIndex = uint16(b)
	} else {
		compIndex, err = p.readUint16()
		if err != nil {
			return err
		}
	}

	coc := CodingStyleComponent{ComponentIndex: compIndex}

	coc.CodingStyle, err = p.readByte()
	if err != nil {
		return err
	}

	coc.NumDecompositions, err = p.readByte()
	if err != nil {
		return err
	}

	coc.CodeBlockWidthExp, err = p.readByte()
	if err != nil {
		return err
	}

	coc.CodeBlockHeightExp, err = p.readByte()
	if err != nil {
		return err
	}

	coc.CodeBlockStyle, err = p.readByte()
	if err != nil {
		return err
	}

	coc.WaveletTransform, err = p.readByte()
	if err != nil {
		return err
	}

	// What is left of the segment is the precinct sizes, one byte for each
	// resolution: Lcoc counts itself (2), Ccoc (1 or 2), Scoc (1) and the five
	// fixed SPcoc bytes, which is minLen (Table A.22). This used to subtract
	// two less than that, so a COC carrying precinct sizes read two bytes of
	// the marker segment after it as two more of them and lost its place in
	// the header.
	rest := int(length) - minLen
	if coc.CodingStyle&CodingStylePrecincts != 0 && rest > 0 {
		coc.PrecinctSizes = make([]PrecinctSize, rest)
		for i := 0; i < rest; i++ {
			pp, err := p.readByte()
			if err != nil {
				return err
			}
			coc.PrecinctSizes[i] = PrecinctSize{
				WidthExp:  pp & 0x0F,
				HeightExp: (pp >> 4) & 0x0F,
			}
		}
		rest = 0
	}
	// Bytes the segment declares and the coding style gives no meaning to
	// still belong to it.
	if rest > 0 {
		if _, err := io.CopyN(io.Discard, p.r, int64(rest)); err != nil {
			return err
		}
	}

	m[compIndex] = coc
	return nil
}

// readQCDInto reads QCD marker data into the provided struct.
func (p *Parser) readQCDInto(qcd *QuantizationDefault) error {
	length, err := p.readUint16()
	if err != nil {
		return err
	}

	sqcd, err := p.readByte()
	if err != nil {
		return err
	}
	if st := sqcd & 0x1F; st > MaxQuantizationStyle {
		return fmt.Errorf("QCD: quantization style %d is not defined (max %d)", st, MaxQuantizationStyle)
	}
	qcd.QuantizationStyle = sqcd & 0x1F
	qcd.NumGuardBits = sqcd

	remaining := int(length) - 3
	if remaining < 0 {
		return fmt.Errorf("marker segment length %d is too short", length)
	}
	style := sqcd & 0x1F

	switch style {
	case QuantizationNone:
		numBands := remaining
		qcd.StepSizes = make([]StepSize, numBands)
		for i := 0; i < numBands; i++ {
			exp, err := p.readByte()
			if err != nil {
				return err
			}
			qcd.StepSizes[i] = StepSize{Exponent: exp >> 3}
		}

	case QuantizationScalarDerived:
		val, err := p.readUint16()
		if err != nil {
			return err
		}
		qcd.StepSizes = []StepSize{{
			Mantissa: val & 0x07FF,
			Exponent: uint8(val >> 11),
		}}

	case QuantizationScalarExpounded:
		numBands := remaining / 2
		qcd.StepSizes = make([]StepSize, numBands)
		for i := 0; i < numBands; i++ {
			val, err := p.readUint16()
			if err != nil {
				return err
			}
			qcd.StepSizes[i] = StepSize{
				Mantissa: val & 0x07FF,
				Exponent: uint8(val >> 11),
			}
		}
	}

	return nil
}

// readQCCInto reads a QCC marker into the provided map.
func (p *Parser) readQCCInto(m map[uint16]QuantizationComponent) error {
	length, err := p.readUint16()
	if err != nil {
		return err
	}

	var compIndex uint16
	var headerBytes int
	if p.header.NumComponents < 257 {
		b, err := p.readByte()
		if err != nil {
			return err
		}
		compIndex = uint16(b)
		headerBytes = 3
	} else {
		compIndex, err = p.readUint16()
		if err != nil {
			return err
		}
		headerBytes = 4
	}

	sqcc, err := p.readByte()
	if err != nil {
		return err
	}

	if st := sqcc & 0x1F; st > MaxQuantizationStyle {
		return fmt.Errorf("QCC component %d: quantization style %d is not defined (max %d)",
			compIndex, st, MaxQuantizationStyle)
	}
	qcc := QuantizationComponent{
		ComponentIndex:    compIndex,
		QuantizationStyle: sqcc & 0x1F,
		NumGuardBits:      sqcc,
	}

	remaining := int(length) - headerBytes - 1
	if remaining < 0 {
		return fmt.Errorf("QCC marker segment length %d is too short", length)
	}
	style := sqcc & 0x1F

	switch style {
	case QuantizationNone:
		numBands := remaining
		qcc.StepSizes = make([]StepSize, numBands)
		for i := 0; i < numBands; i++ {
			exp, err := p.readByte()
			if err != nil {
				return err
			}
			qcc.StepSizes[i] = StepSize{Exponent: exp >> 3}
		}

	case QuantizationScalarDerived:
		val, err := p.readUint16()
		if err != nil {
			return err
		}
		qcc.StepSizes = []StepSize{{
			Mantissa: val & 0x07FF,
			Exponent: uint8(val >> 11),
		}}

	case QuantizationScalarExpounded:
		numBands := remaining / 2
		qcc.StepSizes = make([]StepSize, numBands)
		for i := 0; i < numBands; i++ {
			val, err := p.readUint16()
			if err != nil {
				return err
			}
			qcc.StepSizes[i] = StepSize{
				Mantissa: val & 0x07FF,
				Exponent: uint8(val >> 11),
			}
		}
	}

	m[compIndex] = qcc
	return nil
}

// readPOCEntries reads POC marker entries.
func (p *Parser) readPOCEntries() ([]ProgressionOrderChange, error) {
	length, err := p.readUint16()
	if err != nil {
		return nil, err
	}

	entrySize := 7
	if p.header.NumComponents >= 257 {
		entrySize = 9
	}

	// Lpoc counts itself; anything less leaves a negative entry count, which
	// make would panic on.
	if err := checkSegmentLen("POC", length, 2); err != nil {
		return nil, err
	}
	numEntries := (int(length) - 2) / entrySize
	entries := make([]ProgressionOrderChange, 0, numEntries)

	for i := 0; i < numEntries; i++ {
		poc := ProgressionOrderChange{}

		poc.ResolutionStart, err = p.readByte()
		if err != nil {
			return nil, err
		}

		if p.header.NumComponents < 257 {
			b, err := p.readByte()
			if err != nil {
				return nil, err
			}
			poc.ComponentStart = uint16(b)
		} else {
			poc.ComponentStart, err = p.readUint16()
			if err != nil {
				return nil, err
			}
		}

		poc.LayerEnd, err = p.readUint16()
		if err != nil {
			return nil, err
		}

		poc.ResolutionEnd, err = p.readByte()
		if err != nil {
			return nil, err
		}

		if p.header.NumComponents < 257 {
			b, err := p.readByte()
			if err != nil {
				return nil, err
			}
			poc.ComponentEnd = uint16(b)
		} else {
			poc.ComponentEnd, err = p.readUint16()
			if err != nil {
				return nil, err
			}
		}

		poc.ProgressionOrder, err = p.readByte()
		if err != nil {
			return nil, err
		}

		entries = append(entries, poc)
	}

	return entries, nil
}

// readPPT reads the PPT (packed packet headers, tile-part) marker segment.
func (p *Parser) readPPT() ([]byte, error) {
	length, err := p.readUint16()
	if err != nil {
		return nil, err
	}

	// Skip Zppt (index)
	if _, err := p.readByte(); err != nil {
		return nil, err
	}

	if int(length) < 3 {
		return nil, fmt.Errorf("marker segment length %d is too short", length)
	}
	return p.readBytes(int(length) - 3)
}
