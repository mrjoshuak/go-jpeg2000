package jpeg2000

// Where the tile-parts of a codestream begin and end, for every reader of
// them. The decode and the packet index each worked it out, and one took what
// the other refused: a Psot 20 bytes short was an image with 1,005 of 1,024
// samples wrong from one and an error from the other.

import (
	"bytes"
	"encoding/binary"
	"fmt"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// tilePart is one tile-part of a codestream.
type tilePart struct {
	pos  int // of its SOT marker
	sod  int // of its SOD marker: its data begins two bytes on
	end  int // where its data ends
	tile int
	// index and declared are TPsot, and TNsot, which is 0 where it is not given.
	index, declared int
	psot            uint32

	// short says the codestream ends before Psot does, with no tile-part after
	// this one, and open that Psot is 0 and there is no EOC marker to end at,
	// so that only the tile-part's packets can say whether it lost its end.
	short, open bool
	// misstated says Psot is not where the tile-part ends: end is where the
	// next marker is, and psotError what is wrong.
	misstated bool

	// err is why there is no tile-part here, and cut says it is that the
	// codestream ends inside its header. The other fields are not set then.
	err error
	cut bool
}

// tilePartsOf returns the tile-parts of a codestream from the first, which
// begins at first, and whether an EOC marker follows the last. tiles is how
// many tiles the image has.
//
// A tile-part ends where Psot says, and an SOT or EOC marker, or the end of
// the codestream, is there (ISO/IEC 15444-1 A.4.2). With a Psot of 0 it is the
// last and runs to the EOC marker. Where that is not so, Psot is wrong, and the
// tile-part ends at the next of those markers after its SOD: none can be in its
// data, where a byte after 0xFF is below 0x90 (B.10.1, D.4) but in an SOP
// segment, which is stepped over.
//
// A Psot too large by the whole of the tile-parts after it leads to a marker
// too. What it covers is then missing, so where a tile is not there, or has
// fewer tile-parts than it declares or does not declare them, the data is
// looked through for the SOT markers of others. Elsewhere it is not looked at.
//
// No two tile-parts overlap, and a header that cannot be read is an entry with
// err, after which the search for the next SOT goes on.
func tilePartsOf(cs []byte, first, tiles int) (parts []tilePart, ended bool) {
	s := tilePartScan{cs: cs, limit: lastTilePartEnd(cs)}
	parts, ended = s.all(first)
	if !partsMissing(parts, tiles) {
		return parts, ended
	}
	s.look = true
	return s.all(first)
}

// partsMissing reports whether a tile has no tile-part, or fewer than it
// declares, or does not declare how many.
func partsMissing(parts []tilePart, tiles int) bool {
	held, declared := map[int]int{}, map[int]int{}
	for _, tp := range parts {
		if tp.err != nil {
			continue
		}
		held[tp.tile]++
		declared[tp.tile] = max(declared[tp.tile], tp.declared)
	}
	for t, n := range declared {
		if n == 0 || held[t] < n {
			return true
		}
	}
	return len(held) < tiles
}

// tilePartScan finds the tile-parts of a codestream one after another.
type tilePartScan struct {
	cs    []byte
	limit int  // lastTilePartEnd
	look  bool // look for SOT markers inside the length a Psot gives

	// ends holds, for each marker segment a walk that reached no SOD stepped
	// on, how that walk ended. The chain from a position is fixed by the
	// bytes, so a later walk that steps on one has its answer there. Without
	// it each SOT inside a long run of segments walked the rest of the run
	// again: the scan was quadratic in the run, 0.2 s for 192 KB and 16 times
	// that for each fourfold length.
	ends   map[int]*headerFault
	walked []int
}

// headerFault is why a tile-part header has no SOD: ranOut says that a segment
// of it goes on past the end of the codestream's data.
type headerFault struct {
	err    error
	ranOut bool
}

func (s *tilePartScan) all(first int) (parts []tilePart, ended bool) {
	for pos := first; pos < len(s.cs); {
		if s.marker(pos, codestream.EOC) {
			return parts, true
		}
		tp := s.at(pos)
		parts = append(parts, tp)
		pos = tp.end
		if tp.err != nil {
			if pos = s.next(tp.pos+2, s.limit, false); pos < 0 {
				return parts, false
			}
		}
	}
	return parts, false
}

// at reads the tile-part that has to begin at pos.
func (s *tilePartScan) at(pos int) tilePart {
	cs := s.cs
	tp := tilePart{pos: pos}
	// Less than the smallest tile-part header, an SOT segment and SOD.
	if pos+14 > len(cs) {
		tp.err, tp.cut = tilePartCutError(cs, pos), true
		return tp
	}
	if n := binary.BigEndian.Uint16(cs[pos+2:]); n != 10 {
		tp.err = fmt.Errorf("jpeg2000: malformed codestream: the SOT segment at offset %d declares %d bytes, and has 10", pos, n)
		return tp
	}
	tp.tile = int(binary.BigEndian.Uint16(cs[pos+4:]))
	tp.psot = binary.BigEndian.Uint32(cs[pos+6:])
	tp.index, tp.declared = int(cs[pos+10]), int(cs[pos+11])

	// In 64 bits: Psot is 32 bits of the file's choosing, and in a 32-bit int
	// the sum wrapped once it was near 2^31.
	claimed := uint64(pos) + uint64(tp.psot)
	past := claimed > uint64(len(cs))
	sod, fault := s.header(pos + 12)
	if fault != nil {
		tp.err = fmt.Errorf("jpeg2000: malformed codestream: tile %d: the header of tile-part %d: %w", tp.tile, tp.index, fault.err)
		if past || fault.ranOut && tp.psot == 0 && s.limit == len(cs) {
			tp.err, tp.cut = tilePartCutError(cs, pos), true
		}
		return tp
	}
	tp.sod = sod

	if past || tp.psot == 0 {
		tp.end = s.next(sod+2, s.limit, false)
		tp.misstated = tp.end >= 0
		if !tp.misstated {
			tp.end = s.limit
			tp.short, tp.open = past, tp.psot == 0 && s.limit == len(cs)
		}
		return tp
	}
	tp.end = int(claimed)
	if tp.end >= sod+2 && s.boundary(tp.end) {
		if !s.look {
			return tp
		}
		if q := s.next(sod+2, tp.end, false); q >= 0 {
			tp.end, tp.misstated = q, true
		}
		return tp
	}
	tp.misstated = true
	if tp.end = s.next(sod+2, s.limit, true); tp.end < 0 {
		tp.end = s.limit
	}
	return tp
}

// marker reports whether a marker is at pos.
func (s *tilePartScan) marker(pos int, m codestream.Marker) bool {
	return pos+2 <= len(s.cs) && binary.BigEndian.Uint16(s.cs[pos:]) == uint16(m)
}

// boundary reports whether a tile-part can end at pos: at an SOT or EOC
// marker, or the first byte of one that the codestream ends inside, or the end
// of a codestream without an EOC marker.
func (s *tilePartScan) boundary(pos int) bool {
	if pos == len(s.cs) {
		return s.limit == pos
	}
	return s.marker(pos, codestream.SOT) || s.marker(pos, codestream.EOC) ||
		pos == len(s.cs)-1 && s.limit == len(s.cs) && s.cs[pos] == 0xFF
}

// next returns where the next tile-part begins, from from up to to, or -1. It
// is an SOT segment followed by marker segments that end in SOD, and with eoc
// an EOC marker is taken for the end as well.
func (s *tilePartScan) next(from, to int, eoc bool) int {
	for p := from; p < to; {
		i := bytes.IndexByte(s.cs[p:to], 0xFF)
		if i < 0 {
			return -1
		}
		p += i
		switch {
		case s.marker(p, codestream.SOP) && p+4 <= len(s.cs) && binary.BigEndian.Uint16(s.cs[p+2:]) == 4:
			p += sopSegmentLen // its number may read as a marker
			continue
		case eoc && s.marker(p, codestream.EOC):
			return p
		case s.marker(p, codestream.SOT) && p+14 <= len(s.cs) && binary.BigEndian.Uint16(s.cs[p+2:]) == 10:
			if _, fault := s.header(p + 12); fault == nil {
				return p
			}
		}
		p++
	}
	return -1
}

// header walks the marker segments of a tile-part header from p to SOD, and
// returns where that is.
//
// They are walked and not searched: a PLT or COM segment holds any bytes, and
// SOD's among them. It follows them wherever they lead, whatever Psot says; the
// caller holds the SOD to Psot.
func (s *tilePartScan) header(p int) (sod int, fault *headerFault) {
	cs := s.cs
	s.walked = s.walked[:0]
	for {
		if f, ok := s.ends[p]; ok {
			fault = f
			break
		}
		s.walked = append(s.walked, p)
		if p+2 > s.limit {
			fault = &headerFault{fmt.Errorf("no SOD marker before offset %d", s.limit), true}
			break
		}
		m := binary.BigEndian.Uint16(cs[p:])
		if m == uint16(codestream.SOD) {
			return p, nil
		}
		// A reserved marker has no segment to step over (A.1).
		if codestream.Marker(m).IsReserved() {
			p += 2
			continue
		}
		if m>>8 != 0xFF {
			fault = &headerFault{fmt.Errorf("expected a marker at offset %d, got 0x%04X", p, m), false}
			break
		}
		if p+4 > s.limit {
			fault = &headerFault{fmt.Errorf("truncated marker segment at offset %d", p), true}
			break
		}
		n := int(binary.BigEndian.Uint16(cs[p+2:]))
		if n < 2 || p+2+n > s.limit {
			fault = &headerFault{fmt.Errorf("the marker segment at offset %d declares %d bytes", p, n), n >= 2}
			break
		}
		p += 2 + n
	}
	if s.ends == nil {
		s.ends = map[int]*headerFault{}
	}
	for _, q := range s.walked {
		s.ends[q] = fault
	}
	return 0, fault
}

// psotError is what is wrong with the Psot of a misstated tile-part. One that
// is too large is a tile-part shorter than it declares, which is also what
// bytes lost from it look like, and wraps ErrTruncated.
func (tp *tilePart) psotError() error {
	held := tp.end - tp.pos
	if tp.psot == 0 {
		return fmt.Errorf("jpeg2000: malformed codestream: tile %d: tile-part %d has a Psot of 0, which only the last "+
			"tile-part of a codestream may have, and another begins %d bytes on", tp.tile, tp.index, held)
	}
	if uint64(tp.psot) > uint64(held) {
		return fmt.Errorf("jpeg2000: tile %d: tile-part %d declares %d bytes (Psot), and the next marker is after %d of them: %w",
			tp.tile, tp.index, tp.psot, held, ErrTruncated)
	}
	return fmt.Errorf("jpeg2000: malformed codestream: tile %d: tile-part %d declares %d bytes (Psot), which do not end at an "+
		"SOT or EOC marker; it has %d", tp.tile, tp.index, tp.psot, held)
}

// packetsAdriftError is the error for a tile with a misstated tile-part whose
// packets do not end where its data then does: nothing shows that they are the
// packets they were read as.
func packetsAdriftError(tile int) error {
	return fmt.Errorf("jpeg2000: tile %d: its packets do not end where its tile-parts do, so none of it is used: %w",
		tile, ErrTruncated)
}
