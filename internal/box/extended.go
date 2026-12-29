package box

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Brands: the values of BR and CLi in a file type box.
const (
	BrandJP2 Type = 0x6A703220 // "jp2 " (ISO/IEC 15444-1 Table I.3)
	BrandJPH Type = 0x6A706820 // "jph " (ISO/IEC 15444-15 D.3)
	BrandJPX Type = 0x6A707820 // "jpx " (ISO/IEC 15444-2 M.2.1)
	BrandJPM Type = 0x6A706D20 // "jpm " (ISO/IEC 15444-6)
	BrandMJ2 Type = 0x6D6A7032 // "mjp2" (ISO/IEC 15444-3)
	BrandMJS Type = 0x6D6A3273 // "mj2s", its simple profile
)

// Box types of a JPX file (ISO/IEC 15444-2 Table M.13) that change what the
// file shows. The rest of that table is boxes named elsewhere in this
// package, parts of the boxes here, and boxes that do not change what Decode
// returns.
const (
	TypeReaderReq        Type = 0x72726571 // "rreq" - Reader requirements box
	TypeLayerHeader      Type = 0x6A706C68 // "jplh" - Compositing layer header super-box
	TypeColorGroup       Type = 0x63677270 // "cgrp" - Color group super-box
	TypeOpacity          Type = 0x6F706374 // "opct" - Opacity box
	TypeRegistration     Type = 0x63726567 // "creg" - Codestream registration box
	TypePixelFormat      Type = 0x7078666D // "pxfm" - Pixel format box
	TypeCrossReference   Type = 0x63726566 // "cref" - Cross-reference box
	TypeFragmentTable    Type = 0x6674626C // "ftbl" - Fragment table super-box
	TypeComposition      Type = 0x636F6D70 // "comp" - Composition super-box
	TypeLayerExtensions  Type = 0x6A636C78 // "jclx" - Compositing layer extensions super-box
	TypeMultiCodestreams Type = 0x6A326378 // "j2cx" - Multiple codestream super-box
)

// String returns the four characters of the code.
func (t Type) String() string {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(t))
	return string(b[:])
}

// Methods of a color specification box that a JP2 file does not have (ISO/IEC
// 15444-15 Table D.1, ISO/IEC 15444-2 Table M.22). The vendor's, 4, is in the
// second and is not read.
const (
	MethodAnyICC        = 3
	MethodParameterized = 5
)

// Format returns the format whose rules the file is read by: BrandJPH,
// BrandJPX, or BrandJP2 for any other. It is the file's own brand, which
// "specifies the Recommendation | International Standard which completely
// defines this file" (ISO/IEC 15444-1 I.5.2). A file of a brand that is none
// of the three is read as one its compatibility list names.
func (b *FileTypeBox) Format() Type {
	switch {
	case b == nil:
		return BrandJP2
	case b.Brand == BrandJP2, b.Brand == BrandJPH, b.Brand == BrandJPX:
		return b.Brand
	case b.Lists(BrandJP2):
		return BrandJP2
	case b.Lists(BrandJPH):
		return BrandJPH
	case b.Lists(BrandJPX):
		return BrandJPX
	}
	return BrandJP2
}

// ColorMethods returns the methods of a color specification box, beyond 1 and
// 2, that this package reads in a file of this type.
func (b *FileTypeBox) ColorMethods() []uint8 {
	if b.Format() == BrandJP2 {
		return nil
	}
	return []uint8{MethodAnyICC, MethodParameterized}
}

// HasApplicationColor reports whether a channel of a file of this type may be
// of type 3, a color the application defines: in a JPH file (ISO/IEC 15444-15
// D.6.3 Table D.4). ISO/IEC 15444-1 Table I.16 reserves the type, and ISO/IEC
// 15444-2 M.11.7.5, which takes that table for a JPX file, adds no type to it.
func (b *FileTypeBox) HasApplicationColor() bool {
	return b.Format() == BrandJPH
}

// SingleOpacity reports whether a file of this type may have one opacity
// channel and no more, which has to apply to the whole image: a JPH file
// (ISO/IEC 15444-15 D.6.1), "in contrast to the JP2 file format, which supports
// multiple alpha channels".
func (b *FileTypeBox) SingleOpacity() bool {
	return b.Format() == BrandJPH
}

// SharesColors reports whether several channels of a file of this type may be
// of one color, as those of a Bayer pattern are: in a JPH file (ISO/IEC
// 15444-15 D.6.2), and in a JPX file that a JP2 reader is not said to read
// (ISO/IEC 15444-2 M.11.7.5). In a JP2 file there "shall not be more than one
// channel" of a color (ISO/IEC 15444-1 I.5.3.6).
func (b *FileTypeBox) SharesColors() bool {
	format := b.Format()
	return format == BrandJPH || format == BrandJPX && !b.Lists(BrandJP2)
}

// Lists reports whether the file type box says that a reader of the given
// brand can read the file: by its own brand, or in its compatibility list,
// where it "indicates that a JP2 reader can interpret the file in the manner
// intended by the creator of the file" (ISO/IEC 15444-1 I.5.2).
func (b *FileTypeBox) Lists(brand Type) bool {
	if b.Brand == brand {
		return true
	}
	for _, c := range b.Compatibility {
		if c == brand {
			return true
		}
	}
	return false
}

// ErrToEnd is wrapped by the error for a box of length 0 inside a super-box. Its
// contents are all that is behind it, which is right only where the super-box
// runs to the end of the file too (T.800 I.4): Box.ToEnd.
var ErrToEnd = errors.New("box of length 0")

// SubBoxes returns the boxes inside a super-box with the given contents. Where
// the last of them states 0 for its length they come with an error that wraps
// ErrToEnd, since the contents do not say whether the super-box does.
func SubBoxes(contents []byte) ([]*Box, error) {
	r := NewReader(&byteReader{data: contents})
	var boxes []*Box
	for {
		b, err := r.ReadBox()
		if err == io.EOF {
			return boxes, nil
		}
		if err != nil {
			return nil, err
		}
		boxes = append(boxes, b)
		if b.ToEnd {
			return boxes, fmt.Errorf("%w: a %q box, inside one that does not run to the end of the file; T.800 I.4 requires that one's length to be 0 too", ErrToEnd, b.Type)
		}
	}
}

// Requirement is one feature a reader requirements box lists: a number of
// ISO/IEC 15444-2 Table M.14, or Vendor for one named by a UUID.
type Requirement struct {
	Feature uint16
	Vendor  bool
	mask    uint64
}

// ReaderRequirements is a reader requirements box (ISO/IEC 15444-2 M.11.1).
type ReaderRequirements struct {
	display  uint64 // DCM: what has to be supported to display the file
	Features []Requirement
}

var errReaderReq = errors.New("reader requirements box is malformed")

// ParseReaderRequirements parses the contents of a reader requirements box:
// ML, FUAM and DCM of ML bytes each, then a count and that many features of
// Table M.14 with a mask each, then the same for vendors' features.
func ParseReaderRequirements(data []byte) (*ReaderRequirements, error) {
	if len(data) < 1 || data[0] < 1 || data[0] > 8 {
		return nil, errReaderReq
	}
	ml := int(data[0])
	data = data[1:]
	take := func(n int) ([]byte, bool) {
		if n > len(data) {
			return nil, false
		}
		b := data[:n]
		data = data[n:]
		return b, true
	}
	mask := func(b []byte) (m uint64) {
		for _, v := range b {
			m = m<<8 | uint64(v)
		}
		return m
	}
	masks, ok := take(2 * ml)
	if !ok {
		return nil, errReaderReq
	}
	r := &ReaderRequirements{display: mask(masks[ml:])}
	for _, id := range []int{2, 16} {
		count, ok := take(2)
		if !ok {
			return nil, errReaderReq
		}
		for i := int(binary.BigEndian.Uint16(count)); i > 0; i-- {
			b, ok := take(id + ml)
			if !ok {
				return nil, errReaderReq
			}
			q := Requirement{Vendor: id == 16, mask: mask(b[id:])}
			if !q.Vendor {
				q.Feature = binary.BigEndian.Uint16(b)
			}
			r.Features = append(r.Features, q)
		}
	}
	return r, nil
}

// Missing returns the features a reader lacks to display the file, given
// which features it supports, or nil if it lacks none (M.6.3: the masks of
// what the reader supports have to cover DCM). A box whose expression no
// listed feature satisfies returns nil too: it names nothing.
func (r *ReaderRequirements) Missing(supported func(Requirement) bool) []Requirement {
	covered := uint64(0)
	for _, q := range r.Features {
		if supported(q) {
			covered |= q.mask
		}
	}
	var missing []Requirement
	for _, q := range r.Features {
		if q.mask&r.display&^covered != 0 {
			missing = append(missing, q)
		}
	}
	return missing
}
