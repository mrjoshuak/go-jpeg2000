// Color space conversion functions for JPEG 2000
//
// This file implements color space conversions from the 19 enumerated
// colorspaces of ISO/IEC 15444-1 Table I.10 and ISO/IEC 15444-2 Table M.25 to
// sRGB for display. The conversions are applied automatically during decoding
// when a JP2 file specifies a non-sRGB colorspace in its Color Specification
// Box (colr).
//
// # Supported Colorspaces
//
// The following colorspace families are supported:
//
//   - YCbCr variants (enumcs 1, 3, 4, 18, 24): ITU-R BT.601 and BT.709 matrices,
//     sYCC by IEC 61966-2-1 Amendment 1 and e-sYCC by PIMA 7667:2001
//   - CMY/CMYK (enumcs 11, 12): Subtractive color models
//   - YCCK (enumcs 13): PhotoYCC-based CMYK
//   - CIE colorspaces (enumcs 14, 19): L*a*b* and J*a*b* with D50 illuminant
//   - Extended gamut (enumcs 20, 21): e-sRGB and ROMM-RGB (ProPhoto)
//   - Video colorspaces (enumcs 9, 22, 23): PhotoYCC and YPbPr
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
//   - ITU-R BT.601-7 - Studio encoding for standard definition
//   - ITU-R BT.709-6 - Studio encoding for high definition
//   - IEC 61966-2-1 - sRGB color space
//   - ISO 22028-2 - ROMM RGB color space (ProPhoto)

package jpeg2000

import (
	"fmt"
	"math"
)

// colorConversion defines a function that converts component data in-place from
// a source color space to sRGB.
type colorConversion func(componentData [][]int32, precision int)

// getColorConversion returns the appropriate conversion function for a color space.
// Returns nil if no conversion is needed (already sRGB or gray).
func getColorConversion(cs ColorSpace) colorConversion {
	switch cs {
	case ColorSpaceSYCC:
		return convertSYCCToRGB
	case ColorSpaceYCbCr2:
		return convertYCbCr601ToRGB // BT.601-5 625-line
	case ColorSpaceYCbCr3:
		return convertYCbCr601ToRGB // BT.601-5 525-line (same matrix)
	case ColorSpacePhotoYCC:
		return convertPhotoYCCToRGB
	case ColorSpaceCMY:
		return convertCMYToRGB
	case ColorSpaceCMYK:
		return convertCMYKToRGB
	case ColorSpaceYCCK:
		return convertYCCKToRGB
	case ColorSpaceCIELab:
		return convertCIELabToRGB
	case ColorSpaceCIEJab:
		return convertCIEJabToRGB
	case ColorSpaceESRGB:
		return convertESRGBToRGB
	case ColorSpaceROMMRGB:
		return convertROMMRGBToRGB
	case ColorSpaceYPbPr60:
		return convertYPbPr709ToRGB
	case ColorSpaceYPbPr50:
		return convertYPbPr709ToRGB // Same matrix
	case ColorSpaceEYCC:
		return convertEYCCToRGB
	default:
		// sRGB, Gray, Bilevel, Unknown, Unspecified - no conversion
		return nil
	}
}

// colorConversionFor is getColorConversion, or OpenJPEG 2.5.4's conversion
// where Config.MatchOpenJPEG asks for it and OpenJPEG departs from the
// standards.
func colorConversionFor(cs ColorSpace, matchOpenJPEG bool) colorConversion {
	if matchOpenJPEG && cs == ColorSpaceEYCC {
		return convertEYCCAsOpenJPEG
	}
	return getColorConversion(cs)
}

// convertEYCCAsOpenJPEG converts e-sYCC as OpenJPEG 2.5.4's
// color_esycc_to_rgb does (src/bin/common/color.c, adopted from Ghostscript):
// with its coefficients for the inverse of sYCC's matrix, which give half the
// chroma PIMA 7667 Annex B defines. It rounds to the nearest, where OpenJPEG
// computes in float32 and truncates, so a sample may differ from its by one.
func convertEYCCAsOpenJPEG(componentData [][]int32, precision int) {
	if len(componentData) < 3 {
		return
	}
	convertYCCMatrix(componentData, precision, openjpegESYCCInverse)
}

// openjpegESYCCInverse is the matrix of OpenJPEG 2.5.4's color_esycc_to_rgb,
// by row: R, G and B from Y, Cb and Cr.
var openjpegESYCCInverse = [3][3]float64{
	{1, -0.0000368, 1.40199},
	{1.0003, -0.344125, -0.7141128},
	{0.999823, 1.77204, -0.000008},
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
// 16-bit colour came back up to 8 counts from the one F.12 encoded.
var syccInverseN = [3][3]float64{
	{1, -0.000037, 1.401988},
	{1, -0.344113, -0.714104},
	{1, 1.771978, -0.000135},
}

// convertYCCMatrix applies a luma-chroma inverse matrix to samples of the
// given precision, Cb and Cr offset by 2^(precision-1), and clips the result
// to the range.
func convertYCCMatrix(componentData [][]int32, precision int, m [3][3]float64) {
	maxVal := float64(int32(1)<<precision - 1)
	halfVal := float64(int32(1) << (precision - 1))

	for i := range componentData[0] {
		y := float64(componentData[0][i])
		cb := float64(componentData[1][i]) - halfVal
		cr := float64(componentData[2][i]) - halfVal

		for c := 0; c < 3; c++ {
			v := m[c][0]*y + m[c][1]*cb + m[c][2]*cr
			componentData[c][i] = clampToInt32(v, 0, maxVal)
		}
	}
}

// convertYCbCr601ToRGB converts YCbCr (ITU-R BT.601-5) to sRGB.
// Used for YCbCr(2) (625-line) and YCbCr(3) (525-line).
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

		// ITU-R BT.601-5 inverse matrix
		r := y + 1.402*cr
		g := y - 0.344136*cb - 0.714136*cr
		b := y + 1.772*cb

		componentData[0][i] = clampToInt32(r, 0, maxVal)
		componentData[1][i] = clampToInt32(g, 0, maxVal)
		componentData[2][i] = clampToInt32(b, 0, maxVal)
	}
}

// convertPhotoYCCToRGB converts Kodak PhotoYCC to sRGB.
// PhotoYCC uses a Rec. 709 like matrix but with different scaling.
func convertPhotoYCCToRGB(componentData [][]int32, precision int) {
	if len(componentData) < 3 {
		return
	}

	maxVal := float64(int32(1)<<precision - 1)
	scale := maxVal / 255.0

	for i := range componentData[0] {
		// PhotoYCC has Y in [0, 255*1.402], C1/C2 offset at 156
		y := float64(componentData[0][i]) / scale
		c1 := float64(componentData[1][i])/scale - 156.0
		c2 := float64(componentData[2][i])/scale - 156.0

		// PhotoYCC inverse transform
		r := y + 1.3584*c2
		g := y - 0.4302*c1 - 0.7915*c2
		b := y + 2.2179*c1

		componentData[0][i] = clampToInt32(r*scale, 0, maxVal)
		componentData[1][i] = clampToInt32(g*scale, 0, maxVal)
		componentData[2][i] = clampToInt32(b*scale, 0, maxVal)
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

// convertCMYKToRGB converts CMYK to sRGB.
// Uses the standard CMYK to RGB formula.
func convertCMYKToRGB(componentData [][]int32, precision int) {
	if len(componentData) < 4 {
		return
	}

	maxVal := float64(int32(1)<<precision - 1)

	for i := range componentData[0] {
		c := float64(componentData[0][i]) / maxVal
		m := float64(componentData[1][i]) / maxVal
		y := float64(componentData[2][i]) / maxVal
		k := float64(componentData[3][i]) / maxVal

		r := (1 - c) * (1 - k) * maxVal
		g := (1 - m) * (1 - k) * maxVal
		b := (1 - y) * (1 - k) * maxVal

		componentData[0][i] = clampToInt32(r, 0, maxVal)
		componentData[1][i] = clampToInt32(g, 0, maxVal)
		componentData[2][i] = clampToInt32(b, 0, maxVal)
		// Note: 4th component is discarded after conversion
	}
}

// convertYCCKToRGB converts YCCK (PhotoYCC + K) to sRGB.
// First converts YCC to CMY, then applies K.
func convertYCCKToRGB(componentData [][]int32, precision int) {
	if len(componentData) < 4 {
		return
	}

	maxVal := float64(int32(1)<<precision - 1)
	scale := maxVal / 255.0

	for i := range componentData[0] {
		// Convert YCC to RGB first (PhotoYCC transform)
		y := float64(componentData[0][i]) / scale
		c1 := float64(componentData[1][i])/scale - 156.0
		c2 := float64(componentData[2][i])/scale - 156.0
		k := float64(componentData[3][i]) / maxVal

		r := y + 1.3584*c2
		g := y - 0.4302*c1 - 0.7915*c2
		b := y + 2.2179*c1

		// Apply K (black) channel
		r = r * scale * (1 - k)
		g = g * scale * (1 - k)
		b = b * scale * (1 - k)

		componentData[0][i] = clampToInt32(r, 0, maxVal)
		componentData[1][i] = clampToInt32(g, 0, maxVal)
		componentData[2][i] = clampToInt32(b, 0, maxVal)
	}
}

// convertCIELabToRGB converts CIE L*a*b* (D50) to sRGB.
// Goes through XYZ as intermediate.
func convertCIELabToRGB(componentData [][]int32, precision int) {
	if len(componentData) < 3 {
		return
	}

	maxVal := float64(int32(1)<<precision - 1)

	// D50 white point
	const xn, yn, zn = 0.96422, 1.0, 0.82521

	for i := range componentData[0] {
		// L* is [0, 100], a* and b* are approximately [-128, 127]
		L := float64(componentData[0][i]) / maxVal * 100.0
		a := float64(componentData[1][i])/maxVal*255.0 - 128.0
		b := float64(componentData[2][i])/maxVal*255.0 - 128.0

		// Lab to XYZ
		fy := (L + 16.0) / 116.0
		fx := a/500.0 + fy
		fz := fy - b/200.0

		x := xn * labInverseF(fx)
		y := yn * labInverseF(fy)
		z := zn * labInverseF(fz)

		// XYZ (D50) to linear sRGB (D65) via Bradford transform
		// Simplified: using direct XYZ to sRGB matrix (approximation)
		rLin := 3.2404542*x - 1.5371385*y - 0.4985314*z
		gLin := -0.9692660*x + 1.8760108*y + 0.0415560*z
		bLin := 0.0556434*x - 0.2040259*y + 1.0572252*z

		// Apply sRGB gamma
		r := srgbGamma(rLin) * maxVal
		g := srgbGamma(gLin) * maxVal
		bVal := srgbGamma(bLin) * maxVal

		componentData[0][i] = clampToInt32(r, 0, maxVal)
		componentData[1][i] = clampToInt32(g, 0, maxVal)
		componentData[2][i] = clampToInt32(bVal, 0, maxVal)
	}
}

// labInverseF is the inverse of the Lab f function.
func labInverseF(t float64) float64 {
	const delta = 6.0 / 29.0
	if t > delta {
		return t * t * t
	}
	return 3 * delta * delta * (t - 4.0/29.0)
}

// srgbGamma applies the sRGB gamma curve.
func srgbGamma(linear float64) float64 {
	if linear <= 0.0031308 {
		return 12.92 * linear
	}
	return 1.055*math.Pow(linear, 1.0/2.4) - 0.055
}

// convertCIEJabToRGB converts CIE J*a*b* (CIECAM02) to sRGB.
// This is a simplified implementation.
func convertCIEJabToRGB(componentData [][]int32, precision int) {
	if len(componentData) < 3 {
		return
	}

	maxVal := float64(int32(1)<<precision - 1)

	// Simplified CIECAM02 inverse - treating as Lab-like
	// A full implementation would require viewing conditions
	for i := range componentData[0] {
		J := float64(componentData[0][i]) / maxVal * 100.0
		a := float64(componentData[1][i])/maxVal*255.0 - 128.0
		b := float64(componentData[2][i])/maxVal*255.0 - 128.0

		// Simplified: treat J as L*, a and b similarly to Lab
		// This is an approximation - true CIECAM02 is more complex
		L := J // Approximate J ≈ L* for viewing conditions

		// Use Lab to RGB conversion
		fy := (L + 16.0) / 116.0
		fx := a/500.0 + fy
		fz := fy - b/200.0

		x := 0.96422 * labInverseF(fx)
		y := 1.0 * labInverseF(fy)
		z := 0.82521 * labInverseF(fz)

		rLin := 3.2404542*x - 1.5371385*y - 0.4985314*z
		gLin := -0.9692660*x + 1.8760108*y + 0.0415560*z
		bLin := 0.0556434*x - 0.2040259*y + 1.0572252*z

		r := srgbGamma(rLin) * maxVal
		g := srgbGamma(gLin) * maxVal
		bVal := srgbGamma(bLin) * maxVal

		componentData[0][i] = clampToInt32(r, 0, maxVal)
		componentData[1][i] = clampToInt32(g, 0, maxVal)
		componentData[2][i] = clampToInt32(bVal, 0, maxVal)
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
// PIMA 7667 defines e-sRGB at 10, 12 and 16 bits only, and checkConversion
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

// checkColorSpaceDepth refuses an encode that would label its image with a
// colorspace at a depth the colorspace has no definition for, which
// checkConversion would then refuse to read. Only e-sRGB has such depths,
// and only a JP2 file carries the label. sYCC (IEC 61966-2-1 Amendment 1
// Annex F) and e-sYCC (PIMA 7667 Annex B) are defined at every depth.
func (e *encoder) checkColorSpaceDepth() error {
	if e.options.Format != FormatJP2 || e.options.ColorSpace != ColorSpaceESRGB || e.numComponents < 3 {
		return nil
	}
	p := e.maxPrecision()
	if esrgbDepth(p) {
		return nil
	}
	return fmt.Errorf("jpeg2000: writing e-sRGB of %d bits is not supported "+
		"(PIMA 7667 defines e-sRGB at 10, 12 and 16 bits)", p)
}

// checkConversion refuses a file whose colorspace Decode would convert, and
// cannot at the file's depth. Only e-sRGB has such depths: PIMA 7667 defines
// it at 10, 12 and 16 bits, and says nothing of the offset and scale of any
// other, so a file of another depth is refused rather than guessed at.
func checkConversion(cs ColorSpace, numComp, precision int) error {
	if cs != ColorSpaceESRGB || numComp < 3 || esrgbDepth(precision) {
		return nil
	}
	return unsupportedf("converting e-sRGB of %d bits to sRGB (PIMA 7667 defines e-sRGB at 10, 12 and 16 bits)",
		precision)
}

// convertROMMRGBToRGB converts ROMM-RGB (ProPhoto RGB) to sRGB.
// ROMM-RGB has a wider gamut than sRGB.
func convertROMMRGBToRGB(componentData [][]int32, precision int) {
	if len(componentData) < 3 {
		return
	}

	maxVal := float64(int32(1)<<precision - 1)

	// ROMM-RGB to XYZ matrix (D50)
	// Then XYZ to sRGB
	for i := range componentData[0] {
		// Remove ROMM gamma (gamma = 1.8 simplified)
		rRomm := math.Pow(float64(componentData[0][i])/maxVal, 1.8)
		gRomm := math.Pow(float64(componentData[1][i])/maxVal, 1.8)
		bRomm := math.Pow(float64(componentData[2][i])/maxVal, 1.8)

		// ROMM-RGB to XYZ (D50)
		x := 0.7977*rRomm + 0.1352*gRomm + 0.0313*bRomm
		y := 0.2880*rRomm + 0.7119*gRomm + 0.0001*bRomm
		z := 0.0000*rRomm + 0.0000*gRomm + 0.8249*bRomm

		// XYZ to linear sRGB (with D50 to D65 adaptation approximation)
		rLin := 3.2404542*x - 1.5371385*y - 0.4985314*z
		gLin := -0.9692660*x + 1.8760108*y + 0.0415560*z
		bLin := 0.0556434*x - 0.2040259*y + 1.0572252*z

		// Apply sRGB gamma
		r := srgbGamma(clampFloat64(rLin, 0, 1)) * maxVal
		g := srgbGamma(clampFloat64(gLin, 0, 1)) * maxVal
		b := srgbGamma(clampFloat64(bLin, 0, 1)) * maxVal

		componentData[0][i] = clampToInt32(r, 0, maxVal)
		componentData[1][i] = clampToInt32(g, 0, maxVal)
		componentData[2][i] = clampToInt32(b, 0, maxVal)
	}
}

// convertYPbPr709ToRGB converts YPbPr (HD video) to sRGB.
// Uses ITU-R BT.709 matrix (same as HDTV).
func convertYPbPr709ToRGB(componentData [][]int32, precision int) {
	if len(componentData) < 3 {
		return
	}

	maxVal := float64(int32(1)<<precision - 1)
	halfVal := float64(int32(1) << (precision - 1))

	for i := range componentData[0] {
		// Y is [0, maxVal], Pb and Pr are centered at halfVal
		y := float64(componentData[0][i])
		pb := float64(componentData[1][i]) - halfVal
		pr := float64(componentData[2][i]) - halfVal

		// ITU-R BT.709 inverse matrix (same as sYCC)
		r := y + 1.5748*pr
		g := y - 0.1873*pb - 0.4681*pr
		b := y + 1.8556*pb

		componentData[0][i] = clampToInt32(r, 0, maxVal)
		componentData[1][i] = clampToInt32(g, 0, maxVal)
		componentData[2][i] = clampToInt32(b, 0, maxVal)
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

// clampToInt32 clamps a float64 to the given range and converts to int32.
func clampToInt32(v, min, max float64) int32 {
	if v < min {
		return int32(min)
	}
	if v > max {
		return int32(max)
	}
	return int32(v + 0.5) // Round
}

// clampFloat64 clamps a float64 to the given range.
func clampFloat64(v, min, max float64) float64 {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}
