// Color space conversion functions for JPEG 2000
//
// This file implements color space conversions from the 21 enumerated
// colorspaces of ISO/IEC 15444-1 Table I.10 and ISO/IEC 15444-2 Table M.25 to
// sRGB for display. The conversions are applied automatically during decoding
// when a JP2 file specifies a non-sRGB colorspace in its Color Specification
// Box (colr).
//
// # Supported Colorspaces
//
// The conversions to sRGB, by the colr box's EnumCS:
//
//   - YCbCr(2) (3), full range, and the video-range YCbCr(3) (4),
//     YPbPr(1125/60) (22) and YPbPr(1250/50) (23), by ITU-R BT.601-5 and
//     BT.709-3; sYCC (18) by IEC 61966-2-1 Amendment 1; e-sYCC (24) by PIMA
//     7667:2001 Annex B
//   - CMY (11), as 2^n - 1 less each ink
//   - e-sRGB (20) by PIMA 7667:2001
//   - bi-level (0), whose 0 is white, inverted to the gray image's 1 for white
//
// The YCbCr of a JPH or JPX file whose color is given by the code points of
// ITU-T H.273 (METH 5) is converted to the R'G'B' it was made from, in the
// primaries and transfer characteristics the box names (convertCodePoints).
//
// CMYK (12) is not converted: Decode returns it as an image.CMYK
// (jp2_channels.go). Nor is sYCC in three components of 8 bits, which Decode
// returns as an image.YCbCr of its samples (plansYCC), unless
// Config.MatchOpenJPEG asks for the RGB. YCCK (13), which ISO/IEC 15444-2
// Table M.25 defines by the transformation of YCbCr(2), is refused there.
// YCbCr(1) (1), PhotoYCC (9), CIELab (14), CIEJab (19), ROMM-RGB (21) and
// scRGB in color and in gray (25, 26) are refused by colorSpaceRefusal, which
// says why.
//
// # Color Conversion Pipeline
//
// For images with non-sRGB colorspaces, the decoder applies:
//
//  1. Inverse wavelet transform (DWT)
//  2. Inverse multi-component transform (MCT) if used during encoding
//  3. DC level shift
//  4. Colorspace conversion to sRGB (this file)
//  5. Output image creation
//
// # Precision Handling
//
// All conversion functions work with arbitrary bit precision (1-16 bits).
// The precision parameter indicates the number of bits per component, and
// values are scaled appropriately. For example, at 8-bit precision, the
// maximum value is 255; at 12-bit, it's 4095.
//
// # References
//
//   - ISO/IEC 15444-1 Table I.10 and ISO/IEC 15444-2 Table M.25 - Enumerated colorspaces
//   - IEC 61966-2-1 Amendment 1 Annex F - sYCC
//   - PIMA 7667:2001 - e-sRGB, and e-sYCC in its Annex B
//   - ITU-T H.273 (07/2024) 8.3 - Matrix coefficients
//   - ITU-R BT.601-5 - Studio encoding for standard definition
//   - ITU-R BT.709-3 - Studio encoding for high definition
//   - IEC 61966-2-1 - sRGB color space
//   - ISO 22028-2 - ROMM RGB color space (ProPhoto)

package jpeg2000

import (
	"fmt"
	"math"

	"github.com/mrjoshuak/go-jpeg2000/internal/box"
)

// colorConversion defines a function that converts component data in-place from
// a source color space to sRGB.
type colorConversion func(componentData [][]int32, precision int)

// getColorConversion returns the conversion to sRGB for a colorspace, or nil
// where there is none to apply: sRGB, gray, bi-level, unknown, unspecified,
// and the colorspaces colorSpaceRefusal refuses. Bi-level with EnumCS 0 is
// told apart from EnumCS 15 by the decoder, which reads the number.
func getColorConversion(cs ColorSpace) colorConversion {
	switch cs {
	case ColorSpaceSYCC:
		return convertSYCCToRGB
	case ColorSpaceYCbCr2:
		return convertYCbCr601ToRGB // BT.601-5, full range
	case ColorSpaceYCbCr3:
		return convertBT601VideoToRGB
	case ColorSpaceCMY:
		return convertCMYToRGB
	case ColorSpaceESRGB:
		return convertESRGBToRGB
	case ColorSpaceYPbPr60:
		return convertBT709VideoToRGB
	case ColorSpaceYPbPr50:
		return convertBT601VideoToRGB // 1250/50 has BT.601's luma (BT.709-3 Part I item 4.2)
	case ColorSpaceEYCC:
		return convertEYCCToRGB
	default:
		return nil
	}
}

// enumCS returns the enumerated colorspace of the file's colr box, and false
// where it names none: a raw codestream, or a colr box with an ICC profile,
// whose EnumCS field is absent and parses as 0.
func (d *decoder) enumCS() (uint32, bool) {
	if d.jp2Header == nil || d.jp2Header.ColorSpec == nil || d.jp2Header.ColorSpec.Method != 1 {
		return 0, false
	}
	return d.jp2Header.ColorSpec.EnumeratedColorspace, true
}

// checkConversion refuses, before the decode, a plan whose file names a
// colorspace Decode cannot convert at its shape (colorSpaceRefusal), unless
// Config.MatchOpenJPEG asks for what OpenJPEG returns for it. The channels
// are at the plan's depth, which a palette gives and not the component of its
// indices.
func (d *decoder) checkConversion(p *channelPlan, matchOpenJPEG bool) error {
	if matchOpenJPEG {
		if err := d.checkOpenJPEGsInt(p); err != nil {
			return err
		}
	}
	cs, ok := d.enumCS()
	if !ok || (matchOpenJPEG && openjpegStores(cs)) {
		return nil
	}
	what, why := colorSpaceRefusal(cs, len(p.sources), p.precision)
	if what == "" {
		return nil
	}
	return conversionRefusal(cs, what, why, d.readAs(p, true) != d.getColorSpace())
}

// openjpegIntBits is the deepest sample that sycc_to_rgb and
// color_esycc_to_rgb of OpenJPEG 2.5.4 (src/bin/common/color.c) convert
// within the int they compute in, which has 32 bits. Each adds to a luma of
// n bits, under 2^n, the products of color differences that it takes
// 2^(n-1) from and makes floats, of no more than 2^(n-1) either way: the
// largest sum is the blue's, with 1.772 of one in the first and 1.77204 in
// the second, under 2^n + 1.773 * 2^(n-1), which is 1.8865 * 2^n. That is
// inside an int at 30 bits, 2^31 being 2 * 2^30, and past its end at 31,
// where the first adds two ints to more than an int holds and the second
// converts to an int a float it cannot hold. C defines neither, so there is
// no arithmetic of OpenJPEG's to match, and processors differ: of such a
// float arm64 makes the largest int and amd64 the smallest.
// TestOpenJPEGsConversionsAreItsSourceAsWrittenToTheDepthItsIntHolds works
// the depth out from the sums.
const openjpegIntBits = 30

// openjpegsOwn returns which of its own two conversions opj_decompress
// applies to a plan's channels, and so Config.MatchOpenJPEG does: its
// sycc_to_rgb where it converts them as sYCC, by their label or their shape
// (openjpegSYCC), its color_esycc_to_rgb for e-sYCC, and "" for neither.
func (d *decoder) openjpegsOwn(p *channelPlan) string {
	switch d.openjpegSYCC(p) {
	case openjpegConverts:
		return "sycc_to_rgb"
	case openjpegKeeps:
		return ""
	}
	if cs, ok := d.enumCS(); ok && cs == box.CSeSYCC {
		return "color_esycc_to_rgb"
	}
	return ""
}

// checkOpenJPEGsInt refuses, with Config.MatchOpenJPEG, channels deeper
// than openjpegIntBits that the option would convert with one of OpenJPEG's
// own two conversions. It is asked with the plan, before the decode.
func (d *decoder) checkOpenJPEGsInt(p *channelPlan) error {
	name := d.openjpegsOwn(p)
	if name == "" || len(p.sources) < 3 || p.precision <= openjpegIntBits {
		return nil
	}
	return unsupportedf("Config.MatchOpenJPEG of channels of %d bits that opj_decompress converts with its %s "+
		"(OpenJPEG 2.5.4 computes that in an int of 32 bits, which holds its sums to %d bits and not at %d, where C "+
		"defines no result and processors give different ones, so it has no picture to match; without "+
		"Config.MatchOpenJPEG the decode is returned or refused as the file's colorspace has it)",
		p.precision, name, openjpegIntBits, p.precision)
}

// colorConversion is the conversion Decode applies to a plan's channels for
// the colorspace they are in (readAs). With Config.MatchOpenJPEG it is
// OpenJPEG's: its sycc_to_rgb where opj_decompress converts the channels
// with it, by their label or their shape (openjpegSYCC); none where it takes
// them for sYCC and cannot convert them, or returns the samples of the
// file's colorspace as stored; and its color_esycc_to_rgb for e-sYCC.
// Otherwise it is the standard's. Channels of a file that gives no number
// have none of those by label, and are converted only where they are read as
// sYCC.
func (d *decoder) colorConversion(p *channelPlan, matchOpenJPEG bool) colorConversion {
	if cp := d.codePoints(); cp != nil {
		return codePointsConversion(cp)
	}
	if matchOpenJPEG {
		switch d.openjpegsOwn(p) {
		case "sycc_to_rgb":
			return convertSYCCAsOpenJPEG
		case "color_esycc_to_rgb":
			return convertEYCCAsOpenJPEG
		}
		if d.openjpegSYCC(p) == openjpegKeeps {
			return nil
		}
	}
	cs, ok := d.enumCS()
	switch {
	case !ok:
		// No number to go by: only what the channels are read as.
	case matchOpenJPEG && openjpegStores(cs):
		return nil
	case cs == box.CSBilevel1:
		return convertBilevel0
	}
	return getColorConversion(p.colorSpace)
}

// codePoints returns the H.273 code points that give the file's color, METH
// 5 of a JPH or JPX file, and nil where something else gives it. With
// Config.MatchOpenJPEG no such box is read.
func (d *decoder) codePoints() *box.CodePoints {
	if d.jp2Header == nil || d.jp2Header.ColorSpec == nil {
		return nil
	}
	return d.jp2Header.ColorSpec.CodePoints
}

// lumaCoefficients returns KR and KB of the YCbCr that a MatrixCoefficients
// value of ITU-T H.273 Table 4 names, for the values Decode converts: 1,
// BT.709; 4, the FCC's of 47 CFR 73.682; 5 and 6, BT.601; 7, SMPTE ST 240; and
// 9, BT.2020 with non-constant luminance.
func lumaCoefficients(matrix uint16) (kr, kb float64, ok bool) {
	switch matrix {
	case 1:
		return 0.2126, 0.0722, true
	case 4:
		return 0.30, 0.11, true
	case 5, 6:
		return 0.299, 0.114, true
	case 7:
		return 0.212, 0.087, true
	case 9:
		return 0.2627, 0.0593, true
	}
	return 0, 0, false
}

// convertsCodePoints reports whether Decode converts an image of the given
// channels and depth whose color is given by H.273 code points: the rule
// ColorCodePoints documents.
func convertsCodePoints(cp *box.CodePoints, channels, precision int) bool {
	_, _, ok := lumaCoefficients(cp.Matrix)
	return ok && channels >= 3 && precision >= 8
}

// codePointsConversion returns the conversion to R'G'B' of a file whose color
// is given by H.273 code points, and nil where the samples are returned as
// stored: matrix 0, whose channels are R, G and B already, and every matrix
// lumaCoefficients does not have. The conversion leaves as stored what is not
// three colors of 8 bits or more: a matrix does not apply to one component,
// and H.273 8.3 defines narrow range from 8 bits. H.273 calls G, B and R of matrix 0 by the
// names Y, Cb and Cr (equations 48 to 50), but the channels of a file are in
// the order of ISO/IEC 15444-1 Table I.18: R, G and B.
func codePointsConversion(cp *box.CodePoints) colorConversion {
	kr, kb, ok := lumaCoefficients(cp.Matrix)
	if !ok {
		return nil
	}
	return func(componentData [][]int32, precision int) {
		if !convertsCodePoints(cp, len(componentData), precision) {
			return
		}
		convertCodePoints(componentData, precision, kr, kb, cp.FullRange)
	}
}

// convertCodePoints inverts the YCbCr of ITU-T H.273 equations 45 to 47 with
// the given KR and KB, and returns R'G'B' at the full range of the precision,
// clipped to it. In full range Y is (2^n - 1) E'Y and C is (2^n - 1) E'C +
// 2^(n-1) (equations 36 to 38). In narrow range they are 2^(n-8) (219 E'Y +
// 16) and 2^(n-8) (224 E'C + 128) (equations 30 to 32).
//
// The products are converted to float64 so that no compiler fuses them; see
// convertYCCMatrix.
func convertCodePoints(componentData [][]int32, precision int, kr, kb float64, fullRange bool) {
	maxVal := math.Ldexp(1, precision) - 1
	yZero, yRange, cZero, cRange := 0.0, maxVal, math.Ldexp(1, precision-1), maxVal
	if !fullRange {
		yZero, yRange = math.Ldexp(16, precision-8), math.Ldexp(219, precision-8)
		cRange = math.Ldexp(224, precision-8)
	}
	crToR, cbToB, kg := 2*(1-kr), 2*(1-kb), 1-kr-kb
	for i := range componentData[0] {
		y := (float64(componentData[0][i]) - yZero) * maxVal / yRange
		cb := (float64(componentData[1][i]) - cZero) * maxVal / cRange
		cr := (float64(componentData[2][i]) - cZero) * maxVal / cRange
		r := y + float64(crToR*cr)
		b := y + float64(cbToB*cb)
		g := (y - float64(kr*r) - float64(kb*b)) / kg
		componentData[0][i] = clampToInt32(r, 0, maxVal)
		componentData[1][i] = clampToInt32(g, 0, maxVal)
		componentData[2][i] = clampToInt32(b, 0, maxVal)
	}
}

// openjpegStores reports whether opj_decompress 2.5.4 returns the stored
// samples of a file with this enumerated colorspace where this package
// converts it or refuses to: the cases of Config.MatchOpenJPEG that return
// stored samples, of channels the option does not read as sYCC by their shape
// (readAs). CIELab is not among them: OpenJPEG as it is usually built,
// and as the pinned oracle is, converts it through lcms2, which this package
// does not reproduce, so it is refused with the option as without it.
func openjpegStores(enumcs uint32) bool {
	switch enumcs {
	case box.CSBilevel1, box.CSYCbCr1, box.CSYCbCr2, box.CSYCbCr3, box.CSPhotoYCC, box.CSCMY,
		box.CSCIEJab, box.CSeSRGB, box.CSROMMRGB, box.CSYPbPr1125, box.CSYPbPr1250, box.CSscRGB, box.CSscRGBGray:
		return true
	}
	return false
}

// convertEYCCAsOpenJPEG converts e-sYCC as OpenJPEG 2.5.4's
// color_esycc_to_rgb does (src/bin/common/color.c, adopted from Ghostscript):
// with its coefficients for the inverse of sYCC's matrix, which give half the
// chroma PIMA 7667 Annex B defines, and with its arithmetic, so that the
// samples are its own and not near them. Each coefficient is a double cut to
// a float32, each sample a float32, each product and each sum a float32 in
// the order the C has them, a half added last, and the result cut toward
// zero and clipped to the range.
//
// Each operation is rounded by itself: the conversions to float32 are what
// keep a compiler from fusing a product into the sum after it, as arm64's
// does (convertYCCMatrix). That is what the C says. A build of OpenJPEG
// whose compiler fuses, as clang's and gcc's for arm64 do unless told not
// to, or adds the terms in another order, as gcc's does to the red under the
// -ffast-math of OpenJPEG's Release configuration, has other samples where a
// sum is near a whole number, by one count: the sums are a small part of a
// count apart before each is cut.
func convertEYCCAsOpenJPEG(componentData [][]int32, precision int) {
	if len(componentData) < 3 {
		return
	}
	var c [8]float32
	for i, v := range openjpegESYCC {
		c[i] = float32(v)
	}
	maxVal, flip := int32(1)<<precision-1, int32(1)<<(precision-1)
	for i := range componentData[0] {
		y := float32(componentData[0][i])
		cb := float32(componentData[1][i] - flip)
		cr := float32(componentData[2][i] - flip)
		r := float32(float32(y-float32(c[0]*cb))+float32(c[1]*cr)) + 0.5
		g := float32(float32(float32(c[2]*y)-float32(c[3]*cb))-float32(c[4]*cr)) + 0.5
		b := float32(float32(float32(c[5]*y)+float32(c[6]*cb))-float32(c[7]*cr)) + 0.5
		componentData[0][i] = min(max(int32(float32(r)), 0), maxVal)
		componentData[1][i] = min(max(int32(float32(g)), 0), maxVal)
		componentData[2][i] = min(max(int32(float32(b)), 0), maxVal)
	}
}

// openjpegESYCC is the coefficients of OpenJPEG 2.5.4's color_esycc_to_rgb in
// the order it uses them: two for R, three for G and three for B. They are
// variables so that each is a double first, as the C's are, and a float32
// from that.
var openjpegESYCC = [8]float64{0.0000368, 1.40199, 1.0003, 0.344125, 0.7141128, 0.999823, 1.77204, 0.000008}

// convertSYCCAsOpenJPEG converts sYCC as OpenJPEG 2.5.4's sycc_to_rgb does
// (src/bin/common/color.c), so that the samples are its own and not near
// them: with its four coefficients, 1.402, 0.344, 0.714 and 1.772, at every
// depth, where IEC 61966-2-1 has six decimal places above 8 bits
// (convertSYCCToRGB); each color difference less 2^(precision-1) and through
// a float32; each product a double, and the two of the green added; the
// result cut toward zero, where the standard's is rounded, and added to the
// luma or taken from it; and that clipped to the range.
//
// The two products of the green are each rounded before they are added, for
// the reason and with the consequence convertEYCCAsOpenJPEG gives: of the
// 65,536 pairs of color differences at 8 bits, an opj_decompress built for
// arm64 by clang or by gcc, which fuse the first product, has 14 greens one
// count from these.
func convertSYCCAsOpenJPEG(componentData [][]int32, precision int) {
	if len(componentData) < 3 {
		return
	}
	upb, offset := int32(1)<<precision-1, int32(1)<<(precision-1)
	for i := range componentData[0] {
		y := componentData[0][i]
		cb := float64(float32(componentData[1][i] - offset))
		cr := float64(float32(componentData[2][i] - offset))
		componentData[0][i] = min(max(y+int32(1.402*cr), 0), upb)
		componentData[1][i] = min(max(y-int32(float64(0.344*cb)+float64(0.714*cr)), 0), upb)
		componentData[2][i] = min(max(y+int32(1.772*cb), 0), upb)
	}
}

// convertSYCCToRGB converts sYCC to sRGB as IEC 61966-2-1 Amendment 1 Annex F
// (normative) defines it, which ISO/IEC 15444-1 Table I.10 names for EnumCS
// 18. Its luma and chroma are those of ITU-R BT.601 (Equation F.12), and the
// inverse is Equation F.3 at 8 bits a channel. Above 8 bits the annex
// recommends the inverse of F.12 to six decimal places, which is used there. Y is scaled by 2^N - 1 and Cb and Cr are offset by 2^(N-1)
// (Equations F.1, F.2 and F.2'), so the scaling cancels and the matrix applies
// to the samples once the offset is taken off. A result outside the range is
// clipped to it, which is what OpenJPEG's color_sycc_to_rgb does.
//
// It used BT.709's coefficients until defect 17: 6,922 of 10,492 samples
// differed from OpenJPEG's conversion, by up to 51.
func convertSYCCToRGB(componentData [][]int32, precision int) {
	if len(componentData) < 3 {
		return
	}
	m := syccInverse8
	if precision > 8 {
		m = syccInverseN
	}
	convertYCCMatrix(componentData, precision, m)
}

// syccInverse8 is Equation F.3 of IEC 61966-2-1 Amendment 1, by row: R, G
// and B from Y, Cb and Cr.
var syccInverse8 = [3][3]float64{
	{1, 0, 1.4020},
	{1, -0.3441, -0.7141},
	{1, 1.7720, 0},
}

// syccInverseN is the inverse of Equation F.12 to six decimal places, which
// the annex recommends above 8 bits. Its example of that matrix, Equation
// F.3', prints the two smallest coefficients, 0.000037 and 0.000135, without
// the minus sign the inverse of F.12 gives them; with the signs as printed a
// 16-bit color came back up to 8.4 counts from the one F.12 encoded, over the
// 729 colors of TestSYCCIsConvertedAsIECAmendment1Defines.
var syccInverseN = [3][3]float64{
	{1, -0.000037, 1.401988},
	{1, -0.344113, -0.714104},
	{1, 1.771978, -0.000135},
}

// convertYCCMatrix applies a luma-chroma inverse matrix to samples of the
// given precision, Cb and Cr offset by 2^(precision-1), and clips the result
// to the range.
//
// The products are converted to float64 here, in convertYCbCr601ToRGB and in
// convertVideoYCC so that each is rounded before it is added, on every
// platform: without it the compiler may fuse the two, and arm64's does.
func convertYCCMatrix(componentData [][]int32, precision int, m [3][3]float64) {
	maxVal := float64(int32(1)<<precision - 1)
	halfVal := float64(int32(1) << (precision - 1))

	for i := range componentData[0] {
		y := float64(componentData[0][i])
		cb := float64(componentData[1][i]) - halfVal
		cr := float64(componentData[2][i]) - halfVal

		for c := 0; c < 3; c++ {
			v := float64(m[c][0]*y) + float64(m[c][1]*cb) + float64(m[c][2]*cr)
			componentData[c][i] = clampToInt32(v, 0, maxVal)
		}
	}
}

// convertYCbCr601ToRGB converts YCbCr of ITU-R BT.601-5's matrix to sRGB.
// Used for YCbCr(2), whose samples are full range.
func convertYCbCr601ToRGB(componentData [][]int32, precision int) {
	if len(componentData) < 3 {
		return
	}

	maxVal := float64(int32(1)<<precision - 1)
	halfVal := float64(int32(1) << (precision - 1))

	for i := range componentData[0] {
		y := float64(componentData[0][i])
		cb := float64(componentData[1][i]) - halfVal
		cr := float64(componentData[2][i]) - halfVal

		// The inverse of ITU-R BT.601-5's matrix (3.5.1, 3.5.2), at the full
		// range ISO/IEC 15444-2 Table M.25 gives YCbCr(2).
		r := y + float64(1.402*cr)
		g := y - float64(0.344136*cb) - float64(0.714136*cr)
		b := y + float64(1.772*cb)

		componentData[0][i] = clampToInt32(r, 0, maxVal)
		componentData[1][i] = clampToInt32(g, 0, maxVal)
		componentData[2][i] = clampToInt32(b, 0, maxVal)
	}
}

// convertCMYToRGB converts CMY to sRGB.
// Simple subtractive color model: R = 1-C, G = 1-M, B = 1-Y
func convertCMYToRGB(componentData [][]int32, precision int) {
	if len(componentData) < 3 {
		return
	}

	maxVal := int32(1)<<precision - 1

	for i := range componentData[0] {
		c := componentData[0][i]
		m := componentData[1][i]
		y := componentData[2][i]

		componentData[0][i] = maxVal - c // R
		componentData[1][i] = maxVal - m // G
		componentData[2][i] = maxVal - y // B
	}
}

// convertESRGBToRGB converts e-sRGB to sRGB as PIMA 7667:2001 defines it,
// which ISO/IEC 15444-2 Table M.25 names for EnumCS 20. An n-bit e-sRGB value
// v is the non-linear value R' = (v - offset) / (255 * 2^(n-9)), with offset
// 2^(n-2) + 2^(n-3) (Equations 3, 4 and 5), and R' is sRGB's own non-linear
// value wherever it lies from 0 to 1, so the conversion to sRGB takes off the
// offset and the scale and clips (Annex A.3). There is no transfer function to
// apply: the value is already non-linear.
//
// PIMA 7667 defines e-sRGB at 10, 12 and 16 bits only, and colorSpaceRefusal
// refuses a file at any other depth before it is decoded.
//
// It used to map v / (2^n - 1) * 1.25 - 0.25 and then apply the sRGB transfer
// function, as though that were linear: 12-bit white, 3576 by Equation 3,
// came back as 3795 (defect 91).
func convertESRGBToRGB(componentData [][]int32, precision int) {
	if len(componentData) < 3 {
		return
	}

	maxVal := float64(int32(1)<<precision - 1)
	offset := math.Ldexp(1, precision-2) + math.Ldexp(1, precision-3)
	scale := math.Ldexp(255, precision-9)

	for c := 0; c < 3; c++ {
		for i, v := range componentData[c] {
			componentData[c][i] = clampToInt32((float64(v)-offset)/scale*maxVal, 0, maxVal)
		}
	}
}

// esrgbDepth reports whether PIMA 7667 defines e-sRGB at this many bits a
// channel: e-sRGB10, e-sRGB12 and e-sRGB16 (clause 4.1).
func esrgbDepth(precision int) bool {
	return precision == 10 || precision == 12 || precision == 16
}

// colorSpaceRefusal says why a file with this enumerated colorspace, of
// numComp components of the given precision, cannot be converted to sRGB as
// its standard defines, and returns "" for both where it can. what names the
// colorspace and, where the shape is the reason, the shape; why says what is
// missing. Decode refuses such a file, and Encode refuses to write one.
//
// Some definitions were not to be had: Kodak's Photo CD documents for
// PhotoYCC, CIE Publication 131 for CIEJab, ISO 22028-2 for ROMM-RGB,
// IEC 61966-2-2 for scRGB. CIELab needs the colr box's EP field, which is not
// read, and an adaptation from its white point to sRGB's that ISO/IEC 15444-2
// leaves open. YCbCr(1) is "based on" BT.709-4 with BT.601-5's matrix, and the
// text does not settle which. The video-range encodings are defined at the
// depths their ITU-R texts give, and need all three components. e-sRGB is
// defined at 10, 12 and 16 bits. That a file has as many channels as its
// colorspace has colors is checkColorCount's to ask, before this.
func colorSpaceRefusal(enumcs uint32, numComp, precision int) (what, why string) {
	switch enumcs {
	case box.CSYCbCr1:
		return "YCbCr(1) (EnumCS 1)",
			"ISO/IEC 15444-2 Table M.25 bases it on ITU-R BT.709-4 and gives it BT.601-5's matrix, " +
				"and does not settle which luma it has"
	case box.CSPhotoYCC:
		return "PhotoYCC (EnumCS 9)",
			"Kodak's Photo CD documents DC1200R and PCD045, which ISO/IEC 15444-2 names for it, are not to be had"
	case box.CSCIELab:
		return "CIELab (EnumCS 14)",
			"it needs the colr box's EP field, which is not read, and an adaptation from its white point " +
				"to sRGB's that ISO/IEC 15444-2 leaves open"
	case box.CSCIEJab:
		return "CIEJab (EnumCS 19)",
			"CIE Publication 131, which defines it, is not to be had, and its inverse needs viewing " +
				"conditions the file does not carry"
	case box.CSROMMRGB:
		return "ROMM-RGB (EnumCS 21)",
			"ISO 22028-2, which defines it, is not to be had, and it needs an adaptation from its D50 " +
				"white to sRGB's D65"
	case box.CSscRGB:
		return "scRGB (EnumCS 25)", scRGBUndefined
	case box.CSscRGBGray:
		return "scRGB gray scale (EnumCS 26)", scRGBUndefined
	case box.CSYCbCr3:
		return videoRefusal("YCbCr(3) (EnumCS 4)", numComp, precision, 10,
			"ITU-R BT.601-5 defines its video range at 8 and 10 bits")
	case box.CSYPbPr1125:
		return videoRefusal("YPbPr(1125/60) (EnumCS 22)", numComp, precision, 10,
			"ITU-R BT.709-3 defines its video range at 8 and 10 bits")
	case box.CSYPbPr1250:
		return videoRefusal("YPbPr(1250/50) (EnumCS 23)", numComp, precision, 8,
			"ITU-R BT.709-3 defines its video range at 8 bits and has 10 bits under study")
	case box.CSeSRGB:
		if numComp < 3 || esrgbDepth(precision) {
			return "", ""
		}
		return fmt.Sprintf("e-sRGB of %d bits", precision), "PIMA 7667 defines e-sRGB at 10, 12 and 16 bits"
	}
	return "", ""
}

// scRGBUndefined is why neither scRGB colorspace is converted. Its codes are
// not sRGB's: they are said to be of linear light, over a range wider than
// from black to white, so as sRGB they are dark and flat.
const scRGBUndefined = "IEC 61966-2-2, which defines its range and transfer curve, was not obtained"

// videoRefusal is colorSpaceRefusal for a video-range encoding defined at 8
// bits and, where most is 10, at 10.
func videoRefusal(name string, numComp, precision, most int, depths string) (what, why string) {
	if numComp < 3 {
		return fmt.Sprintf("%s of %d component(s)", name, numComp), "its conversion needs Y and both colour differences"
	}
	if precision == 8 || precision == most {
		return "", ""
	}
	return fmt.Sprintf("%s of %d bits", name, precision), depths
}

// conversionRefusal is the error Decode returns for a file colorSpaceRefusal
// refuses, saying where the stored samples can be had: from DecodeFloat, and
// from DecodeConfig with Config.MatchOpenJPEG where the option returns the
// colorspace as stored (openjpegStores). It does not where it reads the
// channels as sYCC by their shape (byShape), and the error says that instead.
func conversionRefusal(enumcs uint32, what, why string, byShape bool) error {
	also := ""
	switch {
	case !openjpegStores(enumcs):
	case byShape:
		also = "; DecodeConfig with Config.MatchOpenJPEG converts them as sYCC, as OpenJPEG does"
	default:
		also = ", and so does DecodeConfig with Config.MatchOpenJPEG"
	}
	return unsupportedf("converting %s to sRGB (%s; DecodeFloat returns the stored samples%s)", what, why, also)
}

// checkColorSpaceLabel refuses an encode that would label its image with a
// colorspace Decode refuses to convert at its shape, since the library does
// not write a file it refuses to read, or with one the image is not in by its
// channels, depth or sign (labelRefusal). Only a JP2 file carries the label,
// and inks are not written without it.
func (e *encoder) checkColorSpaceLabel() error {
	if e.cmyk && e.options.Format == FormatJ2K {
		return fmt.Errorf("jpeg2000: writing an image.CMYK as a raw codestream is not supported (it has nowhere " +
			"to say that its components are inks, and K would be read as an alpha; use FormatJP2)")
	}
	if e.options.Format != FormatJP2 {
		return nil
	}
	enumcs := e.enumCS()
	what, why := colorSpaceRefusal(enumcs, e.numComponents, e.maxPrecision())
	if what == "" && (e.namesColorSpace() || e.cmyk) {
		what, why = e.labelRefusal(enumcs)
	}
	if what == "" {
		return nil
	}
	return fmt.Errorf("jpeg2000: writing %s is not supported (%s)", what, why)
}

// labelRefusal says why an image is not one a colorspace can be the label of,
// and returns "" for both where it is. ISO/IEC 15444-1 Tables I.10 and I.18
// and ISO/IEC 15444-2 Table M.25 give each colorspace its channels: one for
// gray and bi-level, whose samples are one bit, four for CMYK and YCCK, and
// three for every other. Table I.10 has those of 16, 17 and 18 unsigned; T.801
// M.11.7.2 allows signed ones under the rest, which this package does not
// write. An opacity is a channel besides (I.5.3.6), and is not the fourth ink.
//
// An image that says what its samples are by its type is asked first, and
// takes the labels true of them alone: an image.CMYK is CMYK, and an
// image.YCbCr or image.NYCbCrA is sYCC as its planes, at 8 bits, and sRGB as
// the RGB of its colors (defect 188).
//
// It is for the label a caller asks for. The depths of the encodings that
// have their own are colorSpaceRefusal's, which Decode refuses by as well.
func (e *encoder) labelRefusal(enumcs uint32) (what, why string) {
	name, colors := "a colorspace of three colors", 3
	switch enumcs {
	case box.CSGray:
		name, colors = "grayscale", 1
	case box.CSBilevel1, box.CSBilevel2:
		name, colors = "bi-level", 1
	case box.CSCMYK:
		name, colors = "CMYK", 4
	case box.CSSRGB:
		name = "sRGB"
	case box.CSsYCC:
		name = "sYCC"
	case box.CSeSYCC:
		name = "e-sYCC"
	case box.CSYCbCr2:
		name = "YCbCr(2)"
	case box.CSCMY:
		name = "CMY"
	case box.CSeSRGB:
		name = "e-sRGB"
	case box.CSYCCK:
		return "YCCK (EnumCS 13)", "no image type holds its samples as what they are, and Decode refuses it"
	}
	name = fmt.Sprintf("%s (EnumCS %d)", name, enumcs)
	for _, signed := range e.componentSigned {
		if signed {
			return name + " on signed samples", "the samples of every enumerated colorspace are unsigned"
		}
	}
	if e.cmyk && enumcs != box.CSCMYK {
		return name + " on an image.CMYK", "it is stored as its four inks and labeled CMYK; convert it to RGB to label it otherwise"
	}
	// An image.YCbCr says what its samples are by its type as well. Its
	// planes are sYCC's and are stored under that label as they are, at 8
	// bits; the RGB of its colors is sRGB's. Under any other label the file
	// would say what it does not hold: defect 188, where the RGB went out
	// under whichever label was asked for.
	if e.madeRGB && enumcs == box.CSsYCC {
		return fmt.Sprintf("%s on an image.YCbCr at %d bits", name, e.maxPrecision()),
			"its samples are sYCC by its type at the 8 bits they have, and are stored as they are under ColorSpaceSYCC; " +
				"Options.Precision scales the RGB of its colors, which ColorSpaceSRGB stores"
	}
	if e.madeRGB && enumcs != box.CSSRGB {
		return name + " on an image.YCbCr", "its samples are sYCC by its type: its planes are stored under ColorSpaceSYCC, " +
			"and the RGB of its colors under ColorSpaceSRGB"
	}
	n, opacity := e.numComponents, ""
	if e.opacity != 0 {
		n, opacity = n-1, " and an opacity"
	}
	if n != colors {
		return fmt.Sprintf("%s on %d color channel(s)%s", name, n, opacity), fmt.Sprintf("the colorspace has %d", colors)
	}
	switch depth := e.maxPrecision(); {
	case enumcs == box.CSBilevel2 && depth != 1:
		return fmt.Sprintf("%s on samples of %d bits", name, depth),
			"ISO/IEC 15444-2 Table M.25 defines a bi-level sample as one bit; Options.Precision 1 makes it one"
	case enumcs == box.CSCMYK && depth != 8:
		return fmt.Sprintf("%s on samples of %d bits", name, depth), "Decode returns an image.CMYK, which holds 8"
	}
	return "", ""
}

// rgbLabel reports whether Options.ColorSpace leaves three colors to be red,
// green and blue: no label, or a colorspace that is an RGB one by its
// definition (sRGB, e-sRGB and ROMM-RGB). The color transform is applied
// under these and under no other (mctApplies), in a raw codestream as in a
// JP2 file, since what the samples are does not depend on whether the file
// can say it: "If a multiple component transform is specified within the
// codestream, the image must be in an RGB colourspace" (ITU-T T.800 I.5.3.6).
//
// So it is left out under every other value, each of which says the samples
// are something else: a luma and two color differences (sYCC, e-sYCC, the
// three YCbCr, both YPbPr, PhotoYCC), CMY, CIELab and CIEJab, and the
// colorspaces of one color and of four. For the six of luma and chroma that
// Encode writes the sizes agree with the rule (defect 133). For CMY they do
// not, and the rule decides: a photograph of 512x384 as CMY is 157,737 bytes
// with the transform and 182,203 without, lossless, and 79,292 and 111,853 at
// Quality 75, which is 15% and 41% more. A caller who wants the transform on
// such samples in a raw codestream, which carries no label, names none.
func rgbLabel(cs ColorSpace) bool {
	switch cs {
	case ColorSpaceUnspecified, ColorSpaceUnknown, ColorSpaceSRGB, ColorSpaceESRGB, ColorSpaceROMMRGB:
		return true
	}
	return false
}

// namesColorSpace reports whether the caller asked for a label.
func (e *encoder) namesColorSpace() bool {
	return e.options.ColorSpace != ColorSpaceUnspecified && e.options.ColorSpace != ColorSpaceUnknown
}

// enumCS is the enumerated colorspace a JP2 file of this image is written
// with: Options.ColorSpace, or where that names none, CMYK for an image.CMYK,
// sYCC for the planes of an image.YCbCr, whose luma and chroma are those of
// IEC 61966-2-1 Amendment 1 Annex F as JFIF's are, and what colrEnum gives any
// other.
func (e *encoder) enumCS() uint32 {
	if e.cmyk && !e.namesColorSpace() {
		return box.CSCMYK
	}
	if e.ycc && !e.namesColorSpace() {
		return box.CSsYCC
	}
	return colrEnum(e.options.ColorSpace, e.numComponents)
}

// colrEnum is the enumerated colorspace a JP2 file is written with for
// Options.ColorSpace. ColorSpaceBilevel is written as 15, bi-level(2), whose
// 1 is white as in the gray image it is coded from; 0 has 0 for white.
// ColorSpaceSYCC is 18, which ISO/IEC 15444-1 I.5.3.3 gives sYCC and OpenJPEG
// writes; this wrote 1 until defect 46, which is YCbCr(1) of ISO/IEC 15444-2.
// With no constant, or Unknown or Unspecified, it is gray for one component
// and sRGB otherwise.
func colrEnum(cs ColorSpace, numComp int) uint32 {
	switch cs {
	case ColorSpaceBilevel:
		return box.CSBilevel2
	case ColorSpaceGray:
		return box.CSGray
	case ColorSpaceSRGB:
		return box.CSSRGB
	case ColorSpaceSYCC:
		return box.CSsYCC
	case ColorSpaceYCbCr1:
		return box.CSYCbCr1
	case ColorSpaceYCbCr2:
		return box.CSYCbCr2
	case ColorSpaceYCbCr3:
		return box.CSYCbCr3
	case ColorSpacePhotoYCC:
		return box.CSPhotoYCC
	case ColorSpaceCMY:
		return box.CSCMY
	case ColorSpaceCMYK:
		return box.CSCMYK
	case ColorSpaceYCCK:
		return box.CSYCCK
	case ColorSpaceCIELab:
		return box.CSCIELab
	case ColorSpaceCIEJab:
		return box.CSCIEJab
	case ColorSpaceESRGB:
		return box.CSeSRGB
	case ColorSpaceROMMRGB:
		return box.CSROMMRGB
	case ColorSpaceYPbPr60:
		return box.CSYPbPr1125
	case ColorSpaceYPbPr50:
		return box.CSYPbPr1250
	case ColorSpaceEYCC:
		return box.CSeSYCC
	}
	if numComp == 1 {
		return box.CSGray
	}
	return box.CSSRGB
}

// convertBilevel0 inverts a bi-level sample of EnumCS 0, which ISO/IEC
// 15444-2 Table M.25 defines as "0 = white, 1 = black", to the gray image's
// 1 for white. colorSpaceRefusal admits one component of one bit only.
// Bi-level(2), EnumCS 15, has 1 for white and needs nothing.
func convertBilevel0(componentData [][]int32, precision int) {
	for i, v := range componentData[0] {
		componentData[0][i] = 1 - v
	}
}

// videoYCC is a luma and colour-difference encoding of ITU-R BT.601-5 or
// BT.709-3: E'Y = ry R' + gy G' + by B', E'CB = cb (B' - E'Y),
// E'CR = cr (R' - E'Y), and at 8 bits Y = 219 E'Y + 16 and
// C = 224 E'C + 128 (BT.601-5 3.5.3; BT.709-3 Part I items 4.2, 4.3 and 6.10).
// Ten bits carry two more bits below those (BT.601-5 3.4; BT.709-3 Part I item
// 6.11, note 3, for 1125/60).
type videoYCC struct {
	ry, gy, by, cb, cr float64
}

// bt601Video is BT.601-5's encoding, which YCbCr(3) and YPbPr(1250/50) have.
var bt601Video = videoYCC{ry: 0.299, gy: 0.587, by: 0.114, cb: 0.564, cr: 0.713}

// bt709Video is BT.709-3's 1125/60 encoding, which YPbPr(1125/60) has.
var bt709Video = videoYCC{ry: 0.2126, gy: 0.7152, by: 0.0722, cb: 0.5389, cr: 0.6350}

func convertBT601VideoToRGB(componentData [][]int32, precision int) {
	convertVideoYCC(componentData, precision, bt601Video)
}

func convertBT709VideoToRGB(componentData [][]int32, precision int) {
	convertVideoYCC(componentData, precision, bt709Video)
}

// convertVideoYCC inverts a video-range encoding to R'G'B' and returns it at
// the full range of the precision, clipped, as convertSYCCToRGB does. The
// inverse is solved from the standard's own forward equations, not taken
// from a rounded matrix. colorSpaceRefusal admits 8 bits and, for the
// encodings that define it, 10.
func convertVideoYCC(componentData [][]int32, precision int, v videoYCC) {
	if len(componentData) < 3 {
		return
	}
	scale := math.Ldexp(1, precision-8)
	maxVal := float64(int32(1)<<precision - 1)
	for i := range componentData[0] {
		y := (float64(componentData[0][i])/scale - 16) / 219
		bMinusY := (float64(componentData[1][i])/scale - 128) / 224 / v.cb
		rMinusY := (float64(componentData[2][i])/scale - 128) / 224 / v.cr
		r := y + rMinusY
		b := y + bMinusY
		g := (y - float64(v.ry*r) - float64(v.by*b)) / v.gy
		componentData[0][i] = clampToInt32(r*maxVal, 0, maxVal)
		componentData[1][i] = clampToInt32(g*maxVal, 0, maxVal)
		componentData[2][i] = clampToInt32(b*maxVal, 0, maxVal)
	}
}

// convertEYCCToRGB converts e-sYCC to sRGB. ISO/IEC 15444-2 Table M.25 names
// it for EnumCS 24, "e-sRGB based YCC colourspace as defined by PIMA
// 7667:2001, Annex B". Annex B (normative) is BT.601's luma with the chroma
// halved (Equation B3), so its inverse, Equation B9, has twice sYCC's chroma
// coefficients. It gives e-sRGB, whose non-linear values from 0 to 1 are
// sRGB's; Annex A.3 converts it to sRGB, which clips what lies outside. As in
// sYCC, the scaling of Equations B7 and B8 cancels and the offset is
// 2^(m-1).
//
// OpenJPEG 2.5.4 does not do this: its color_esycc_to_rgb, adopted from
// Ghostscript, applies sYCC's inverse to e-sYCC samples, which gives half the
// chroma Annex B defines.
func convertEYCCToRGB(componentData [][]int32, precision int) {
	if len(componentData) < 3 {
		return
	}
	convertYCCMatrix(componentData, precision, esyccInverse)
}

// esyccInverse is Equation B9 of PIMA 7667:2001, by row: R, G and B from Y,
// Cb and Cr.
var esyccInverse = [3][3]float64{
	{1, 0, 2.804},
	{1, -0.6882, -1.4282},
	{1, 3.5440, 0.0003},
}

// clampToInt32 clamps a float64 to the given range and converts to int32. The
// conversion of v rounds a product the caller passes before the half is added
// to it, which the compiler could otherwise fuse once this is inlined.
func clampToInt32(v, min, max float64) int32 {
	if v < min {
		return int32(min)
	}
	if v > max {
		return int32(max)
	}
	return int32(float64(v) + 0.5) // Round
}
