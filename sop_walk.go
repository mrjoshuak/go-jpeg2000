package jpeg2000

import (
	"encoding/binary"
	"fmt"
)

// sopWalk keeps a tile's packet walk in its place by the SOP marker segments
// the tile's data holds.
//
// An SOP segment "marks the beginning of a packet within a codestream", and
// its Nsop is the "packet sequence number. The first packet in a coded tile
// is assigned the value zero. For every successive packet in this coded tile
// this number is incremented by one. When the maximum number is reached, the
// number rolls over to zero" (ISO/IEC 15444-1 A.8.1). Not every packet has
// one: "each packet in any given tile-part may or may not be appended with
// an SOP marker segment. However, whether or not the SOP marker segment is
// used, the count in the Nsop is incremented for each packet."
//
// Two things follow, and they are all this goes by. A segment with the number
// n is in front of packet n of the tile and no other. And no packet holds a
// segment inside it, since a marker code does not occur in a packet's header
// or its body: the next segment in the data is in front of a later packet.
// So a packet with no segment in front of it is read where the walk stands,
// which says nothing against the place. What says the place is lost is a
// segment with a number the walk does not expect: one for this packet that
// the walk is not standing on, one for a later packet that it is standing
// on, or one that the packet just read ran across. The walk then goes on at
// that segment, with the packet it names, and the packets between are not
// read.
//
// Before this the test was whether a packet had a segment in front of it at
// all, once the tile had shown one: a packet without was taken for a lost
// place, and the walk scanned on to the next segment. That holds for a writer
// that puts a segment in front of every packet, as OpenJPEG and this library
// do, and it read a file with segments in front of some packets as damaged:
// OpenJPEG's own file with one in front of every other packet came back with
// 1,914 of its 1,920 samples wrong and no error.
type sopWalk struct {
	r *pktReader
	// seq is the number of the next packet of the tile: every packet counts,
	// with a segment or without.
	seq int
	// skipTo is the number of the packet the walk goes on at after a place
	// was lost; the packets before it are not read.
	skipTo int
	// limit is where the next segment after the packet being read begins, or
	// -1: the packet's bytes end at or before it.
	limit int
	// total is how many packets the tile has.
	total int
	// found is the segments that searches have turned up and the walk has not
	// gone past, two at the most, and none that a search ran to the end of the
	// data, after which there is nothing more to find.
	found []sopSegment
	none  bool
	// resyncs counts the places lost and found again.
	resyncs int
	// What place found for the packet it was last called for. known: the walk
	// was on the packet's own segment. gone: the walk had lost its place, and
	// is now on the next segment there is to go on at. onSegment: it stood on
	// that segment, and the packets before it are not there. skipped: the packet is not there to be read.
	known, gone, onSegment, skipped bool
	// seen says some packet's own segment has been found.
	seen bool
}

// sopSegment is an SOP marker segment: where it begins and its Nsop.
type sopSegment struct {
	pos int
	num uint16
}

// next returns the first SOP segment that begins at or after from and is
// wholly in the data, and its Nsop. Searches go forward, so the data is read
// through once however many packets ask.
func (w *sopWalk) next(from int) (pos int, num uint16, ok bool) {
	for len(w.found) > 0 && w.found[0].pos < from {
		w.found = w.found[1:]
	}
	if len(w.found) == 0 && !w.search(from) {
		return 0, 0, false
	}
	return w.found[0].pos, w.found[0].num, true
}

// search looks for one segment more from from on, and adds it to found.
func (w *sopWalk) search(from int) bool {
	if w.none {
		return false
	}
	d := w.r.data
	for p := from; p >= 0 && p <= len(d)-sopSegmentLen; p++ {
		if d[p] == 0xFF && d[p+1] == 0x91 && d[p+2] == 0 && d[p+3] == 4 {
			w.found = append(w.found, sopSegment{p, binary.BigEndian.Uint16(d[p+4:])})
			return true
		}
	}
	w.none = true
	return false
}

// outOfOrder reports whether the segment next last returned has a number that
// is not below that of the segment after it, as every number is (A.8.1). One of
// the two is damaged, and it is taken to be the first: that costs one packet,
// where going by a number too high costs every packet up to it.
func (w *sopWalk) outOfOrder() bool {
	first := w.found[0]
	if len(w.found) == 1 && !w.search(first.pos+sopSegmentLen) {
		return false
	}
	d := w.found[1].num - first.num
	return d == 0 || d >= 1<<15
}

// ahead returns the first segment at or after from whose packet is number k
// or a later one, and how many later: a segment of a packet the walk has
// counted already, or of one past the tile's last, is passed over, and so is
// one of a later packet whose number is out of order. passed reports that one
// was.
func (w *sopWalk) ahead(from, k int) (pos, later int, passed, ok bool) {
	for {
		q, n, found := w.next(from)
		if !found {
			return 0, 0, passed, false
		}
		// Nsop is the packet's number in sixteen bits, so the difference in
		// sixteen bits is how far ahead the segment's packet is; more than
		// half the range ahead is behind.
		d := int(n - uint16(k))
		if d == 0 || d < 1<<15 && d < w.total-k && !w.outOfOrder() {
			return q, d, passed, true
		}
		passed = true
		from = q + sopSegmentLen
	}
}

// jump puts the reader on the segment at pos, to go on with the packet
// numbered k, and counts the place as lost and found.
func (w *sopWalk) jump(pos, k int) {
	r := w.r
	r.pos, r.bitCnt, r.lastFF, r.overrun = pos, 0, false, false
	w.skipTo = k
	w.resyncs++
}

// place is called for each packet of the tile in turn, before it is read, and
// puts the reader where the packet is. It says what it found in known, gone,
// onSegment and skipped.
func (w *sopWalk) place() {
	w.known, w.gone, w.onSegment, w.skipped = false, false, false, false
	k := w.seq
	w.seq++
	if k < w.skipTo {
		w.skipped = true
		return
	}
	r := w.r
	w.limit = -1
	q, later, passed, ok := w.ahead(r.pos, k)
	if !ok {
		return // no segment to go by: the packet is read where the walk stands
	}
	if q > r.pos && later > 0 && !passed {
		// The next segment is a later packet's, so this packet has none, and
		// it ends before that segment begins.
		w.limit = q
		return
	}
	if q != r.pos || later > 0 {
		// The segment is this packet's and the walk is not on it, or a later
		// packet's and the walk has nothing before it for the packets
		// between.
		w.gone, w.onSegment = true, q == r.pos
		w.jump(q, k+later)
		if later > 0 {
			w.skipped = true
			return
		}
	}
	// On this packet's own segment. It ends before the next one begins.
	w.known, w.seen = !w.gone, true
	if q2, _, ok := w.next(q + sopSegmentLen); ok {
		w.limit = q2
	}
}

// stepOver leaves the packet place put the reader on unread: the walk goes on
// at the next segment of a packet still to come, or where the data ends. The
// packets between, which have no segment, are lost with it. The place is not,
// so this is no resynchronization.
func (w *sopWalk) stepOver() {
	q, later, _, ok := w.ahead(w.r.pos+1, w.seq)
	if !ok {
		w.r.pos = len(w.r.data)
		return
	}
	w.r.pos, w.skipTo = q, w.seq+later
}

// overran reports that the packet just read reached past the next segment,
// which no packet does: its header was not what was read.
func (w *sopWalk) overran() bool {
	return w.limit >= 0 && w.r.pos > w.limit
}

// after is asked when the packet that began at start could not be read, or was
// read past the next segment. It returns the next segment of a packet still to
// come and that packet's number.
func (w *sopWalk) after(start int) (pos, k int, ok bool) {
	from := start + 1
	if q, _, ok := w.next(start); ok && q == start {
		from = start + sopSegmentLen
	}
	q, later, _, ok := w.ahead(from, w.seq)
	return q, w.seq + later, ok
}

// misread reports whether the packet that began at start, just read and with
// err, is known by where it ends to be damaged. One that says less than it holds
// is not known yet: place finds the walk short of the next segment.
func (w *sopWalk) misread(start int, err error) bool {
	if err != nil {
		return isPacketValue(err) || !w.r.malformed() && w.endsElsewhere(start)
	}
	if w.r.overrun || w.r.short {
		_, _, ok := w.after(start)
		return ok
	}
	return w.overran()
}

// endsElsewhere reports whether the packet that began at start, whose header
// says something this decoder does not implement, is damaged, and says so for
// that reason: it does not end where the next packet's segment begins, or the
// next segment is of a packet before that one, or the data ends inside it and
// there is a segment to go on at.
func (w *sopWalk) endsElsewhere(start int) bool {
	if w.overran() {
		return true
	}
	if w.r.overrun || w.r.short {
		_, _, ok := w.after(start)
		return ok
	}
	q, n, ok := w.next(w.limit)
	if w.limit < 0 || !ok || q != w.limit {
		return false
	}
	behind := uint16(w.seq) - n
	return behind == 0 && w.r.pos != w.limit || behind != 0 && behind < 1<<15
}

// placeLostError is the error for a tile whose SOP segments are not where its
// packets, as they were read, end: bytes of them are damaged or not there. k
// is the packet the walk had come to. It wraps ErrTruncated: damaged bytes
// have no error of their own, and what a segment shows is a packet that is not
// there, or whose header and data do not agree on where it ends.
func placeLostError(tile, k int) error {
	return fmt.Errorf("jpeg2000: tile %d: packets are damaged or missing at or before packet %d: "+
		"the SOP marker segments are not where the packets end: %w", tile, k, ErrTruncated)
}

// endsInSOP reports whether data is the first bytes of an SOP segment and no
// more: the packet before it ended where a packet does.
func endsInSOP(data []byte) bool {
	return len(data) == 1 && data[0] == 0xFF ||
		len(data) > 1 && len(data) < sopSegmentLen && data[0] == 0xFF && data[1] == 0x91
}

// packetLog is the packets a walk has read since it last knew its place. When
// the next SOP segment is not where the walk stands, one of them was misread:
// a damaged header may say less than the packet holds, and then nothing is
// wrong until the packet after it. Which one is not known, so all are given up.
// With a segment in front of every packet there is one.
type packetLog []loggedPacket

// loggedPacket is one packet of a packetLog: its precinct and what it
// contributed, which was kept or not.
type loggedPacket struct {
	key  precKey
	got  []packetPart
	keep bool
}

func (l *packetLog) add(key precKey, got []packetPart, keep bool) {
	*l = append(*l, loggedPacket{key, got, keep})
}

// endsOnABoundary is told that the last packet read ended where a packet
// does, though the next is not the one that follows it. If it is the only one
// since the place was known, both its ends are where they should be, and it
// was read right.
func (l *packetLog) endsOnABoundary() {
	if len(*l) == 1 {
		*l = nil
	}
}

// giveUp takes back what the packets contributed to their code-blocks, the
// last first, adds their precincts to lost, and empties the log.
func (l *packetLog) giveUp(grid *precinctGrid, lost map[precKey]bool) {
	for i := len(*l) - 1; i >= 0; i-- {
		p := (*l)[i]
		lost[p.key] = true
		if !p.keep || len(p.got) == 0 {
			continue
		}
		bands := grid.set(p.key.c, p.key.r).at(p.key.p)
		for _, ct := range p.got {
			cb := &bands[ct.band].states[ct.state]
			cb.data = cb.data[:len(cb.data)-int(ct.length)]
			cb.numPasses -= ct.passes
		}
	}
	*l = nil
}
