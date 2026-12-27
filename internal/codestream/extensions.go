package codestream

import (
	"encoding/binary"
	"fmt"
	"strings"
)

// What a codestream asks for beyond ISO/IEC 15444-1 and 15444-15.
//
// Clause A.1 of Part 1 has a decoder step over a marker segment it does not
// know, so a codestream that uses another part of the standard parses, and
// what it holds is then reconstructed as if the extension were not there. The
// parser therefore records every extension it recognizes, here, and the
// decoder refuses each by name. Clause and table numbers are those of ITU-T
// T.801 (06/2021), which is Part 2, unless another text is named.

// Markers of the parts this package does not implement.
const (
	QPD  Marker = 0xFF5A // Quantization default, precinct (Part 2 A.3.11)
	QPC  Marker = 0xFF5B // Quantization component, precinct (Part 2 A.3.12)
	DCO  Marker = 0xFF70 // Variable DC offset (Part 2 A.3.1)
	VMS  Marker = 0xFF71 // Visual masking (Part 2 A.3.2)
	DFS  Marker = 0xFF72 // Downsampling factor style (Part 2 A.3.3)
	ATK  Marker = 0xFF79 // Arbitrary transformation kernel (Part 2 A.3.5)
	NSI  Marker = 0xFF54 // Additional dimension image size (Part 10 A.2.1)
	SEC  Marker = 0xFF65 // Main security marker segment (Part 8 5.5)
	EPC  Marker = 0xFF68 // Error protection capability (Part 11 A.6.2)
	RED  Marker = 0xFF69 // Residual error descriptor (Part 11 A.6.4)
	part        = "ISO/IEC 15444-"
)

// extensionMarkers names each marker segment that is not read and cannot be
// passed over: every one of them changes how samples are reconstructed or
// where they are found. EPC and RED are not here, because what they hold
// decides; see readExtension.
//
// Passed over as any unknown marker segment is, because nothing depends on
// them: RLT (Part 2 A.3.14), the lengths of precincts; CPF (Part 15) and PRF
// (Part 1 A.5.3), which name a profile; EPB (Part 11), whose parity bytes
// stand beside data they leave as it was; and ESD (Part 11), a measure of how
// sensitive the data is to errors.
var extensionMarkers = map[Marker]string{
	DCO: "a variable DC offset (DCO, " + part + "2)",
	VMS: "visual masking (VMS, " + part + "2)",
	DFS: "an arbitrary decomposition style (DFS, " + part + "2)",
	ADS: "an arbitrary decomposition style (ADS, " + part + "2)",
	ATK: "an arbitrary wavelet kernel (ATK, " + part + "2)",
	CBD: "a multiple component transform (CBD, " + part + "2)",
	MCT: "a multiple component transform (MCT, " + part + "2)",
	MCC: "a multiple component transform (MCC, " + part + "2)",
	MCO: "a multiple component transform (MCO, " + part + "2)",
	QPD: "quantization by precinct (QPD, " + part + "2)",
	QPC: "quantization by precinct (QPC, " + part + "2)",
	SEC: "JPSEC protection (SEC, " + part + "8)",
	NSI: "a volume (NSI, " + part + "10)",
}

// Extension is one use of another part of the standard found in a header.
type Extension struct {
	Marker  Marker // the marker segment that shows it
	Feature string // what it is, in words, with the part that defines it
}

// UnsupportedError is a header that cannot be represented by Header because
// of an extension it uses: a field holds something Part 1 has no value for.
type UnsupportedError struct {
	Feature string
}

func (e *UnsupportedError) Error() string { return e.Feature + " is not supported" }

// addExtension adds to list what marker shows, once for each marker, so that
// the list is bounded by the markers there are and not by the file.
func addExtension(list []Extension, marker Marker, feature string) []Extension {
	for _, e := range list {
		if e.Marker == marker {
			return list
		}
	}
	return append(list, Extension{Marker: marker, Feature: feature})
}

// readExtension steps over the segment of a marker this package does not
// implement, and adds it to list if passing it over could change what is
// decoded.
func (p *Parser) readExtension(list []Extension, marker Marker) ([]Extension, error) {
	if marker != EPC && marker != RED {
		if err := p.skipMarkerSegment(); err != nil {
			return list, err
		}
		if feature, ok := extensionMarkers[marker]; ok {
			list = addExtension(list, marker, feature)
		}
		return list, nil
	}
	length, err := p.readUint16()
	if err != nil {
		return list, err
	}
	body, err := p.readBytes(int(length) - 2)
	if err != nil {
		return list, err
	}
	feature := jpwlFeature(marker, body)
	if feature == "" {
		return list, nil
	}
	return addExtension(list, marker, feature), nil
}

// jpwlFeature says what an EPC or RED segment (ITU-T T.810, which is Part 11)
// declares that a decoder cannot pass over, or returns "".
//
// Most of Part 11 is built to be passed over. What is not is a registered
// technique, which EPC lists by number: number 2, of Annex H, codes the
// code-blocks with another arithmetic coder. Number 0 is EPB with a code of
// its own, which adds parity and changes no data. And RED may say that errors
// remain in the data, which is then not what was encoded.
func jpwlFeature(marker Marker, body []byte) string {
	if marker == RED {
		if len(body) > 0 && body[0]&1 != 0 {
			return "data with errors left in it (RED, " + part + "11)"
		}
		return ""
	}
	// Pcrc (2), DL (4), Pepc (1), then ID (2), LID (2) and LID bytes for each
	// technique, which are there when the top bit of Pepc is set.
	if len(body) < 7 || body[6]&0x80 == 0 {
		return ""
	}
	for rest := body[7:]; len(rest) >= 4; {
		if id := binary.BigEndian.Uint16(rest); id != 0 {
			return fmt.Sprintf("error protection technique %d (EPC, %s11)", id, part)
		}
		n := 4 + int(binary.BigEndian.Uint16(rest[2:]))
		if n > len(rest) {
			break
		}
		rest = rest[n:]
	}
	return ""
}

// rsizPart2 is the bit of Rsiz that says the bits below it are the
// capabilities of Part 2 (Table A.2).
const rsizPart2 = 0x8000

// rsizRequired names the capabilities Table A.2 marks "required to decode":
// "no useful data or image can be reconstructed without the use of this
// capability". Trellis coded quantization (0x0004), visual masking (0x0008)
// and the non-linearity (0x0200) are "useful" and not here: the first two are
// refused where the header uses them, and the third is read.
var rsizRequired = []struct {
	bit     uint16
	feature string
}{
	{0x0001, "a variable DC offset"},
	{0x0002, "variable scalar quantization"},
	{0x0010, "single sample overlap"},
	{0x0020, "an arbitrary decomposition style"},
	{0x0040, "an arbitrary wavelet kernel"},
	{0x0080, "a whole-sample symmetric wavelet kernel"},
	{0x0100, "a multiple component transform"},
	{0x0400, "a region of interest of arbitrary shape"},
	{0x0800, "quantization by precinct"},
	{0x3000, "a reserved capability"},
}

// Bits of Rsiz that change how later marker segments are laid out.
const (
	rsizOverlap  = 0x0010
	rsizMCT      = 0x0100
	scodBlockExt = 0x20 // Scod: SXcod follows SPcod (Tables A.5 and A.11bis)
)

func (h *Header) part2(bit uint16) bool {
	return h.Profile&rsizPart2 != 0 && h.Profile&bit != 0
}

// UnsupportedExtension describes the first thing in the main header that
// another part of the standard defines and this package does not implement,
// or returns "". What a marker segment or a field of one shows is described
// first, and what Rsiz and CAP only declare after it.
func (h *Header) UnsupportedExtension() string {
	if len(h.Extensions) == 0 {
		if s := codingExtension(&h.CodingStyle, h.ComponentCodingStyles); s != "" {
			return s
		}
	}
	return h.declaredExtension()
}

// declaredExtension is UnsupportedExtension without the fields of the coding
// style. A header the parser stopped at may be damaged, and then a value there
// that Part 2 defines shows nothing.
func (h *Header) declaredExtension() string {
	if len(h.Extensions) > 0 {
		return h.Extensions[0].Feature
	}
	if h.Profile&rsizPart2 != 0 {
		for _, r := range rsizRequired {
			if h.Profile&r.bit != 0 {
				return fmt.Sprintf("%s (Rsiz 0x%04X, %s2)", r.feature, h.Profile, part)
			}
		}
	}
	return h.capExtension()
}

// capExtension describes a part of the standard that CAP says is needed, or
// returns "". Pcap has a bit for each part, the first for Part 1 (Part 1
// Table A.11ter).
//
// Parts 2 and 15 are judged by what the header uses, and Part 11 by its own
// marker segments. The bit of Part 17 is passed over where Part 15's is clear
// and the code-blocks are HT: releases of this library before v1.4.0 set it by
// mistake for Part 15's (see CapPcapHTJ2K), and Part 17 is built on Part 15.
func (h *Header) capExtension() string {
	if h.Capabilities == nil {
		return ""
	}
	pcap := h.Capabilities.Pcap
	for n := 1; n <= 32; n++ {
		if pcap&(1<<(32-n)) == 0 {
			continue
		}
		switch n {
		case 1, 2, 11, 15:
			continue
		case 17:
			if pcap&CapPcapHTJ2K == 0 && h.CodingStyle.UsesHT() {
				continue
			}
		}
		return fmt.Sprintf("a capability of %s%d (Pcap 0x%08X)", part, n, pcap)
	}
	return ""
}

// UnsupportedExtension is Header.UnsupportedExtension for what tile-part
// headers declare.
func (t *TilePartHeader) UnsupportedExtension() string {
	if len(t.Extensions) > 0 {
		return t.Extensions[0].Feature
	}
	return codingExtension(t.CodingStyle, t.ComponentCodingStyles)
}

// codingExtension describes the first value in a COD, which may be nil, or in
// any of the COCs that Part 1 does not define and Part 2 does, or returns "".
func codingExtension(cod *CodingStyleDefault, cocs map[uint16]CodingStyleComponent) string {
	if cod != nil {
		if s := scodExtension("Scod", cod.CodingStyle); s != "" {
			return s
		}
		if cod.MultipleComponentXf > 1 {
			return componentTransformExtension(cod.MultipleComponentXf)
		}
		if s := spcodExtension("SPcod", cod.NumDecompositions, cod.WaveletTransform); s != "" {
			return s
		}
	}
	// The lowest component, so that a file is always refused in the same words.
	found, first := "", -1
	for c, coc := range cocs {
		s := scodExtension("Scoc", coc.CodingStyle)
		if s == "" {
			s = spcodExtension("SPcoc", coc.NumDecompositions, coc.WaveletTransform)
		}
		if s != "" && (first < 0 || int(c) < first) {
			found, first = fmt.Sprintf("%s, in the COC of component %d,", s, c), int(c)
		}
	}
	return found
}

// scodExtension describes the bits of a coding style that Table A.5 adds.
// They are zero in a Part 1 codestream (Part 1 Table A.13), and opj_decompress
// refuses a COD with any of them set.
func scodExtension(field string, scod uint8) string {
	switch {
	case scod&0x18 != 0:
		return fmt.Sprintf("a code-block partition with an offset (%s 0x%02X, %s2)", field, scod, part)
	case scod&scodBlockExt != 0:
		return fmt.Sprintf("a block coder extension (%s 0x%02X, %s2)", field, scod, part)
	case scod&0xC0 != 0:
		return fmt.Sprintf("a reserved coding style (%s 0x%02X)", field, scod)
	}
	return ""
}

// componentTransformExtension describes a component transformation above 1
// (Table A.8).
func componentTransformExtension(v uint8) string {
	if v > 6 {
		return fmt.Sprintf("a reserved component transform (SGcod %d)", v)
	}
	var kinds []string
	if v&2 != 0 {
		kinds = append(kinds, "array-based")
	}
	if v&4 != 0 {
		kinds = append(kinds, "wavelet-based")
	}
	return fmt.Sprintf("a multiple component transform, %s (SGcod %d, %s2)", strings.Join(kinds, " and "), v, part)
}

// spcodExtension describes the values Tables A.9 and A.10 add for the
// decomposition and the wavelet.
func spcodExtension(field string, levels, wavelet uint8) string {
	if levels > 0x80 {
		return fmt.Sprintf("an arbitrary decomposition style (%s decomposition 0x%02X, %s2)", field, levels, part)
	}
	if wavelet > 1 {
		return fmt.Sprintf("an arbitrary wavelet kernel (%s transform %d, %s2)", field, wavelet, part)
	}
	return ""
}

// HeaderIsNotTheImage describes an extension under which the components SIZ
// and COD describe are not those of the image, or returns "". Under a
// multiple component transform CBD gives the number and depth of the image's
// components (A.3.6), and a volume has a third dimension (Part 10 A.2.1).
func (h *Header) HeaderIsNotTheImage() string {
	for _, e := range h.Extensions {
		switch e.Marker {
		case NSI, CBD, MCT, MCC, MCO:
			return e.Feature
		}
	}
	if v := h.CodingStyle.MultipleComponentXf; v > 1 {
		return componentTransformExtension(v)
	}
	if h.part2(rsizMCT) {
		return fmt.Sprintf("a multiple component transform (Rsiz 0x%04X, %s2)", h.Profile, part)
	}
	return ""
}

// checkQuantizationStyle refuses a quantization style this package has no
// reader for: by name for those of Table A.12, and as undefined for the rest.
func checkQuantizationStyle(what string, style uint8) error {
	if style <= MaxQuantizationStyle {
		return nil
	}
	switch style {
	case 3, 4, 5:
		return &UnsupportedError{fmt.Sprintf("a variable deadzone (%s: quantization style %d, %s2)", what, style, part)}
	case 9, 10:
		return &UnsupportedError{fmt.Sprintf("trellis coded quantization (%s: quantization style %d, %s2)", what, style, part)}
	}
	return fmt.Errorf("%s: quantization style %d is not defined (max %d)", what, style, MaxQuantizationStyle)
}
