package jpeg2000

import (
	"encoding/binary"
	"fmt"
	"strings"

	"github.com/mrjoshuak/go-jpeg2000/internal/box"
)

// Files of the JP2 family that may hold more than one image.
//
// A JP2 file is one image: "when displaying the image, a conforming reader
// shall ignore all codestreams after the first codestream found in the file"
// (ISO/IEC 15444-1 I.5.4), and a JPH file is the same (ISO/IEC 15444-15 D.5).
// Other members of the family are not. A JPX file may compose its picture of
// several codestreams (ISO/IEC 15444-2 M.5), a JPM page is layers with masks,
// and a Motion JPEG 2000 file is a sequence. This package returned the first
// codestream of each and said nothing of the rest.
//
// What decides is the file type box. A file that lists "jp2 " or "jph " there
// says that a reader of that format reads it "in the manner intended by the
// creator of the file" (15444-1 I.5.2), and "all conforming readers shall
// properly interpret" it, so it is read as one, whatever else it lists. Any
// other file is read only if its boxes say that it is one image that this
// package reads.

// extendedFile judges the boxes of a file that does not say a JP2 or JPH
// reader can read it. A nil one judges nothing.
type extendedFile struct {
	kind        string   // what to call the file
	layers      int      // compositing layer header boxes so far
	imageHeader bool     // a codestream header box holds an image header box
	hidden      bool     // a fault with a name of its own ended the walk, and header boxes may be behind it
	last        *box.Box // the last box, from the codestream's on, that the file holds all of

	goPast func(error) error // the decoder's: what it does with a fault it can go past
}

// newExtendedFile returns the judge of a file with the given file type box:
// nil for one a JP2 or JPH reader reads, and an error for a format that is
// never a single image.
func newExtendedFile(ftyp *box.FileTypeBox, goPast func(error) error) (*extendedFile, error) {
	switch {
	case ftyp.Lists(box.BrandJP2), ftyp.Lists(box.BrandJPH):
		return nil, nil
	case ftyp.Lists(box.BrandJPM):
		return nil, unsupportedf("a JPM compound image file (ISO/IEC 15444-6)")
	case ftyp.Lists(box.BrandMJ2), ftyp.Lists(box.BrandMJS):
		return nil, unsupportedf("a Motion JPEG 2000 file (ISO/IEC 15444-3)")
	case ftyp.Lists(box.BrandJPX):
		return &extendedFile{kind: "a JPX file", goPast: goPast}, nil
	}
	return &extendedFile{kind: fmt.Sprintf("a file of brand %q", ftyp.Brand.String()), goPast: goPast}, nil
}

// wants reports whether check looks inside a box of the given type.
func (f *extendedFile) wants(t box.Type) bool {
	switch t {
	case box.TypeReaderReq, box.TypeJP2Header, box.TypeCodestreamH, box.TypeLayerHeader:
		return true
	}
	return false
}

// check refuses a file for a box, at the top level of it and other than its
// first codestream, that says the file holds more than one image or that its
// image is not what the codestream and the JP2 header box describe.
func (f *extendedFile) check(b *box.Box) error {
	if f == nil {
		return nil
	}
	switch b.Type {
	case box.TypeContCodestream, box.TypeMultiCodestreams:
		return unsupportedf("%s with more than one codestream", f.kind)
	case box.TypeFragmentTable:
		return unsupportedf("%s with a codestream in fragments (ftbl box)", f.kind)
	case box.TypeComposition:
		return unsupportedf("%s with a composition (comp box)", f.kind)
	case box.TypeLayerExtensions:
		return unsupportedf("%s with more than one compositing layer (jclx box)", f.kind)
	case box.TypeReaderReq:
		return f.checkRequirements(b.Contents)
	case box.TypeLayerHeader:
		if f.layers++; f.layers > 1 {
			return unsupportedf("%s with more than one compositing layer (jplh boxes)", f.kind)
		}
		return f.checkHeaderBoxes(b, box.TypeColorGroup, box.TypeOpacity, box.TypeRegistration, box.TypeChannelDef)
	case box.TypeCodestreamH:
		return f.checkHeaderBoxes(b, box.TypePalette, box.TypeComponentMap)
	case box.TypeJP2Header:
		return f.checkHeaderBoxes(b)
	}
	return nil
}

// checkHeaderBoxes refuses a header super-box for a box in it that this
// package does not apply: one of the given types, which override what the JP2
// header box says for one codestream or one layer (M.5.2.1), a reference to a
// box stored elsewhere, a compression other than JPEG 2000 (Table M.19), or a
// pixel format under which the samples are not the numbers the codestream
// holds (Table M.35bis). Integers are, and floating-point numbers are the bit
// patterns that DecodeFloat returns.
func (f *extendedFile) checkHeaderBoxes(super *box.Box, overrides ...box.Type) error {
	boxes, err := box.SubBoxes(super.Contents)
	if err := superBoxError(super, err); err != nil {
		return err
	}
	for _, b := range boxes {
		for _, t := range overrides {
			if b.Type == t {
				return unsupportedf("%s with a header of its own for one codestream or layer (%s box in a %s box)",
					f.kind, b.Type, super.Type)
			}
		}
		switch b.Type {
		case box.TypeCrossReference:
			return unsupportedf("%s with a header stored elsewhere (cref box in a %s box)", f.kind, super.Type)
		case box.TypeImageHeader:
			f.imageHeader = f.imageHeader || super.Type == box.TypeCodestreamH
			ihdr := &box.ImageHeaderBox{}
			if err := ihdr.Parse(b.Contents); err != nil {
				return superBoxError(super, err)
			}
			// The one in the JP2 header box is held to the table with the rest
			// of that box; see readHeaderBox.
			if err := ihdr.Check(); err != nil && super.Type == box.TypeCodestreamH {
				if err := f.goPast(superBoxError(super, err)); err != nil {
					return err
				}
			}
			if ihdr.CompressionType != 7 {
				return unsupportedf("%s of compression type %d (ihdr box; JPEG 2000 is 7)", f.kind, ihdr.CompressionType)
			}
		case box.TypePixelFormat:
			// N (2), then a channel (2) and its format (2) for each.
			for p := 4; p+2 <= len(b.Contents); p += 4 {
				if v := binary.BigEndian.Uint16(b.Contents[p:]); v != 0 && v>>12 != 4 {
					return unsupportedf("%s with fixed-point or shared-exponent samples (pxfm box, format 0x%04X)", f.kind, v)
				}
			}
		}
	}
	return nil
}

// checkRequirements refuses a file whose reader requirements box says that
// displaying it takes a feature this package does not implement.
func (f *extendedFile) checkRequirements(contents []byte) error {
	r, err := box.ParseReaderRequirements(contents)
	if err != nil {
		return fmt.Errorf("jpeg2000: %w", err)
	}
	missing := r.Missing(func(q box.Requirement) bool {
		_, lacking := lackingFeatures[q.Feature]
		return !q.Vendor && !lacking && q.Feature <= lastFeature
	})
	if len(missing) == 0 {
		return nil
	}
	var names []string
	for _, q := range missing {
		switch name, ok := lackingFeatures[q.Feature]; {
		case len(names) == 3:
			names = append(names, "and more")
		case q.Vendor:
			names = append(names, "a vendor's own")
		case ok:
			names = append(names, fmt.Sprintf("%d, %s", q.Feature, name))
		default:
			names = append(names, fmt.Sprintf("%d", q.Feature))
		}
		if len(names) > 3 {
			break
		}
	}
	return unsupportedf("%s that requires a feature not implemented (rreq box: %s)", f.kind, strings.Join(names, "; "))
}

// lastFeature is the last number Table M.14 defines.
const lastFeature = 86

// lackingFeatures are the features of ISO/IEC 15444-2 Table M.14 that this
// package does not implement. The others are metadata, or the codestream's
// own header says the same and is judged by itself (Part 2 and HT
// codestreams, 6, 72 and 86), or name a colorspace, which is judged where
// samples are converted, or are deprecated, whose contribution a reader
// ignores, or are read (opacity, 9 and 10, and floating-point samples, 81), or
// change no sample (0 and 62).
var lackingFeatures = map[uint16]string{
	2:  "multiple composition layers",
	7:  "a JPEG codestream",
	11: "chroma-key opacity",
	13: "a fragmented codestream",
	14: "a fragmented codestream",
	15: "a fragmented codestream",
	16: "a fragmented codestream",
	17: "compositing",
	21: "a layer of several codestreams",
	23: "layers in different colorspaces",
	25: "animation",
	26: "animation",
	28: "animation",
	30: "animation",
	32: "scaling within a layer",
	33: "scaling between layers",
	68: "JPSEC",
	69: "JP3D",
	75: "JPEG XR",
	76: "JPEG XR",
	77: "JPEG XR",
	78: "JPEG XR",
	79: "JPEG XR",
	80: "fixed-point samples",
	82: "shared-exponent samples",
	84: "block coder extensions",
}
