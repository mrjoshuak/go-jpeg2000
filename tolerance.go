package jpeg2000

// What a decode does with input that is not what the standard allows.
//
// The default is to refuse it with an error that names what is wrong, since
// an image and a nil error say the samples are the file's. A caller who would
// rather have what can be read asks for Tolerant, for one decode in Config or
// for the program with SetDefaultTolerance, and learns from a Report what the
// decode went past.
//
// Seven kinds of deviation are tolerated today: bytes that are not there or not
// what they were, as far as the codestream shows it (ErrTruncated), an HT
// code-block whose coefficients do not fit the decoder's word
// (ErrUnsupportedFeature), a tile-part whose header or PLT cannot be read,
// whose length is wrong or whose tile the image does not have, a sample
// that is no index of the file's palette, a box behind the codestream of a
// JPX file whose length is no box's or that starts where the codestream has not
// ended, with the header box not in front of it, and boxes that are not in the
// places and the numbers a file has them in (checkPlace), or a file type or
// image header box that is not as its table says.

import (
	"errors"
	"io"
	"sync/atomic"
)

// Tolerance says whether a decode refuses input that is not what the standard
// allows or decodes what it can of it. The zero value means the package
// default, which is Strict unless SetDefaultTolerance has changed it. A value
// other than zero, Strict and Tolerant is Strict.
type Tolerance int

const (
	// Strict refuses input that is not what the standard allows, whatever
	// the package default is.
	Strict Tolerance = iota + 1

	// Tolerant decodes what can be read of such input, and lists what it went
	// past in Config.Report. What a packet or a code-block could not give is left
	// as if it were absent, as OpenJPH's resilient mode leaves it. A tile that lost
	// packets, or has a damaged one, with more of it after them ends there, or
	// goes on at the next SOP segment where the file has them, without that
	// packet and the later packets of the precincts that lost one. An HT
	// code-block whose coefficients need more bit-planes than this decoder
	// has, or whose bytes are not those of a code-block, is left at zero;
	// a ProgressiveDecoder, which has no Report, refuses it all the same. A
	// tile-part whose length (Psot) is wrong ends at the next SOT or EOC marker,
	// or before zeros in front of it, and its tile is left out unless it then
	// has all its packets and they end there too. A codestream that stops inside a
	// tile-part header (ErrTruncated) ends in front of that tile-part, whatever the
	// bytes of the header hold. Otherwise a tile ends at a tile-part whose
	// header cannot be read: its tile-parts in front of that one are used, and that
	// one and those behind it are not. An EOC marker in such a header does not end
	// the codestream. OpenJPH's resilient mode differs, as measured with the fault in
	// the first header of a file: past an SOC, EOC or EPH marker or a segment length
	// of 0 to 2 it reads on and keeps the tile, and for a segment it knows with a
	// length past the end of the file it keeps no tile. This decoder ends the tile at
	// that tile-part in both cases. If the length of such a tile-part is wrong too,
	// the next is found by its SOT marker: bytes that read as a tile-part, as a
	// comment that quotes one has them, are then taken for one, and an EOC marker
	// behind them for the end. A tile-part of a tile the image does not have is
	// passed over. Packets whose PLT marker segments cannot be read are read by
	// their headers. A sample past the last entry of a palette takes that entry.
	// Behind the codestream of a JPX file, a header box that the
	// file ends inside, or a box whose length is no box's, ends the file: the
	// boxes from there on are not used, and the color may be in one. So does its
	// codestream box where the codestream does not end where the box does and no
	// header box is in front of it. A JP2
	// header box with no image header box in it gives the color it has, a JPX file
	// with no image header box anywhere is its codestream, without a color, and an
	// image header box that is not as T.800 Table I.5 says is passed over if every
	// field is there. A second signature box is passed over. A file whose file type
	// box is missing or not the second box is read by the rules of a JP2 file up to
	// that box, and by those of the last one where there are several, which can
	// lose the color of a JPH or JPX file. Nothing else this decoder does not
	// implement is tolerated: that is refused with ErrUnsupportedFeature as by
	// Strict.
	Tolerant
)

// defaultTolerant is the package default: false is Strict.
var defaultTolerant atomic.Bool

// SetDefaultTolerance sets the tolerance of every decode whose Config does not
// choose one, which includes every decode through the standard library's
// image.Decode, that of the two that read the headers alone, DecodeMetadata and
// image.DecodeConfig, and that of BuildPacketIndex and ExtractPackets. Tolerant
// makes that default tolerant; any other value, the zero value included, makes
// it Strict again. It is safe for concurrent use, and it changes the default
// for the whole program, every package in it included.
//
// A decode through image.Decode cannot be given a Config, so under a tolerant
// default it returns a partial image with a nil error and no report of what
// was missing. A caller that has to know uses DecodeConfig with a Report. The
// two that read the headers have no report either: they describe the image such a
// decode returns, with no color where the box that gives it could not be read. The
// two packet functions take no Config either: under a tolerant default they
// return the packets before the cut, and nothing says there was one. They refuse a
// tile-part header that cannot be read as they do under Strict.
//
// A ProgressiveDecoder has the default too, and no report either.
// Its Reconstruct says what it leaves out under a tolerant one, and which HT
// code-blocks it refuses all the same.
func SetDefaultTolerance(t Tolerance) {
	defaultTolerant.Store(t == Tolerant)
}

// ErrTruncated is wrapped by the error a decode, BuildPacketIndex or
// ExtractPackets returns for a codestream that ends before its own markers say
// it does: a tile-part shorter than its Psot declares, whether the codestream
// ends there or another tile-part begins, a tile-part header or marker segment
// the data stops inside, a packet the data stops inside where the tile-part
// runs to an EOC marker that is not there or the tile has another tile-part
// after it, packets missing before a tile-part by the count of its SOP segment
// or the PLT of the one before, or a JP2 codestream box shorter than its
// length. A codestream whose last two bytes are those of an EOC marker is not
// taken to stop inside a marker segment of a tile-part header: that header
// cannot be read, and the error for it does not wrap ErrTruncated. This is
// wrapped too for a tile whose SOP segments are not where its packets end,
// which is what damage to a packet header or to a segment looks like; the two
// packet functions do not look where PLT places the packets. A decode returns
// it too where a packet's header and the PLT marker segments give the packet
// two lengths, since the file then contradicts itself. And so does a decode,
// and DecodeMetadata, for a JPX file that lists neither jp2 nor jph as
// compatible and ends inside a header box behind its codestream (jp2h, jpch,
// jplh or rreq): the codestream is whole, and what the box says of the image is
// not known. One that ends inside any other box there is read.
//
// Every read of a file returns it for one that ends in front of its codestream,
// whatever the tolerance: with no byte in it, inside its signature box or another
// box, inside the length and type of one, or between two with no codestream box
// yet. Not so where the last box says that it runs to the end of the file, since no
// more of the file would then be a codestream box. A strict read returns it, by the
// same rule, for such a JPX file that ends before an image header box has come:
// that may be behind the codestream, and a file without one is not told from a file
// cut in front of it. BuildPacketIndex, ExtractPackets and
// NewProgressiveDecoderFromCodestream return it for a codestream of no bytes.
//
// image.Decode and image.DecodeConfig know a raw codestream by its first 4 bytes
// and a file of boxes by its first 12. Of fewer they return image.ErrFormat, whether
// the input ended there or failed.
//
// An io.Reader that fails with an error of its own is not a file that ended: a read
// that meets the error returns it, wrapped, and not this one. The exception is
// io.ErrUnexpectedEOF, by which Go's own readers name an input that ended early.
// Past the first 12 bytes, a read of a file of boxes, or DecodeMetadata inside a
// codestream's main header, can take it for the end of the file and return this one.
//
// A decode also returns it for an HT code-block whose bytes cannot be those of
// one, and for a codestream with no tile-part of a tile that holds samples,
// however many tiles it has and however short it is. A tile that no sample falls
// in, which subsampling can leave, needs no tile-part. The two packet functions
// return it for neither: they read no code-block, and they list the tile's
// packets as ones that are not there. For a decode, a codestream
// that ends with an EOC marker is also cut short where a tile has fewer
// tile-parts than it declares and the decode needs a packet from one that is not
// there. Where it needs none, as at a ReduceResolution whose
// resolutions are all there, every sample is right and there is no error.
//
// Test for it with errors.Is. A codestream that ends inside its main header is
// refused with it whatever the tolerance, since nothing can be decoded without
// that header; so is its DecodeMetadata.
//
// A codestream truncated as ISO/IEC 15444-1 B.11 allows, with the lengths and
// the number of its tile-parts corrected to what remains, is not cut short and
// decodes. So does one that ends after a whole tile-part without an EOC
// marker, as a prefix of a file written with Options.TilePartsPerResolution
// does, if it has some of every tile. The tile-parts such a file declares and
// does not have are listed in the Report of a decode that is given one,
// whatever its Tolerance.
//
// Whole packets missing from the end of a tile-part, with more of its tile
// after it, show only where the file has PLT or SOP marker segments: without
// either, and with lengths that agree, it cannot be told from a file written
// that way, and decodes to a wrong image with no error. So does a file whose
// damage leaves every packet as long as it was, SOP or not: bytes of
// code-blocks changed in place are seen only where an HT code-block is left
// that no encoder writes.
var ErrTruncated = errors.New("jpeg2000: codestream is cut short")

// Report is what a tolerant decode went past.
type Report struct {
	// Tolerated holds, in the order found, the error a strict decode would
	// have returned for each deviation a tolerant one went past. Each wraps
	// the error that names its kind; tell them apart with errors.Is:
	//
	//   - ErrTruncated: the file ended early, or lost or damaged packets. What
	//     they held is missing from the image, a tile's detail or all of it.
	//     Or an HT code-block is damaged, one entry for each, and is zero.
	//     Or a JPX file ends inside a header box behind its codestream, and the
	//     image is whole, but its color may be in what is missing.
	//   - ErrUnsupportedFeature: the file holds an HT code-block this decoder
	//     does not decode, one entry for each. The block is zero, so the
	//     samples it reaches are wrong and the others are as they should be.
	//     Damage inside a block can look like this too.
	//   - neither: a tile-part has a header that cannot be read, and what it
	//     held is missing; or tile-parts of a tile come behind such a header and
	//     are not used, listed once for the tile with how many they are. Where an
	//     EOC marker is what is wrong with the header, the tile-parts of other
	//     tiles behind it are there and are used. Or a tile-part has a length
	//     (Psot) that is less than it has, or 0
	//     where it is not the last, listed once for a tile. After a wrong length with no other entry for its tile, the
	//     tile has all its packets, and they ended where its data does. Or a
	//     tile-part is of a tile the image does not have (Isot), listed once for
	//     a tile number, and what it held is not used. Or the PLT marker segments
	//     of a tile-part cannot be read, listed once for it, and its packets were
	//     read by their headers. A PLT with a length past 2^31-1 is listed as an
	//     ErrUnsupportedFeature. Or a component has samples past the last entry
	//     of the palette, listed once for it with the first of them, and each
	//     took the last entry. A decode at a reduced size or of fewer layers
	//     lists none: its samples are not the file's own indices. Or a box behind
	//     the codestream of a JPX file has a length shorter than its own header,
	//     and it and the boxes behind it, the color among them if it is there,
	//     are not used. Or the codestream box of a JPX file ends where its
	//     codestream does not, with no JP2 header box in front of it, and the
	//     boxes behind it are not used. Or the JP2 header box has no image
	//     header box, or a JPX file has none anywhere, or an image header box
	//     has another length, a side of 0 or a number of components that is not
	//     1 to 16,384, and the
	//     image is what the codestream and the boxes that are there say. Or the
	//     file has more than one signature box, or has its file type box missing,
	//     out of its place, twice or with a list that ends inside an entry, and
	//     the color may not be the one its own format gives it.
	//
	// It is empty
	// after a decode that went past nothing. After a strict one it has at most
	// one entry, for a codestream without all the tile-parts its tiles declare,
	// which is not always an error; see ErrTruncated.
	Tolerated []error
}

// tolerant reports whether a decode under cfg is tolerant.
func tolerant(cfg *Config) bool {
	if cfg == nil || cfg.Tolerance == 0 {
		return defaultTolerant.Load()
	}
	return cfg.Tolerance == Tolerant
}

// tolerate is the one place a decode decides what to do with a deviation: a
// strict decode returns err, and a tolerant one adds it to the report, if the
// caller asked for one, and goes on.
func (d *decoder) tolerate(err error) error {
	if err := d.goPast(err); err != nil {
		return err
	}
	d.leftOut = true
	return nil
}

// goPast is tolerate for a deviation in the boxes about a codestream, which
// takes none of the coded data from the decode: its samples are exact if they
// would have been without it (approximate).
func (d *decoder) goPast(err error) error {
	if !d.tolerant {
		return err
	}
	d.list(err)
	return nil
}

// list adds what a decode went past to the report, if the caller asked for one.
func (d *decoder) list(err error) {
	if d.report != nil {
		d.report.Tolerated = append(d.report.Tolerated, err)
	}
}

// newDecoderConfig is newDecoder for a decode under cfg: it takes the
// tolerance and the reading of color cfg chooses and empties the report cfg
// points at.
func newDecoderConfig(r io.Reader, cfg *Config) *decoder {
	d := newDecoder(r)
	d.tolerant = tolerant(cfg)
	d.jp2Colors = cfg != nil && cfg.MatchOpenJPEG
	if cfg != nil && cfg.Report != nil {
		d.report = cfg.Report
		*d.report = Report{}
	}
	return d
}
