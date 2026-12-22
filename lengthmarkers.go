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
func parsePLT(body []byte) (zplt int, lengths []int, err error) {
	if len(body) < 1 {
		return 0, nil, fmt.Errorf("PLT segment is empty")
	}
	zplt = int(body[0])
	n := 0
	started := false
	for _, b := range body[1:] {
		// Guard the accumulator: a segment of 0x80 bytes would otherwise
		// shift a length past any bound the caller could check.
		if n > (1<<31-1)>>7 {
			return 0, nil, fmt.Errorf("PLT packet length overflows")
		}
		n = n<<7 | int(b&0x7F)
		started = true
		if b&0x80 == 0 {
			lengths = append(lengths, n)
			n, started = 0, false
		}
	}
	if started {
		return 0, nil, fmt.Errorf("PLT segment ends inside a packet length")
	}
	return zplt, lengths, nil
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
