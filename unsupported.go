package jpeg2000

// Refusing what this decoder does not implement.
//
// A JPEG 2000 codestream may use a good deal that an encoder rarely chooses:
// per-component coding styles, progression order changes, packet headers moved
// into the main header, block coder variants, regions of interest, and any of
// these again for a single tile. This decoder implements part of that. For the
// rest there are two possible behaviors, and until this file existed it had the
// wrong one: it parsed the marker segment, did nothing with it, and returned an
// image. Thirteen of the standard's own conformance codestreams decoded that
// way, to samples off by thousands, with a nil error.
//
// A decoder that cannot read a file has to say so. Everything here exists to
// turn "wrong samples" into either "right samples" or an error that names the
// feature, so that a caller can tell a file this library cannot read from a
// file that holds what it returned.

import (
	"errors"
	"fmt"
	"strings"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// ErrUnsupportedFeature is the error every decode entry point returns, wrapped
// with text naming the feature, for a well-formed file that uses a part of
// ISO/IEC 15444-1 or 15444-15 this decoder does not implement, or anything of
// the other parts of the standard except the non-linearity floating-point
// samples use, or that holds more than one image without saying that a JP2 or
// JPH reader can read it. Test for it with errors.Is: it means the file is
// not at fault and another decoder will read it, which a caller may want to
// handle differently from a damaged file.
//
// DecodeMetadata returns it only for a file whose image is not what the
// header of its first codestream describes: one of several images, a volume,
// or one with a multiple component transform. For a few features the header
// has no reading without them, and it returns it for those too. The header of
// any other file is read correctly, and its dimensions, depth and layout are
// reported as they are.
var ErrUnsupportedFeature = errors.New("jpeg2000: unsupported codestream feature")

// unsupportedError is one refusal: the feature, in words a reader can match
// against the standard, with the marker and value where that helps.
type unsupportedError struct {
	feature string
}

func (e *unsupportedError) Error() string { return "jpeg2000: " + e.feature + " is not supported" }
func (e *unsupportedError) Unwrap() error { return ErrUnsupportedFeature }

func unsupportedf(format string, args ...interface{}) error {
	return &unsupportedError{feature: fmt.Sprintf(format, args...)}
}

// checkExtensions refuses a codestream whose main header uses another part of
// the standard. It looks at the header as parsed: folding the components
// together first would compare an extension's values as if they were Part 1's.
func checkExtensions(h *codestream.Header) error {
	if s := h.UnsupportedExtension(); s != "" {
		return unsupportedf("%s", s)
	}
	return nil
}

// checkHeaderDescribes refuses a header whose image has other components or
// dimensions than it gives, which DecodeMetadata would report as they are.
func checkHeaderDescribes(h *codestream.Header) error {
	if s := h.HeaderIsNotTheImage(); s != "" {
		return unsupportedf("%s", s)
	}
	return nil
}

// extensionError is the refusal behind an error of the header parser, or nil
// when the error is not one.
func extensionError(err error) error {
	var ext *codestream.UnsupportedError
	if errors.As(err, &ext) {
		return unsupportedf("%s", ext.Feature)
	}
	return nil
}

// tilePartHeaderError is the error for a tile-part header of the given tile
// that could not be read.
func tilePartHeaderError(tile int, err error) error {
	var ext *codestream.UnsupportedError
	if errors.As(err, &ext) {
		return unsupportedf("%s, in tile %d,", ext.Feature, tile)
	}
	return fmt.Errorf("jpeg2000: tile %d: tile-part header: %w", tile, err)
}

// featureScope says what a refusal is protecting. Decoding samples needs every
// parameter to be honored. Locating packets — BuildPacketIndex and
// ExtractPackets — needs only the ones that decide where a packet's bytes are,
// so a codestream whose components are quantized differently is indexed
// correctly even though it cannot be decoded.
type featureScope int

const (
	scopeSamples featureScope = iota
	scopeLayout
)

// codeBlockHTMixed is bit 7 of the code-block style, which ISO/IEC 15444-15
// sets together with bit 6 when a tile-component mixes HT code-blocks with
// Part 1 ones. Alone it is reserved.
const codeBlockHTMixed uint8 = 0x80

// describeSegmenting names the two bits of the SPcod and SPcoc code-block
// style (ISO/IEC 15444-1 Table A.19) that divide a code-block's data into
// several codeword segments, for those set in mask.
func describeSegmenting(mask uint8) string {
	var parts []string
	if mask&codestream.CodeBlockBypass != 0 {
		parts = append(parts, fmt.Sprintf("selective arithmetic coding bypass (0x%02X)", codestream.CodeBlockBypass))
	}
	if mask&codestream.CodeBlockTermination != 0 {
		parts = append(parts, fmt.Sprintf("termination on each coding pass (0x%02X)", codestream.CodeBlockTermination))
	}
	return strings.Join(parts, " and ")
}

// checkCodeBlockStyle refuses a code-block style the block decoders do not
// implement.
//
// For the Part 1 coder four of the six bits are honored. Reset, vertically
// causal context and segmentation symbols are decoded (see T1.DecodeStyled).
// Predictable termination constrains only how an encoder ends a codeword
// segment, and a decoder reads the result the same way either way (D.4.2).
// Bypass and termination on each coding pass split a code-block's
// contribution into several codeword segments, each with its own length in the
// packet header (B.10.7.2); neither the packet reader nor the block decoder
// does that, and reading one length where several were written loses the
// packet stream from that code-block on.
//
// For the HT coder none of the six Part 1 bits is refused, because none
// changes what this decoder reads. ISO/IEC 15444-15 allows the vertically
// causal one beside HT, where it governs how the refinement passes form their
// contexts and leaves the cleanup pass alone; this decoder reads the cleanup
// pass and refuses a code-block that carries more (see readPacketBody). The other
// five it requires to be zero when every code-block is HT, and they describe
// nothing an HT code-block has. ojph_expand refuses a codestream that sets
// one; opj_decompress decodes it as if it were clear, and so does this
// decoder, as it always has.
func checkCodeBlockStyle(style uint8) error {
	if style&codeBlockHTMixed != 0 {
		if style&codestream.CodeBlockHT == 0 {
			return unsupportedf("code-block style 0x%02X: the reserved bit 0x80", style)
		}
		return unsupportedf("code-block style 0x%02X: HT and Part 1 code-blocks mixed (0x80)", style)
	}
	if style&codestream.CodeBlockHT != 0 {
		return nil
	}
	if bad := style & (codestream.CodeBlockBypass | codestream.CodeBlockTermination); bad != 0 {
		return unsupportedf("code-block style 0x%02X: %s", style, describeSegmenting(bad))
	}
	return nil
}

// codingDifference describes the first way two components' coding styles
// differ, or returns "" when a decode cannot tell them apart. In scopeLayout
// only the parameters that place packets and their code-blocks count.
func codingDifference(a, b codestream.CodingStyleDefault, scope featureScope) string {
	if a.NumDecompositions != b.NumDecompositions {
		return fmt.Sprintf("%d decomposition levels against %d", a.NumDecompositions, b.NumDecompositions)
	}
	if a.CodeBlockWidthExp != b.CodeBlockWidthExp || a.CodeBlockHeightExp != b.CodeBlockHeightExp {
		return fmt.Sprintf("%dx%d code-blocks against %dx%d",
			a.CodeBlockWidth(), a.CodeBlockHeight(), b.CodeBlockWidth(), b.CodeBlockHeight())
	}
	for r := 0; r <= int(a.NumDecompositions); r++ {
		ax, ay := precinctExps(a, r)
		bx, by := precinctExps(b, r)
		if ax != bx || ay != by {
			return fmt.Sprintf("precinct size 2^%dx2^%d against 2^%dx2^%d at resolution %d", ax, ay, bx, by, r)
		}
	}
	sa, sb := a.CodeBlockStyle, b.CodeBlockStyle
	if scope == scopeLayout {
		// Only these change how many codeword segments a packet header lists.
		const segmenting = codestream.CodeBlockBypass | codestream.CodeBlockTermination |
			codestream.CodeBlockHT | codeBlockHTMixed
		sa, sb = sa&segmenting, sb&segmenting
	}
	if sa != sb {
		return fmt.Sprintf("code-block style 0x%02X against 0x%02X", a.CodeBlockStyle, b.CodeBlockStyle)
	}
	if scope == scopeSamples && a.WaveletTransform != b.WaveletTransform {
		return fmt.Sprintf("wavelet transform %d against %d", a.WaveletTransform, b.WaveletTransform)
	}
	return ""
}

// quantizationDifference describes the first way two components' quantization
// differs over the subbands numDecomp decomposition levels produce, or returns
// "". Step sizes past the last subband are not compared: QCD and QCC may carry
// more than the component uses.
func quantizationDifference(a, b codestream.QuantizationDefault, numDecomp int) string {
	if a.Style() != b.Style() {
		return fmt.Sprintf("quantization style %d against %d", a.Style(), b.Style())
	}
	if a.GuardBits() != b.GuardBits() {
		return fmt.Sprintf("%d guard bits against %d", a.GuardBits(), b.GuardBits())
	}
	n := 1 + 3*numDecomp
	if a.Style() == codestream.QuantizationScalarDerived {
		n = 1
	}
	if len(a.StepSizes) < n || len(b.StepSizes) < n {
		if len(a.StepSizes) != len(b.StepSizes) {
			return fmt.Sprintf("%d step sizes against %d", len(a.StepSizes), len(b.StepSizes))
		}
		n = len(a.StepSizes)
	}
	for i := 0; i < n; i++ {
		if a.StepSizes[i] != b.StepSizes[i] {
			return fmt.Sprintf("step size %d: exponent %d mantissa %d against exponent %d mantissa %d", i,
				a.StepSizes[i].Exponent, a.StepSizes[i].Mantissa, b.StepSizes[i].Exponent, b.StepSizes[i].Mantissa)
		}
	}
	return ""
}

// foldComponents returns h with its COC and QCC marker segments folded into
// the COD and QCD, which is possible exactly when every component ends up with
// the same parameters: a COC or QCC that repeats the default, one on the only
// component of an image, or one on every component saying the same thing. In
// each case A.6.2 and A.6.5 say which value is in force, and a decoder that
// reads the defaults alone reads something else.
//
// Components that differ are refused. Decoding them needs a separate
// resolution count, code-block grid, precinct partition, wavelet and step-size
// table for each component, all the way down the tile decoder, and this
// decoder carries one of each.
func foldComponents(h *codestream.Header, scope featureScope) (*codestream.Header, error) {
	if len(h.ComponentCodingStyles) == 0 && len(h.ComponentQuantization) == 0 {
		return h, nil
	}
	cs0 := h.CodingStyleFor(0)
	q0 := h.QuantizationFor(0)
	for c := 1; c < int(h.NumComponents); c++ {
		if d := codingDifference(h.CodingStyleFor(c), cs0, scope); d != "" {
			return nil, unsupportedf("a coding style that differs between components "+
				"(COC: component %d has %s on component 0)", c, d)
		}
		if scope == scopeLayout {
			continue
		}
		if d := quantizationDifference(h.QuantizationFor(c), q0, int(cs0.NumDecompositions)); d != "" {
			return nil, unsupportedf("quantization that differs between components "+
				"(QCC: component %d has %s on component 0)", c, d)
		}
	}
	out := *h
	out.CodingStyle = cs0
	out.Quantization = q0
	out.ComponentCodingStyles = map[uint16]codestream.CodingStyleComponent{}
	out.ComponentQuantization = map[uint16]codestream.QuantizationComponent{}
	return &out, nil
}

// checkFeatures refuses what a header, with its per-component marker segments
// already folded away, asks for and this decoder does not do.
func checkFeatures(h *codestream.Header, scope featureScope) error {
	// PPM takes every packet header out of the tile data and lists them in the
	// main header instead (A.7.4). The packet reader finds each header in
	// front of its body, so with PPM it would read code-block bytes as headers.
	if h.HasPackedPacketHeaders {
		return unsupportedf("PPM (packet headers packed into the main header)")
	}
	if err := checkCodeBlockStyle(h.CodingStyle.CodeBlockStyle); err != nil {
		return err
	}
	if scope == scopeLayout {
		return nil
	}

	// Scalar derived quantization signals one step size, for the LL band, and
	// derives the rest from it: the exponent of a band n_b levels down is
	// epsilon_0 - N_L + n_b (E.1.1.1, Equation E-5). The dequantizer derives
	// nothing, and has the one entry there is. With no decomposition levels
	// there is only the LL band, and nothing to derive.
	if h.Quantization.Style() == codestream.QuantizationScalarDerived && h.CodingStyle.NumDecompositions > 0 {
		return unsupportedf("scalar derived quantization (Sqcd or Sqcc style 1)")
	}

	return checkNLT(h)
}

// checkNLT refuses a non-linearity this decoder does not apply.
//
// An NLT marker segment (ISO/IEC 15444-2 A.3.10) names its non-linearity in
// Tnlt. This decoder applies one, type 3, which turns the sign-magnitude words
// a float codestream carries back into the bit patterns of the floats. Until
// this check it applied type 3 to a component with an NLT segment of any
// type, because nothing read Tnlt. Measured on a float file OpenJPH wrote,
// with that one byte changed: for type 0, which says the component has no
// non-linearity, every sample differed from OpenJPH's decode of the same
// file, and for types 1, 2 and the reserved values, which OpenJPH refuses,
// the file decoded as if nothing had changed. None of them returned an error.
//
// Type 3 is the same transform at any width, and the width it runs at here is
// the one BDnlt declares. OpenJPH requires BDnlt to equal the component's
// Ssiz and refuses the file otherwise. This decoder ran the transform at
// BDnlt's width over samples of Ssiz's, and each entry point did something
// different with the result, so that is refused too.
func checkNLT(h *codestream.Header) error {
	for _, n := range h.NLTMarkers {
		switch n.TransformType {
		case codestream.NLTTypeBinaryComplement:
		case codestream.NLTTypeNone:
			return unsupportedf("NLT type 0, which exempts a component from a non-linearity (only type 3, the sign-magnitude transform, is decoded)")
		case codestream.NLTTypeGamma:
			return unsupportedf("NLT type 1, a gamma-style non-linearity (only type 3, the sign-magnitude transform, is decoded)")
		case codestream.NLTTypeLUT:
			return unsupportedf("NLT type 2, a lookup-table non-linearity (only type 3, the sign-magnitude transform, is decoded)")
		default:
			return unsupportedf("NLT type %d, a reserved value (only type 3, the sign-magnitude transform, is decoded)", n.TransformType)
		}
		for c, info := range h.ComponentInfo {
			if !n.Covers(c) || n.BitDepth == info.BitDepth {
				continue
			}
			return unsupportedf("NLT type 3 over a depth or sign other than the component's (component %d: BDnlt 0x%02x, Ssiz 0x%02x)",
				c, n.BitDepth, info.BitDepth)
		}
	}
	return nil
}

// imageHeader returns the header a decode of the whole image works from — the
// main header with its COC and QCC folded in — after refusing anything in it
// that this decoder does not implement.
func imageHeader(main *codestream.Header, scope featureScope) (*codestream.Header, error) {
	if err := checkExtensions(main); err != nil {
		return nil, err
	}
	h, err := foldComponents(main, scope)
	if err != nil {
		return nil, err
	}
	if err := checkFeatures(h, scope); err != nil {
		return nil, err
	}
	return h, nil
}

// errTileHeaderBudget is the refusal of a codestream whose tile-part headers
// would cost a reader more to apply than it allows; see tileHeaderRefusal.
var errTileHeaderBudget = errors.New("jpeg2000: tile-part headers past what a reader applies")

// tileHeaderRefusal refuses the folds-th application of a tile-part header
// that changes how its tile is decoded, in a codestream of comps components
// that holds held bytes.
//
// Applying one costs a pass over every component, and what it makes, the
// tile's own header, is kept for the read: tileHeader and ForTile, a region
// of interest for each component among it. A tile-part header is a score of
// bytes whatever the component count, so the count of them times the
// components is the cost, and neither alone. 16,384 tiles of 16,384
// components each with such a header, 557 KB, took a decode 4.1 s and 300
// MiB; the packet index applies them at every tile-part, and 1,020 tile-parts
// in 137 KB churned through 1.1 GiB.
//
// The budget is the one the tile set-up has, maxDecodedResolutions, and the
// same exemption: a codestream that holds a byte for each component of each
// such tile may be complete, since every component of a tile that has data
// has a packet, and is not refused.
func tileHeaderRefusal(folds, comps, held int) error {
	work := uint64(folds) * uint64(comps)
	if work <= maxDecodedResolutions || work <= uint64(max(held, 0)) {
		return nil
	}
	return fmt.Errorf("%w: %d of them, each over %d components, are more than the %d applied for a codestream "+
		"of %d bytes", errTileHeaderBudget, folds, comps, maxDecodedResolutions, held)
}

// tileHeader returns the header in force for one tile whose tile-part headers
// declared tph, or refuses what they ask for. main is the main header as
// parsed and image is what imageHeader made of it.
//
// A tile-part header may replace the quantization, the progression and the
// region of interest for its tile, and those are applied: each is used only
// while that tile's packets are read and its coefficients reconstructed. It
// may also replace the coding style, and that is refused unless it changes
// nothing. The inverse component transform and the inverse wavelet are chosen
// once for the image, from the main header, and the reduced-resolution and
// region decodes are sized against its resolution count.
func tileHeader(main, image *codestream.Header, tph *codestream.TilePartHeader, tile int, scope featureScope) (*codestream.Header, error) {
	if s := tph.UnsupportedExtension(); s != "" {
		return nil, unsupportedf("%s, in tile %d,", s, tile)
	}
	if tph.HasPackedPacketHeaders {
		return nil, unsupportedf("PPT (packet headers packed into a tile-part header, tile %d)", tile)
	}
	// The non-linearity is undone over the whole image, by the main header. An
	// NLT segment here was passed over, and a half file with its segments here
	// came back as the integers it is coded in, with no error (defect 164).
	// Where the packets are does not depend on it.
	if tph.HasNLT && scope == scopeSamples {
		return nil, unsupportedf("an NLT segment in a tile-part header (ISO/IEC 15444-2 A.3.10, tile %d)", tile)
	}
	// Whether the header is well formed comes before whether this decoder does
	// what it asks for, as it does for the main header.
	own := main.ForTile(tph)
	if err := own.Validate(); err != nil {
		return nil, tilePartHeaderError(tile, err)
	}

	// What the tile's own marker segments ask for is refused in the same
	// words as in the main header, with the tile added.
	inTile := func(err error) error {
		var refusal *unsupportedError
		if errors.As(err, &refusal) {
			return unsupportedf("%s, in tile %d,", refusal.feature, tile)
		}
		return fmt.Errorf("jpeg2000: tile %d: %w", tile, err)
	}
	h, err := foldComponents(own, scope)
	if err != nil {
		return nil, inTile(err)
	}
	if err := checkFeatures(h, scope); err != nil {
		return nil, inTile(err)
	}

	a, b := h.CodingStyle, image.CodingStyle
	d := codingDifference(a, b, scope)
	switch {
	case d != "":
	case a.ProgressionOrder != b.ProgressionOrder:
		d = fmt.Sprintf("progression order %d against %d", a.ProgressionOrder, b.ProgressionOrder)
	case a.Layers() != b.Layers():
		d = fmt.Sprintf("%d layers against %d", a.Layers(), b.Layers())
	case a.CodingStyle&(codestream.CodingStyleSOP|codestream.CodingStyleEPH) !=
		b.CodingStyle&(codestream.CodingStyleSOP|codestream.CodingStyleEPH):
		d = fmt.Sprintf("coding style 0x%02X against 0x%02X", a.CodingStyle, b.CodingStyle)
	case scope == scopeSamples && image.NumComponents >= 3 && a.MultipleComponentXf != b.MultipleComponentXf:
		d = fmt.Sprintf("component transform %d against %d", a.MultipleComponentXf, b.MultipleComponentXf)
	}
	if d != "" {
		return nil, unsupportedf("a coding style that differs between tiles "+
			"(COD or COC in a tile-part header: tile %d has %s in the main header)", tile, d)
	}
	if scope == scopeSamples && h.WideSamples() != image.WideSamples() {
		return nil, unsupportedf("quantization in a tile-part header that changes the coefficient "+
			"word width (QCD or QCC, tile %d)", tile)
	}
	return h, nil
}

// checkROIBlock refuses a code-block of a component with a region of interest
// unless decoding it as if there were none gives exactly what the standard
// asks for.
//
// An RGN marker segment with a shift of s says the encoder scaled the
// coefficients of the region up by s bit-planes, so that every one of them
// lies above every coefficient of the background, and that a subband's
// coefficients may therefore occupy Mb + s bit-planes instead of Mb (H.1,
// E.1). A decoder has to decode that many, and then scale back down whatever
// came out at 2^s or above.
//
// This decoder does neither, and for one kind of code-block it does not
// matter. planes is Mb less the block's zero bit-planes, the count it would
// have with no RGN, and a block of that many planes has 3*planes - 2 coding
// passes. If no more than that are signalled, every bit the block carries
// lies in the planes above the shift: every coefficient that comes out is in
// the region, scaled up by exactly s, and decoding planes bit-planes yields it
// scaled back down. That is the whole of what opj_compress -ROI writes — it
// emits the marker and scales nothing — and it is why those files have always
// decoded correctly here. An HT block is the same case with one pass.
//
// A block that carries more than that holds bits below the shift, which is
// the background, or a region coded to more precision than the shift leaves
// room for. Reading those needs the scaling this decoder does not have.
func checkROIBlock(shift, component, planes, passes int, ht bool) error {
	limit := 3*planes - 2
	if ht {
		limit = 1
	}
	if planes >= 1 && passes <= limit {
		return nil
	}
	return unsupportedf("a region of interest coded below its shift "+
		"(RGN with a max-shift of %d on component %d, and a code-block carrying bit-planes below it)",
		shift, component)
}

// checkHTPlacement refuses an HT code-block whose cleanup pass the packet
// header places below the lowest bit-plane.
//
// planes is what the packet header leaves the block: the band's M_b less the
// count the header gives in the field that, for a Part 1 block, counts its
// missing most significant bit-planes. For an HT block that field places the
// cleanup pass. One plane is a block coded to its last bit: every block
// OpenJPH writes has one, and so has every block this library writes.
//
// More than one is a block whose low bit-planes were not coded, as an encoder
// working to a rate may leave it. It is decoded: what its cleanup pass holds
// is put in its place above the planes left out
// (entropy.HTDecoder.DecodePlaced, which quotes where ISO/IEC 15444-15 puts
// it). It was not always. The block decoder was once handed the count and did
// not read it, so such a block came back as if coded to its last bit, with no
// error; and then, until the placement was written, the block was refused.
//
// Fewer than one is a header that counts as many missing bit-planes as the
// band has, or more, for a block that has data. The cleanup pass of an HT
// block always carries a bit-plane: with S_blk skipped, which is that count
// for a block's first HT set (ISO/IEC 15444-15 B.3), it yields
// N_b = S_blk + 1 magnitude bits (7.6), the last of them the lowest bit of
// what it coded, and Part 1 gives the i-th of them the weight 2^(M_b - i)
// (Equation E-1). With as many skipped as the band has, N_b is M_b + 1: one
// more than the bit-planes a subband has at most (ISO/IEC 15444-1 B.10.5),
// and the last bit weighs a half. Neither text has a rule for that; Part 1's
// reversible reconstruction knows N_b = M_b and N_b < M_b (E.1.2.2) and no
// third case. The two decoders disagree: OpenJPEG 2.5.4 stops ("Malformed HT
// codeblock ... There are 9 zero bitplanes in 8 bitplanes"), and OpenJPH
// 0.33.0 decodes the block at half its scale, each magnitude halved toward
// zero. With one more skipped both stop. This decoder skipped the block, at
// any count, and returned an image with those coefficients zero and no
// error: 1,901 of the 1,920 samples of a 48x40 image other than OpenJPH's,
// where every exponent of OpenJPH's file was lowered by one. With no meaning
// both references give it, such a block is refused. The one band OpenJPH writes
// this way has a bit-plane by codestream.Header.BandMb, and does not come here
// with none.
//
// A Part 1 block in the same position is not refused, and the callers skip
// it. Its missing bit-planes "are all taken to be zero" (B.10.5), that is
// every bit-plane the band has, and its coding passes have none left to
// belong to. OpenJPEG returns it as zeros and says nothing, at that count and
// past it, and so does this decoder.
func checkHTPlacement(planes int) error {
	if planes < 1 {
		return unsupportedf("an HT code-block whose cleanup pass is placed below the lowest bit-plane (by %d)", 1-planes)
	}
	return nil
}

// checkMQPlanes refuses a Part 1 code-block of more bit-planes than its
// coefficients have.
//
// planes is what the packet header leaves the block: M_b, which can reach 37
// (ISO/IEC 15444-1 Equation E-2), less its missing bit-planes. The Part 1
// block decoder has int32 coefficients, which hold 31. A block of more was
// decoded as if it had 31, or with its top planes shifted out of the word, and
// an image came back with no error: 234 of 1,024 samples wrong at 33 bits.
// OpenJPEG stops at such a block too. What M_b itself is does not matter: a
// 31-bit file has bands of 32 planes and more, and blocks that fit.
func checkMQPlanes(planes int) error {
	if planes > codestream.MaxBitPlanes {
		return unsupportedf("a code-block of %d magnitude bit-planes (the Part 1 block decoder holds %d)",
			planes, codestream.MaxBitPlanes)
	}
	return nil
}

// checkHTPlanes is checkMQPlanes for an HT code-block. need is what the largest
// coefficient takes: the bits its cleanup pass holds, and the bit-planes the
// packet header leaves below them. Only the block says how many the pass holds,
// so M_b alone refuses nothing: a file with an M_b of 37 whose coefficients
// fit is decoded.
//
// Such a coefficient was held at 2^31 - 1, and an image came back with no
// error: 552 of 4,096 samples wrong in a file with M_b 33 that OpenJPH reads
// right, and OpenJPEG refuses (defect 153). A tolerant decode leaves the block
// at zero and lists this error: a changed byte in the block's data can ask for
// as many bit-planes as a file that means it, and the rest of the image is
// there. The progressive decoder has no report to list it in, and refuses.
func checkHTPlanes(need int, wide bool) error {
	if holds := codestream.BitPlaneLimit(wide); need > holds {
		return unsupportedf("an HT code-block whose coefficients need %d magnitude bit-planes (they have %d here)", need, holds)
	}
	return nil
}

// checkHTBlock refuses an HT code-block that decoded to nothing because its bytes
// are not those of one, and one checkHTPlanes refuses. Both came back as part of
// an image with no error. A tolerant decode leaves either at zero and lists it.
//
// damage is the block decoder's reason. The error wraps ErrTruncated, as that of
// every other kind of damaged bytes does: they are not what the encoder wrote,
// and nothing this library could implement would decode them (defect 161).
func checkHTBlock(damage error, need int, wide bool) error {
	if damage != nil {
		return fmt.Errorf("jpeg2000: an HT code-block is damaged: %v: %w", damage, ErrTruncated)
	}
	return checkHTPlanes(need, wide)
}

// maxSampleBits is the most bits an unsigned integer sample can have in the
// int32 planes Decode builds its image from. A deeper one used to come back as
// its highest 31 bits, or held at the end of the range.
const maxSampleBits = 31

// maxFloat32Integer is the most bits an integer sample can have and come
// through float32 exactly: its significand holds 24.
const maxFloat32Integer = 24

// checkFloat32Depth refuses integer samples that float32 does not hold
// exactly, which is any deeper than 24 bits. DecodeFloat and the progressive
// decoder return them so, and a 31-bit file from OpenJPH came back with 2,590
// of its 2,623 samples rounded, by up to 64, with no error. A component with
// an NLT point transform is passed over when nltExact is set: its samples are
// the bit patterns of floating-point values, which DecodeFloat returns as
// they are.
func checkFloat32Depth(h *codestream.Header, nltExact bool) error {
	for c, ci := range h.ComponentInfo {
		p := ci.Precision()
		if p <= maxFloat32Integer || (nltExact && h.HasNLT(c)) {
			continue
		}
		return unsupportedf("returning integer samples deeper than %d bits as float32 "+
			"(component %d has %d bits; float32 holds integers of up to %d bits exactly)",
			maxFloat32Integer, c, p, maxFloat32Integer)
	}
	return nil
}

// checkImageComponents refuses a component layout that Decode and DecodeConfig
// cannot return as an image.Image.
//
// The image types of the standard library hold every channel at one depth, and
// createImage scales every component by the precision of the first. Components
// of different precisions therefore come back clamped or scaled against the
// wrong range. DecodeFloat returns each component's samples as they are.
//
// Their types are unsigned as well, and a signed component has no place in
// them that keeps its negative samples. They used to be clamped to zero:
// 2,621 of the 2,623 samples of a signed 12-bit file from OpenJPEG differed
// from its own decode. A signed component is refused whatever the tolerance,
// which is about files cut short, and the error names the decodes that return
// its samples whole.
func checkImageComponents(h *codestream.Header) error {
	for c, ci := range h.ComponentInfo {
		if ci.IsSigned() {
			return unsupportedf("returning signed samples as an image.Image (component %d is signed; "+
				"DecodeInt16 returns signed samples of up to 16 bits as they are, "+
				"and DecodeFloat those of up to 24 bits)", c)
		}
	}
	p0 := h.ComponentInfo[0].Precision()
	for c, ci := range h.ComponentInfo {
		if p := ci.Precision(); p > maxSampleBits {
			return unsupportedf("decoding integer samples deeper than %d bits (component %d has %d bits)",
				maxSampleBits, c, p)
		}
		if ci.Precision() != p0 {
			return unsupportedf("returning components of different precisions as an image.Image "+
				"(component %d has %d bits, component 0 has %d; DecodeFloat returns each as it is)",
				c, ci.Precision(), p0)
		}
	}
	return nil
}
