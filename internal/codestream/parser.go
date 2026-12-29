package codestream

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

// Parser reads JPEG 2000 codestreams.
type Parser struct {
	r      io.Reader
	header *Header
	read   int // how many bytes have been read
	// hasCOD and hasQCD say that the header has had these segments, which a
	// main header has to have.
	hasCOD, hasQCD bool
	// hasComment says that header.Comment has been read, which a segment of
	// no text leaves empty.
	hasComment bool
	// tlm holds the entries of each TLM segment read so far under its Ztlm,
	// for joining in that order (see readTLM). A segment that is there is
	// not nil, whatever it holds.
	tlm [][]TileLength
}

// NewParser creates a new codestream parser.
func NewParser(r io.Reader) *Parser {
	return &Parser{
		r: r,
		header: &Header{
			ComponentCodingStyles: make(map[uint16]CodingStyleComponent),
			ComponentQuantization: make(map[uint16]QuantizationComponent),
		},
	}
}

// ReadHeader reads and parses the main header.
//
// Another part of the standard may lay out a segment, or bound a field, in a
// way this parser takes for a fault. Where one stops the parser and the header
// so far declares such a part, the error is an UnsupportedError that names it.
func (p *Parser) ReadHeader() (*Header, error) {
	h, err := p.readHeader()
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return h, err
	}
	var named *UnsupportedError
	if errors.As(err, &named) {
		return nil, err
	}
	if s := p.header.declaredExtension(); s != "" {
		return nil, &UnsupportedError{s}
	}
	return nil, err
}

func (p *Parser) readHeader() (*Header, error) {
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
			p.hasCOD = true
			p.header.CodingStyle, err = p.readCOD()
		case COC:
			err = p.readCOC(p.header.ComponentCodingStyles)
		case QCD:
			p.hasQCD = true
			p.header.Quantization, err = p.readQCD()
		case QCC:
			err = p.readQCC(p.header.ComponentQuantization)
		case POC:
			var pocs []ProgressionOrderChange
			pocs, err = p.readPOC()
			p.header.ProgressionOrderChanges = append(p.header.ProgressionOrderChanges, pocs...)
		case TLM:
			err = p.readTLM()
		case PLM:
			err = p.readPLM()
		case PPM:
			var data []byte
			data, err = p.readPackedHeaders("PPM")
			p.header.HasPackedPacketHeaders = true
			p.header.PackedPacketHeaders = append(p.header.PackedPacketHeaders, data...)
		case PPT:
			p.header.HasPPT = true
			_, err = p.readPackedHeaders("PPT")
		case RGN:
			var comp uint16
			var shift uint8
			if comp, shift, err = p.readRGN(); err == nil {
				if p.header.ROIShift == nil {
					p.header.ROIShift = make([]uint8, p.header.NumComponents)
				}
				p.header.ROIShift[comp] = shift
			}
		case CRG:
			_, err = p.readSegment("CRG") // nothing here uses it
		case COM:
			err = p.readCOM()
		case CAP:
			err = p.readCAP()
		case NLT:
			err = p.readNLT()
		case SOC, SOD, EOC, EPH:
			// Two bytes with no segment. Read as one they are misread, unlike
			// a segment that has no place here, which is stepped over.
			return nil, DelimiterError(marker, "the main header")
		case SOT:
			// Start of tile-part header - main header is complete
			if !p.hasCOD {
				return nil, errors.New("no COD marker segment in the main header, which has to have one (ISO/IEC 15444-1 A.6.1)")
			}
			if !p.hasQCD {
				return nil, errors.New("no QCD marker segment in the main header, which has to have one (ISO/IEC 15444-1 A.6.4)")
			}
			p.joinTLM()
			p.header.Length = p.read - 2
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
			// Step over the rest, noting what cannot be left out. The marker
			// is printed as a number: Marker has a String method, and %X of
			// that is the hex of its name.
			p.header.Extensions, err = p.readExtension(p.header.Extensions, marker)
			if err != nil {
				return nil, fmt.Errorf("failed to skip marker 0x%04X: %w", uint16(marker), err)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("failed to read %s marker: %w", marker, err)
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

// DelimiterError refuses a marker that has no segment and no place in a header.
// The two bytes behind it are not a length, and a reader that takes them for one
// steps over whatever number of bytes they spell.
func DelimiterError(marker Marker, header string) error {
	return fmt.Errorf("%s marker in %s, where ISO/IEC 15444-1 Table A.2 does not allow it", marker, header)
}

// readMarker reads the next marker, and refuses two bytes that are none.
func (p *Parser) readMarker() (Marker, error) {
	var b [2]byte
	if _, err := io.ReadFull(p.r, b[:]); err != nil {
		return 0, err
	}
	p.read += len(b)
	m := Marker(binary.BigEndian.Uint16(b[:]))
	if m>>8 != 0xFF {
		return 0, fmt.Errorf("expected a marker, found 0x%04X", uint16(m))
	}
	return m, nil
}

// segment is the marker segment a reader takes its fields from: what is left of
// the bytes its length gives it, and no others.
//
// Every reader takes its segment from readSegment, so where the next marker is
// does not depend on which fields a reader knows. Readers used to take them from
// the stream, and one that knew fewer than the segment had left the rest to be
// read as a marker, while one that knew more took them from the segment behind.
type segment struct {
	name string
	size int // the length the segment gives, which counts its own two bytes
	b    []byte
	// wide says a component index takes two bytes, which it does from 257
	// components up.
	wide bool
	// short says a field was asked for that the segment does not have. It read
	// as zero.
	short bool
}

// readSegment reads the segment behind a marker.
func (p *Parser) readSegment(name string) (*segment, error) {
	var b [2]byte
	if _, err := io.ReadFull(p.r, b[:]); err != nil {
		return nil, err
	}
	s := &segment{name: name, size: int(binary.BigEndian.Uint16(b[:])), wide: p.header.NumComponents >= 257}
	if s.size < 2 {
		return nil, fmt.Errorf("%s marker segment length %d is too short (minimum 2)", name, s.size)
	}
	s.b = make([]byte, s.size-2)
	if _, err := io.ReadFull(p.r, s.b); err != nil {
		return nil, err
	}
	p.read += s.size
	return s, nil
}

// uint takes the next field of n bytes.
func (s *segment) uint(n int) uint32 {
	if len(s.b) < n {
		s.b, s.short = nil, true
		return 0
	}
	v := uint32(0)
	for _, b := range s.b[:n] {
		v = v<<8 | uint32(b)
	}
	s.b = s.b[n:]
	return v
}

func (s *segment) u8() uint8   { return uint8(s.uint(1)) }
func (s *segment) u16() uint16 { return uint16(s.uint(2)) }

// component takes a component index.
func (s *segment) component() uint16 {
	if s.wide {
		return s.u16()
	}
	return uint16(s.u8())
}

// atLeast is the error of a segment without the fields it was asked for, or nil.
func (s *segment) atLeast() error {
	if s.short {
		return fmt.Errorf("%s marker segment length %d is too short for its fields", s.name, s.size)
	}
	return nil
}

// exactly is atLeast, and the error of a segment with more than its fields.
func (s *segment) exactly() error {
	if len(s.b) > 0 {
		return fmt.Errorf("%s marker segment length %d is %d more than its fields take", s.name, s.size, len(s.b))
	}
	return s.atLeast()
}

// readSIZ reads the SIZ (image and tile size) marker segment.
func (p *Parser) readSIZ() error {
	if err := p.expectMarker(SIZ); err != nil {
		return err
	}
	s, err := p.readSegment("SIZ")
	if err != nil {
		return err
	}
	h := p.header
	h.Profile = s.u16() // Rsiz
	h.ImageWidth, h.ImageHeight = s.uint(4), s.uint(4)
	h.ImageXOffset, h.ImageYOffset = s.uint(4), s.uint(4)
	h.TileWidth, h.TileHeight = s.uint(4), s.uint(4)
	h.TileXOffset, h.TileYOffset = s.uint(4), s.uint(4)
	h.NumComponents = s.u16()
	if want := 38 + 3*int(h.NumComponents); s.size != want {
		return fmt.Errorf("SIZ length mismatch: expected %d, got %d", want, s.size)
	}
	h.ComponentInfo = make([]ComponentInfo, h.NumComponents)
	for i := range h.ComponentInfo {
		h.ComponentInfo[i] = ComponentInfo{BitDepth: s.u8(), SubsamplingX: s.u8(), SubsamplingY: s.u8()}
	}
	return s.exactly()
}

// codeBlockExp takes the width or the height of a code-block, less 2, as an
// exponent. It is the low four bits of its byte: the high four are x in ISO/IEC
// 15444-1 Table A.18, and "the decoder shall ignore these bits" (A.1.3).
func (s *segment) codeBlockExp() uint8 { return s.u8() & 0x0F }

// readCOD reads the COD (coding style default) marker segment.
func (p *Parser) readCOD() (CodingStyleDefault, error) {
	s, err := p.readSegment("COD")
	if err != nil {
		return CodingStyleDefault{}, err
	}
	cod := CodingStyleDefault{
		CodingStyle:         s.u8(),
		ProgressionOrder:    s.u8(),
		NumLayers:           s.u16(),
		MultipleComponentXf: s.u8(),
		NumDecompositions:   s.u8(),
		CodeBlockWidthExp:   s.codeBlockExp(),
		CodeBlockHeightExp:  s.codeBlockExp(),
		CodeBlockStyle:      s.u8(),
		WaveletTransform:    s.u8(),
	}
	cod.PrecinctSizes, err = p.precinctSizes(s, cod.CodingStyle, cod.NumDecompositions)
	return cod, err
}

// readCOC reads a COC (coding style component) marker segment into m.
func (p *Parser) readCOC(m map[uint16]CodingStyleComponent) error {
	s, err := p.readSegment("COC")
	if err != nil {
		return err
	}
	coc := CodingStyleComponent{
		ComponentIndex:     s.component(),
		CodingStyle:        s.u8(),
		NumDecompositions:  s.u8(),
		CodeBlockWidthExp:  s.codeBlockExp(),
		CodeBlockHeightExp: s.codeBlockExp(),
		CodeBlockStyle:     s.u8(),
		WaveletTransform:   s.u8(),
	}
	coc.PrecinctSizes, err = p.precinctSizes(s, coc.CodingStyle, coc.NumDecompositions)
	m[coc.ComponentIndex] = coc
	return err
}

// precinctSizes takes the precinct sizes that end a COD or COC: one for each
// resolution where the coding style says there are any, and nothing after them
// (Equations A-2 and A-3).
//
// Part 2 puts something of its own before or after them, the overlap (T.801
// Table A.7) or SXcod (A.2.3), and Part 10 has a longer COD. The length of the
// segment is not judged where the header declares another part of the standard,
// or a number of levels that only one of them has: the codestream is refused by
// name once its header is read.
func (p *Parser) precinctSizes(s *segment, style, levels uint8) ([]PrecinctSize, error) {
	if err := s.atLeast(); err != nil {
		return nil, err
	}
	n := int(levels) + 1
	extended := style&scodBlockExt != 0 || levels > MaxDecompositionLevels || p.header.declaredExtension() != ""
	if extended {
		n = len(s.b)
	}
	if style&CodingStylePrecincts == 0 || style&scodBlockExt != 0 || p.header.part2(rsizOverlap) {
		n = 0
	}
	var sizes []PrecinctSize
	for ; n > 0; n-- {
		pp := s.u8()
		sizes = append(sizes, PrecinctSize{WidthExp: pp & 0x0F, HeightExp: pp >> 4})
	}
	if extended {
		return sizes, nil
	}
	return sizes, s.exactly()
}

// readQCD reads the QCD (quantization default) marker segment.
func (p *Parser) readQCD() (QuantizationDefault, error) {
	s, err := p.readSegment("QCD")
	if err != nil {
		return QuantizationDefault{}, err
	}
	return s.quantization()
}

// readQCC reads a QCC (quantization component) marker segment into m.
func (p *Parser) readQCC(m map[uint16]QuantizationComponent) error {
	s, err := p.readSegment("QCC")
	if err != nil {
		return err
	}
	comp := s.component()
	s.name = fmt.Sprintf("QCC component %d", comp)
	q, err := s.quantization()
	m[comp] = QuantizationComponent{ComponentIndex: comp, QuantizationStyle: q.QuantizationStyle,
		NumGuardBits: q.NumGuardBits, StepSizes: q.StepSizes}
	return err
}

// quantization takes what QCD and QCC have in common: the style, and as many
// step sizes as the segment has. Whether they are enough depends on the
// decomposition levels of the components they are for, which the segment does
// not say; see validateQuantization.
func (s *segment) quantization() (QuantizationDefault, error) {
	sq := s.u8()
	q := QuantizationDefault{QuantizationStyle: sq & 0x1F, NumGuardBits: sq}
	if err := checkQuantizationStyle(s.name, q.QuantizationStyle); err != nil {
		return q, err
	}
	for {
		var step StepSize
		if q.QuantizationStyle == QuantizationNone {
			// An exponent alone, in the high five bits of a byte. The low three
			// are x in ISO/IEC 15444-1 Table A.29, and "the decoder shall ignore
			// these bits" (A.1.3). The table gives this style for the reversible
			// transform only, where a step has no use for a mantissa. Over the
			// 9-7 ojph_expand refuses it, and opj_decompress reads it as a step
			// with a mantissa of 0 (Equation E-3), as this decoder does.
			step.Exponent = s.u8() >> 3
		} else {
			v := s.u16()
			step = StepSize{Mantissa: v & 0x07FF, Exponent: uint8(v >> 11)} // Table A.30
		}
		q.StepSizes = append(q.StepSizes, step)
		if len(s.b) == 0 || q.QuantizationStyle == QuantizationScalarDerived {
			break
		}
	}
	return q, s.exactly()
}

// readPOC reads the POC (progression order change) marker segment.
func (p *Parser) readPOC() ([]ProgressionOrderChange, error) {
	s, err := p.readSegment("POC")
	if err != nil {
		return nil, err
	}
	var pocs []ProgressionOrderChange
	for len(s.b) > 0 {
		pocs = append(pocs, ProgressionOrderChange{
			ResolutionStart:  s.u8(),
			ComponentStart:   s.component(),
			LayerEnd:         s.u16(),
			ResolutionEnd:    s.u8(),
			ComponentEnd:     s.component(),
			ProgressionOrder: s.u8(),
		})
	}
	return pocs, s.exactly()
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
//
// The tile index of an entry that gives none is its place in its own segment.
func (p *Parser) readTLM() error {
	s, err := p.readSegment("TLM")
	if err != nil {
		return err
	}
	ztlm, stlm := s.u8(), s.u8()
	if err := s.atLeast(); err != nil {
		return err
	}
	for len(p.tlm) <= int(ztlm) {
		p.tlm = append(p.tlm, nil)
	}
	if p.tlm[ztlm] != nil {
		return fmt.Errorf("two TLM segments with Ztlm %d in the main header", ztlm)
	}
	indexSize := int(stlm >> 4 & 3) // ST: the bytes of a tile index, 0 to 2
	if indexSize == 3 {
		return fmt.Errorf("invalid ST value in TLM: %d", indexSize)
	}
	lengthSize := 2 + int(stlm>>6&1)*2 // SP
	entries := make([]TileLength, len(s.b)/(indexSize+lengthSize))
	for i := range entries {
		entries[i].TileIndex = uint16(i)
		if indexSize > 0 {
			entries[i].TileIndex = uint16(s.uint(indexSize))
		}
		entries[i].Length = s.uint(lengthSize)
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
	s, err := p.readSegment("PLM")
	if err != nil {
		return err
	}
	s.u8() // Zplm
	for len(s.b) > 0 {
		if n := s.packetLength(); !s.short {
			p.header.PacketLengths = append(p.header.PacketLengths, n)
			continue
		}
		return nil // it goes on in the next segment
	}
	return s.atLeast()
}

// packetLength takes a length of the variable-length code of A.7.2.
func (s *segment) packetLength() uint32 {
	v := uint32(0)
	for {
		b := s.u8()
		v = v<<7 | uint32(b&0x7F)
		if b&0x80 == 0 {
			return v
		}
	}
}

// readPackedHeaders reads a PPM or a PPT marker segment, which hold packet
// headers behind an index (A.7.4, A.7.5).
func (p *Parser) readPackedHeaders(name string) ([]byte, error) {
	s, err := p.readSegment(name)
	if err != nil {
		return nil, err
	}
	s.u8() // Zppm or Zppt
	return s.b, s.atLeast()
}

// readRGN reads one RGN (region of interest) marker segment, from the main
// header or a tile-part header, and returns the component it names and its shift.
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
func (p *Parser) readRGN() (comp uint16, sprgn uint8, err error) {
	s, err := p.readSegment("RGN")
	if err != nil {
		return 0, 0, err
	}
	want := 5
	if s.wide {
		want = 6
	}
	// A rectangle or an ellipse has four 32-bit coordinates after the shift
	// (T.801 Table A.18), and Table A.17 gives Crgn two bytes always.
	if n := s.size - 16; n == want || n == 6 {
		return 0, 0, &UnsupportedError{"a region of interest of arbitrary shape (RGN, " + part + "2)"}
	}
	if s.size != want {
		return 0, 0, fmt.Errorf("RGN: segment is %d bytes, expected %d for %d components",
			s.size, want, p.header.NumComponents)
	}
	comp = s.component()
	if srgn := s.u8(); srgn != 0 {
		return 0, 0, fmt.Errorf("RGN: ROI style %d is not defined; only 0, the "+
			"max-shift method, exists in ISO/IEC 15444-1", srgn)
	}
	if comp >= p.header.NumComponents {
		return 0, 0, fmt.Errorf("RGN: names component %d of %d", comp, p.header.NumComponents)
	}
	return comp, s.u8(), nil
}

// readCOM reads the COM (comment) marker segment.
func (p *Parser) readCOM() error {
	s, err := p.readSegment("COM")
	if err != nil {
		return err
	}
	rcom := s.u16()
	if err := s.atLeast(); err != nil {
		return err
	}
	p.header.CommentType = rcom

	// Binary data is a comment only if it reads as text, and gives way to a
	// segment that is labeled as text. One of no bytes, which Table A.43 does not
	// have (Lcom is 5 or more) and OpenJPEG reads, is a comment like another.
	switch data := s.b; {
	case rcom == CommentLatin9:
		p.header.Comment, p.hasComment = DecodeLatin9(data), true
	case rcom == CommentBinary && !p.hasComment && utf8.Valid(data):
		p.header.Comment, p.hasComment = string(data), true
	}
	return nil
}

// readCAP reads the CAP (extended capabilities) marker segment.
// The CAP marker is defined in ISO/IEC 15444-1 A.5.2 and is required
// for HTJ2K (Part 15) to indicate High-Throughput mode.
func (p *Parser) readCAP() error {
	s, err := p.readSegment("CAP")
	if err != nil {
		return err
	}
	caps := &CapabilitiesMarker{Pcap: s.uint(4)}
	for len(s.b) >= 2 {
		caps.CCAPi = append(caps.CCAPi, s.u16())
	}
	p.header.Capabilities = caps
	return s.atLeast()
}

// readNLT reads the NLT (Non-Linearity point Transform) marker segment, whose
// component index is two bytes always (ISO/IEC 15444-2 A.3.10).
func (p *Parser) readNLT() error {
	s, err := p.readSegment("NLT")
	if err != nil {
		return err
	}
	nlt := NLTMarker{ComponentIndex: s.u16(), BitDepth: s.u8(), TransformType: s.u8()}
	if err := s.atLeast(); err != nil {
		return err
	}
	// Types 0 and 3 take no parameters, so their segment ends here; OpenJPH
	// refuses one of another length. The parameters of the other types are
	// left where they are, so that the header is parsed to its end and the
	// decoder can refuse the type by name.
	if t := nlt.TransformType; len(s.b) > 0 && (t == NLTTypeNone || t == NLTTypeBinaryComplement) {
		return fmt.Errorf("NLT marker segment of type %d is %d bytes long, want 6", t, s.size)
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
	case SOC, SOD, EOC, EPH:
		return DelimiterError(marker, "a tile-part header")
	case COD:
		cod, err := p.readCOD()
		tph.CodingStyle = &cod
		return err
	case COC:
		return p.readCOC(tph.ComponentCodingStyles)
	case QCD:
		qcd, err := p.readQCD()
		tph.Quantization = &qcd
		return err
	case QCC:
		return p.readQCC(tph.ComponentQuantization)
	case RGN:
		comp, shift, err := p.readRGN()
		if err != nil {
			return err
		}
		if tph.ROIShift == nil {
			tph.ROIShift = make(map[uint16]uint8)
		}
		tph.ROIShift[comp] = shift
	case POC:
		// One POC is allowed in each tile-part header, and together they list
		// the tile's progressions in order (A.6.6).
		pocs, err := p.readPOC()
		tph.ProgressionOrderChanges = append(tph.ProgressionOrderChanges, pocs...)
		return err
	case NLT:
		tph.HasNLT = true
		_, err := p.readSegment("NLT")
		return err
	case PPT:
		data, err := p.readPackedHeaders("PPT")
		tph.HasPackedPacketHeaders = true
		tph.PackedPacketHeaders = append(tph.PackedPacketHeaders, data...)
		return err
	case PPM:
		tph.HasPPM = true
		_, err := p.readPackedHeaders("PPM")
		return err
	default:
		// A reserved marker is two bytes with no segment behind it (A.1).
		if marker.IsReserved() {
			return nil
		}
		var err error
		tph.Extensions, err = p.readExtension(tph.Extensions, marker)
		return err
	}
	return nil
}

// ParseTilePartHeader reads the marker segments of one tile-part header — the
// bytes between its SOT marker segment and its SOD marker — and adds what they
// declare to tph, so that a tile split across tile-parts accumulates one
// record. main supplies the component count, which fixes how wide a component
// index is in COC, QCC, RGN and POC. What they declare is judged once it is
// applied to the tile: see ForTile and Validate.
func ParseTilePartHeader(main *Header, segments []byte, tph *TilePartHeader) error {
	if tph.ComponentCodingStyles == nil {
		tph.ComponentCodingStyles = make(map[uint16]CodingStyleComponent)
	}
	if tph.ComponentQuantization == nil {
		tph.ComponentQuantization = make(map[uint16]QuantizationComponent)
	}
	p := &Parser{r: bytes.NewReader(segments), header: main}
	for {
		marker, err := p.readMarker()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := p.readTilePartSegment(tph, marker); err != nil {
			return fmt.Errorf("%s marker segment: %w", marker, err)
		}
	}
}
