package jpeg2000

import (
	"errors"
	"fmt"
	"math"
)

// The values a packet header gives for a code-block (ISO/IEC 15444-1 B.10.5 to
// B.10.7) are read here and nowhere else, each with its range. A header is the
// file's to write, and none of these codes ends at the end of its range: a value
// past it was cut to the word it was kept in, at each place that used it, and
// what followed was read from the wrong bit.
//
//	zero bit-planes    0 to 37, or 74 here  B.10.5, Equation E-2; see maxZeroPlanes
//	coding passes      1 to 164             Table B.4; the code gives no other
//	Lblock             3 and up, no limit   B.10.7.1
//	length             0 to 2^32 - 1        Psot, Table A.5
//	  HT cleanup       to 65,534            ISO/IEC 15444-15 7.1.1
//	    the first      2 to 65,534          ISO/IEC 15444-15 B.3; see shortFirstCleanup
//	  HT refinement    to 2,046             ISO/IEC 15444-15 7.1.1

// maxLength is the most bytes a code-block can have in a packet: a packet is in
// one tile-part (B.11), whose length Psot gives in 32 bits. A tile-part with a
// Psot of 0 could be longer, and a contribution of 4 GiB from at most 4,096
// samples in one is refused with the rest. The lengths of the two HT segments
// are bounded by the coder itself.
//
// All of these are seen where a packet header is read. PLT places packets
// without their headers, and an index built from it does not see them.
const (
	maxLength             = math.MaxUint32
	maxHTCleanupLength    = 65534
	maxHTRefinementLength = 2046
	minHTFirstCleanup     = 2
)

// maxZeroPlanes is the most bit-planes of a code-block that can be all zero. The
// standard has M_b, which is at most 37 (Equation E-2: seven guard bits, an
// exponent of 31, less one), and the RGN shift with it where there is one
// (H.1), which is at most 255. The first was allowed twice over before a value
// was refused at all, and blocks between are read as they were, a Part 1 block
// as zeros and an HT one refused by checkHTPlacement.
const (
	maxBandPlanes = 37
	maxZeroPlanes = 2 * maxBandPlanes
)

// packetValueError is the error for a packet header with a value no codestream
// can hold. Nothing after it can be read. It is neither a packet that is cut
// short nor one this decoder does not implement.
type packetValueError struct{ what string }

func (e *packetValueError) Error() string {
	return "a packet header gives " + e.what
}

func packetValueErrorf(format string, args ...any) error {
	return &packetValueError{fmt.Sprintf(format, args...)}
}

// isPacketValue reports whether err is a packetValueError.
func isPacketValue(err error) bool {
	var e *packetValueError
	return errors.As(err, &e)
}

// readNumPasses decodes the coding-pass count, per Table B.4.
func readNumPasses(r *pktReader) int {
	if r.readBit() == 0 {
		return 1
	}
	if r.readBit() == 0 {
		return 2
	}
	if v := r.readBits(2); v < 3 {
		return int(v) + 3
	}
	if v := r.readBits(5); v < 31 {
		return int(v) + 6
	}
	return int(r.readBits(7)) + 37
}

// growLblock reads by how much a packet raises a code-block's Lblock, a one bit
// for each, and returns what it is then. Any number is valid (B.10.7.1). It is as
// many bits as the file has written for it at the most, which is why it is held
// in 64 bits.
func (r *pktReader) growLblock(lblock int64) int64 {
	for r.readBit() == 1 {
		lblock++
	}
	return lblock
}

// readLength reads the length of one codeword segment of so many coding passes:
// Lblock + floor(log2 passes) bits (Equation B-19), however many those are. most
// is the largest the segment can have. A larger one is refused as soon as it is
// known to be, and is never cut to fit.
func (r *pktReader) readLength(lblock int64, passes int, most uint64) (int64, error) {
	v := uint64(0)
	for n := lblock + int64(log2Floor(passes)); n > 0 && !r.overrun; n-- {
		v = v<<1 | uint64(r.readBit())
		if v > most {
			return 0, packetValueErrorf("a code-block a segment of more than %d bytes, and there can be none", most)
		}
	}
	return int64(v), nil
}

// readContribution reads the length of what a packet has of a code-block:
// passes coding passes after seen earlier ones. In a Part 1 block they are one
// codeword segment. In an HT block each segment has a length of its own, and
// the sum is returned: a cleanup pass, with the placeholder passes before it,
// three for each bit-plane it passes over, and then the one or two refinement
// passes that follow it (ISO/IEC 15444-15, HT sets and their segments). last
// says the packet is of the last layer the tile has, by its COD, and not of the
// last a decode keeps.
func (r *pktReader) readContribution(lblock int64, seen, passes int, last bool) (int64, error) {
	if !r.ht {
		return r.readLength(lblock, passes, maxLength)
	}
	sum := int64(0) // of at most 164 segments, each held to 16 bits
	for passes > 0 && !r.overrun {
		n, most := 1, uint64(maxHTRefinementLength)
		switch {
		case seen == 0:
			n, most = 3*((passes-1)/3)+1, maxHTCleanupLength
		case seen%3 == 1:
			n = min(2, passes)
		case seen%3 == 0:
			most = maxHTCleanupLength
		}
		length, err := r.readLength(lblock, n, most)
		if err != nil {
			return 0, err
		}
		if seen == 0 && passes == 1 && length < minHTFirstCleanup && !r.overrun {
			return length, shortFirstCleanup(length, last)
		}
		sum += length
		seen += n
		passes -= n
	}
	return sum, nil
}

// shortFirstCleanup is the error for a first contribution of one coding pass to
// an HT block that has 0 bytes or 1, where the first cleanup segment has 2 at the
// least (ISO/IEC 15444-15 B.3). The pass is that cleanup pass but in one case.
//
// It can be the first of three placeholder passes, which have no bytes, with the
// rest of them in a later packet (B.1 and its NOTE; B.3, NOTE 4). So a pass with
// no bytes is malformed in the tile's last layer, where no packet can bring the
// rest, and in an earlier one it is refused as what it may be, which this decoder
// does not read. A pass with a byte is no placeholder, in any layer.
//
// More passes than one are not judged here. Two or three with no bytes may be
// placeholders alone, and so may four before the last layer; and any number past
// one is refused by name whatever the lengths (headerRead.part). Where the packet
// ends has to bear that out, so those lengths are read to the end. Nor is a later
// cleanup segment, which may have 0 bytes (B.3).
func shortFirstCleanup(length int64, last bool) error {
	if length == 0 && !last {
		return unsupportedf("an HT code-block with placeholder passes (its first coding pass has no bytes, in a layer before the last)")
	}
	return packetValueErrorf("an HT code-block a first cleanup segment of %d bytes, and one has %d at the least "+
		"(ISO/IEC 15444-15 B.3)", length, minHTFirstCleanup)
}

// readZeroPlanes reads how many of a code-block's bit-planes are zero, in the tag
// tree decode asks: with a rising threshold until the value is known (B.10.5).
func (r *pktReader) readZeroPlanes(decode func(threshold int) (int, bool)) (int, error) {
	most := maxZeroPlanes
	for th := 1; ; th++ {
		v, known := decode(th)
		if known || r.overrun {
			return v, nil
		}
		if th <= most {
			continue
		}
		most = max(most, maxBandPlanes+int(r.roiShift))
		if th > most {
			return 0, packetValueErrorf("a code-block more than %d zero bit-planes, and no band has as many", most)
		}
	}
}
