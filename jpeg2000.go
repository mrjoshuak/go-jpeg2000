// Package jpeg2000 provides a pure Go implementation of the JPEG 2000 image codec.
//
// JPEG 2000 (ISO/IEC 15444-1) is a wavelet-based image compression standard that
// provides both lossless and lossy compression. This package aims for 100% parity
// with the OpenJPEG reference implementation.
//
// Basic usage for decoding:
//
//	file, _ := os.Open("image.jp2")
//	img, err := jpeg2000.Decode(file)
//	if err != nil {
//	    log.Fatal(err)
//	}
//
// Basic usage for encoding:
//
//	file, _ := os.Create("output.jp2")
//	err := jpeg2000.Encode(file, img, nil)
//	if err != nil {
//	    log.Fatal(err)
//	}
package jpeg2000

import (
	"image"
	"io"
)

// Format constants for JPEG 2000 file formats.
const (
	// FormatJ2K is the raw codestream format (no file wrapper).
	FormatJ2K Format = iota
	// FormatJP2 is the standard JP2 file format with metadata boxes.
	FormatJP2
	// FormatJPX is the extended JP2 format (Part 2). Encode does not write it.
	// Decode says which JPX files are read, and which part of them.
	FormatJPX
)

// Format represents a JPEG 2000 file format.
type Format int

// String returns the string representation of the format.
func (f Format) String() string {
	switch f {
	case FormatJ2K:
		return "J2K"
	case FormatJP2:
		return "JP2"
	case FormatJPX:
		return "JPX"
	default:
		return "Unknown"
	}
}

// Profile constants for JPEG 2000 profiles (RSIZ parameter).
const (
	// ProfileNone indicates no profile restrictions.
	ProfileNone Profile = 0x0000
	// ProfilePart2 indicates Part 2 extensions are used.
	ProfilePart2 Profile = 0x8000
	// ProfileCinema2K is the 2K Digital Cinema profile.
	ProfileCinema2K Profile = 0x0003
	// ProfileCinema4K is the 4K Digital Cinema profile.
	ProfileCinema4K Profile = 0x0004
	// ProfileCinemaS2K is the 2K scalable Digital Cinema profile.
	ProfileCinemaS2K Profile = 0x0005
	// ProfileCinemaS4K is the 4K scalable Digital Cinema profile.
	ProfileCinemaS4K Profile = 0x0006
	// ProfileCinemaSLTE is the Long-term extension Digital Cinema profile.
	ProfileCinemaSLTE Profile = 0x0007
	// ProfileBroadcastSingle is single-tile broadcast profile.
	ProfileBroadcastSingle Profile = 0x0100
	// ProfileBroadcastMulti is multi-tile broadcast profile.
	ProfileBroadcastMulti Profile = 0x0200
	// ProfileIMF2K is 2K Interoperable Master Format profile.
	ProfileIMF2K Profile = 0x0400
	// ProfileIMF4K is 4K Interoperable Master Format profile.
	ProfileIMF4K Profile = 0x0500
	// ProfileIMF8K is 8K Interoperable Master Format profile.
	ProfileIMF8K Profile = 0x0600
)

// Profile represents a JPEG 2000 profile (RSIZ parameter).
type Profile uint16

// ProgressionOrder defines the order in which packets are encoded/decoded.
type ProgressionOrder int

const (
	// LRCP is Layer-Resolution-Component-Position order.
	LRCP ProgressionOrder = iota
	// RLCP is Resolution-Layer-Component-Position order.
	RLCP
	// RPCL is Resolution-Position-Component-Layer order.
	RPCL
	// PCRL is Position-Component-Resolution-Layer order.
	PCRL
	// CPRL is Component-Position-Resolution-Layer order.
	CPRL
)

// String returns the string representation of the progression order.
func (p ProgressionOrder) String() string {
	switch p {
	case LRCP:
		return "LRCP"
	case RLCP:
		return "RLCP"
	case RPCL:
		return "RPCL"
	case PCRL:
		return "PCRL"
	case CPRL:
		return "CPRL"
	default:
		return "Unknown"
	}
}

// ColorSpace represents the color space of an image.
// Values 0-5 match the OpenJPEG OPJ_COLOR_SPACE enum for compatibility.
// Additional colorspaces from ISO/IEC 15444-1 are assigned values 6+.
//
// These are this package's numbers and not the ones a file holds. A JP2 file
// names its colorspace in the EnumCS field of the color specification box, and
// the comment on each constant gives the number written for it. ISO/IEC
// 15444-1 I.5.3.3 defines three for a JP2 file: 16 for sRGB, 17 for grayscale
// and 18 for sYCC. Every other constant writes a number outside those three,
// into a file that still calls itself JP2. OpenJPEG 2.5.4 also takes 12 for
// CMYK and 24 for e-sYCC, converts 14 as CIELab where it was built with a
// color management library, and reads a file with any other number as of
// unknown colorspace: it returns the samples as they are stored.
type ColorSpace int

const (
	// ColorSpaceUnknown indicates the colorspace is not supported.
	// This is returned when the JP2 file specifies an unrecognized enumcs value,
	// for scRGB (25, 26), which Decode refuses by name and has no constant, and when it gives its colorspace by an ICC profile (Metadata.ICCProfile)
	// rather than by a number, as OpenJPEG does for both. It is returned too
	// for a file of brand jph or jpx that gives it by code points of ITU-T H.273
	// (Metadata.CodePoints), whether or not Decode converts it.
	ColorSpaceUnknown ColorSpace = iota - 1 // -1 matches OPJ_CLRSPC_UNKNOWN

	// ColorSpaceUnspecified indicates no colorspace was specified in the file.
	// This is returned for raw J2K codestreams without a JP2 container, and
	// for a file whose JP2 header box has no color specification box of a
	// method its format defines. Decode says what it makes of the components
	// of such a file.
	ColorSpaceUnspecified // 0 matches OPJ_CLRSPC_UNSPECIFIED

	// ColorSpaceSRGB is standard RGB (enumcs 16).
	ColorSpaceSRGB // 1 matches OPJ_CLRSPC_SRGB

	// ColorSpaceGray is grayscale (enumcs 17).
	ColorSpaceGray // 2 matches OPJ_CLRSPC_GRAY

	// ColorSpaceSYCC is sYCC, the YCbCr form of sRGB (enumcs 18).
	//
	// A file that holds 1 was read as ColorSpaceSYCC as well, since this
	// package wrote 1 for sYCC before it wrote 18. That number is YCbCr(1) of
	// ISO/IEC 15444-2 and is now reported as ColorSpaceYCbCr1.
	//
	// Decode returns a file of this colorspace whose three components are of
	// 8 bits as an *image.YCbCr that holds them (see Decode). It converts any
	// other to RGB as IEC 61966-2-1 Amendment 1 Annex F defines sYCC, with
	// the ITU-R BT.601 matrix, which is OpenJPEG's too, to three places. Of
	// the same Y, Cb and Cr the two are no more than one count apart up to
	// 12 bits, the colors of an *image.YCbCr among them, and further above,
	// where the standard has the matrix to six places: 2 counts at 13 bits,
	// 3 at 14, 5 at 15 and 8 at 16. That is of a file coded without loss;
	// of a 9-7 file the two decoders' components may differ before any
	// color is converted, and their colors by more (see
	// Config.MatchOpenJPEG). Config.MatchOpenJPEG returns none as planes: it
	// converts each as OpenJPEG does, and returns as stored the ones
	// OpenJPEG does.
	// Encode stores the planes of an *image.YCbCr under it (see
	// Options.ColorSpace).
	ColorSpaceSYCC // 3 matches OPJ_CLRSPC_SYCC

	// ColorSpaceEYCC is extended sYCC (enumcs 24), e-sRGB's YCC encoding as
	// PIMA 7667:2001 Annex B defines it (ISO/IEC 15444-2 Table M.25). OpenJPEG
	// converts it otherwise; see Config.MatchOpenJPEG.
	ColorSpaceEYCC // 4 matches OPJ_CLRSPC_EYCC

	// ColorSpaceCMYK is CMYK color space (enumcs 12).
	ColorSpaceCMYK // 5 matches OPJ_CLRSPC_CMYK

	// ColorSpaceBilevel is bi-level (enumcs 0 and 15): one component of one
	// bit, 0 white and 1 black under 0, and 1 white under 15 (ISO/IEC 15444-2
	// Table M.25). Decode returns white as white for both; a file with 0 and
	// any other shape is refused. Encode writes 15, whose 1 is white as in the
	// gray image it is coded from. OpenJPEG maps bi-level to unknown.
	ColorSpaceBilevel // 6 (extension beyond OpenJPEG)

	// ColorSpaceYCbCr2 is YCbCr for 625-line systems (enumcs 3).
	// Uses ITU-R BT.601-5 matrix for PAL/SECAM.
	ColorSpaceYCbCr2 // 7

	// ColorSpaceYCbCr3 is YCbCr for 525-line systems (enumcs 4): ITU-R
	// BT.601-5's matrix in its video range, Y 16 to 235 and Cb, Cr 16 to 240
	// at 8 bits. Decode converts it at 8 and 10 bits, the depths BT.601-5
	// defines, and refuses it at others and with fewer than three components.
	ColorSpaceYCbCr3 // 8

	// ColorSpacePhotoYCC is Kodak PhotoYCC (enumcs 9). Decode refuses to
	// convert it: Kodak's Photo CD documents, which ISO/IEC 15444-2 names for
	// it, were not to be had. DecodeFloat returns its stored samples.
	ColorSpacePhotoYCC // 9

	// ColorSpaceCMY is CMY without black (enumcs 11).
	ColorSpaceCMY // 10

	// ColorSpaceYCCK is YCCK (enumcs 13).
	// PhotoYCC-based CMYK representation.
	ColorSpaceYCCK // 11

	// ColorSpaceCIELab is CIE L*a*b* (enumcs 14). Decode refuses to convert
	// it: the conversion needs the colr box's EP field, which is not read, and
	// an adaptation from its white point to sRGB's that ISO/IEC 15444-2 leaves
	// open. DecodeFloat returns its stored samples.
	ColorSpaceCIELab // 12

	// ColorSpaceCIEJab is CIE J*a*b* (enumcs 19), of CIE Colour Appearance
	// Model 97s (CIE 131), per ISO/IEC 15444-2. Decode refuses to convert it:
	// CIE 131 was not to be had, and its inverse needs viewing conditions the
	// file does not carry. DecodeFloat returns its stored samples.
	ColorSpaceCIEJab // 13

	// ColorSpaceESRGB is extended sRGB (enumcs 20), as PIMA 7667:2001 defines
	// it (ISO/IEC 15444-2 Table M.25), at 10, 12 or 16 bits.
	ColorSpaceESRGB // 14

	// ColorSpaceROMMRGB is ROMM-RGB/ProPhoto RGB (enumcs 21), per ISO
	// 22028-2. Decode refuses to convert it: ISO 22028-2 was not to be had,
	// and the conversion needs an adaptation from its D50 white to sRGB's D65.
	// DecodeFloat returns its stored samples.
	ColorSpaceROMMRGB // 15

	// ColorSpaceYPbPr60 is YPbPr for 1125/60 systems (enumcs 22): ITU-R
	// BT.709-3's 1125/60 matrix in its video range. Decode converts it at 8
	// and 10 bits, the depths BT.709-3 defines, and refuses it at others and
	// with fewer than three components.
	ColorSpaceYPbPr60 // 16

	// ColorSpaceYPbPr50 is YPbPr for 1250/50 systems (enumcs 23): ITU-R
	// BT.709-3's 1250/50 encoding, BT.601's luma, in its video range. Decode
	// converts it at 8 bits, the one depth BT.709-3 defines for 1250/50, and
	// refuses it at others and with fewer than three components.
	ColorSpaceYPbPr50 // 17

	// ColorSpaceYCbCr1 is YCbCr(1) (enumcs 1), video-range YCbCr that
	// ISO/IEC 15444-2 Table M.25 bases on ITU-R BT.709-4 and gives BT.601-5's
	// matrix. Decode refuses to convert it, since the text does not settle
	// which luma it has; DecodeFloat returns its stored samples, and so does
	// DecodeConfig with Config.MatchOpenJPEG where it does not read the
	// channels by their shape. Until it had this constant a file with 1 was
	// reported as ColorSpaceSYCC.
	ColorSpaceYCbCr1 // 18
)

// Config holds the decoding configuration.
type Config struct {
	// DecodeArea limits the decode to a region, in full-resolution image
	// coordinates. Nil decodes all of the image. An area partly outside the
	// image is clipped to it. One that holds no sample is refused with an
	// error: an area outside the image, an empty one, or, with
	// ReduceResolution, one so small that it falls between the samples of the
	// resolution asked for.
	//
	// The coordinates are counted from the image's own top left sample, in
	// samples of the reference grid: (0, 0) is the first sample of the image
	// wherever the codestream places it (XOsiz, YOsiz), and a component
	// subsampled by two has one sample for every two columns of the region.
	// opj_decompress -d counts from the reference grid's origin instead, so
	// the two differ by the image's offset.
	//
	// The returned image covers the region and is allocated for it. What the
	// decode builds on the way is the tiles the region reaches, one at a time
	// and each of them whole, at the resolution asked for: a small region of
	// an image in one tile costs the memory of the image, and of one in tiles
	// the memory of a tile. The tiles reached may have 2^28 samples between
	// them, and a region that reaches more is refused, whatever the size of the
	// image.
	//
	// Precincts that fall outside the region are not entropy-decoded. Their
	// packets are still read, to find the ones after them, and so are those of
	// the tiles outside it, so that damage there is refused or reported as in
	// any decode. PacketIndex.PacketsForRegion takes the same rectangle and
	// says which packets are enough to decode it, for a caller that fetches
	// them by their ranges.
	DecodeArea *image.Rectangle

	// ReduceResolution specifies the number of resolution levels to skip.
	// 0 means full resolution, 1 means half resolution, etc. A file has as many
	// to skip as it has decomposition levels, one less than its resolutions,
	// and a decode that asks for more is refused with an error that gives the
	// number. An encode with HighThroughput writes fewer resolutions than
	// Options.NumResolutions for an image or tile too small to carry them.
	//
	// The decode builds the image at the reduced size, so each level brings
	// an image four times as large under the limit of 2^28 samples: one of
	// 65536x65536 is decoded from 2 on.
	//
	// Of a JP2 file with a palette, Decode's image is not a reduced picture. The
	// wavelet averages the indices, and the average of two indices is not that of
	// their colors: it can be the index of an unrelated one. OpenJPEG's is the
	// same. For a smaller picture, decode the whole and scale its colors. An
	// index that comes out past the last entry takes the last, with no error, as
	// in OpenJPEG.
	ReduceResolution int

	// QualityLayers specifies the number of quality layers to decode.
	// 0 means all layers. Fewer than the file has make the indices of a palette
	// approximate, and they are read as ReduceResolution says.
	QualityLayers int

	// Tolerance says whether the decode refuses input that is not what the
	// standard allows, such as a codestream cut short (ErrTruncated), or
	// decodes what it can of it. The zero value is the package default; see
	// SetDefaultTolerance.
	Tolerance Tolerance

	// Report, when not nil, is emptied when the decode starts and then lists
	// what a tolerant decode went past. A Config with a Report is not for two
	// decodes at once.
	Report *Report

	// MatchOpenJPEG has the decode return the samples opj_decompress 2.5.4
	// writes, in the cases listed, where this package converts a colorspace
	// otherwise or refuses the file. Without it a decode follows the standards.
	//
	// What the option converts it computes as OpenJPEG 2.5.4's source is
	// written: with its coefficients and in its floating-point types, each
	// product and each sum rounded by itself in the order written, and cut
	// toward zero where it cuts. Of a file coded without loss the samples
	// are exactly those of that source evaluated as it is written, and they
	// are the same on every platform. They were compared, at 8, 12 and 16
	// bits, with the pictures of OpenJPEG 2.5.4 compiled by clang for arm64
	// with -ffp-contract=off, which evaluates it so.
	//
	// It converts channels of up to 30 bits. At 31 the int OpenJPEG
	// computes in does not hold the sums of either conversion and C defines
	// no result, so there is nothing to match: the decode is refused with an
	// error that wraps ErrUnsupportedFeature and says so.
	//
	// A build of OpenJPEG may differ from them by one count, in a sample
	// whose exact value is within the rounding error of the place where the
	// cut falls. A compiler need not evaluate the source as it is written.
	// It may fuse a product into the sum that takes it, as clang's and
	// gcc's for arm64 do unless told not to, and gcc may add the terms in
	// another order under the -ffast-math that OpenJPEG's Release
	// configuration gives it. Either moves the value that is cut by no more
	// than the rounding of its operations, and so changes the sample only
	// where that value was as near as that to a whole number. For sYCC,
	// whose arithmetic is in doubles, that is the green of 131 of the
	// 65,536 pairs of Cb and Cr at 8 bits, and a build that fuses is a
	// count away in 14 of them. For e-sYCC it is in floats, whose rounding
	// is up to 0.0001 of a count at 8 bits and 0.024 at 16, so the deeper
	// the samples the more of them are that near a cut.
	//
	// Of a file coded with loss, by the 9-7 wavelet, the image is that
	// conversion of this package's components, which are not always
	// OpenJPEG's: the two round the wavelet's results apart in some
	// samples, and a conversion makes more of a difference, a count of Cb
	// being 1.772 of blue. A sample of the image may then be several counts
	// from opj_decompress's.
	//
	// The cases are, by the colr box's EnumCS:
	//
	//   - e-sYCC (24) is converted with sYCC's matrix, as OpenJPEG's
	//     color_esycc_to_rgb does, where PIMA 7667:2001 Annex B, which ISO/IEC
	//     15444-2 names for e-sYCC, has the chroma halved.
	//   - sYCC (18) is converted to RGB with the coefficients of OpenJPEG's
	//     sycc_to_rgb, 1.402, 0.344, 0.714 and 1.772 at every depth, and a
	//     fourth channel on the grid of the first is left as it is. Decode
	//     returns three components of 8 bits as their Y, Cb and Cr in an
	//     *image.YCbCr or *image.NYCbCrA, and converts any other as IEC
	//     61966-2-1 has it, to six places above 8 bits. Of the same Y, Cb
	//     and Cr that is no more than one count from OpenJPEG's up to 12
	//     bits, 2 at 13 bits, 3 at 14, 5 at 15 and 8 at 16.
	//   - Bi-level (0), YCbCr(2) (3), YCbCr(3) (4), CMY (11), e-sRGB (20),
	//     YPbPr(1125/60) (22) and YPbPr(1250/50) (23) are returned as stored,
	//     not converted, and e-sRGB at any depth.
	//   - YCbCr(1) (1), PhotoYCC (9), CIEJab (19), ROMM-RGB (21) and scRGB in
	//     color and in gray (25, 26) are returned as stored, not refused.
	//   - A file of one, three or four channels that are not as many as its
	//     colorspace has colors, and a bi-level one (0 or 15) of more than one
	//     bit, are returned as stored, not refused.
	//
	// And by its METH: a box of method 3 or 5 in a file of brand jph or jpx is ignored,
	// as OpenJPEG ignores it, where Decode uses it. The next box is used, and
	// with none the file names no colorspace.
	//
	// And by its palette: an index past the last entry takes the last, in a whole
	// decode too, where Decode refuses the file.
	//
	// And before the colorspace or the method, by the shape of the channels,
	// whatever the file says of their color. Three channels of which the
	// first has a sample at every pixel and the second and third are
	// subsampled by two across, and by one or two down, are 4:2:2 or 4:2:0:
	// a luma and two color differences to opj_decompress, which converts
	// them as it converts a file labeled sYCC.
	// So does the option, with the same function: under each label of the
	// list, e-sYCC among them, under sRGB (16) and gray (17), under a number
	// that names nothing, and with no box; with the channels in the order a
	// channel definition box gives them, and through a palette. Without the
	// option a decode believes the label.
	//
	// The option also gives each pixel the color differences opj_decompress
	// gives it, which are not always the ones over the pixel. opj_decompress
	// does not ask where a sample is. It goes through the luma a sample at a
	// time and through the color differences in the order they are stored,
	// a sample for two pixels and at 4:2:0 a row of them for two rows. It
	// begins by where the corner of the image is on the reference grid: at
	// an odd column, the first pixel of each row is converted with a Cb and
	// Cr of 0, the stored value and not the middle of the range, and at an
	// odd row of 4:2:0 so is the whole first row. Three things follow:
	//
	//   - An image whose offset is odd has that first column or row
	//     converted with a Cb and Cr of 0, where Decode gives a pixel in
	//     front of the first sample the nearest one.
	//   - A decode area is not that part of the image of the whole file.
	//     opj_decompress -d makes the area the image: the corner it asks is
	//     the area's, and it has only the samples at or past that corner.
	//     So an area that begins at an odd column or row of the reference
	//     grid has its own first column or row converted with a Cb and Cr
	//     of 0, and in the other rows of 4:2:0 its first pixel has the color
	//     differences of the pixel after it, though in the whole image each
	//     of those pixels has a sample over it. Without the option an area
	//     is always that part of the whole image.
	//   - At a reduced resolution opj_decompress asks the same corner, the
	//     one at full size, while the samples it goes through are on the
	//     grid of their own resolution. Where the image or the area has an
	//     offset, a pixel may then be converted with 0 that has a sample
	//     over it, or with the sample over its neighbor, or with one of an
	//     earlier row. Without the option each pixel has the sample over
	//     it, or the nearest.
	//
	// Three decodes of such channels the option does not make
	// opj_decompress's, which has no picture of the file there:
	//
	//   - A reduced resolution of 4:2:0 at which it reads more color
	//     difference samples than it decoded, and converts the last row
	//     with what is in memory after them. It does so only where the
	//     corner of the image or the area is at an even row of the reference
	//     grid and at an odd row of the reduced one and the rows are an odd
	//     number, and not for every such image. The decode is refused with
	//     an error that wraps ErrUnsupportedFeature and says this; without
	//     the option, at full size or of another area it is returned.
	//   - An area, or a reduced resolution, that holds no row or no column
	//     of the color differences. The option returns an image, converted
	//     with the sample over each pixel, or with the middle of the range
	//     where the resolution has no sample of them at all. opj_decompress
	//     writes nothing of it, or of some such areas of 4:2:0 one row that
	//     can go by the order of the tiles in the codestream; the option
	//     returns the same image either way and is not held to that row.
	//   - An area of a codestream of HT code-blocks. It is paired as an
	//     area of a Part 1 codestream is, by the same rule from the area's
	//     own corner, which does not ask which block coder the samples
	//     came from. It is not held to OpenJPEG's picture, because
	//     opj_decompress -d 2.5.4's own area of such a file is not a
	//     picture of the file: it returns the middle of the range for
	//     every sample of a tile the area holds only a part of.
	//
	// Under a restricted ICC profile (METH 2) the option converts such
	// channels in the same way, and opj_decompress goes on to apply the
	// profile to the RGB, which this package does not: the image is the one
	// the same channels give with no profile.
	//
	// Channels that are all subsampled, on one grid, opj_decompress takes
	// for sYCC where the file names sYCC, and three of them where the grid
	// is as far apart across as down whatever the file names or with no
	// file. It cannot convert them, says so, and writes the samples as they
	// are stored. So does the option return them, where Decode converts a
	// file that names sYCC or e-sYCC. The option does not change the size of
	// an image: this package's is the image's, each sample at the pixels it
	// covers, and opj_decompress's picture of such components has their
	// size.
	//
	// Channels subsampled in any other way are not read by their shape under
	// a label: opj_decompress returns the three components of 4:4:0, 4:1:1 or
	// 4:1:0 apart, which is no image to match, and the option goes by the
	// label there. Under sYCC it converts those as IEC 61966-2-1 has it,
	// there being no conversion of OpenJPEG's to match, and so it does where
	// a fourth channel is on another grid than the first, of which
	// opj_decompress writes four components apart.
	//
	// Channels that are not of one depth, a luma of 8 bits over color
	// differences of 10, are refused with the option as without it. No
	// image type of the standard library holds them, and opj_decompress
	// writes the three components of such a file apart, which is no image
	// to match. DecodeFloat returns each as it is.
	//
	// A file that names no colorspace, and with the option that is also one
	// whose boxes are all ignored, is read by the shape of its components as
	// Decode reads one (see Decode). Where they are a luma and two subsampled
	// color differences they are converted to RGB, as OpenJPEG converts them
	// at 4:2:0 and 4:2:2 and as IEC 61966-2-1 has it on any other grid, and
	// otherwise returned as stored. opj_decompress returns the three
	// components of any other grid apart, which is no image.
	//
	// Two things of OpenJPEG's the option does not reproduce. One is an ICC
	// profile. opj_decompress, as it is usually built, applies a restricted
	// profile (METH 2) through a color management library and writes other
	// samples than the file stores. This package has no color management:
	// with the option as without it the samples are the stored ones, or
	// those converted by the shape of the channels, and Metadata.ICCProfile
	// has the profile. The other is its inverse 9-7 wavelet, which scales
	// the high-pass samples by 1.625732422 where 2/K is 1.625786 (dwt.c,
	// which calls it a historic value). The deeper the samples the more
	// that tells, and above 12 bits its components of a 9-7 file can be
	// more than one count from this package's, and from OpenJPH's, before
	// any color is converted.
	//
	// It does not change CIELab (14), which is refused with it as without
	// it, whatever the shape of its channels: OpenJPEG as it is usually built
	// converts CIELab through a color management library, which this package
	// does not reproduce. Nor does it change CMYK (12) or YCCK (13): three
	// channels under either are refused, where opj_decompress converts 4:2:2
	// and 4:2:0 under them as under sRGB. A colorspace that is not
	// listed it changes only by that shape.
	//
	// It changes only the colors of Decode, DecodeConfig and
	// DecodeConfigCost; the other decodes convert no color and apply no palette. The standard
	// library's image.Decode has no way to set it, and follows the standards.
	MatchOpenJPEG bool
}

// PrecinctSize is one resolution's precinct partition, as base-2 exponents.
// {WidthExp: 7, HeightExp: 7} is a 128x128 precinct.
type PrecinctSize struct {
	WidthExp  uint8
	HeightExp uint8
}

// Options holds the encoding options.
//
// A field left at its zero value takes the default its comment gives. A value
// outside the range the comment gives is refused with an error that names the
// field, before anything is written, and so is any value of a field that is
// not implemented. Every field is checked, whether or not the others leave it
// a use.
type Options struct {
	// Format is FormatJ2K, a raw codestream, or FormatJP2. FormatJPX is not
	// written.
	Format Format

	// Profile is the profile the file is labeled with (Rsiz), which promises a
	// reader that it keeps to the limits of ISO/IEC 15444-1 A.10. It sets no
	// other option: a file that would not meet the profile is refused, with an
	// error that names the first requirement it misses. The limits on bit
	// rate, sampling rate and frame rate are not checked, since they depend on
	// a frame rate.
	//
	// It is a number of Table A.10, with the level in the low bits for a
	// broadcast or IMF profile. ProfileCinemaSLTE, the broadcast and the IMF
	// profiles can be met by an image of one component only, because they
	// want a tile-part for each component and tile-parts are not divided so;
	// for the same reason no file can meet the other cinema profiles, and they
	// are refused. So are ProfilePart2 and, with HighThroughput or in
	// EncodeFloat, every profile. 1 and 2 are Profile-0 and Profile-1, which
	// have no constant. What the file declares by itself is accepted and
	// changes nothing, so the Metadata.Profile of a file can be given to its
	// re-encode: 0x4000 for HT, 0xC200 for float or half samples with HT and
	// 0x8200 for half samples without.
	Profile Profile

	// Lossless specifies whether to use lossless compression.
	// If true, the 5-3 reversible wavelet transform is used.
	// If false, the 9-7 irreversible wavelet transform is used.
	Lossless bool

	// Quality specifies the compression quality, from 1 to 100.
	// Only used when Lossless is false. Zero means 100.
	//
	// Quality sets the largest difference between a decoded sample and the
	// source: at 100 an 8-bit image comes back exactly, and each ten points
	// down doubles the difference allowed. At other bit depths it is in
	// proportion to the range of a sample, but never under half a count, since
	// half a count is already exact.
	// The encoder measures the error its quantization causes and makes the
	// file about as small as that allows, so a lower Quality gives a smaller
	// file.
	//
	// In counts, before the decoder rounds to an integer, the difference
	// allowed at 8 bits is 0.5 at 100, 2.8 at 75, 16 at 50 and 128 at 20,
	// which is half the range. At 16 bits it is 256 times as much: 128 counts
	// of 65535 at 100, and 724 at 75. A 16-bit image is therefore not exact at
	// any Quality.
	//
	// Under 8 bits the difference allowed is down to half a count at a Quality
	// ten points lower for each bit: 90 at 7 bits, 60 at 4 and 30 at 1. That
	// Quality and every one above it write the same file, which comes back
	// exactly. The Lossless file of the photograph measured was 38 to 51%
	// smaller than that one at 1 to 7 bits.
	//
	// Use Lossless for an exact image. It is exact at every depth, and above
	// about Quality 80 a Lossless file of an 8-bit image is also the smaller
	// one: on the photographs and noise measured the two were the same size at
	// Quality 80 to 84, and at 100 the Lossless file was 17 to 43% smaller. A
	// smooth synthetic image was the same size at 92 to 94. The 16-bit
	// photograph measured was smaller at every Quality than with Lossless.
	//
	// The difference is in the samples the file stores. Of an *image.YCbCr
	// stored as its planes (see Encode) those are Y, Cb and Cr, each held to
	// it, and not the red, green and blue a viewer makes of them.
	//
	// The difference is held for three decoders: this package, OpenJPH and
	// OpenJPEG 2.5.4. No other has been measured. One that puts a coefficient in
	// the middle of its quantization step and inverts the 9-7 wavelet as the
	// standard has it, as the first two do, has 1/8192 of the range to spare for
	// its arithmetic.
	//
	// OpenJPEG scales part of the wavelet by a constant that is not the
	// standard's. What that does to each sample is worked out for the image being
	// encoded and allowed for, at any number of levels. Two smaller things are
	// measured and not proven. One is what its 32-bit arithmetic adds, which
	// differs between builds: the most found, replaying its operations, was 0.077
	// counts at 16 bits, and 0.5 is left for it. The other, past five levels only,
	// is what the constant does to the error of quantization: for each level, the
	// most found in a sample of tile sizes was 7.26 times 1/30000 of the
	// difference allowed, and 8 times is left for it.
	//
	// Two limits can widen the steps past what was asked at deep decompositions:
	// the five-bit QCD exponent field, and the 30 bit-plane ceiling the block
	// coder imposes.
	Quality int

	// CompressionRatio is not implemented: any value but 0 is refused. Quality
	// sets how far a lossy file is compressed.
	CompressionRatio float64

	// NumResolutions is the number of resolution levels, one more than the
	// number of decomposition levels, from 1 to 33. Zero means 6.
	//
	// With HighThroughput it is a maximum: the file has no more levels than
	// halve the largest tile down to one row or column, which for 16x16 is 5.
	NumResolutions int

	// CodeBlockSize is the code-block width and height as base-2 exponents,
	// each from 2 to 10 and together at most 12, which is 4096 samples. Zero
	// means 6, for 64 samples.
	//
	// HT code-blocks are sized by HTBlockWidth and HTBlockHeight instead, so
	// it has no effect with HighThroughput or in EncodeFloat.
	CodeBlockSize image.Point

	// PrecinctSize is not implemented: a list with anything in it is refused.
	// PrecinctSizes sets the precincts.
	PrecinctSize []image.Point

	// ProgressionOrder specifies the packet ordering.
	ProgressionOrder ProgressionOrder

	// NumLayers is the number of quality layers, from 1 to 65535. Zero means 1.
	NumLayers int

	// TileSize is the tile width and height, each from 1 to 2^31-1. Zero means
	// the image's own width or height. The image may have at most 65535 tiles.
	TileSize image.Point

	// TileOffset is not implemented: anything but the zero point is refused.
	// The tile grid starts at the origin.
	TileOffset image.Point

	// ImageOffset is not implemented: anything but the zero point is refused.
	// The image starts at the origin of the reference grid.
	ImageOffset image.Point

	// ColorSpace specifies the color space a JP2 file is labeled with. The
	// samples are stored as given, not converted. ColorSpaceUnspecified and
	// ColorSpaceUnknown label an image by its channels: gray, sRGB, CMYK for
	// an *image.CMYK, or sYCC for the planes of an *image.YCbCr. FormatJ2K
	// has no label, and takes from this only whether to use the color
	// transform.
	//
	// An *image.YCbCr or *image.NYCbCrA is the one image this chooses the
	// samples of: its planes with no label or ColorSpaceSYCC, and the RGB of
	// its colors with ColorSpaceSRGB (see Encode).
	//
	// The color transform of ISO/IEC 15444-1 Annex G is for red, green and
	// blue: "If a multiple component transform is specified within the
	// codestream, the image must be in an RGB colourspace" (ITU-T T.800
	// I.5.3.6). It is applied with no label and with the RGB colorspaces,
	// ColorSpaceSRGB, ColorSpaceESRGB and ColorSpaceROMMRGB, and left out
	// under every other value, in FormatJ2K as in FormatJP2. Where ColorSpace
	// says the three colors are a luma and two color differences already,
	// the transform would mix them again: on the photographs measured a file
	// under ColorSpaceSYCC, ColorSpaceEYCC, ColorSpaceYCbCr2,
	// ColorSpaceYCbCr3, ColorSpaceYPbPr60 or ColorSpaceYPbPr50 was 4 to 33%
	// smaller without it with Lossless, and 13 to 54% smaller at Quality 75.
	// Under ColorSpaceCMY it is the standard that leaves it out and not the
	// size: the photograph measured was 15% larger without it with Lossless
	// and 41% larger at Quality 75. To have the transform on such samples in
	// a raw codestream, which carries no label, name none. Nor is it applied
	// to the inks of an *image.CMYK, or to the planes of an *image.YCbCr. It
	// is applied to the RGB Encode makes of an *image.YCbCr, which in
	// FormatJ2K it makes whatever is asked here. DisableColorTransform leaves
	// it out in every case.
	//
	// A label the image does not fit is refused, and so is one Decode would
	// refuse to read:
	//
	//   - ColorSpaceGray is for one component, and ColorSpaceBilevel for one
	//     of one bit (Precision 1);
	//   - ColorSpaceCMYK is for an *image.CMYK, which takes no other;
	//   - an *image.YCbCr or *image.NYCbCrA takes ColorSpaceSYCC, at 8 bits,
	//     and ColorSpaceSRGB, and no other: its planes are sYCC's and the RGB
	//     of its colors sRGB's, and a file of either under another label
	//     would say what it does not hold;
	//   - ColorSpaceSRGB, ColorSpaceSYCC, ColorSpaceEYCC, ColorSpaceYCbCr2 and
	//     ColorSpaceCMY are for three colors, with or without an alpha;
	//   - so are ColorSpaceESRGB, at 10, 12 or 16 bits, ColorSpaceYCbCr3 and
	//     ColorSpaceYPbPr60, at 8 or 10, and ColorSpaceYPbPr50, at 8;
	//   - ColorSpaceYCbCr1, ColorSpacePhotoYCC, ColorSpaceYCCK,
	//     ColorSpaceCIELab, ColorSpaceCIEJab and ColorSpaceROMMRGB are for
	//     none.
	//
	// All of them are for unsigned samples, so EncodeInt16, EncodeHalf and
	// EncodeFloat refuse every label that is asked for.
	ColorSpace ColorSpace

	// ICCProfile is not implemented: a profile with anything in it is refused.
	// ColorSpace labels the file.
	ICCProfile []byte

	// Comment is a comment to store in the file, in UTF-8. Text that ISO/IEC
	// 8859-15 can hold is stored in it and labeled so, and any other as UTF-8
	// labeled as binary data, since the format has no label for UTF-8. It
	// takes at most 65531 bytes as stored; a longer one, or one that is not
	// valid UTF-8, is refused.
	Comment string

	// EnableSOP enables Start of Packet markers.
	EnableSOP bool

	// EnableEPH enables End of Packet Header markers.
	EnableEPH bool

	// ComponentSubsampling gives each component's XRsiz and YRsiz, the factors
	// by which its grid is coarser than the image's reference grid. One entry
	// per component, each factor from 1 to 255; zero means 1, and an empty list
	// leaves every component at full resolution.
	//
	// {{1,1},{2,2},{2,2}} is 4:2:0 and {{1,1},{2,1},{2,1}} is 4:2:2. The
	// samples of a subsampled component are taken by decimation — every
	// XRsiz-th column of every YRsiz-th row — rather than by averaging, because
	// the format specifies no filter and decimation is the one choice a
	// decoder can invert exactly.
	//
	// With RPCL or PCRL every factor must be a power of two, as ISO/IEC 15444-1
	// B.12.1.3 and B.12.1.4 require.
	//
	// The color transform needs the first three components on one grid, so it
	// is not applied when the factors of those three differ.
	//
	// An *image.YCbCr or *image.NYCbCrA stored as its planes (see Encode) is
	// on its own grid with an empty list, the one its SubsampleRatio gives.
	// Factors given here are used instead, as for any other image: its chroma
	// at every pixel, decimated by them.
	//
	// EncodeFloat and EncodeHalf do not subsample, and refuse any factor but 1.
	ComponentSubsampling []image.Point

	// WritePacketLengths writes the packet length markers: PLT in the header of
	// every tile-part that holds packets, and TLM in the main header.
	//
	// They change nothing about the image. What they change is the cost of
	// finding a packet: without them a reader learns where packet N begins
	// only by parsing packets 0 to N-1, which over a network is a chain of
	// small dependent round trips. With them the offsets follow by summation
	// from a few kilobytes near the front of the file, so a rolling prefetch
	// across a frame sequence becomes one ranged read per frame.
	//
	// The cost is a few bytes per packet, and any conforming decoder that does
	// not want them skips both markers.
	WritePacketLengths bool

	// WriteTilePartLengths writes the TLM marker in the main header: every
	// tile-part's tile index and length, in the order they appear. It is
	// OpenJPH's "-tlm_marker". WritePacketLengths implies it.
	//
	// Set alone, it gives a reader the tile-part map without the PLT segments,
	// which cost a few bytes per packet and which a reader that only wants to
	// find tile-parts never opens. With TilePartsPerResolution that map is
	// where each resolution ends, which is all the DICOM HTJ2K Lossless RPCL
	// transfer syntax asks of TLM.
	WriteTilePartLengths bool

	// TilePartsPerResolution writes each tile as one tile-part per resolution
	// level, lowest first, instead of a single tile-part. It is OpenJPH's
	// "-tileparts R".
	//
	// A tile-part boundary is the one place in a codestream a reader can find
	// without parsing packets, so this is what makes the resolutions
	// addressable: with WritePacketLengths also set, the TLM marker in the main
	// header lists every tile-part's length, and the byte offset at which each
	// resolution ends follows by summation from the main header alone.
	// DICOM's HTJ2K Lossless RPCL transfer syntax (1.2.840.10008.1.2.4.202)
	// relies on TLM marking those breakpoints.
	//
	// Tile-part k of a tile always holds resolution k. A small tile can have
	// no samples at its lowest resolutions; those get an empty tile-part, so
	// every tile has as many of them as the file has resolution levels, which
	// with HighThroughput can be fewer than NumResolutions.
	//
	// For an image of one tile, a prefix of the codestream ending on one of
	// those offsets decodes to the whole image at that resolution. With
	// several tiles the tile-parts are written tile by tile, so each tile's
	// resolutions are addressable but a prefix of the file holds whole tiles
	// rather than the whole image at a lower resolution.
	//
	// The resolutions must arrive contiguously, so the progression order must
	// be RPCL or RLCP, or LRCP with a single quality layer; any other
	// combination is refused rather than written as something else.
	TilePartsPerResolution bool

	// PrecinctSizes gives the precinct partition, one entry per resolution
	// from the lowest upward, as base-2 exponents of width and height. A
	// shorter list repeats its last entry for the resolutions above it, and an
	// empty list writes the maximal precinct, which is one packet per
	// resolution and what the format assumes when Scod bit 0 is clear.
	//
	// Precincts are what make a codestream spatially addressable: without them
	// a resolution is one packet covering the whole image, so a region of
	// interest cannot be located without decoding everything. With them each
	// packet covers one rectangle, and a packet index resolves a viewport to
	// byte ranges.
	//
	// Each exponent is from 1 to 15, or 0 at the lowest resolution, and the
	// list is no longer than NumResolutions. A precinct smaller than the code-block clips the code-block
	// partition to it, which is legal and is how small precincts behave.
	PrecinctSizes []PrecinctSize

	// Precision overrides the bit depth Encode codes an image at, from 1 to 16.
	// Zero means the image's own, 8 or 16.
	//
	// EncodeInt16 takes the depth from Int16Image.BitDepth, and EncodeFloat and
	// EncodeHalf store samples at their own width; all three refuse any value
	// but 0.
	//
	// A depth below the image's keeps the top bits of each sample, v >> (n -
	// p). That is the inverse of the scaling Decode applies to a file of that
	// depth, so an image Decode returned, encoded at the depth
	// DecodeMetadata reports for the file, holds the file's samples again. A
	// depth above the image's scales each sample by (2^p - 1) / (2^n - 1),
	// truncated.
	Precision int

	// HighThroughput codes the image with the HT block coder of ISO/IEC
	// 15444-15 (HTJ2K) in place of the MQ coder of Part 1. It is much faster
	// to encode and decode, and the file is somewhat larger. EncodeFloat
	// always uses it, whatever this says.
	HighThroughput bool

	// HTBlockWidth and HTBlockHeight are the size of an HT code-block in
	// samples: each a power of two from 4 to 1024, and at most 4096 samples
	// together. Zero means 64. They have an effect with HighThroughput, and
	// always in EncodeFloat.
	HTBlockWidth int

	// HTBlockHeight is the height of an HT code-block; see HTBlockWidth.
	HTBlockHeight int

	// DisableColorTransform leaves out the color transform of ISO/IEC 15444-1
	// Annex G, in every Encode function and with every Profile.
	//
	// The transform is applied to the first three components where they are
	// on one grid, the reversible one with Lossless and the irreversible one
	// without. It takes red, green and blue apart into a luma and two color
	// differences, which makes a file of those three smaller. Components that
	// are something else it makes larger: luma and chroma, or three planes
	// that have nothing to do with each other.
	//
	// False leaves the choice to ColorSpace: the transform is applied where
	// that names no colorspace or an RGB one, and left out under every other
	// (see ColorSpace), for the inks of an *image.CMYK and for the planes of
	// an *image.YCbCr. True leaves it out whatever ColorSpace says.
	DisableColorTransform bool
}

// DefaultOptions returns the default encoding options.
func DefaultOptions() *Options {
	return &Options{
		Format:           FormatJP2,
		Profile:          ProfileNone,
		Lossless:         false,
		Quality:          75,
		NumResolutions:   6,
		CodeBlockSize:    image.Point{6, 6}, // 64x64
		ProgressionOrder: LRCP,
		NumLayers:        1,
	}
}

// Decode reads a JPEG 2000 image from r and returns it as an image.Image.
//
// A codestream that uses a part of the standard this decoder does not
// implement is refused with an error that wraps ErrUnsupportedFeature and
// names the feature; so are components of different precisions, which an
// image.Image cannot hold and DecodeFloat returns as they are, and signed
// components, whose negative samples it has no place for: DecodeInt16 returns
// those of up to 16 bits as they are, and DecodeFloat those of up to 24. The
// refusal of a feature holds for every Decode function in this package. Samples
// deeper than 31 bits are refused as well, and no function here returns
// integers that deep; those of 17 to 31 are scaled to 16.
//
// A JPX file may hold several images. One that lists jp2 or jph as compatible
// in its file type box is read as that format reads it: the first codestream
// is returned and nothing says that there are more. By listing it the file's
// writer declares that a valid reading, and ITU-T T.800 I.5.2 requires a
// reader to take it. A JPX file that lists neither is refused unless its boxes
// describe a single image.
//
// The image of a JP2 file is what its header boxes say the components are
// (ITU-T T.800 I.5.3): a palette is applied, the channels are put in the order
// the channel definition box gives, and an opacity that box calls straight
// is returned as an *image.NRGBA or *image.NRGBA64, a premultiplied one as an
// *image.RGBA or *image.RGBA64. A fourth channel with no channel definition
// box is returned as premultiplied. A CMYK file of 8 bits is returned as an
// *image.CMYK holding its samples. A file labeled sYCC whose three colors are
// unsigned components of 8 bits, the luma at every sample of the image and
// the two color differences on one grid, is returned as an *image.YCbCr
// holding its samples, and with a straight opacity as an *image.NYCbCrA. It
// has the file's subsampling where that is a ratio the type has and the
// type's grid holds each sample where the file has it; where it is not, or an
// image offset, a reduced resolution or a decode area puts the corner of the
// image between two samples, it is 4:4:4 with each sample at the pixels it
// covers. The color of a pixel is then what package image makes of its Y, Cb
// and Cr, color.YCbCrToRGB. An sYCC file of any other shape is converted to
// RGB. With Config.MatchOpenJPEG every one is, as OpenJPEG converts it
// where it does, but one whose components are all subsampled alike, which is
// returned as stored. What those boxes describe that no image
// type of the standard library holds is refused with an error that wraps
// ErrUnsupportedFeature, and a malformed box with an error that names it. So is a file
// with a sample that is no index of its palette, as a lossy encode of the indices can leave;
// Tolerant and Config.MatchOpenJPEG read one, and a decode at a reduced size or of fewer
// layers does not refuse it. So is a
// file of one, three or four channels that are not as many as the colors of the
// colorspace it is labeled with, but for one gray component labeled sRGB, which is returned as
// gray.
//
// A file that names no colorspace, as a codestream with no file around it
// names none, is read by the shape of its components. Three components of one
// size are red, green and blue. Exactly three of which the first has a sample
// at every pixel and the second and third are subsampled alike are a luma and
// two color differences, and are read as a file labeled sYCC is, to the same
// types: that is how a luma and its color differences are stored, as in 4:2:0,
// and not how red, green and blue are, and OpenJPEG reads such a codestream so.
// Anything else is returned as stored. Metadata.ColorSpace is
// ColorSpaceUnspecified for all of them. A file that names a colorspace is
// believed, whatever the shape of its components; Config.MatchOpenJPEG goes
// by the shape at 4:2:2 and 4:2:0, and where all three are subsampled alike,
// as OpenJPEG does.
//
// A file of brand jph or jpx may give its color by code points of ITU-T H.273
// (METH 5 of the color specification box). Decode converts when the matrix is
// 1, 4, 5, 6, 7 or 9, the image has three color components and they are of 8 bits or
// more; in every other case the samples are returned as stored. Either way
// the colorspace is ColorSpaceUnknown and the code points are in
// Metadata.CodePoints. The conversion is from YCbCr in full or narrow range to
// full-range R'G'B' in the primaries and transfer characteristics the box
// names, not to sRGB. The samples of a file whose color is given by an ICC
// profile are returned as stored.
//
// The functions that return components, DecodeFloat, DecodeInt16 and
// DecodeHalf, return the codestream's and read none of these boxes.
//
// A codestream cut short, one that ends before its own markers say it does,
// is refused with an error that wraps ErrTruncated, unless the decode is
// tolerant: see Tolerance and SetDefaultTolerance. So is it by every Decode
// function in this package.
//
// What a decode builds follows what it is given. The planes it returns may
// hold 2^28 samples in all, and more is refused with an error that says so.
// Config.ReduceResolution brings a larger image under it, and so does
// Config.DecodeArea where the image is in tiles: for an area the limit is on
// the tiles it reaches, each counted whole, at the resolution decoded.
// The precincts a header describes are set up as their packets are read, so
// a header with little behind it costs little more than those planes. A
// tile is set up when it has data, every resolution of every component of
// it, and a codestream with fewer bytes than its headers describe packets,
// which is one that was cut short or is not a codestream, is refused when
// its tiles have more than 2^19 of those between them.
func Decode(r io.Reader) (image.Image, error) {
	return DecodeConfig(r, nil)
}

// DecodeCost reports what a decode spent: the bytes of code-block data it
// entropy-decoded, and the bytes it skipped because a decode area excluded
// them. Both are zero for a decode with no area.
//
// It exists so "a region costs less than the whole" is a measurement rather
// than a claim.
type DecodeCost struct {
	Decoded int
	Skipped int
	// Resyncs is how many times the decoder lost its place among a tile's
	// packets and found it again by an SOP marker segment: after a packet
	// that could not be read, or one read past the next segment, or at a
	// segment carrying the number of another packet than the one expected.
	// Each time is also an entry in Config.Report, and only a tolerant decode
	// goes on: by default the first is an error (ErrTruncated).
	// Zero for an undamaged stream, whether every packet has a segment, some
	// have or none has, and zero for any stream without SOP markers, where
	// there is nothing to go by.
	Resyncs int
}

// cost is what the decode spent, for every way a decode reports it.
func (d *decoder) cost() DecodeCost {
	return DecodeCost{Decoded: d.regionBytes, Skipped: d.skippedBytes, Resyncs: d.resyncs}
}

// DecodeConfigCost decodes with the given configuration and reports what the
// decode cost, for callers measuring the saving a region buys.
func DecodeConfigCost(r io.Reader, cfg *Config) (image.Image, DecodeCost, error) {
	d := newDecoderConfig(r, cfg)
	img, err := d.decode(cfg)
	return img, d.cost(), err
}

// DecodeConfig decodes a JPEG 2000 image with the specified configuration.
func DecodeConfig(r io.Reader, cfg *Config) (image.Image, error) {
	d := newDecoderConfig(r, cfg)
	return d.decode(cfg)
}

// Encode writes the image m to w in JPEG 2000 format with the given options.
//
// The samples are taken at the depth and with the channels the image has, by
// its color model:
//
//   - gray of 8 or 16 bits is one component of that depth;
//   - RGBA, NRGBA and Alpha of 8 or 16 bits are four, an Alpha being white
//     premultiplied by it;
//   - CMYK is its four inks, in a JP2 file labeled CMYK. FormatJ2K, which has
//     no label, is refused;
//   - YCbCr is its Y, Cb and Cr in a JP2 file, three components of 8 bits
//     labeled sYCC, and NYCbCrA those and its straight alpha. The chroma of
//     an *image.YCbCr or *image.NYCbCrA is stored once a sample, on the grid
//     of its SubsampleRatio, where the file's grid holds each sample at the
//     pixels Go reads it for, as it does when the rectangle begins at a
//     multiple of the ratio's factors that is not negative. Of any other,
//     such as a SubImage from an odd corner, the chroma is stored for every
//     pixel. Either way Lossless keeps every sample, and Decode returns the
//     file as an *image.YCbCr or *image.NYCbCrA with the color At gave for
//     each pixel;
//   - YCbCr is converted to RGB by color.YCbCrToRGB instead, the one
//     conversion made, where a file cannot say it holds Y, Cb and Cr of 8
//     bits or the caller asks for RGB: in FormatJ2K, which has no label,
//     under ColorSpaceSRGB, and with a Precision other than 8. Lossless
//     keeps that RGB exactly, which does not give the Y, Cb and Cr back;
//   - a palette is expanded to RGB, with an alpha if any of its entries is
//     not opaque.
//
// It is the color model that counts and not the Go type. An image of any other
// model, or with a color its model does not hold, is stored as what the RGBA
// method of its colors returns: in 8 bits if that holds every pixel exactly
// and the model keeps no more, and otherwise in 16; as one component if the
// model has only grays; and with an alpha if the model has a transparent
// color or a pixel is not opaque. The alpha is premultiplied, or straight
// where only that gives back the values of an NRGBA or NRGBA64 color. With
// Lossless, an image none of these holds exactly is refused.
//
// A nil or an empty image is refused, and so are one too large to hold, as
// an *image.Uniform is, an image of package image whose buffer does not
// hold every pixel of its rectangle, and an *image.Paletted with a pixel that has no
// entry in its palette.
//
// A JP2 file of an image with alpha carries a channel definition box that
// says which the alpha is, straight or premultiplied.
//
// A nil o means DefaultOptions. An option out of its range, an image with no
// samples, and one of more tiles than a file can number are refused before
// anything is written.
//
// An image of more than 2^28 samples over all its components is written, and
// Decode refuses to return one whole; see Decode.
func Encode(w io.Writer, m image.Image, o *Options) error {
	if o == nil {
		o = DefaultOptions()
	}
	if err := checkOptions(o, o.HighThroughput, false); err != nil {
		return err
	}
	if err := checkImage(m); err != nil {
		return err
	}
	e := newEncoder(w, m, o)
	return e.encode()
}

// EncodeFloat writes a FloatImage to w in JPEG 2000 format.
// Float encoding is always lossless (5/3 reversible wavelet).
// IEEE 754 float bits are reinterpreted as int32 and an NLT Type 3
// marker signals the codec to apply a sign-magnitude transform.
//
// The block coder is always the HT one, with code-blocks of o.HTBlockWidth by
// o.HTBlockHeight. o.Lossless and o.Quality do not apply; o.Precision and
// o.ComponentSubsampling, which would change the samples, are refused.
func EncodeFloat(w io.Writer, img *FloatImage, o *Options) error {
	if o == nil {
		o = DefaultOptions()
	}
	if err := checkOptions(o, true, true); err != nil {
		return err
	}
	// Copy before forcing Lossless, as EncodeHalf does: o belongs to the caller,
	// who may be sharing it with other encodes, some of them in flight.
	opts := *o
	opts.Lossless = true // float encoding is always lossless
	e := &encoder{
		w:        w,
		options:  &opts,
		floatImg: img,
	}
	return e.encodeFloat()
}

// EncodeHalf writes a HalfImage to w in JPEG 2000 format.
// Half encoding is always lossless (5/3 reversible wavelet): the IEEE 754
// binary16 bit patterns are reinterpreted as signed 16-bit samples and an NLT
// Type 3 marker with a 16-bit depth signals the decoder to apply the
// sign-magnitude transform at that width.
//
// o.Lossless and o.Quality do not apply; o.Precision and
// o.ComponentSubsampling, which would change the samples, are refused.
func EncodeHalf(w io.Writer, img *HalfImage, o *Options) error {
	if o == nil {
		o = DefaultOptions()
	}
	if err := checkOptions(o, o.HighThroughput, true); err != nil {
		return err
	}
	// Copy before forcing Lossless: o belongs to the caller, and reusing it for
	// a later Encode must not silently inherit a setting made here.
	opts := *o
	opts.Lossless = true // half encoding is always lossless
	e := &encoder{
		w:       w,
		options: &opts,
		halfImg: img,
	}
	return e.encodeHalf()
}

// EncodeInt16 writes an Int16Image to w in JPEG 2000 format, with every
// component declared signed at img.BitDepth bits: Ssiz 0x8F for 16, 0x8B for
// 12. It returns an error for a sample that does not fit that depth.
//
// The coding is always lossless (5/3 reversible wavelet), whatever o.Lossless
// says; o itself is not modified. o.Precision is refused if it is not 0, since
// the depth is img.BitDepth. Lossless refers to the coding:
// o.ComponentSubsampling still discards samples before it, as it does for any
// image.
func EncodeInt16(w io.Writer, img *Int16Image, o *Options) error {
	if o == nil {
		o = DefaultOptions()
	}
	if err := checkOptions(o, o.HighThroughput, false); err != nil {
		return err
	}
	if err := checkInt16Options(o); err != nil {
		return err
	}
	// Copy before forcing Lossless, as EncodeHalf does: o belongs to the
	// caller.
	opts := *o
	opts.Lossless = true
	e := &encoder{
		w:        w,
		options:  &opts,
		int16Img: img,
	}
	return e.encodeInt16()
}

// DecodeInt16 reads a JPEG 2000 image whose components are signed integers of
// at most 16 bits, such as one written by EncodeInt16, and returns the samples
// as they were coded, with BitDepth set to the precision the codestream
// declares. It returns an error for unsigned components, for components wider
// than 16 bits, and for half or float data (an NLT marker), rather than
// reinterpreting samples that are not signed integers.
//
// Decode, by contrast, returns an image.Image, whose types are unsigned, and
// refuses a file with a signed component.
func DecodeInt16(r io.Reader) (*Int16Image, error) {
	return DecodeInt16Config(r, nil)
}

// DecodeInt16Config decodes a signed integer JPEG 2000 image with the
// specified configuration.
func DecodeInt16Config(r io.Reader, cfg *Config) (*Int16Image, error) {
	d := newDecoderConfig(r, cfg)
	img, err := d.decodeInt16(cfg)
	if img != nil {
		img.Cost = d.cost()
	}
	return img, err
}

// DecodeHalf reads a JPEG 2000 image written by EncodeHalf and returns the
// exact binary16 bit patterns. It returns an error if the codestream does not
// carry 16-bit NLT Type 3 samples, rather than silently reinterpreting data
// that is not half float.
//
// Infinities and NaNs in a file are returned only by a full decode of a
// lossless file. An approximate one, which is any at a reduced resolution, from
// fewer quality layers, or of a lossy file or one with something missing,
// returns finite values: a sample that comes out past the largest is returned
// as 65504 or -65504.
func DecodeHalf(r io.Reader) (*HalfImage, error) {
	return DecodeHalfConfig(r, nil)
}

// DecodeHalfConfig decodes a half-float JPEG 2000 image with the specified
// configuration.
func DecodeHalfConfig(r io.Reader, cfg *Config) (*HalfImage, error) {
	d := newDecoderConfig(r, cfg)
	img, err := d.decodeHalf(cfg)
	if img != nil {
		img.Cost = d.cost()
	}
	return img, err
}

// DecodeFloat reads a JPEG 2000 image and returns it as a FloatImage,
// preserving float precision from the wavelet transform pipeline.
//
// float32 holds integers of up to 24 bits exactly, and a file with a deeper
// integer component is refused with an error that wraps ErrUnsupportedFeature,
// rather than returned with the low bits of its samples rounded off. Floating
// point samples (an NLT segment of type 3, of 16 or 32 bits) are returned as
// they are by a full decode of a lossless file, infinities and NaNs included.
// An approximate decode, which is any at a reduced resolution, from fewer
// quality layers, or of a lossy file or one with something missing, returns
// finite values: a sample that comes out past the largest its width has is
// returned as that value with its sign. An integer sample that a lossy file
// reconstructs outside its component's range is returned as the nearest value
// in it.
func DecodeFloat(r io.Reader) (*FloatImage, error) {
	return DecodeFloatConfig(r, nil)
}

// DecodeFloatConfig decodes a JPEG 2000 image with the specified configuration,
// returning a FloatImage that preserves float precision.
func DecodeFloatConfig(r io.Reader, cfg *Config) (*FloatImage, error) {
	d := newDecoderConfig(r, cfg)
	img, err := d.decodeFloat(cfg)
	if img != nil {
		img.Cost = d.cost()
	}
	return img, err
}

// DecodeMetadata reads only the header information without decoding the image.
// It reads the input as far as the main header and a buffer past it, so the start
// of a file that holds the headers whole is enough, of a JP2 file as of a raw
// codestream. A JPX file that does not list jp2 or jph as compatible is read to
// its end, since what follows its codestream may say that it is more than one
// image.
//
// It refuses a file whose image is not what its first codestream's header
// describes; see ErrUnsupportedFeature. Of a JPX file that lists jp2 or jph as
// compatible it describes the first codestream, which is what Decode returns.
func DecodeMetadata(r io.Reader) (*Metadata, error) {
	d := newDecoder(r)
	return d.readMetadata()
}

// Metadata contains image metadata extracted from the JPEG 2000 file.
type Metadata struct {
	// Format is the detected file format.
	Format Format

	// Width is the image width in pixels.
	Width int

	// Height is the image height in pixels.
	Height int

	// NumComponents is the number of color components.
	NumComponents int

	// BitsPerComponent is the bit depth for each component.
	BitsPerComponent []int

	// Signed indicates whether each component uses signed values.
	Signed []bool

	// ColorSpace is the detected color space.
	ColorSpace ColorSpace

	// Profile is the JPEG 2000 profile.
	Profile Profile

	// NumResolutions is the number of resolution levels, one more than the most
	// Config.ReduceResolution can leave out. Where components have different
	// numbers it is the least of them. It is that of the main header: a file
	// where a tile has another number is not decoded.
	NumResolutions int

	// NumQualityLayers is the number of quality layers.
	NumQualityLayers int

	// TileWidth is the tile width.
	TileWidth int

	// TileHeight is the tile height.
	TileHeight int

	// NumTilesX is the number of tiles horizontally.
	NumTilesX int

	// NumTilesY is the number of tiles vertically.
	NumTilesY int

	// ICCProfile is the embedded ICC color profile, if any.
	ICCProfile []byte

	// CodePoints is the color of a file of brand jph or jpx that gives it by the code
	// points of ITU-T H.273 (METH 5 of the color specification box), and nil
	// for any other file. ColorSpace is ColorSpaceUnknown then.
	CodePoints *ColorCodePoints

	// Comment is the comment of the main header, if any, as UTF-8: the last one
	// labeled as text, which is ISO/IEC 8859-15, or, where there is none, the
	// first one labeled as binary data whose bytes are valid UTF-8.
	Comment string
}

// ColorCodePoints is a color given by the code points of ITU-T H.273 (ISO/IEC
// 23091-2), as the file holds them. Matrix and FullRange describe the stored
// samples.
//
// Decode converts when the matrix is 1, 4, 5, 6, 7 or 9, the image has three color
// components and they are of 8 bits or more; in every other case the samples
// are returned as stored, with ColorSpaceUnknown and the code points in
// Metadata.CodePoints. ColorSpace is the same for both, and Converted says
// which it is. The color components are the image's, after a palette is
// applied. A converted image is full-range RGB of the same Primaries and
// Transfer. With Config.MatchOpenJPEG nothing is converted by code points.
//
// Matrix 0 is RGB, returned as stored and in the range FullRange says. Its
// channels are taken in the order of the file's channels, R, G and B (ISO/IEC
// 15444-1 Table I.18), and not in that of H.273, which names G, B and R as Y,
// Cb and Cr. No other writer's file was to hand to check that order against.
type ColorCodePoints struct {
	Primaries uint16 // ColourPrimaries: 1 for BT.709, 9 for BT.2020
	Transfer  uint16 // TransferCharacteristics: 13 for sRGB, 16 for PQ, 18 for HLG
	Matrix    uint16 // MatrixCoefficients: 0 for RGB, 1 for BT.709, 9 for BT.2020
	FullRange bool   // VideoFullRangeFlag

	// Converted reports whether Decode returns this file's samples converted
	// to RGB. It is false where Decode returns them as stored, and where it
	// refuses the file. It is of Decode without Config.MatchOpenJPEG, which
	// converts nothing by code points. DecodeFloat, DecodeInt16 and DecodeHalf
	// never convert.
	Converted bool
}

// init registers the JPEG 2000 format with the image package: JP2 files by
// their signature box and raw codestreams by SOC and SIZ. image.DecodeConfig
// gets decodeImageConfig for both.
func init() {
	image.RegisterFormat("jp2",
		"\x00\x00\x00\x0cjP  \r\n\x87\n",
		func(r io.Reader) (image.Image, error) {
			return Decode(r)
		},
		decodeImageConfig)

	image.RegisterFormat("j2k",
		"\xff\x4f\xff\x51",
		func(r io.Reader) (image.Image, error) {
			return Decode(r)
		},
		decodeImageConfig)
}

// decodeImageConfig is the function image.DecodeConfig calls for this format.
// The Config's ColorModel is that of the image Decode returns for the file,
// and a file Decode refuses because no image.Image holds its samples (a
// signed component, components of different precisions, a component count
// other than one, three or four) is refused with the same error. It reads
// the headers only. DecodeMetadata reports the dimensions of any file.
func decodeImageConfig(r io.Reader) (image.Config, error) {
	return newDecoder(r).imageConfig()
}
