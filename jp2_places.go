package jpeg2000

import (
	"errors"
	"fmt"

	"github.com/mrjoshuak/go-jpeg2000/internal/box"
)

// noImageHeader is the fault of a file whose JP2 header box has no image header
// box; see checkImageHeader.
const noImageHeader = "the JP2 header box (jp2h) holds no image header box (ihdr); T.800 I.5.3.1 requires one"

// What a file must have and may end before; see notCome.
const (
	noCodestreamBox = "no codestream box (jp2c) has come; T.800 Table I.2 requires one"
	noHeaderBoxes   = "no image header box (ihdr) has come, in a JP2 header box (jp2h) or in a codestream header box (jpch); T.801 M.11.6 requires one"
	noneInHeaderBox = "no image header box (ihdr) has come: the JP2 header box (jp2h) holds none, and no codestream header box (jpch) has one; T.801 M.11.6 requires one"
)

// checkPlace holds a box of type t at the top level of a file to the rules of
// where it may be and how many of it there are. before is the type of the box in
// front of it, 0 for none. It is asked for each box as it is come to, before
// anything is taken from it, so what d holds is of the boxes in front.
//
// The rules are those of T.800 Annex I, for every file of the JP2 family up to
// its first codestream. Behind that nothing is read, but in a file that d.ext
// judges, and there the rules hold to its end. Such a file may have its JP2
// header box behind the codestream or its image header box in another one (T.801
// M.11.5, M.11.6), so what it lacks is asked at its end; see readJP2.
//
// A rule that is broken is a fault of the file, which a tolerant decode goes
// past, by the boxes as they come, unless it is refused: nothing says which of
// two JP2 header boxes to believe, or what the color of a file without one is.
func (d *decoder) checkPlace(t, before box.Type) error {
	first := t == box.TypeContCodestream && d.ext == nil // the end of what is read
	behindSignature := before == box.TypeJP2Signature && t != before && d.ftyp == nil
	for _, rule := range []struct {
		broken  bool
		refused bool
		fault   string
	}{
		{t == box.TypeJP2Signature && before != 0, false,
			"the file holds more than one signature box (jP); T.800 I.5.1 allows one, the first box"},
		{behindSignature && t != box.TypeFileType, false,
			"the box behind the signature box is not the file type box (ftyp); T.800 I.5.2 requires it there"},
		{t == box.TypeFileType && d.ftyp != nil, false,
			"the file holds more than one file type box (ftyp); T.800 I.5.2 allows one"},
		{t == box.TypeJP2Header && d.jp2Header != nil, true,
			"the file holds more than one JP2 header box (jp2h); T.800 I.5.3 allows one"},
		{first && d.jp2Header == nil, true,
			"no JP2 header box (jp2h) comes before the codestream; T.800 I.5.3 requires one there"},
		{first && d.jp2Header != nil && d.jp2Header.ImageHeader == nil, false, noImageHeader},
	} {
		if !rule.broken {
			continue
		}
		err := errors.New("jpeg2000: " + rule.fault)
		if rule.refused {
			return err
		}
		if err := d.goPast(err); err != nil {
			return err
		}
	}
	return nil
}

// superBoxError is the error for err, met in the boxes inside super. A box of
// length 0 among them is none where super runs to the end of the file as well
// (T.800 I.4). Anywhere else it is refused whatever the tolerance, as a box is
// that is longer than what is left of its super-box: the boxes that were behind
// it are in it.
func superBoxError(super *box.Box, err error) error {
	if err == nil {
		return nil
	}
	if super.ToEnd && errors.Is(err, box.ErrToEnd) {
		return nil
	}
	return fmt.Errorf("jpeg2000: %s box: %w", super.Type, err)
}
