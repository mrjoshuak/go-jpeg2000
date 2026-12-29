package jpeg2000

// Where the tile-parts of a codestream begin and end, for every reader of
// them. The decode and the packet index each worked it out, and one took what
// the other refused: a Psot 20 bytes short was an image with 1,005 of 1,024
// samples wrong from one and an error from the other.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// tilePart is one tile-part of a codestream.
type tilePart struct {
	pos  int // of its SOT marker
	sod  int // of its SOD marker: its data begins two bytes on
	end  int // where its data ends
	next int // where the next marker is, which is end unless zeros lie between
	tile int
	// index is TPsot, and declared how many tile-parts the tile has, 0 where no
	// TNsot says; see count.
	index, declared int
	psot            uint32

	// short says the codestream ends before Psot does, with no tile-part after
	// this one, and open that Psot is 0 and there is no EOC marker to end at,
	// so that only the tile-part's packets can say whether it lost its end.
	short, open bool
	// misstated says Psot is not where the tile-part ends: end is where the
	// next marker is, and psotError what is wrong.
	misstated bool
	// stray says the image has no tile of that number; see isotError.
	stray bool
	// unused says a tolerant read does not use it, because of a header in front
	// of it that cannot be read; see partOrder.
	unused bool

	// err is why there is no tile-part here, and cut says it is that the
	// codestream ends inside its header, and it is then the last. Of the other
	// fields only pos and tile are set, and tile is -1 where the SOT segment cannot
	// be read either.
	err error
	cut bool
}

// walkTileParts calls visit with each tile-part of a codestream from the first,
// which begins at first, until it returns an error, and reports whether an EOC
// marker follows the last. tiles is how many tiles the image has.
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
// An EOC marker where a tile-part may begin ends the codestream (A.4.4), whatever
// follows it. One in a tile-part header makes that a header that cannot be read.
//
// No two tile-parts overlap, and where a header cannot be read visit is given its
// err, after which the search for the next SOT goes on. visit does not keep tp.
//
// A codestream cut inside a tile-part header ends there for every reader. A header
// is taken for one that was cut where a segment of it goes on past the last byte,
// its Psot leads past it too or is 0, and that byte is not the end of an EOC marker.
// What stands behind it is not looked at: a comment may quote whole tile-parts, as
// one of the conformance codestream p1_04 does, and nothing in them says that they
// are no part of the file. With an EOC marker last the codestream is whole and the
// header is one that cannot be read. So is a codestream cut just behind an EOC
// marker that a comment quotes, or behind two bytes that read as one, taken to be:
// see lastTilePartEnd.
//
// tolerant is the walk of a decode that goes on past such a header: it says which
// tile-parts are not used for it (partOrder), and takes the lost one to end where
// its Psot says if a marker is there. The others refuse the file for the first
// such header, the packet index and the progressive decoder among them whatever
// the tolerance, and need neither.
//
// The tile-parts are gone through more than once and not listed: 14 bytes of a
// file make one, and a list of them took 40 times the size of the file.
func walkTileParts(cs []byte, first, tiles int, tolerant bool, visit func(tp *tilePart) error) (ended bool, err error) {
	s := tilePartScan{cs: cs, limit: lastTilePartEnd(cs), tiles: tiles, tolerant: tolerant}
	counts := s.count(first)
	if partsMissing(counts, tiles) {
		s.look = true
		counts = s.count(first)
	}
	return s.all(first, func(tp *tilePart) error {
		tp.declared = counts[tp.tile].declared
		return visit(tp)
	})
}

// errStopWalk is what visit returns to end a walk that has nothing wrong.
var errStopWalk = errors.New("stop")

// partCount is how many tile-parts of a tile the codestream holds, in their
// order, and how many the tile has, 0 where it does not say.
type partCount struct{ held, declared int }

// count counts the tile-parts of each tile. Each TNsot is their number or 0, for
// not saying (ISO/IEC 15444-1 A.4.2, Table A.6). Files have ones that are too
// small, which OpenJPEG or OpenJPH reads all the same, so a tile has as many as
// the largest says, and no fewer than there are.
func (s *tilePartScan) count(first int) map[int]partCount {
	counts := map[int]partCount{}
	_, _ = s.all(first, func(tp *tilePart) error {
		c := counts[tp.tile]
		if tp.err != nil || tp.stray || tp.unused || tp.index != c.held {
			return nil // one out of its order is refused for that
		}
		c.held++
		c.declared = max(c.declared, tp.declared)
		counts[tp.tile] = c
		return nil
	})
	for t, c := range counts {
		if c.declared > 0 && c.declared < c.held {
			c.declared = c.held
			counts[t] = c
		}
	}
	return counts
}

// partsMissing reports whether a tile has no tile-part, or fewer than it
// declares, or does not declare how many.
func partsMissing(counts map[int]partCount, tiles int) bool {
	for _, c := range counts {
		if c.declared == 0 || c.held < c.declared {
			return true
		}
	}
	return len(counts) < tiles
}

// partOrder says which tile-parts a tolerant read uses once it has gone past a
// header that cannot be read. A tile ends at such a tile-part, since nothing says
// how many packets it held: those in front of it are used and those behind it are
// not. One can be lost without its tile being known, where the SOT segment itself
// cannot be read or the length in front of it is wrong too, and a tile then ends
// at the first gap behind it. With no such header in front, a gap is a file
// whose tile-parts are out of order, which is refused (tilePartOrderError).
type partOrder struct {
	held   map[int]int  // how many of the tile's are used
	ended  map[int]bool // the tiles that ended so
	passed bool         // a header was gone past
}

func (o *partOrder) put(tp *tilePart) {
	switch {
	case tp.err != nil:
		o.passed, o.ended[tp.tile] = true, true
	case tp.stray:
	case o.ended[tp.tile] || o.passed && tp.index > o.held[tp.tile]:
		tp.unused, o.ended[tp.tile] = true, true
	case tp.index == o.held[tp.tile]:
		o.held[tp.tile]++
	}
}

// tilePartScan finds the tile-parts of a codestream one after another.
type tilePartScan struct {
	cs    []byte
	limit int  // lastTilePartEnd
	tiles int  // how many the image has
	look  bool // look for SOT markers inside the length a Psot gives
	// tolerant says the read goes on past a header that cannot be read; see
	// walkTileParts.
	tolerant bool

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

func (s *tilePartScan) all(first int, visit func(tp *tilePart) error) (ended bool, err error) {
	var tp tilePart
	order := partOrder{held: map[int]int{}, ended: map[int]bool{}}
	for pos := first; pos < len(s.cs); {
		if s.marker(pos, codestream.EOC) {
			return true, nil
		}
		tp = s.at(pos)
		pos = tp.next
		if tp.cut {
			pos = -1
		} else if tp.err != nil {
			pos = s.resume(&tp)
		}
		if s.tolerant {
			order.put(&tp)
		}
		if err := visit(&tp); err != nil {
			return false, err
		}
		if pos < 0 {
			break
		}
	}
	return false, nil
}

// resume is where the walk goes on behind a tile-part whose header cannot be
// read. Where its Psot leads to a marker that is where it ends, unless another
// begins before that whose Psot does too. An EOC marker in front of there is in
// the tile-part and ends nothing. Where the Psot is wrong as well, an EOC marker is
// in the header if what follows it can only be in one.
func (s *tilePartScan) resume(tp *tilePart) int {
	if !s.tolerant {
		return s.next(tp.pos+2, s.limit)
	}
	end := s.led(tp.pos)
	if end < 0 {
		e := s.next(tp.pos+2, s.limit)
		for e >= 0 && s.marker(e, codestream.EOC) && s.inHeader(e+2) {
			e = s.next(e+2, s.limit)
		}
		return e
	}
	for p := tp.pos + 12; ; p += 2 {
		i := bytes.Index(s.cs[p:end], []byte{0xFF, 0x90})
		if i < 0 {
			return end
		}
		p += i
		if to := s.led(p); to >= 0 && to <= end {
			return p
		}
	}
}

// inHeader reports whether a marker is at pos that is in a tile-part header and
// not at the start of one: SOD or that of a segment Table A.2 has there.
func (s *tilePartScan) inHeader(pos int) bool {
	if pos+2 > len(s.cs) {
		return false
	}
	switch codestream.Marker(binary.BigEndian.Uint16(s.cs[pos:])) {
	case codestream.SOD, codestream.COD, codestream.COC, codestream.QCD, codestream.QCC, codestream.RGN,
		codestream.POC, codestream.PPT, codestream.PLT, codestream.COM:
		return true
	}
	return false
}

// led is where the Psot of the SOT segment at pos says that its tile-part ends,
// if a tile-part can end there, and -1 if not.
func (s *tilePartScan) led(pos int) int {
	if pos+12 > len(s.cs) || binary.BigEndian.Uint16(s.cs[pos+2:]) != 10 {
		return -1
	}
	psot := binary.BigEndian.Uint32(s.cs[pos+6:])
	if psot < 12 || uint64(pos)+uint64(psot) > uint64(len(s.cs)) || !s.boundary(pos+int(psot)) {
		return -1
	}
	return pos + int(psot)
}

// at reads the tile-part that has to begin at pos.
func (s *tilePartScan) at(pos int) tilePart {
	cs := s.cs
	tp := tilePart{pos: pos, tile: -1}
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
	tp.stray = tp.tile >= s.tiles

	// In 64 bits: Psot is 32 bits of the file's choosing, and in a 32-bit int
	// the sum wrapped once it was near 2^31.
	claimed := uint64(pos) + uint64(tp.psot)
	past := claimed > uint64(len(cs))
	sod, fault := s.header(pos + 12)
	if fault != nil {
		tp.err = fmt.Errorf("jpeg2000: malformed codestream: tile %d: the header of tile-part %d: %w", tp.tile, tp.index, fault.err)
		if fault.ranOut && (past || tp.psot == 0) && s.limit == len(cs) {
			tp.err, tp.cut = tilePartCutError(cs, pos), true
		}
		return tp
	}
	tp.sod = sod

	// Where the next marker is, for a Psot that does not lead to it.
	to := s.limit
	if !past && tp.psot > 0 && claimed >= uint64(sod+2) && s.boundary(int(claimed)) {
		tp.end, tp.next = int(claimed), int(claimed)
		if !s.look {
			return tp
		}
		to = tp.end
	}
	q := s.next(sod+2, to)
	switch {
	case q < 0 && tp.end > 0:
		return tp
	case (past || tp.psot == 0) && (q < 0 || s.marker(q, codestream.EOC)):
		// The last: it runs to the EOC marker, or to the end without one.
		tp.short, tp.open = past, tp.psot == 0 && q < 0 && s.limit == len(cs)
	default:
		tp.misstated = true
	}
	if q < 0 {
		q = s.limit
	}
	tp.end, tp.next = q, q
	// Zeros up to the marker are packets with nothing in them or padding that
	// is in no tile-part. They are taken for padding, and the tile is used only
	// if it then has every packet.
	if c := int(min(claimed, uint64(q))); tp.misstated && tp.psot > 0 && c >= sod+2 && allZero(cs[c:q]) {
		tp.end = c
	}
	return tp
}

// marker reports whether a marker is at pos.
func (s *tilePartScan) marker(pos int, m codestream.Marker) bool {
	return pos+2 <= len(s.cs) && binary.BigEndian.Uint16(s.cs[pos:]) == uint16(m)
}

func allZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

// boundary reports whether a tile-part can end at pos: at an SOT or EOC
// marker, or the first byte of one that the codestream ends inside, or the end
// of a codestream without an EOC marker; and not just past an EOC marker.
func (s *tilePartScan) boundary(pos int) bool {
	if s.marker(pos-2, codestream.EOC) {
		return false
	}
	if pos == len(s.cs) {
		return s.limit == pos
	}
	return s.marker(pos, codestream.SOT) || s.marker(pos, codestream.EOC) ||
		pos == len(s.cs)-1 && s.limit == len(s.cs) && s.cs[pos] == 0xFF
}

// next returns where the next tile-part begins, or the EOC marker is, from from
// up to to, or -1. A tile-part is an SOT segment followed by marker segments
// that end in SOD. A tolerant read takes one for it too whose Psot leads to a
// marker, so that a header that cannot be read is found, and listed, wherever it is.
func (s *tilePartScan) next(from, to int) int {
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
		case s.marker(p, codestream.EOC):
			return p
		case s.marker(p, codestream.SOT) && p+14 <= len(s.cs) && binary.BigEndian.Uint16(s.cs[p+2:]) == 10:
			if s.tolerant && s.led(p) >= 0 {
				return p
			}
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
			fault = &headerFault{fmt.Errorf("expected a marker at offset %d (ISO/IEC 15444-1 A.1), got 0x%04X", p, m), false}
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
	// A delimiter has no segment, and what was read behind it is no length, so a
	// walk past one did not run out. Where it stepped on one and came to no SOD,
	// that is what is wrong with the header from there and every place before it.
	for i := len(s.walked) - 1; i >= 0; i-- {
		q := s.walked[i]
		if q+2 <= s.limit && codestream.Marker(binary.BigEndian.Uint16(cs[q:])).IsDelimiter() {
			fault = &headerFault{codestream.DelimiterError(codestream.Marker(binary.BigEndian.Uint16(cs[q:])), "a tile-part header"), false}
		}
		s.ends[q] = fault
	}
	return 0, fault
}

// isotError is what is wrong with a stray tile-part. Isot is the number of a tile
// of the image, from 0 (ISO/IEC 15444-1 A.4.2).
func (tp *tilePart) isotError(tiles int) error {
	return fmt.Errorf("jpeg2000: malformed codestream: the tile-part at offset %d is of tile %d, and the image has "+
		"%d, numbered from 0 (Isot, ISO/IEC 15444-1 A.4.2)", tp.pos, tp.tile, tiles)
}

// plt returns the packet lengths the header of the tile-part lists, and the error
// for PLT marker segments that cannot be read (ISO/IEC 15444-1 A.7.3), which is
// the same for every reader. One that is tolerant has the packets without them, by
// their headers. The decodes used to do that whatever their tolerance, and say
// nothing, where the packet index refused the file (defect 192).
func (tp *tilePart) plt(cs []byte) ([]int, error) {
	lens, err := headerPLT(cs, tp.pos+12, tp.sod)
	return lens, tp.pltError(err)
}

// checkPLT is the error of plt.
func (tp *tilePart) checkPLT(cs []byte) error {
	_, err := readHeaderPLT(cs, tp.pos+12, tp.sod, checkPLT)
	return tp.pltError(err)
}

func (tp *tilePart) pltError(err error) error {
	if err == nil {
		return nil
	}
	var refusal *unsupportedError
	if errors.As(err, &refusal) {
		return unsupportedf("%s, in tile-part %d of tile %d,", refusal.feature, tp.index, tp.tile)
	}
	return fmt.Errorf("jpeg2000: malformed codestream: tile %d: the header of tile-part %d: %w", tp.tile, tp.index, err)
}

// psotError is what is wrong with the Psot of a misstated tile-part. One that
// is too large is a tile-part shorter than it declares, which is also what
// bytes lost from it look like, and wraps ErrTruncated.
func (tp *tilePart) psotError() error {
	held := tp.next - tp.pos
	if tp.psot == 0 {
		return fmt.Errorf("jpeg2000: malformed codestream: tile %d: tile-part %d has a Psot of 0, which only the last "+
			"tile-part of a codestream may have (ISO/IEC 15444-1 A.4.2), and another begins %d bytes on", tp.tile, tp.index, held)
	}
	if uint64(tp.psot) > uint64(held) {
		return fmt.Errorf("jpeg2000: tile %d: tile-part %d declares %d bytes (Psot), and the next marker is after %d of them (ISO/IEC 15444-1 A.4.2): %w",
			tp.tile, tp.index, tp.psot, held, ErrTruncated)
	}
	return fmt.Errorf("jpeg2000: malformed codestream: tile %d: tile-part %d declares %d bytes (Psot), which do not end at an "+
		"SOT or EOC marker (ISO/IEC 15444-1 A.4.2): the next is after %d", tp.tile, tp.index, tp.psot, held)
}

// unusedPartsError is the entry of a report for the n tile-parts of a tile, from
// number first on, that are unused.
func unusedPartsError(tile, first, n int) error {
	return fmt.Errorf("jpeg2000: malformed codestream: tile %d: %d tile-part(s), from tile-part %d on, are not used: a tile-part header "+
		"in front of them cannot be read, and nothing says which packets they go on from", tile, n, first)
}

// packetsAdriftError is the error for a tile with a misstated tile-part that does
// not have all its packets, or whose packets do not end where its data then does: nothing shows that they are the
// packets they were read as.
func packetsAdriftError(tile int) error {
	return fmt.Errorf("jpeg2000: tile %d: its packets are not all there or do not end where its tile-parts do, so none of it is used: %w",
		tile, ErrTruncated)
}
