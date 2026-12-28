package jpeg2000

import (
	"encoding/binary"
	"fmt"
	"image"
	"io"
	"math"
	"runtime"
	"sync"

	"github.com/mrjoshuak/go-jpeg2000/internal/box"
	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
	"github.com/mrjoshuak/go-jpeg2000/internal/dwt"
	"github.com/mrjoshuak/go-jpeg2000/internal/entropy"
	"github.com/mrjoshuak/go-jpeg2000/internal/mct"
)

// encoder handles JPEG 2000 encoding.
type encoder struct {
	w       io.Writer
	img     image.Image
	options *Options

	// Tile-part index and length, in the order the tile-parts were written.
	// TLM lists these, and it sits in the main header, so it can only be built
	// after every tile-part exists.
	tilePartIdx []int
	tilePartLen []uint32

	// Image parameters
	width              int
	height             int
	numComponents      int
	componentPrecision []int
	componentSigned    []bool

	// opacity is what the fourth component of an image.Image is, as a
	// channel definition box says it (T.800 Table I.16): box.ChannelOpacity
	// for the straight alpha of image.NRGBA and image.NRGBA64,
	// box.ChannelPremultiplied for every other image with alpha, whose
	// samples come premultiplied, and 0 where there is none.
	opacity uint16

	// cmyk is an image whose four components are the inks of image.CMYK. A
	// JP2 file of it is labeled CMYK.
	cmyk bool

	// madeRGB is an image whose colors Encode stores as the red, green and
	// blue it made of them: a color.YCbCr through color.YCbCrToRGB. No label
	// the caller chose makes those anything else, so a raw codestream of them
	// has the color transform under any, and a JP2 file takes no label for
	// them but sRGB (labelRefusal).
	madeRGB bool

	// ycc is an image stored as the luma and the two color differences its
	// colors hold, the Y, Cb and Cr of a color.YCbCr, with its alpha if it
	// has one. A JP2 file of it is labeled sYCC, and the color transform,
	// which would mix the three again, is left out.
	ycc bool

	// Per-component subsampling and the plane dimensions that follow from it.
	// compW and compH are the size of componentData[c]; for an unsubsampled
	// component they are the image's own width and height.
	compDX, compDY []int
	compW, compH   []int

	// Component data
	componentData [][]int32

	// Float encoding state. isFloat marks sample data that is carried through
	// the integer pipeline as a reinterpreted floating-point bit pattern and
	// therefore needs the NLT Type 3 point transform; it covers both binary32
	// (floatImg) and binary16 (halfImg) samples.
	isFloat  bool
	floatImg *FloatImage
	halfImg  *HalfImage

	// Signed 16-bit integer samples, from EncodeInt16. Unlike halfImg these
	// are integers already, so no point transform applies.
	int16Img *Int16Image

	// Wide sample state. A binary32 component fills the whole int32 range
	// after the NLT Type 3 point transform, so its wavelet coefficients need
	// more magnitude bits than a 32-bit sign-magnitude word holds. See wide.go.
	wide      bool
	wideData  [][]int64 // one transformed plane per component, single-tile
	wideTiles [][][]int64
	wideMb    []int // per subband, the magnitude bit-planes it needs
	wideGuard int

	// Quantization state for the irreversible path, set by
	// transformIrreversible and read by generateQCD and bandMb. Those two must
	// agree: the QCD exponent a decoder reads is what fixes Mb, and the
	// zero-bit-plane counts in the packet headers are written relative to it.
	qcdGuardBits int
	qcdSteps     []codestream.StepSize

	// The first three components after the irreversible color transform,
	// which is what the 9/7 transform reads in place of componentData when the
	// transform applies. Nil otherwise.
	ictData [][]float64

	// Quantization indices of a tiled irreversible image, per tile and
	// component. The step sizes in QCD are chosen from the coefficients of
	// every tile, and QCD is written before the first tile-part, so the tiles
	// are transformed and quantized up front and encodeTileAt codes what is
	// stored here. Nil for an untiled image, whose indices replace
	// componentData in place, and for the reversible path.
	irrevTiles [][][]int32

	// The reversible path's counterparts, set by transformReversible: the 5/3
	// coefficients of a tiled image, per tile and component, and the guard-bit
	// count QCD carries, which is measured from the coefficients of every tile.
	// See reversible.go.
	revTiles     [][][]int32
	revGuardBits int
}

// htCoder reports whether this codestream's code-blocks are HT-coded.
//
// The option asks for it, and a wide component requires it whether it was asked
// for or not: a binary32 component's coefficients do not fit the int32 word the
// Part 1 MQ coder in this package works on, so encodeCodeBlock uses the HT coder
// for them regardless. Every piece of signalling that describes the block coder
// has to follow the coder actually used — the CAP marker, the COD code-block
// style, and the packet-header parameters — or the codestream declares Part 1
// over HT-coded bytes, which no decoder can read.
func (e *encoder) htCoder() bool { return e.options.HighThroughput || e.wide }

// numResolutions returns the number of resolution levels to encode,
// defaulting to six when the option is unset. Every part of the encoder must
// agree on this value: the COD marker records it, and the DWT, the subband
// layout and the code-block partition are all derived from it.
func (e *encoder) numResolutions() int {
	n := orDefault(e.options.NumResolutions, defaultResolutions)
	// Clamp to what the image can actually carry: each extra resolution halves
	// the LL band, so a level whose band would be empty cannot be coded. A
	// 16x16 image supports at most 5. This clamp applies to the HT path only,
	// which is what OpenJPH's own limit follows; the Part 1 path codes the
	// degenerate levels as the packets the layout says are present, and
	// clamping there would change the packet count existing callers observe.
	if !e.options.HighThroughput {
		return n
	}
	// The decomposition applies to each tile independently, so it is the tile
	// that has to carry the levels, not the image.
	tw, th := e.tileExtent()
	maxRes := 1
	for d, hh := tw, th; d > 1 && hh > 1; d, hh = (d+1)/2, (hh+1)/2 {
		maxRes++
	}
	if n > maxRes {
		n = maxRes
	}
	if n < 1 {
		n = 1
	}
	return n
}

// codeBlockExponents returns the log2 code-block width and height. The COD
// marker carries these values and the decoder partitions the subbands with
// them, so the encoder must partition with exactly the same numbers.
//
// checkCodeBlockSizes has held them to ISO/IEC 15444-1 Table A.18.
func (e *encoder) codeBlockExponents() (int, int) {
	if e.htCoder() {
		return htBlockExponents(e.options)
	}
	return blockExponents(e.options)
}

// blockExponents and htBlockExponents return the code-block size asked for,
// as exponents, for the Part 1 and the HT block coder.
func blockExponents(o *Options) (int, int) {
	return orDefault(o.CodeBlockSize.X, defaultCodeBlockExp), orDefault(o.CodeBlockSize.Y, defaultCodeBlockExp)
}

func htBlockExponents(o *Options) (int, int) {
	return orDefault(log2BlockSize(o.HTBlockWidth), defaultCodeBlockExp),
		orDefault(log2BlockSize(o.HTBlockHeight), defaultCodeBlockExp)
}

// log2BlockSize converts a code-block edge length to its log2 exponent,
// returning 0 for a size that is not a power of two in the usable range.
func log2BlockSize(size int) int {
	for exp := 2; exp <= 10; exp++ {
		if size == 1<<exp {
			return exp
		}
	}
	return 0
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// maxPrecision returns the maximum precision across all components.
func (e *encoder) maxPrecision() int {
	m := 0
	for _, p := range e.componentPrecision {
		if p > m {
			m = p
		}
	}
	return m
}

// newEncoder creates a new encoder.
func newEncoder(w io.Writer, img image.Image, options *Options) *encoder {
	bounds := img.Bounds()
	return &encoder{
		w:       w,
		img:     img,
		options: options,
		width:   bounds.Dx(),
		height:  bounds.Dy(),
	}
}

// encode encodes the image.
func (e *encoder) encode() error {
	// One component here: an image.Image has at most four.
	if err := checkGrid(e.width, e.height, 1, e.options); err != nil {
		return err
	}
	if err := checkBuffers(e.img); err != nil {
		return err
	}

	// Extract image data
	if err := e.extractImageData(); err != nil {
		return fmt.Errorf("extracting image data: %w", err)
	}

	// Apply preprocessing
	if err := e.preprocess(); err != nil {
		return fmt.Errorf("preprocessing: %w", err)
	}

	// Generate codestream
	cs, err := e.generateCodestream()
	if err != nil {
		return fmt.Errorf("generating codestream: %w", err)
	}

	return e.write(cs)
}

// write hands the codestream over in the format asked for, which is one of
// the two checkOptions lets through.
func (e *encoder) write(cs []byte) error {
	if e.options.Format == FormatJP2 {
		return e.writeJP2(cs)
	}
	_, err := e.w.Write(cs)
	return err
}

// extractImageData extracts pixel data from the source image.
func (e *encoder) extractImageData() error {
	bounds := e.img.Bounds()

	// Determine image properties based on type
	switch img := e.img.(type) {
	case *image.Gray:
		e.numComponents = 1
		e.componentPrecision = []int{8}
		e.componentSigned = []bool{false}
		e.componentData = make([][]int32, 1)
		e.componentData[0] = make([]int32, e.width*e.height)
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			for x := bounds.Min.X; x < bounds.Max.X; x++ {
				idx := (y-bounds.Min.Y)*e.width + (x - bounds.Min.X)
				e.componentData[0][idx] = int32(img.GrayAt(x, y).Y)
			}
		}

	case *image.Gray16:
		e.numComponents = 1
		e.componentPrecision = []int{16}
		e.componentSigned = []bool{false}
		e.componentData = make([][]int32, 1)
		e.componentData[0] = make([]int32, e.width*e.height)
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			for x := bounds.Min.X; x < bounds.Max.X; x++ {
				idx := (y-bounds.Min.Y)*e.width + (x - bounds.Min.X)
				e.componentData[0][idx] = int32(img.Gray16At(x, y).Y)
			}
		}

	case *image.RGBA:
		e.numComponents = 4
		e.opacity = box.ChannelPremultiplied
		e.componentPrecision = []int{8, 8, 8, 8}
		e.componentSigned = []bool{false, false, false, false}
		e.componentData = make([][]int32, 4)
		for c := 0; c < 4; c++ {
			e.componentData[c] = make([]int32, e.width*e.height)
		}
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			for x := bounds.Min.X; x < bounds.Max.X; x++ {
				idx := (y-bounds.Min.Y)*e.width + (x - bounds.Min.X)
				c := img.RGBAAt(x, y)
				e.componentData[0][idx] = int32(c.R)
				e.componentData[1][idx] = int32(c.G)
				e.componentData[2][idx] = int32(c.B)
				e.componentData[3][idx] = int32(c.A)
			}
		}

	case *image.RGBA64:
		e.numComponents = 4
		e.opacity = box.ChannelPremultiplied
		e.componentPrecision = []int{16, 16, 16, 16}
		e.componentSigned = []bool{false, false, false, false}
		e.componentData = make([][]int32, 4)
		for c := 0; c < 4; c++ {
			e.componentData[c] = make([]int32, e.width*e.height)
		}
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			for x := bounds.Min.X; x < bounds.Max.X; x++ {
				idx := (y-bounds.Min.Y)*e.width + (x - bounds.Min.X)
				c := img.RGBA64At(x, y)
				e.componentData[0][idx] = int32(c.R)
				e.componentData[1][idx] = int32(c.G)
				e.componentData[2][idx] = int32(c.B)
				e.componentData[3][idx] = int32(c.A)
			}
		}

	case *image.NRGBA:
		e.numComponents = 4
		e.opacity = box.ChannelOpacity
		e.componentPrecision = []int{8, 8, 8, 8}
		e.componentSigned = []bool{false, false, false, false}
		e.componentData = make([][]int32, 4)
		for c := 0; c < 4; c++ {
			e.componentData[c] = make([]int32, e.width*e.height)
		}
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			for x := bounds.Min.X; x < bounds.Max.X; x++ {
				idx := (y-bounds.Min.Y)*e.width + (x - bounds.Min.X)
				c := img.NRGBAAt(x, y)
				e.componentData[0][idx] = int32(c.R)
				e.componentData[1][idx] = int32(c.G)
				e.componentData[2][idx] = int32(c.B)
				e.componentData[3][idx] = int32(c.A)
			}
		}

	case *image.NRGBA64:
		e.numComponents = 4
		e.opacity = box.ChannelOpacity
		e.componentPrecision = []int{16, 16, 16, 16}
		e.componentSigned = []bool{false, false, false, false}
		e.componentData = make([][]int32, 4)
		for c := 0; c < 4; c++ {
			e.componentData[c] = make([]int32, e.width*e.height)
		}
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			for x := bounds.Min.X; x < bounds.Max.X; x++ {
				idx := (y-bounds.Min.Y)*e.width + (x - bounds.Min.X)
				c := img.NRGBA64At(x, y)
				e.componentData[0][idx] = int32(c.R)
				e.componentData[1][idx] = int32(c.G)
				e.componentData[2][idx] = int32(c.B)
				e.componentData[3][idx] = int32(c.A)
			}
		}

	default:
		if err := e.extractColors(); err != nil {
			return err
		}
	}

	// Apply precision override if specified.
	//
	// Down to fewer bits is a shift, v >> (n - p). That is what OpenJPEG's
	// scale_component does, and it is the inverse of the scaling up to 8 or
	// 16 bits that Decode applies to a file of p bits, v * (2^n - 1) /
	// (2^p - 1) truncated, which is OpenJPEG's as well. So an image Decode
	// returned, encoded at the depth the file had, holds the file's samples
	// again. The division this replaced, v * (2^p - 1) / (2^n - 1)
	// truncated, came out one count short wherever 2^p - 1 does not divide
	// 2^n - 1, which is at every depth but 1, 2, 4, 8 and 16.
	//
	// Up to more bits is the multiplication, as it was.
	if e.options.Precision > 0 {
		targetPrecision := e.options.Precision
		dstMax := int32((1 << targetPrecision) - 1)
		for c := 0; c < e.numComponents; c++ {
			if e.componentPrecision[c] == targetPrecision {
				continue
			}
			if shift := e.componentPrecision[c] - targetPrecision; shift > 0 {
				for i := range e.componentData[c] {
					e.componentData[c][i] >>= shift
				}
			} else {
				srcMax := int32((1 << e.componentPrecision[c]) - 1)
				for i := range e.componentData[c] {
					e.componentData[c][i] = e.componentData[c][i] * dstMax / srcMax
				}
			}
			e.componentPrecision[c] = targetPrecision
		}
	}

	return e.applySubsampling()
}

// storesPlanes reports whether an image of luma and chroma is stored as that:
// the Y, Cb and Cr of its colors, and not the red, green and blue
// color.YCbCrToRGB makes of them, which do not give them back (defect 148).
//
// It is where the file can say what the three are, and the caller has not
// asked for something else. A raw codestream has no label. Three components
// of one size without one are red, green and blue to Decode as to every other
// reader; planes whose chroma is subsampled are read as sYCC by their shape,
// by Decode (decoder.readAs) and by opj_decompress, which is a reading and no
// label, and an image at 4:4:4 has no such shape. So a raw codestream of an
// image.YCbCr is its RGB at every ratio. ColorSpaceSRGB asks for RGB by name,
// and so does a depth other than the 8 bits the planes have. Under any other
// label neither form is true, and labelRefusal refuses it.
func (e *encoder) storesPlanes() bool {
	if e.options.Format != FormatJP2 {
		return false
	}
	if e.namesColorSpace() && e.options.ColorSpace != ColorSpaceSYCC {
		return false
	}
	return e.options.Precision == 0 || e.options.Precision == 8
}

// planeGrid is the subsampling of an image stored as its planes where
// Options.ComponentSubsampling asks for none: the grid the image holds its
// chroma on (ycbcrGrid), so that each sample is stored once and where it is.
// The luma and an alpha are at full resolution.
func (e *encoder) planeGrid() []image.Point {
	if !e.ycc {
		return nil
	}
	dx, dy := ycbcrGrid(e.img)
	if dx == 1 && dy == 1 {
		return nil
	}
	grid := []image.Point{{X: 1, Y: 1}, {X: dx, Y: dy}, {X: dx, Y: dy}, {X: 1, Y: 1}}
	return grid[:e.numComponents]
}

// applySubsampling reduces each component to its own grid, after the planes
// have been read at the image's full resolution.
//
// Doing it here rather than in each image-type branch keeps one definition of
// what subsampling means to this encoder: component c keeps every XRsiz-th
// column of every YRsiz-th row, and its plane becomes
// ceil(width/XRsiz) by ceil(height/YRsiz) — the size a decoder derives from SIZ
// (A.5.1). Decimation rather than averaging, because the format specifies no
// filter and only decimation is a choice a decoder can invert exactly.
func (e *encoder) applySubsampling() error {
	e.compDX = make([]int, e.numComponents)
	e.compDY = make([]int, e.numComponents)
	e.compW = make([]int, e.numComponents)
	e.compH = make([]int, e.numComponents)
	for c := 0; c < e.numComponents; c++ {
		e.compDX[c], e.compDY[c] = 1, 1
		e.compW[c], e.compH[c] = e.width, e.height
	}

	subs := e.options.ComponentSubsampling
	if len(subs) == 0 {
		subs = e.planeGrid()
	}
	if len(subs) == 0 {
		return nil
	}
	if err := checkSubsamplingCount(e.options, e.numComponents); err != nil {
		return err
	}

	any := false
	for c, p := range subs {
		dx, dy := orDefault(p.X, 1), orDefault(p.Y, 1)
		if dx < 0 || dy < 0 || dx > 255 || dy > 255 {
			return fmt.Errorf("jpeg2000: Options.ComponentSubsampling[%d] is %dx%d, want factors of 1 to 255, or 0 for 1 "+
				"(ISO/IEC 15444-1 Table A.9)", c, p.X, p.Y)
		}
		e.compDX[c], e.compDY[c] = dx, dy
		if dx != 1 || dy != 1 {
			any = true
		}
	}
	if !any {
		return nil
	}

	for c := 0; c < e.numComponents; c++ {
		dx, dy := e.compDX[c], e.compDY[c]
		cw, ch := ceilDivInt(e.width, dx), ceilDivInt(e.height, dy)
		e.compW[c], e.compH[c] = cw, ch
		if dx == 1 && dy == 1 {
			continue
		}
		if cw <= 0 || ch <= 0 {
			return fmt.Errorf("jpeg2000: component %d subsamples to %dx%d", c, cw, ch)
		}
		src := e.componentData[c]
		dst := make([]int32, cw*ch)
		for y := 0; y < ch; y++ {
			for x := 0; x < cw; x++ {
				sx, sy := x*dx, y*dy
				if sx >= e.width {
					sx = e.width - 1
				}
				if sy >= e.height {
					sy = e.height - 1
				}
				dst[y*cw+x] = src[sy*e.width+sx]
			}
		}
		e.componentData[c] = dst
	}
	return nil
}

// extractFloatData extracts pixel data from a FloatImage, reinterpreting
// IEEE 754 float32 bits as int32 values for the integer wavelet pipeline.
func (e *encoder) extractFloatData() error {
	if e.floatImg == nil || len(e.floatImg.Components) == 0 {
		return fmt.Errorf("float image has no components")
	}
	if e.floatImg.Width <= 0 || e.floatImg.Height <= 0 {
		return fmt.Errorf("invalid float image size %dx%d", e.floatImg.Width, e.floatImg.Height)
	}
	if err := checkGrid(e.floatImg.Width, e.floatImg.Height, len(e.floatImg.Components), e.options); err != nil {
		return err
	}
	if err := checkFloatOptions(e.options, len(e.floatImg.Components), "EncodeFloat"); err != nil {
		return err
	}
	want := e.floatImg.Width * e.floatImg.Height
	for c, comp := range e.floatImg.Components {
		if len(comp) != want {
			return fmt.Errorf("float component %d has %d samples, want %d", c, len(comp), want)
		}
	}
	e.isFloat = true
	// A binary32 sample fills the whole int32 range once the NLT Type 3 point
	// transform has run, so its coefficients need a 64-bit word. See wide.go.
	e.wide = true
	e.numComponents = len(e.floatImg.Components)
	e.componentPrecision = make([]int, e.numComponents)
	e.componentSigned = make([]bool, e.numComponents)
	for c := 0; c < e.numComponents; c++ {
		e.componentPrecision[c] = 32
		e.componentSigned[c] = true
	}
	e.width = e.floatImg.Width
	e.height = e.floatImg.Height

	e.componentData = make([][]int32, e.numComponents)
	for c := 0; c < e.numComponents; c++ {
		e.componentData[c] = make([]int32, e.width*e.height)
		for i, f := range e.floatImg.Components[c] {
			e.componentData[c][i] = int32(math.Float32bits(f))
		}
	}

	return nil
}

// encodeFloat encodes a FloatImage.
func (e *encoder) encodeFloat() error {
	if err := e.extractFloatData(); err != nil {
		return fmt.Errorf("extracting float data: %w", err)
	}

	if err := e.preprocess(); err != nil {
		return fmt.Errorf("preprocessing: %w", err)
	}

	cs, err := e.generateCodestream()
	if err != nil {
		return fmt.Errorf("generating codestream: %w", err)
	}

	return e.write(cs)
}

// extractHalfData extracts pixel data from a HalfImage, reinterpreting the
// IEEE 754 binary16 bit patterns as signed 16-bit values (sign-extended into
// int32) for the integer wavelet pipeline.
func (e *encoder) extractHalfData() error {
	if e.halfImg == nil || len(e.halfImg.Components) == 0 {
		return fmt.Errorf("half image has no components")
	}
	if e.halfImg.Width <= 0 || e.halfImg.Height <= 0 {
		return fmt.Errorf("invalid half image size %dx%d", e.halfImg.Width, e.halfImg.Height)
	}
	if err := checkGrid(e.halfImg.Width, e.halfImg.Height, len(e.halfImg.Components), e.options); err != nil {
		return err
	}
	if err := checkFloatOptions(e.options, len(e.halfImg.Components), "EncodeHalf"); err != nil {
		return err
	}
	want := e.halfImg.Width * e.halfImg.Height
	for c, comp := range e.halfImg.Components {
		if len(comp) != want {
			return fmt.Errorf("half component %d has %d samples, want %d", c, len(comp), want)
		}
	}

	e.isFloat = true
	e.numComponents = len(e.halfImg.Components)
	e.componentPrecision = make([]int, e.numComponents)
	e.componentSigned = make([]bool, e.numComponents)
	for c := 0; c < e.numComponents; c++ {
		e.componentPrecision[c] = 16
		e.componentSigned[c] = true
	}
	e.width = e.halfImg.Width
	e.height = e.halfImg.Height

	e.componentData = make([][]int32, e.numComponents)
	for c := 0; c < e.numComponents; c++ {
		e.componentData[c] = make([]int32, want)
		for i, h := range e.halfImg.Components[c] {
			// Sign-extend: the half sign bit becomes the int32 sign bit, which
			// is what the NLT Type 3 transform keys off.
			e.componentData[c][i] = int32(int16(h))
		}
	}

	return nil
}

// encodeHalf encodes a HalfImage.
func (e *encoder) encodeHalf() error {
	if err := e.extractHalfData(); err != nil {
		return fmt.Errorf("extracting half data: %w", err)
	}

	if err := e.preprocess(); err != nil {
		return fmt.Errorf("preprocessing: %w", err)
	}

	cs, err := e.generateCodestream()
	if err != nil {
		return fmt.Errorf("generating codestream: %w", err)
	}

	return e.write(cs)
}

// extractInt16Data takes the samples of an Int16Image as they are. Each
// component is declared signed at the image's bit depth, so preprocess leaves
// out the DC level shift and the wavelet sees the signed values directly.
func (e *encoder) extractInt16Data() error {
	m := e.int16Img
	if m == nil || len(m.Components) == 0 {
		return fmt.Errorf("int16 image has no components")
	}
	if m.Width <= 0 || m.Height <= 0 {
		return fmt.Errorf("invalid int16 image size %dx%d", m.Width, m.Height)
	}
	if err := checkGrid(m.Width, m.Height, len(m.Components), e.options); err != nil {
		return err
	}
	depth := m.BitDepth
	if depth == 0 {
		depth = 16
	}
	if depth < 1 || depth > 16 {
		return fmt.Errorf("int16 image has BitDepth %d, want 1 to 16, or 0 for 16", m.BitDepth)
	}
	want := m.Width * m.Height
	lo, hi := -(int32(1) << (depth - 1)), int32(1)<<(depth-1)-1
	for c, comp := range m.Components {
		if len(comp) != want {
			return fmt.Errorf("int16 component %d has %d samples, want %d", c, len(comp), want)
		}
		// The codestream will say every sample fits depth bits. One that
		// does not would be coded anyway, into bit-planes the header does not
		// declare, and what a decoder makes of that is its own business.
		for i, v := range comp {
			if int32(v) < lo || int32(v) > hi {
				return fmt.Errorf("int16 component %d sample %d is %d, outside the %d-bit signed range %d to %d",
					c, i, v, depth, lo, hi)
			}
		}
	}

	e.numComponents = len(m.Components)
	e.componentPrecision = make([]int, e.numComponents)
	e.componentSigned = make([]bool, e.numComponents)
	e.componentData = make([][]int32, e.numComponents)
	for c := 0; c < e.numComponents; c++ {
		e.componentPrecision[c] = depth
		e.componentSigned[c] = true
		e.componentData[c] = make([]int32, want)
		for i, v := range m.Components[c] {
			e.componentData[c][i] = int32(v)
		}
	}
	e.width = m.Width
	e.height = m.Height

	return e.applySubsampling()
}

// encodeInt16 encodes an Int16Image.
func (e *encoder) encodeInt16() error {
	if err := e.extractInt16Data(); err != nil {
		return fmt.Errorf("extracting int16 data: %w", err)
	}

	if err := e.preprocess(); err != nil {
		return fmt.Errorf("preprocessing: %w", err)
	}

	cs, err := e.generateCodestream()
	if err != nil {
		return fmt.Errorf("generating codestream: %w", err)
	}

	return e.write(cs)
}

// preprocess applies preprocessing transforms.
func (e *encoder) preprocess() error {
	// Before any work, and before a byte is written: a file the decoder would
	// refuse to read is not written.
	if err := e.checkColorSpaceLabel(); err != nil {
		return err
	}
	if err := e.checkProfileMet(); err != nil {
		return err
	}

	// For float data, apply NLT Type 3 before anything else
	if e.isFloat {
		for c := 0; c < e.numComponents; c++ {
			nltType3(e.componentData[c], e.componentPrecision[c])
		}
	}

	// Apply DC level shift per component (skip signed components)
	for c := 0; c < e.numComponents; c++ {
		if !e.componentSigned[c] {
			mct.DCLevelShiftForward(e.componentData[c], e.componentPrecision[c])
		}
	}

	// A component whose coefficients do not fit int32 takes the 64-bit
	// transform chain instead of everything below.
	if e.wide {
		return e.preprocessWide()
	}

	// Apply MCT where mctApplies says it is used: to three components the
	// caller does not say are something other than red, green and blue,
	// unless the caller wants none.
	//
	// The transform mixes the first three components sample by sample, so they
	// must share a grid. Subsampling them differently makes that impossible,
	// and the format forbids the combination; applying it anyway read past the
	// end of the shorter plane.
	if e.numComponents >= 3 && e.mctApplies() {
		if e.options.Lossless {
			if e.maxPrecision() > 16 {
				mct.ForwardRCT32(e.componentData[0], e.componentData[1], e.componentData[2])
			} else {
				mct.ForwardRCT(e.componentData[0], e.componentData[1], e.componentData[2])
			}
		} else {
			// The ICT's output stays in floating point, because the only
			// thing that reads it is the 9/7 transform, which works in
			// floating point too. It used to be rounded to integers in
			// between. That put up to half a count of error into each of Y,
			// Cb and Cr before any quantization, which no step size could
			// then remove: at Quality 100, where a gray image decodes exactly
			// through OpenJPEG, an RGB one came back with a mean absolute
			// error of 0.32 counts, about a third of its samples off by one.
			e.ictData = make([][]float64, 3)
			for c := 0; c < 3; c++ {
				e.ictData[c] = make([]float64, len(e.componentData[c]))
				for i, v := range e.componentData[c] {
					e.ictData[c][i] = float64(v)
				}
			}
			mct.ForwardICT(e.ictData[0], e.ictData[1], e.ictData[2])
		}
	}

	// Apply DWT. The level count must match the COD marker exactly: one
	// fewer than the resolution count, including zero levels when only the
	// base resolution is coded.
	numLevels := e.numResolutions() - 1

	// Irreversible, tiled or not: transformIrreversible also applies the
	// explicit quantization the 9/7 path signals in QCD. It has to run here,
	// before any marker is written, because the step sizes QCD carries are
	// chosen from the coefficients of the whole image.
	if !e.options.Lossless {
		return e.transformIrreversible(numLevels)
	}

	// Reversible, tiled or not, and here for the same reason: the guard bits
	// QCD carries are measured from the coefficients of the whole image.
	return e.transformReversible(numLevels)
}

// planeDims returns the dimensions of one component's sample plane, which is
// the image's own size unless the component is subsampled.
func (e *encoder) planeDims(c int) (int, int) {
	if c < len(e.compW) && e.compW[c] > 0 && e.compH[c] > 0 {
		return e.compW[c], e.compH[c]
	}
	return e.width, e.height
}

// maxQuantIndexBits caps the magnitude of a quantization index. The HT block
// coder doubles the magnitude before coding it (val = t + t in the reference
// encoder), so an index must leave room for that doubling and for the sign in a
// 32-bit word.
const maxQuantIndexBits = 28

// maxBandMb caps Mb, the bit-plane count a subband may declare.
//
// A code-block signals numbps = 2, so its zero bit-plane count is Mb - 1, and
// the HT block decoder derives the position it places magnitudes at as
// p = 30 - (zero bit-planes). ISO/IEC 15444-15 leaves no room below that:
// OpenJPH takes its "p < 0" error path at 31 zero planes
// (ojph_block_decoder32.cpp:768) and OpenJPEG computes the same p. Mb of 31 or
// more therefore produces a file that this library reads back correctly and no
// other implementation does — measured, at eight resolution levels, as a decode
// in which 65151 of 65536 samples differ.
const maxBandMb = 30

// transformIrreversible applies the 9/7 wavelet transform and the Annex E
// quantizer, and records the QCD parameters the codestream must then carry.
//
// The step sizes cannot be chosen independently of the data: the QCD exponent
// fixes Mb, the number of bit-planes a subband is allowed to occupy, and the
// packet headers and the block coder both derive the coded magnitude range from
// it. So the coefficients are measured first, then the step sizes are widened
// if the indices would not fit, and only then are the guard bits set so that
// Mb covers what the block coder will actually emit.
//
// A tiled image goes through the same three steps, with "the coefficients"
// meaning those of every tile: there is one QCD for the codestream, so the
// measurement has to span all of them before the step sizes are fixed. The
// tiled path used to skip all of it — each tile was transformed while it was
// being coded, after QCD had been written, and quantized with a private step
// of 1/Quality that no marker carried. QCD then described coefficients the
// file did not contain: a smooth 96x64 image at the default quality in 32x32
// tiles decoded through OpenJPEG with a mean error of 38 and a maximum of 101,
// and through this library identically, since its decoder believed the same
// marker.
func (e *encoder) transformIrreversible(numLevels int) error {
	numRes := numLevels + 1
	prec := e.maxPrecision()

	parts, err := e.irreversibleParts(numLevels)
	if err != nil {
		return err
	}

	// Largest coefficient magnitude in each subband, over every tile and
	// component.
	//
	// The subband walk is per tile-component, at its own coordinates. A
	// subsampled component has a smaller plane and therefore smaller subbands
	// at the same indices, and a tile away from the origin has subbands of a
	// different size from a tile of the same dimensions at it (Equation B-15).
	numBands := 3*numLevels + 1
	bandMax := make([]float64, numBands)
	partMax := make([]float64, numBands*len(parts))
	inParallel(len(parts), func(i int) {
		p, bandMax := parts[i], partMax[i*numBands:(i+1)*numBands]
		stride := p.x1 - p.x0
		codestream.ForEachSubbandAt(p.x0, p.y0, p.x1, p.y1, numRes, func(sb codestream.SubbandRect) {
			if sb.Index >= len(bandMax) {
				return
			}
			m := bandMax[sb.Index]
			for y := 0; y < sb.H; y++ {
				row := (sb.Y0 + y) * stride
				for x := 0; x < sb.W; x++ {
					if v := math.Abs(p.coefs[row+sb.X0+x]); v > m {
						m = v
					}
				}
			}
			bandMax[sb.Index] = m
		})
	})
	for i, m := range partMax {
		bandMax[i%numBands] = math.Max(bandMax[i%numBands], m)
	}

	steps, guard := e.chooseSteps(parts, bandMax, numRes, prec)
	e.qcdGuardBits = guard
	e.qcdSteps = steps

	// Quantize, one step size per subband, with the same walk as above: the
	// rectangle a step size is applied to has to be the rectangle a decoder
	// will dequantize with it.
	inParallel(len(parts), func(i int) {
		p := parts[i]
		stride := p.x1 - p.x0
		codestream.ForEachSubbandAt(p.x0, p.y0, p.x1, p.y1, numRes, func(sb codestream.SubbandRect) {
			if sb.Index >= len(steps) {
				return
			}
			delta := steps[sb.Index].Delta(prec + codestream.BandGainLog2(sb.Res, sb.Detail))
			for y := 0; y < sb.H; y++ {
				row := (sb.Y0 + y) * stride
				for x := 0; x < sb.W; x++ {
					i := row + sb.X0 + x
					p.indices[i] = quantizeIndex(p.coefs[i], delta)
				}
			}
		})
	})
	return nil
}

// irrevPart is one tile-component on the irreversible path: its 9/7
// coefficients, where it sits, and where its quantization indices go.
type irrevPart struct {
	coefs          []float64 // Mallat layout, row-major, stride x1-x0
	x0, y0, x1, y1 int       // the tile-component's own absolute coordinates
	indices        []int32   // same layout as coefs
}

// irreversibleParts runs the 9/7 transform over every tile-component and
// returns the unquantized coefficients.
//
// An untiled image is one tile-component per component, at the origin, and its
// indices replace componentData in place. A tiled image is cut into
// tile-components, each transformed at its own absolute origin, and its
// indices go to irrevTiles for encodeTileAt to code.
func (e *encoder) irreversibleParts(numLevels int) ([]irrevPart, error) {
	tiled := e.numTiles() > 1
	if tiled {
		e.irrevTiles = make([][][]int32, e.numTiles())
		for idx := range e.irrevTiles {
			e.irrevTiles[idx] = make([][]int32, e.numComponents)
		}
	}

	tiles := e.numTiles()
	parts := make([]irrevPart, e.numComponents*tiles)
	planes := make([][]float64, e.numComponents)
	inParallel(e.numComponents, func(c int) {
		// The transform's input: the color transform's output where there
		// was one, the level-shifted samples otherwise.
		if c < len(e.ictData) {
			planes[c] = e.ictData[c]
			return
		}
		planes[c] = make([]float64, len(e.componentData[c]))
		for i, v := range e.componentData[c] {
			planes[c][i] = float64(v)
		}
	})
	inParallel(len(parts), func(i int) {
		c, idx := i/tiles, i%tiles
		plane := planes[c]
		pw, ph := e.planeDims(c)
		if !tiled {
			dwt.DecomposeMultiLevel97(plane, pw, ph, numLevels, inRanges)
			parts[i] = irrevPart{coefs: plane, x1: pw, y1: ph, indices: e.componentData[c]}
			return
		}
		cx0, cy0, cx1, cy1 := e.tileComponentBounds(idx, c)
		coefs, ok := cutTileComponent(plane, pw, cx0, cy0, cx1, cy1)
		if !ok {
			return
		}
		dwt.DecomposeMultiLevel97Tile(coefs, cx1-cx0, cy1-cy0, cx0, cy0, numLevels)
		indices := make([]int32, len(coefs))
		e.irrevTiles[idx][c] = indices
		parts[i] = irrevPart{
			coefs: coefs, x0: cx0, y0: cy0, x1: cx1, y1: cy1, indices: indices,
		}
	})
	for i, p := range parts {
		if p.coefs == nil {
			return nil, fmt.Errorf("tile %d: component %d is short of samples", i%tiles, i/tiles)
		}
	}
	e.ictData = nil
	return parts, nil
}

// guardBitsFor returns the guard-bit count Mb = G + ε_b − 1 needs so that it
// covers every subband. A conforming decoder rejects a code-block whose
// per-quad exponent U_q exceeds Mb, and the HT coder emits U_q equal to the bit
// count of twice the index magnitude, one more than the magnitude itself.
func guardBitsFor(bandMax []float64, steps []codestream.StepSize, numRes, prec int) int {
	guard := 2
	for res := 0; res < numRes; res++ {
		details := 1
		if res > 0 {
			details = 3
		}
		for detail := 0; detail < details; detail++ {
			idx := codestream.BandIndex(res, detail)
			if idx >= len(steps) || idx >= len(bandMax) {
				continue
			}
			rb := prec + codestream.BandGainLog2(res, detail)
			bits := magnitudeBits(bandMax[idx] / steps[idx].Delta(rb))
			if g := bits + 2 - int(steps[idx].Exponent); g > guard {
				guard = g
			}
		}
	}
	if guard > 7 {
		guard = 7
	}
	return guard
}

// maxStepExponent returns the largest exponent in a step-size list.
func maxStepExponent(steps []codestream.StepSize) int {
	m := 0
	for _, s := range steps {
		if int(s.Exponent) > m {
			m = int(s.Exponent)
		}
	}
	return m
}

// indexBits returns the largest number of magnitude bits any quantization
// index will need under the given step sizes.
func indexBits(bandMax []float64, steps []codestream.StepSize, numRes, prec int) int {
	worst := 0
	for res := 0; res < numRes; res++ {
		details := 1
		if res > 0 {
			details = 3
		}
		for detail := 0; detail < details; detail++ {
			idx := codestream.BandIndex(res, detail)
			if idx >= len(steps) || idx >= len(bandMax) {
				continue
			}
			rb := prec + codestream.BandGainLog2(res, detail)
			if b := magnitudeBits(bandMax[idx] / steps[idx].Delta(rb)); b > worst {
				worst = b
			}
		}
	}
	return worst
}

// magnitudeBits returns the number of bits needed for the integer part of v.
// It reads v's exponent, which is exact. It used to round down math.Log2(v),
// whose last bit depends on the platform and which gave one bit too many just
// below most powers of two.
func magnitudeBits(v float64) int {
	if !(v >= 1) {
		return 0
	}
	if math.IsInf(v, 0) {
		return 63
	}
	_, bits := math.Frexp(v) // v = f * 2^bits, f in [0.5, 1)
	return bits
}

// checkTilePartDivision refuses a tile-part division the progression order
// cannot honour. One tile-part per resolution needs each resolution's packets
// to be contiguous, which RPCL and RLCP guarantee and LRCP does only with a
// single layer. PCRL and CPRL interleave resolutions inside every position or
// component, so a "tile-part per resolution" there would be a tile-part per
// packet run, which is not what was asked for.
func (e *encoder) checkTilePartDivision() error {
	if !e.options.TilePartsPerResolution {
		return nil
	}
	switch e.options.ProgressionOrder {
	case RPCL, RLCP:
		return nil
	case LRCP:
		if e.options.NumLayers <= 1 {
			return nil
		}
		return fmt.Errorf("jpeg2000: TilePartsPerResolution with LRCP needs a single quality layer, got %d", e.options.NumLayers)
	default:
		return fmt.Errorf("jpeg2000: TilePartsPerResolution needs RPCL, RLCP or single-layer LRCP progression, got %s", e.options.ProgressionOrder)
	}
}

// generateCodestream generates the JPEG 2000 codestream.
func (e *encoder) generateCodestream() ([]byte, error) {
	if err := e.checkTilePartDivision(); err != nil {
		return nil, err
	}

	var buf []byte

	// SOC marker
	buf = append(buf, 0xFF, 0x4F)

	// SIZ marker
	siz := e.generateSIZ()
	buf = append(buf, siz...)

	// CAP marker (required for HTJ2K mode)
	if e.htCoder() {
		cap := e.generateCAP()
		buf = append(buf, cap...)
	}

	// COD marker
	cod := e.generateCOD()
	buf = append(buf, cod...)

	// QCD marker
	qcd := e.generateQCD()
	buf = append(buf, qcd...)

	// NLT markers (for float encoding)
	if e.isFloat {
		nlt := e.generateNLT()
		buf = append(buf, nlt...)
	}

	// Comment marker (optional)
	if e.options.Comment != "" {
		com, err := e.generateCOM()
		if err != nil {
			return nil, err
		}
		buf = append(buf, com...)
	}

	// Generate tile data.
	//
	// TLM lists every tile-part's length and lives in the main header, so the
	// tiles have to exist before the header is complete. They are assembled
	// here and the marker is spliced in above them rather than appended, which
	// is the whole point: a reader gets the tile-part map without seeking to
	// the end of the file.
	tileData, err := e.generateTiles()
	if err != nil {
		return nil, err
	}
	if e.options.WritePacketLengths || e.options.WriteTilePartLengths {
		tlm, err := generateTLM(e.tilePartIdx, e.tilePartLen)
		if err != nil {
			return nil, err
		}
		buf = append(buf, tlm...)
	}
	buf = append(buf, tileData...)

	// EOC marker
	buf = append(buf, 0xFF, 0xD9)

	return buf, nil
}

// generateSIZ generates the SIZ marker segment.
func (e *encoder) generateSIZ() []byte {
	numComp := e.numComponents

	// Length = 38 + 3*numComponents
	length := 38 + 3*numComp

	buf := make([]byte, 2+length)
	binary.BigEndian.PutUint16(buf[0:2], uint16(codestream.SIZ))
	binary.BigEndian.PutUint16(buf[2:4], uint16(length))

	// Rsiz: the profile, or what the file declares by itself. No profile goes
	// with an HT file or with one of float or half samples.
	binary.BigEndian.PutUint16(buf[4:6], uint16(e.options.Profile|declaredCapabilities(e.htCoder(), e.isFloat)))

	// Image dimensions
	binary.BigEndian.PutUint32(buf[6:10], uint32(e.width))
	binary.BigEndian.PutUint32(buf[10:14], uint32(e.height))

	// Image offset (0, 0)
	binary.BigEndian.PutUint32(buf[14:18], 0)
	binary.BigEndian.PutUint32(buf[18:22], 0)

	// Tile size
	tileWidth, tileHeight := e.tileDims()
	binary.BigEndian.PutUint32(buf[22:26], uint32(tileWidth))
	binary.BigEndian.PutUint32(buf[26:30], uint32(tileHeight))

	// Tile offset
	binary.BigEndian.PutUint32(buf[30:34], 0)
	binary.BigEndian.PutUint32(buf[34:38], 0)

	// Number of components
	binary.BigEndian.PutUint16(buf[38:40], uint16(numComp))

	// Component info
	for c := 0; c < numComp; c++ {
		offset := 40 + c*3
		// Ssiz: bit depth (precision - 1, with sign bit)
		ssiz := uint8(e.componentPrecision[c] - 1)
		if e.componentSigned[c] {
			ssiz |= 0x80
		}
		buf[offset] = ssiz
		// XRsiz, YRsiz: subsampling
		dx, dy := 1, 1
		if c < len(e.compDX) {
			dx, dy = e.compDX[c], e.compDY[c]
		}
		buf[offset+1] = uint8(dx)
		buf[offset+2] = uint8(dy)
	}

	return buf
}

// generateCOD generates the COD marker segment.
// precinctExpsFor returns the precinct exponents this encoder writes at one
// resolution, and whether an explicit partition is in force at all. A list
// shorter than the resolution count repeats its last entry, which is what makes
// a single {7,7} mean "128x128 everywhere".
func (e *encoder) precinctExpsFor(res int) (int, int, bool) {
	ps := e.options.PrecinctSizes
	if len(ps) == 0 {
		return 15, 15, false
	}
	p := ps[len(ps)-1]
	if res < len(ps) {
		p = ps[res]
	}
	return int(p.WidthExp), int(p.HeightExp), true
}

func (e *encoder) generateCOD() []byte {
	numRes := e.numResolutions()

	// Base length is 12; an explicit precinct partition adds one byte per
	// resolution, which is the only variable-length part of SPcod.
	length := 12
	_, _, explicit := e.precinctExpsFor(0)
	if explicit {
		length += numRes
	}

	buf := make([]byte, 2+length)
	binary.BigEndian.PutUint16(buf[0:2], uint16(codestream.COD))
	binary.BigEndian.PutUint16(buf[2:4], uint16(length))

	// Scod: coding style
	scod := uint8(0)
	if e.options.EnableSOP {
		scod |= codestream.CodingStyleSOP
	}
	if e.options.EnableEPH {
		scod |= codestream.CodingStyleEPH
	}
	if explicit {
		scod |= codestream.CodingStylePrecincts
	}
	buf[4] = scod

	// SGcod
	buf[5] = uint8(e.options.ProgressionOrder) // Progression order
	numLayers := e.options.NumLayers
	if numLayers <= 0 {
		numLayers = 1
	}
	binary.BigEndian.PutUint16(buf[6:8], uint16(numLayers))

	// MCT applies to the first three components and requires that they exist
	// and share one geometry. Signalling it on a 1- or 2-component image
	// produces a stream a conforming decoder rejects: OpenJPH reports the
	// second and third components as (0,0)-(0,0) and refuses the tile. This
	// was previously set unconditionally, contradicting its own comment.
	//
	// The field is written from the same answer preprocess transformed by,
	// mctApplies, so it says what was done to the samples.
	if e.numComponents >= 3 && e.mctApplies() {
		buf[8] = 1
	}

	// SPcod
	buf[9] = uint8(numRes - 1) // Number of decomposition levels

	// Code-block size, from the single source of truth the tile encoder also
	// uses.
	cbWidth, cbHeight := e.codeBlockExponents()

	buf[10] = uint8(cbWidth - 2)  // Code-block width exponent
	buf[11] = uint8(cbHeight - 2) // Code-block height exponent

	// Code-block style flags
	cbStyle := uint8(0)
	if e.htCoder() {
		cbStyle |= codestream.CodeBlockHT // Set HTJ2K flag (0x40)
	}
	buf[12] = cbStyle

	if e.options.Lossless {
		buf[13] = 1 // 5-3 reversible wavelet
	} else {
		buf[13] = 0 // 9-7 irreversible wavelet
	}

	// Cprecincts: one byte per resolution, PPx in the low nibble and PPy in
	// the high one, lowest resolution first.
	if explicit {
		for r := 0; r < numRes; r++ {
			ppx, ppy, _ := e.precinctExpsFor(r)
			buf[14+r] = uint8(ppx&0x0F) | uint8((ppy&0x0F)<<4)
		}
	}

	return buf
}

// generateQCD generates the QCD marker segment.
func (e *encoder) generateQCD() []byte {
	numRes := e.numResolutions()

	// Calculate number of subbands
	numBands := 3*(numRes-1) + 1

	var buf []byte
	if e.options.Lossless {
		// No quantization
		length := 3 + numBands
		buf = make([]byte, 2+length)
		binary.BigEndian.PutUint16(buf[0:2], uint16(codestream.QCD))
		binary.BigEndian.PutUint16(buf[2:4], uint16(length))

		if e.wide {
			// The magnitude budget was measured from the transformed
			// coefficients; see setWideMagnitudeBudget.
			buf[4] = codestream.QuantizationNone | uint8(e.wideGuard)<<5
			for i := 0; i < numBands; i++ {
				exp := 31
				if i < len(e.wideMb) {
					exp = e.wideMb[i] - e.wideGuard + 1
				}
				buf[5+i] = uint8(clampInt(exp, 0, 31)) << 3
			}
			return buf
		}

		// Sqcd: no quantization, and the guard bits transformReversible
		// measured the coefficients to need. SPqcd: one exponent per subband,
		// the precision plus the band's Table E.1 gain. Mb = G + exponent - 1
		// is then at least the bit-planes the block coder will emit for every
		// subband, which is what a decoder holds each code-block to: the MQ
		// coder's plane count, and the per-quad exponent U_q of the HT coder.
		// A precision on this path is at most 16, so the exponent is at most
		// 18 and fits its five bits.
		buf[4] = codestream.QuantizationNone | uint8(e.reversibleGuard())<<5
		for i, exp := range reversibleExponents(numRes, e.maxPrecision()) {
			buf[5+i] = uint8(exp) << 3
		}
	} else {
		// Scalar expounded quantization: an exponent/mantissa pair per
		// subband, in the order LL, then HL, LH, HH of each resolution level
		// (ISO/IEC 15444-1 A.6.4, Table A.28 style 2).
		//
		// This used to declare style 1, scalar derived, and then write a
		// single sixteen-bit field that was neither an exponent nor a
		// mantissa but (100 - quality) * 256. OpenJPH refuses the file
		// outright — "Scalar derived quantization is not supported yet in QCD
		// marker", ojph_params.cpp:1926 — and a decoder that did accept it
		// would derive step sizes unrelated to the ones the encoder used,
		// because nothing on the encoding side ever read that field back.
		guard, steps := e.quantizationParameters()

		length := 3 + 2*numBands
		buf = make([]byte, 2+length)
		binary.BigEndian.PutUint16(buf[0:2], uint16(codestream.QCD))
		binary.BigEndian.PutUint16(buf[2:4], uint16(length))
		buf[4] = codestream.QuantizationScalarExpounded | (uint8(guard) << 5)
		for i := 0; i < numBands; i++ {
			var s codestream.StepSize
			if i < len(steps) {
				s = steps[i]
			}
			binary.BigEndian.PutUint16(buf[5+2*i:7+2*i],
				uint16(s.Exponent)<<11|(s.Mantissa&0x07FF))
		}
	}

	return buf
}

// quantizationParameters returns the guard-bit count and per-subband step sizes
// the irreversible path settled on. transformIrreversible always runs before
// any marker is written; the fallback keeps a caller that reaches here without
// having transformed anything from writing a zero-length step-size list.
func (e *encoder) quantizationParameters() (int, []codestream.StepSize) {
	if len(e.qcdSteps) > 0 {
		return e.qcdGuardBits, e.qcdSteps
	}
	numRes := e.numResolutions()
	prec := e.maxPrecision()
	return 2, packStepSizes(idealStepSizes(numRes, e.options.Quality, prec), numRes, prec)
}

// generateCOM generates the COM marker segment.
func (e *encoder) generateCOM() ([]byte, error) {
	text, rcom, err := comment(e.options.Comment)
	if err != nil {
		return nil, err
	}
	length := 4 + len(text)

	buf := make([]byte, 2+length)
	binary.BigEndian.PutUint16(buf[0:2], uint16(codestream.COM))
	binary.BigEndian.PutUint16(buf[2:4], uint16(length))
	binary.BigEndian.PutUint16(buf[4:6], rcom)
	copy(buf[6:], text)

	return buf, nil
}

// generateCAP generates the CAP (extended capabilities) marker segment.
// This marker is required for HTJ2K mode to signal the use of the
// High-Throughput block coder.
func (e *encoder) generateCAP() []byte {
	// CAP marker format:
	// - Marker (2 bytes): 0xFF50
	// - Length (2 bytes): 8 (length field + Pcap + one Ccap)
	// - Pcap (4 bytes): capabilities flags
	// - Ccap (2 bytes): parameters for the capability Pcap signalled
	// Total: 10 bytes
	//
	// Part 15 requires one 16-bit Ccap field per bit set in Pcap. Emitting
	// Pcap alone produces a marker a conforming decoder rejects.
	length := 8 // Length includes itself, Pcap and Ccap

	buf := make([]byte, 10)
	binary.BigEndian.PutUint16(buf[0:2], uint16(codestream.CAP))
	binary.BigEndian.PutUint16(buf[2:4], uint16(length))
	binary.BigEndian.PutUint32(buf[4:8], codestream.CapPcapHTJ2K)
	binary.BigEndian.PutUint16(buf[8:10], e.ccap15())

	return buf
}

// generateNLT generates NLT marker segments for float encoding.
// One NLT marker is written per component.
func (e *encoder) generateNLT() []byte {
	var buf []byte
	for c := 0; c < e.numComponents; c++ {
		// ISO/IEC 15444-2 A.3.10 / 15444-15 Annex A:
		//   NLT   marker 0xFF76
		//   Lnlt  2 bytes, counting itself: 2 + 2 + 1 + 1 = 6
		//   Cnlt  2 bytes, the component index (0xFFFF means all components)
		//   BDnlt 1 byte, bit 7 = signed, bits 0-6 = depth-1
		//   Tnlt  1 byte, 3 = binary complement (the float/half transform)
		// Cnlt is sixteen bits wide unconditionally; writing it as one byte
		// makes Lnlt 5 and OpenJPH rejects the segment outright
		// ("Unsupported NLT type", ojph_params.cpp:2256, which requires
		// length == 6). This repository's own parser requires 6 as well.
		marker := make([]byte, 8)
		binary.BigEndian.PutUint16(marker[0:2], uint16(codestream.NLT))
		binary.BigEndian.PutUint16(marker[2:4], 6)         // Lnlt
		binary.BigEndian.PutUint16(marker[4:6], uint16(c)) // Cnlt
		bdnlt := uint8(e.componentPrecision[c] - 1)
		if e.componentSigned[c] {
			bdnlt |= 0x80
		}
		marker[6] = bdnlt
		marker[7] = 3 // Tnlt: type 3, binary complement
		buf = append(buf, marker...)
	}
	return buf
}

// generateTiles generates the tile-part segments, one per tile.
//
// A tile grid larger than 1x1 used to be signalled in SIZ and then ignored:
// the encoder emitted a single tile-part holding packets for the whole image,
// which every conforming decoder reads as tile 0 of a grid it was told is
// smaller, so it runs out of geometry inside the first code-block. See
// encodeTileGrid.
func (e *encoder) generateTiles() ([]byte, error) {
	if e.numTiles() > 1 {
		return e.encodeTileGrid()
	}
	return e.encodeTile(0)
}

// codeBlockJob represents a code-block encoding job for parallel processing.
type codeBlockJob struct {
	index int // Order in output
	// Exactly one of data and data64 is set. data64 carries a code-block whose
	// coefficients need more than 32 bits; see wide.go.
	data     []int32
	data64   []int64
	width    int
	height   int
	bandType int

	// Packet grouping. A T2 packet covers one precinct of one (component,
	// resolution), so each code-block must know which precinct it belongs to
	// as well as where it sits inside it. Without an explicit partition there
	// is one precinct per resolution and prec is always 0.
	comp     int
	res      int
	bandIdx  int
	prec     int
	cbx, cby int
}

// codeBlockResult holds the encoded result.
type codeBlockResult struct {
	index       int
	encoded     []byte
	numBPS      int
	truncPoints []int // byte position after each complete bit-plane
}

// computeNumBPS computes the number of bit-planes from absolute values.
func computeNumBPS(data []int32) int {
	maxVal := int32(0)
	for _, v := range data {
		abs := v
		if abs < 0 {
			if abs == math.MinInt32 {
				abs = math.MaxInt32
			} else {
				abs = -abs
			}
		}
		if abs > maxVal {
			maxVal = abs
		}
	}
	if maxVal == 0 {
		return 0
	}
	numBPS := 0
	for maxVal > 0 {
		numBPS++
		maxVal >>= 1
	}
	return numBPS
}

// encodeTile encodes the whole image as a single tile-part.
func (e *encoder) encodeTile(tileIdx int) ([]byte, error) {
	jobs, layout := e.collectJobs(e.componentData, e.wideData, 0, 0, e.width, e.height)
	encoded, numBPS, passes := e.encodeJobs(jobs)
	data, pktLens, breaks := e.assembleTileData(layout, jobs, encoded, numBPS, passes)
	return e.createTileParts(tileIdx, data, pktLens, breaks)
}

// bandLayout is the code-block grid of one subband.
type bandLayout struct {
	cbX, cbY int
}

// precLayout is the code-block partition of one precinct: one bandLayout per
// band of the resolution the precinct belongs to.
type precLayout struct {
	bands []bandLayout
}

// resLayout is the code-block partition of one resolution of one
// tile-component. A resolution with no samples has no precinct and therefore
// contributes no packet at all (ISO/IEC 15444-1 B.6), which is what present
// records; that is not the same as a resolution whose bands happen to be
// empty, and a decoder that reads a packet for it desynchronises.
type resLayout struct {
	present   bool
	precincts []precLayout
}

// tileLayout holds the resolution layouts of every component of one tile.
type tileLayout struct {
	numRes int
	res    []resLayout
	// The tile's own coordinates. The positional progression orders walk image
	// coordinates rather than precinct indices, so the packet writer needs
	// them as much as the reader does.
	x0, y0, x1, y1 int
}

func newTileLayout(numComp, numRes int) *tileLayout {
	return &tileLayout{numRes: numRes, res: make([]resLayout, numComp*numRes)}
}

func (l *tileLayout) at(c, r int) *resLayout { return &l.res[c*l.numRes+r] }

// collectJobs builds the code-block encoding jobs for one tile, along with the
// code-block partition its packet headers have to describe.
//
// comps holds one wavelet-transformed array per component, each the size of a
// tile spanning [x0, x1) x [y0, y1) in image coordinates. Every subband size
// and offset is derived from those absolute coordinates, because that is what
// ISO/IEC 15444-1 B.5 derives them from; passing the whole image reproduces
// the single-tile case exactly. tileBands is the single description of that
// geometry, and the decoder walks the same one.
//
// Exactly one of comps and comps64 is non-nil: comps64 carries a component
// whose coefficients need more than 32 bits, which is the binary32 case. The
// geometry below is shared deliberately — the code-block partition and the
// packet layout must not be able to differ between the two widths.
func (e *encoder) collectJobs(comps [][]int32, comps64 [][]int64, x0, y0, x1, y1 int) ([]codeBlockJob, *tileLayout) {
	numRes := e.numResolutions()
	numComps := len(comps)
	if comps64 != nil {
		numComps = len(comps64)
	}

	// Code-block size, from the same source of truth generateCOD writes into
	// the codestream. If these disagree the decoder partitions the subbands
	// differently and reconstructs garbage.
	cbWidthExp, cbHeightExp := e.codeBlockExponents()
	cbWidth := 1 << cbWidthExp
	cbHeight := 1 << cbHeightExp

	layout := newTileLayout(numComps, numRes)
	layout.x0, layout.y0, layout.x1, layout.y1 = x0, y0, x1, y1
	var jobs []codeBlockJob

	// The partition comes from precinctsFor, the same function the decoder
	// reads packet headers against. One definition, walked from both ends:
	// a writer and a reader with their own copies of this arithmetic is how
	// the code-block partition drifted before, and the drift is invisible to a
	// round trip because both ends move together.
	for c := 0; c < numComps; c++ {
		// Each component has its own grid. The tile's coordinates are on the
		// reference grid, and a component subsampled by XRsiz covers
		// ceil(x/XRsiz) of it (B.3), so every subband, precinct and code-block
		// below is derived from the component's own corners rather than from
		// the tile's. With no subsampling the two are the same and this is the
		// geometry the encoder always used.
		dx, dy := 1, 1
		if c < len(e.compDX) {
			dx, dy = e.compDX[c], e.compDY[c]
		}
		cx0, cy0 := ceilDivInt(x0, dx), ceilDivInt(y0, dy)
		cx1, cy1 := ceilDivInt(x1, dx), ceilDivInt(y1, dy)
		stride := cx1 - cx0

		for res := 0; res < numRes; res++ {
			ppx, ppy, _ := e.precinctExpsFor(res)
			precincts := precinctsFor(cx0, cy0, cx1, cy1, numRes, res, cbWidth, cbHeight, ppx, ppy)
			if precincts == nil {
				continue
			}
			rl := layout.at(c, res)
			rl.present = true
			rl.precincts = make([]precLayout, len(precincts))

			for p, pbands := range precincts {
				rl.precincts[p].bands = make([]bandLayout, len(pbands))
				for b, bg := range pbands {
					rl.precincts[p].bands[b] = bandLayout{cbX: bg.cbX, cbY: bg.cbY}

					for cby := 0; cby < bg.cbY; cby++ {
						by0 := max(bg.sb.y0, (bg.firstY+cby)*bg.cbH)
						by1 := endWithin((bg.firstY+cby)*bg.cbH, bg.cbH, bg.sb.y1)
						for cbx := 0; cbx < bg.cbX; cbx++ {
							bx0 := max(bg.sb.x0, (bg.firstX+cbx)*bg.cbW)
							bx1 := endWithin((bg.firstX+cbx)*bg.cbW, bg.cbW, bg.sb.x1)
							w, h := bx1-bx0, by1-by0
							if w <= 0 || h <= 0 {
								continue
							}
							ox := bg.sb.ox + bx0 - bg.sb.x0
							oy := bg.sb.oy + by0 - bg.sb.y0

							var narrow []int32
							var wide []int64
							if comps64 != nil {
								wide = extractCodeBlock(comps64[c], stride, ox, oy, w, h)
							} else {
								narrow = extractCodeBlock(comps[c], stride, ox, oy, w, h)
							}
							jobs = append(jobs, codeBlockJob{
								index:    len(jobs),
								data:     narrow,
								data64:   wide,
								width:    w,
								height:   h,
								bandType: bg.bandType,
								comp:     c,
								res:      res,
								bandIdx:  b,
								prec:     p,
								cbx:      cbx,
								cby:      cby,
							})
						}
					}
				}
			}
		}
	}
	return jobs, layout
}

// encodeJobs runs the block coder over every job, in parallel when there is
// enough work for it, and returns the encoded segments in job order along with
// the magnitude bit count and coding-pass count of each.
func (e *encoder) encodeJobs(jobs []codeBlockJob) ([][]byte, []int, [][]int) {
	encoded := make([][]byte, len(jobs))
	numBPS := make([]int, len(jobs))
	truncPoints := make([][]int, len(jobs))

	// Sequential encoding for small job counts or single-threaded mode.
	// Set GOMAXPROCS=1 to force single-threaded encoding.
	if len(jobs) <= 4 || runtime.GOMAXPROCS(0) == 1 {
		for i, job := range jobs {
			numBPS[i] = jobNumBPS(job)
			encoded[i], truncPoints[i] = e.encodeCodeBlock(job)
		}
		return encoded, numBPS, truncPoints
	}

	// Parallel encoding - use all available cores
	numWorkers := runtime.GOMAXPROCS(0)
	if numWorkers > len(jobs) {
		numWorkers = len(jobs)
	}

	// Pre-fill job channel before starting workers to reduce contention
	jobChan := make(chan codeBlockJob, len(jobs))
	for _, job := range jobs {
		jobChan <- job
	}
	close(jobChan)

	resultChan := make(chan codeBlockResult, len(jobs))

	// Start workers
	var wg sync.WaitGroup
	for i := 0; i < numWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobChan {
				numBPS := jobNumBPS(job)
				// encodeCodeBlock selects the HT or MQ coder to match what the
				// COD/CAP markers declare, and returns copies that stay valid
				// after the coder goes back to its pool.
				encodedCopy, tpCopy := e.encodeCodeBlock(job)
				resultChan <- codeBlockResult{
					index:       job.index,
					encoded:     encodedCopy,
					numBPS:      numBPS,
					truncPoints: tpCopy,
				}
			}
		}()
	}

	// Wait for completion
	go func() {
		wg.Wait()
		close(resultChan)
	}()

	// Collect results in order
	for result := range resultChan {
		encoded[result.index] = result.encoded
		numBPS[result.index] = result.numBPS
		truncPoints[result.index] = result.truncPoints
	}

	return encoded, numBPS, truncPoints
}

// assembleTileData turns the encoded code-blocks of one tile into the bytes
// that follow its SOD marker.
func (e *encoder) assembleTileData(layout *tileLayout, jobs []codeBlockJob, encoded [][]byte, numBPS []int, truncPoints [][]int) ([]byte, []int, []tilePartBreak) {
	// Conforming T2 packets, verified end to end against both references:
	// OpenJPH decodes the HT output and OpenJPEG the Part 1 MQ output to the
	// exact source samples. Quality layers are real packets too — one per
	// (layer, resolution, component) — rather than the private per-layer
	// length table this encoder used to write.
	return e.buildStandardTileData(layout, jobs, encoded, numBPS, truncPoints)
}

// extractCodeBlock copies one code-block out of a tile-component's
// coefficient array, whose rows are stride samples apart.
func extractCodeBlock[T int32 | int64](data []T, stride, x, y, w, h int) []T {
	if w <= 0 || h <= 0 {
		return nil
	}
	out := make([]T, w*h)
	for row := 0; row < h; row++ {
		src := (y+row)*stride + x
		if src < 0 || src+w > len(data) {
			continue
		}
		copy(out[row*w:(row+1)*w], data[src:src+w])
	}
	return out
}

// tilePartBreak is where a tile's next tile-part begins: a byte offset into
// the tile's packet data, and the index of the first packet it holds.
type tilePartBreak struct {
	offset int
	packet int
}

// createTileParts cuts one tile's packet data into tile-parts at the given
// breaks and writes each with its own header. With no breaks the tile is a
// single tile-part.
//
// Packets never straddle a tile-part: the packet sequence simply continues in
// the next one (ISO/IEC 15444-1 A.4.2), so each tile-part's PLT lists only the
// packets it holds.
func (e *encoder) createTileParts(tileIdx int, data []byte, pktLens []int, breaks []tilePartBreak) ([]byte, error) {
	cuts := append([]tilePartBreak{{0, 0}}, breaks...)
	cuts = append(cuts, tilePartBreak{offset: len(data), packet: len(pktLens)})
	numParts := len(cuts) - 1
	var out []byte
	for i := 0; i < numParts; i++ {
		from, to := cuts[i], cuts[i+1]
		part, err := e.createTileHeader(tileIdx, i, numParts,
			data[from.offset:to.offset], pktLens[from.packet:to.packet])
		if err != nil {
			return nil, fmt.Errorf("tile %d, tile-part %d: %w", tileIdx, i, err)
		}
		out = append(out, part...)
	}
	return out, nil
}

// createTileHeader creates the tile-part header, optionally carrying the PLT
// segments that list this tile-part's packet lengths.
//
// PLT sits between the SOT segment and SOD, and its bytes count toward Psot,
// so the length has to be computed after the segments exist rather than from
// the tile data alone.
func (e *encoder) createTileHeader(tileIdx, partIdx, numParts int, tileData []byte, pktLens []int) ([]byte, error) {
	var plt []byte
	if e.options.WritePacketLengths {
		var err error
		if plt, err = generatePLT(pktLens); err != nil {
			return nil, err
		}
	}

	sotLength := 10
	tilePartLength := uint32(14 + len(plt) + len(tileData))

	header := make([]byte, 12, 14+len(plt))
	binary.BigEndian.PutUint16(header[0:2], uint16(codestream.SOT))
	binary.BigEndian.PutUint16(header[2:4], uint16(sotLength))
	binary.BigEndian.PutUint16(header[4:6], uint16(tileIdx))
	binary.BigEndian.PutUint32(header[6:10], tilePartLength)
	header[10] = uint8(partIdx)  // TPsot: tile-part index
	header[11] = uint8(numParts) // TNsot: number of tile-parts of this tile

	header = append(header, plt...)
	header = binary.BigEndian.AppendUint16(header, uint16(codestream.SOD))

	// Every tile-part's length, in order, is what TLM records.
	e.tilePartIdx = append(e.tilePartIdx, tileIdx)
	e.tilePartLen = append(e.tilePartLen, tilePartLength)

	return append(header, tileData...), nil
}

// writeJP2 writes a JP2 file.
func (e *encoder) writeJP2(codestream []byte) error {
	boxWriter := box.NewWriter(e.w)

	// Write signature
	if err := boxWriter.WriteSignature(); err != nil {
		return err
	}

	// Write file type box
	ftypBox := box.CreateFileTypeBox()
	if err := boxWriter.WriteBox(ftypBox); err != nil {
		return err
	}

	// The colorspace from the options, or by the number of components.
	colorspace := e.enumCS()

	// Write JP2 header. BPC is Ssiz's encoding: precision minus one, with
	// bit 7 for signed samples (ISO/IEC 15444-1 I.5.3.1). Leaving the sign
	// bit off for a signed codestream makes the box contradict SIZ.
	bpc := uint8(e.maxPrecision() - 1)
	allSigned := e.numComponents > 0
	for c := 0; c < e.numComponents; c++ {
		allSigned = allSigned && e.componentSigned[c]
	}
	if allSigned {
		bpc |= 0x80
	}
	jp2hBox := box.CreateJP2Header(
		uint32(e.width),
		uint32(e.height),
		uint16(e.numComponents),
		bpc,
		colorspace,
		e.channelDefinition()...,
	)
	if err := boxWriter.WriteBox(jp2hBox); err != nil {
		return err
	}

	// Write codestream
	jp2cBox := box.CreateCodestreamBox(codestream)
	if err := boxWriter.WriteBox(jp2cBox); err != nil {
		return err
	}

	return nil
}

// channelDefinition returns the channel definition box (T.800 I.5.3.6) for
// an image with an opacity channel, and nothing for any other: the colors in
// order, then the opacity, straight or premultiplied, for the whole image.
// It is the box OpenJPEG writes for an image with alpha (opj_jp2_setup_encoder).
// Without it a reader cannot tell the opacity from a color, nor straight from
// premultiplied, and this package wrote image.NRGBA and image.RGBA the same.
//
// An image with an opacity has three colors whatever its label:
// labelRefusal holds the label to that.
func (e *encoder) channelDefinition() []*box.Box {
	const colors = 3
	if e.opacity == 0 {
		return nil
	}
	defs := make([]box.ChannelDefinition, 0, e.numComponents)
	for c := 0; c < colors; c++ {
		defs = append(defs, box.ChannelDefinition{Channel: uint16(c), Type: box.ChannelColor, Assoc: uint16(c + 1)})
	}
	defs = append(defs, box.ChannelDefinition{Channel: uint16(colors), Type: e.opacity, Assoc: box.AssocWholeImage})
	contents := box.ChannelDefBytes(defs)
	return []*box.Box{{Type: box.TypeChannelDef, Length: uint64(8 + len(contents)), Contents: contents}}
}

// encodeCodeBlock encodes one code-block with the block coder that this
// codestream actually declares.
//
// This branch is the whole point: when HighThroughput is set the COD marker
// advertises the HT code-block style, the CAP marker declares Part 15 and Rsiz
// sets bit 14. Emitting Part 1 MQ-coded data under that signalling produces a
// file that only this library can read — every conforming decoder trusts the
// declaration, runs the HT block decoder over MQ bytes, recovers no
// coefficients and yields a flat mid-grey image. Round-trip tests cannot see
// it, because the same wrong choice is made on the way back in.
//
// The returned slice is always a fresh copy, so it stays valid after the coder
// is returned to its pool.
func (e *encoder) encodeCodeBlock(job codeBlockJob) ([]byte, []int) {
	data, width, height, bandType := job.data, job.width, job.height, job.bandType
	if job.data64 != nil {
		// A wide code-block is HT-only: the Part 1 MQ coder in this package
		// works on int32 coefficients, and a binary32 component's do not fit.
		out := entropy.EncodeCleanup64(job.data64, width, height)
		return out, []int{len(out)}
	}
	if e.htCoder() {
		ht := entropy.GetHTEncoder(width, height)
		ht.SetData(data)
		encoded := ht.Encode()
		out := make([]byte, len(encoded))
		copy(out, encoded)
		entropy.PutHTEncoder(ht)
		// The HT cleanup pass is a single coding pass, so there is one
		// truncation point and it sits at the end of the segment.
		return out, []int{len(out)}
	}

	t1 := entropy.GetT1(width, height)
	t1.SetData(data)
	encoded := t1.Encode(bandType)
	// Copy before pooling: Encode returns a view of the T1's internal mqBuf,
	// and the truncation points live on the T1 itself.
	out := make([]byte, len(encoded))
	copy(out, encoded)
	tp := t1.TruncationPoints()
	tpCopy := make([]int, len(tp))
	copy(tpCopy, tp)
	entropy.PutT1(t1)
	return out, tpCopy
}
