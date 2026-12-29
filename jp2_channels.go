package jpeg2000

// What a JP2 file's palette, component mapping and channel definition boxes
// make of the codestream's components, for a decode that returns an
// image.Image (ITU-T T.800 I.5.3.4 to I.5.3.6).
//
// The components of the codestream are not yet the image. A palette box with
// its component mapping box turns a component of indices into as many
// channels as the palette has columns, and may pass other components through
// as they are. A channel definition box then says which channel is which
// color of the colorspace and which is an opacity, straight or premultiplied.
// OpenJPEG applies them in that order (opj_jp2_apply_pclr, then
// opj_jp2_apply_cdef), and so does this: palette, channel order, colorspace,
// and then the Go type that holds what the file says, which for an opacity is
// image.NRGBA where it is straight and image.RGBA where it is premultiplied.
//
// Until this file existed none of the three boxes was read. An indexed file
// came back as its indices in gray, channels stored in another order came back
// in that order, and a straight opacity came back as if premultiplied, each
// with a nil error. Whatever here cannot be applied as the file says is
// refused: a malformed box with an error that names it, and a combination no
// image type of the standard library holds with one that wraps
// ErrUnsupportedFeature.
//
// The entry points that return components (DecodeFloat, DecodeInt16,
// DecodeHalf) return the codestream's, and none of this applies to them.

import (
	"fmt"
	"image"
	"image/color"

	"github.com/mrjoshuak/go-jpeg2000/internal/box"
)

// channelSource is where one channel of the image comes from: a component of
// the codestream, as it is or through a column of the palette.
type channelSource struct {
	comp   int
	column int // the palette column, or -1 for the component as it is
}

// channelPlan is what a decode to an image.Image builds from the codestream's
// components. It is made before anything is decoded, so that what cannot be
// returned is refused before the work.
type channelPlan struct {
	// sources is the image's channels in the order the image holds them:
	// the colors in the order of the colorspace, then the opacity if any.
	sources []channelSource
	palette *box.PaletteBox
	// opacity is the channel definition's type for the opacity channel,
	// box.ChannelOpacity or box.ChannelPremultiplied, and 0 when the box
	// names none. A fourth channel of a file with no channel definition box
	// is returned as premultiplied, as it always has been, and is 0 here.
	opacity uint16
	// cmyk is a file whose colorspace is CMYK: its four channels are
	// returned as they are, in an image.CMYK.
	cmyk bool
	// colorSpace is the colorspace the channels are in, which the decode
	// converts them from: the one the file names, or sYCC where readAs goes
	// by the shape of a luma and two color differences.
	colorSpace ColorSpace
	// ycc is channels of sYCC that an image.YCbCr holds, or with a straight
	// opacity an image.NYCbCrA: they are returned as they are, not converted
	// (plansYCC).
	ycc bool
	// precision is the depth of every channel, which an image of the
	// standard library holds at one depth: a palette column's where the
	// channel comes through one, and its component's where it does not. Every
	// component a channel comes from is unsigned (checkImageComponents).
	precision int
}

// planChannels reads the three boxes against a codestream of numComp
// components, and refuses what cannot be returned as an image.Image, the
// components themselves included (checkImageComponents). It reads headers only,
// so Decode asks before the cut is looked at, and image.DecodeConfig asks the
// same. matchOpenJPEG is Config.MatchOpenJPEG, under which a colorspace
// OpenJPEG returns as stored is not refused, and channels OpenJPEG converts by
// their shape are read as it reads them (readAs).
func (d *decoder) planChannels(numComp int, matchOpenJPEG bool) (*channelPlan, error) {
	// Which components the channels come from, and through what, is known first:
	// it says which components have to be alike.
	sources, pal, err := d.mappedChannels(numComp)
	if err != nil {
		return nil, err
	}
	if err := checkImageComponents(d.header, sources); err != nil {
		return nil, err
	}
	// YCCK (EnumCS 13) is not among the colorspaces T.800 defines for a JP2
	// file (Table I.10), and OpenJPEG converts none: there is nothing to hold
	// a conversion to RGB to, and its four channels as they are would come
	// back with K as the alpha. Every decode to an image.Image comes here
	// first, so it is refused whatever its channels are, and with
	// Config.MatchOpenJPEG too: OpenJPEG returns the four components as
	// stored, and no image type holds them as what they are, image.CMYK
	// calling them C, M, Y and K and image.NRGBA making K an alpha.
	if d.getColorSpace() == ColorSpaceYCCK {
		return nil, unsupportedf("YCCK (EnumCS 13) as an image.Image, whose conversion to RGB neither " +
			"T.800 nor OpenJPEG defines")
	}
	order, colors, opacity, err := d.definedChannels(len(sources), matchOpenJPEG)
	if err != nil {
		return nil, err
	}
	p := &channelPlan{palette: pal, opacity: opacity, cmyk: d.getColorSpace() == ColorSpaceCMYK}
	for _, ch := range order {
		p.sources = append(p.sources, sources[ch])
	}
	p.colorSpace = d.readAs(p, matchOpenJPEG)
	if err := p.checkDepths(d); err != nil {
		return nil, err
	}
	if err := p.checkShape(colors, d.jp2Header != nil && len(d.jp2Header.ChannelDef) > 0); err != nil {
		return nil, err
	}
	// What the colorspace makes of a count of channels that no image holds is
	// not asked: the caller refuses the plan by checkCount.
	if p.checkCount() != nil {
		return p, nil
	}
	if err := d.checkBilevelDepth(p.precision, matchOpenJPEG); err != nil {
		return nil, err
	}
	if err := d.checkConversion(p, matchOpenJPEG); err != nil {
		return nil, err
	}
	p.ycc = d.plansYCC(p, matchOpenJPEG)
	return p, nil
}

// readAs returns the colorspace a plan's channels are in: the one the file
// names, and sYCC where they are a luma and two color differences by their
// shape and either the file names none (defect 190) or Config.MatchOpenJPEG
// asks for what OpenJPEG returns, which goes by the shape over what the file
// names (defect 193). It is the one place that reads channels as anything but
// what the file calls them, and planChannels keeps its answer in the plan,
// where every decode to an image.Image and image.DecodeConfig find it: the
// conversion to RGB (colorConversion) and the planes returned as they are
// (plansYCC) both follow from it, and with the option the conversion follows
// from openjpegSYCC, which this asks and which also says where OpenJPEG
// leaves the samples as stored. Metadata.ColorSpace does not: it says what
// the file names.
//
// A file names none where it is a codestream alone, and where its JP2 header
// box has no color specification box of a method its format defines (T.800
// I.5.3.3 requires one; such a file is read all the same). Three components of
// one size are then red, green and blue, as they always were. A second and a
// third that are subsampled alike under a first that is not are not: that is
// how a luma and its color differences are stored, as in 4:2:0, and not how
// red, green and blue are. Read as RGB, such a codestream came back in colors
// the picture never had, where OpenJPEG 2.5.4 returns the picture. This takes
// the shapes plansYCC takes of a labeled file, less the one where nothing is
// subsampled, whichever way the chroma is: three channels and no more, each a
// component as it is.
//
// A file that names a colorspace is believed over the shape of its components.
// opj_decompress is not of that mind. Of three channels whose second and third
// are subsampled by two across, and by one or two down, under a first that is
// not, it writes the image it writes of the same channels labeled sYCC,
// whatever colorspace the color specification box names but CIELab, and
// whether or not a palette is between the components and the channels. So the
// samples the option returned as stored were not OpenJPEG's: of
// testdata/oracle/sycc420.jp2 labeled sRGB, 282 of 288 were more than one
// away, by up to 246. With the option the answer is sYCC wherever
// opj_decompress converts the channels with its sycc_to_rgb (openjpegSYCC):
// for those two shapes, 4:2:2 and 4:2:0, whatever the file names; the three
// colorspaces the option does not change, CMYK, YCCK and CIELab, are refused
// all the same, each where it was. Of any other shape opj_decompress
// converts nothing by it, and the answer is the one given without the
// option.
func (d *decoder) readAs(p *channelPlan, matchOpenJPEG bool) ColorSpace {
	cs := d.getColorSpace()
	if matchOpenJPEG && d.openjpegSYCC(p) == openjpegConverts {
		return ColorSpaceSYCC
	}
	if len(p.sources) != 3 || !d.lumaAndChroma(p) {
		return cs
	}
	if dx, dy := subsampling(d.header, p.sources[1].comp); cs != ColorSpaceUnspecified || p.palette != nil || dx == 1 && dy == 1 {
		return cs
	}
	return ColorSpaceSYCC
}

// openjpegReading is what opj_decompress 2.5.4 makes of three channels it
// reads as sYCC.
type openjpegReading int

const (
	// openjpegByLabel: it does not read the channels as sYCC, or it reads
	// them so, converts nothing and writes three components apart, which is
	// no picture to match. Config.MatchOpenJPEG goes by the label.
	openjpegByLabel openjpegReading = iota
	// openjpegConverts: it converts them with its sycc_to_rgb.
	openjpegConverts
	// openjpegKeeps: it prints that it cannot convert them and writes the
	// stored samples as one picture.
	openjpegKeeps
)

// openjpegSYCC returns what opj_decompress 2.5.4 does with a plan's channels
// by the grids of the three, for Config.MatchOpenJPEG to do the same. It is
// taken from what the tool writes and prints of each shape under each label,
// and its source agrees (src/bin/jp2/opj_decompress.c, and color_sycc_to_rgb
// of src/bin/common/color.c).
//
// It reads the first three channels as sYCC where the file names sYCC (EnumCS
// 18), and three channels that are all there are whatever the file names,
// where the first is subsampled as much across as down, not at all included,
// and the second is subsampled across. Of those it converts three shapes:
// none subsampled, which only a file that names sYCC is, and a first that is
// not under a second and third subsampled by two across and by one or two
// down, 4:2:2 and 4:2:0. Of three on one subsampled grid it prints
// "color_sycc_to_rgb CAN NOT CONVERT" and writes one picture, of the stored
// samples. Of any other it prints the same and writes a file for each
// component; and so it writes, converted or not, where a fourth channel is
// on another grid than the first is, there being no one picture of
// components of two sizes.
func (d *decoder) openjpegSYCC(p *channelPlan) openjpegReading {
	n, named := len(p.sources), d.getColorSpace() == ColorSpaceSYCC
	if n < 3 || n > 3 && !named {
		return openjpegByLabel
	}
	g := make([][2]int, n)
	for i := range g {
		g[i][0], g[i][1] = subsampling(d.header, p.sources[i].comp)
	}
	if !named && (g[0][0] != g[0][1] || g[1][0] == 1) {
		return openjpegByLabel
	}
	for _, further := range g[3:] {
		if further != g[0] {
			return openjpegByLabel
		}
	}
	one, two := [2]int{1, 1}, [2]int{2, 1}
	switch {
	case g[1] != g[2]:
		return openjpegByLabel
	case g[0] == one && (g[1] == one || g[1] == two || g[1] == [2]int{2, 2}):
		return openjpegConverts
	case g[0] == g[1]:
		return openjpegKeeps
	}
	return openjpegByLabel
}

// openjpegPairing is how opj_decompress 2.5.4 gives each pixel of a file it
// reads as 4:2:2 or 4:2:0 its Cb and Cr, for Config.MatchOpenJPEG to return
// its picture: the loops of its sycc422_to_rgb and sycc420_to_rgb
// (src/bin/common/color.c), a row of the image at a time.
//
// Those loops do not ask where a sample is. They go through the luma a
// sample at a time and through each color difference component, at its own
// size and in the order it is stored, a sample for two pixels, and for 4:2:0
// a row of them for two rows. Where the corner of the image is at an odd
// column of the reference grid the first pixel of a row is converted with 0
// for Cb and for Cr, the stored value and not the middle of the range, and
// where it is at an odd row of 4:2:0 so is the first row; the lower row of
// two has for its first pixel the first sample of its two rows. A last pixel
// alone has the sample after the last pair's, or 0 where the component has
// no more to a row.
//
// At full size that is the sample over each pixel, but for the column and
// the row in front of the component's first. placeSamples gives those the
// nearest sample (firstSample), or the sample over them where an area begins
// past it, and pair writes what OpenJPEG has there.
//
// At a reduced resolution the loops ask the same corner, the one at full
// size, whether it is odd, where the samples decoded are on the grid of
// their own resolution and its corner is at another place. So where the
// image has an offset they may convert a first column with 0 that has a
// sample over it, give each pixel the sample over its neighbor, or use one
// sample fewer in each row than the component has to a row and so fall
// behind it from row to row. That is its picture, and pair reproduces it.
// They may also read a row of samples more than the component has; see
// pastItsSamples.
//
// The corner is the image's, at its offset, and of a decode area the area's:
// opj_decompress -d makes the area the image, with only the samples at or
// past its corner, so its picture of an area that begins at an odd column or
// row is not that part of its picture of the whole image.
type openjpegPairing struct {
	width, height int  // of the image decoded, at the resolution decoded
	cw, ch        int  // of each color difference component there, as opj_decompress holds it
	px, py        int  // where the first sample of such a component is in a plane of the image
	down          int  // how many rows of the image a row of the component is for: YRsiz
	oddX, oddY    bool // the corner at full size is at an odd column, and for 4:2:0 at an odd row
}

// openjpegPairing returns the pairing for a decode of width by height, and
// whether there is one: opj_decompress converts the plan's channels as 4:2:2
// or 4:2:0, and the decode has a sample of the color differences to do it
// with.
//
// It has none of an area one pixel wide at an odd column or of one row at
// an odd row of 4:2:0, nor at a resolution at which a color difference
// component has no sample. There is no pairing then, and each pixel keeps
// what a decode without the option has there: the sample over it, or the
// middle of the range where the component has none at that resolution.
//
// opj_decompress 2.5.4 writes nothing of such a decode, and says "Failed to
// decode component 1" or "failed to decode image!", but for some areas of
// 4:2:0, a resolution or more down, that have a column of the color
// differences and no row. Of those it writes one row: the luma converted
// with a Cb and Cr of 0, or with samples of a tile that are outside the
// area, and of some of them that row or nothing by which tile's part comes
// first in the codestream. That row is no picture of the file. The option
// is not held to it, and returns the same image whatever opj_decompress
// does of the decode
// (TestMatchOpenJPEGWithNoChromaSampleReturnsItsImageWhateverOpenJPEGWrites).
func (d *decoder) openjpegPairing(p *channelPlan, width, height int) (g openjpegPairing, pairs bool) {
	if d.openjpegSYCC(p) != openjpegConverts {
		return g, false
	}
	dx, dy := subsampling(d.header, p.sources[1].comp)
	if dx == 1 {
		return g, false
	}
	x, y := d.planeCorner(d.reduceRes)
	full := image.Pt(int(d.header.ImageXOffset), int(d.header.ImageYOffset)).Add(d.areaCorner)
	g = newOpenJPEGPairing(full, image.Pt(x, y), width, height, dy)
	return g, g.cw > 0 && g.ch > 0
}

// newOpenJPEGPairing returns the pairing of an image of width by height
// whose corner is at full on the reference grid and at corner on the grid of
// the resolution decoded, and whose color differences are subsampled by two
// across and by down, one or two, down.
func newOpenJPEGPairing(full, corner image.Point, width, height, down int) openjpegPairing {
	g := openjpegPairing{width: width, height: height, ch: height, down: down,
		oddX: full.X&1 == 1, oddY: down == 2 && full.Y&1 == 1}
	// Sample i of a component subsampled by two is at 2i of the grid of
	// the resolution decoded.
	first := ceilDiv(corner.X, 2)
	g.cw, g.px = ceilDiv(corner.X+width, 2)-first, 2*first-corner.X
	if down == 2 {
		first = ceilDiv(corner.Y, 2)
		g.ch, g.py = ceilDiv(corner.Y+height, 2)-first, 2*first-corner.Y
	}
	return g
}

// checkOpenJPEGPairing refuses a decode of width by height with
// Config.MatchOpenJPEG that opj_decompress has no picture of: see
// pastItsSamples. It is asked before a tile is decoded.
func (d *decoder) checkOpenJPEGPairing(p *channelPlan, width, height int) error {
	g, pairs := d.openjpegPairing(p, width, height)
	if !pairs || !g.pastItsSamples() {
		return nil
	}
	return unsupportedf("Config.MatchOpenJPEG with Config.ReduceResolution %d of an image of luma and color "+
		"differences at 4:2:0 that begins, or whose decode area begins, at row %d of the reference grid "+
		"(opj_decompress 2.5.4 converts the last row of the %d there with color differences it reads from past "+
		"the end of the %d rows it decoded, so it has no picture to match; without Config.MatchOpenJPEG, at "+
		"full size, or of another area, the decode is returned)",
		d.reduceRes, int(d.header.ImageYOffset)+d.areaCorner.Y, height, g.ch)
}

// sampled returns how many pixels of a row, past a first one at an odd
// corner, opj_decompress converts with a sample of the component: all of
// them, but a last pixel alone for which the component's row has none left.
func (g openjpegPairing) sampled() int {
	n := g.width
	if g.oddX {
		n--
	}
	if n&1 == 1 && n/2 == g.cw {
		n--
	}
	return n
}

// step returns how many of a component's samples opj_decompress moves on by
// when it has converted a row of the image, or two of 4:2:0, with them: a
// sample for each two pixels, and one more for a last pixel alone if the
// component has that many to a row.
func (g openjpegPairing) step() int {
	n := g.width
	if g.oddX {
		n--
	}
	step := n / 2
	if n&1 == 1 && step < g.cw {
		step++
	}
	return step
}

// row returns the place among a component's samples, in the order they are
// stored, that opj_decompress has come to when it converts row y of the
// image, and -1 for a row it converts with none; lower says the row is the
// second of two it converts from one row of samples.
func (g openjpegPairing) row(y int) (at int, lower bool) {
	if g.oddY {
		if y == 0 {
			return -1, false
		}
		y--
	}
	return y / g.down * g.step(), g.down == 2 && y&1 == 1
}

// pastItsSamples reports whether opj_decompress reads more samples of a
// color difference component than the component has, by going through its
// loops as row does. The last row is then converted with whatever is in
// memory after the component, which is no picture of the file, and
// Config.MatchOpenJPEG refuses the decode by name (checkOpenJPEGPairing).
//
// It can only in a reduced decode of 4:2:0 whose corner is at an even row
// at full size and at an odd row of the resolution decoded, and which has an
// odd number of rows. The loops use a row of samples for each two rows of
// the image, after a first row alone where the corner at full size is odd,
// and never more samples of a row than the component has to one; and the
// component has fewer rows than they use only there, where it begins a row
// below the corner and the loops begin at it. Not every such image is read
// past, since the loops may use fewer samples to a row than the component
// has, which is why they are gone through and the corner is not asked.
func (g openjpegPairing) pastItsSamples() bool {
	reads := (g.sampled() + 1) / 2
	for y := 0; y < g.height; y++ {
		if at, _ := g.row(y); at >= 0 && at+reads > g.cw*g.ch {
			return true
		}
	}
	return false
}

// pair gives a color difference plane of the image, which has the sample
// over each pixel, the sample opj_decompress converts each pixel with. It
// does so in the plane, and holds no other memory.
//
// The component's samples go to the front of the plane first, in the order
// they are stored: each to a place no later than its own, so none is
// written on before it is moved. The rows are then written from the last to
// the first, and each from its last pixel to its first. A row begins at or
// past the place of every sample it uses and past those of the rows above
// it, a row of the image being at least as long as one of the component,
// and a pixel is written at or past the sample it is given.
func (g openjpegPairing) pair(plane []int32) {
	src := plane[: g.cw*g.ch : g.cw*g.ch]
	for j := 0; j < g.ch; j++ {
		row := plane[(g.py+j*g.down)*g.width:]
		for i := 0; i < g.cw; i++ {
			src[j*g.cw+i] = row[g.px+2*i]
		}
	}
	n, first := g.sampled(), 0
	if g.oddX {
		first = 1
	}
	for y := g.height - 1; y >= 0; y-- {
		dst := plane[y*g.width:][:g.width]
		at, lower := g.row(y)
		if at < 0 {
			clear(dst)
			continue
		}
		clear(dst[first+n:])
		for i := n - 1; i >= 0; i-- {
			dst[first+i] = src[at+i/2]
		}
		if !g.oddX {
			continue
		}
		dst[0] = 0
		if lower {
			dst[0] = src[at]
		}
	}
}

// lumaAndChroma reports whether the first three channels of a plan have the
// shape of a luma and two color differences: the first at every sample of the
// image, and the second and third on one grid.
func (d *decoder) lumaAndChroma(p *channelPlan) bool {
	if dx, dy := subsampling(d.header, p.sources[0].comp); dx != 1 || dy != 1 {
		return false
	}
	bx, by := subsampling(d.header, p.sources[1].comp)
	rx, ry := subsampling(d.header, p.sources[2].comp)
	return bx == rx && by == ry
}

// plansYCC reports whether a plan's channels are returned as the planes of an
// image.YCbCr, or of an image.NYCbCrA: the luma and the two color differences
// the file stores, which an image of red, green and blue does not give back
// (defect 148). It is one answer for every decode to an image.Image and for
// image.DecodeConfig, since planChannels is where each of them asks.
//
// The channels are sYCC (readAs), whose Y, Cb and Cr are those of the two types
// (IEC 61966-2-1 Amendment 1 Annex F, as JFIF), with what the types hold: three
// colors of 8 bits, each a component as it is, the luma at every sample of the
// image and the two color differences on one grid, and a fourth channel only
// where the file calls it a straight opacity. Any other channels of sYCC are
// converted to RGB as they were: deeper, with a palette, or with an opacity
// that is premultiplied or not said to be one. So is every file under
// Config.MatchOpenJPEG, which asks for OpenJPEG's conversion.
func (d *decoder) plansYCC(p *channelPlan, matchOpenJPEG bool) bool {
	if matchOpenJPEG || p.colorSpace != ColorSpaceSYCC || p.palette != nil || p.precision != 8 {
		return false
	}
	if n := len(p.sources); n != 3 && (n != 4 || p.opacity != box.ChannelOpacity) {
		return false
	}
	return d.lumaAndChroma(p)
}

// yccRatio returns the subsampling ratio of the image.YCbCr a plan of ycc is
// returned in, and the factors of its chroma: the file's, where the type has
// that ratio and holds each sample where the file has it, and 4:4:4
// otherwise, with the sample the decoder puts over each pixel.
//
// A sample of a component covers XRsiz by YRsiz places of the grid from a
// multiple of the two (placeSamples). Go reads the chroma of a pixel at its
// own coordinates over the factors (image.YCbCr.COffset), and the image
// returned begins at (0, 0). So the two agree where the corner of the planes
// (planeCorner) is at a multiple of the factors on that grid, and not where
// an image offset, a reduction of one or a decode area puts it between two.
func (d *decoder) yccRatio(p *channelPlan) (ratio image.YCbCrSubsampleRatio, dx, dy int) {
	dx, dy = subsampling(d.header, p.sources[1].comp)
	switch [2]int{dx, dy} {
	case [2]int{2, 1}:
		ratio = image.YCbCrSubsampleRatio422
	case [2]int{2, 2}:
		ratio = image.YCbCrSubsampleRatio420
	case [2]int{1, 2}:
		ratio = image.YCbCrSubsampleRatio440
	case [2]int{4, 1}:
		ratio = image.YCbCrSubsampleRatio411
	case [2]int{4, 2}:
		ratio = image.YCbCrSubsampleRatio410
	default:
		return image.YCbCrSubsampleRatio444, 1, 1
	}
	if x, y := d.planeCorner(d.reduceRes); x%dx != 0 || y%dy != 0 {
		return image.YCbCrSubsampleRatio444, 1, 1
	}
	return ratio, dx, dy
}

// yccImage returns the channels of a plan of ycc, each a plane of width by
// height as the decoder places a component's samples, as an image.YCbCr or
// with a fourth an image.NYCbCrA. A chroma sample is taken at the first place
// it covers. A sample past the range, which only a lossy decode makes, is
// clamped to it.
func (d *decoder) yccImage(p *channelPlan, planes [][]int32, width, height int) image.Image {
	ratio, dx, dy := d.yccRatio(p)
	r := image.Rect(0, 0, width, height)
	var m *image.YCbCr
	var withAlpha *image.NYCbCrA
	if len(planes) == 4 {
		withAlpha = image.NewNYCbCrA(r, ratio)
		m = &withAlpha.YCbCr
	} else {
		m = image.NewYCbCr(r, ratio)
	}
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			i := y*width + x
			m.Y[y*m.YStride+x] = uint8(clampInt32(planes[0][i], 0, 255))
			if withAlpha != nil {
				withAlpha.A[y*withAlpha.AStride+x] = uint8(clampInt32(planes[3][i], 0, 255))
			}
			if x%dx != 0 || y%dy != 0 {
				continue
			}
			c := (y/dy)*m.CStride + x/dx
			m.Cb[c] = uint8(clampInt32(planes[1][i], 0, 255))
			m.Cr[c] = uint8(clampInt32(planes[2][i], 0, 255))
		}
	}
	if withAlpha != nil {
		return withAlpha
	}
	return m
}

// checkCount refuses a count of channels no image type holds: an image.Image
// is one, three or four.
func (p *channelPlan) checkCount() error {
	return imageComponentCount(len(p.sources))
}

// checkBudget refuses a plan whose channels, with the numComp component
// planes of width by height they are made from, would hold more samples than
// a decode may: a channel through the palette is a plane of its own.
func (p *channelPlan) checkBudget(numComp, width, height, limit int) error {
	planes := numComp
	for _, s := range p.sources {
		if s.column >= 0 {
			planes++
		}
	}
	if planes > limit/(width*height) {
		return fmt.Errorf("jpeg2000: %d component planes and %d palette channels of %dx%d need more than "+
			"the %d samples a decode may hold", numComp, planes-numComp, width, height, limit)
	}
	return nil
}

// colorModel is the model of the image channelImage returns for the plan,
// which image.DecodeConfig reports.
func (p *channelPlan) colorModel() color.Model {
	if p.cmyk {
		return color.CMYKModel
	}
	if p.ycc {
		if len(p.sources) == 4 {
			return color.NYCbCrAModel
		}
		return color.YCbCrModel
	}
	m := imageColorModel(len(p.sources), p.precision)
	switch {
	case p.opacity != box.ChannelOpacity:
		return m
	case m == color.RGBA64Model:
		return color.NRGBA64Model
	}
	return color.NRGBAModel
}

// mappedChannels returns the channels the palette and component mapping
// boxes make of numComp components, or the components themselves when the
// file has neither.
func (d *decoder) mappedChannels(numComp int) ([]channelSource, *box.PaletteBox, error) {
	h := d.jp2Header
	if h == nil || len(h.Palette)+len(h.ComponentMap) == 0 {
		src := make([]channelSource, numComp)
		for c := range src {
			src[c] = channelSource{comp: c, column: -1}
		}
		return src, nil, nil
	}
	switch {
	case len(h.Palette) > 1 || len(h.ComponentMap) > 1:
		return nil, nil, fmt.Errorf("jpeg2000: the JP2 header holds %d palette boxes (pclr) and %d component "+
			"mapping boxes (cmap); T.800 I.5.3.4 and I.5.3.5 allow one of each", len(h.Palette), len(h.ComponentMap))
	case len(h.ComponentMap) == 0:
		return nil, nil, fmt.Errorf("jpeg2000: the JP2 header holds a palette box (pclr) and no component " +
			"mapping box (cmap) to say which component indexes it; T.800 I.5.3.4 requires both")
	case len(h.Palette) == 0:
		return nil, nil, fmt.Errorf("jpeg2000: the JP2 header holds a component mapping box (cmap) and no " +
			"palette box (pclr); T.800 I.5.3.5 allows one only with the other")
	}
	pal, err := box.ParsePalette(h.Palette[0])
	if err != nil {
		return nil, nil, err
	}
	cmap, err := box.ParseComponentMap(h.ComponentMap[0])
	if err != nil {
		return nil, nil, err
	}
	src := make([]channelSource, len(cmap))
	for i, m := range cmap {
		c := int(m.Component)
		if c >= numComp {
			return nil, nil, fmt.Errorf("jpeg2000: channel %d of the component mapping box (cmap) comes from "+
				"component %d, and the codestream has %d", i, c, numComp)
		}
		switch {
		case m.Type == 0 && m.Column == 0:
			src[i] = channelSource{comp: c, column: -1}
		case m.Type == 1 && int(m.Column) < len(pal.Depth):
			src[i] = channelSource{comp: c, column: int(m.Column)}
		default:
			return nil, nil, fmt.Errorf("jpeg2000: channel %d of the component mapping box (cmap) has mapping "+
				"type %d and palette column %d; T.800 Table I.14 has type 0 with column 0, and type 1 with "+
				"one of the palette's %d columns", i, m.Type, m.Column, len(pal.Depth))
		}
	}
	return src, pal, nil
}

// definedChannels returns, for n channels, the order the image holds them
// in, how many of them are colors, and the type of the opacity channel, from
// the channel definition box. With no box the order is the stored one, and a
// fourth channel of a colorspace of three colors is the opacity it has always
// been read as.
func (d *decoder) definedChannels(n int, matchOpenJPEG bool) (order []int, colors int, opacity uint16, err error) {
	h := d.jp2Header
	if h == nil || len(h.ChannelDef) == 0 {
		order = make([]int, n)
		for i := range order {
			order[i] = i
		}
		colors = n
		if want := d.boxColors(); n == 4 && want != 4 && want != 1 {
			colors = 3
		}
		if matchOpenJPEG && d.openjpegTakesAnyCount() {
			return order, colors, 0, nil
		}
		return order, colors, 0, d.checkColorCount(colors, n)
	}
	if len(h.ChannelDef) > 1 {
		return nil, 0, 0, fmt.Errorf("jpeg2000: the JP2 header holds %d channel definition boxes (cdef); "+
			"T.800 I.5.3.6 allows one", len(h.ChannelDef))
	}
	defs, err := box.ParseChannelDef(h.ChannelDef[0])
	if err != nil {
		return nil, 0, 0, err
	}
	defs = distinctChannelDefs(defs)
	if err := d.checkChannelDefs(defs, n, matchOpenJPEG); err != nil {
		return nil, 0, 0, err
	}
	if err := checkImageHoldsChannels(defs, n); err != nil {
		return nil, 0, 0, err
	}
	// Each channel has one record now: a color of its own, 1 to the count of
	// them, or the one opacity.
	order = make([]int, n)
	for _, df := range defs {
		if df.Type == box.ChannelColor {
			order[df.Assoc-1] = int(df.Channel)
			colors++
			continue
		}
		order[n-1], opacity = int(df.Channel), df.Type
	}
	return order, colors, opacity, nil
}

// distinctChannelDefs returns defs without the records that repeat an earlier
// one. A box "may specify multiple descriptions for a single channel" (T.800
// I.5.3.6), and the same description twice says what it says once.
func distinctChannelDefs(defs []box.ChannelDefinition) []box.ChannelDefinition {
	seen := make(map[box.ChannelDefinition]bool, len(defs))
	var distinct []box.ChannelDefinition
	for _, df := range defs {
		if seen[df] {
			continue
		}
		seen[df] = true
		distinct = append(distinct, df)
	}
	return distinct
}

// checkChannelDefs holds the distinct records of a channel definition box over
// n channels to what the format of the file requires of them (T.800 I.5.3.6,
// T.801 M.11.7.5, T.814 D.6), and returns an error that names the fault. It
// comes before checkImageHoldsChannels and says nothing of what a decode can
// return: a box that passes is as the format allows, or reads as allowed one
// way where the text can be read two. The two used to be one pass, in which
// whichever record came first decided whether the file or the decode was at
// fault.
func (d *decoder) checkChannelDefs(defs []box.ChannelDefinition, n int, matchOpenJPEG bool) error {
	described := make([]bool, n)
	given := map[uint16]bool{} // the colors that have a channel
	type pair struct{ typ, assoc uint16 }
	channelOf := map[pair]uint16{}
	opacities, application := 0, false
	for _, df := range defs {
		if int(df.Channel) >= n {
			return fmt.Errorf("jpeg2000: the channel definition box (cdef) describes channel %d, "+
				"and there are %d", df.Channel, n)
		}
		described[df.Channel] = true
		switch df.Type {
		case box.ChannelColor:
			if df.Assoc == box.AssocWholeImage {
				return fmt.Errorf("jpeg2000: the channel definition box (cdef) associates color "+
					"channel %d with 0, which is no color of %d channels", df.Channel, n)
			}
			if df.Assoc != box.AssocNone {
				given[df.Assoc] = true
			}
		case box.ChannelOpacity, box.ChannelPremultiplied:
			opacities++
			if !d.ftyp.SingleOpacity() {
				break
			}
			if opacities > 1 {
				return fmt.Errorf("jpeg2000: the channel definition box (cdef) of a JPH file has more than one " +
					"description of an opacity; T.814 D.6.1 allows one")
			}
			if df.Assoc != box.AssocWholeImage {
				return fmt.Errorf("jpeg2000: the channel definition box (cdef) of a JPH file associates opacity "+
					"channel %d with %d; T.814 D.6.1 requires 0, the whole image", df.Channel, df.Assoc)
			}
		case box.ChannelUnspecified:
		default:
			if df.Type != box.ChannelApplication || !d.ftyp.HasApplicationColor() {
				return fmt.Errorf("jpeg2000: the channel definition box (cdef) gives channel %d type %d, "+
					"which T.800 Table I.16 reserves", df.Channel, df.Type)
			}
			application = true
		}
		// Not of a type or an association that is "not specified", which the
		// rule excepts.
		if d.ftyp.SharesColors() || df.Type == box.ChannelUnspecified || df.Assoc == box.AssocNone {
			continue
		}
		p := pair{df.Type, df.Assoc}
		other, ok := channelOf[p]
		if ok && df.Type == box.ChannelColor {
			return fmt.Errorf("jpeg2000: the channel definition box (cdef) gives color %d to "+
				"channels %d and %d; T.800 I.5.3.6 allows one", df.Assoc, other, df.Channel)
		}
		if ok {
			return fmt.Errorf("jpeg2000: the channel definition box (cdef) gives type %d and association %d to "+
				"channels %d and %d; T.800 I.5.3.6 allows one", df.Type, df.Assoc, other, df.Channel)
		}
		channelOf[p] = df.Channel
	}
	for ch, ok := range described {
		if !ok {
			return fmt.Errorf("jpeg2000: the channel definition box (cdef) does not describe "+
				"channel %d; T.800 I.5.3.6 requires it to describe all %d", ch, n)
		}
	}
	// "There shall be one channel definition in this box for every colour
	// required by the colourspace specification." A channel whose color the
	// application defines may be the one that looks to be missing.
	if application {
		return nil
	}
	each := len(given)+opacities == n // every channel is a color of its own or an opacity
	if !(matchOpenJPEG && each && d.openjpegTakesAnyCount()) {
		if err := d.checkColorCount(len(given), n); err != nil {
			return err
		}
	}
	for a := 1; a <= len(given); a++ {
		if !given[uint16(a)] {
			return fmt.Errorf("jpeg2000: the channel definition box (cdef) gives no channel color %d "+
				"of %d", a, len(given))
		}
	}
	return nil
}

// checkImageHoldsChannels refuses, with an error that wraps
// ErrUnsupportedFeature, the records of a channel definition box that is not
// at fault (checkChannelDefs) and that no image.Image holds: each channel has
// to be one color that no other is, or the only opacity, of the whole image.
// How many colors there are is checkShape's to ask.
func checkImageHoldsChannels(defs []box.ChannelDefinition, n int) error {
	seen := make([]bool, n)
	byColor := map[uint16]uint16{}
	alpha := -1
	for _, df := range defs {
		if seen[df.Channel] {
			return unsupportedf("a channel with several descriptions, as an image.Image (channel %d in the "+
				"channel definition box; DecodeFloat returns the components as stored)", df.Channel)
		}
		seen[df.Channel] = true
		switch df.Type {
		case box.ChannelColor:
			if df.Assoc == box.AssocNone {
				return unsupportedf("a color channel associated with no color, as an image.Image (channel %d in the "+
					"channel definition box; DecodeFloat returns the components as stored)", df.Channel)
			}
			if other, ok := byColor[df.Assoc]; ok {
				return unsupportedf("several channels of one color, such as those of a Bayer "+
					"pattern, as an image.Image (the channel definition box gives color %d to channels %d and "+
					"%d; DecodeFloat returns the components as stored)", df.Assoc, other, df.Channel)
			}
			byColor[df.Assoc] = df.Channel
		case box.ChannelOpacity, box.ChannelPremultiplied:
			if df.Assoc == box.AssocNone {
				return unsupportedf("an opacity channel associated with neither the image nor a color, as an "+
					"image.Image (channel %d in the channel definition box; DecodeFloat returns the components as "+
					"stored)", df.Channel)
			}
			if df.Assoc != box.AssocWholeImage {
				return unsupportedf("an opacity channel that applies to one color, as an image.Image "+
					"(channel %d, association %d in the channel definition box; DecodeFloat returns the components "+
					"as stored)", df.Channel, df.Assoc)
			}
			if alpha >= 0 {
				return unsupportedf("more than one opacity channel, as an image.Image (channels %d and %d in the "+
					"channel definition box; DecodeFloat returns the components as stored)", alpha, df.Channel)
			}
			alpha = int(df.Channel)
		case box.ChannelApplication:
			return unsupportedf("a channel whose color the application defines, as an image.Image "+
				"(the channel definition box gives channel %d type 3; DecodeFloat returns the components as "+
				"stored)", df.Channel)
		default:
			return unsupportedf("a channel of unspecified type, as an image.Image (channel %d in the channel "+
				"definition box; DecodeFloat returns the components as stored)", df.Channel)
		}
	}
	return nil
}

// checkColorCount holds the colors a file of n channels has to the number its
// colorspace has. "There shall be one channel definition in this box for every
// colour required by the colourspace specification", and a file with no such
// box has color channels alone, in the order of the colors (T.800 I.5.3.6), so
// the rule is one with and without it. No standard defines a file that breaks
// it: a gray sample labeled CMY, which was returned as gray, is an amount of
// ink.
//
// One channel labeled sRGB is let through, as gray. It breaks the rule too, but
// its samples are right as they stand, OpenJPEG returns them, and such files
// are likely to exist.
//
// A count that no image.Image holds is not judged here: checkCount refuses it as
// unsupported whatever the label, as it is refused in a raw codestream. Files of
// many bands that are no picture are written with these labels, and a caller
// falls back to DecodeFloat by that error.
func (d *decoder) checkColorCount(colors, n int) error {
	want := d.boxColors()
	if imageComponentCount(n) != nil || want == 0 || colors == want || n == 1 && colors == 1 && d.getColorSpace() == ColorSpaceSRGB {
		return nil
	}
	enumcs := d.jp2Header.ColorSpec.EnumeratedColorspace
	if len(d.jp2Header.ChannelDef) > 0 {
		return fmt.Errorf("jpeg2000: the channel definition box (cdef) defines %d colors, and the "+
			"colorspace the color specification box names (EnumCS %d) has %d", colors, enumcs, want)
	}
	return fmt.Errorf("jpeg2000: the file has %d channel(s) and no channel definition box (cdef), which makes each "+
		"a color (T.800 I.5.3.6), and the colorspace the color specification box names (EnumCS %d) has %d",
		n, enumcs, want)
}

// checkBilevelDepth holds the channels of a bi-level file to one bit: "Each
// image sample is one bit" (T.801 Table M.25, of EnumCS 0 and of 15).
func (d *decoder) checkBilevelDepth(precision int, matchOpenJPEG bool) error {
	if d.getColorSpace() != ColorSpaceBilevel || precision == 1 || matchOpenJPEG {
		return nil
	}
	return fmt.Errorf("jpeg2000: the color specification box calls samples of %d bits bi-level (EnumCS %d); "+
		"T.801 Table M.25 has one bit", precision, d.jp2Header.ColorSpec.EnumeratedColorspace)
}

// openjpegTakesAnyCount reports whether Config.MatchOpenJPEG returns a file
// whose channels are not as many as its colorspace has colors: opj_decompress
// 2.5.4 checks no count and returns the stored samples. CMYK, YCCK and CIELab
// are what the option does not change.
func (d *decoder) openjpegTakesAnyCount() bool {
	switch d.getColorSpace() {
	case ColorSpaceCMYK, ColorSpaceYCCK, ColorSpaceCIELab:
		return false
	}
	return true
}

// boxColors is the number of colors of the colorspace the color
// specification box names by number, and 0 where it gives a profile, names a
// number this package does not know, or there is no box; getColorSpace says
// which.
func (d *decoder) boxColors() int {
	// scRGB has no constant.
	switch cs, _ := d.enumCS(); cs {
	case box.CSscRGB:
		return 3
	case box.CSscRGBGray:
		return 1
	}
	switch d.getColorSpace() {
	case ColorSpaceUnknown, ColorSpaceUnspecified:
		return 0
	case ColorSpaceGray, ColorSpaceBilevel:
		return 1
	case ColorSpaceCMYK:
		return 4
	}
	return 3
}

// checkDepths sets the plan's precision, which every channel has to share,
// and refuses a palette whose values an image.Image cannot hold.
func (p *channelPlan) checkDepths(d *decoder) error {
	for i, s := range p.sources {
		ci := d.header.ComponentInfo[s.comp]
		prec := ci.Precision()
		if s.column >= 0 {
			if p.palette.Signed[s.column] {
				return unsupportedf("a palette column of signed values as an image.Image (column %d)", s.column)
			}
			prec = p.palette.Depth[s.column]
			if prec > 31 {
				return unsupportedf("a palette column of %d bits as an image.Image (column %d)", prec, s.column)
			}
		}
		if i == 0 {
			p.precision = prec
			continue
		}
		if prec != p.precision {
			return unsupportedf("returning channels of different precisions as an image.Image "+
				"(channel %d has %d bits, channel 0 has %d)", i, prec, p.precision)
		}
	}
	return nil
}

// checkShape refuses colors and an opacity that no image type of the
// standard library holds as the file says: CMYK other than four channels of
// eight bits, and any count of colors but one and three elsewhere. A file
// with no channel definition box is held only to the count of its channels,
// as it always has been, and the count is not this: it is asked after the
// dimensions (checkCount), which refuse a header that costs too much first.
func (p *channelPlan) checkShape(colors int, defined bool) error {
	n := len(p.sources)
	if p.cmyk {
		if n != 4 || colors != 4 {
			return unsupportedf("CMYK with %d channels as an image.Image (image.CMYK holds the four colors "+
				"and nothing else)", n)
		}
		if p.precision != 8 {
			return unsupportedf("CMYK of %d bits as an image.Image (image.CMYK holds 8)", p.precision)
		}
		return nil
	}
	if !defined || colors == 3 || colors == 1 && n == 1 {
		return nil
	}
	if colors == 1 {
		return unsupportedf("a gray image with an opacity channel as an image.Image (DecodeFloat returns the " +
			"components as stored)")
	}
	return unsupportedf("%d color channels as an image.Image (DecodeFloat returns the components as stored)", colors)
}

// channels returns the image's channels from the decoded components, in the
// order the image holds them. A component is used in place where it can be:
// a second channel from the same component is a copy, so that converting
// the colorspace of one does not convert the other.
//
// An index the palette has no entry for is given to noEntry, once for a
// component, as the error that names it. Where that returns nil, an index past
// the last entry takes the last and one below 0 the first, as in OpenJPEG
// (opj_jp2_apply_pclr).
func (p *channelPlan) channels(componentData [][]int32, noEntry func(error) error) ([][]int32, error) {
	out := make([][]int32, len(p.sources))
	asked := make(map[int]bool, len(p.sources))
	used := make(map[int]bool, len(p.sources))
	for i, s := range p.sources {
		src := componentData[s.comp]
		if s.column < 0 {
			if used[s.comp] {
				src = append([]int32(nil), src...)
			}
			used[s.comp] = true
			out[i] = src
			continue
		}
		col := p.palette.Entries[s.column]
		plane := make([]int32, len(src))
		for j, v := range src {
			if v < 0 || int64(v) >= int64(len(col)) {
				if !asked[s.comp] {
					asked[s.comp] = true
					if err := noEntry(fmt.Errorf("jpeg2000: component %d holds the palette index %d, and the palette box "+
						"(pclr) has %d entries", s.comp, v, len(col))); err != nil {
						return nil, err
					}
				}
				v = clampInt32(v, 0, int32(len(col)-1))
			}
			plane[j] = int32(col[v])
		}
		out[i] = plane
	}
	return out, nil
}

// noPaletteEntry returns what a decode does with the error that names an index
// its palette has no entry for (channels).
//
// A decode asked for less than the file holds, a reduced size or fewer quality
// layers, returns samples near the file's indices and not those themselves:
// the lowpass of 0, 3, 3, 0 passes 3. A valid file gives such an index, so
// there is no error, and none with Config.MatchOpenJPEG. In a whole decode the
// indices are the file's own, and one without an entry is the file's fault,
// which a tolerant decode lists. A decode area asks for fewer samples and not
// for other ones, so it alone changes nothing here.
func (d *decoder) noPaletteEntry(cfg *Config, reduce int) func(error) error {
	if reduce > 0 || d.fewerLayers(cfg) || cfg != nil && cfg.MatchOpenJPEG {
		return func(error) error { return nil }
	}
	return d.tolerate
}

// channelImage builds the image from the decoded components: the channels in
// the image's order, the colorspace converted (as OpenJPEG converts it where
// matchOpenJPEG says so, Config.MatchOpenJPEG), and the type the file calls
// for. noEntry is noPaletteEntry's.
func (d *decoder) channelImage(p *channelPlan, componentData [][]int32, width, height, precision int, matchOpenJPEG bool, noEntry func(error) error) (image.Image, error) {
	planes, err := p.channels(componentData, noEntry)
	if err != nil {
		return nil, err
	}
	if p.palette != nil {
		precision = p.precision
	}
	if p.cmyk {
		return cmykImage(planes, width, height), nil
	}
	if p.ycc {
		return d.yccImage(p, planes, width, height), nil
	}
	if g, pairs := d.openjpegPairing(p, width, height); matchOpenJPEG && pairs {
		g.pair(planes[1])
		g.pair(planes[2])
	}
	if conv := d.colorConversion(p, matchOpenJPEG); conv != nil {
		conv(planes, precision)
	}
	img, err := d.createImage(planes, width, height, len(planes), precision)
	if err != nil || p.opacity != box.ChannelOpacity {
		return img, err
	}
	// createImage stores each channel as it is, so its pixels already hold
	// the straight values; only the type that says so is different.
	switch m := img.(type) {
	case *image.RGBA:
		return &image.NRGBA{Pix: m.Pix, Stride: m.Stride, Rect: m.Rect}, nil
	case *image.RGBA64:
		return &image.NRGBA64{Pix: m.Pix, Stride: m.Stride, Rect: m.Rect}, nil
	}
	return nil, unsupportedf("a straight opacity channel in a %T", img)
}

// cmykImage returns four 8-bit channels as an image.CMYK, each sample as it
// is stored. The file's samples and image.CMYK's mean the same thing: 0 is no
// ink, which is what OpenJPEG's color_cmyk_to_rgb takes them for when it
// inverts each before multiplying. A sample past the range, which only a
// lossy decode makes, is clamped to it.
func cmykImage(planes [][]int32, width, height int) *image.CMYK {
	img := image.NewCMYK(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		row := img.Pix[y*img.Stride:]
		for x := 0; x < width; x++ {
			i := y*width + x
			for c := 0; c < 4; c++ {
				row[4*x+c] = uint8(clampInt32(planes[c][i], 0, 255))
			}
		}
	}
	return img
}
