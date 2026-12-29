package jpeg2000

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"sort"
	"strings"

	"github.com/mrjoshuak/go-jpeg2000/internal/box"
	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
	"github.com/mrjoshuak/go-jpeg2000/internal/mct"
	"github.com/mrjoshuak/go-jpeg2000/internal/tcd"
)

// decoder handles JPEG 2000 decoding.
type decoder struct {
	r          *bufio.Reader
	format     Format
	header     *codestream.Header
	jp2Header  *box.JP2Header
	ftyp       *box.FileTypeBox // nil without one
	ext        *extendedFile    // nil for a file a JP2 or JPH reader reads
	codestream []byte
	// jp2Colors has the color of a JPH or JPX file read as a JP2 file's is,
	// which is how OpenJPEG reads it: Config.MatchOpenJPEG.
	jp2Colors bool
	// headersOnly says that only the headers are asked for, and opened is then
	// the codestream, not read yet, in place of codestream; see readHeaders.
	headersOnly bool
	opened      io.Reader

	// sampled says which components each tile is set up for (componentsIn),
	// and walk goes through the packets of each. Each is made on first use.
	sampled *sampledComponents
	walk    *packetWalk

	// tileParts maps a tile index to the byte ranges of its tile-parts' data,
	// in tile-part order, built once on first use. tilePartErr holds, for a
	// tile whose tile-parts are out of order, the error its decode returns.
	tileParts   map[int][][2]int
	tilePartErr map[int]error

	// tilePartHeaders maps a tile index to the byte ranges of the marker
	// segments in its tile-part headers, between each SOT segment and its SOD,
	// for the tile-parts that have any. tileHeaders holds, for a tile whose
	// tile-part headers change how it is decoded, the header in force for it;
	// every other tile is decoded from header. Both are filled by
	// checkSupported, which also replaces header with the main header as the
	// decode uses it, its COC folded in.
	tilePartHeaders map[int][][2]int
	tileHeaders     map[int]*codestream.Header
	supportChecked  bool

	// region is the decode area in output coordinates when one is in force,
	// and the count of code-block bytes decoded and skipped because of it.
	// The counts are what make "a region reads less than the whole" a
	// measurement rather than a claim.
	region *image.Rectangle
	// areaCorner is the corner of the decode area at full size, counted
	// from the image's: what region.Min is before any reduction.
	areaCorner   image.Point
	regionBytes  int
	skippedBytes int
	// resyncs counts how many times the packet walk lost its place and found
	// it again by an SOP marker segment (sopWalk). It is the only direct evidence that
	// resynchronisation happened rather than that the decode happened to
	// survive: the entropy coder tolerates a good deal of damage without
	// losing its place, so "it still decoded" proves nothing on its own.
	resyncs int
	// mqBlocks counts the Part 1 code-blocks entropy-decoded, and
	// truncatedBlocks those of them the packets gave fewer coding passes than
	// their bit-planes allow, which makes the decode approximate (partial).
	// They are also how a test knows that a fixture meant to exercise
	// truncation does.
	mqBlocks        int
	truncatedBlocks int

	// reduceRes is how many of the finest resolution levels the decode is not
	// reconstructing. Their code-blocks contribute nothing to the output and
	// are not entropy-decoded, which is most of the saving a reduced decode
	// exists for: the finest resolution alone carries about 72% of a
	// codestream's code-block bytes and the next about 22%.
	reduceRes int

	// tolerant says the decode goes past a deviation from the standard
	// rather than refusing it, and report, when the caller gave one, is
	// where it lists them; see tolerate. malformed holds the tile-parts that
	// indexTileParts found with a header, a PLT or a length that is wrong, and
	// misstated the tiles of those with a wrong length; cuts holds what it found
	// cut short, and openTile the tile whose last tile-part runs to an EOC
	// marker the codestream does not have, -1 for none: a packet the walk of
	// that tile finds cut is the codestream cut short.
	tolerant  bool
	report    *Report
	malformed []error
	misstated map[int]bool
	cuts      []error
	openTile  int
	// passedOver is how many tile-parts of each tile the codestream has and the
	// decode does not use, for a header that cannot be read, and nameless how many
	// more it has whose tile cannot be read. Both are of a tolerant decode.
	passedOver map[int]int
	nameless   int
	// partsDeclared is the number of tile-parts each tile says it has, for
	// those that say (TNsot, A.4.2), and ended says that an EOC marker follows
	// the last tile-part. indexTileParts finds both. short is the tiles without
	// all of theirs; see checkParts.
	partsDeclared map[int]int
	ended         bool
	short         listed
	// leftOut says the codestream did not have everything its headers
	// describe: a tolerated deviation, a tile with no data, or a tile whose
	// data ended before its last packet. See partial.
	leftOut bool
}

// newDecoder creates a new decoder, with the program's default tolerance: what
// reads the headers alone takes no Config, and is to have the verdict on a file
// that a decode without one has (defect 206).
func newDecoder(r io.Reader) *decoder {
	return &decoder{
		r:        bufio.NewReader(r),
		tolerant: tolerant(nil),
	}
}

// decode decodes the image.
func (d *decoder) decode(cfg *Config) (image.Image, error) {
	// Detect format and read headers
	if err := d.readFormat(); err != nil {
		return nil, fmt.Errorf("reading format: %w", err)
	}

	// Parse codestream header
	if err := d.parseCodestream(); err != nil {
		return nil, fmt.Errorf("parsing codestream: %w", err)
	}

	// Decode tiles
	img, err := d.decodeTiles(cfg)
	if err != nil {
		return nil, fmt.Errorf("decoding tiles: %w", err)
	}

	return img, nil
}

// readMetadata reads only the metadata without decoding.
func (d *decoder) readMetadata() (*Metadata, error) {
	if err := d.readHeaders(); err != nil {
		return nil, err
	}

	h := d.header
	if err := checkHeaderDescribes(h); err != nil {
		return nil, err
	}
	// SIZ allows a tile of up to 2^32-1, and a decode takes one on any target.
	if uint64(max(h.TileWidth, h.TileHeight)) > math.MaxInt {
		return nil, unsupportedf("Metadata of a tile of %dx%d, on a target where an int holds up to %d,", h.TileWidth, h.TileHeight, math.MaxInt)
	}
	m := &Metadata{
		Format:           d.format,
		Width:            int(h.ImageWidth - h.ImageXOffset),
		Height:           int(h.ImageHeight - h.ImageYOffset),
		NumComponents:    int(h.NumComponents),
		BitsPerComponent: make([]int, h.NumComponents),
		Signed:           make([]bool, h.NumComponents),
		Profile:          Profile(h.Profile),
		NumResolutions:   d.mostReduction() + 1,
		NumQualityLayers: int(h.CodingStyle.NumLayers),
		TileWidth:        int(h.TileWidth),
		TileHeight:       int(h.TileHeight),
		NumTilesX:        int(h.NumTilesX),
		NumTilesY:        int(h.NumTilesY),
		Comment:          h.Comment,
		ColorSpace:       ColorSpaceUnspecified, // Default for J2K without JP2 container
	}

	for i, c := range h.ComponentInfo {
		m.BitsPerComponent[i] = c.Precision()
		m.Signed[i] = c.IsSigned()
	}

	// Get color space from JP2 header if available
	m.ColorSpace = d.getColorSpace()
	if d.jp2Header != nil && d.jp2Header.ColorSpec != nil {
		m.ICCProfile = d.jp2Header.ColorSpec.ICCProfile
	}
	if cp := d.codePoints(); cp != nil {
		m.CodePoints = &ColorCodePoints{Primaries: cp.Primaries, Transfer: cp.Transfer, Matrix: cp.Matrix, FullRange: cp.FullRange}
		// A file every decode refuses is not converted.
		if plan, err := d.decodedPlan(); err == nil {
			m.CodePoints.Converted = convertsCodePoints(cp, len(plan.sources), plan.precision)
		}
	}

	return m, nil
}

// getColorSpace returns the ColorSpace from the JP2 header.
func (d *decoder) getColorSpace() ColorSpace {
	if d.jp2Header == nil || d.jp2Header.ColorSpec == nil {
		return ColorSpaceUnspecified
	}
	// A color specification by ICC profile (METH 2, T.800 Table I.9, and in
	// a JPH or JPX file METH 3) holds no EnumCS, and the field's zero is not a
	// number the file gave. OpenJPEG reports such a file as
	// OPJ_CLRSPC_UNKNOWN; the profile is in Metadata.ICCProfile. One by the
	// code points of H.273 (METH 5) holds none either, and has no constant:
	// they are in Metadata.CodePoints. A box of any other method is ignored,
	// as if absent (box.ParseJP2Header).
	if d.jp2Header.ColorSpec.Method != 1 {
		return ColorSpaceUnknown
	}

	switch d.jp2Header.ColorSpec.EnumeratedColorspace {
	case box.CSBilevel1, box.CSBilevel2:
		return ColorSpaceBilevel
	case box.CSGray:
		return ColorSpaceGray
	case box.CSSRGB:
		return ColorSpaceSRGB
	case box.CSsYCC:
		return ColorSpaceSYCC
	case box.CSYCbCr1:
		// YCbCr(1) of ISO/IEC 15444-2. It was reported as sYCC, because this
		// package wrote 1 for sYCC until defect 46 was fixed; it is a video
		// range encoding and not sYCC.
		return ColorSpaceYCbCr1
	case box.CSYCbCr2:
		return ColorSpaceYCbCr2
	case box.CSYCbCr3:
		return ColorSpaceYCbCr3
	case box.CSPhotoYCC:
		return ColorSpacePhotoYCC
	case box.CSCMY:
		return ColorSpaceCMY
	case box.CSCMYK:
		return ColorSpaceCMYK
	case box.CSYCCK:
		return ColorSpaceYCCK
	case box.CSCIELab:
		return ColorSpaceCIELab
	case box.CSCIEJab:
		return ColorSpaceCIEJab
	case box.CSeSRGB:
		return ColorSpaceESRGB
	case box.CSROMMRGB:
		return ColorSpaceROMMRGB
	case box.CSYPbPr1125:
		return ColorSpaceYPbPr60
	case box.CSYPbPr1250:
		return ColorSpaceYPbPr50
	case box.CSeSYCC:
		return ColorSpaceEYCC
	default:
		return ColorSpaceUnknown
	}
}

// readHeaders reads the format and the main header, and as little after them as
// the buffer in front of the input takes: the start of a file is enough for it.
//
// A JPX file that does not list jp2 or jph as compatible is the exception. Boxes
// after its codestream may say that it is more than one image, so it is read to
// its end as a decode reads it; see extendedFile.
func (d *decoder) readHeaders() error {
	d.headersOnly = true
	if err := d.readFormat(); err != nil {
		return err
	}
	return d.parseCodestream()
}

// readFormat detects the file format and reads file-level structures.
//
// It gives every reader of a stream its verdict on the first 12 bytes, which is
// the length of a signature box. Of an input that has fewer:
//
//   - the reader failed with an error of its own: that error, whatever came. The
//     file did not end, so it is not ErrTruncated.
//   - it ended, and what came is the start of a signature box or of a
//     codestream: ErrTruncated. No bytes at all are the start of either, and that
//     error wraps io.EOF as well.
//   - it ended, and what came is the start of neither: a file of another format.
func (d *decoder) readFormat() error {
	// Peek at first bytes to detect format
	magic, err := d.r.Peek(12)
	if err != nil {
		n := len(magic)
		if err != io.EOF {
			return fmt.Errorf("jpeg2000: reading the input failed %d bytes in: %w", n, err)
		}
		if n == 0 {
			return fmt.Errorf("jpeg2000: the file is empty: %w: %w", err, ErrTruncated)
		}
		if bytes.HasPrefix(jp2Signature, magic) ||
			bytes.HasPrefix(magic, []byte{0xFF, 0x4F}) || bytes.Equal(magic, []byte{0xFF}) {
			return fmt.Errorf("jpeg2000: the file ends %d bytes in: %w", n, ErrTruncated)
		}
		return errUnrecognized
	}

	// Check for JP2 signature
	if len(magic) >= 12 &&
		magic[0] == 0x00 && magic[1] == 0x00 && magic[2] == 0x00 && magic[3] == 0x0C &&
		magic[4] == 'j' && magic[5] == 'P' && magic[6] == ' ' && magic[7] == ' ' {
		d.format = FormatJP2
		return d.readJP2()
	}

	// Check for J2K codestream (SOC marker)
	if len(magic) >= 2 && magic[0] == 0xFF && magic[1] == 0x4F {
		d.format = FormatJ2K
		return d.readJ2K()
	}

	// A file type box and no signature box in front of it: a file of another
	// family, unless its brand is of this one.
	if string(magic[4:8]) == "ftyp" {
		switch brand := string(magic[8:12]); brand {
		case "jp2 ", "jpx ", "jph ":
			return fmt.Errorf("jpeg2000: the file starts with its file type box (ftyp, brand %q) and has no signature box (jP) in front of it; T.800 I.5.1 requires one", brand)
		}
		return unsupportedf("an ISO base media file such as HEIF (brand %q, ISO/IEC 15444-16)", magic[8:12])
	}

	return errUnrecognized
}

// errUnrecognized is of a file that starts as none this package reads.
var errUnrecognized = errors.New("unrecognized file format")

// jp2Signature is the JP2 signature box (ISO/IEC 15444-1 I.5.1).
var jp2Signature = []byte{0x00, 0x00, 0x00, 0x0C, 'j', 'P', ' ', ' ', 0x0D, 0x0A, 0x87, 0x0A}

// readJP2 reads a file of the JP2 family. One that d.ext judges is asked for its
// image header box behind its last box, wherever and for whatever its boxes
// end; any other is asked at its codestream (checkPlace).
func (d *decoder) readJP2() error {
	if err := d.readBoxes(); err != nil || d.ext == nil {
		return err
	}
	return d.checkImageHeader()
}

// readBoxes reads the boxes of a file as far as they are needed.
func (d *decoder) readBoxes() error {
	boxReader := box.NewReader(d.r)
	last := &box.Box{} // the box in front of the one that is read

	for {
		var b *box.Box
		var err error
		if d.headersOnly && d.ext == nil {
			b, d.opened, err = boxReader.ReadBoxOrOpen(box.TypeContCodestream)
		} else {
			b, err = boxReader.ReadBox()
		}
		if err == io.EOF {
			return notCome(last, noCodestreamBox)
		}
		if b != nil {
			if err := d.checkPlace(b.Type, last.Type); err != nil {
				return err
			}
			last = b
		}
		if d.opened != nil {
			return nil
		}
		// A codestream box that ends before its length says is a codestream
		// cut short: a tolerant decode reads what there is of it.
		if err != nil && b != nil && b.Type == box.TypeContCodestream && errors.Is(err, io.ErrUnexpectedEOF) {
			if err := d.tolerate(fmt.Errorf("jpeg2000: the codestream box is %d bytes long, "+
				"and the file ends %d bytes into its contents: %w", b.Length, len(b.Contents), ErrTruncated)); err != nil {
				return err
			}
			d.codestream = b.Contents
			if d.ext != nil {
				d.ext.hidden = true
			}
			return nil
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return cutInFront(b, last)
		}
		if err != nil {
			return boxError(err)
		}
		if b.Type != box.TypeContCodestream {
			if err := d.ext.check(b); err != nil {
				return err
			}
		}

		switch b.Type {
		case box.TypeJP2Signature:
			// Verify signature
			if len(b.Contents) < 4 ||
				b.Contents[0] != 0x0D || b.Contents[1] != 0x0A ||
				b.Contents[2] != 0x87 || b.Contents[3] != 0x0A {
				return fmt.Errorf("invalid JP2 signature")
			}

		case box.TypeFileType:
			// Parse file type box
			ftyp := &box.FileTypeBox{}
			if n := len(b.Contents); n < 8 || n%4 != 0 {
				err := fmt.Errorf("jpeg2000: the file type box (ftyp) has %d bytes of contents; T.800 I.5.2 requires 8, and 4 for each entry of its list", n)
				if n < 8 {
					return err // the brand and the version are not all there
				}
				if err := d.goPast(err); err != nil {
					return err
				}
			}
			if err := ftyp.Parse(b.Contents); err != nil {
				return err
			}
			if d.ext, err = newExtendedFile(ftyp, d.goPast); err != nil {
				return err
			}
			d.ftyp = ftyp

		case box.TypeJP2Header:
			if err := d.readHeaderBox(b); err != nil {
				return err
			}

		case box.TypeContCodestream:
			// Store codestream for later parsing
			d.codestream = b.Contents
			if d.ext != nil {
				d.ext.last = b
			}
			return d.readRest(boxReader)
		}
	}
}

// cutInFront is the error for a file that ends inside a box in front of its
// codestream: in the contents of b, or, where b is nil, in the length and type
// of the box behind last. There is no image without the codestream, whatever the
// tolerance.
func cutInFront(b, last *box.Box) error {
	if b == nil {
		return fmt.Errorf("jpeg2000: the file ends inside the length and type of the box behind its %q box: %w", last.Type, ErrTruncated)
	}
	return fmt.Errorf("jpeg2000: the %q box is %d bytes long, and the file ends %d bytes into its contents: %w",
		b.Type, b.Length, len(b.Contents), ErrTruncated)
}

// notCome is the error for a file that ends before a box it must have: the
// codestream or, in a JPX file, the image header. fault says which, and last is
// the last box there is all of. A file that never had the box and one that was cut
// in front of it are the same bytes, so as far as a reader can tell the file is
// cut short, and the error is ErrTruncated. It is not where last runs to the end
// of the file: more of the file would be more of that box, and never another one.
func notCome(last *box.Box, fault string) error {
	if last.ToEnd {
		return fmt.Errorf("jpeg2000: the file ends with its %q box, which has length 0 and takes all there is, and %s", last.Type, fault)
	}
	return fmt.Errorf("jpeg2000: the file ends behind its %q box, and %s: %w", last.Type, fault, ErrTruncated)
}

// readHeaderBox reads the JP2 header box.
func (d *decoder) readHeaderBox(b *box.Box) error {
	var methods []uint8
	if !d.jp2Colors {
		methods = d.ftyp.ColorMethods()
	}
	h, err := box.ParseJP2Header(b.Contents, methods...)
	if err := superBoxError(b, err); err != nil {
		return err
	}
	d.jp2Header = h
	if h.ImageHeader == nil {
		return nil // see checkPlace and checkImageHeader
	}
	if err := h.ImageHeader.Check(); err != nil {
		return d.goPast(superBoxError(b, err))
	}
	return nil
}

// readRest reads the boxes behind the first codestream of a file that d.ext
// judges: they may say that the file is more than one image, and the JP2
// header box may be among them. It reads nothing where d.ext is nil. A file that
// ends inside a box that is stepped over ends there, and so does one with bytes
// behind its last box that are too few for the length and type of another: the
// codestream is whole, and what is left names nothing. Whatever else stops the
// walk does name something, or hides what would, and is an error (defect 204);
// see restError.
//
// A box behind the codestream starts where the codestream's box ends, and that
// is where the codestream does: its box holds a complete one (T.800 I.5.4), whose
// last marker is EOC (A.4.4). Where it does not end so, the box states another
// length than it has, and nothing behind it can be read for what it is (defect
// 208). That is asked only of a file whose JP2 header box has not come in front of
// the codestream, since what its picture is depends on what is behind. With the
// header box in front, a codestream without an EOC marker, or with bytes behind
// it in its box, is read as in a JP2 file, and what that gives up is a layer
// header box, a second codestream or a second header box behind a codestream box
// of a wrong length: it is not seen, and the picture is the one a JP2 reader
// gives. A box with nothing behind it is not asked either: its codestream is read as a raw
// one is, and a box of LBox 0 runs to the end of the file (I.4). Nor is one with
// nothing in it, which the reader of the main header refuses.
func (d *decoder) readRest(r *box.Reader) error {
	if d.ext == nil {
		return nil
	}
	if len(d.codestream) == 0 {
		d.ext.hidden = true
		return nil
	}
	_, err := d.r.Peek(1)
	if err != nil && err != io.EOF {
		return err
	}
	if err == nil && d.jp2Header == nil && !bytes.HasSuffix(d.codestream, eoc) {
		d.ext.hidden = true
		return d.goPast(fmt.Errorf("jpeg2000: the codestream box holds %d bytes that do not end with an EOC marker, and the file goes on behind it, "+
			"so where the next box starts is not known; T.800 I.5.4 requires a complete codestream", len(d.codestream)))
	}
	for {
		b, err := r.ReadBoxIf(d.ext.wants)
		wanted := b != nil && d.ext.wants(b.Type)
		if b != nil && (err == nil || !wanted) {
			if err := d.checkPlace(b.Type, box.TypeContCodestream); err != nil {
				return err
			}
			if err := d.ext.check(b); err != nil {
				return err
			}
		}
		if ended := errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF); ended && !wanted {
			return nil
		}
		if err != nil {
			return d.restError(b, err)
		}
		d.ext.last = b
		if b.Type != box.TypeJP2Header {
			continue
		}
		if err := d.readHeaderBox(b); err != nil {
			return err
		}
	}
}

// eoc is the marker that ends a codestream (T.800 A.4.4).
var eoc = []byte{0xFF, 0xD9}

// restError is what a decode does with the error that stopped readRest, in the
// box b if its type was read. A box whose contents ext reads and that the file
// ends inside, in them or in its extended length, is cut short, and what it says of the image is not known.
// Behind a box whose length is no length there is no telling where the next one
// starts, and it may be the header box. The codestream is whole in both, so a
// tolerant decode returns its image, by the boxes that were read, and lists the
// error. Any other error is the decode's: a box this library does not hold, or a
// reader that failed.
func (d *decoder) restError(b *box.Box, err error) error {
	d.ext.hidden = true
	switch {
	case errors.Is(err, io.ErrUnexpectedEOF):
		err = fmt.Errorf("jpeg2000: the file ends inside its %q box behind the codestream: %w", b.Type, ErrTruncated)
	case errors.Is(err, box.ErrLength):
		err = fmt.Errorf("jpeg2000: behind the codestream: %w", err)
	default:
		return boxError(err)
	}
	return d.goPast(err)
}

// checkImageHeader refuses a file that d.ext judges and that has no image header
// box, which Table M.13 of T.801 requires. It is in the JP2 header box, whose
// contents "shall start with an Image Header box" (T.800 I.5.3.1), or in a
// codestream header box (T.801 M.11.6), so it is asked once every box has been
// read (readJP2). The JP2 header box may be left out (M.11.5), and then the
// codestream header box has it: a file with neither has none (defect 207). A JP2
// header box that has it and does not start with it is read, as OpenJPEG reads it.
//
// Where the walk over the boxes came to the end of the file, the file ends before
// the box, whether or not a JP2 header box was read: a codestream header box with
// it may be behind the codestream, so the file is not told from one cut in front
// of that (notCome). What ends the walk in silence (readRest) is such an end.
//
// A file may have this fault and another, which ended the walk: it ends inside a
// box, a length is no box's, or its codestream does not end where its box does.
// Where a JP2 header box was read and has no image header box, the decode goes
// without one whatever the other fault is, and this is listed beside it. Where
// none was read, it may be behind the place where the walk ended, and what is
// there is not known, so the other fault is the only one.
func (d *decoder) checkImageHeader() error {
	switch {
	case d.ext.imageHeader || d.jp2Header != nil && d.jp2Header.ImageHeader != nil:
		return nil
	case !d.ext.hidden:
		fault := noHeaderBoxes
		if d.jp2Header != nil {
			fault = noneInHeaderBox
		}
		return d.goPast(notCome(d.ext.last, fault))
	case d.jp2Header == nil:
		return nil
	}
	return d.goPast(errors.New("jpeg2000: " + noImageHeader))
}

// readJ2K reads a raw J2K codestream.
func (d *decoder) readJ2K() error {
	if d.headersOnly {
		d.opened = d.r
		return nil
	}
	// Read entire codestream
	data, err := io.ReadAll(d.r)
	if err != nil {
		return err
	}
	d.codestream = data
	return nil
}

// parseCodestream parses the codestream header.
func (d *decoder) parseCodestream() error {
	from := d.opened
	if from == nil {
		if d.codestream == nil {
			return fmt.Errorf("no codestream available")
		}
		from = bytes.NewReader(d.codestream)
	}

	parser := codestream.NewParser(from)
	header, err := parser.ReadHeader()
	if err != nil {
		return mainHeaderError(err)
	}
	d.header = header
	return nil
}

// mainHeaderError is the error for a main header that could not be read. The
// main header ends at the first SOT marker, and a codestream that ends before
// one has been cut short. There is nothing to decode or to index without the
// header, tolerant or not.
func mainHeaderError(err error) error {
	if refusal := extensionError(err); refusal != nil {
		return refusal
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("jpeg2000: the codestream ends inside its main header: %w: %w", err, ErrTruncated)
	}
	return err
}

// Allocation budget for a decode.
//
// A codestream header can claim any image size it likes, and the claim is only
// eight bytes long. The header alone is therefore never enough to justify an
// allocation: the bound has to come from how many bytes the input actually
// contains.
//
// maxDecodedSamples caps the total coefficient samples, summed over every
// component, that one decode may allocate. At four bytes per sample this is
// about 1 GiB of coefficient memory, and three times that for the 9-7
// transform, which is computed in 64-bit floating point.
//
// For a decode of the whole image that is the image, at the resolution asked
// for. For a decode area it is the tiles the area reaches, because a tile is
// built and transformed whole however little of it the area takes: see
// takeArea. An image within the limit has no area that is not.
//
// This is deliberately an ABSOLUTE cap rather than a ratio to the input length.
// A ratio cannot separate the attack from the legitimate case, because they are
// the same shape: a tiny codestream that expands enormously. JPEG 2000 puts no
// floor on bitrate, and a well-tuned encoder reaches ratios that look absurd —
// OpenJPEG compresses a 4096x4096 black image to 190 bytes losslessly at its
// default settings, which is 88,301 samples per input byte. An earlier version
// of this bound allowed 1024 and rejected that file.
//
// What actually distinguishes the attack is the absolute size of the claim, not
// its ratio to the input: refusing more than a gigabyte of coefficients stops a
// header that asks for 60000x60000 while admitting every real image that fits
// in memory. A caller who needs more should decode on a machine that has it;
// the limit is about bounding a single hostile file, not about policing
// compression efficiency.
const maxDecodedSamples = 1 << 28

// maxDecodedResolutions is how many resolutions of tile-components a reader
// sets up for a codestream that does not hold a byte for each packet its
// headers describe.
//
// The sample limit bounds the samples, and a precinct is built when a packet
// names it. What a reader still sets up from the header, before it reads a
// packet of a tile, is the tile itself: every resolution of every component,
// from 74 to 320 bytes each in a decode. A header may declare 16,384
// components and 33 resolutions (A.5.1, A.6.1), which is 540,672 of them
// and 38 MiB for a tile of one sample a component, and a codestream may open
// a tile with every 15 bytes: 33 tiles of 16,384 components in one
// resolution are as many, in a codestream of 50 KB, and cost DecodeFloat 175
// MiB. So they have a budget.
//
// It applies only to a codestream that cannot be complete. A resolution that
// holds samples has a precinct, and so a packet in every layer, and a packet
// is at least one byte (B.10.3): a codestream with fewer bytes than its tiles
// have packets was cut short, or never was one, and that is the codestream
// held to the budget. A complete one is decoded whatever it declares, and so
// is one cut short that stays within the budget, which every file there is
// does by a wide margin: 2^19 is 29,000 tiles of three components in six
// resolutions. See checkResolutions.
//
// This was a budget of precincts while every reader built every precinct a
// header describes, about 1.6 KB each: a file of 210 bytes declaring
// 4096x4096 under the smallest precincts cost 10.5 GiB.
const maxDecodedResolutions = 1 << 19

// resolutionRefusal decides, for every reader, whether a codestream's headers
// describe more resolutions of tile-components than the reader may set up.
// The decode entry points, the packet index and the progressive decoder all
// ask it, so that the rule is in one place and they cannot come to differ.
//
// tiles is how many tiles were counted, resolutions and packets what their
// headers describe between them, and held how many bytes of codestream the
// reader holds. A codestream that holds a byte or more for each packet may be
// complete and is not refused whatever it declares; one that holds fewer is
// refused past the budget. A reader that holds no codestream to measure
// passes a negative held, and the budget stands alone.
func resolutionRefusal(tiles int, resolutions, packets uint64, held int) error {
	if resolutions <= maxDecodedResolutions {
		return nil
	}
	if held < 0 {
		return fmt.Errorf("jpeg2000: the %d tile(s) that have packets have %d resolutions of components between them, "+
			"more than the %d a progressive decoder sets up", tiles, resolutions, maxDecodedResolutions)
	}
	if packets <= uint64(held) {
		return nil
	}
	return fmt.Errorf("jpeg2000: the %d tile(s) counted have %d resolutions of components between them, "+
		"more than the %d set up for a codestream that is not complete: their %d packets are at least "+
		"a byte each and the codestream has %d bytes",
		tiles, resolutions, maxDecodedResolutions, packets, held)
}

// maxPackets is the most packets ExtractPackets returns for a codestream that
// cannot be complete, having fewer bytes.
//
// The packet count is the product of header fields, so an otherwise
// unremarkable header can claim trillions of them.
const maxPackets = 1 << 22

// sampleLimit returns this decode's sample budget: the largest number of
// coefficient samples, summed over every component, that it may allocate.
//
// It does not depend on the length of the input. The tile-grid bound does (a
// tile costs at least 14 bytes on the wire, so the number of tiles a
// codestream can describe is bounded by its length), and the sample count is
// not bounded that way; see maxDecodedSamples.
func (d *decoder) sampleLimit() int {
	return maxDecodedSamples
}

// reduction returns how many resolution levels a decode leaves out, or refuses
// a request for more than mostReduction.
//
// A tile-component of N_L decomposition levels has the resolutions 0 to N_L
// (ISO/IEC 15444-1 B.5), so N_L is the most that can be left out. Past it there
// is no image to return: this decoder used to size one by the reduction asked
// for, find no coefficients for it and return a flat field with no error.
// opj_decompress and ojph_expand refuse it too.
//
// Where components or tiles have different numbers of levels it is the least of
// them that counts: a component without that many has no such resolution.
// opj_decompress asks it of each component. Today foldComponents and tileHeader
// refuse those files before this is asked, so every number it looks at is the
// same. It looks at them all so that it stays right when they no longer do.
func (d *decoder) reduction(cfg *Config) (int, error) {
	if cfg == nil || cfg.ReduceResolution <= 0 {
		return 0, nil
	}
	most := d.mostReduction()
	if cfg.ReduceResolution > most {
		why := "its number of decomposition levels"
		if most < d.fewestLevels() {
			why = "past which its offset leaves a component no sample"
		}
		return 0, fmt.Errorf("jpeg2000: Config.ReduceResolution is %d, and the most this file allows is %d, %s",
			cfg.ReduceResolution, most, why)
	}
	return cfg.ReduceResolution, nil
}

// mostReduction is the most resolution levels a decode of this file can leave
// out. Metadata.NumResolutions is one more.
func (d *decoder) mostReduction() int {
	return mostReduction(d.header, d.fewestLevels())
}

// mostReduction is the most resolution levels that can be left out of an image
// whose components have at least the given number of decomposition levels: no
// more than those, and no more than leave every component a sample.
//
// The second is the less where an offset puts the image between the samples of
// its lowest resolutions, which ISO/IEC 15444-1 Equation B-14 allows: 31
// columns from 1 on are ceil(32/32) - ceil(1/32) = 0 five levels down. A
// component's own coordinates are what reduces (B-2), so one that is subsampled
// can be left with none where another has some. An area that is empty at one
// level is empty at every level below it. opj_decompress refuses to leave out so
// many too. Every reader that sizes an image by a reduction asks this function
// (defect 222); while it asked for a sample of the image and not of each
// component, what a component did not have came back as the middle of its range
// (defect 226).
//
// It is 0 as well where a component has no sample at full size.
func mostReduction(h *codestream.Header, levels int) int {
	for _, ci := range h.ComponentInfo {
		dx, dy := int(ci.SubsamplingX), int(ci.SubsamplingY)
		for levels > 0 && (firstSample(h.ImageXOffset, dx, levels) >= firstSample(h.ImageWidth, dx, levels) ||
			firstSample(h.ImageYOffset, dy, levels) >= firstSample(h.ImageHeight, dy, levels)) {
			levels--
		}
	}
	return levels
}

// fewestLevels is the least number of decomposition levels of any component of
// any tile whose header has been read. DecodeMetadata, which reads the main
// header alone, gives the resolutions of it: a COD that every component has a COC
// in place of says nothing of the image, and was what it gave (defect 179).
func (d *decoder) fewestLevels() int {
	levels := fewestLevels(d.header)
	for _, th := range d.tileHeaders {
		levels = min(levels, fewestLevels(th))
	}
	return levels
}

// fewestLevels is the least number of decomposition levels of any component
// under a header.
func fewestLevels(h *codestream.Header) int {
	levels := int(h.CodingStyle.NumDecompositions)
	if len(h.ComponentCodingStyles) == 0 {
		return levels
	}
	for c := 0; c < int(h.NumComponents); c++ {
		n := int(h.CodingStyleFor(c).NumDecompositions)
		if c == 0 {
			levels = n
		}
		levels = min(levels, n)
	}
	return levels
}

// planeDimensions returns the resolution reduction asked for (reduction) and the
// output width and height at it, after checking that the header's declared image
// area is one a decode may hold. It is the single place every decode path sizes
// its output planes from. With a decode area the size is the area's, and so is
// what is held to the sample limit: see takeArea.
func (d *decoder) planeDimensions(cfg *Config) (width, height, numComp, reduce int, err error) {
	h := d.header
	if reduce, err = d.reduction(cfg); err != nil {
		return 0, 0, 0, 0, err
	}
	if h.ImageXOffset >= h.ImageWidth || h.ImageYOffset >= h.ImageHeight {
		return 0, 0, 0, 0, fmt.Errorf("jpeg2000: SIZ image offset %dx%d is outside image %dx%d",
			h.ImageXOffset, h.ImageYOffset, h.ImageWidth, h.ImageHeight)
	}

	numComp = int(h.NumComponents)
	if numComp <= 0 || len(h.ComponentInfo) != numComp {
		return 0, 0, 0, 0, fmt.Errorf("jpeg2000: SIZ declares %d components but carries %d component records",
			h.NumComponents, len(h.ComponentInfo))
	}

	width = reducedExtent(int(h.ImageXOffset), int(h.ImageWidth), reduce)
	height = reducedExtent(int(h.ImageYOffset), int(h.ImageHeight), reduce)

	limit := d.sampleLimit()
	whole := cfg == nil || cfg.DecodeArea == nil
	if whole && (height > limit/width || numComp > limit/(width*height)) {
		return 0, 0, 0, 0, fmt.Errorf("jpeg2000: %d component planes of %dx%d are more than the %d samples "+
			"a codestream of any length can justify; Config.ReduceResolution or Config.DecodeArea asks for fewer", numComp, width, height, limit)
	}
	if err := d.checkResolutions(); err != nil {
		return 0, 0, 0, 0, err
	}

	return width, height, numComp, reduce, nil
}

// checkResolutions refuses a codestream whose tiles have more resolutions of
// components than maxDecodedResolutions while it holds fewer bytes than those
// tiles have packets. Both have to hold: see resolutionRefusal, which
// decides. It is called from planeDimensions, which every decode path goes
// through before it allocates a plane, so the refusal comes before anything
// is built.
//
// What is counted is what is built: a tile the codestream holds data for
// (tileHeld), and of it the components that have a sample there
// (componentsIn). decodeTile sets up by the same two. The counts are the
// header's (tileResolutions), over every resolution: a decode at a reduced
// resolution, or of a region, still sets up the whole tile.
func (d *decoder) checkResolutions() error {
	h := d.header
	if d.tileParts == nil {
		d.tileParts = d.indexTileParts()
	}
	nx, ny := int(h.NumTilesX), int(h.NumTilesY)
	var resolutions, packets uint64
	tiles := 0
	// In tile order: the count stops early, and where tiles differ the figures of
	// the refusal would be those of whichever tiles came first.
	order := make([]int, 0, len(d.tileParts))
	for t := range d.tileParts {
		order = append(order, t)
	}
	sort.Ints(order)
	for _, tileIdx := range order {
		parts := d.tileParts[tileIdx]
		if nx == 0 || tileIdx < 0 || tileIdx/nx >= ny {
			continue
		}
		if !tileHeld(parts) {
			continue
		}
		th := h
		if t := d.tileHeaders[tileIdx]; t != nil {
			th = t
		}
		tx0, ty0, tx1, ty1 := h.TileBounds(tileIdx%nx, tileIdx/nx)
		n, precincts := tileResolutions(th, d.componentsIn(tileIdx), tx0, ty0, tx1, ty1)
		resolutions = addSat(resolutions, n)
		packets = addSat(packets, mulSat(precincts, uint64(th.CodingStyle.Layers())))
		tiles++
		// Both sums only grow, so once they pass what resolutionRefusal
		// allows the answer is known. Counting on cost a tile's components
		// times its resolutions for every tile with data before the refusal
		// it was counting towards: 11.8 s for 4,096 tiles of 16,384
		// components in 110 KB.
		if resolutions > maxDecodedResolutions && packets > uint64(len(d.codestream)) {
			break
		}
	}
	return resolutionRefusal(tiles, resolutions, packets, len(d.codestream))
}

// tileHeld reports whether the codestream holds data for a tile, given the
// data of each of its tile-parts. One without is not set up.
func tileHeld(parts [][2]int) bool {
	for _, part := range parts {
		if part[1] > part[0] {
			return true
		}
	}
	return false
}

// componentsIn returns the components a tile is set up for, in order: those
// with a sample in it. They are good until the next call.
func (d *decoder) componentsIn(tile int) []int {
	nx := int(d.header.NumTilesX)
	return d.sampledIn().in(d.header.TileBounds(tile%nx, tile/nx))
}

// sampledIn makes sampled, the first time.
func (d *decoder) sampledIn() *sampledComponents {
	if d.sampled == nil {
		d.sampled = newSampledComponents(d.header)
	}
	return d.sampled
}

// packetWalk makes walk, the first time.
func (d *decoder) packetWalk() *packetWalk {
	if d.walk == nil {
		d.walk = newPacketWalk(d.header, d.sampledIn())
	}
	return d.walk
}

// minBytesPerTile is the smallest number of codestream bytes a tile can
// occupy: a tile is carried by at least one tile-part, and a tile-part is an
// SOT marker segment (12 bytes) followed by an SOD marker (2 bytes).
const minBytesPerTile = 14

// numTiles returns the size of the tile grid.
//
// Two things are checked. The grid must be addressable at all -- Isot in the
// SOT marker is 16 bits, so the product of two file-supplied tile counts must
// not become a loop bound of several billion. And the grid must be one this
// input could actually carry: each tile costs a fixed amount of decoder state
// regardless of how few samples it holds, so a header declaring five thousand
// tiles inside a three hundred byte file is a memory amplifier even when every
// tile is tiny.
func (d *decoder) numTiles() (int, error) {
	h := d.header
	nx, ny := uint64(h.NumTilesX), uint64(h.NumTilesY)
	if nx == 0 || ny == 0 {
		return 0, fmt.Errorf("jpeg2000: tile grid is %dx%d, must be at least 1x1", nx, ny)
	}
	if nx > codestream.MaxTiles || ny > codestream.MaxTiles || nx*ny > codestream.MaxTiles {
		return 0, fmt.Errorf("jpeg2000: tile grid %dx%d exceeds the %d tile limit",
			nx, ny, codestream.MaxTiles)
	}
	n := nx * ny
	affordable := uint64(len(d.codestream) / minBytesPerTile)
	if affordable < 1 {
		affordable = 1
	}
	if n > affordable {
		return 0, fmt.Errorf("jpeg2000: tile grid %dx%d needs %d tiles, but a %d-byte "+
			"codestream can carry at most %d tile-parts",
			nx, ny, n, len(d.codestream), affordable)
	}
	return int(n), nil
}

// newTileDecoder builds a tile decoder configured with this input's allocation
// budget, the resolution reduction asked for, and the decode area.
func (d *decoder) newTileDecoder(h *codestream.Header, reduce int) *tcd.TileDecoder {
	td := tcd.NewTileDecoder(h)
	td.SetSampleLimit(d.sampleLimit())
	if reduce > 0 {
		td.SetReduceResolution(reduce)
	}
	if d.region != nil {
		td.SetReach(func(tc *tcd.TileComponent) bool {
			dx, dy := subsampling(d.header, tc.Index)
			x, y := d.areaSpans(reduce)
			return x.takes(tc.X0, tc.X1, dx, firstSample(d.header.ImageXOffset, dx, reduce)) &&
				y.takes(tc.Y0, tc.Y1, dy, firstSample(d.header.ImageYOffset, dy, reduce))
		})
	}
	return td
}

// reducedExtent returns how many samples the image area [x0, x1) of the
// reference grid holds at a resolution reduce levels down.
//
// A coordinate of the grid is its ceiling over 2^reduce at that resolution
// (ISO/IEC 15444-1 Equation B-14), and it is a coordinate that reduces this
// way and not a length: the area is [ceil(x0/2^r), ceil(x1/2^r)) there. The
// ceiling is codestream.CeilShift, which does not add before it shifts: a
// coordinate may be 2^31 - 1, and halving (x + 1) / 2 as this once did wraps
// a 32-bit int there.
//
// Both ends reduce, each to its own ceiling. Reducing the length instead, as
// this decoder did, gives one sample too many whenever x0 falls short of a
// multiple of 2^reduce by more than x1 does: an image at x = 7 to 67 has
// ceil(68/2) - ceil(7/2) = 30 columns one level down, and ceil(61/2) is 31.
// The tile-components were always placed by their own ceilings, so the extra
// column or row was never written to.
func reducedExtent(x0, x1, reduce int) int {
	return codestream.CeilShift(x1, reduce) - codestream.CeilShift(x0, reduce)
}

// decodeTiles decodes all tiles and assembles the output image.
func (d *decoder) decodeTiles(cfg *Config) (image.Image, error) {
	if err := d.checkSupported(); err != nil {
		return nil, err
	}
	// Before the cut is looked at, so that a file no image.Image can hold is
	// refused for that whatever the tolerance.
	//
	// What a JP2 file's palette and channel definition boxes make of the
	// components (jp2_channels.go), refused here when no image.Image holds
	// it, the depths and signs of the components and the conversion of its
	// colorspace included.
	h := d.header
	plan, err := d.planChannels(len(h.ComponentInfo), cfg != nil && cfg.MatchOpenJPEG)
	if err != nil {
		return nil, err
	}
	if err := d.checkCut(); err != nil {
		return nil, err
	}

	// Calculate output dimensions at reduced resolution, refusing anything the
	// input length cannot justify.
	width, height, numComp, reduce, err := d.planeDimensions(cfg)
	if err != nil {
		return nil, err
	}
	// An image.Image is one, three or four channels, and any other count is
	// refused here, before a plane is allocated or a tile set up. It used to
	// be refused by createImage, which is the last thing a decode does: a
	// 12,381-byte header declaring 4,096 components of 256x256 was decoded
	// in full, 2.2 GiB of it, and then turned away. The count is of the
	// image's channels.
	if err := plan.checkCount(); err != nil {
		return nil, err
	}
	// A region decode allocates the region, not the image. That is most of the
	// point: a 256-row band of a 32768-row image should cost a 256-row buffer.
	if width, height, err = d.takeArea(cfg, reduce, width, height); err != nil {
		return nil, err
	}
	if err := plan.checkBudget(numComp, width, height, d.sampleLimit()); err != nil {
		return nil, err
	}
	d.reduceRes = reduce
	if cfg != nil && cfg.MatchOpenJPEG {
		if err := d.checkOpenJPEGPairing(plan, width, height); err != nil {
			return nil, err
		}
	}
	precision := h.ComponentInfo[0].Precision()

	// Allocate component data. A codestream whose signalled magnitude budget
	// passes 32 bits carries its coefficients in a parallel 64-bit plane until
	// the inverse colour transform has run; see wide.go.
	componentData := make([][]int32, numComp)
	for c := 0; c < numComp; c++ {
		componentData[c] = make([]int32, width*height)
	}
	var wide *wideDecode
	if h.WideSamples() {
		wide = newWideDecode(numComp, width*height)
	}
	// Under the irreversible color transform the first three components stay
	// in floating point until it has been undone; see ictDecode.
	ict := newICTDecode(h, numComp, width*height)
	rct := &rctDecode{}

	// Decode each tile
	tileDecoder := d.newTileDecoder(h, reduce)
	numTiles, err := d.numTiles()
	if err != nil {
		return nil, err
	}

	for tileIdx := 0; tileIdx < numTiles; tileIdx++ {
		if err := d.decodeTile(tileDecoder, tileIdx, componentData, wide, ict, rct, width, height, cfg); err != nil {
			return nil, fmt.Errorf("decoding tile %d: %w", tileIdx, err)
		}
	}
	d.listShort()

	// The wide planes carry the inverse colour transform themselves, because
	// the chrominance differences it undoes are what needed the extra bits.
	if wide != nil {
		if err := wide.finish(h, componentData, approximate(h, reduce, d.partial(cfg))); err != nil {
			return nil, err
		}
	}

	// Check if any component has NLT (float mode)
	hasNLT := false
	for c := 0; c < numComp; c++ {
		if h.HasNLT(c) {
			hasNLT = true
			break
		}
	}

	// Apply inverse MCT if needed
	if wide == nil && h.CodingStyle.MultipleComponentXf != 0 && numComp >= 3 {
		if h.CodingStyle.IsReversible() {
			rct.finish(componentData)
		} else if ict != nil {
			ict.finish(componentData)
		}
	}

	levelShift(h, componentData)

	// Apply inverse NLT after DC shift
	if hasNLT {
		if err := d.inverseNLT(componentData); err != nil {
			return nil, err
		}
	}

	// The channels the file describes, its colorspace converted, as the type
	// that holds them.
	return d.channelImage(plan, componentData, width, height, precision, cfg != nil && cfg.MatchOpenJPEG,
		d.noPaletteEntry(cfg, reduce))
}

// decodeTile decodes a single tile.
func (d *decoder) decodeTile(
	tileDecoder *tcd.TileDecoder,
	tileIdx int,
	componentData [][]int32,
	wide *wideDecode,
	ict *ictDecode,
	rct *rctDecode,
	imgWidth, imgHeight int,
	cfg *Config,
) error {
	// A tile whose tile-part headers replace the main header's quantization,
	// progression or region of interest is decoded from its own header.
	h := d.header
	if th := d.tileHeaders[tileIdx]; th != nil {
		h = th
	}
	qualityLimit := 0
	if cfg != nil && cfg.QualityLayers > 0 {
		qualityLimit = cfg.QualityLayers
	}

	// A tile with no data has every coefficient zero, and so every sample,
	// which is what the planes hold already.
	if d.tileParts == nil {
		d.tileParts = d.indexTileParts()
	}
	if !tileHeld(d.tileParts[tileIdx]) {
		if err := d.tileWithoutData(h, tileIdx, qualityLimit); err != nil {
			return fmt.Errorf("decoding tile data: %w", err)
		}
		return nil
	}
	if h != d.header {
		tileDecoder = d.newTileDecoder(h, tileDecoder.ReduceResolution())
	}

	// Initialize tile (TileDecoder handles resolution reduction internally)
	if err := tileDecoder.InitTileOf(tileIdx, d.componentsIn(tileIdx)); err != nil {
		return err
	}

	tile := tileDecoder.Tile()
	if tile == nil {
		return fmt.Errorf("tile %d not initialized", tileIdx)
	}

	// Decode tile data from codestream (fill subband coefficients)
	if err := d.decodeTileData(h, tile, tileIdx, qualityLimit); err != nil {
		return fmt.Errorf("decoding tile data: %w", err)
	}

	// A region decode is the same copy with a different origin and extent: the
	// destination plane covers the region rather than the image, so a sample
	// outside it falls off the same bounds check that already guards the edges.
	// Nothing else in this loop has to know about it.
	reduce := tileDecoder.ReduceResolution()
	imgXOff, imgYOff := d.planeCorner(reduce)

	// Apply inverse DWT and copy tile data to output
	for _, tc := range tile.Components {
		c := tc.Index
		if tc.Outside || c >= len(componentData) {
			continue
		}

		// Apply inverse DWT (uses reduced number of levels)
		tileDecoder.ApplyInverseDWT(tc)

		// Copy to output.
		//
		// A component's coordinates are its own: XRsiz and YRsiz above 1 mean
		// one sample of this component covers XRsiz by YRsiz samples of the
		// reference grid the image is measured on (ISO/IEC 15444-1 A.5.1). The
		// output planes are the reference grid, so each sample is written
		// across the footprint it covers rather than at its own index, which
		// would put a half-resolution component in a quarter of the plane and
		// leave the rest untouched.
		//
		// For an unsubsampled component both factors are 1 and this is the
		// plain copy it has always been.
		dx, dy := subsampling(d.header, c)
		at := placement{dx: dx, dy: dy, xOff: imgXOff, yOff: imgYOff, width: imgWidth, height: imgHeight,
			leadX: lead(h.ImageXOffset, dx, reduce, tc.X0), leadY: lead(h.ImageYOffset, dy, reduce, tc.Y0)}
		if wide != nil {
			placeSamples(wide.planes[c], tc.Data64, tc, at)
			continue
		}
		placeSamples(componentData[c], tc.Data, tc, at)
		ict.place(c, tc, at)
		rct.place(c, tc, at, componentData)
	}

	return nil
}

// planeCorner returns where the corner of the output planes is on the grid a
// component's samples are placed by, reduce levels down: the image's offset
// at that resolution, and from there the corner of the decode area if there
// is one.
func (d *decoder) planeCorner(reduce int) (x, y int) {
	x = codestream.CeilShift(int(d.header.ImageXOffset), reduce)
	y = codestream.CeilShift(int(d.header.ImageYOffset), reduce)
	if r := d.region; r != nil {
		x, y = x+r.Min.X, y+r.Min.Y
	}
	return x, y
}

// subsampling returns XRsiz and YRsiz of a component, and 1 for what the header
// does not say.
func subsampling(h *codestream.Header, c int) (dx, dy int) {
	if c >= len(h.ComponentInfo) {
		return 1, 1
	}
	return max(int(h.ComponentInfo[c].SubsamplingX), 1), max(int(h.ComponentInfo[c].SubsamplingY), 1)
}

// firstSample returns the first coordinate of a component on one axis, reduce
// levels down, for an image at offset whose component is subsampled by sub.
//
// Where the offset is no multiple of sub, that sample is not at the image's
// corner but up to sub-1 columns or rows inside it (ISO/IEC 15444-1 Equation
// B-2), and none of the component's covers what is before it. The first is the
// nearest, and is written there too. T.800 says nothing of those places, and
// opj_decompress -upsample 2.5.4 leaves them at 0; they used to be left at the
// middle of the component's range here.
func firstSample(offset uint32, sub, reduce int) int {
	return codestream.CeilShift(ceilDivInt(int(offset), sub), reduce)
}

// lead returns how many columns or rows of the image are before the first
// sample of a component, for the tile-component beginning at c0 where that is
// the sample, and 0 for every other.
func lead(offset uint32, sub, reduce, c0 int) int {
	first := firstSample(offset, sub, reduce)
	if c0 != first {
		return 0
	}
	return first*sub - codestream.CeilShift(int(offset), reduce)
}

// placement is where a tile-component's samples go in an output plane of
// width by height: each covers dx by dy samples of it, and the plane's corner
// is at (xOff, yOff) of the grid that covers. The first column of the
// tile-component covers leadX more in front of it, and the first row leadY
// (firstSample).
type placement struct {
	dx, dy, xOff, yOff, width, height int
	leadX, leadY                      int
}

// placeSamples copies the samples of a tile-component into an output plane,
// leaving out what falls outside it.
func placeSamples[T int32 | int64 | float64](dst, src []T, tc *tcd.TileComponent, at placement) {
	tw := tc.X1 - tc.X0
	if tw <= 0 || tc.Y1 <= tc.Y0 || len(src) < tw*(tc.Y1-tc.Y0) {
		return
	}
	// The columns of the plane an unsubsampled component covers.
	lo, hi := max(tc.X0-at.xOff, 0), min(tc.X1-at.xOff, at.width)
	for y := tc.Y0; y < tc.Y1; y++ {
		row := src[(y-tc.Y0)*tw:][:tw]
		ry := 0
		if y == tc.Y0 {
			ry = -at.leadY
		}
		for ; ry < at.dy; ry++ {
			dstY := y*at.dy + ry - at.yOff
			if dstY < 0 || dstY >= at.height {
				continue
			}
			line := dst[dstY*at.width:][:at.width]
			if at.dx == 1 {
				if lo < hi {
					copy(line[lo:hi], row[lo+at.xOff-tc.X0:])
				}
				continue
			}
			for i, v := range row {
				rx := 0
				if i == 0 {
					rx = -at.leadX
				}
				for ; rx < at.dx; rx++ {
					if dstX := (tc.X0+i)*at.dx + rx - at.xOff; dstX >= 0 && dstX < at.width {
						line[dstX] = v
					}
				}
			}
		}
	}
}

// findTileData locates the tile data bytes for a given tile index
// within the codestream. Returns nil if not found.
//
// The scan is done once and cached. It used to run per tile, which is fine for
// the one tile this encoder used to write and quadratic in the codestream
// length now that a tile grid produces one tile-part per tile: a 10000-tile
// image would rescan the whole codestream 10000 times.
func (d *decoder) findTileData(tileIdx int) []byte {
	if d.tileParts == nil {
		d.tileParts = d.indexTileParts()
	}
	parts := d.tileParts[tileIdx]
	switch len(parts) {
	case 0:
		return nil
	case 1:
		return d.codestream[parts[0][0]:parts[0][1]]
	}
	// A tile split across tile-parts is one packet sequence that continues
	// from each tile-part into the next (ISO/IEC 15444-1 A.4.2), and no packet
	// straddles a boundary, so the tile's data is the parts' data in order.
	n := 0
	for _, r := range parts {
		n += r[1] - r[0]
	}
	data := make([]byte, 0, n)
	for _, r := range parts {
		data = append(data, d.codestream[r[0]:r[1]]...)
	}
	return data
}

// indexTileParts records, for every tile index, the data of each of its
// tile-parts.
//
// It used to record only the first tile-part of each tile. A tile written as
// several — OpenJPH's "-tileparts R", one per resolution — then decoded from
// its lowest resolution alone: the right dimensions, holding a blurred image.
//
// Where each begins and ends is walkTileParts's to say. The tile-parts recorded
// never overlap, so a tile's data cannot add up to more than the codestream
// holds: 256 nested headers each claiming the rest of the file once made a 4 MB
// input allocate 1 GB.
//
// A tile's tile-parts must arrive in TPsot order (A.4.2). One that does not is
// an error, reported when its tile is decoded, rather than a tile silently
// built from whichever parts happened to be in sequence. A tolerant decode has a
// tile end at a tile-part whose header cannot be read, and lists the ones behind
// it as not used; which they are is walkTileParts's to say too.
func (d *decoder) indexTileParts() map[int][][2]int {
	out := map[int][][2]int{}
	d.malformed, d.cuts, d.openTile, d.partsDeclared, d.ended = nil, nil, -1, nil, false
	d.passedOver, d.nameless = map[int]int{}, 0
	tiles := int(min(uint64(d.header.NumTilesX)*uint64(d.header.NumTilesY), codestream.MaxTiles))
	// The unused tile-parts are listed once for a tile, with how many they are.
	type unusedParts struct{ tile, first, n int }
	var unused []unusedParts
	unusedOf := map[int]int{}
	cutIn := map[int]bool{} // a cut one is in the codestream too, if more come behind it
	d.ended, _ = walkTileParts(d.codestream, d.header.Length, tiles, d.tolerant, func(tp *tilePart) error {
		if tp.err != nil {
			if tp.cut {
				d.cuts = append(d.cuts, tp.err)
				cutIn[tp.tile] = true
			} else {
				d.malformed = append(d.malformed, tp.err)
				if tp.tile < 0 {
					d.nameless++
				} else {
					d.passedOver[tp.tile]++
				}
			}
			return nil
		}
		if tp.unused {
			i, ok := unusedOf[tp.tile]
			if !ok {
				i = len(unused)
				unusedOf[tp.tile] = i
				unused = append(unused, unusedParts{tile: tp.tile, first: tp.index})
				if cutIn[tp.tile] {
					d.passedOver[tp.tile]++
				}
			}
			unused[i].n++
			d.passedOver[tp.tile]++
			return nil
		}
		if tp.stray {
			// As with a wrong length, a report has the first of each tile.
			if d.tolerant && !d.misstated[tp.tile] || len(d.malformed) == 0 {
				d.malformed = append(d.malformed, tp.isotError(tiles))
			}
			if d.misstated == nil {
				d.misstated = map[int]bool{}
			}
			d.misstated[tp.tile] = true
			return nil
		}
		if tp.short {
			d.cuts = append(d.cuts, tilePartCutError(d.codestream, tp.pos))
		}
		if tp.misstated {
			// A strict decode returns the first, and has no use for the rest;
			// a report has the first of each tile.
			if d.tolerant && !d.misstated[tp.tile] || len(d.malformed) == 0 {
				d.malformed = append(d.malformed, tp.psotError())
			}
			if d.misstated == nil {
				d.misstated = map[int]bool{}
			}
			d.misstated[tp.tile] = true
		}
		if tp.index != len(out[tp.tile]) {
			if d.tilePartErr == nil {
				d.tilePartErr = map[int]error{}
			}
			if d.tilePartErr[tp.tile] == nil {
				d.tilePartErr[tp.tile] = tilePartOrderError(tp.tile, tp.index, len(out[tp.tile]))
			}
			return nil
		}
		// A strict decode returns the first, as above.
		if err := tp.checkPLT(d.codestream); err != nil && (d.tolerant || len(d.malformed) == 0) {
			d.malformed = append(d.malformed, err)
		}
		out[tp.tile] = append(out[tp.tile], [2]int{tp.sod + 2, tp.end})
		if tp.declared > 0 {
			if d.partsDeclared == nil {
				d.partsDeclared = map[int]int{}
			}
			d.partsDeclared[tp.tile] = tp.declared
		}
		if tp.open {
			d.openTile = tp.tile
		}
		// The marker segments between the SOT segment and SOD, where there
		// are any, are read by checkSupported: this only finds where they are.
		if tp.sod > tp.pos+12 {
			if d.tilePartHeaders == nil {
				d.tilePartHeaders = map[int][][2]int{}
			}
			d.tilePartHeaders[tp.tile] = append(d.tilePartHeaders[tp.tile], [2]int{tp.pos + 12, tp.sod})
		}
		return nil
	})
	for _, u := range unused {
		d.malformed = append(d.malformed, unusedPartsError(u.tile, u.first, u.n))
	}
	return out
}

// tilePartCutError is the error for the tile-part at pos when the codestream
// ends inside it. The decoder and the packet index refuse the same file with
// it, in the same words.
func tilePartCutError(cs []byte, pos int) error {
	if pos+14 > len(cs) {
		return fmt.Errorf("jpeg2000: the codestream ends %d bytes into a tile-part header: %w", len(cs)-pos, ErrTruncated)
	}
	tile, tpsot := binary.BigEndian.Uint16(cs[pos+4:]), cs[pos+10]
	psot := binary.BigEndian.Uint32(cs[pos+6:])
	if psot == 0 {
		return fmt.Errorf("jpeg2000: tile %d: the codestream ends inside the header of tile-part %d: %w",
			tile, tpsot, ErrTruncated)
	}
	return fmt.Errorf("jpeg2000: tile %d: tile-part %d declares %d bytes, and the codestream holds %d of them: %w",
		tile, tpsot, psot, len(cs)-pos, ErrTruncated)
}

// tilePartOrderError is the error for a tile-part that is not where its TPsot
// says: tile-part tpsot of the tile came where the tile had seen others
// before it, and TPsot counts from zero in the order the tile-parts appear
// ("The tile-parts of this tile shall appear in the codestream in this
// order", ISO/IEC 15444-1 A.4.2). The decoder and the packet index refuse the
// same file with it, in the same words.
func tilePartOrderError(tile, tpsot, seen int) error {
	return fmt.Errorf(
		"jpeg2000: tile %d: tile-part %d follows %d tile-part(s) of that tile; tile-parts must appear in order",
		tile, tpsot, seen)
}

// tilePartShortError is the error for a tile-part that lost its end where the
// tile has another after it, and packetsMissingError for one whose first SOP
// segment counts packets the ones before it did not hold. The decoder and the
// packet index both return them.
func tilePartShortError(tile, part int) error {
	return fmt.Errorf("jpeg2000: tile %d: tile-part %d ends before its last packet does, "+
		"and the tile has another after it: %w", tile, part, ErrTruncated)
}

func packetsMissingError(tile, part int) error {
	return fmt.Errorf("jpeg2000: tile %d: packets are missing before the first of tile-part %d: %w",
		tile, part, ErrTruncated)
}

// lastTilePartEnd returns where the last tile-part of a codestream can end: the
// EOC marker where the codestream ends with one, and its length where it
// does not. A tile-part with a Psot of 0 holds all the data until the EOC
// marker (A.4.2), and one whose Psot runs past the end holds what there is.
// Neither holds the marker.
//
// tilePartScan.next finds the marker in the data of a tile-part, and this says
// where it is for what does not look: an SOP segment the codestream ends inside,
// which next steps over whole, and the walk of a tile-part header that has no
// SOD. Without it the first is a file cut short, or its marker is read as part
// of a packet, and so is the second, where the header is malformed.
//
// No byte pair inside a packet can be 0xFFD9, since a byte after 0xFF is below
// 0x90 in a packet header and in a code-block's bytes alike. The number of an
// SOP segment can be, and a codestream cut just after that one is taken for one
// that ends with the marker: the two are the same bytes.
func lastTilePartEnd(cs []byte) int {
	if n := len(cs); n >= 2 && cs[n-2] == 0xFF && cs[n-1] == 0xD9 {
		return n - 2
	}
	return len(cs)
}

// checkSupported is the one place a decode is refused for what the codestream
// asks of it. Every path that returns samples runs it before the first tile:
// decodeTiles for Decode and DecodeConfig, decodePlanes for the float and half
// decodes. DecodeMetadata does not, because the header of such a file is read
// correctly.
//
// It reads the main header and then every tile-part header, since a feature
// may appear only there: the standard's conformance codestreams carry RGN, POC,
// PPT and QCD in tile-part headers and nowhere else. On success header is the
// main header with its COC marker segments folded in, and tileHeaders
// holds the header of each tile that has its own.
func (d *decoder) checkSupported() error {
	if d.supportChecked {
		return nil
	}
	main := d.header
	img, err := imageHeader(main, scopeSamples)
	if err != nil {
		return err
	}
	if d.tileParts == nil {
		d.tileParts = d.indexTileParts()
	}

	// In tile order, so that a codestream with several unsupported tiles is
	// always refused for the same one.
	tiles := make([]int, 0, len(d.tilePartHeaders))
	numTiles := uint64(main.NumTilesX) * uint64(main.NumTilesY)
	for t := range d.tilePartHeaders {
		if uint64(t) < numTiles {
			tiles = append(tiles, t)
		}
	}
	sort.Ints(tiles)
	folds := 0
	for _, t := range tiles {
		tph := &codestream.TilePartHeader{}
		for _, r := range d.tilePartHeaders[t] {
			if err := codestream.ParseTilePartHeader(main, d.codestream[r[0]:r[1]], tph); err != nil {
				return tilePartHeaderError(t, err)
			}
		}
		if !tph.Overrides() {
			continue
		}
		folds++
		if err := tileHeaderRefusal(folds, int(main.NumComponents), len(d.codestream)); err != nil {
			return err
		}
		th, err := tileHeader(main, img, tph, t, scopeSamples)
		if err != nil {
			return err
		}
		if d.tileHeaders == nil {
			d.tileHeaders = map[int]*codestream.Header{}
		}
		d.tileHeaders[t] = th
	}
	d.header = img
	d.supportChecked = true
	return nil
}

// checkCut refuses a codestream that the tile-part index found malformed or cut
// short, or, for a tolerant decode, reports it. It follows checkSupported, which builds
// the index.
func (d *decoder) checkCut() error {
	for _, err := range append(d.malformed, d.cuts...) {
		if err := d.tolerate(err); err != nil {
			return err
		}
	}
	return d.checkMissing()
}

// checkMissing does the same for a codestream with no tile-part of a tile of its
// grid that holds samples. Such a tile has packets, so it is lost whatever else
// the file says. It used to decode to the middle of the range, a flat gray, with
// no error (defect 120).
//
// A tile that no sample of any component falls in, which subsampling can leave,
// has nothing to lose. The conformance codestream b2_mono.j2c, of one component
// subsampled 5x3, leaves out nine of its 25 tiles that way.
func (d *decoder) checkMissing() error {
	tiles, err := d.numTiles()
	if err != nil {
		return nil // the grid is refused for itself, where the tiles are decoded
	}
	// A tile that has a tile-part, or may, which was gone past for its header is
	// not said to have none.
	var gone, lost listed
	for t := 0; t < tiles; t++ {
		if len(d.tileParts[t]) == 0 && d.tilePartErr[t] == nil && d.tileHasSamples(t) {
			if d.passedOver[t]+d.nameless > 0 {
				lost.add("%d", t)
			} else {
				gone.add("%d", t)
			}
		}
	}
	if lost.n > 0 {
		if err := d.tolerate(fmt.Errorf("jpeg2000: %d of the %d tiles have no tile-part that can be used, in a codestream with "+
			"tile-part headers that cannot be read (tile %s): %w", lost.n, tiles, lost.String(), ErrTruncated)); err != nil {
			return err
		}
	}
	if gone.n == 0 {
		return nil
	}
	return d.tolerate(fmt.Errorf("jpeg2000: %d of the %d tiles are not in the codestream (tile %s): %w",
		gone.n, tiles, gone.String(), ErrTruncated))
}

// tileHasSamples reports whether a sample of any component is in a tile.
func (d *decoder) tileHasSamples(tile int) bool {
	nx := int(d.header.NumTilesX)
	return d.sampledIn().any(d.header.TileBounds(tile%nx, tile/nx))
}

// packetAt is a place in the packets of a tile, by its layer and resolution.
type packetAt struct{ layer, res int }

// checkParts looks for tile-parts that a tile declares and the codestream does
// not have, once the packets of those it has are read. next is the first packet
// that was not there, or nil where they all were.
//
// They are an error where an EOC marker says that the codestream is complete and
// the decode asked for needs a packet from them. Without the marker the
// codestream is one that stops early, which a file of a tile-part a resolution
// is written for. And one that has every packet the decode needs returns every
// sample asked for: a server cuts such a file after a resolution, closes it with
// an EOC marker, and has a thumbnail. Those are listed in the Report, by
// listShort.
func (d *decoder) checkParts(h *codestream.Header, tile, layers int, next *packetAt) error {
	held, declared := len(d.tileParts[tile]), d.partsDeclared[tile]
	if held > 0 {
		held += d.passedOver[tile] + d.nameless // they are there, and listed
	}
	if held == 0 || held >= declared {
		return nil
	}
	d.short.add("%d of %d of tile %d", held, declared, tile)
	if !d.ended || d.tolerant || next == nil || !mayNeed(h, *next, d.reduceRes, layers) {
		return nil
	}
	return fmt.Errorf("jpeg2000: tile %d: the codestream has %d of the %d tile-parts it declares, and what is asked for needs more: %w",
		tile, held, declared, ErrTruncated)
}

// mayNeed reports whether a decode reduced by reduce, from the first layers of
// the quality layers or all where that is 0, may need a packet from next on. It
// says no only where the progression order settles it (B.12.1): under one with
// the layer or the resolution outermost, what follows is at that place or later.
// A decode area is not looked at.
func mayNeed(h *codestream.Header, next packetAt, reduce, layers int) bool {
	lastLayer, lastRes := h.CodingStyle.Layers()-1, int(h.CodingStyle.NumDecompositions)-reduce
	if layers > 0 {
		lastLayer = min(lastLayer, layers-1)
	}
	if len(h.ProgressionOrderChanges) > 0 {
		return true
	}
	switch codestream.ProgressionOrder(h.CodingStyle.ProgressionOrder) {
	case codestream.LRCP:
		return next.layer < lastLayer || next.layer == lastLayer && next.res <= lastRes
	case codestream.RLCP:
		return next.res < lastRes || next.res == lastRes && next.layer <= lastLayer
	case codestream.RPCL:
		return next.res <= lastRes
	}
	return true
}

// listShort lists the tiles that checkParts found short of tile-parts.
func (d *decoder) listShort() {
	if d.short.n > 0 {
		d.list(fmt.Errorf("jpeg2000: the codestream does not have all the tile-parts its tiles declare (it has %s): %w",
			d.short.String(), ErrTruncated))
	}
}

// listed is a count of things with the first few of them in words.
type listed struct {
	n     int
	first []string
}

func (l *listed) add(format string, args ...interface{}) {
	const most = 8
	if l.n++; l.n <= most {
		l.first = append(l.first, fmt.Sprintf(format, args...))
	}
}

func (l listed) String() string {
	s := strings.Join(l.first, ", ")
	if more := l.n - len(l.first); more > 0 {
		s += fmt.Sprintf(" and %d more", more)
	}
	return s
}

// tilePartWalk hands a tile's data to its packet reader one tile-part at a
// time. The data is one sequence of packets, but no packet runs from one
// tile-part into the next ("The divisions between tile-parts must occur at
// packet boundaries", ISO/IEC 15444-1 B.11), so where a tile-part's data ends
// inside a packet it has lost its end, and the next one's bytes are not the
// rest of that packet. Read as one run they were taken for it, and an image
// came back with no error.
type tilePartWalk struct {
	d    *decoder
	r    *pktReader
	sops *sopWalk
	tile int
	data []byte // the tile-parts' data, end to end
	part int    // how many have been handed over
	from int    // where the last of them begins in data
	read int    // how many of the tile's packets have been come to in it
	// listed is the packet lengths of its PLT marker segments, and held the same
	// as lengths of its data, while the packets are held to them.
	listed, held []int
	// contradicted says one packet was not as long as its PLT has it: the walk no
	// longer has the tile's packets in their places, and holds no more of them.
	contradicted bool
}

// more reports whether there is a tile-part with data after the one the
// reader is in.
func (w *tilePartWalk) more() bool {
	return len(w.r.data) < len(w.data)
}

// next hands over the next tile-part that has data. It returns an error, and
// hands over nothing, where packets are missing before it: the last one ended
// short of what its PLT lists, or this one begins with the SOP segment of a
// later packet than the walk has come to.
func (w *tilePartWalk) next() error {
	parts := w.d.tileParts[w.tile]
	for w.part < len(parts) {
		if w.part > 0 {
			size := len(w.r.data) - w.from
			for _, n := range w.listed {
				if size -= n; size < 0 && w.read < len(w.listed) {
					return tilePartShortError(w.tile, w.part-1)
				}
			}
		}
		if at := len(w.r.data); w.part > 0 && w.r.useSOP && sopAhead(w.data[at:at+w.size(w.part)], w.sops.seq) {
			return packetsMissingError(w.tile, w.part)
		}
		if w.hand() {
			return nil
		}
	}
	return nil
}

// size is how many bytes of data tile-part i has.
func (w *tilePartWalk) size(i int) int {
	p := w.d.tileParts[w.tile][i]
	return p[1] - p[0]
}

// hand hands over the next tile-part and reports whether it has data.
func (w *tilePartWalk) hand() bool {
	at := len(w.r.data)
	n := w.size(w.part)
	w.part++
	w.from, w.read = at, 0
	w.r.data = w.data[:at+n]
	w.sops.none = false
	w.listed, w.held = w.d.partPLT(w.tile, w.part-1, w.r.data[at:], w.sops.seq, w.r.useSOP)
	if w.contradicted {
		w.held = nil
	}
	w.r.placed = len(w.held) > 0
	return n > 0
}

// checkPLT holds the packet just read, which began at start, to the length PLT
// gives it: the segments hold "a list of all packet lengths in the tile-part"
// (ISO/IEC 15444-1 A.7.3), so a file where a header says another length
// contradicts itself, and one of the two is wrong. size is the length by the
// header (pktReader.size). Each packet of a tile-part before this one was held to
// its own, so this one begins where PLT has it.
//
// A tile may be cut inside its last packet (B.11), which does not say that PLT is
// corrected with Psot: the length there may be the whole packet's, or what is
// left of it.
//
// Which of the two is wrong the file does not say. A packet read by its header
// is right where PLT is what was damaged, so a tolerant decode reads on by the
// headers, and does not hold the rest of the tile.
func (w *tilePartWalk) checkPLT(start int, size int64) error {
	n := w.read - 1
	if n >= len(w.held) {
		return nil
	}
	want, left := int64(w.held[n]), int64(len(w.r.data)-start)
	switch {
	case w.r.overrun: // inside the header, and how long the packet was is not known
		if want >= left {
			return nil
		}
	case want == size, w.r.short && want == left:
		return nil
	case want > left && left-size < 2 && want-size <= 3:
		// The data ends before the byte stuffed after the header (B.10.1) or its
		// EPH marker, which the packet had.
		return nil
	case n == 0 && want+sopSegmentLen == size && w.r.useSOP && bytes.HasPrefix(w.r.data[start:], []byte{0xFF, 0x91}):
		// The lengths of releases v1.5.9 to v1.5.12, in a file cut before the
		// second SOP segment, by which pltOnTheData tells them.
		w.held = withSOPs(w.held)
		return nil
	}
	w.held, w.contradicted = nil, true
	return pltContradictedError(w.tile, w.part-1, n, size, want)
}

// pltContradictedError is the error for a packet whose header and PLT give it
// two lengths. It wraps ErrTruncated, as placeLostError does: a damaged header is
// the likely cause, and a tolerant decode has what can be read.
func pltContradictedError(tile, part, packet int, header, plt int64) error {
	return fmt.Errorf("jpeg2000: tile %d: the file contradicts itself: packet %d of tile-part %d is %d bytes by its header "+
		"and %d by the PLT marker segments: %w", tile, packet, part, header, plt, ErrTruncated)
}

// resume goes on after packets were lost, at the first SOP segment of the
// tile-parts still to come that is in front of a packet still to come, and
// reports whether there is one. The packets before that one are lost too.
func (w *tilePartWalk) resume() bool {
	for w.more() {
		if !w.hand() {
			continue
		}
		if q, later, _, ok := w.sops.ahead(w.from, w.sops.seq); ok {
			w.r.pos, w.sops.skipTo = q, w.sops.seq+later
			return true
		}
	}
	return false
}

// partPLT returns the packet lengths listed in the header of a tile-part, as
// they are and as lengths of its data (pltOnTheData). data is what there is of it,
// and first how many of the tile's packets came before.
func (d *decoder) partPLT(tile, part int, data []byte, first int, sop bool) (listed, onData []int) {
	sod := d.tileParts[tile][part][0] - 2
	for _, r := range d.tilePartHeaders[tile] {
		if r[1] != sod {
			continue
		}
		lens, err := headerPLT(d.codestream, r[0], sod)
		if err != nil {
			return nil, nil // indexTileParts listed it, and the packets are read without them
		}
		// Psot counts from the SOT segment, which is before the header.
		size := int64(binary.BigEndian.Uint32(d.codestream[r[0]-6:])) - int64(sod+2-(r[0]-12))
		if size > int64(len(data)) {
			return lens, pltOfCutTilePart(lens, data, first, sop, size)
		}
		return lens, pltOnTheData(lens, data, first, sop)
	}
	return nil, nil
}

// decodeTileData decodes one tile's packets into its component coefficient
// arrays.
//
// qualityLimit > 0 stops the contributions after that many quality layers,
// which is what Config.QualityLayers asks for.
func (d *decoder) decodeTileData(h *codestream.Header, tile *tcd.Tile, tileIdx int, qualityLimit int) error {
	tileData := d.findTileData(tileIdx)
	if err := d.tilePartErr[tileIdx]; err != nil {
		return err
	}
	return d.decodeStandardTileData(h, tile, tileIdx, tileData, qualityLimit)
}

// tileWithoutData is decodeTileData for a tile the codestream holds no data of.
func (d *decoder) tileWithoutData(h *codestream.Header, tileIdx, qualityLimit int) error {
	if err := d.tilePartErr[tileIdx]; err != nil {
		return err
	}
	d.leftOut = d.leftOut || d.tileHasSamples(tileIdx)
	return d.checkParts(h, tileIdx, qualityLimit, &packetAt{})
}

// clampBitPlanes bounds a file-supplied magnitude bit-plane count against the
// width of the coefficient word this codestream is being decoded into: 31
// planes for int32, 62 for the int64 a binary32 component needs. A plane index
// above that contributes nothing. Without the cap a single byte in the
// code-block table buys 255 full decoding passes over every code-block, which
// is a denial of service rather than a decode.
func clampBitPlanes(n int, wide bool) int {
	if n < 0 {
		return 0
	}
	if limit := codestream.BitPlaneLimit(wide); n > limit {
		return limit
	}
	return n
}

// createImage creates the output image from the planes of its channels, all of
// one precision. Every channel is unsigned: planChannels refuses a signed one
// before the decode.
func (d *decoder) createImage(
	componentData [][]int32,
	width, height int,
	numComp int,
	precision int,
) (image.Image, error) {
	// Determine scaling factor. Precision comes from Ssiz and the standard
	// allows up to 38 bits, but the samples are int32: computing (1<<38)-1 in
	// int32 wraps to a negative maximum that then scales every output sample
	// through a division by a nonsense value.
	if precision < 1 {
		return nil, fmt.Errorf("jpeg2000: component precision %d is out of range", precision)
	}
	if precision > 31 {
		precision = 31
	}
	maxVal := int32((1 << precision) - 1)
	if maxVal <= 0 {
		return nil, fmt.Errorf("jpeg2000: component precision %d yields no usable sample range", precision)
	}

	switch numComp {
	case 1:
		// Grayscale
		if precision <= 8 {
			img := image.NewGray(image.Rect(0, 0, width, height))
			for y := 0; y < height; y++ {
				for x := 0; x < width; x++ {
					idx := y*width + x
					v := componentData[0][idx]
					if v < 0 {
						v = 0
					}
					if v > maxVal {
						v = maxVal
					}
					// Scale to 8-bit
					if precision != 8 {
						v = v * 255 / maxVal
					}
					img.SetGray(x, y, color.Gray{Y: uint8(v)})
				}
			}
			return img, nil
		}
		// 16-bit grayscale
		img := image.NewGray16(image.Rect(0, 0, width, height))
		for y := 0; y < height; y++ {
			for x := 0; x < width; x++ {
				idx := y*width + x
				v := componentData[0][idx]
				if v < 0 {
					v = 0
				}
				if v > maxVal {
					v = maxVal
				}
				// Scale to 16-bit
				v = scaleTo16(v, maxVal)
				img.SetGray16(x, y, color.Gray16{Y: uint16(v)})
			}
		}
		return img, nil

	case 3:
		// RGB
		if precision <= 8 {
			img := image.NewRGBA(image.Rect(0, 0, width, height))
			for y := 0; y < height; y++ {
				for x := 0; x < width; x++ {
					idx := y*width + x
					r := componentData[0][idx]
					g := componentData[1][idx]
					b := componentData[2][idx]

					// Clamp values
					r = clampInt32(r, 0, maxVal)
					g = clampInt32(g, 0, maxVal)
					b = clampInt32(b, 0, maxVal)

					// Scale to 8-bit
					if precision != 8 {
						r = r * 255 / maxVal
						g = g * 255 / maxVal
						b = b * 255 / maxVal
					}

					img.SetRGBA(x, y, color.RGBA{
						R: uint8(r),
						G: uint8(g),
						B: uint8(b),
						A: 255,
					})
				}
			}
			return img, nil
		}
		// 16-bit RGB
		img := image.NewRGBA64(image.Rect(0, 0, width, height))
		for y := 0; y < height; y++ {
			for x := 0; x < width; x++ {
				idx := y*width + x
				r := componentData[0][idx]
				g := componentData[1][idx]
				b := componentData[2][idx]

				r = clampInt32(r, 0, maxVal)
				g = clampInt32(g, 0, maxVal)
				b = clampInt32(b, 0, maxVal)

				// Scale to 16-bit
				r = scaleTo16(r, maxVal)
				g = scaleTo16(g, maxVal)
				b = scaleTo16(b, maxVal)

				img.SetRGBA64(x, y, color.RGBA64{
					R: uint16(r),
					G: uint16(g),
					B: uint16(b),
					A: 65535,
				})
			}
		}
		return img, nil

	case 4:
		// RGBA
		if precision <= 8 {
			img := image.NewRGBA(image.Rect(0, 0, width, height))
			for y := 0; y < height; y++ {
				for x := 0; x < width; x++ {
					idx := y*width + x
					r := clampInt32(componentData[0][idx], 0, maxVal)
					g := clampInt32(componentData[1][idx], 0, maxVal)
					b := clampInt32(componentData[2][idx], 0, maxVal)
					a := clampInt32(componentData[3][idx], 0, maxVal)

					if precision != 8 {
						r = r * 255 / maxVal
						g = g * 255 / maxVal
						b = b * 255 / maxVal
						a = a * 255 / maxVal
					}

					img.SetRGBA(x, y, color.RGBA{
						R: uint8(r),
						G: uint8(g),
						B: uint8(b),
						A: uint8(a),
					})
				}
			}
			return img, nil
		}
		// 16-bit RGBA
		img := image.NewRGBA64(image.Rect(0, 0, width, height))
		for y := 0; y < height; y++ {
			for x := 0; x < width; x++ {
				idx := y*width + x
				r := clampInt32(componentData[0][idx], 0, maxVal)
				g := clampInt32(componentData[1][idx], 0, maxVal)
				b := clampInt32(componentData[2][idx], 0, maxVal)
				a := clampInt32(componentData[3][idx], 0, maxVal)

				r = scaleTo16(r, maxVal)
				g = scaleTo16(g, maxVal)
				b = scaleTo16(b, maxVal)
				a = scaleTo16(a, maxVal)

				img.SetRGBA64(x, y, color.RGBA64{
					R: uint16(r),
					G: uint16(g),
					B: uint16(b),
					A: uint16(a),
				})
			}
		}
		return img, nil

	default:
		return nil, imageComponentCount(numComp)
	}
}

// imageColorModel is the color model of the image createImage returns for
// numComp components of the given precision: 8 bits or fewer are scaled to
// 8, more to 16, one component is gray and three or four are RGBA.
func imageColorModel(numComp, precision int) color.Model {
	switch {
	case numComp == 1 && precision <= 8:
		return color.GrayModel
	case numComp == 1:
		return color.Gray16Model
	case precision <= 8:
		return color.RGBAModel
	}
	return color.RGBA64Model
}

// imageConfig is what image.DecodeConfig returns for a JPEG 2000 file: its
// dimensions and the color model of the image Decode returns for it. It reads
// the headers only. A file Decode refuses because no image.Image holds what
// it would return is refused here with the same error; DecodeMetadata
// reports the header of such a file. What the body holds, or whether it is
// whole, is Decode's to find out.
//
// It used to return a Config with a nil ColorModel for every file, and one
// for files Decode refuses (defect 92).
func (d *decoder) imageConfig() (image.Config, error) {
	if err := d.readHeaders(); err != nil {
		return image.Config{}, err
	}
	h := d.header
	if err := checkHeaderDescribes(h); err != nil {
		return image.Config{}, err
	}
	plan, err := d.imagePlan()
	if err != nil {
		return image.Config{}, err
	}
	return image.Config{
		ColorModel: plan.colorModel(),
		Width:      int(h.ImageWidth - h.ImageXOffset),
		Height:     int(h.ImageHeight - h.ImageYOffset),
	}, nil
}

// imagePlan is the plan of the image Decode returns, from the headers alone,
// or the error with which Decode refuses a file no image.Image holds.
func (d *decoder) imagePlan() (*channelPlan, error) {
	plan, err := d.planChannels(len(d.header.ComponentInfo), false)
	if err != nil {
		return nil, err
	}
	return plan, plan.checkCount()
}

// decodedPlan is the plan of the image Decode returns, or an error where the file's
// boxes and main header show that no decode returns an image of it. It asks what
// decodeTiles asks of them before it reads the first packet, of the same functions.
//
// It leaves out what is asked of the request, the samples a decode may hold: an
// area or a reduced resolution of a file too large to decode whole is returned
// as Decode would return it. It leaves out what needs the bytes behind the main
// header as well: the tile-part headers, where the codestream ends, and whether it
// is long enough for its tiles (numTiles, checkResolutions).
//
// imagePlan is less than this, and image.DecodeConfig asks that: it gives the
// Config of a file that uses a feature this decoder does not have.
func (d *decoder) decodedPlan() (*channelPlan, error) {
	h, err := imageHeader(d.header, scopeSamples)
	if err != nil {
		return nil, err
	}
	folded := *d
	folded.header = h
	return folded.imagePlan()
}

// imageComponentCount refuses a component count that createImage has no
// image.Image for. decodeTiles asks before it does any work, and createImage
// answers with the same error for a count that reaches it.
func imageComponentCount(numComp int) error {
	switch numComp {
	case 1, 3, 4:
		return nil
	}
	return unsupportedf("%d channels as an image.Image, which holds one, three or four "+
		"(DecodeFloat, DecodeInt16 and DecodeHalf return any number of components)", numComp)
}

// scaleTo16 maps a sample in [0, maxVal] onto [0, 65535].
//
// The product is formed in 64 bits. In int32, v*65535 passes MaxInt32 for any
// v above 32768, and the wrapped quotient returned v-1 for every 16-bit
// sample in the upper half of the range — a lossless codestream decoded with
// half its values off by one. maxVal can exceed 65535 too, for precisions
// above 16, where the int32 product wrapped much further.
func scaleTo16(v, maxVal int32) int32 {
	return int32(int64(v) * 65535 / int64(maxVal))
}

// Helper function
func clampInt32(v, min, max int32) int32 {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

// ictDecode holds the first three components of a codestream that uses the
// irreversible color transform, as the unrounded output of the 9/7 synthesis,
// until the inverse transform has run and the result can be rounded once.
//
// Two conversions to integer used to sit on this path, and both moved the
// result away from what a reference decoder returns for the same bytes.
//
// The tile decoder rounds its 9/7 output, which is right for a component that
// is already a sample. Under the ICT it is not one yet: R, G and B are weighted
// sums of Y, Cb and Cr, so rounding the three and then the sums rounds twice,
// and the first rounding goes through the transform's coefficients — up to
// 0.5·(1 + 1.772) counts in blue. OpenJPEG and OpenJPH both carry floats from
// the synthesis through the color transform and round at the end.
//
// The second conversion was int32(v + 0.5) on the transform's output. The
// samples are still DC level shifted there, so about half of them are negative,
// and that expression truncates toward zero: it rounds a negative value up.
// Every sample below mid-gray came back one count high about half the time.
// The rounding is now tcd.RoundSample, the same one the tile decoder applies to
// a component that is not under the color transform.
//
// Measured on a lossy 60x44 RGB codestream written by OpenJPEG, against
// OpenJPEG's own decode of it: mean signed difference +0.50 and largest
// difference 3 with both conversions; +0.004 and 2 with the truncation alone
// fixed; and no difference above 1 with one rounding. What is left is
// OpenJPEG's constant for the highpass samples of the 9/7, 33 parts in a
// million low, and its single precision, both a small part of a count at the
// 8 bits of that file.
type ictDecode struct {
	planes [3][]float64
}

// newICTDecode returns the buffer for a codestream the inverse ICT applies to,
// and nil for any other.
func newICTDecode(h *codestream.Header, numComp, n int) *ictDecode {
	if h.CodingStyle.MultipleComponentXf == 0 || numComp < 3 ||
		h.CodingStyle.IsReversible() || h.WideSamples() {
		return nil
	}
	b := &ictDecode{}
	for c := range b.planes {
		b.planes[c] = make([]float64, n)
	}
	return b
}

// place puts the unrounded samples of a tile-component where placeSamples puts
// the rounded ones, if the color transform touches the component: its
// DataFloat, which the tile decoder leaves holding the 9/7 synthesis output.
func (b *ictDecode) place(c int, tc *tcd.TileComponent, at placement) {
	if b == nil || c >= len(b.planes) {
		return
	}
	placeSamples(b.planes[c], tc.DataFloat, tc, at)
}

// finish applies the inverse color transform and rounds the result into the
// integer planes the rest of the decoder works in. newICTDecode sized the
// buffers for those planes: three of them, sample for sample.
func (b *ictDecode) finish(dst [][]int32) {
	mct.InverseICT(b.planes[0], b.planes[1], b.planes[2])
	for c := range b.planes {
		for i, v := range b.planes[c] {
			dst[c][i] = tcd.RoundSample(v)
		}
	}
}

// rctDecode holds the first three components of a codestream that uses the
// reversible color transform in 64 bits, from the first tile whose wavelet
// synthesis did not fit 32 until the transform has run. Only a damaged file
// has one, so nothing is allocated for any other.
type rctDecode struct {
	planes [3][]int64
}

// place puts the samples of a tile-component in the 64-bit planes too, once
// there are any. The first tile-component that has 64-bit samples makes all
// three, from what the integer planes hold by then.
func (r *rctDecode) place(c int, tc *tcd.TileComponent, at placement, componentData [][]int32) {
	if c >= len(r.planes) || len(componentData) < len(r.planes) {
		return
	}
	if r.planes[c] == nil {
		if tc.Data64 == nil {
			return
		}
		for i := range r.planes {
			r.planes[i] = make([]int64, len(componentData[i]))
			for j, v := range componentData[i] {
				r.planes[i][j] = int64(v)
			}
		}
	}
	placeSamples(r.planes[c], tc.Samples64(), tc, at)
}

// finish applies the inverse color transform to the integer planes.
func (r *rctDecode) finish(dst [][]int32) {
	if r.planes[0] == nil {
		mct.InverseRCT(dst[0], dst[1], dst[2])
		return
	}
	mct.InverseRCT64(r.planes[0], r.planes[1], r.planes[2])
	for c := range r.planes {
		for i, v := range r.planes[c] {
			dst[c][i] = mct.SaturateInt32(v)
		}
	}
}

// levelShift undoes the DC level shift of the unsigned components, and holds
// every integer sample to its component's range, as the references do. The
// words of a component with an NLT point transform have a range of their own;
// see holdFloatWords.
func levelShift(h *codestream.Header, componentData [][]int32) {
	for c := range componentData {
		if !h.HasNLT(c) {
			info := h.ComponentInfo[c]
			mct.LevelShiftSamples(componentData[c], info.Precision(), info.IsSigned())
		}
	}
}

// inverseNLT applies the inverse NLT Type 3 point transform to every component
// that carries an NLT marker, at the sample width that marker declares. A
// precision the transform is not defined for is reported as an error rather
// than skipped, because skipping it would hand back plausible-looking but
// wrong samples.
func (d *decoder) inverseNLT(componentData [][]int32) error {
	for c := range componentData {
		precision, ok := d.header.NLTPrecision(c)
		if !ok {
			continue
		}
		if precision < 2 || precision > 32 {
			return fmt.Errorf("NLT component %d declares unsupported precision %d", c, precision)
		}
		nltType3(componentData[c], precision)
	}
	return nil
}

// decodePlanes decodes all tiles and applies the inverse component transform,
// the inverse DC level shift and the inverse NLT point transform, returning
// the reconstructed component sample planes. It is shared by decodeTilesFloat,
// decodeHalf and decodeInt16. Each has run checkSupported before it comes
// here, since each first reads the NLT segments to say what the file holds,
// and can only do that for a file this decoder supports.
func (d *decoder) decodePlanes(cfg *Config) (componentData [][]int32, width, height int, err error) {
	if err := d.checkCut(); err != nil {
		return nil, 0, 0, err
	}
	h := d.header

	width, height, numComp, reduce, err := d.planeDimensions(cfg)
	if err != nil {
		return nil, 0, 0, err
	}
	// A region decode allocates the region, as on the integer path.
	if width, height, err = d.takeArea(cfg, reduce, width, height); err != nil {
		return nil, 0, 0, err
	}
	d.reduceRes = reduce

	// Check if any component has NLT (float mode)
	hasNLT := false
	for c := 0; c < numComp; c++ {
		if h.HasNLT(c) {
			hasNLT = true
			break
		}
	}

	// Decode tiles into int32 component data (same as integer path)
	componentData = make([][]int32, numComp)
	for c := 0; c < numComp; c++ {
		componentData[c] = make([]int32, width*height)
	}
	var wide *wideDecode
	if h.WideSamples() {
		wide = newWideDecode(numComp, width*height)
	}
	// Under the irreversible color transform the first three components stay
	// in floating point until it has been undone; see ictDecode.
	ict := newICTDecode(h, numComp, width*height)
	rct := &rctDecode{}

	tileDecoder := d.newTileDecoder(h, reduce)
	numTiles, err := d.numTiles()
	if err != nil {
		return nil, 0, 0, err
	}

	for tileIdx := 0; tileIdx < numTiles; tileIdx++ {
		if err := d.decodeTile(tileDecoder, tileIdx, componentData, wide, ict, rct, width, height, cfg); err != nil {
			return nil, 0, 0, fmt.Errorf("decoding tile %d: %w", tileIdx, err)
		}
	}
	d.listShort()

	if wide != nil {
		if err := wide.finish(h, componentData, approximate(h, reduce, d.partial(cfg))); err != nil {
			return nil, 0, 0, err
		}
	}

	// Apply inverse MCT
	if wide == nil && h.CodingStyle.MultipleComponentXf != 0 && numComp >= 3 {
		if h.CodingStyle.IsReversible() {
			rct.finish(componentData)
		} else if ict != nil {
			ict.finish(componentData)
		}
	}

	levelShift(h, componentData)
	if wide == nil { // wide.finish has held them
		holdFloatWords(h, componentData, approximate(h, reduce, d.partial(cfg)))
	}

	// Apply inverse NLT after DC shift
	if hasNLT {
		if err := d.inverseNLT(componentData); err != nil {
			return nil, 0, 0, err
		}
	}

	return componentData, width, height, nil
}

// decodeHalf decodes the image as a HalfImage.
func (d *decoder) decodeHalf(cfg *Config) (*HalfImage, error) {
	if err := d.readFormat(); err != nil {
		return nil, fmt.Errorf("reading format: %w", err)
	}

	if err := d.parseCodestream(); err != nil {
		return nil, fmt.Errorf("parsing codestream: %w", err)
	}

	h := d.header
	numComp := int(h.NumComponents)
	if numComp == 0 || len(h.ComponentInfo) == 0 {
		return nil, fmt.Errorf("invalid image: no components")
	}

	// The checks below read the NLT segments to say what kind of samples the
	// file holds, which they can only do for the type this decoder applies.
	// A file with another, or with one in a tile-part header, is refused for
	// that, by name, before it is called something it is not. The same goes for
	// a file of another part.
	if err := d.checkSupported(); err != nil {
		return nil, err
	}

	// Refuse anything that is not 16-bit half sample data. Decoding it as
	// half anyway would produce silent garbage.
	for c := 0; c < numComp; c++ {
		if !h.ComponentInfo[c].IsSigned() {
			return nil, fmt.Errorf("component %d is unsigned: not half float data", c)
		}
		nltPrecision, isNLT := h.NLTPrecision(c)
		if !isNLT {
			return nil, fmt.Errorf("component %d has no NLT marker: not half float data", c)
		}
		if nltPrecision != 16 {
			return nil, fmt.Errorf("component %d declares %d-bit NLT samples, want 16", c, nltPrecision)
		}
		if p := h.ComponentInfo[c].Precision(); p != 16 {
			return nil, fmt.Errorf("component %d has %d-bit precision, want 16", c, p)
		}
	}

	componentData, width, height, err := d.decodePlanes(cfg)
	if err != nil {
		return nil, err
	}

	components := make([][]uint16, numComp)
	for c := 0; c < numComp; c++ {
		components[c] = make([]uint16, width*height)
		for i, v := range componentData[c] {
			components[c][i] = uint16(v)
		}
	}

	return &HalfImage{
		Width:      width,
		Height:     height,
		Components: components,
	}, nil
}

// decodeInt16 decodes the image as an Int16Image.
func (d *decoder) decodeInt16(cfg *Config) (*Int16Image, error) {
	if err := d.readFormat(); err != nil {
		return nil, fmt.Errorf("reading format: %w", err)
	}

	if err := d.parseCodestream(); err != nil {
		return nil, fmt.Errorf("parsing codestream: %w", err)
	}

	h := d.header
	numComp := int(h.NumComponents)
	if numComp == 0 || len(h.ComponentInfo) == 0 {
		return nil, fmt.Errorf("invalid image: no components")
	}

	// As in decodeHalf: an NLT segment says "float data" below only if it is
	// of the type this decoder applies, so any other is refused first.
	if err := d.checkSupported(); err != nil {
		return nil, err
	}

	// Refuse anything that is not a signed integer of at most 16 bits. The
	// samples of such a component fit int16 exactly; anything else would be
	// truncated or reinterpreted, silently.
	for c := 0; c < numComp; c++ {
		if h.HasNLT(c) {
			return nil, fmt.Errorf("component %d has an NLT marker: float data, not integers", c)
		}
		if !h.ComponentInfo[c].IsSigned() {
			return nil, fmt.Errorf("component %d is unsigned: not signed integer data", c)
		}
		if p := h.ComponentInfo[c].Precision(); p > 16 {
			return nil, fmt.Errorf("component %d has %d-bit precision, want at most 16", c, p)
		}
	}

	componentData, width, height, err := d.decodePlanes(cfg)
	if err != nil {
		return nil, err
	}

	components := make([][]int16, numComp)
	depth := 0
	for c := 0; c < numComp; c++ {
		p := h.ComponentInfo[c].Precision()
		depth = max(depth, p)
		// levelShift has held every sample to the range the component
		// declares, which is at most int16's.
		components[c] = make([]int16, width*height)
		for i, v := range componentData[c] {
			components[c][i] = int16(v)
		}
	}

	return &Int16Image{
		Width:      width,
		Height:     height,
		Components: components,
		BitDepth:   depth,
	}, nil
}

// decodeFloat decodes the image as a FloatImage.
func (d *decoder) decodeFloat(cfg *Config) (*FloatImage, error) {
	if err := d.readFormat(); err != nil {
		return nil, fmt.Errorf("reading format: %w", err)
	}

	if err := d.parseCodestream(); err != nil {
		return nil, fmt.Errorf("parsing codestream: %w", err)
	}

	return d.decodeTilesFloat(cfg)
}

// decodeTilesFloat decodes all tiles and assembles a FloatImage output.
func (d *decoder) decodeTilesFloat(cfg *Config) (*FloatImage, error) {
	h := d.header

	numComp := int(h.NumComponents)
	if numComp == 0 || len(h.ComponentInfo) == 0 {
		return nil, fmt.Errorf("invalid image: no components")
	}
	precision := h.ComponentInfo[0].Precision()
	signed := h.ComponentInfo[0].IsSigned()

	// Check if any component has NLT (float mode)
	hasNLT := false
	for c := 0; c < numComp; c++ {
		if h.HasNLT(c) {
			hasNLT = true
			break
		}
	}

	// Before the cut is looked at, as Decode refuses what it cannot return.
	if err := d.checkSupported(); err != nil {
		return nil, err
	}
	if err := checkFloat32Depth(h, true); err != nil {
		return nil, err
	}
	// A point transform over any other width makes signed integers of its words,
	// not floats, and nothing here returns those.
	for c := 0; c < numComp; c++ {
		if p, ok := h.NLTPrecision(c); ok && p != 16 && p != 32 {
			return nil, unsupportedf("NLT type 3 over %d bits (component %d; 16 and 32, the widths of floating-point samples, are decoded)", p, c)
		}
	}

	componentData, width, height, err := d.decodePlanes(cfg)
	if err != nil {
		return nil, err
	}

	// Reinterpret as float
	if hasNLT {
		// Reinterpret the sample bits as floating point at the width the NLT
		// marker declares: binary32 bit patterns directly, binary16 patterns
		// widened to float32.
		components := make([][]float32, numComp)
		for c := 0; c < numComp; c++ {
			components[c] = make([]float32, width*height)
			nltPrecision, isNLT := h.NLTPrecision(c)
			switch {
			case isNLT && nltPrecision == 32:
				for i, v := range componentData[c] {
					components[c][i] = math.Float32frombits(uint32(v))
				}
			case isNLT && nltPrecision == 16:
				for i, v := range componentData[c] {
					components[c][i] = halfToFloat32(uint16(v))
				}
			default:
				for i, v := range componentData[c] {
					components[c][i] = float32(v)
				}
			}
		}

		return &FloatImage{
			Width:      width,
			Height:     height,
			Components: components,
			BitDepth:   32,
			Signed:     true,
		}, nil
	}

	// Non-NLT path: standard float conversion
	compFloat := make([][]float64, numComp)
	for c := 0; c < numComp; c++ {
		compFloat[c] = make([]float64, len(componentData[c]))
		for i, v := range componentData[c] {
			compFloat[c][i] = float64(v)
		}
	}

	return d.createFloatImage(compFloat, width, height, numComp, precision, signed)
}

// createFloatImage creates a FloatImage from float64 component data.
func (d *decoder) createFloatImage(
	compFloat [][]float64,
	width, height int,
	numComp int,
	precision int,
	signed bool,
) (*FloatImage, error) {
	components := make([][]float32, numComp)
	for c := 0; c < numComp; c++ {
		components[c] = make([]float32, width*height)
		for i, v := range compFloat[c] {
			components[c][i] = float32(v)
		}
	}

	return &FloatImage{
		Width:      width,
		Height:     height,
		Components: components,
		BitDepth:   precision,
		Signed:     signed,
	}, nil
}

// takeArea returns the size of the output, which is the image's, width by
// height, or that of the decode area where the caller gave one, and keeps the
// area in region. It is where an area is refused, once for every decode and
// before a plane is sized by it: one that holds no sample of the image at the
// resolution asked for. That is an area outside the image, one that is empty,
// or one with no multiple of 2^reduce of the reference grid between its sides,
// where a resolution has its samples (ISO/IEC 15444-1 Equation B-14).
// opj_decompress refuses each.
//
// Until this the first two returned the whole image. The last sized the planes
// at nothing: the image decodes divided by that size and panicked, for 192 of
// the 256 one-sample areas of a 16x16 image one level down, and the others
// returned an image of no samples (defect 116).
//
// It is also where an area is held to the sample limit, which counts two
// things. One is the planes returned. The other is the tiles the area
// reaches: a tile is built and transformed whole, so a corner of a tile of
// 16384x16384 costs what all of it does, and an image in one tile costs an
// area what it costs a decode of the image. The rest of the image is built
// nowhere and is not counted (defect 155).
func (d *decoder) takeArea(cfg *Config, reduce, width, height int) (int, int, error) {
	r := decodeRegion(cfg, d.header, reduce)
	if r == nil {
		return width, height, nil
	}
	if r.Empty() {
		h, a := d.header, cfg.DecodeArea
		return 0, 0, fmt.Errorf("jpeg2000: no sample of the %dx%d image is in Config.DecodeArea (%d,%d)-(%d,%d) with Config.ReduceResolution %d",
			h.ImageWidth-h.ImageXOffset, h.ImageHeight-h.ImageYOffset, a.Min.X, a.Min.Y, a.Max.X, a.Max.Y, reduce)
	}
	d.region, d.areaCorner = r, areaOfImage(cfg, d.header).Min
	numComp, limit := len(d.header.ComponentInfo), d.sampleLimit()
	if r.Dy() > limit/r.Dx() || numComp > limit/(r.Dx()*r.Dy()) {
		return 0, 0, fmt.Errorf("jpeg2000: %d component planes of %dx%d, the size of Config.DecodeArea with "+
			"Config.ReduceResolution %d, are more than the %d samples a decode may hold", numComp, r.Dx(), r.Dy(), reduce, limit)
	}
	if n := d.reachedSamples(reduce); n > uint64(limit) {
		return 0, 0, fmt.Errorf("jpeg2000: the tiles Config.DecodeArea reaches have %d samples between them with "+
			"Config.ReduceResolution %d, more than the %d a decode may hold: a tile is decoded whole, and this image's are up to %dx%d",
			n, reduce, limit, min(d.header.TileWidth, d.header.ImageWidth), min(d.header.TileHeight, d.header.ImageHeight))
	}
	return r.Dx(), r.Dy(), nil
}

// span is what a decode area takes of one axis of the reference grid at the
// resolution decoded, from lo up to hi.
type span struct{ lo, hi int64 }

// areaSpans returns the two spans of the decode area in d.region, which is
// counted from the image's corner.
func (d *decoder) areaSpans(reduce int) (x, y span) {
	ox := int64(codestream.CeilShift(int(d.header.ImageXOffset), reduce))
	oy := int64(codestream.CeilShift(int(d.header.ImageYOffset), reduce))
	return span{ox + int64(d.region.Min.X), ox + int64(d.region.Max.X)},
		span{oy + int64(d.region.Min.Y), oy + int64(d.region.Max.Y)}
}

// takes reports whether any of the samples c0 up to c1 of a component is
// written inside the span. Each covers sub samples of the reference grid from
// its own coordinate times sub (see decodeTile), so the last can reach past
// the end of its tile, into columns that are another's: it is the samples
// that are asked about and not the tile. first is the component's first sample,
// which is written on what is before it too (firstSample).
func (s span) takes(c0, c1, sub, first int) bool {
	return c0 < c1 && (c0 == first || int64(c0)*int64(sub) < s.hi) && int64(c1)*int64(sub) > s.lo
}

// reachedSamples returns how many samples a decode of the area in d.region
// builds: those of every tile-component that has one inside it, whole, at the
// resolution decoded. It is held at the largest number 64 bits have.
//
// Whether a tile-component is reached is asked of its columns and of its rows
// apart, so the samples of a component are the columns of the tiles that are
// reached across by the rows of those reached down, and no product of tiles
// and components is walked: a header may declare 65,535 of one and 16,384 of
// the other. Components of one subsampling have one answer.
func (d *decoder) reachedSamples(reduce int) uint64 {
	h := d.header
	x, y := d.areaSpans(reduce)
	along := func(s span, offset uint32, tiles, sub int, bounds func(k int) (int, int)) uint64 {
		n := uint64(0)
		for k := 0; k < tiles; k++ {
			t0, t1 := bounds(k)
			c0 := codestream.CeilShift(ceilDivInt(t0, sub), reduce)
			c1 := codestream.CeilShift(ceilDivInt(t1, sub), reduce)
			if s.takes(c0, c1, sub, firstSample(offset, sub, reduce)) {
				n += uint64(c1 - c0)
			}
		}
		return n
	}
	columns, rows := map[int]uint64{}, map[int]uint64{}
	total := uint64(0)
	for c := range h.ComponentInfo {
		dx, dy := subsampling(h, c)
		if _, ok := columns[dx]; !ok {
			columns[dx] = along(x, h.ImageXOffset, int(h.NumTilesX), dx, func(k int) (int, int) {
				x0, _, x1, _ := h.TileBounds(k, 0)
				return x0, x1
			})
		}
		if _, ok := rows[dy]; !ok {
			rows[dy] = along(y, h.ImageYOffset, int(h.NumTilesY), dy, func(k int) (int, int) {
				_, y0, _, y1 := h.TileBounds(0, k)
				return y0, y1
			})
		}
		total = addSat(total, mulSat(columns[dx], rows[dy]))
	}
	return total
}

// decodeRegion returns the requested decode area in the coordinates of the
// reduced-resolution output, clipped to the image, or nil for a full decode. It
// is empty where the area holds no sample there; see takeArea.
//
// The area a caller gives is in full-resolution image coordinates, which is the
// only system they can express it in without knowing what reduction was
// applied; everything downstream works in the reduced output's coordinates.
//
// It goes down a resolution corner by corner on the reference grid, where
// the image's own corner is at its offset: a corner at x from the image's is
// at XOsiz + x, which n levels down is ceil((XOsiz + x) / 2^n), and the
// output starts at ceil(XOsiz / 2^n) (ISO/IEC 15444-1 Equation B-14). The
// corners used to be reduced as they were given, counted from the image's
// corner, which is the same number only where the offset is a multiple of
// 2^n. With an offset that is not, the output was a column or a row out of
// place, or of the wrong size: an image at (97, 61) asked for (130, 130) to
// (180, 180) two levels down came back 12 by 12 where opj_decompress -d -r 2
// returns 13 by 13.
func decodeRegion(cfg *Config, h *codestream.Header, reduce int) *image.Rectangle {
	if cfg == nil || cfg.DecodeArea == nil {
		return nil
	}
	want := areaOfImage(cfg, h)
	if reduce > 0 && !want.Empty() {
		ox, oy := int(h.ImageXOffset), int(h.ImageYOffset)
		want = image.Rect(
			reducedExtent(ox, ox+want.Min.X, reduce), reducedExtent(oy, oy+want.Min.Y, reduce),
			reducedExtent(ox, ox+want.Max.X, reduce), reducedExtent(oy, oy+want.Max.Y, reduce))
	}
	return &want
}

// areaOfImage returns what of the image is in Config.DecodeArea, which there
// is, at full size and counted from the image's corner.
func areaOfImage(cfg *Config, h *codestream.Header) image.Rectangle {
	return cfg.DecodeArea.Intersect(image.Rect(0, 0,
		int(h.ImageWidth)-int(h.ImageXOffset), int(h.ImageHeight)-int(h.ImageYOffset)))
}
