package jpeg2000

import (
	"encoding/binary"
	"fmt"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// Packet length markers: PLT in the tile-part header (A.7.2) and TLM in the
// main header (A.7.1).
//
// Both exist for the same reason. A packet's position in a codestream depends
// on the length of every packet before it, and a packet's length is only known
// by parsing its header. So locating packet N means reading packets 0..N-1 —
// a chain of small dependent reads, which is the wrong shape for storage that
// charges per round trip. PLT lists the lengths outright, so a reader that has
// the tile-part header can compute every packet's offset by summation, and TLM
// does the same for tile-parts in the main header. Together they turn index
// construction into one ranged read near the front of the file instead of a
// walk over all of it.

// pltIplt encodes one packet length in the variable-length form Iplt uses:
// seven bits per byte, most significant group first, with the high bit set on
// every byte but the last.
func pltIplt(n int, dst []byte) []byte {
	if n < 0 {
		n = 0
	}
	// Emit the groups most significant first, which means finding the top
	// non-zero group before writing anything.
	shift := 0
	for n>>uint(shift+7) != 0 {
		shift += 7
	}
	for ; shift > 0; shift -= 7 {
		dst = append(dst, byte((n>>uint(shift))&0x7F)|0x80)
	}
	return append(dst, byte(n&0x7F))
}

// ipltLen returns how many bytes pltIplt will write for n.
func ipltLen(n int) int {
	if n < 0 {
		n = 0
	}
	c := 1
	for n >>= 7; n != 0; n >>= 7 {
		c++
	}
	return c
}

// maxPLTSegments is how many PLT segments one tile-part header can hold:
// Zplt, the index of a segment among those of its header, is one byte
// (A.7.3).
const maxPLTSegments = 256

// generatePLT returns the PLT marker segments describing lengths, in order.
//
// A marker segment carries a 16-bit length, so a tile-part with many packets
// needs several PLT segments, numbered by Zplt. A packet's encoded length is
// never split across two of them, which the standard requires: "Every marker
// segment in this series shall end with a completed packet header length"
// (A.7.3).
//
// Zplt counts the segments of one tile-part header, so 256 of them are all a
// header can hold: 16,776,192 packets where every length is under 128 bytes,
// and 3,355,136 where every one takes five bytes to write. More than that
// cannot be listed, and is an error. It used to be a list that stopped at the
// 256th segment with no word about the packets left off, in a file whose
// reader would then take the first unlisted packet for the end of the
// tile-part. OpenJPEG refuses the same way ("More than 255 PLT markers would
// be needed for current tile-part"). A tile that large would have to be
// written as several tile-parts, each with its own series, which this
// encoder does not do for the purpose.
func generatePLT(lengths []int) ([]byte, error) {
	if len(lengths) == 0 {
		return nil, nil
	}
	const maxSeg = 65535 // Lplt is 16 bits, counting itself

	var out []byte
	zplt := 0
	i := 0
	for i < len(lengths) {
		if zplt == maxPLTSegments {
			return nil, fmt.Errorf("jpeg2000: a tile-part of %d packets needs more than %d PLT segments, and a tile-part header holds at most %d",
				len(lengths), maxPLTSegments, maxPLTSegments)
		}
		// Lplt + Zplt = 3 bytes of overhead before any Iplt.
		body := make([]byte, 0, 256)
		for i < len(lengths) {
			n := ipltLen(lengths[i])
			if 3+len(body)+n > maxSeg {
				break
			}
			body = pltIplt(lengths[i], body)
			i++
		}
		if len(body) == 0 {
			// A single length longer than a whole segment cannot happen:
			// Iplt for the largest int is ten bytes. Returning here and not
			// looping forever is what keeps that true by construction, and
			// it returns an error, not a list that stops short.
			return nil, fmt.Errorf("jpeg2000: a packet length of %d does not fit a PLT segment", lengths[i])
		}
		seg := make([]byte, 0, 5+len(body))
		seg = binary.BigEndian.AppendUint16(seg, uint16(codestream.PLT))
		seg = binary.BigEndian.AppendUint16(seg, uint16(3+len(body)))
		seg = append(seg, byte(zplt))
		seg = append(seg, body...)
		out = append(out, seg...)
		zplt++
	}
	return out, nil
}

// parsePLT reads the packet lengths from one PLT marker segment body, which is
// everything after Lplt: a Zplt byte followed by the Iplt list.
//
// Zplt is any number, "relative to all other PLT marker segments present in the
// current header" (A.7.3): nothing says that they begin at 0 or leave none out.
// A segment that lists no length has an Lplt of 3, where Table A.37 gives 4 to
// 65,535. It is read as it stands: OpenJPEG 2.5.4 writes 3 for a tile-part with no
// packet (TestAPLTThatListsNothingIsRead).
func parsePLT(body []byte) (zplt int, lengths []int64, err error) {
	zplt, err = eachPLTLength(body, func(n int64) { lengths = append(lengths, n) })
	if err != nil {
		return 0, nil, err
	}
	return zplt, lengths, nil
}

// checkPLT is parsePLT without the lengths, which are eight times the size of the
// segment.
func checkPLT(body []byte) (zplt int, lengths []int64, err error) {
	zplt, err = eachPLTLength(body, func(int64) {})
	return zplt, nil, err
}

// eachPLTLength calls visit with each length of a PLT marker segment body, which
// is at most 2^31-1. The six bytes of an SOP segment may be added to one
// (withSOPs), and an int of 32 bits does not hold that sum.
func eachPLTLength(body []byte, visit func(n int64)) (zplt int, err error) {
	if len(body) < 1 {
		return 0, fmt.Errorf("PLT segment has no Zplt (ISO/IEC 15444-1 Table A.37)")
	}
	zplt = int(body[0])
	n := int64(0)
	started := false
	for _, b := range body[1:] {
		// Guard the accumulator: a segment of 0x80 bytes would otherwise
		// shift a length past any bound the caller could check.
		if n > (1<<31-1)>>7 {
			// Table A.36 sets no limit, so this is one of ours.
			return 0, unsupportedf("a packet of more than %d bytes (PLT, ISO/IEC 15444-1 A.7.3)", 1<<31-1)
		}
		n = n<<7 | int64(b&0x7F)
		started = true
		if b&0x80 == 0 {
			visit(n)
			n, started = 0, false
		}
	}
	if started {
		return 0, fmt.Errorf("PLT segment ends inside a packet length (ISO/IEC 15444-1 A.7.3)")
	}
	return zplt, nil
}

// maxTLMSegments is how many TLM segments a main header can hold: Ztlm, the
// segment's index, is one byte (A.7.1).
const maxTLMSegments = 256

// generateTLM returns the TLM marker segments listing every tile-part's index
// and length, in the order the tile-parts appear.
//
// Stlm is 0x50 when every tile index fits one byte: a one-byte tile index
// (ST=1, bits 4-5) and a four-byte length (SP=1, bit 6). ST=0 would be shorter
// but only works when the tile-parts appear in tile order with exactly one
// each, and a reader cannot tell which convention was meant from the marker
// alone.
//
// The bit positions matter and are easy to get wrong: 0x60 also looks like
// "ST and SP set", but it puts 2 in the ST field, promising a two-byte tile
// index that is not there. OpenJPEG reports that as "TLM marker not of
// expected size" and ignores the marker, which is a warning on stderr rather
// than a decode failure — so nothing about the image looks wrong.
//
// 0x60 is the right value in exactly one case, and then the index really is
// two bytes: an image of more than 256 tiles. Through v1.5.12 the index was
// always one byte, so tile 256 was listed as tile 0, 257 as 1, and so on;
// OpenJPEG reported "tile 256 has no registered tile-part in TLM marker
// segments" and fell back to walking the codestream, and a reader that trusts
// TLM would have been sent to the wrong tile.
//
// One segment holds at most 65535 bytes, which is 13106 one-byte-index entries
// or 10921 two-byte-index ones. More tile-parts than that used to mean no TLM
// at all, silently. They now continue into further segments, numbered by Ztlm.
// Past 256 segments the list cannot be written, and that is an error rather
// than a codestream missing the marker it was asked for.
func generateTLM(tileIdx []int, lengths []uint32) ([]byte, error) {
	if len(tileIdx) != len(lengths) {
		return nil, fmt.Errorf("jpeg2000: TLM has %d tile indices for %d lengths", len(tileIdx), len(lengths))
	}
	if len(tileIdx) == 0 {
		return nil, nil
	}
	idxBytes := 1
	for _, t := range tileIdx {
		if t < 0 || t > 0xFFFF {
			return nil, fmt.Errorf("jpeg2000: tile index %d does not fit a TLM entry", t)
		}
		if t > 0xFF {
			idxBytes = 2
		}
	}
	// ST in bits 4-5 is the index width in bytes; SP in bit 6 selects the
	// four-byte length.
	stlm := byte(idxBytes<<4) | 0x40
	perEntry := idxBytes + 4
	// Ltlm counts itself, Ztlm and Stlm: 4 bytes before the entries.
	perSegment := (65535 - 4) / perEntry
	numSegments := (len(tileIdx) + perSegment - 1) / perSegment
	if numSegments > maxTLMSegments {
		return nil, fmt.Errorf("jpeg2000: %d tile-parts need %d TLM segments, and a main header holds at most %d",
			len(tileIdx), numSegments, maxTLMSegments)
	}
	out := make([]byte, 0, 6*numSegments+perEntry*len(tileIdx))
	for z := 0; z < numSegments; z++ {
		first := z * perSegment
		last := first + perSegment
		if last > len(tileIdx) {
			last = len(tileIdx)
		}
		out = binary.BigEndian.AppendUint16(out, uint16(codestream.TLM))
		out = binary.BigEndian.AppendUint16(out, uint16(4+perEntry*(last-first)))
		out = append(out, byte(z), stlm) // Ztlm, Stlm
		for i := first; i < last; i++ {
			if idxBytes == 2 {
				out = binary.BigEndian.AppendUint16(out, uint16(tileIdx[i]))
			} else {
				out = append(out, byte(tileIdx[i]))
			}
			out = binary.BigEndian.AppendUint32(out, lengths[i])
		}
	}
	return out, nil
}

// pltList is the PLT segments of one tile-part header, by their Zplt. They are
// one list of lengths, joined in the order of Zplt (A.7.3), which need not be
// the order they are written in.
type pltList [][]int64

// put adds the lengths of the segment numbered zplt.
func (l *pltList) put(zplt int, lens []int64) error {
	for len(*l) <= zplt {
		*l = append(*l, nil)
	}
	if (*l)[zplt] != nil {
		return fmt.Errorf("a second segment with Zplt %d in one tile-part header (ISO/IEC 15444-1 A.7.3)", zplt)
	}
	(*l)[zplt] = append([]int64{}, lens...)
	return nil
}

// lengths returns the one list.
func (l pltList) lengths() []int64 {
	var out []int64
	for _, lens := range l {
		out = append(out, lens...)
	}
	return out
}

// headerPLT returns the lengths the PLT segments of a tile-part header list. The
// header is the marker segments of cs from from up to its SOD marker at sod, as
// walkTileParts found them. What an error means is for tilePart.plt to say.
func headerPLT(cs []byte, from, sod int) ([]int64, error) {
	return readHeaderPLT(cs, from, sod, parsePLT)
}

// readHeaderPLT is headerPLT with each segment read by parse, which is checkPLT
// where the lengths are not wanted.
func readHeaderPLT(cs []byte, from, sod int, parse func(body []byte) (zplt int, lengths []int64, err error)) ([]int64, error) {
	var list pltList
	for p := from; p < sod; {
		m := codestream.Marker(binary.BigEndian.Uint16(cs[p:]))
		// A reserved marker has no segment to step over (A.1).
		if m.IsReserved() {
			p += 2
			continue
		}
		end := p + 2 + int(binary.BigEndian.Uint16(cs[p+2:]))
		if m == codestream.PLT {
			zplt, lens, err := parse(cs[p+4 : end])
			if err == nil {
				err = list.put(zplt, lens)
			}
			if err != nil {
				return nil, fmt.Errorf("PLT at offset %d: %w", p, err)
			}
		}
		p = end
	}
	return list.lengths(), nil
}

// sopAhead reports whether data begins with the SOP segment of a packet after
// packet k: the packets between are not in the codestream. Nsop is sixteen
// bits of the number, and more than half their range ahead is behind.
func sopAhead(data []byte, k int) bool {
	if len(data) < sopSegmentLen || !sopAt(data, 0, int(binary.BigEndian.Uint16(data[4:]))) {
		return false
	}
	d := binary.BigEndian.Uint16(data[4:]) - uint16(k)
	return d != 0 && d < 1<<15
}

// sopSegmentLen is how many bytes an SOP marker segment takes: the marker,
// Lsop and Nsop (A.8.1).
const sopSegmentLen = 6

// pltOnTheData returns the packet lengths a tile-part's PLT lists as lengths
// that add up to where each packet is in the tile-part's data.
//
// In a file written to the standard they do already, and they are returned as
// they are. Releases v1.5.9 to v1.5.12 of this library wrote each length
// without the six bytes of the SOP segment in front of the packet, so in a
// file of theirs that has both markers a reader that adds the lengths up
// finds every packet after the first six bytes early for each SOP before it.
// No other writer is known to do that: OpenJPEG counts the segment, and
// OpenJPH writes neither marker.
//
// Such a file is told apart by its own bytes, and by one thing: six bytes
// past where the first length says the second packet is, there is the SOP
// segment that carries the second packet's number. That writer put a segment
// in front of every packet, numbered from the start of the tile (first is how
// many of the tile's packets came before this tile-part). A file written to
// the standard has no segment there. A marker code does not occur inside a
// packet, so a segment six bytes past the start of the second packet would
// be in front of a later one, and would carry a later number: "whether or
// not the SOP marker segment is used, the count in the Nsop is incremented
// for each packet" (A.8.1). Every later segment that is wholly in the data
// has to be where the lengths put it as well.
//
// What the lengths add up to is not asked. A file cut short can make the sum
// say either thing, and one of the old form cut where its lengths happen to
// add up to what is left was read as written when the sum was asked first.
//
// A tile-part that lists one packet has no second segment to look for. It is
// of the old form when it begins with its SOP and its data is the listed
// length and six bytes more, which is the whole of it as that writer left it.
//
// What cannot be told is a file of those releases cut so that the second
// packet's SOP is not all there, fewer than twelve bytes after the first
// length. It is read as written: the first packet comes back without its
// last six bytes, and a later packet short enough to fit in what is left
// comes back as bytes that are not its own. Reading it as the old form there
// would misread a file to the standard cut at the same place, and that one
// is kept right.
func pltOnTheData(lens []int64, data []byte, first int, sop bool) []int64 {
	if !sop || len(lens) == 0 {
		return lens
	}
	if len(lens) == 1 {
		if !sopAt(data, 0, first) || lens[0] < 0 || lens[0] != int64(len(data)-sopSegmentLen) {
			return lens
		}
	} else if !pltLeadsToSOPs(lens, data, first) {
		return lens
	}
	return withSOPs(lens)
}

// pltOfCutTilePart is pltOnTheData for a tile-part that declares size bytes
// of data and that the codestream ends inside. What the lengths add up to
// tells the two forms apart here, because it is held to what the tile-part
// says it had and not to what is left of it: a cut that took the second SOP
// segment leaves the first packet as long as it was. Lengths that add up to
// neither are judged by the data.
func pltOfCutTilePart(lens []int64, data []byte, first int, sop bool, size int64) []int64 {
	sum := int64(0)
	for _, n := range lens {
		sum += n
	}
	if sum == size {
		return lens
	}
	if !sop || sum+int64(len(lens))*sopSegmentLen != size {
		return pltOnTheData(lens, data, first, sop)
	}
	return withSOPs(lens)
}

// withSOPs returns the lengths with the six bytes of an SOP segment added to
// each.
func withSOPs(lens []int64) []int64 {
	out := make([]int64, len(lens))
	for i, n := range lens {
		out[i] = n + sopSegmentLen
	}
	return out
}

// pltLeadsToSOPs reports whether the lengths, each with the six bytes of an
// SOP segment added, lead from the segment of the first packet to that of the
// second, and on to that of every later packet whose segment is wholly in the
// data, each carrying the number of its packet.
func pltLeadsToSOPs(lens []int64, data []byte, first int) bool {
	pos, found := 0, 0
	for k, n := range lens {
		if pos > len(data)-sopSegmentLen {
			break
		}
		if !sopAt(data, pos, first+k) {
			return false
		}
		found++
		if n < 0 || n > int64(len(data)-pos-sopSegmentLen) {
			break
		}
		pos += int(n) + sopSegmentLen
	}
	return found >= 2
}

// sopAt reports whether the SOP segment numbered n, as Nsop counts, begins at
// pos and is wholly in the data.
func sopAt(data []byte, pos, n int) bool {
	return pos >= 0 && pos <= len(data)-sopSegmentLen &&
		data[pos] == 0xFF && data[pos+1] == 0x91 && data[pos+2] == 0 && data[pos+3] == 4 &&
		binary.BigEndian.Uint16(data[pos+4:]) == uint16(n)
}
