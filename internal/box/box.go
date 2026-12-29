// Package box implements JP2 file format box parsing and generation.
//
// JP2 files consist of a sequence of boxes, where each box has:
// - 4-byte length (or 1 for extended length)
// - 4-byte type code
// - Optional 8-byte extended length
// - Box contents
package box

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

// Box type codes
const (
	// Signature and file type
	TypeJP2Signature Type = 0x6A502020 // "jP  " - JP2 signature box
	TypeFileType     Type = 0x66747970 // "ftyp" - File type box

	// JP2 header
	TypeJP2Header    Type = 0x6A703268 // "jp2h" - JP2 header super-box
	TypeImageHeader  Type = 0x69686472 // "ihdr" - Image header box
	TypeBitsPerComp  Type = 0x62706363 // "bpcc" - Bits per component box
	TypeColorSpec    Type = 0x636F6C72 // "colr" - Color specification box
	TypePalette      Type = 0x70636C72 // "pclr" - Palette box
	TypeComponentMap Type = 0x636D6170 // "cmap" - Component mapping box
	TypeChannelDef   Type = 0x63646566 // "cdef" - Channel definition box
	TypeResolution   Type = 0x72657320 // "res " - Resolution super-box
	TypeCaptureRes   Type = 0x72657363 // "resc" - Capture resolution box
	TypeDisplayRes   Type = 0x72657364 // "resd" - Default display resolution box

	// Codestream
	TypeContCodestream Type = 0x6A703263 // "jp2c" - Contiguous codestream box
	TypeCodestreamH    Type = 0x6A706368 // "jpch" - Codestream header box
	TypeTilePartH      Type = 0x6A707468 // "jpth" - Tile-part header box

	// Metadata
	TypeXML      Type = 0x786D6C20 // "xml " - XML box
	TypeUUID     Type = 0x75756964 // "uuid" - UUID box
	TypeUUIDInfo Type = 0x75696E66 // "uinf" - UUID info super-box
	TypeUUIDList Type = 0x756C7374 // "ulst" - UUID list box
	TypeURL      Type = 0x75726C20 // "url " - URL box

	// IPR
	TypeIPR Type = 0x6A703269 // "jp2i" - IPR box
)

// Type represents a 4-byte box type code.
type Type uint32

// Box represents a JP2 box.
type Box struct {
	Type     Type
	Length   uint64 // Total box length including header
	Contents []byte // Box contents (excluding header)
	ToEnd    bool   // read from a box that states 0 for its length: it runs to the end of the file, and Length is what that came to
}

// Header returns the box header bytes.
func (b *Box) Header() []byte {
	if b.Length <= 0xFFFFFFFF {
		header := make([]byte, 8)
		binary.BigEndian.PutUint32(header[0:4], uint32(b.Length))
		binary.BigEndian.PutUint32(header[4:8], uint32(b.Type))
		return header
	}
	// Extended length
	header := make([]byte, 16)
	binary.BigEndian.PutUint32(header[0:4], 1)
	binary.BigEndian.PutUint32(header[4:8], uint32(b.Type))
	binary.BigEndian.PutUint64(header[8:16], b.Length)
	return header
}

// Bytes returns the complete box as bytes.
func (b *Box) Bytes() []byte {
	header := b.Header()
	result := make([]byte, len(header)+len(b.Contents))
	copy(result, header)
	copy(result[len(header):], b.Contents)
	return result
}

// Reader reads JP2 boxes from a stream.
type Reader struct {
	r io.Reader
}

// NewReader creates a new box reader.
func NewReader(r io.Reader) *Reader {
	return &Reader{r: r}
}

// ReadBox reads the next box from the stream.
//
// A box whose contents end before its length says is returned with what
// there is of them and an error that wraps io.ErrUnexpectedEOF.
func (r *Reader) ReadBox() (*Box, error) {
	boxType, length, headerLen, err := r.readHeader()
	if err != nil {
		return nil, err
	}
	return r.readContents(boxType, length, headerLen)
}

// ReadBoxOrOpen is ReadBox, but for a box of type open, which it returns without
// its contents and with a reader of them. Nothing of those has been read then.
func (r *Reader) ReadBoxOrOpen(open Type) (*Box, io.Reader, error) {
	boxType, length, headerLen, err := r.readHeader()
	if err != nil {
		return nil, nil, err
	}
	if boxType != open {
		b, err := r.readContents(boxType, length, headerLen)
		return b, nil, err
	}
	b := &Box{Type: boxType, Length: length}
	if length == 0 {
		return b, r.r, nil // to the end of the file
	}
	if length < headerLen {
		return nil, nil, shortLength(boxType, length, headerLen)
	}
	return b, io.LimitReader(r.r, clampInt64(length-headerLen)), nil
}

// ReadBoxIf returns the next box with its contents if want is true of its
// type, and otherwise steps over them, whatever they hold and however many
// there are, and returns the box without. A box whose header ends behind its
// type is returned too, with that alone and the error.
func (r *Reader) ReadBoxIf(want func(Type) bool) (*Box, error) {
	boxType, length, headerLen, err := r.readHeader()
	if err != nil && headerLen > 0 {
		return &Box{Type: boxType}, err
	}
	if err != nil {
		return nil, err
	}
	if want(boxType) {
		return r.readContents(boxType, length, headerLen)
	}
	b := &Box{Type: boxType, Length: length, ToEnd: length == 0}
	if length == 0 {
		_, err = io.Copy(io.Discard, r.r)
		return b, err
	}
	if length < headerLen {
		return nil, shortLength(boxType, length, headerLen)
	}
	_, err = io.CopyN(io.Discard, r.r, clampInt64(length-headerLen))
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return b, err
}

// readHeader reads a box's type and its length as declared, which is 0 for a
// box that runs to the end of the file, and says how long the header was. With
// an error, headerLen is 0 unless the type was read and the length was not.
func (r *Reader) readHeader() (boxType Type, length, headerLen uint64, err error) {
	header := make([]byte, 8)
	n, err := io.ReadFull(r.r, header)
	if err != nil {
		if err == io.EOF && n == 0 {
			return 0, 0, 0, io.EOF
		}
		return 0, 0, 0, fmt.Errorf("reading box header: %w", err)
	}

	length = uint64(binary.BigEndian.Uint32(header[0:4]))
	boxType = Type(binary.BigEndian.Uint32(header[4:8]))
	if length != 1 {
		return boxType, length, 8, nil
	}
	extLen := make([]byte, 8)
	if _, err := io.ReadFull(r.r, extLen); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF // LBox says that it is there
		}
		return boxType, 0, 16, fmt.Errorf("reading extended length: %w", err)
	}
	// Only the four-byte length says "to the end of the file" with a zero;
	// 1 is no length of a box, and is refused as one.
	return boxType, max(binary.BigEndian.Uint64(extLen), 1), 16, nil
}

// maxContents is the most bytes of contents a box may state and be read, but for
// the codestream's, which is read whatever it states.
const maxContents = 1 << 30

// UnsupportedError is a box that T.800 I.4 allows and this library does not
// hold: one with more contents than maxContents, or than an int counts.
type UnsupportedError struct {
	Feature string
}

func (e *UnsupportedError) Error() string { return e.Feature }

// checkHeld refuses a box for the length of the contents it states, before any
// of them is read. The codestream is the image, and its box is as long as the
// image makes it: a raw codestream is read whatever its length, and so is one in
// a box that states none (defect 203). A length that the file does not hold is
// found by reading, and costs what the file holds. What is left to refuse is a
// length past maxInt, the largest int of the target, where that is 32 bits:
// no slice holds it. Where it is 64 bits no file holds it either.
func checkHeld(boxType Type, contentLen, maxInt uint64) error {
	if boxType != TypeContCodestream && contentLen > maxContents {
		return &UnsupportedError{fmt.Sprintf("a %q box of %d bytes, past this library's limit of %d", boxType, contentLen, maxContents)}
	}
	if maxInt < math.MaxInt64 && contentLen > maxInt {
		return &UnsupportedError{fmt.Sprintf("a %q box of %d bytes, on a target where an int holds up to %d", boxType, contentLen, maxInt)}
	}
	return nil
}

// ErrLength is wrapped by the error for a box whose length is no box's. Where
// the next box starts is not known behind one.
var ErrLength = errors.New("invalid box length")

// shortLength is the error for a box that states a length shorter than the
// header that states it. T.800 Table I.1 has no such length.
func shortLength(boxType Type, length, headerLen uint64) error {
	return fmt.Errorf("%w: a %q box of %d bytes, and its header is %d", ErrLength, boxType, length, headerLen)
}

// clampInt64 is n, or the largest int64 where n is past it, which no file holds.
func clampInt64(n uint64) int64 { return int64(min(n, math.MaxInt64)) }

// readContents reads what follows a box's header.
func (r *Reader) readContents(boxType Type, length, headerLen uint64) (*Box, error) {
	if length == 0 {
		// Box extends to end of file — read all remaining data
		contents, err := io.ReadAll(r.r)
		if err != nil {
			return nil, fmt.Errorf("reading box to EOF: %w", err)
		}
		totalLen := uint64(8) + uint64(len(contents))
		return &Box{
			Type:     boxType,
			Length:   totalLen,
			Contents: contents,
			ToEnd:    true,
		}, nil
	}

	if length < headerLen {
		return nil, shortLength(boxType, length, headerLen)
	}

	contentLen := length - headerLen
	if err := checkHeld(boxType, contentLen, math.MaxInt); err != nil {
		return nil, err
	}

	// The declared length is four (or eight) bytes of attacker-controlled
	// input. Growing a slice as the bytes actually arrive means a box header
	// claiming a gigabyte costs only as much memory as the file really holds,
	// instead of committing the full amount up front. io.ReadAll does that, and
	// not a bytes.Buffer, which panics where an int is 32 bits when it has to
	// grow past about 2^30 bytes.
	contents, err := io.ReadAll(io.LimitReader(r.r, clampInt64(contentLen)))
	if err != nil {
		return nil, fmt.Errorf("reading box contents: %w", err)
	}
	if uint64(len(contents)) < contentLen {
		return &Box{Type: boxType, Length: length, Contents: contents},
			fmt.Errorf("reading box contents: box declares %d bytes but only %d are present: %w",
				contentLen, len(contents), io.ErrUnexpectedEOF)
	}

	return &Box{
		Type:     boxType,
		Length:   length,
		Contents: contents,
	}, nil
}

// Writer writes JP2 boxes to a stream.
type Writer struct {
	w io.Writer
}

// NewWriter creates a new box writer.
func NewWriter(w io.Writer) *Writer {
	return &Writer{w: w}
}

// WriteBox writes a box to the stream.
func (w *Writer) WriteBox(b *Box) error {
	_, err := w.w.Write(b.Bytes())
	return err
}

// WriteSignature writes the JP2 signature.
func (w *Writer) WriteSignature() error {
	// JP2 signature: 12 bytes
	sig := []byte{
		0x00, 0x00, 0x00, 0x0C, // Length = 12
		0x6A, 0x50, 0x20, 0x20, // Type = "jP  "
		0x0D, 0x0A, 0x87, 0x0A, // Signature content
	}
	_, err := w.w.Write(sig)
	return err
}

// JP2Header represents the JP2 header box contents.
//
// Palette, ComponentMap and ChannelDef hold the contents of every palette,
// component mapping and channel definition box the header has, unparsed and
// in the order found. They change what the samples mean, so only a decode
// that returns an image needs them, and it parses them with ParsePalette,
// ParseComponentMap and ParseChannelDef and refuses what it cannot apply. A
// header with a malformed one still gives its dimensions and colorspace, and
// its codestream is still read by a decode of the components as they are.
// I.5.3.4 to I.5.3.6 allow at most one of each.
type JP2Header struct {
	ImageHeader  *ImageHeaderBox
	BitsPerComp  *BitsPerCompBox
	ColorSpec    *ColorSpecBox
	Palette      [][]byte
	ComponentMap [][]byte
	ChannelDef   [][]byte
}

// ImageHeaderBox represents the image header box.
type ImageHeaderBox struct {
	Height            uint32
	Width             uint32
	NumComponents     uint16
	BitsPerComponent  uint8 // 7-bit value or 0xFF for BPC box
	CompressionType   uint8 // Always 7 for JP2
	UnknownColorspace uint8
	IPR               uint8
	size              int // of the contents it was parsed from
}

// imageHeaderSize is the size of the contents of an image header box: "The
// length of the Image Header box shall be 22 bytes, including the box length and
// type fields" (T.800 I.5.3.1).
const imageHeaderSize = 14

// Check returns what the box that b was parsed from has that T.800 I.5.3.1 and
// Table I.5 do not: another length, a side of 0, or a number of components that
// is not 1 to 16,384. The rest of the table is not looked at, nor whether the
// codestream says the same.
func (b *ImageHeaderBox) Check() error {
	switch {
	case b.size != imageHeaderSize:
		return fmt.Errorf("the image header box (ihdr) has %d bytes of contents; T.800 I.5.3.1 requires %d", b.size, imageHeaderSize)
	case b.Height == 0 || b.Width == 0:
		return fmt.Errorf("the image header box (ihdr) has a HEIGHT of %d and a WIDTH of %d; T.800 Table I.5 requires 1 or more", b.Height, b.Width)
	case b.NumComponents == 0 || b.NumComponents > 16384:
		return fmt.Errorf("the image header box (ihdr) has %d components (NC); T.800 Table I.5 requires 1 to 16384", b.NumComponents)
	}
	return nil
}

// Parse parses the image header box contents. It refuses only those that do not
// have every field; see Check.
func (b *ImageHeaderBox) Parse(data []byte) error {
	b.size = len(data)
	if b.size < imageHeaderSize {
		return b.Check()
	}
	b.Height = binary.BigEndian.Uint32(data[0:4])
	b.Width = binary.BigEndian.Uint32(data[4:8])
	b.NumComponents = binary.BigEndian.Uint16(data[8:10])
	b.BitsPerComponent = data[10]
	b.CompressionType = data[11]
	b.UnknownColorspace = data[12]
	b.IPR = data[13]
	return nil
}

// Bytes returns the box contents.
func (b *ImageHeaderBox) Bytes() []byte {
	data := make([]byte, 14)
	binary.BigEndian.PutUint32(data[0:4], b.Height)
	binary.BigEndian.PutUint32(data[4:8], b.Width)
	binary.BigEndian.PutUint16(data[8:10], b.NumComponents)
	data[10] = b.BitsPerComponent
	data[11] = b.CompressionType
	data[12] = b.UnknownColorspace
	data[13] = b.IPR
	return data
}

// BitsPerCompBox represents per-component bit depth.
type BitsPerCompBox struct {
	BitsPerComponent []uint8
}

// Parse parses the bits per component box.
func (b *BitsPerCompBox) Parse(data []byte) error {
	b.BitsPerComponent = make([]uint8, len(data))
	copy(b.BitsPerComponent, data)
	return nil
}

// ColorSpecBox represents color specification.
type ColorSpecBox struct {
	Method               uint8
	Precedence           uint8
	Approximation        uint8
	EnumeratedColorspace uint32
	ICCProfile           []byte
	CodePoints           *CodePoints
}

// CodePoints is what a parameterized colorspace gives, METH 5 (ISO/IEC
// 15444-15 Table D.3, ISO/IEC 15444-2 Table M.28bis): numbers of ITU-T H.273.
type CodePoints struct {
	Primaries, Transfer, Matrix uint16
	FullRange                   bool
}

// Enumerated colorspace values: 16, 17 and 18 of ISO/IEC 15444-1 Table I.10,
// and the rest of ISO/IEC 15444-2 Table M.25, whose sources are cited below.
const (
	CSBilevel1  = 0  // Bi-level (black and white)
	CSYCbCr1    = 1  // YCbCr(1) - based on ITU-R BT.709-4, video ranges
	CSYCbCr2    = 3  // YCbCr(2) - ITU-R BT.601-5's matrix, full range
	CSYCbCr3    = 4  // YCbCr(3) - ITU-R BT.601-5's matrix, video ranges
	CSPhotoYCC  = 9  // PhotoYCC (Kodak Photo CD)
	CSCMY       = 11 // CMY (Cyan, Magenta, Yellow)
	CSCMYK      = 12 // CMYK (Cyan, Magenta, Yellow, Key/Black)
	CSYCCK      = 13 // YCCK (YCbCr(2)'s transform of inverted CMY, with K)
	CSCIELab    = 14 // CIELab (the EP field names the illuminant)
	CSBilevel2  = 15 // Bi-level(2) - alternative bi-level encoding
	CSSRGB      = 16 // sRGB (IEC 61966-2-1)
	CSGray      = 17 // Grayscale
	CSsYCC      = 18 // sYCC (IEC 61966-2-1 Amendment 1, Annex F)
	CSCIEJab    = 19 // CIEJab (CIE Colour Appearance Model 97s, CIE 131)
	CSeSRGB     = 20 // e-sRGB (extended sRGB, PIMA 7667:2001)
	CSROMMRGB   = 21 // ROMM-RGB (Reference Output Medium Metric, ISO 22028-2)
	CSYPbPr1125 = 22 // YPbPr for 1125/60 systems (ITU-R BT.709-3)
	CSYPbPr1250 = 23 // YPbPr for 1250/50 systems (ITU-R BT.709-3)
	CSeSYCC     = 24 // e-sYCC (PIMA 7667:2001 Annex B)
	CSscRGB     = 25 // scRGB (IEC 61966-2-2)
	CSscRGBGray = 26 // scRGB gray scale (IEC 61966-2-2)
)

// Parse parses the color specification box.
func (b *ColorSpecBox) Parse(data []byte) error {
	if len(data) < 3 {
		return errors.New("color specification box too short")
	}
	b.Method = data[0]
	b.Precedence = data[1]
	b.Approximation = data[2]

	switch b.Method {
	case 1: // Enumerated colorspace
		if len(data) < 7 {
			return errors.New("color specification box too short for enumerated CS")
		}
		b.EnumeratedColorspace = binary.BigEndian.Uint32(data[3:7])
	case 2: // Restricted ICC profile
		b.ICCProfile = data[3:]
	}
	// Any other method is not one a JP2 reader reads (T.800 Table I.9), and
	// its fields are left unread; see parseExtended.
	return nil
}

// parseExtended parses the fields of a method that a JP2 reader does not read
// and that ISO/IEC 15444-15 Table D.1 and ISO/IEC 15444-2 Table M.22 define:
// 3, any ICC profile, and 5, a parameterized colorspace.
func (b *ColorSpecBox) parseExtended(data []byte) error {
	if b.Method == MethodAnyICC {
		b.ICCProfile = data[3:]
		return nil
	}
	if len(data) < 10 {
		return fmt.Errorf("color specification box of %d bytes, too short for a parameterized colorspace (METH 5), which takes 10", len(data))
	}
	b.CodePoints = &CodePoints{
		Primaries: binary.BigEndian.Uint16(data[3:5]),
		Transfer:  binary.BigEndian.Uint16(data[5:7]),
		Matrix:    binary.BigEndian.Uint16(data[7:9]),
		FullRange: data[9]&0x80 != 0,
	}
	return nil
}

// Bytes returns the box contents.
func (b *ColorSpecBox) Bytes() []byte {
	if b.Method == 1 {
		data := make([]byte, 7)
		data[0] = b.Method
		data[1] = b.Precedence
		data[2] = b.Approximation
		binary.BigEndian.PutUint32(data[3:7], b.EnumeratedColorspace)
		return data
	}
	data := make([]byte, 3+len(b.ICCProfile))
	data[0] = b.Method
	data[1] = b.Precedence
	data[2] = b.Approximation
	copy(data[3:], b.ICCProfile)
	return data
}

// FileTypeBox represents the ftyp box.
type FileTypeBox struct {
	Brand         Type
	MinorVersion  uint32
	Compatibility []Type
}

// Parse parses the file type box.
func (b *FileTypeBox) Parse(data []byte) error {
	if len(data) < 8 {
		return errors.New("file type box too short")
	}
	b.Brand = Type(binary.BigEndian.Uint32(data[0:4]))
	b.MinorVersion = binary.BigEndian.Uint32(data[4:8])

	// Read compatibility list
	numCompat := (len(data) - 8) / 4
	b.Compatibility = make([]Type, numCompat)
	for i := 0; i < numCompat; i++ {
		b.Compatibility[i] = Type(binary.BigEndian.Uint32(data[8+i*4:]))
	}
	return nil
}

// Bytes returns the box contents.
func (b *FileTypeBox) Bytes() []byte {
	data := make([]byte, 8+4*len(b.Compatibility))
	binary.BigEndian.PutUint32(data[0:4], uint32(b.Brand))
	binary.BigEndian.PutUint32(data[4:8], b.MinorVersion)
	for i, c := range b.Compatibility {
		binary.BigEndian.PutUint32(data[8+i*4:], uint32(c))
	}
	return data
}

// ParseJP2Header parses a JP2 header super-box. extended is the methods of a
// color specification box, beyond a JP2 file's 1 and 2, that the file's
// format defines: FileTypeBox.ColorMethods. A header comes with the error that
// wraps ErrToEnd, as the boxes of SubBoxes do.
func ParseJP2Header(data []byte, extended ...uint8) (*JP2Header, error) {
	h := &JP2Header{}
	boxes, toEnd := SubBoxes(data)
	if toEnd != nil && !errors.Is(toEnd, ErrToEnd) {
		return nil, toEnd
	}

	for _, box := range boxes {
		switch box.Type {
		case TypeImageHeader:
			ihdr := &ImageHeaderBox{}
			if err := ihdr.Parse(box.Contents); err != nil {
				return nil, err
			}
			// T.800 I.5.3.1: instances of the box in other places "shall be
			// ignored".
			if h.ImageHeader == nil {
				h.ImageHeader = ihdr
			}
		case TypeBitsPerComp:
			h.BitsPerComp = &BitsPerCompBox{}
			if err := h.BitsPerComp.Parse(box.Contents); err != nil {
				return nil, err
			}
		case TypeColorSpec:
			// T.800 I.5.3.3: "A conforming JP2 reader shall ignore all
			// Colour Specification boxes after the first." Table I.9: for a
			// METH other than 1 or 2, "a conforming JP2 reader shall ignore
			// the entire Colour Specification box", so such a box is not the
			// first either, as OpenJPEG reads it (opj_jp2_read_colr). That is
			// the rule for a JP2 file. A JPH and a JPX file have more methods
			// (extended), and the first box of a method the format has is used.
			if h.ColorSpec != nil {
				continue
			}
			cs := &ColorSpecBox{}
			if err := cs.Parse(box.Contents); err != nil {
				return nil, err
			}
			if cs.Method != 1 && cs.Method != 2 {
				if bytes.IndexByte(extended, cs.Method) < 0 {
					continue
				}
				if err := cs.parseExtended(box.Contents); err != nil {
					return nil, err
				}
			}
			h.ColorSpec = cs
		case TypePalette:
			h.Palette = append(h.Palette, box.Contents)
		case TypeComponentMap:
			h.ComponentMap = append(h.ComponentMap, box.Contents)
		case TypeChannelDef:
			h.ChannelDef = append(h.ChannelDef, box.Contents)
		}
		// Every other box in the header is read past, the resolution box
		// among them.
	}

	return h, toEnd
}

// byteReader wraps a byte slice as an io.Reader.
type byteReader struct {
	data []byte
	pos  int
}

func (r *byteReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.pos:])
	r.pos += n
	return n, nil
}

// CreateJP2Header creates a JP2 header box: the image header, the color
// specification, and then each box of extra, in order.
func CreateJP2Header(width, height uint32, numComponents uint16, bitsPerComponent uint8, colorspace uint32, extra ...*Box) *Box {
	// Create image header
	ihdr := &ImageHeaderBox{
		Width:             width,
		Height:            height,
		NumComponents:     numComponents,
		BitsPerComponent:  bitsPerComponent,
		CompressionType:   7, // JP2
		UnknownColorspace: 0,
		IPR:               0,
	}
	ihdrBox := &Box{
		Type:     TypeImageHeader,
		Contents: ihdr.Bytes(),
	}
	ihdrBox.Length = uint64(8 + len(ihdrBox.Contents))

	// Create color specification
	colr := &ColorSpecBox{
		Method:               1, // Enumerated
		Precedence:           0,
		Approximation:        0,
		EnumeratedColorspace: colorspace,
	}
	colrBox := &Box{
		Type:     TypeColorSpec,
		Contents: colr.Bytes(),
	}
	colrBox.Length = uint64(8 + len(colrBox.Contents))

	// Combine into JP2 header super-box
	contents := append(ihdrBox.Bytes(), colrBox.Bytes()...)
	for _, b := range extra {
		contents = append(contents, b.Bytes()...)
	}
	return &Box{
		Type:     TypeJP2Header,
		Length:   uint64(8 + len(contents)),
		Contents: contents,
	}
}

// CreateFileTypeBox creates a file type box for JP2.
func CreateFileTypeBox() *Box {
	ftyp := &FileTypeBox{
		Brand:        0x6A703220, // "jp2 "
		MinorVersion: 0,
		Compatibility: []Type{
			0x6A703220, // "jp2 "
		},
	}
	return &Box{
		Type:     TypeFileType,
		Length:   uint64(8 + len(ftyp.Bytes())),
		Contents: ftyp.Bytes(),
	}
}

// CreateCodestreamBox creates a contiguous codestream box.
func CreateCodestreamBox(codestream []byte) *Box {
	return &Box{
		Type:     TypeContCodestream,
		Length:   uint64(8 + len(codestream)),
		Contents: codestream,
	}
}
